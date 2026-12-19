package shareproto

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// Source names a share of an owner's object on a server, for a reader
// built on object.Decode.
type Source struct {
	Share        int
	Client       *Client
	Peer         identity.Key
	Owner        identity.Key
	StorageIndex object.StorageIndex
	Geometry     object.Geometry
	// Hashes is the share's hash list when its holder was asked for it
	// already; Sources asks for the ones that are missing.
	Hashes []object.Hash
	// Opened is a request for the whole share that is open already, for
	// the source to read from when the decoder wants the share from its
	// first segment to its last. Sources releases it, used or not.
	Opened *ShareStream
}

// readAhead is how many blocks of a share are read before the decoder
// asks for them. One is what lets the shares of a segment arrive side by
// side while the decoder takes them one after the other.
const readAhead = 1

// Sources returns decode sources over the shares. A source the decoder
// primes (object.Source.Prime) reads its segments over one request, a
// block ahead of the decoder, so the k shares of an object come side by
// side and a block costs no round trip of its own; one that is asked for
// a single block without being primed makes a request for it, as every
// read did before. The hash lists that are not given are asked for, all
// at once. A share whose holder does not answer is left out; the decoder
// decides whether enough remain.
//
// wait bounds every wait for a server: for a request to be answered, and
// between two pieces of a block. The function returned releases every
// stream and returns when no request is left running; it is to be called
// when the reading is over, however it ended.
func Sources(ctx context.Context, wait time.Duration, shares []Source) ([]object.Source, func(), error) {
	errs := make([]error, len(shares))
	var asked sync.WaitGroup
	for i := range shares {
		if shares[i].Hashes != nil {
			continue
		}
		asked.Add(1)
		go func(s *Source, err *error) {
			defer asked.Done()
			cctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			_, s.Hashes, *err = s.Client.GetInfo(cctx, s.Peer, s.Owner, s.StorageIndex, uint8(s.Share))
		}(&shares[i], &errs[i])
	}
	asked.Wait()
	var running sync.WaitGroup
	var readers []*reader
	var out []object.Source
	var lastErr error
	var unused []*ShareStream
	for i, s := range shares {
		if errs[i] != nil {
			lastErr = errs[i]
			if s.Opened != nil {
				unused = append(unused, s.Opened)
			}
			continue
		}
		r := &reader{ctx: ctx, src: s, wait: wait, running: &running}
		readers = append(readers, r)
		out = append(out, object.Source{Share: s.Share, Hashes: s.Hashes, Read: r.read, Prime: r.prime})
	}
	release := func() {
		for _, r := range readers {
			r.stop()
		}
		running.Wait()
		for _, st := range unused {
			st.Close()
		}
	}
	if len(out) == 0 && lastErr != nil {
		return nil, release, fmt.Errorf("shareproto: no share could be read: %w", lastErr)
	}
	return out, release, nil
}

// reader is one share as a decode source.
type reader struct {
	ctx     context.Context
	src     Source
	wait    time.Duration
	running *sync.WaitGroup

	mu  sync.Mutex
	run *run
}

// run is one request for a range of segments, being read ahead.
type run struct {
	next   int        // the segment whose block comes out of blocks next
	to     int        // the end of the range
	blocks chan block // in segment order; closed when the request is over
	cancel func()     // ends the request
	err    error      // why it ended, once a read has been told
}

type block struct {
	b   []byte
	err error
}

var errPastRange = errors.New("shareproto: a block was asked past the range the source was primed with")

// prime starts one request for the blocks of segments [from, to), which
// read then hands out in order. It does not wait for the server: sources
// primed one after the other open side by side. A source primed again
// starts over from the new range, which is how a read that lost its
// stream goes on from the segment it was at.
func (r *reader) prime(from, to int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.run != nil {
		r.run.cancel()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	run := &run{next: from, to: to, blocks: make(chan block, readAhead), cancel: cancel}
	r.run = run
	// A request that is open already serves when it is for these very
	// segments, which is the whole share; it is released otherwise.
	st := r.src.Opened
	r.src.Opened = nil
	if st != nil && (from != 0 || to != len(r.src.Hashes) || from >= to) {
		st.Close()
		st = nil
	}
	if from >= to {
		// Nothing to ask for; and a request that names no end asks for
		// the whole share.
		cancel()
		close(run.blocks)
		return
	}
	r.running.Add(1)
	go func() {
		defer r.running.Done()
		defer cancel()
		defer close(run.blocks)
		send := func(b block) bool {
			select {
			case run.blocks <- b:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if st == nil {
			octx, opened := context.WithTimeout(ctx, r.wait)
			var err error
			st, err = r.src.Client.OpenShare(octx, r.src.Peer, r.src.Owner, r.src.StorageIndex, uint8(r.src.Share), from, to)
			opened()
			if err != nil {
				send(block{err: err})
				return
			}
		}
		defer st.Close()
		// The read of a block does not see the context: an end of the
		// run, or of the whole reading, cancels the stream under it.
		defer context.AfterFunc(ctx, st.Cancel)()
		st.Idle = r.wait
		for seg := from; seg < to; seg++ {
			b, err := st.Next(r.src.Geometry.BlockSize(seg))
			if err != nil {
				send(block{err: err})
				return
			}
			if !send(block{b: b}) {
				return
			}
		}
	}()
}

// read gives the block of a segment: the next of the request the source
// was primed with, or, for a source that was not primed or is asked out
// of order, a request of its own. A request that failed fails every read
// after it at once, until the source is primed again: the decoder turns
// to another share in place of waiting for this one at every segment.
func (r *reader) read(ctx context.Context, segment int) ([]byte, error) {
	r.mu.Lock()
	run := r.run
	if run == nil || (run.err == nil && run.next != segment) {
		r.mu.Unlock()
		return r.one(ctx, segment)
	}
	if run.err != nil {
		r.mu.Unlock()
		return nil, run.err
	}
	r.mu.Unlock()
	var got block
	select {
	case b, ok := <-run.blocks:
		if !ok {
			// The request is over: read to its end, or ended under
			// the reader.
			b.err = errPastRange
			if segment < run.to {
				b.err = context.Canceled
			}
		}
		got = b
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if got.err != nil {
		run.err = got.err
		return nil, got.err
	}
	run.next++
	return got.b, nil
}

// one asks for a single block, over a request of its own.
func (r *reader) one(ctx context.Context, segment int) ([]byte, error) {
	octx, opened := context.WithTimeout(ctx, r.wait)
	st, err := r.src.Client.OpenShare(octx, r.src.Peer, r.src.Owner, r.src.StorageIndex, uint8(r.src.Share), segment, segment+1)
	opened()
	if err != nil {
		return nil, err
	}
	defer st.Close()
	defer context.AfterFunc(ctx, st.Cancel)()
	st.Idle = r.wait
	return st.Next(r.src.Geometry.BlockSize(segment))
}

// stop ends the source's request, if one runs, and releases the one that
// was open for it and never read.
func (r *reader) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.run != nil {
		r.run.cancel()
	}
	if r.src.Opened != nil {
		r.src.Opened.Close()
		r.src.Opened = nil
	}
}
