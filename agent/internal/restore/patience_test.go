package restore

import (
	"bytes"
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
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// away is an engine whose servers give no answer for a while: the first
// reads of an object fail with err, each after half of the object was
// written, as a read that lost its servers part of the way does.
type away struct {
	engine.Engine
	err error

	mu    sync.Mutex
	fails int            // how many reads of each object fail; under zero, all
	only  map[string]int // the same for these objects only, by capability
	tries map[string]int
}

func newAway(e engine.Engine, err error, fails int) *away {
	return &away{Engine: e, err: err, fails: fails, tries: map[string]int{}}
}

func (a *away) Get(ctx context.Context, rc object.ReadCap, out io.Writer, rng *engine.Range) error {
	c := rc.String()
	a.mu.Lock()
	a.tries[c]++
	try, fails := a.tries[c], a.fails
	if a.only != nil {
		fails = a.only[c]
	}
	a.mu.Unlock()
	if fails >= 0 && try > fails {
		return a.Engine.Get(ctx, rc, out, rng)
	}
	var whole bytes.Buffer
	if err := a.Engine.Get(ctx, rc, &whole, rng); err != nil {
		return err
	}
	if _, err := out.Write(whole.Bytes()[:whole.Len()/2]); err != nil {
		return err
	}
	return fmt.Errorf("%w: %w", engine.ErrNotReadable, a.err)
}

func (a *away) most() (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.tries {
		n = max(n, t)
	}
	return n
}

// pauses sets how long a read waits before each further try, for one test.
func pauses(t *testing.T, each ...time.Duration) {
	was := readPauses
	readPauses = each
	t.Cleanup(func() { readPauses = was })
}

// tree is a snapshot of a folder with files of their own, a folder below
// it and a file kept in its listing, and what a restore of it holds.
func awayTree(t *testing.T, f *flights) (*snapshot.Snapshot, map[string]string) {
	t.Helper()
	want := map[string]string{"tiny": "kept in the listing"}
	var top, low []snapshot.Entry
	for i := 0; i < 6; i++ {
		name, content := fmt.Sprintf("f%d", i), strings.Repeat(fmt.Sprintf("file %d\n", i), 300+i)
		top, want[name] = append(top, f.stored(name, content)), content
	}
	for i := 0; i < 3; i++ {
		name, content := fmt.Sprintf("g%d", i), strings.Repeat(fmt.Sprintf("lower %d\n", i), 200+i)
		low, want["low/"+name] = append(low, f.stored(name, content)), content
	}
	top = append(top, file("tiny", "kept in the listing"), sub("low", dir(t, f.Engine, low...)))
	return &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, top...)))}, want
}

// A read that failed while a server gave no answer, or was out of reach,
// says nothing of the object: the laptop slept, the network was away for
// a moment. Up to 3.0.73 the file being read then was an exception. It is
// read again after a pause, from its beginning, and so is a listing: the
// restore is complete, every file whole.
func TestAReadThatWasNotAnsweredIsTriedAgain(t *testing.T) {
	pauses(t, 10*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond)
	for _, why := range []error{engine.ErrUnreachable, engine.ErrOutOfReach} {
		f := newFlights(t, fake())
		snap, want := awayTree(t, f)
		a := newAway(f, why, 2)
		_, target, _ := place(t)
		rep, err := Restore(context.Background(), a, snap, []string{"/src"}, target, Options{})
		if err != nil || len(rep.Exceptions) != 0 || rep.Files != int64(len(want)) {
			t.Fatalf("a restore whose every read failed twice with %q: %+v, %v", why, rep, err)
		}
		got := contents(t, target)
		for name, content := range want {
			if got[name] != content {
				t.Fatalf("%s was restored with %d bytes of its %d after two reads that stopped half way", name, len(got[name]), len(content))
			}
		}
		if a.most() != 3 {
			t.Fatalf("an object was read %d times; it failed twice", a.most())
		}
	}
}

// What a read fails with when its servers answered is not waited for: the
// object is not there, and it is an exception at once.
func TestAReadThatWasAnsweredIsNotTriedAgain(t *testing.T) {
	pauses(t, time.Hour)
	f := newFlights(t, fake())
	lost := f.stored("lost", strings.Repeat("gone\n", 300))
	f.lost[lost.Cap] = true
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, lost, f.stored("there", "still there"))))}
	_, target, _ := place(t)
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil || len(rep.Exceptions) != 1 || rep.Files != 1 {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	if f.gets[lost.Cap] != 1 {
		t.Fatalf("an object its servers do not have was read %d times", f.gets[lost.Cap])
	}
}

// The pauses are for a network that comes back. Where the servers stay
// away, waiting again for every file would stretch a restore by hours:
// once a read has used every pause, nothing else is waited for, and each
// file after it is an exception at its first failure.
func TestARestoreStopsWaitingWhereTheServersStayAway(t *testing.T) {
	pauses(t, 10*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond)
	atOnce(t, 1, 1<<20)
	f := newFlights(t, fake())
	var entries []snapshot.Entry
	for i := 0; i < 12; i++ {
		entries = append(entries, f.stored(fmt.Sprintf("f%02d", i), strings.Repeat("x", 400+i)))
	}
	listing := dir(t, f.Engine, entries...)
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", listing))}
	a := newAway(f, engine.ErrUnreachable, 0)
	a.only = map[string]int{}
	for _, en := range entries {
		a.only[en.Cap] = -1
	}
	_, target, _ := place(t)
	rep, err := Restore(context.Background(), a, snap, []string{"/src"}, target, Options{})
	if err != nil || rep.Files != 0 || len(rep.Exceptions) != len(entries) {
		t.Fatalf("a restore whose files' servers stay away: %+v, %v", rep, err)
	}
	// One file at a time here: the first used every pause, the others
	// were read once each.
	first, others := 0, 0
	for _, en := range entries {
		switch n := a.tries[en.Cap]; n {
		case len(readPauses) + 1:
			first++
		case 1:
			others++
		default:
			t.Fatalf("a file was read %d times", n)
		}
	}
	if first != 1 || others != len(entries)-1 {
		t.Fatalf("%d files used every pause and %d were read once; one is to wait and %d are not", first, others, len(entries)-1)
	}
	if left := names(t, target); len(left) != 0 {
		t.Fatalf("left in the folder: %v", left)
	}
}

// A restore that is stopped while a read waits ends then, not after the
// pause.
func TestAStoppedRestoreDoesNotWaitOutAPause(t *testing.T) {
	pauses(t, time.Hour)
	f := newFlights(t, fake())
	snap, _ := awayTree(t, f)
	a := newAway(f, engine.ErrUnreachable, -1)
	_, target, _ := place(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := Restore(ctx, a, snap, []string{"/src"}, target, Options{})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("a stopped restore ended with %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a stopped restore is still waiting for its pause 30 s on")
	}
}

// A restore test waits in the same way: a laptop that slept through a
// part of its test does not sign that files failed to come back.
func TestARestoreTestTriesAnUnansweredReadAgain(t *testing.T) {
	pauses(t, 10*time.Millisecond, 10*time.Millisecond, 10*time.Millisecond)
	w := newWalked(t)
	files := map[string]int{}
	for i := 0; i < 24; i++ {
		files[fmt.Sprintf("f%02d", i)] = 1000 + i
	}
	snap := w.set("docs", files)
	a := newAway(w.e, engine.ErrUnreachable, 1)
	v, err := Verify(context.Background(), a, snap, 20, w.at)
	if err != nil || v.Sampled != 20 || v.Verified != 20 || v.Compared != 20 || len(v.Failed) != 0 {
		t.Fatalf("the sample test: %+v, %v", v, err)
	}
	b := newAway(w.e, engine.ErrOutOfReach, 1)
	w.eng = b
	v, err = w.run(WalkOptions{Min: 100, For: time.Hour}, time.Second)
	if err != nil || v.Sampled != 24 || v.Verified != 24 || v.Compared != 24 || len(v.Failed) != 0 {
		t.Fatalf("the walking test: %+v, %v", v, err)
	}
	if a.most() != 2 || b.most() != 2 {
		t.Fatalf("objects were read %d and %d times; each failed once", a.most(), b.most())
	}
}

// A listing read for the page or a command is read once: nobody waits
// minutes for a folder to open.
func TestAListingForThePageIsReadOnce(t *testing.T) {
	pauses(t, time.Hour)
	e := fake()
	listing := dir(t, e, file("a", "b"))
	a := newAway(e, engine.ErrUnreachable, -1)
	if _, err := Directory(context.Background(), a, listing); !errors.Is(err, engine.ErrUnreachable) {
		t.Fatalf("a listing whose servers do not answer: %v", err)
	}
	if a.most() != 1 {
		t.Fatalf("the listing was read %d times", a.most())
	}
}
