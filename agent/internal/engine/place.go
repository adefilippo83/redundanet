package engine

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// server is a storage node from the manifest.
type server struct {
	Device identity.Key
	Member string
}

// servers lists the storage servers and the current encoding.
func (e *Native) servers() ([]server, object.Params, error) {
	m := e.cfg.Manifest()
	if m == nil {
		return nil, object.Params{}, ErrNoServers
	}
	var out []server
	for _, s := range m.Storage {
		out = append(out, server{Device: s.Device, Member: s.Member})
	}
	if len(out) == 0 {
		return nil, object.Params{}, ErrNoServers
	}
	return out, object.DefaultParams(m.Network.Encoding.K, m.Network.Encoding.N), nil
}

// order interleaves servers across members, so consecutive shares land on
// different members first, and rotates by the storage index so load spreads
// across objects.
func order(si object.StorageIndex, servers []server) []server {
	byMember := map[string][]server{}
	var members []string
	for _, s := range servers {
		if _, ok := byMember[s.Member]; !ok {
			members = append(members, s.Member)
		}
		byMember[s.Member] = append(byMember[s.Member], s)
	}
	sort.Strings(members)
	for _, m := range members {
		sort.Slice(byMember[m], func(i, j int) bool { return byMember[m][i].Device.Less(byMember[m][j].Device) })
	}
	var out []server
	for len(out) < len(servers) {
		for _, m := range members {
			if q := byMember[m]; len(q) > 0 {
				out = append(out, q[0])
				byMember[m] = q[1:]
			}
		}
	}
	rot := int(si[0]) % len(out)
	return append(out[rot:], out[:rot]...)
}

// plan assigns share numbers to servers: at most ceil(n / S) per server,
// never a server that already holds that number, skipping servers marked
// bad. held counts the shares each server holds already.
func plan(si object.StorageIndex, n int, shares []int, servers []server, held map[identity.Key]int, bad map[identity.Key]bool) map[int]identity.Key {
	ord := order(si, servers)
	var usable []server
	for _, s := range ord {
		if !bad[s.Device] {
			usable = append(usable, s)
		}
	}
	if len(usable) == 0 {
		return nil
	}
	maxPer := (n + len(servers) - 1) / len(servers)
	if len(usable) < len(servers) {
		maxPer = (n + len(usable) - 1) / len(usable)
	}
	counts := map[identity.Key]int{}
	for k, v := range held {
		counts[k] = v
	}
	out := map[int]identity.Key{}
	next := 0
	for _, sh := range shares {
		for tries := 0; tries < len(usable); tries++ {
			s := usable[(next+tries)%len(usable)]
			if counts[s.Device] < maxPer {
				out[sh] = s.Device
				counts[s.Device]++
				next = next + tries + 1
				break
			}
		}
	}
	return out
}

// presence is what every server holds of this member's object under a
// storage index, asked all at once. What another member holds under the
// same index is not this object and is never part of the answer.
type presence struct {
	Pres     map[identity.Key]*shareproto.Presence
	RTT      map[identity.Key]time.Duration
	Asked    int
	Answered int
	// Lost counts the servers that were asked over the mesh and did not
	// answer. One the transport has had no path to for a while is not
	// asked, and is not counted here.
	Lost int
}

// noPath says the transport has had no connection to a server for some
// time. This device's own server is reached in process and is never so.
func (e *Native) noPath(dev identity.Key) bool {
	return e.cfg.NoPath != nil && dev != e.cfg.Device.ID() && e.cfg.NoPath(dev)
}

func (e *Native) presence(ctx context.Context, si object.StorageIndex, servers []server) *presence {
	p := &presence{Pres: map[identity.Key]*shareproto.Presence{}, RTT: map[identity.Key]time.Duration{}, Asked: len(servers)}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range servers {
		// A server out of reach for a while is counted as asked and not
		// as answering, which is what the wait for it would end in. With
		// one server switched off that wait was every question's time.
		if e.noPath(s.Device) {
			continue
		}
		wg.Add(1)
		go func(s server) {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, e.cfg.Timeout)
			defer cancel()
			start := time.Now()
			pr, err := e.cfg.Client.Has(cctx, s.Device, e.cfg.Member, si)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				p.Lost++
				return
			}
			p.Answered++
			p.RTT[s.Device] = time.Since(start)
			if pr != nil {
				p.Pres[s.Device] = pr
			}
		}(s)
	}
	wg.Wait()
	return p
}

// health turns a presence into a Health: the complete shares under the
// capability's descriptor hash, and how many servers and members hold
// them. A tombstoned holder does not count, so an upload clears the
// tombstone and repair never fills a deleted object in; it is kept aside
// for the owner's reads within the window.
func health(vc object.VerifyCap, k, n int, p *presence, servers []server) *Health {
	h := &Health{Cap: vc, K: k, N: n, Holders: map[identity.Key][]uint8{}, Asked: p.Asked, Answered: p.Answered}
	memberOf := map[identity.Key]string{}
	for _, s := range servers {
		memberOf[s.Device] = s.Member
	}
	distinct := map[uint8]bool{}
	members := map[string]bool{}
	for dev, pr := range p.Pres {
		if pr.DescriptorHash != vc.DescriptorHash || len(pr.Complete) == 0 {
			continue
		}
		if pr.Tombstoned {
			h.Tombstoned = true
			if h.Ghosts == nil {
				h.Ghosts = map[identity.Key][]uint8{}
			}
			h.Ghosts[dev] = append([]uint8(nil), pr.Complete...)
			continue
		}
		h.Holders[dev] = append([]uint8(nil), pr.Complete...)
		members[memberOf[dev]] = true
		for _, c := range pr.Complete {
			distinct[c] = true
		}
	}
	for c := range distinct {
		h.Shares = append(h.Shares, c)
	}
	sort.Slice(h.Shares, func(i, j int) bool { return h.Shares[i] < h.Shares[j] })
	h.Servers = len(h.Holders)
	h.Members = len(members)
	h.Readable = len(h.Shares) >= k
	h.Placed = len(h.Shares) >= n
	return h
}

// vouched is the share numbers the holders are believed for when their
// answer decides that nothing needs sending. A has answer carries no
// proof, so each server counts for no more share numbers than placement
// gives one server, ceil(n / S): on a network where that is below k, no
// single server's word makes an object stored. Servers that claim least
// are counted first, so an honest holder's shares are not displaced by a
// server that claims them all. A legitimate holder of more than its part,
// as after a refusal elsewhere, is believed for its part only; the cost
// is that the rest is offered to the other servers again.
func vouched(h *Health, servers int) []uint8 {
	if servers < 1 {
		return nil
	}
	maxPer := (h.N + servers - 1) / servers
	devs := make([]identity.Key, 0, len(h.Holders))
	for dev := range h.Holders {
		devs = append(devs, dev)
	}
	sort.Slice(devs, func(i, j int) bool {
		if a, b := len(h.Holders[devs[i]]), len(h.Holders[devs[j]]); a != b {
			return a < b
		}
		return devs[i].Less(devs[j])
	})
	seen := map[uint8]bool{}
	var out []uint8
	for _, dev := range devs {
		shares := append([]uint8(nil), h.Holders[dev]...)
		sort.Slice(shares, func(i, j int) bool { return shares[i] < shares[j] })
		taken := 0
		for _, s := range shares {
			if taken == maxPer {
				break
			}
			if int(s) >= h.N || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
			taken++
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
