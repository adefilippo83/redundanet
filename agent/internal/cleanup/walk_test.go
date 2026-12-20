package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// listed is a grid that knows which listings are read from it at the same
// time. A read of anything else, an index, goes straight through.
type listed struct {
	*engine.Fake
	t *testing.T

	mu    sync.Mutex
	dirs  map[string]bool // the listings a test watches
	gets  map[string]int
	now   int
	bytes int64
	most  int
	over  string // the first time two listings and more were over the walk's bytes together

	// What a test asks of it.
	meet int                      // the listings wait until so many are read at once, once
	met  chan struct{}            // closed then
	slow map[string]time.Duration // how long a read takes
	lost map[string]bool          // what the servers say they do not hold
	stay bool                     // the listings wait until their context ends
}

func (w *world) listed() *listed {
	return &listed{Fake: w.f, t: w.t, dirs: map[string]bool{}, gets: map[string]int{}, met: make(chan struct{}),
		slow: map[string]time.Duration{}, lost: map[string]bool{}}
}

func (l *listed) Get(ctx context.Context, rc object.ReadCap, out io.Writer, rng *engine.Range) error {
	c := rc.String()
	l.mu.Lock()
	l.gets[c]++
	watched, slow, lost := l.dirs[c], l.slow[c], l.lost[c]
	if watched {
		l.now++
		l.bytes += int64(rc.Size)
		l.most = max(l.most, l.now)
		if l.now > 1 && l.bytes > listingBytes && l.over == "" {
			l.over = fmt.Sprintf("%d listings of %d bytes together", l.now, l.bytes)
		}
		if l.meet > 0 && l.now == l.meet {
			select {
			case <-l.met:
			default:
				close(l.met)
			}
		}
	}
	l.mu.Unlock()
	if watched {
		defer func() {
			l.mu.Lock()
			l.now--
			l.bytes -= int64(rc.Size)
			l.mu.Unlock()
		}()
		if l.meet > 0 {
			select {
			case <-l.met:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Second):
				l.t.Errorf("%d listings were never read at the same time", l.meet)
				l.mu.Lock()
				select {
				case <-l.met:
				default:
					close(l.met) // said once: the others do not wait
				}
				l.mu.Unlock()
			}
		}
	}
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if lost {
		return engine.ErrNotReadable
	}
	l.mu.Lock()
	stay := watched && l.stay
	l.mu.Unlock()
	if stay {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Second):
			l.t.Error("a listing in flight was not told that the walk had ended")
			l.mu.Lock()
			l.stay = false // said once: the others do not wait
			l.mu.Unlock()
		}
	}
	return l.Fake.Get(ctx, rc, out, rng)
}

// folder stores a listing of n files of their own, and of the folders
// given, and has the grid watch it.
func (l *listed) folder(w *world, name string, n int, subs map[string]string) string {
	files := map[string][]byte{}
	for i := 0; i < n; i++ {
		files[fmt.Sprintf("f%03d", i)] = []byte(fmt.Sprintf("%s holds file %d", name, i))
	}
	c := w.tree(files, subs)
	l.dirs[c] = true
	return c
}

func (l *listed) run(w *world) (*Report, error) {
	return Run(context.Background(), Config{Grid: l, Member: w.member, Now: func() time.Time { return w.now }})
}

// The walk reads several listings at the same time, as many as the
// cleanup does anything at once and no more; each is read once, also one
// that several folders and several snapshots name; and the reachable set
// is what it was.
func TestTheWalkReadsSeveralListingsAtOnce(t *testing.T) {
	w := newWorld(t)
	l := w.listed()
	l.meet = 8
	// Forty folders of three files, half of them with a folder of two
	// below; a folder that twelve names of the top stand for; and the
	// same top in two snapshots, with another top beside it.
	shared := l.folder(w, "shared", 2, nil)
	subs := map[string]string{}
	for i := 0; i < 40; i++ {
		var below map[string]string
		if i%2 == 0 {
			below = map[string]string{"below": l.folder(w, fmt.Sprintf("below-%d", i), 2, nil)}
		}
		subs[fmt.Sprintf("folder-%02d", i)] = l.folder(w, fmt.Sprintf("folder-%d", i), 3, below)
	}
	for i := 0; i < 12; i++ {
		subs[fmt.Sprintf("same-%02d", i)] = shared
	}
	// The tops are read alone, each before what is below it: the grid
	// does not make them wait for others.
	top := w.tree(map[string][]byte{"in-the-top": []byte("a file of the top")}, subs)
	other := w.tree(map[string][]byte{"in-the-other": []byte("a file of the other top")}, map[string]string{"again": shared})
	if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top, other, top)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		w.put([]byte(fmt.Sprintf("nothing names this, %d", i)))
	}
	rep, err := l.run(w)
	// The index; 40 + 20 + 1 + 2 listings; 120 + 40 + 2 + 2 files.
	const listings, files = 63, 164
	if err != nil || rep.Reachable != 1+listings+files || rep.Garbage != 5 || rep.Tombstoned != 5 || w.f.Deletes != 5 {
		t.Fatalf("the run: %+v, %v; %d deletes", rep, err, w.f.Deletes)
	}
	if l.most != 8 {
		t.Fatalf("%d listings were read at once; a cleanup does 8 things at once", l.most)
	}
	l.dirs[top], l.dirs[other] = true, true
	if len(l.dirs) != listings {
		t.Fatalf("the test made %d listings", len(l.dirs))
	}
	for c := range l.dirs {
		if l.gets[c] != 1 {
			t.Fatalf("a listing was read %d times", l.gets[c])
		}
	}
}

// The listings in flight are bounded in bytes too: two that do not fit
// together are read one after the other, and one of more than the bound
// alone.
func TestALargeListingIsReadAlone(t *testing.T) {
	was := listingBytes
	listingBytes = 12_000
	defer func() { listingBytes = was }()
	w := newWorld(t)
	l := w.listed()
	subs := map[string]string{}
	sizes := map[string]int64{}
	for i, n := range []int{60, 61, 62, 200} {
		c := l.folder(w, fmt.Sprintf("large-%d", i), n, nil)
		rc, err := object.ParseReadCap(c)
		if err != nil {
			t.Fatal(err)
		}
		sizes[fmt.Sprint(n)] = int64(rc.Size)
		// Long enough to be read with another, were it let in beside it.
		l.slow[c] = 100 * time.Millisecond
		subs[fmt.Sprintf("large-%d", i)] = c
	}
	// The three are each more than half the bound, and the fourth more
	// than all of it.
	if sizes["60"] <= listingBytes/2 || sizes["62"] >= listingBytes || sizes["200"] <= listingBytes {
		t.Fatalf("the listings are %v bytes; the bound is %d", sizes, listingBytes)
	}
	for i := 0; i < 20; i++ {
		subs[fmt.Sprintf("small-%02d", i)] = l.folder(w, fmt.Sprintf("small-%d", i), 1, nil)
	}
	top := w.tree(nil, subs)
	if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
		t.Fatal(err)
	}
	rep, err := l.run(w)
	if err != nil || rep.Reachable != 2+24+60+61+62+200+20 {
		t.Fatalf("the run: %+v, %v", rep, err)
	}
	if l.over != "" {
		t.Fatalf("read at the same time: %s; the bound is %d bytes", l.over, listingBytes)
	}
}

// A listing that does not read stops the walk with the others in flight:
// no other is begun, the run says which snapshot it was, and nothing is
// deleted.
func TestAListingThatDoesNotReadStopsTheWalk(t *testing.T) {
	w := newWorld(t)
	l := w.listed()
	l.meet, l.stay = 8, true
	subs := map[string]string{}
	for i := 0; i < 60; i++ {
		subs[fmt.Sprintf("folder-%02d", i)] = l.folder(w, fmt.Sprintf("folder-%d", i), 2, nil)
	}
	top := w.tree(nil, subs)
	// The first the walk takes of them: the listings of a folder are
	// taken from the last.
	l.lost[subs["folder-59"]] = true
	if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		w.put([]byte(fmt.Sprintf("nothing names this, %d", i)))
	}
	rep, err := l.run(w)
	if !errors.Is(err, ErrUnreadable) || !errors.Is(err, engine.ErrNotReadable) || !strings.Contains(err.Error(), "snapshot a of device") {
		t.Fatalf("a run with a listing the servers do not hold: %v", err)
	}
	if rep == nil || rep.Error == "" || rep.Unanswered || rep.Tombstoned != 0 || w.f.Deletes != 0 {
		t.Fatalf("the report: %+v; %d deletes", rep, w.f.Deletes)
	}
	read := 0
	for c := range l.dirs {
		read += l.gets[c]
	}
	if read != 8 {
		t.Fatalf("%d listings were asked for; 8 were in flight when one did not read", read)
	}
}

// A cleanup that is stopped while it walks ends with that, and deletes
// nothing.
func TestAStoppedWalk(t *testing.T) {
	w := newWorld(t)
	l := w.listed()
	l.meet, l.stay = 8, true
	subs := map[string]string{}
	for i := 0; i < 30; i++ {
		subs[fmt.Sprintf("folder-%02d", i)] = l.folder(w, fmt.Sprintf("folder-%d", i), 2, nil)
	}
	top := w.tree(nil, subs)
	if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
		t.Fatal(err)
	}
	w.put([]byte("nothing names this"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-l.met
		cancel()
	}()
	rep, err := Run(ctx, Config{Grid: l, Member: w.member, Now: func() time.Time { return w.now }})
	if !errors.Is(err, context.Canceled) || rep == nil || rep.Tombstoned != 0 || w.f.Deletes != 0 {
		t.Fatalf("a stopped run: %+v, %v; %d deletes", rep, err, w.f.Deletes)
	}
	read := 0
	for c := range l.dirs {
		read += l.gets[c]
	}
	if read != 8 {
		t.Fatalf("%d listings were asked for; 8 were in flight when the run was stopped", read)
	}
}
