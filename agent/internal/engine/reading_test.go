package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// stored puts data through an engine with no watch on it, so that a test
// of reading counts reads only.
func stored(t *testing.T, e *Native, data []byte) object.ReadCap {
	t.Helper()
	rc, err := e.Put(context.Background(), bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// storedOnBoth is stored for a test that reads with one of the grid's
// two servers silent: it fails unless each server holds two of the four
// shares, which is what such a read needs. A test that gives a server a
// short time stores first, with the time the other tests give, and sets
// the short one after: with two seconds from the start, a server that a
// busy machine kept from answering the store's first question in time
// was offered no share, the other held all four, and a read with that
// one silent had nothing to read. It failed so once on a Linux runner.
func (g *grid) storedOnBoth(t *testing.T, e *Native, data []byte) object.ReadCap {
	t.Helper()
	rc := stored(t, e, data)
	h, err := e.Check(context.Background(), rc)
	if err != nil {
		t.Fatal(err)
	}
	for dev := range g.servers {
		if len(h.Holders[dev]) != 2 {
			t.Fatalf("an object was stored with %d shares on a server, want two on each of the two: %v", len(h.Holders[dev]), h.Holders)
		}
	}
	return rc
}

// An object is read in two breaths, whatever its size: the servers are
// asked what they hold; then, at once, the two shares it is decoded from
// are asked for whole and the other two for their hash lists, with which
// the descriptor comes. Every request after the question is held until
// all four are waiting for their answer: an engine that asks one holder
// after the other, or for a block at a time, never gets four there.
func TestAnObjectIsReadInTwoBreaths(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	servers := len(g.servers)

	for _, size := range []int{3000, 3*object.DefaultSegmentSize + 9} {
		data := pattern(size, byte(size))
		rc := stored(t, e, data)
		w.reset()
		w.expectOf(4, shareproto.TypeGet, kindHashes)
		var out bytes.Buffer
		err := e.Get(ctx, rc, &out, nil)
		together, alone := w.steps()
		w.expectOf(0)
		if err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("%d bytes: %v (%d read)", size, err, out.Len())
		}
		if alone != "" {
			t.Fatalf("%d bytes: a request stood at %q without the other three; together: %v", size, alone, together)
		}
		if want := "[answer 1 by 4]"; fmt.Sprint(together) != want {
			t.Fatalf("%d bytes: the requests did %v together, want %s", size, together, want)
		}
		if has, hashes, gets := w.count(shareproto.TypeHas), w.count(kindHashes), w.count(shareproto.TypeGet); has != servers || hashes != 2 || gets != 2 {
			t.Fatalf("%d bytes: %d questions, %d requests for hashes, %d for blocks; want %d, 2 and 2", size, has, hashes, gets, servers)
		}
		if n := w.unreleased(); n != 0 {
			t.Fatalf("%d bytes: %d streams were not let go of", size, n)
		}
	}

	// A range is read in three: the segments wanted are known with the
	// descriptor, so the four hash lists are asked for first, together,
	// and then the two shares, each for those segments in one request.
	data := pattern(3*object.DefaultSegmentSize+9, 77)
	rc := stored(t, e, data)
	w.reset()
	w.expectOf(4, kindHashes)
	rng := &Range{Offset: object.DefaultSegmentSize - 5, Length: object.DefaultSegmentSize + 10}
	var out bytes.Buffer
	err := e.Get(ctx, rc, &out, rng)
	together, alone := w.steps()
	w.expectOf(0)
	if err != nil || !bytes.Equal(out.Bytes(), data[rng.Offset:rng.Offset+rng.Length]) {
		t.Fatalf("a range over three segments: %v (%d read)", err, out.Len())
	}
	if alone != "" || fmt.Sprint(together) != "[answer 1 by 4]" {
		t.Fatalf("the hash lists of a range were asked for %v together, alone at %q", together, alone)
	}
	if hashes, gets := w.count(kindHashes), w.count(shareproto.TypeGet); hashes != 4 || gets != 2 {
		t.Fatalf("a range over three segments took %d requests for hashes and %d for blocks; want 4 and 2", hashes, gets)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams of a range were not let go of", n)
	}
}

var errGone = errors.New("the path went away")

// blocksOf says a watched stream is a request for blocks of a share.
func blocksOf(s *watched, share uint8) bool {
	return s.kind == shareproto.TypeGet && s.req.Number == share
}

// A share whose stream breaks in the middle of an object is given up for
// that object, at once and for every segment after it, and a spare takes
// its place from the segment the read is at, over one request of its own.
func TestAShareThatBreaksIsReplacedFromWhereTheReadIs(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data := pattern(5*object.DefaultSegmentSize+100, 51)
	rc := stored(t, e, data)
	// Share 0 breaks a little into its third block.
	w.mu.Lock()
	w.fault = func(s *watched) error {
		if blocksOf(s, 0) && s.got > object.DefaultSegmentSize+object.DefaultSegmentSize/4 {
			return errGone
		}
		return nil
	}
	w.mu.Unlock()
	w.reset()
	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a read with one share breaking: %v (%d of %d bytes)", err, out.Len(), len(data))
	}
	if hashes, gets := w.count(kindHashes), w.count(shareproto.TypeGet); hashes != 2 || gets != 3 {
		t.Fatalf("%d requests for hashes and %d for blocks; want 2, and 3: the two shares and one spare from the third segment on", hashes, gets)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}
}

// A read whose every stream breaks at once, as when the path to the
// servers drops, asks again from the segment it was at and goes on: what
// it had written stays and nothing is written twice. When asking again
// fails too it ends, having tried once, with an error that says a server
// did not answer.
func TestAReadThatLostItsPathAsksAgain(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data := pattern(5*object.DefaultSegmentSize+100, 52)
	rc := stored(t, e, data)

	// The first request for blocks of every share breaks: those of the
	// two shares the read began with a little into their third block,
	// those of the spares as they begin.
	var mu sync.Mutex
	first := map[uint8]*watched{}
	w.mu.Lock()
	w.fault = func(s *watched) error {
		if s.kind != shareproto.TypeGet {
			return nil
		}
		mu.Lock()
		if first[s.req.Number] == nil {
			first[s.req.Number] = s
		}
		mine := first[s.req.Number] == s
		mu.Unlock()
		if !mine {
			return nil
		}
		if s.req.From == 0 && s.got <= object.DefaultSegmentSize+object.DefaultSegmentSize/4 {
			return nil
		}
		return errGone
	}
	w.mu.Unlock()
	w.reset()
	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a read whose path dropped once: %v (%d of %d bytes)", err, out.Len(), len(data))
	}
	if gets := w.count(shareproto.TypeGet); gets != 6 {
		t.Fatalf("%d requests for blocks; want 6: the two shares, the two spares, and the two shares again", gets)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}

	// A read that asked again and went on, and then ends for a reason of
	// its own, does not say a server did not answer: whoever reads would
	// wait and try it again for nothing.
	mu.Lock()
	first = map[uint8]*watched{}
	mu.Unlock()
	errFull := errors.New("the disk is full")
	written := 0
	err := e.Get(ctx, rc, writerFunc(func(p []byte) (int, error) {
		if written += len(p); written > 4*object.DefaultSegmentSize {
			return 0, errFull
		}
		return len(p), nil
	}), nil)
	if !errors.Is(err, errFull) || errors.Is(err, ErrUnreachable) {
		t.Fatalf("a read that asked again and then could not write: %v", err)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams of a read that could not write were not let go of", n)
	}

	// Every request for blocks breaks, from the third block on: the read
	// asks again once and ends.
	w.mu.Lock()
	w.fault = func(s *watched) error {
		if s.kind == shareproto.TypeGet && (s.req.From > 0 || s.got > object.DefaultSegmentSize+object.DefaultSegmentSize/4) {
			return errGone
		}
		return nil
	}
	w.mu.Unlock()
	w.reset()
	out.Reset()
	ended := make(chan error, 1)
	go func() { ended <- e.Get(ctx, rc, &out, nil) }()
	select {
	case err = <-ended:
	case <-time.After(60 * time.Second):
		t.Fatalf("a read whose path stayed down has not ended after a minute and %d requests for blocks", w.count(shareproto.TypeGet))
	}
	if !errors.Is(err, object.ErrNotEnoughShares) || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a read whose path stayed down: %v", err)
	}
	if !bytes.Equal(out.Bytes(), data[:2*object.DefaultSegmentSize]) {
		t.Fatalf("%d bytes were written before the read ended; the two segments it had are %d", out.Len(), 2*object.DefaultSegmentSize)
	}
	if gets := w.count(shareproto.TypeGet); gets != 8 {
		t.Fatalf("%d requests for blocks; want 8: four shares, and the four once more", gets)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}

	// A share that is not what its hash list says is not a lost path: the
	// spares serve, and nothing is asked again.
	w.mu.Lock()
	w.fault = nil
	w.mu.Unlock()
	if !lostPath([]error{errGone}) || !lostPath([]error{object.ErrCorrupt, errGone}) {
		t.Fatal("a failed stream is a lost path")
	}
	for _, errs := range [][]error{nil, {object.ErrCorrupt}, {&shareproto.StatusError{Status: shareproto.StatusNotFound}}, {context.Canceled}} {
		if lostPath(errs) {
			t.Fatalf("%v was taken for a lost path", errs)
		}
	}
}

// The question to the servers is asked once more when one that was asked
// did not answer and the object cannot be read without it; not when all
// answered and the object is not there.
func TestTheQuestionIsAskedAgainWhenAServerWasSilent(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	servers := len(g.servers)
	data := pattern(3000, 53)
	rc := stored(t, e, data)
	silent := func(n int) {
		var left atomic.Int64
		left.Store(int64(n))
		w.mu.Lock()
		w.fault = func(s *watched) error {
			if s.kind == shareproto.TypeHas && left.Add(-1) >= 0 {
				return errGone
			}
			return nil
		}
		w.mu.Unlock()
		w.reset()
	}

	// Every server silent at the first question: the second finds them.
	silent(servers)
	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a read whose first question got no answer: %v", err)
	}
	if n := w.count(shareproto.TypeHas); n != 2*servers {
		t.Fatalf("the servers were asked %d times, want %d: twice each", n, 2*servers)
	}
	// Silent at both: the read ends, and says why.
	silent(2 * servers)
	out.Reset()
	err := e.Get(ctx, rc, &out, nil)
	if !errors.Is(err, ErrNotReadable) || !errors.Is(err, ErrUnreachable) || out.Len() != 0 {
		t.Fatalf("a read whose servers stayed silent: %v", err)
	}
	if n := w.count(shareproto.TypeHas); n != 2*servers {
		t.Fatalf("the silent servers were asked %d times, want %d", n, 2*servers)
	}
	// One server silent and the object readable from the other: no
	// second question. In this grid a server holds two shares, which are
	// the two the object needs.
	silent(1)
	out.Reset()
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a read with one server silent: %v", err)
	}
	if n := w.count(shareproto.TypeHas); n != servers {
		t.Fatalf("with one server silent and enough shares on the other, the servers were asked %d times, want %d", n, servers)
	}
	// An object no server holds, all of them answering: asked once.
	silent(0)
	gone := rc
	gone.Key[0] ^= 1
	err = e.Get(ctx, gone, &out, nil)
	if !errors.Is(err, ErrNotReadable) || errors.Is(err, ErrUnreachable) {
		t.Fatalf("a read of an object that is not there: %v", err)
	}
	if n := w.count(shareproto.TypeHas); n != servers {
		t.Fatalf("the servers were asked %d times for an object none holds, want %d", n, servers)
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}
}

// The servers say what they hold, and the way to them goes before the
// descriptor comes, as it does when the network drops between the two
// breaths of a read: that is a read the servers did not answer, which is
// asked again and says so when it fails again. It ended as an object
// whose descriptor no server has, which nobody tries again: a restore
// lost the files it was reading when the network went.
func TestTheDescriptorIsAskedAgainWhenTheWayWent(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	servers := len(g.servers)
	data := pattern(3000, 58)
	rc := stored(t, e, data)
	// Every request for a share fails with why until the servers have
	// been asked what they hold more than questions times.
	failing := func(questions int, why error) {
		w.reset()
		w.mu.Lock()
		w.fault = func(s *watched) error {
			if (s.kind == shareproto.TypeGet || s.kind == kindHashes) && w.count(shareproto.TypeHas) <= questions*servers {
				return why
			}
			return nil
		}
		w.mu.Unlock()
	}
	for _, rng := range []*Range{nil, {Offset: 5, Length: 100}} {
		want := data
		if rng != nil {
			want = data[rng.Offset : rng.Offset+rng.Length]
		}
		// Gone after the first question and back at the second.
		failing(1, errGone)
		var out bytes.Buffer
		if err := e.Get(ctx, rc, &out, rng); err != nil || !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("a read whose way went after the first question (range %v): %v (%d read)", rng, err, out.Len())
		}
		if n := w.count(shareproto.TypeHas); n != 2*servers {
			t.Fatalf("the servers were asked %d times (range %v), want %d: twice each", n, rng, 2*servers)
		}
		// Gone for good: the read ends, and says the servers did not answer.
		failing(2, errGone)
		out.Reset()
		err := e.Get(ctx, rc, &out, rng)
		if !errors.Is(err, errNoDescriptor) || !errors.Is(err, ErrUnreachable) || out.Len() != 0 {
			t.Fatalf("a read whose way stayed gone (range %v): %v (%d read)", rng, err, out.Len())
		}
		if n := w.count(shareproto.TypeHas); n != 2*servers {
			t.Fatalf("the servers whose way stayed gone were asked %d times (range %v), want %d", n, rng, 2*servers)
		}
		// Servers that answer, and have no descriptor: asked once, and
		// not a read the servers did not answer.
		failing(2, &shareproto.StatusError{Status: shareproto.StatusNotFound})
		out.Reset()
		err = e.Get(ctx, rc, &out, rng)
		if !errors.Is(err, errNoDescriptor) || errors.Is(err, ErrUnreachable) || out.Len() != 0 {
			t.Fatalf("a read whose servers answered without the descriptor (range %v): %v (%d read)", rng, err, out.Len())
		}
		if n := w.count(shareproto.TypeHas); n != servers {
			t.Fatalf("servers that answered without the descriptor were asked %d times (range %v), want %d", n, rng, servers)
		}
	}
	w.mu.Lock()
	w.fault = nil
	w.mu.Unlock()

	// With one server away at the question the read has the two shares
	// of the other and no more. Both are opened, and the descriptor is
	// asked for beside the first and then of the second: the way going
	// under either of those two requests alone is the read's as well.
	hl, err := e.Check(ctx, rc)
	if err != nil || len(hl.Holders) != 2 {
		t.Fatalf("the object's holders: %v, %v", hl, err)
	}
	var keep, away identity.Key
	var held []uint8
	for dev, shares := range hl.Holders {
		if held == nil {
			keep, held = dev, append([]uint8(nil), shares...)
		} else {
			away = dev
		}
	}
	if len(held) != 2 {
		t.Fatalf("a server holds %d shares; the test means two", len(held))
	}
	if held[0] > held[1] {
		held[0], held[1] = held[1], held[0]
	}
	notThere := &shareproto.StatusError{Status: shareproto.StatusNotFound}
	for _, c := range []struct {
		what          string
		first, second error
	}{
		{"beside the share that was opened", errGone, notThere},
		{"of the holder asked after it", notThere, errGone},
	} {
		w.reset()
		w.mu.Lock()
		w.fault = func(s *watched) error {
			switch {
			case s.kind == shareproto.TypeHas && s.peer == away:
				return errGone
			case s.kind == kindHashes && s.peer == keep && s.req.Number == held[0]:
				return c.first
			case s.kind == kindHashes && s.peer == keep && s.req.Number == held[1]:
				return c.second
			}
			return nil
		}
		w.mu.Unlock()
		var out bytes.Buffer
		err := e.Get(ctx, rc, &out, nil)
		if !errors.Is(err, errNoDescriptor) || !errors.Is(err, ErrUnreachable) || out.Len() != 0 {
			t.Fatalf("the way went under the request for the descriptor %s: %v (%d read)", c.what, err, out.Len())
		}
		if hashes := w.count(kindHashes); hashes != 4 {
			t.Fatalf("the descriptor was asked for %d times %s; want 4: of both shares, and once more", hashes, c.what)
		}
	}
	w.mu.Lock()
	w.fault = nil
	w.mu.Unlock()
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}
}

// A server that takes requests for shares and never answers them, as one
// whose disk hangs does, holds a read for the wait a server is given and
// no longer: the shares come from the other server. Before, such a read
// never ended.
func TestAServerThatNeverAnswersDoesNotHoldARead(t *testing.T) {
	g, alice, _ := newGrid(t)
	// Stored with the time the other tests give a server; the three
	// seconds are set after it: see storedOnBoth.
	e, w := g.watchedEngineWithin(t, alice, 30*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	small, large := pattern(3000, 56), pattern(2*object.DefaultSegmentSize+7, 57)
	rcSmall, rcLarge := g.storedOnBoth(t, e, small), g.storedOnBoth(t, e, large)
	e.cfg.Timeout = 3 * time.Second
	for dev := range g.servers {
		// This server answers what it holds, and no request for a share.
		w.mu.Lock()
		w.fault = func(s *watched) error {
			if s.peer == dev && (s.kind == shareproto.TypeGet || s.kind == kindHashes) {
				return errSilent
			}
			return nil
		}
		w.mu.Unlock()
		for _, c := range []struct {
			rc   object.ReadCap
			rng  *Range
			want []byte
		}{{rcSmall, nil, small}, {rcLarge, nil, large}, {rcLarge, &Range{Offset: 5, Length: object.DefaultSegmentSize}, large[5 : 5+object.DefaultSegmentSize]}} {
			var out bytes.Buffer
			ended := make(chan error, 1)
			start := time.Now()
			go func() { ended <- e.Get(ctx, c.rc, &out, c.rng) }()
			select {
			case err := <-ended:
				if err != nil || !bytes.Equal(out.Bytes(), c.want) {
					t.Fatalf("a read of %d bytes with a server that never answers: %v (%d read) after %v", len(c.want), err, out.Len(), time.Since(start))
				}
			case <-time.After(60 * time.Second):
				t.Fatalf("a read of %d bytes is held by a server that never answers, a minute on; the server is given three seconds", len(c.want))
			}
		}
		if n := w.unreleased(); n != 0 {
			t.Fatalf("%d streams were not let go of", n)
		}
	}
}

// Reads let go of every stream they open, also the ones asked for ahead
// and not used: a connection carries a bounded number at once, and a
// stream left open by each read stopped every request after that many.
func TestReadsLetGoOfTheirStreams(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	small, large := pattern(3000, 54), pattern(2*object.DefaultSegmentSize+7, 55)
	rcSmall, rcLarge := stored(t, e, small), stored(t, e, large)
	var out bytes.Buffer
	for i := 0; i < 150; i++ {
		out.Reset()
		if err := e.Get(ctx, rcSmall, &out, nil); err != nil || !bytes.Equal(out.Bytes(), small) {
			t.Fatalf("read %d: %v", i, err)
		}
		// The first bytes of a larger object: its two shares are asked
		// for one segment of three.
		out.Reset()
		if err := e.Get(ctx, rcLarge, &out, &Range{Offset: 10, Length: 100}); err != nil || !bytes.Equal(out.Bytes(), large[10:110]) {
			t.Fatalf("range read %d: %v", i, err)
		}
		// A description opens nothing ahead.
		if i%50 == 0 {
			if _, err := e.Describe(ctx, rcLarge); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}
	// A read that is given up half way lets go too.
	for i := 0; i < 50; i++ {
		cctx, stop := context.WithCancel(ctx)
		err := e.Get(cctx, rcLarge, writerFunc(func(p []byte) (int, error) { stop(); return len(p), nil }), nil)
		stop()
		if err == nil {
			t.Fatal("a read cancelled after its first segment completed")
		}
	}
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams of reads given up were not let go of", n)
	}
	out.Reset()
	if err := e.Get(ctx, rcLarge, &out, nil); err != nil || !bytes.Equal(out.Bytes(), large) {
		t.Fatalf("a read after all of them: %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
