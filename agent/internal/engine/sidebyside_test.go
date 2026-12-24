package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// watch sees every request an engine sends, by its kind and its server,
// and can hold the puts of an object at each step until all of them are
// there: a step that only shares sent side by side can pass together.
type watch struct {
	mu   sync.Mutex
	sent map[identity.Key]map[string]int

	// While together is not zero, every request of the kinds held (the
	// puts, unless expectOf names others) waits at each of its steps for
	// that many of them to be at the same step. alone is the step at
	// which one waited and the others did not come.
	together int
	held     map[string]bool
	met      map[string]*meeting
	alone    string

	// Streams opened, and those let go of on both halves.
	opened, released int
	// fault, when set, is asked before every read of a stream, and the
	// read fails with what it returns; with errSilent the read waits, as
	// for a server that never answers, until the stream is let go of.
	fault func(s *watched) error
}

var errSilent = errors.New("the server does not answer")

// kindHashes is a get that asks for a share's hash list and descriptor
// and no block; a get that asks for blocks is counted as TypeGet.
const kindHashes = "get hashes"

type meeting struct {
	n    int
	full chan struct{}
}

func (w *watch) saw(peer identity.Key, kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sent[peer] == nil {
		w.sent[peer] = map[string]int{}
	}
	w.sent[peer][kind]++
}

// count is the requests of a kind sent to a server, or to every server
// when none is named.
func (w *watch) count(kind string, peers ...identity.Key) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for peer, kinds := range w.sent {
		if len(peers) == 0 || peer == peers[0] {
			n += kinds[kind]
		}
	}
	return n
}

// expect holds the puts from now on, n at a step; n of zero lets them go.
func (w *watch) expect(n int) { w.expectOf(n, shareproto.TypePut) }

// expectOf holds the requests of the kinds named, n of them at a step.
func (w *watch) expectOf(n int, kinds ...string) {
	w.mu.Lock()
	w.together, w.met, w.alone, w.held = n, map[string]*meeting{}, "", map[string]bool{}
	for _, k := range kinds {
		w.held[k] = true
	}
	w.mu.Unlock()
}

// reset forgets the requests counted so far.
func (w *watch) reset() {
	w.mu.Lock()
	w.sent = map[identity.Key]map[string]int{}
	w.mu.Unlock()
}

// unreleased is how many streams were opened and not let go of.
func (w *watch) unreleased() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.opened - w.released
}

// steps is what the puts did together since expect, and the step one of
// them stood at alone, if any.
func (w *watch) steps() (together []string, alone string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for step, m := range w.met {
		together = append(together, fmt.Sprintf("%s by %d", step, m.n))
	}
	sort.Strings(together)
	return together, w.alone
}

func (w *watch) meet(kind, step string) {
	w.mu.Lock()
	if w.together == 0 || w.alone != "" || !w.held[kind] {
		w.mu.Unlock()
		return
	}
	m := w.met[step]
	if m == nil {
		m = &meeting{full: make(chan struct{})}
		w.met[step] = m
	}
	m.n++
	if m.n == w.together {
		close(m.full)
	}
	w.mu.Unlock()
	select {
	case <-m.full:
	case <-time.After(10 * time.Second):
		// The others did not come: whoever sends one share after the
		// other stands here. The first to give up lets everyone go.
		w.mu.Lock()
		if w.alone == "" {
			w.alone = step
		}
		w.mu.Unlock()
	}
}

// watchedRead is the most that one read of a watched stream takes.
const watchedRead = 16 << 10

type watched struct {
	wire.Stream
	w      *watch
	peer   identity.Key
	kind   string
	req    shareproto.Request
	writes int
	blocks int // a put's blocks written whole
	sent   int // bytes written of the block that is being written
	turns  int
	wrote  bool
	got    int // bytes read so far

	closed, cancelled bool
	gone              chan struct{} // closed when the read half is cancelled
}

// The first write of a stream is its request. What is written after it is
// a block, in pieces when it is a share's (see send in shareproto): the
// step is the block's first piece. A read after a write waits for an
// answer.
func (s *watched) Write(p []byte) (int, error) {
	if s.writes == 0 {
		if len(p) > 4 && identity.UnmarshalLenient(p[4:], &s.req) == nil {
			s.kind = s.req.Type
			if s.req.Type == shareproto.TypeGet && s.req.HashesOnly {
				s.kind = kindHashes
			}
			s.w.saw(s.peer, s.kind)
		}
	} else if d := s.req.Descriptor; d != nil && s.blocks < d.Descriptor.Geometry().Segments() {
		if s.sent == 0 {
			s.w.meet(s.kind, fmt.Sprintf("block %d", s.blocks+1))
		}
		if s.sent += len(p); s.sent >= d.Descriptor.Geometry().BlockSize(s.blocks) {
			s.blocks, s.sent = s.blocks+1, 0
		}
	} else {
		s.w.meet(s.kind, fmt.Sprintf("block %d", s.writes))
	}
	s.writes++
	s.wrote = true
	return s.Stream.Write(p)
}

func (s *watched) Read(p []byte) (int, error) {
	if s.wrote {
		s.wrote = false
		s.turns++
		s.w.meet(s.kind, fmt.Sprintf("answer %d", s.turns))
	}
	s.w.mu.Lock()
	fault := s.w.fault
	s.w.mu.Unlock()
	if fault != nil {
		if err := fault(s); err == errSilent {
			<-s.gone
			return 0, err
		} else if err != nil {
			return 0, err
		}
	}
	// A read takes a little at a time. A stream gives all that waits on
	// it, which is a whole block when the reader was slow, and a fault
	// that goes by how much was read would then meet the stream a block
	// later than it means to.
	if len(p) > watchedRead {
		p = p[:watchedRead]
	}
	n, err := s.Stream.Read(p)
	s.got += n
	return n, err
}

// A stream is let go of when its read half is cancelled and its write
// half closed: anything less leaves it open on one end.
func (s *watched) Close() error {
	s.let(&s.closed)
	return s.Stream.Close()
}

func (s *watched) CancelRead(code quic.StreamErrorCode) {
	s.let(&s.cancelled)
	s.Stream.CancelRead(code)
}

func (s *watched) let(half *bool) {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	was := s.closed && s.cancelled
	if half == &s.cancelled && !s.cancelled {
		close(s.gone)
	}
	*half = true
	if !was && s.closed && s.cancelled {
		s.w.released++
	}
}

// watchedEngine is engineFor with every stream of the engine watched.
func (g *grid) watchedEngine(t *testing.T, m *member) (*Native, *watch) {
	t.Helper()
	return g.watchedEngineWithin(t, m, 30*time.Second)
}

// watchedEngineWithin is watchedEngine with the wait the engine gives a
// server for an operation.
func (g *grid) watchedEngineWithin(t *testing.T, m *member, timeout time.Duration) (*Native, *watch) {
	t.Helper()
	laptop := deviceOf(t, m.seed, identity.RoleClient)
	ep := g.endpoint(t, laptop, nil)
	for dev := range g.servers {
		ep.Connect(dev)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &watch{sent: map[identity.Key]map[string]int{}}
	open := func(ctx context.Context, peer identity.Key) (wire.Stream, string, error) {
		st, path, err := ep.OpenStream(ctx, peer)
		if err != nil {
			return nil, "", err
		}
		w.mu.Lock()
		w.opened++
		w.mu.Unlock()
		return &watched{Stream: st, w: w, peer: peer, gone: make(chan struct{})}, path, nil
	}
	e, err := New(Config{Network: "testnet", Member: m.key, Secret: m.seed.Secret(), Device: laptop.dev, Cert: laptop.cert,
		Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(open), DB: db, SpoolDir: t.TempDir(), Timeout: timeout, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	return e, w
}

// The four shares of an object are opened, sent and closed side by side.
// Every put is held at each of its steps until four puts are at that
// step: an engine that sends one share after the other never gets four
// there, and the test says at which step it stood alone.
func TestTheSharesOfAnObjectLeaveSideBySide(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// Three segments and a little: begun together, each segment's four
	// blocks together, and the four answers at the end.
	large := pattern(3*object.DefaultSegmentSize+9, 11)
	w.expect(4)
	rc, err := e.Put(ctx, bytes.NewReader(large), int64(len(large)))
	together, alone := w.steps()
	w.expect(0)
	if err != nil {
		t.Fatal(err)
	}
	if alone != "" {
		t.Fatalf("a share of an object of four segments was at %q without the other three; together: %v", alone, together)
	}
	if want := []string{"answer 1 by 4", "answer 2 by 4", "block 1 by 4", "block 2 by 4", "block 3 by 4", "block 4 by 4"}; fmt.Sprint(together) != fmt.Sprint(want) {
		t.Fatalf("the puts of an object of four segments did %v together, not %v", together, want)
	}
	if n := w.count(shareproto.TypePut); n != 4 {
		t.Fatalf("%d puts for four shares", n)
	}
	var out bytes.Buffer
	if h, err := e.Check(ctx, rc); err != nil || !h.Placed {
		t.Fatalf("the large object is not placed: %+v %v", h, err)
	}
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), large) {
		t.Fatalf("the large object does not read back: %v", err)
	}

	// One segment: each share's block leaves with its request, and the
	// four go together before any answer is read.
	small := pattern(3000, 12)
	w.expect(4)
	rc, err = e.Put(ctx, bytes.NewReader(small), int64(len(small)))
	together, alone = w.steps()
	w.expect(0)
	if err != nil {
		t.Fatal(err)
	}
	if alone != "" {
		t.Fatalf("a share of an object of one segment was at %q without the other three; together: %v", alone, together)
	}
	if want := []string{"answer 1 by 4", "block 1 by 4"}; fmt.Sprint(together) != fmt.Sprint(want) {
		t.Fatalf("the puts of an object of one segment did %v together, not %v", together, want)
	}
	if n := w.count(shareproto.TypePut); n != 8 {
		t.Fatalf("%d puts for the four shares of the second object", n-4)
	}
	out.Reset()
	if h, err := e.Check(ctx, rc); err != nil || !h.Placed {
		t.Fatalf("the small object is not placed: %+v %v", h, err)
	}
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), small) {
		t.Fatalf("the small object does not read back: %v", err)
	}
}

// A backup asks with Has and stores with Put: the servers are asked what
// they hold of the object once, not once for each.
func TestPutDoesNotAskWhatHasJustLearned(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	servers := len(g.servers)
	store := func(data []byte, between time.Duration) {
		t.Helper()
		if _, ok, err := e.Has(ctx, object.Sum(data), int64(len(data))); err != nil || ok {
			t.Fatalf("has of bytes never stored: %v %v", ok, err)
		}
		g.advance(between)
		rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if h, err := e.Check(ctx, rc); err != nil || !h.Placed {
			t.Fatalf("not placed: %+v %v", h, err)
		}
	}
	asked := func() int { return w.count(shareproto.TypeHas) }

	// Has asks every server; the Put that follows does not. The check
	// after it asks again, which is a question of its own.
	before := asked()
	store(pattern(4000, 21), 0)
	if n := asked() - before; n != 2*servers {
		t.Fatalf("has, put and check of a small object asked %d times, want %d: one question by has, none by put, one by check", n, 2*servers)
	}
	if len(e.answers) != 0 {
		t.Fatalf("%d answers are still kept after the put that took its own", len(e.answers))
	}
	before = asked()
	store(pattern(object.DefaultSegmentSize+4000, 22), answerHolds-time.Second)
	if n := asked() - before; n != 2*servers {
		t.Fatalf("with an answer almost too old the servers were asked %d times, want %d", n, 2*servers)
	}
	// An answer that is too old is not built on: Put asks for itself.
	before = asked()
	store(pattern(4000, 23), answerHolds)
	if n := asked() - before; n != 3*servers {
		t.Fatalf("with an answer too old the servers were asked %d times, want %d", n, 3*servers)
	}
	// So does a Put that no Has came before.
	before = asked()
	data := pattern(4000, 24)
	if _, err := e.Put(ctx, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	if n := asked() - before; n != servers {
		t.Fatalf("a put alone asked %d times, want %d", n, servers)
	}

	// An answer is for the servers that gave it, and is taken once.
	si := object.StorageIndex{1, 2, 3}
	a, b := []server{{Device: alice.dev.ID(), Member: "alice"}}, []server{{Device: alice.dev.ID(), Member: "bob"}}
	pres := &presence{}
	e.answer(si, a, pres)
	if e.answered(si, b) != nil {
		t.Fatal("an answer of other servers was taken")
	}
	e.answer(si, a, pres)
	if e.answered(si, a) != pres || e.answered(si, a) != nil {
		t.Fatal("an answer is given once to the servers it came from")
	}
	// A Has whose Put never comes leaves an answer that is dropped when
	// it is too old and room is wanted, and never more than a bound.
	for i := 0; i < 2*answersKept; i++ {
		e.answer(object.StorageIndex{9, byte(i >> 8), byte(i)}, a, pres)
	}
	if len(e.answers) != answersKept {
		t.Fatalf("%d answers kept, the bound is %d", len(e.answers), answersKept)
	}
	g.advance(answerHolds)
	e.answer(si, a, pres)
	if len(e.answers) != 1 || e.answered(si, a) != pres {
		t.Fatalf("%d answers kept after the old ones were due to go", len(e.answers))
	}
}

// A server that refuses a share because the owner is at its cap there
// refuses the next object too. It is left out of the offers for a while,
// so that each object does not pay for the refusal with a second pass,
// and offered again after. It is left out for shares as large as the one
// it refused and larger: a smaller one it may have room for, and is
// offered.
func TestAServerThatRefusedForItsOwnReasonIsLeftOutForAWhile(t *testing.T) {
	g, alice, bob := newGrid(t)
	full := bob.dev.ID()
	g.servers[full].pol.mu.Lock()
	g.servers[full].pol.caps[alice.key] = 0
	g.servers[full].pol.mu.Unlock()
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	put := func(data []byte) {
		t.Helper()
		rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if h, err := e.Check(ctx, rc); err != nil || !h.Placed || h.Servers != 1 || len(h.Holders[alice.dev.ID()]) != 4 {
			t.Fatalf("every share must be on the server with room: %+v %v", h, err)
		}
	}
	offered := func() int { return w.count(shareproto.TypePut, full) }
	const huge = int64(1) << 40

	if e.refusing(full, huge) {
		t.Fatal("a server is left out before it refused anything")
	}
	put(pattern(3000, 31))
	if offered() != 2 || !e.refusing(full, huge) {
		t.Fatalf("the full server was offered %d shares of the first object and is left out: %v", offered(), e.refusing(full, huge))
	}
	// The next objects as large or larger, of one segment and of two, are
	// not offered to it: each is stored in one pass.
	put(pattern(3000, 32))
	put(pattern(object.DefaultSegmentSize+10, 33))
	if offered() != 2 {
		t.Fatalf("the full server was offered %d shares more within the minute", offered()-2)
	}
	if n := w.count(shareproto.TypePut, alice.dev.ID()); n != 4+4+4 {
		t.Fatalf("the server with room got %d puts for three objects, want 12: four each, in one pass after the first", n)
	}
	// A smaller object it might have room for: offered, refused here, and
	// from now on nothing that large is offered either.
	put(pattern(1000, 34))
	if offered() != 4 {
		t.Fatalf("the full server was offered %d shares of a smaller object, want 2", offered()-2)
	}
	put(pattern(2000, 35))
	put(pattern(1000, 36))
	if offered() != 4 {
		t.Fatalf("the full server was offered %d shares more of objects no smaller than the one it refused", offered()-4)
	}
	g.advance(refusalHolds - time.Second)
	put(pattern(3000, 37))
	if offered() != 4 {
		t.Fatal("the full server was offered a share a second before its time")
	}
	// After the minute it is offered again, refuses again, and is left
	// out again; and with room it takes its part.
	g.advance(time.Second)
	put(pattern(object.DefaultSegmentSize+10, 38))
	if offered() != 6 || !e.refusing(full, huge) {
		t.Fatalf("after the minute the full server was offered %d shares more and is left out: %v", offered()-4, e.refusing(full, huge))
	}
	g.servers[full].pol.mu.Lock()
	delete(g.servers[full].pol.caps, alice.key)
	g.servers[full].pol.mu.Unlock()
	g.advance(refusalHolds)
	data := pattern(3000, 39)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if h, err := e.Check(ctx, rc); err != nil || !h.Placed || h.Servers != 2 || e.refusing(full, huge) {
		t.Fatalf("with room again the server takes its part: %+v %v", h, err)
	}

	// What is remembered, by the reason: a cap is a matter of size, a
	// disk below its floor or away is not, and a refusal of the object is
	// not remembered at all.
	dev := identity.Key{7}
	no := func(status string) error { return &shareproto.StatusError{Status: status} }
	e.refused(dev, 500, no(shareproto.StatusQuota))
	if e.refusing(dev, 499) || !e.refusing(dev, 500) || !e.refusing(dev, 501) {
		t.Fatal("a server at the owner's cap is left out for shares as large as the one it refused, and no smaller")
	}
	e.refused(dev, 900, no(shareproto.StatusQuota))
	if e.refusing(dev, 499) || !e.refusing(dev, 500) {
		t.Fatal("a second refusal, of a larger share, moved the mark")
	}
	e.refused(dev, 100, no(shareproto.StatusQuota))
	if e.refusing(dev, 99) || !e.refusing(dev, 100) {
		t.Fatal("a refusal of a smaller share did not lower the mark")
	}
	for _, status := range []string{shareproto.StatusNoSpace, shareproto.StatusUnavailable} {
		dev[1]++
		e.refused(dev, 500, no(status))
		if !e.refusing(dev, 1) {
			t.Fatalf("a server that answered %q is offered a small share", status)
		}
	}
	for _, status := range []string{shareproto.StatusDescriptor, shareproto.StatusRefused, shareproto.StatusTombstoned, shareproto.StatusBad, shareproto.StatusFailed} {
		dev[1]++
		e.refused(dev, 500, no(status))
		if e.refusing(dev, huge) {
			t.Fatalf("a server that answered %q is left out", status)
		}
	}
	dev[1]++
	e.refused(dev, 500, errors.New("the connection went away"))
	if e.refusing(dev, huge) {
		t.Fatal("a server is left out for an error that is not its answer")
	}
}

// A refusal that is about the object, here an index another member holds,
// says nothing of the next object: the server is not left out for it.
func TestARefusalOfOneObjectIsNotHeldAgainstTheServer(t *testing.T) {
	g, alice, bob := newGrid(t)
	e, w := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, taken := range [][]byte{pattern(900, 41), pattern(object.DefaultSegmentSize+33, 42)} {
		squatOn(t, g, bob, alice, taken)
		if _, err := e.Put(ctx, bytes.NewReader(taken), int64(len(taken))); !errors.Is(err, ErrNotEnoughServers) {
			t.Fatalf("put under an index another member holds: %v", err)
		}
		for dev := range g.servers {
			if e.refusing(dev, 1<<40) {
				t.Fatal("a server is left out for refusing one object")
			}
		}
	}
	before := w.count(shareproto.TypePut)
	data := pattern(900, 43)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if h, err := e.Check(ctx, rc); err != nil || !h.Placed || h.Servers != 2 {
		t.Fatalf("the next object: %+v %v", h, err)
	}
	if n := w.count(shareproto.TypePut) - before; n != 4 {
		t.Fatalf("the next object took %d puts, want four in one pass", n)
	}
}
