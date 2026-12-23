package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/zeebo/blake3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// Put stores an object: spool and hash, look it up locally and on the
// grid, encode once, send every share in one pass, top up what is
// missing, and remember the result. A second upload of the same bytes by
// the same member is a no-op.
func (e *Native) Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error) {
	servers, p, err := e.servers()
	if err != nil {
		return object.ReadCap{}, err
	}
	spool, err := os.CreateTemp(e.cfg.SpoolDir, "rn3-spool-*")
	if err != nil {
		return object.ReadCap{}, err
	}
	defer os.Remove(spool.Name())
	defer spool.Close()
	h := blake3.New()
	n, err := io.Copy(io.MultiWriter(spool, h), io.LimitReader(r, size))
	if err != nil {
		return object.ReadCap{}, err
	}
	if n != size {
		return object.ReadCap{}, ErrSize
	}
	var ph object.Hash
	copy(ph[:], h.Sum(nil))
	if o, _ := e.cfg.DB.LookupObject(ph, p); o != nil && o.Placed >= int(p.N) && e.fresh(o) {
		return o.Cap, nil
	}
	key := object.DeriveKey(e.conv, ph, p)
	si := key.StorageIndex()
	// What Has just learned of this object is not asked again.
	pres := e.answered(si, servers)
	if pres == nil {
		pres = e.presence(ctx, si, servers)
	}
	enc, err := e.encode(spool, size, ph, p)
	if err != nil {
		return object.ReadCap{}, err
	}
	rc, err := enc.ReadCap()
	if err != nil {
		return object.ReadCap{}, err
	}
	hl := health(rc.Verify(), int(p.K), int(p.N), pres, servers)
	// Nothing is sent only when the servers vouch for every share number,
	// each for no more than its part: see vouched.
	if v := vouched(hl, len(servers)); len(v) >= int(p.N) {
		_ = e.cfg.DB.RememberObject(localdb.Object{PlaintextHash: ph, Params: p, Cap: rc, Placed: len(v)})
		return rc, nil
	}
	sd, err := object.Sign(enc.Descriptor, e.cfg.Device, e.cfg.Cert)
	if err != nil {
		return object.ReadCap{}, err
	}
	placed := e.send(ctx, enc, sd, hl, servers)
	if len(placed) < int(p.K) {
		if e.seat {
			// A storage server from before 3.0.83 refuses a seat's
			// connection, and to this device that is a server out of
			// reach like any other.
			e.log.Warn("a seat's object was not stored: too few storage servers took its shares. A seat stores only on storage servers that know seats (3.0.83 or later), and each must be in reach", "placed", len(placed), "needed", p.K, "servers", len(servers))
		}
		return object.ReadCap{}, fmt.Errorf("%w: %d of %d", ErrNotEnoughServers, len(placed), p.K)
	}
	if err := e.cfg.DB.RememberObject(localdb.Object{PlaintextHash: ph, Params: p, Cap: rc, Placed: len(placed)}); err != nil {
		e.log.Warn("object not remembered", "err", err)
	}
	if len(placed) < int(p.N) {
		e.log.Warn("object under-placed; repair completes it", "si", si.String()[:8], "placed", len(placed), "n", p.N)
	}
	return rc, nil
}

// send places the share numbers the grid lacks: one encoding pass feeds a
// stream per share, and the shares are opened, sent and closed side by
// side, so an object costs the time of its slowest server and not the sum
// of them all. A share a server refused is retried on another, once.
// What the grid has is what the servers vouch for (see vouched), so a
// server that claims every share does not keep the others from getting
// theirs. It returns the distinct share numbers vouched for or stored by
// this call.
func (e *Native) send(ctx context.Context, enc *object.Encoded, sd *object.SignedDescriptor, hl *Health, servers []server) []uint8 {
	n := int(enc.Params.N)
	have := map[uint8]bool{}
	for _, s := range vouched(hl, len(servers)) {
		have[s] = true
	}
	held := map[identity.Key]int{}
	for dev, shares := range hl.Holders {
		held[dev] = len(shares)
	}
	var missing []int
	for i := 0; i < n; i++ {
		if !have[uint8(i)] {
			missing = append(missing, i)
		}
	}
	bad := map[identity.Key]bool{}
	// A server out of reach for a while is not offered a share: the offer
	// would wait for it, be refused, and cost a second pass. Nor is one
	// that has just refused a share no larger than these for a reason
	// that holds for the next object too, nor one that has just let a
	// request run out and did not answer the question this store began
	// with: a share's bytes would wait for it far longer than a question.
	size := object.ShareSize(enc.Geometry(), 0)
	for _, s := range servers {
		if e.noPath(s.Device) || e.refusing(s.Device, size) || e.silent(s.Device) {
			bad[s.Device] = true
		}
	}
	// The caller's progress follows the first pass that sends anything:
	// the second sends again what a server refused, and a bar does not go
	// back for it. An object of one segment has no progress to tell.
	report, segments := sendProgress(ctx), enc.Geometry().Segments()
	for pass := 0; pass < 2 && len(missing) > 0; pass++ {
		assignment := plan(sd.Descriptor.StorageIndex, n, missing, servers, held, bad)
		if len(assignment) == 0 {
			break
		}
		shares := make([]int, 0, len(assignment))
		for share := range assignment {
			shares = append(shares, share)
		}
		sort.Ints(shares)
		errs := make([]error, n)
		if segments == 1 {
			// An object of one segment, which most files are: each share
			// is one block, and it leaves with its request (see PutWhole
			// in shareproto), the four of them at once.
			if err := enc.Segments(ctx, func(_ int, blocks [][]byte) error {
				sideBySide(shares, func(share int) {
					bctx, end := e.within(ctx, assignment[share])
					errs[share] = e.cfg.Client.PutWhole(bctx, assignment[share], sd, uint8(share), blocks[share])
					end(errs[share])
				})
				return nil
			}); err != nil {
				for _, share := range shares {
					errs[share] = err
				}
			}
		} else if e.stream(ctx, enc, sd, assignment, shares, errs, report) {
			report = nil
		}
		for _, share := range shares {
			dev := assignment[share]
			if err := errs[share]; err != nil {
				// A server's own no, or a share that did not arrive.
				msg := "share not stored"
				if se := (*shareproto.StatusError)(nil); errors.As(err, &se) {
					msg = "server refused a share"
				}
				e.log.Info(msg, "server", dev.Short(), "share", share, "err", err)
				bad[dev] = true
				e.refused(dev, size, err)
				// A share that a server stopped taking, or gave no
				// verdict on, says the server is silent as a question
				// without an answer does.
				e.heard(dev, err, false)
				continue
			}
			have[uint8(share)] = true
			held[dev]++
		}
		missing = missing[:0]
		for i := 0; i < n; i++ {
			if !have[uint8(i)] {
				missing = append(missing, i)
			}
		}
	}
	var out []uint8
	for s := range have {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// stream sends the shares of an object of more than one segment, each on
// a stream of its own, and leaves in errs why a share was not stored. It
// says whether a server took a share to begin with: whether anything was
// sent.
func (e *Native) stream(ctx context.Context, enc *object.Encoded, sd *object.SignedDescriptor, assignment map[int]identity.Key, shares []int, errs []error, tell SendProgress) bool {
	// Every share is begun at once: a begin is a question to its server
	// and the answer, and one after the other they were a round trip per
	// share before a byte of the object left.
	streams := make([]*shareproto.PutStream, len(errs))
	sideBySide(shares, func(share int) {
		bctx, end := e.within(ctx, assignment[share])
		streams[share], errs[share] = e.cfg.Client.BeginPut(bctx, assignment[share], sd, uint8(share))
		end(errs[share])
	})
	var open []int
	for _, share := range shares {
		if errs[share] == nil {
			open = append(open, share)
		}
	}
	if len(open) == 0 {
		return false
	}
	// The blocks of a segment go to their servers side by side, and the
	// next segment is encoded when each stream has taken its block: with
	// one connection sending at a time, as it was, an upload ran at a
	// fraction of what the link carries. Progress is the segments every
	// stream has taken, of the object's, so it is what has left the
	// device, to within its buffers. A stream that failed is written to
	// no more, and says why when it is finished.
	size, segments := int64(enc.Geometry().Size), int64(enc.Geometry().Segments())
	failed := make([]bool, len(errs))
	_ = enc.Segments(ctx, func(segment int, blocks [][]byte) error {
		if tell != nil && segment > 0 {
			tell(size*int64(segment)/segments, size)
		}
		sideBySide(open, func(share int) {
			if !failed[share] && streams[share].Write(segment, blocks[share]) != nil {
				failed[share] = true
			}
		})
		return ctx.Err()
	})
	// Each server checks its share and answers: all at once too.
	sideBySide(open, func(share int) { errs[share] = streams[share].Finish() })
	return true
}

// sideBySide runs fn for every share at once and returns when each has
// returned. One share is run where it is called.
func sideBySide(shares []int, fn func(share int)) {
	if len(shares) == 1 {
		fn(shares[0])
		return
	}
	var wg sync.WaitGroup
	for _, share := range shares {
		wg.Add(1)
		go func(share int) {
			defer wg.Done()
			fn(share)
		}(share)
	}
	wg.Wait()
}

// refusalHolds is how long a server that refused a share for a reason of
// its own, not of the object, is left out of the offers: it would refuse
// the next object too, and each refusal costs that object a second pass.
// It is offered a share again after this, so a server that got room back
// is found within the minute.
const refusalHolds = time.Minute

// refusal is a server's no that holds for other shares: every share of
// size bytes or more, and every share at all when size is zero.
type refusal struct {
	at   time.Time
	size int64
}

// refused notes a server's refusal of a share of size bytes when its
// reason holds for what is offered next. An owner at its cap on a server
// has no room there for a share as large or larger, and may have for a
// smaller one, which is still offered: a server left out of an object it
// had room for would leave that object on fewer servers than it could be
// on. A disk below its floor, or away, takes no share of any size.
func (e *Native) refused(dev identity.Key, size int64, err error) {
	var se *shareproto.StatusError
	if !errors.As(err, &se) {
		return
	}
	switch se.Status {
	case shareproto.StatusQuota:
	case shareproto.StatusNoSpace, shareproto.StatusUnavailable:
		size = 0
	default:
		return
	}
	now := e.cfg.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.refusals == nil {
		e.refusals = map[identity.Key]refusal{}
	}
	if r, ok := e.refusals[dev]; ok && now.Sub(r.at) < refusalHolds && r.size < size {
		size = r.size
	}
	e.refusals[dev] = refusal{at: now, size: size}
}

// refusing says a server refused, within refusalHolds and for a reason of
// its own, a share no larger than one of size bytes.
func (e *Native) refusing(dev identity.Key, size int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.refusals[dev]
	if !ok {
		return false
	}
	if e.cfg.Now().Sub(r.at) >= refusalHolds {
		delete(e.refusals, dev)
		return false
	}
	return size >= r.size
}

// Has reports whether the member already stores these bytes: the local
// database first, then the servers. A server's answer alone is not taken:
// the object counts as stored only under a descriptor that a holder
// produces and that this member signed for exactly this object, which no
// server can make up for bytes that were never uploaded, and only when
// the servers vouch for k share numbers, each for no more than its part.
func (e *Native) Has(ctx context.Context, ph object.Hash, size int64) (object.ReadCap, bool, error) {
	servers, p, err := e.servers()
	if err != nil {
		return object.ReadCap{}, false, err
	}
	if o, _ := e.cfg.DB.LookupObject(ph, p); o != nil && o.Placed >= int(p.K) && e.fresh(o) {
		return o.Cap, true, nil
	}
	key := object.DeriveKey(e.conv, ph, p)
	pres := e.presence(ctx, key.StorageIndex(), servers)
	// Every descriptor hash a server names is a candidate, in a fixed
	// order; the servers' word decides nothing about which one is right.
	seen := map[object.Hash]bool{}
	var offered []object.Hash
	for _, pr := range pres.Pres {
		if pr != nil && len(pr.Complete) > 0 && !pr.Tombstoned && !seen[pr.DescriptorHash] {
			seen[pr.DescriptorHash] = true
			offered = append(offered, pr.DescriptorHash)
		}
	}
	sort.Slice(offered, func(i, j int) bool { return bytes.Compare(offered[i][:], offered[j][:]) < 0 })
	for _, dh := range offered {
		rc := object.ReadCap{Key: key, DescriptorHash: dh, Size: uint64(size)}
		hl := health(rc.Verify(), int(p.K), int(p.N), pres, servers)
		v := vouched(hl, len(servers))
		if len(v) < int(p.K) || !e.described(ctx, rc, p, hl) {
			continue
		}
		_ = e.cfg.DB.RememberObject(localdb.Object{PlaintextHash: ph, Params: p, Cap: rc, Placed: len(v)})
		return rc, true, nil
	}
	// The object is to be stored, and the Put that follows wants to know
	// the same: who holds what of it.
	e.answer(key.StorageIndex(), servers, pres)
	return object.ReadCap{}, false, nil
}

// answerHolds is how long what the servers said they hold of an object
// is taken for a Put of the same object. A backup asks with Has and
// stores with Put in the same breath, and the second question was a round
// trip for every new object. The answer decides where the shares go, not
// whether the object is stored: a server that got a share since says so
// when the share is begun. Past this, or when the servers are not the
// ones that were asked, Put asks for itself.
const answerHolds = 5 * time.Second

// answersKept bounds the answers kept: a Has whose Put never came leaves
// one behind until it is too old.
const answersKept = 256

type answer struct {
	at      time.Time
	servers []server
	pres    *presence
}

// answer keeps what the servers said of an object for the Put to come.
func (e *Native) answer(si object.StorageIndex, servers []server, pres *presence) {
	now := e.cfg.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.answers == nil {
		e.answers = map[object.StorageIndex]answer{}
	}
	if len(e.answers) >= answersKept {
		for k, a := range e.answers {
			if now.Sub(a.at) >= answerHolds {
				delete(e.answers, k)
			}
		}
		if len(e.answers) >= answersKept {
			return
		}
	}
	e.answers[si] = answer{at: now, servers: servers, pres: pres}
}

// answered gives what was kept of an object, once, when it is fresh and
// was asked of these servers; nil otherwise.
func (e *Native) answered(si object.StorageIndex, servers []server) *presence {
	e.mu.Lock()
	defer e.mu.Unlock()
	a, ok := e.answers[si]
	if !ok {
		return nil
	}
	delete(e.answers, si)
	if e.cfg.Now().Sub(a.at) >= answerHolds || len(a.servers) != len(servers) {
		return nil
	}
	for i := range servers {
		if a.servers[i] != servers[i] {
			return nil
		}
	}
	return a.pres
}

// described reports whether a holder produces the descriptor the
// capability names, signed by a device of this member for this object:
// the proof that the object was uploaded. Each holder is asked once.
func (e *Native) described(ctx context.Context, rc object.ReadCap, p object.Params, hl *Health) bool {
	si := rc.Key.StorageIndex()
	devs := make([]identity.Key, 0, len(hl.Holders))
	for dev := range hl.Holders {
		devs = append(devs, dev)
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].Less(devs[j]) })
	for _, dev := range devs {
		shares := hl.Holders[dev]
		if len(shares) == 0 {
			continue
		}
		cctx, end := e.within(ctx, dev)
		sd, _, err := e.cfg.Client.GetInfo(cctx, dev, e.cfg.Member, si, shares[0])
		end(err)
		if err != nil || sd == nil || sd.Verify(e.cfg.Network) != nil {
			continue
		}
		d := &sd.Descriptor
		if dh, err := d.Hash(); err != nil || dh != rc.DescriptorHash {
			continue
		}
		if d.Owner == e.cfg.Member && d.StorageIndex == si && d.Size == rc.Size && d.Params() == p {
			return true
		}
	}
	return false
}

var errNoDescriptor = errors.New("engine: no server could give the descriptor")

// reuseProbe is how long the local database's word on an object is taken
// without asking the servers. A reuse through the cache alone never
// touches the object on the servers, and the owner's cleanup deletes what
// no root references once it has gone untouched for the immunity; so
// an object the cache has not confirmed within the immunity is probed,
// which touches it on every server and finds a tombstone in time to
// upload again.
const reuseProbe = 6 * 24 * time.Hour

func (e *Native) fresh(o *localdb.Object) bool {
	return e.cfg.Now().Sub(o.LastUsed) < reuseProbe
}
