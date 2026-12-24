package shareproto

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// held stores every share of an object of the given size on the world's
// server and returns it.
func held(t *testing.T, w *world, c *Client, ctx context.Context, size int, salt byte) *obj {
	t.Helper()
	o := encode(t, w.server, size, salt)
	for n := uint8(0); n < params.N; n++ {
		if err := put(t, ctx, c, w.server.dev.ID(), o, n); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

// The blocks of a share come over one request, in order, for the whole
// share or for a range of its segments, and the request is let go of
// whether it was read to its end or not.
func TestAShareIsReadOverOneRequest(t *testing.T) {
	w := newWorld(t)
	c, ctx, n := counted(t, w, w.server, w.server.dev.ID())
	peer := w.server.dev.ID()
	o := held(t, w, c, ctx, 4*8192+100, 1)
	si, geom := o.sd.Descriptor.StorageIndex, o.sd.Descriptor.Geometry()
	if geom.Segments() != 5 {
		t.Fatalf("%d segments", geom.Segments())
	}
	n.Store(0)

	st, err := c.OpenShare(ctx, peer, w.server.key, si, 2, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if object.ShareRoot(st.Hashes) != o.sd.Descriptor.ShareRoots[2] {
		t.Fatal("the hash list is not the share's")
	}
	for seg := 0; seg < 5; seg++ {
		b, err := st.Next(geom.BlockSize(seg))
		if err != nil || !bytes.Equal(b, o.blocks[2][seg]) {
			t.Fatalf("block %d: %v", seg, err)
		}
	}
	if _, err := st.Next(1); err != io.EOF {
		t.Fatalf("after the last block: %v", err)
	}
	st.Close()
	// A range.
	st, err = c.OpenShare(ctx, peer, w.server.key, si, 3, 1, 3)
	if err != nil {
		t.Fatal(err)
	}
	for seg := 1; seg < 3; seg++ {
		b, err := st.Next(geom.BlockSize(seg))
		if err != nil || !bytes.Equal(b, o.blocks[3][seg]) {
			t.Fatalf("block %d of a range: %v", seg, err)
		}
	}
	if _, err := st.Next(1); err != io.EOF {
		t.Fatalf("after the last block of a range: %v", err)
	}
	st.Close()
	if got := n.Load(); got != 2 {
		t.Fatalf("%d requests for seven blocks of two shares, want 2", got)
	}
	// A share the server does not hold, and segments it does not have.
	if _, err := c.OpenShare(ctx, peer, w.server.key, object.StorageIndex{9}, 0, 0, 0); !isStatus(err, StatusNotFound) {
		t.Fatalf("a share that is not there: %v", err)
	}
	if _, err := c.OpenShare(ctx, peer, w.server.key, si, 0, 2, 9); !isStatus(err, StatusBad) {
		t.Fatalf("segments past the end: %v", err)
	}
	// Opened and left, at every point: before a block, in the middle,
	// and cancelled. A connection carries a bounded number of streams.
	for i := 0; i < 1300; i++ {
		st, err := c.OpenShare(ctx, peer, w.server.key, si, uint8(i%4), 0, 0)
		if err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		switch i % 3 {
		case 1:
			if _, err := st.Next(geom.BlockSize(0)); err != nil {
				t.Fatal(err)
			}
		case 2:
			st.Cancel()
			if _, err := st.Next(geom.BlockSize(0)); err == nil {
				t.Fatal("a block was read from a cancelled request")
			}
		}
		st.Close()
	}
}

// slow is a stream whose answer arrives in pieces with a wait before
// each, and then stops arriving.
type slow struct {
	pieces [][]byte
	every  time.Duration
	cancel chan struct{}
	once   sync.Once
}

func (s *slow) Write(p []byte) (int, error)      { return len(p), nil }
func (s *slow) Close() error                     { return nil }
func (s *slow) CancelWrite(quic.StreamErrorCode) {}
func (s *slow) CancelRead(quic.StreamErrorCode) {
	s.once.Do(func() { close(s.cancel) })
}

func (s *slow) Read(p []byte) (int, error) {
	if len(s.pieces) == 0 {
		<-s.cancel
		return 0, errors.New("cancelled")
	}
	select {
	case <-s.cancel:
		return 0, errors.New("cancelled")
	case <-time.After(s.every):
	}
	n := copy(p, s.pieces[0])
	if s.pieces[0] = s.pieces[0][n:]; len(s.pieces[0]) == 0 {
		s.pieces = s.pieces[1:]
	}
	return n, nil
}

// A server that takes a request and never answers it holds whoever asked
// until the request's context ends, and no longer: a stream's read does
// not end with a context by itself. That is so for every request: up to
// 3.0.73 only for a read's, and the question of what a server holds,
// which every read and every store begins with, was waited for without
// end. A request whose time ran out says the server was silent; one that
// was stopped does not.
func TestARequestForAShareIsNotWaitedForWithoutEnd(t *testing.T) {
	var opened []*slow
	c := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) {
		st := &slow{cancel: make(chan struct{})}
		opened = append(opened, st)
		return st, "test", nil
	})
	peer, owner, si := identity.Key{1}, identity.Key{2}, object.StorageIndex{3}
	asks := map[string]func(ctx context.Context) error{
		"the blocks of a share, as a stream": func(ctx context.Context) error {
			_, err := c.OpenShare(ctx, peer, owner, si, 0, 0, 0)
			return err
		},
		"the blocks of a share": func(ctx context.Context) error {
			_, err := c.GetShare(ctx, peer, owner, si, 0, 0, 1, object.Geometry{}, func(int, []byte) error { return nil })
			return err
		},
		"the hash list of a share": func(ctx context.Context) error {
			_, _, err := c.GetInfo(ctx, peer, owner, si, 0)
			return err
		},
		"what a server holds of an object": func(ctx context.Context) error {
			_, err := c.Has(ctx, peer, owner, si)
			return err
		},
		"the beginning of a share": func(ctx context.Context) error {
			_, err := c.BeginPut(ctx, peer, &object.SignedDescriptor{}, 0)
			return err
		},
		"a share by the older call": func(ctx context.Context) error {
			return c.PutShare(ctx, peer, &object.SignedDescriptor{}, 0, func(int) ([]byte, error) { return nil, nil })
		},
		"a root": func(ctx context.Context) error { return c.PutRoot(ctx, peer, &RootEnvelope{}) },
		"the roots of a member": func(ctx context.Context) error {
			_, err := c.GetRoots(ctx, peer, owner)
			return err
		},
		"a member's usage": func(ctx context.Context) error {
			_, err := c.Usage(ctx, peer)
			return err
		},
		"a revocation": func(ctx context.Context) error { return c.Revoke(ctx, peer, &identity.SignedRevocation{}) },
		"a delete token": func(ctx context.Context) error {
			_, err := c.Delete(ctx, peer, &DeleteToken{})
			return err
		},
		"a tombstone taken away": func(ctx context.Context) error { return c.Undelete(ctx, peer, si) },
		"the list of a member's objects": func(ctx context.Context) error {
			_, err := c.List(ctx, peer)
			return err
		},
	}
	for what, ask := range asks {
		for _, want := range []error{context.DeadlineExceeded, context.Canceled} {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			if want == context.Canceled {
				time.AfterFunc(100*time.Millisecond, cancel)
			}
			ended := make(chan error, 1)
			start := time.Now()
			go func() { ended <- ask(ctx) }()
			select {
			case err := <-ended:
				if !errors.Is(err, want) {
					t.Fatalf("%s, from a server that never answers: %v, want %v", what, err, want)
				}
				if silent := errors.Is(err, ErrSilent); silent != (want == context.DeadlineExceeded) {
					t.Fatalf("%s, from a server that never answers, ended with %v: silent is %v", what, err, silent)
				}
				if waited := time.Since(start); waited < 90*time.Millisecond {
					t.Fatalf("%s was given up after %v", what, waited)
				}
			case <-time.After(20 * time.Second):
				t.Fatalf("%s is still waited for 20 s after its context ended", what)
			}
			cancel()
		}
	}
	// Each of the requests was let go of.
	for i, st := range opened {
		select {
		case <-st.cancel:
		default:
			t.Fatalf("request %d of %d was not let go of", i, len(opened))
		}
	}
	// An answer that came is not lost to a context that ends later.
	var answer bytes.Buffer
	if err := writeMsg(&answer, Response{Status: StatusOK, Segments: 1, Hashes: make([]object.Hash, 1)}); err != nil {
		t.Fatal(err)
	}
	st := &slow{cancel: make(chan struct{}), pieces: [][]byte{answer.Bytes(), []byte("block")}}
	c = NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
	ctx, cancel := context.WithCancel(context.Background())
	ss, err := c.OpenShare(ctx, peer, owner, si, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if b, err := ss.Next(5); err != nil || string(b) != "block" {
		t.Fatalf("a block after the context of the request ended: %q, %v", b, err)
	}
	ss.Close()
}

// A read of a block gives up when nothing arrives for the wait it was
// given, and not while the block is arriving, however slowly: the wait
// bounds a silence, not a block.
func TestABlockIsWaitedForWhileItArrives(t *testing.T) {
	var answer bytes.Buffer
	if err := writeMsg(&answer, Response{Status: StatusOK, Segments: 2, Hashes: make([]object.Hash, 2)}); err != nil {
		t.Fatal(err)
	}
	// The wait is twenty times the silence between two pieces, for a
	// machine that is slow to wake a timer, and shorter than the block
	// takes to arrive.
	const every, idle = 100 * time.Millisecond, 2 * time.Second
	block := bytes.Repeat([]byte{7}, 2500)
	st := &slow{every: every, cancel: make(chan struct{})}
	st.pieces = append(st.pieces, answer.Bytes())
	// The first block in 25 pieces, 2.5 s in all; of the second, half.
	for i := 0; i < 25; i++ {
		st.pieces = append(st.pieces, block[i*100:(i+1)*100])
	}
	st.pieces = append(st.pieces, block[:1250])
	c := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
	ss, err := c.OpenShare(context.Background(), identity.Key{1}, identity.Key{2}, object.StorageIndex{3}, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	ss.Idle = idle
	start := time.Now()
	b, err := ss.Next(len(block))
	if err != nil || !bytes.Equal(b, block) {
		t.Fatalf("a block that took %v to arrive, a piece every %v, with a wait of %v: %v", time.Since(start), every, idle, err)
	}
	start = time.Now()
	ended := make(chan error, 1)
	go func() {
		_, err := ss.Next(len(block))
		ended <- err
	}()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("half a block was taken for one")
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("a block that stopped arriving is still waited for after 30 s; the wait given is %v", idle)
	}
	if waited := time.Since(start); waited < idle {
		t.Fatalf("a block that stopped arriving was waited for %v only", waited)
	}
}

// A block a source is asked for alone, which is how a repair by the
// owner reads, is not waited for without end either: not by a server
// that stops in the middle of it, and not once the reader's context has
// ended.
func TestABlockAskedForAloneIsNotWaitedForWithoutEnd(t *testing.T) {
	var answer bytes.Buffer
	if err := writeMsg(&answer, Response{Status: StatusOK, Segments: 1, Hashes: make([]object.Hash, 1)}); err != nil {
		t.Fatal(err)
	}
	geom := (&object.Descriptor{Size: 1000, K: 1, N: 1, SegmentSize: 4096}).Geometry()
	size := geom.BlockSize(0)
	for _, cancelled := range []bool{false, true} {
		// The answer, half of the block, and nothing after it.
		st := &slow{every: 10 * time.Millisecond, cancel: make(chan struct{}), pieces: [][]byte{append([]byte(nil), answer.Bytes()...), make([]byte, size/2)}}
		c := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
		wait := 200 * time.Millisecond
		if cancelled {
			wait = time.Hour
		}
		ctx, cancel := context.WithCancel(context.Background())
		srcs, release, err := Sources(ctx, wait, []Source{{Share: 0, Client: c, Peer: identity.Key{1}, Owner: identity.Key{2}, StorageIndex: object.StorageIndex{3}, Geometry: geom, Hashes: make([]object.Hash, 1)}})
		if err != nil || len(srcs) != 1 {
			t.Fatal(err)
		}
		if cancelled {
			time.AfterFunc(200*time.Millisecond, cancel)
		}
		ended := make(chan error, 1)
		go func() {
			_, err := srcs[0].Read(ctx, 0)
			ended <- err
		}()
		select {
		case err := <-ended:
			if err == nil {
				t.Fatal("half a block was taken for one")
			}
		case <-time.After(20 * time.Second):
			t.Fatalf("a block asked for alone is still waited for after 20 s (context cancelled: %v)", cancelled)
		}
		cancel()
		release()
		select {
		case <-st.cancel:
		default:
			t.Fatal("the request was not let go of")
		}
	}
}

// What a decoder does with the sources of an object: primed, a source
// reads its segments over one request; asked for one block without being
// primed, or out of order, it makes a request for that block; one whose
// request failed fails at once until it is primed again.
func TestSourcesReadAheadOverOneRequest(t *testing.T) {
	w := newWorld(t)
	c, ctx, n := counted(t, w, w.server, w.server.dev.ID())
	peer := w.server.dev.ID()
	o := held(t, w, c, ctx, 4*8192+100, 2)
	si, geom := o.sd.Descriptor.StorageIndex, o.sd.Descriptor.Geometry()
	share := func(n int) Source {
		return Source{Share: n, Client: c, Peer: peer, Owner: w.server.key, StorageIndex: si, Geometry: geom}
	}
	n.Store(0)

	// The hash lists that are not given are asked for; a share that is
	// not there is left out.
	gone := share(1)
	gone.StorageIndex = object.StorageIndex{9}
	srcs, release, err := Sources(ctx, 10*time.Second, []Source{share(0), gone, share(2)})
	if err != nil || len(srcs) != 2 || srcs[0].Share != 0 || srcs[1].Share != 2 {
		t.Fatalf("sources: %v, %d", err, len(srcs))
	}
	if got := n.Swap(0); got != 3 {
		t.Fatalf("%d requests for three hash lists", got)
	}
	read := func(src object.Source, seg int, want []byte) {
		t.Helper()
		b, err := src.Read(ctx, seg)
		if err != nil || !bytes.Equal(b, want) {
			t.Fatalf("share %d segment %d: %v", src.Share, seg, err)
		}
	}
	// Not primed: a request for each block.
	read(srcs[0], 3, o.blocks[0][3])
	read(srcs[0], 1, o.blocks[0][1])
	if got := n.Swap(0); got != 2 {
		t.Fatalf("%d requests for two blocks of a source that was not primed", got)
	}
	// Primed: one request for the range, read in order.
	srcs[0].Prime(1, 5)
	srcs[1].Prime(1, 5)
	for seg := 1; seg < 5; seg++ {
		read(srcs[0], seg, o.blocks[0][seg])
		read(srcs[1], seg, o.blocks[2][seg])
	}
	if got := n.Swap(0); got != 2 {
		t.Fatalf("%d requests for eight blocks of two primed sources, want 2", got)
	}
	if _, err := srcs[0].Read(ctx, 5); err == nil {
		t.Fatal("a block past the range was read")
	}
	// Out of order: the block asked for, over a request of its own, and
	// the request that is open goes on from where it was.
	srcs[1].Prime(0, 5)
	read(srcs[1], 0, o.blocks[2][0])
	read(srcs[1], 3, o.blocks[2][3])
	read(srcs[1], 1, o.blocks[2][1])
	if got := n.Swap(0); got != 2 {
		t.Fatalf("%d requests, want 2: the range, and the block out of order", got)
	}
	// Primed with nothing to read: no request, and none for the whole
	// share, which is what a request with no end asks for.
	srcs[0].Prime(0, 0)
	if _, err := srcs[0].Read(ctx, 0); err == nil {
		t.Fatal("a block of an empty range was read")
	}
	if got := n.Swap(0); got != 0 {
		t.Fatalf("%d requests for an empty range", got)
	}
	release()
	// After the release no request runs. A source that was primed and
	// then released has at most the one block it had read ahead when the
	// release reached it: past that block a read says that the request
	// is over, and makes none of its own.
	srcs[1].Prime(0, 5)
	release()
	n.Store(0)
	seg := 0
	if b, err := srcs[1].Read(ctx, 0); err == nil {
		if !bytes.Equal(b, o.blocks[2][0]) {
			t.Fatal("the block a released source had read ahead is not the one asked for")
		}
		seg = 1
	}
	if _, err := srcs[1].Read(ctx, seg); err == nil {
		t.Fatal("a source that was released read past the block it had read ahead")
	}
	if got := n.Load(); got != 0 {
		t.Fatalf("%d requests from a source that was released", got)
	}
}

// A source whose request fails gives the failure at once at every read
// after it, in place of asking the server again for every segment, and
// reads again once it is primed again.
func TestASourceThatFailedIsNotAskedUntilPrimedAgain(t *testing.T) {
	w := newWorld(t)
	inner, ctx, _ := counted(t, w, w.server, w.server.dev.ID())
	peer := w.server.dev.ID()
	o := held(t, w, inner, ctx, 4*8192+100, 3)
	si, geom := o.sd.Descriptor.StorageIndex, o.sd.Descriptor.Geometry()
	// A client whose streams for blocks break after a number of bytes.
	var mu sync.Mutex
	limit, requests := 0, 0
	c := NewClient(func(ctx context.Context, p identity.Key) (wire.Stream, string, error) {
		st, path, err := inner.open(ctx, p)
		if err != nil {
			return nil, "", err
		}
		mu.Lock()
		defer mu.Unlock()
		requests++
		return &breaking{Stream: st, left: limit}, path, nil
	})
	srcs, release, err := Sources(ctx, 10*time.Second, []Source{{Share: 1, Client: c, Peer: peer, Owner: w.server.key, StorageIndex: si, Geometry: geom, Hashes: make([]object.Hash, 5)}})
	if err != nil || len(srcs) != 1 {
		t.Fatal(err)
	}
	defer release()
	src := srcs[0]
	// The request breaks inside its second block.
	mu.Lock()
	limit, requests = 400+geom.BlockSize(0)+geom.BlockSize(1)/2, 0
	mu.Unlock()
	src.Prime(0, 5)
	if b, err := src.Read(ctx, 0); err != nil || !bytes.Equal(b, o.blocks[1][0]) {
		t.Fatalf("the block before the break: %v", err)
	}
	for seg := 1; seg < 5; seg++ {
		if _, err := src.Read(ctx, seg); err == nil {
			t.Fatalf("segment %d was read from a request that broke", seg)
		}
	}
	mu.Lock()
	if requests != 1 {
		t.Fatalf("%d requests: a source that failed was asked again", requests)
	}
	limit = 0
	mu.Unlock()
	// Primed again from the segment the reader is at.
	src.Prime(1, 5)
	for seg := 1; seg < 5; seg++ {
		if b, err := src.Read(ctx, seg); err != nil || !bytes.Equal(b, o.blocks[1][seg]) {
			t.Fatalf("segment %d after the source was primed again: %v", seg, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 2 {
		t.Fatalf("%d requests, want 2", requests)
	}
}

// breaking is a stream that fails its reads after a number of bytes;
// zero for never.
type breaking struct {
	wire.Stream
	left int
}

func (b *breaking) Read(p []byte) (int, error) {
	if b.left == 0 {
		return b.Stream.Read(p)
	}
	if b.left < 0 {
		return 0, errors.New("the path went away")
	}
	if len(p) > b.left {
		p = p[:b.left]
	}
	n, err := b.Stream.Read(p)
	if b.left -= n; b.left == 0 {
		b.left = -1
	}
	return n, err
}

// A request that was opened for a source ahead of the decoder is read
// when the decoder wants the whole share, and let go of when it wants
// something else or nothing: none is left open.
func TestARequestOpenedAheadIsUsedOrLetGo(t *testing.T) {
	w := newWorld(t)
	c, _, n := counted(t, w, w.server, w.server.dev.ID())
	// Some six thousand requests, one after the other. On an emulated
	// machine they take about the minute that counted gives a test, and
	// on a slow day more. A request that was left open shows in the time
	// one request is given below, so the test as a whole has time to
	// spare.
	ctx, cancel := context.WithTimeout(w.ctx, 10*time.Minute)
	defer cancel()
	peer := w.server.dev.ID()
	o := held(t, w, c, ctx, 4*8192+100, 4)
	si, geom := o.sd.Descriptor.StorageIndex, o.sd.Descriptor.Geometry()
	ahead := func(share int) Source {
		t.Helper()
		octx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		st, err := c.OpenShare(octx, peer, w.server.key, si, uint8(share), 0, 0)
		if err != nil {
			t.Fatalf("a request for share %d: %v", share, err)
		}
		return Source{Share: share, Client: c, Peer: peer, Owner: w.server.key, StorageIndex: si, Geometry: geom, Hashes: st.Hashes, Opened: st}
	}
	// Used: the whole object decodes over the two requests that were
	// open, and no other is made.
	srcs, release, err := Sources(ctx, 10*time.Second, []Source{ahead(0), ahead(1)})
	if err != nil {
		t.Fatal(err)
	}
	n.Store(0)
	var out bytes.Buffer
	if err := object.Decode(ctx, &out, o.cap, &o.sd.Descriptor, &w.server.conv, srcs); err != nil || !bytes.Equal(out.Bytes(), o.data) {
		t.Fatalf("decode over requests opened ahead: %v", err)
	}
	release()
	if got := n.Swap(0); got != 0 {
		t.Fatalf("%d requests more than the two that were open", got)
	}
	// Not used, in every way: never primed, primed for a range, primed
	// for nothing, and a share whose hash list was never had.
	// Each way is gone through more often than a connection carries
	// streams at once: past a thousand requests left open the server
	// takes no more.
	const times = 1100
	for i := 0; i < times; i++ {
		var shares []Source
		switch i % 4 {
		case 0: // never primed
			shares = []Source{ahead(3)}
		case 1: // primed for a range
			shares = []Source{ahead(0)}
		case 2: // primed for nothing
			shares = []Source{ahead(1)}
		case 3: // its hash list was never had
			d := ahead(2)
			d.Hashes, d.StorageIndex = nil, object.StorageIndex{9}
			shares = []Source{d, ahead(3)}
		}
		for j := 0; j < 4; j++ {
			shares = append(shares, shares[0])
			shares[len(shares)-1].Opened = ahead(shares[0].Share).Opened
		}
		srcs, release, err := Sources(ctx, 10*time.Second, shares)
		switch i % 4 {
		case 1:
			for _, src := range srcs {
				src.Prime(1, 3)
				if blk, err := src.Read(ctx, 1); err != nil || !bytes.Equal(blk, o.blocks[0][1]) {
					t.Fatalf("a range from a source with a request open for the whole: %v", err)
				}
			}
		case 2:
			for _, src := range srcs {
				src.Prime(0, 0)
			}
		case 3:
			if err != nil || len(srcs) != 1 {
				t.Fatalf("sources with hash lists that were not had: %v, %d", err, len(srcs))
			}
		}
		release()
	}
	if _, err := c.Has(ctx, peer, w.server.key, si); err != nil {
		t.Fatalf("after %d requests opened ahead and not used: %v", times*5, err)
	}
}
