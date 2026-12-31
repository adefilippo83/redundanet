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

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// locate finds an object's holders and its descriptor, verified against
// the capability. With whole, the sources of the first shares come with a
// request for the whole share open: the caller reads the object through
// shareproto.Sources, whose release closes them.
func (e *Native) locate(ctx context.Context, rc object.ReadCap, whole bool) (*object.Descriptor, *Health, []shareproto.Source, error) {
	servers, p, err := e.servers()
	if err != nil {
		return nil, nil, nil, err
	}
	si := rc.Key.StorageIndex()
	pres := e.presence(ctx, si, servers)
	hl := health(rc.Verify(), int(p.K), int(p.N), pres, servers)
	// One holder per share number, the fastest answering first. The
	// owner may still read an object under a tombstone within the window,
	// so those holders serve when the live ones are not enough.
	type holder struct {
		dev identity.Key
		rtt int64
	}
	byShare := map[uint8][]holder{}
	numbers := map[uint8]bool{}
	for dev, shares := range hl.Holders {
		for _, s := range shares {
			byShare[s] = append(byShare[s], holder{dev, int64(pres.RTT[dev])})
			numbers[s] = true
		}
	}
	if len(numbers) < int(p.K) {
		for dev, shares := range hl.Ghosts {
			for _, s := range shares {
				byShare[s] = append(byShare[s], holder{dev, int64(pres.RTT[dev])})
				numbers[s] = true
			}
		}
	}
	// short is the answer for an object that fewer than k share numbers
	// were found of, with what the question to the servers says about
	// asking again.
	short := func(k uint8) error {
		err := fmt.Errorf("%w: %d of %d shares on %d of %d servers", ErrNotReadable, len(numbers), k, hl.Answered, hl.Asked)
		if pres.Lost > 0 {
			err = fmt.Errorf("%w: %w", err, ErrUnreachable)
		}
		if pres.Asked > pres.Answered+pres.Lost {
			err = fmt.Errorf("%w: %w", err, ErrOutOfReach)
		}
		return err
	}
	// How many shares an object is read from, its descriptor says and
	// nothing else does. The network's number is the object's own only
	// while the encoding is the one it was stored under: after a change
	// to a larger k, an object under the earlier encoding that is short
	// of one share was given up here though it reads. So an object is
	// given up before its descriptor only when no share of it was found,
	// and is held to its own k once the descriptor is here.
	if len(numbers) == 0 {
		return nil, hl, nil, short(p.K)
	}
	var all []uint8
	for s := range numbers {
		all = append(all, s)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	for _, s := range all {
		hs := byShare[s]
		sort.Slice(hs, func(i, j int) bool { return hs[i].rtt < hs[j].rtt })
	}
	// The fastest holder of each share number is asked for the share's
	// hash list, which comes with the descriptor, all of them at once:
	// asked one after the other, as they were, an object of four shares
	// was five round trips old before its first block was asked for.
	//
	// For a read of the whole object the blocks are asked for in the same
	// breath: the k shares a healthy object is decoded from, which are
	// the first in number, are asked for whole, and that request's answer
	// begins with the hash list. So the blocks of a small object are on
	// their way while the descriptor is. How many k is, only the
	// descriptor says; the network's own number is the guess, right
	// outside a change of encoding and harmless within one: a request
	// the decoder does not want is released unread.
	type info struct {
		sd     *object.SignedDescriptor
		hashes []object.Hash
		opened *shareproto.ShareStream
		err    error
		// asked is the failure of a request for the descriptor alone,
		// beside one that opened the share.
		asked error
	}
	infos := make([]info, len(all))
	ahead := 0
	if whole {
		ahead = min(int(p.K), len(all))
	}
	// The descriptor comes with a hash list asked for alone: of the
	// shares past the first k, or of the first share when there are none.
	asked := func(i int) bool { return i >= ahead || (ahead == len(all) && i == 0) }
	var wg sync.WaitGroup
	for i, s := range all {
		dev := byShare[s][0].dev
		if i < ahead {
			wg.Add(1)
			go func(i int, s uint8) {
				defer wg.Done()
				cctx, end := e.within(ctx, dev)
				st, err := e.cfg.Client.OpenShare(cctx, dev, e.cfg.Member, si, s, 0, 0)
				end(err)
				if err != nil {
					infos[i].err = err
					return
				}
				infos[i].opened, infos[i].hashes = st, st.Hashes
			}(i, s)
		}
		if asked(i) {
			wg.Add(1)
			go func(i int, s uint8) {
				defer wg.Done()
				cctx, end := e.within(ctx, dev)
				sd, hashes, err := e.cfg.Client.GetInfo(cctx, dev, e.cfg.Member, si, s)
				end(err)
				if i < ahead {
					// Its hash list and its failure are the open
					// request's; this one is for the descriptor.
					if err == nil {
						infos[i].sd = sd
					}
					infos[i].asked = err
					return
				}
				infos[i].sd, infos[i].hashes, infos[i].err = sd, hashes, err
			}(i, s)
		}
	}
	wg.Wait()
	release := func() {
		for i := range infos {
			if infos[i].opened != nil {
				infos[i].opened.Close()
			}
		}
	}
	described := func(sd *object.SignedDescriptor) *object.Descriptor {
		if sd == nil || sd.Verify(e.cfg.Network) != nil {
			return nil
		}
		if dh, _ := sd.Descriptor.Hash(); dh != rc.DescriptorHash {
			return nil
		}
		d := sd.Descriptor
		return &d
	}
	var desc *object.Descriptor
	for i := range all {
		if desc = described(infos[i].sd); desc != nil {
			break
		}
	}
	// failed is what the requests that could have brought the descriptor
	// failed with.
	var failed []error
	for i := range infos {
		failed = append(failed, infos[i].err, infos[i].asked)
	}
	// None of them gave the descriptor the capability names: the holders
	// that were not asked for it are, one at a time, which is rare enough.
	for i := 0; desc == nil && i < len(all); i++ {
		hs := byShare[all[i]]
		if asked(i) {
			hs = hs[1:]
		}
		for _, h := range hs {
			cctx, end := e.within(ctx, h.dev)
			sd, _, err := e.cfg.Client.GetInfo(cctx, h.dev, e.cfg.Member, si, all[i])
			end(err)
			if err != nil {
				failed = append(failed, err)
				continue
			}
			if desc = described(sd); desc != nil {
				break
			}
		}
	}
	if desc == nil && len(all) < int(p.K) {
		// Without the descriptor the network's number is all there is to
		// go by, as before.
		release()
		return nil, hl, nil, short(p.K)
	}
	if desc != nil && len(all) < int(desc.K) {
		release()
		return nil, hl, nil, short(desc.K)
	}
	if desc == nil {
		release()
		// The servers said what they hold and the way to one of them
		// failed before the descriptor came, as it does when the network
		// goes between the two: asked again it may come. A descriptor
		// that every server answered without is not there.
		if lostPath(failed) {
			return nil, hl, nil, fmt.Errorf("%w: %w", errNoDescriptor, ErrUnreachable)
		}
		return nil, hl, nil, errNoDescriptor
	}
	// The health was counted by the network's encoding, for want of the
	// object's: it is the object's own from here.
	hl.K, hl.N = int(desc.K), int(desc.N)
	hl.Readable, hl.Placed = len(hl.Shares) >= hl.K, len(hl.Shares) >= hl.N
	var sources []shareproto.Source
	var lost []error
	for i, s := range all {
		if infos[i].err != nil {
			lost = append(lost, infos[i].err)
			continue
		}
		sources = append(sources, shareproto.Source{Share: int(s), Client: e.cfg.Client, Peer: byShare[s][0].dev, Owner: e.cfg.Member, StorageIndex: si, Geometry: desc.Geometry(), Hashes: infos[i].hashes, Opened: infos[i].opened})
	}
	if len(sources) < int(desc.K) && lostPath(lost) {
		release()
		return nil, hl, nil, fmt.Errorf("%w: %d of %d holders gave their share's hashes (%v): %w", ErrNotReadable, len(sources), desc.K, lost[len(lost)-1], ErrUnreachable)
	}
	return desc, hl, sources, nil
}

// Describe fetches an object's descriptor from a holder, verified against
// the capability: what rebalance asks when the local database does not
// know an object's encoding.
func (e *Native) Describe(ctx context.Context, rc object.ReadCap) (*object.Descriptor, error) {
	desc, _, _, err := e.locate(ctx, rc, false)
	return desc, err
}

// Get reads an object, or a byte range of it, with every block verified.
// Under WithReadHealth it tells where it found the shares.
func (e *Native) Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *Range) error {
	desc, hl, sources, err := e.locate(ctx, rc, rng == nil)
	if errors.Is(err, ErrUnreachable) && ctx.Err() == nil {
		// A server that was asked did not answer, and the object cannot
		// be read without it: most often a connection that went away
		// unnoticed, which the question has now found out. Asked again,
		// the transport waits for a new one.
		e.log.Info("an object's servers did not all answer; asking again", "si", rc.Key.StorageIndex().String()[:8], "err", err)
		desc, hl, sources, err = e.locate(ctx, rc, rng == nil)
	}
	if err != nil {
		return err
	}
	if err := e.read(ctx, rc, desc, sources, w, rng); err != nil {
		return err
	}
	if fn := readHealth(ctx); fn != nil {
		fn(rc, hl)
	}
	return nil
}

// read decodes the object, or a byte range of it, from its sources: the
// k shares it starts with come side by side, each over one request for
// the segments wanted. A segment that cannot be had because a server
// stopped answering is asked for once more, of new requests, for which
// the transport waits for the server's connection to come back: a read
// goes on from where it was over a path that dropped, in place of ending
// there.
func (e *Native) read(ctx context.Context, rc object.ReadCap, desc *object.Descriptor, sources []shareproto.Source, w io.Writer, rng *Range) (err error) {
	srcs, release, err := shareproto.Sources(ctx, e.cfg.Timeout, sources)
	defer release()
	if err != nil {
		return err
	}
	tried, lost := -1, false
	defer func() {
		if err != nil && lost {
			err = fmt.Errorf("%w: %w", err, ErrUnreachable)
		}
	}()
	ctx = object.WithRetry(ctx, func(segment int, errs []error) bool {
		if lost = lostPath(errs); !lost || segment == tried {
			return false
		}
		// Asked again, the segment is lost only if it fails again: what
		// ends the read later may be something else.
		tried, lost = segment, false
		e.log.Info("a read lost its servers; asking again", "si", rc.Key.StorageIndex().String()[:8], "segment", segment, "err", errs[len(errs)-1])
		return true
	})
	if rng == nil {
		return object.Decode(ctx, w, rc, desc, e.check(), srcs)
	}
	if rng.Offset < 0 || rng.Length < 0 || uint64(rng.Offset+rng.Length) > rc.Size {
		return errors.New("engine: range outside the object")
	}
	if rng.Length == 0 {
		return nil
	}
	seg := int64(desc.SegmentSize)
	from, to := int(rng.Offset/seg), int((rng.Offset+rng.Length-1)/seg)+1
	var buf bytes.Buffer
	if err := object.DecodeRange(ctx, &buf, rc, desc, srcs, from, to); err != nil {
		return err
	}
	start := rng.Offset - int64(from)*seg
	_, err = w.Write(buf.Bytes()[start : start+rng.Length])
	return err
}

// lostPath says that among what the sources of a segment answered there
// is a failure of the way to a server, which asking again may get past:
// not a server's own answer, such as a share it does not hold, and not a
// block that is not the share's.
func lostPath(errs []error) bool {
	for _, err := range errs {
		var se *shareproto.StatusError
		if err == nil || errors.As(err, &se) || errors.Is(err, object.ErrCorrupt) || errors.Is(err, context.Canceled) {
			continue
		}
		return true
	}
	return false
}

// Check reports where an object's shares are.
func (e *Native) Check(ctx context.Context, rc object.ReadCap) (*Health, error) {
	servers, p, err := e.servers()
	if err != nil {
		return nil, err
	}
	pres := e.presence(ctx, rc.Key.StorageIndex(), servers)
	return health(rc.Verify(), int(p.K), int(p.N), pres, servers), nil
}

// Repair is the owner's repair: read the object back, regenerate the
// missing share numbers and place them. Repair without the owner, by hub
// tasks and workers, comes in M5.
func (e *Native) Repair(ctx context.Context, rc object.ReadCap) (*Health, error) {
	if e.seat {
		return nil, ErrSeat
	}
	desc, hl, sources, err := e.locate(ctx, rc, false)
	if err != nil {
		return hl, err
	}
	if hl.Placed {
		return hl, nil
	}
	// An object a seat wrote has a key that came from the seat's own
	// secret (RFC 0005): this device cannot make it again from the bytes,
	// and does not sign a descriptor of its version. The network's repair
	// works on the shares as they are, and is what brings such an object
	// back to its number.
	if desc.Version == object.DescriptorOwnKey {
		return hl, ErrSeatsObject
	}
	srcs, release, err := shareproto.Sources(ctx, e.cfg.Timeout, sources)
	defer release()
	if err != nil {
		return hl, err
	}
	spool, err := os.CreateTemp(e.cfg.SpoolDir, "rn3-repair-*")
	if err != nil {
		return hl, err
	}
	defer os.Remove(spool.Name())
	defer spool.Close()
	if err := object.Decode(ctx, spool, rc, desc, &e.conv, srcs); err != nil {
		return hl, err
	}
	ph, err := object.HashSpool(spool, int64(rc.Size))
	if err != nil {
		return hl, err
	}
	enc, err := object.Encode(spool, int64(rc.Size), ph, desc.Params(), e.conv, e.cfg.Member)
	if err != nil {
		return hl, err
	}
	if again, _ := enc.ReadCap(); again != rc {
		return hl, errors.New("engine: the re-encoded object differs from the capability")
	}
	sd, err := object.Sign(enc.Descriptor, e.cfg.Device, e.cert())
	if err != nil {
		return hl, err
	}
	servers, _, _ := e.servers()
	e.send(ctx, enc, sd, hl, servers)
	return e.Check(ctx, rc)
}
