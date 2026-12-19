package transport

import (
	"bytes"
	"context"
	"sort"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A device repeats its heartbeat to a hub every censusEvery, and sooner,
// checked every censusPoll, when what it says has changed: a peer reached
// or lost, free space moved, an update outcome. The first one goes as soon
// as the channel is up. Tests shorten both, which is why they are atomics.
var censusEvery, censusPoll atomic.Int64 // nanoseconds

func init() {
	censusEvery.Store(int64(time.Minute))
	censusPoll.Store(int64(5 * time.Second))
}

// SetCensusTiming shortens the heartbeat period and the poll for changes,
// for tests outside this package that wait on a hub's view; it returns a
// function that restores the previous values.
func SetCensusTiming(every, poll time.Duration) (restore func()) {
	oldEvery, oldPoll := censusEvery.Load(), censusPoll.Load()
	censusEvery.Store(int64(every))
	censusPoll.Store(int64(poll))
	return func() { censusEvery.Store(oldEvery); censusPoll.Store(oldPoll) }
}

// census is the heartbeat for a hub: the caller's device-level fields plus
// the sessions this endpoint holds, in a fixed order.
func (e *Endpoint) census() (wire.Census, bool) {
	if e.cfg.Census == nil {
		return wire.Census{}, false
	}
	c := e.cfg.Census()
	for _, s := range e.sessionList() {
		st := s.status()
		if st.Relay || st.Direct != "" {
			c.Peers = append(c.Peers, wire.CensusPeer{Device: s.peer, Direct: st.Direct != "", Relay: st.Relay})
		}
	}
	sort.Slice(c.Peers, func(i, j int) bool { return c.Peers[i].Device.Less(c.Peers[j].Device) })
	if hubs := e.hubList(); len(hubs) > 1 {
		for _, h := range hubs {
			c.Hubs = append(c.Hubs, wire.CensusHub{Hub: h.hub.Key, Up: h.status().Up})
		}
	}
	if nat := e.NAT(); nat.Mapping != "" || nat.Filtering != "" || nat.IPv6 || nat.PortMap {
		c.NAT = &nat.CensusNAT
	}
	return c, true
}

// fingerprint is the heartbeat without the fields that change on their own.
func fingerprint(c wire.Census) []byte {
	c.Uptime = 0
	if c.Storage != nil {
		s := *c.Storage
		s.FreeBytes -= s.FreeBytes % (64 << 20) // a change of free space under 64 MB is not news
		c.Storage = &s
	}
	b, _ := identity.Marshal(c)
	return b
}

// censusLoop sends the heartbeat over one channel until it ends, and the
// share census whenever its generation moved. A new channel starts from
// generation zero: the hub holds nothing of this device yet.
func (c *hubClient) censusLoop(ctx context.Context, w *wire.Writer) {
	var last []byte
	var lastAt time.Time
	var sharesSent uint64
	send := func() bool {
		cs, ok := c.ep.census()
		if !ok {
			return true
		}
		fp := fingerprint(cs)
		if !bytes.Equal(fp, last) || time.Since(lastAt) >= time.Duration(censusEvery.Load()) {
			if err := w.Message(wire.FrameCensus, cs); err != nil {
				return false
			}
			last, lastAt = fp, time.Now()
		}
		if c.ep.cfg.ShareCensus == nil {
			return true
		}
		// A chunk is sent when the one after it is in hand, or the census
		// has ended: only then is it known whether another follows.
		var held *wire.ShareCensus
		var broken error // the channel's, which ends the loop; the store's does not
		sent, same := 0, false
		out := func(more bool) error {
			held.More = more
			if err := w.Message(wire.FrameShares, held); err != nil {
				broken = err
				return err
			}
			sent++
			return nil
		}
		gen, err := c.ep.cfg.ShareCensus(sharesSent, func(part *wire.ShareCensus) error {
			if part.Generation == sharesSent && sharesSent != 0 {
				same = true
				return nil
			}
			for _, chunk := range chunks(part) {
				if held != nil {
					if err := out(true); err != nil {
						return err
					}
				}
				held = chunk
			}
			return nil
		})
		switch {
		case broken != nil:
			return false
		case err != nil || held == nil || same:
			// Nothing moved, or the store could not say: what went out
			// of a census cut short is told again from the same
			// generation at the next look.
			return true
		case sent == 0 && gen == 0 && sharesSent == 0 && len(held.Added) == 0 && len(held.Tombstones) == 0:
			return true // a new store that holds nothing has nothing to say
		}
		if out(false) != nil {
			return false
		}
		sharesSent = gen
		return true
	}
	if !send() {
		return
	}
	poll := time.Duration(censusPoll.Load())
	if every := time.Duration(censusEvery.Load()); every < poll {
		poll = every
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !send() {
				return
			}
		}
	}
}

// chunks splits a part of a share census into frames that fit the wire.
// Whether another follows the last of them is the sender's to say.
func chunks(d *wire.ShareCensus) []*wire.ShareCensus {
	var out []*wire.ShareCensus
	added, removed, tombs := d.Added, d.Removed, d.Tombstones
	first := true
	for first || len(added) > 0 || len(removed) > 0 || len(tombs) > 0 {
		first = false
		c := &wire.ShareCensus{Since: d.Since, Generation: d.Generation, Added: []wire.ShareEntry{}, Removed: []wire.ShareKey{}, Tombstones: []wire.TombstoneEntry{}}
		room := wire.ShareChunk
		take := min(room, len(added))
		c.Added, added, room = added[:take], added[take:], room-take
		take = min(room, len(removed))
		c.Removed, removed, room = removed[:take], removed[take:], room-take
		take = min(room, len(tombs))
		c.Tombstones, tombs = tombs[:take], tombs[take:]
		c.More = len(added) > 0 || len(removed) > 0 || len(tombs) > 0
		out = append(out, c)
	}
	return out
}
