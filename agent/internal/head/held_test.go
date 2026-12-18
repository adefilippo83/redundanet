package head

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// reads is how often the roots were read.
func reads(f *engine.Fake) int {
	// The fake counts under its own lock, and a reading takes it.
	if _, err := f.GetRoots(context.Background(), f.Member); err != nil {
		panic(err)
	}
	return f.RootReads - 1
}

func TestAHeldHeadReadsTheRootOnce(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	if _, err := h.Publish(ctx, add("a")); err != nil {
		t.Fatal(err)
	}
	before := reads(f)
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(k.Index()); got != "a" {
		t.Fatalf("the index a held head begins with: %q", got)
	}
	for _, id := range []string{"b", "c"} {
		if _, err := h.Publish(ctx, add(id)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := k.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	x, named, err := h.Read(ctx)
	if err != nil || !named || ids(x) != "a b c" {
		t.Fatalf("the index of a held head: %q named=%v %v", ids(x), named, err)
	}
	if n := reads(f) - before - 1; n != 1 {
		t.Fatalf("a held head read the roots %d times for two changes, two commits and a look", n)
	}
	// What a held head gives out is a copy.
	x.Snapshots[0].ID = "changed"
	if got := ids(k.Index()); got != "a b c" {
		t.Fatalf("a caller changed the index the head keeps: %q", got)
	}
	// The servers hold what it holds.
	k.Release()
	if x, _, err := h.Read(ctx); err != nil || ids(x) != "a b c" {
		t.Fatalf("the index on the servers: %q %v", ids(x), err)
	}
}

func TestAHeldHeadCarriesTheNoteItFoundUntilItHasAKeeper(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	const found = "what the root carried"
	if _, err := f.PutRoot(ctx, engine.Root{WrittenAt: t0, Note: found}); err != nil {
		t.Fatal(err)
	}
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if k.Found() != found {
		t.Fatalf("the note found: %q", k.Found())
	}
	if _, err := h.Publish(ctx, add("a")); err != nil {
		t.Fatal(err)
	}
	if _, n, err := k.Commit(ctx); err != nil || n != len(found) {
		t.Fatalf("a commit without a keeper: %d bytes of note, %v", n, err)
	}
	if r := own(t, f); r.Root.Note != found {
		t.Fatalf("before a keeper was named the root carries %q", r.Root.Note)
	}
	note, told := "one", 0
	k.Keep(func() (string, error) { return note, nil }, func() { told++ })
	v, n, err := k.Commit(ctx)
	if err != nil || n != 3 {
		t.Fatalf("a commit: %d bytes of note, %v", n, err)
	}
	r := own(t, f)
	if r.Version != v || r.Root.Note != "one" || r.Root.IndexCap == "" {
		t.Fatalf("after a commit: version %d of %d, note %q, index %q", r.Version, v, r.Root.Note, r.Root.IndexCap)
	}
	if told != 0 {
		t.Fatal("the keeper was told of its own commit")
	}
	// A backup run's root carries the note as it is at that moment.
	note = "two"
	if _, err := h.Publish(ctx, add("b")); err != nil {
		t.Fatal(err)
	}
	if r := own(t, f); r.Root.Note != "two" {
		t.Fatalf("a backup run's root carries %q", r.Root.Note)
	}
	if told != 1 {
		t.Fatalf("the keeper was told %d times of one change another made", told)
	}
	// A keeper that cannot say the note stops the write.
	k.Keep(func() (string, error) { return "", errors.New("no note") }, nil)
	if _, err := h.Publish(ctx, add("c")); err == nil {
		t.Fatal("a root was written without its note")
	}
	if r := own(t, f); r.Root.Note != "two" {
		t.Fatalf("the root carries %q", r.Root.Note)
	}
}

func TestLettingGoDropsNoChangeThatWaits(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Hold(ctx); !errors.Is(err, ErrHeld) {
		t.Fatalf("a second keeper: %v", err)
	}
	k.Keep(func() (string, error) { return "the tail", nil }, nil)
	if _, _, err := k.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	k.Release()
	k.Release()
	if _, _, err := k.Commit(ctx); err == nil {
		t.Fatal("a commit through a head that was let go of")
	}
	if _, err := k.Fold(ctx, add("x"), nil); err == nil {
		t.Fatal("a fold through a head that was let go of")
	}
	// With the interface off the head reads the root for every change and
	// carries the note unread.
	before := reads(f)
	for _, id := range []string{"a", "b"} {
		if _, err := h.Publish(ctx, add(id)); err != nil {
			t.Fatal(err)
		}
	}
	if n := reads(f) - before - 1; n != 2 {
		t.Fatalf("%d readings of the roots for two changes", n)
	}
	if r := own(t, f); r.Root.Note != "the tail" {
		t.Fatalf("with the interface off the root carries %q", r.Root.Note)
	}
	// And the interface turned on again finds it.
	k2, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if k2.Found() != "the tail" || ids(k2.Index()) != "a b" {
		t.Fatalf("held again: note %q, index %q", k2.Found(), ids(k2.Index()))
	}
}

func TestAFoldCutsTheNoteInTheRootThatGainsItsSnapshot(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	note := "three changes"
	k.Keep(func() (string, error) { return note, nil }, func() { t.Error("the keeper was told of its own fold") })
	if _, _, err := k.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var said []bool
	cut := func() (func(bool), error) {
		was := note
		note = "one change"
		return func(ok bool) {
			said = append(said, ok)
			if !ok {
				note = was
			}
		}, nil
	}
	// A root that misses its majority: nothing has changed.
	f.RootFails = 1
	v, err := k.Fold(ctx, add("fold-1"), cut)
	if !errors.Is(err, engine.ErrQuorum) || v == 0 {
		t.Fatalf("a fold whose root missed its majority: version %d, %v", v, err)
	}
	if len(said) != 1 || said[0] || note != "three changes" || ids(k.Index()) != "" {
		t.Fatalf("after it: told %v, note %q, index %q", said, note, ids(k.Index()))
	}
	if r := own(t, f); r.Root.Note != "three changes" || r.Root.IndexCap != "" {
		t.Fatalf("the root that stands: note %q, index %q", r.Root.Note, r.Root.IndexCap)
	}
	// The same fold again.
	if _, err := k.Fold(ctx, add("fold-1"), cut); err != nil {
		t.Fatal(err)
	}
	r := own(t, f)
	if r.Root.Note != "one change" || r.Root.IndexCap == "" || ids(k.Index()) != "fold-1" || len(said) != 2 || !said[1] {
		t.Fatalf("after the fold: note %q, index %q, told %v", r.Root.Note, ids(k.Index()), said)
	}
	// A fold that leaves the index as it was still writes the root: the
	// note is not what it was.
	indexCap := r.Root.IndexCap
	note = "one change and another"
	if _, _, err := k.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	puts := f.Puts
	v, err = k.Fold(ctx, func(*snapshot.Index) error { return nil }, func() (func(bool), error) {
		note = ""
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := own(t, f); r.Version != v || r.Root.Note != "" || r.Root.IndexCap != indexCap || f.Puts != puts {
		t.Fatalf("a fold of the note alone: version %d of %d, note %q, same index %v, %d objects stored", r.Version, v, r.Root.Note, r.Root.IndexCap == indexCap, f.Puts-puts)
	}
	// A cut that fails writes nothing.
	note = "kept"
	if _, _, err := k.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	standing := own(t, f).Version
	if _, err := k.Fold(ctx, add("fold-2"), func() (func(bool), error) { return nil, errors.New("the tree is not the one it was") }); err == nil {
		t.Fatal("a fold went on after its cut failed")
	}
	if r := own(t, f); r.Version != standing || ids(k.Index()) != "fold-1" {
		t.Fatalf("after a cut that failed: version %d of %d, index %q", r.Version, standing, ids(k.Index()))
	}
}

// during is an engine that does something of the test's while an object
// is being stored.
type during struct {
	*engine.Fake
	put func()
}

func (d *during) Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error) {
	if d.put != nil {
		fn := d.put
		d.put = nil
		fn()
	}
	return d.Fake.Put(ctx, r, size)
}

func TestAChangeThatWaitsInTheNoteIsWrittenWhileAnIndexIsStored(t *testing.T) {
	_, f := newHead(t)
	d := &during{Fake: f}
	h := New(Config{Engine: d, Member: f.Member, Device: f.Device, Now: func() time.Time { return t0 }})
	ctx := context.Background()
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	note := "one"
	k.Keep(func() (string, error) { return note, nil }, nil)
	// A backup run's index is on its way to the servers, which takes as
	// long as an object takes. A change of a bucket does not wait for it.
	var beside uint64
	d.put = func() {
		note = "two"
		v, _, err := k.Commit(ctx)
		if err != nil {
			t.Error(err)
		}
		beside = v
		if r := own(t, f); r.Root.Note != "two" || r.Root.IndexCap != "" {
			t.Errorf("the root written beside: note %q, index %q", r.Root.Note, r.Root.IndexCap)
		}
	}
	v, err := h.Publish(ctx, add("backup"))
	if err != nil {
		t.Fatal(err)
	}
	if beside == 0 || v != beside+1 {
		t.Fatalf("the commit's root is version %d and the run's %d", beside, v)
	}
	if r := own(t, f); r.Root.Note != "two" || r.Root.IndexCap == "" || ids(k.Index()) != "backup" {
		t.Fatalf("the run's root: note %q, index %q", r.Root.Note, ids(k.Index()))
	}
	// A change that leaves the index as it was writes nothing.
	if got, err := h.Publish(ctx, func(*snapshot.Index) error { return nil }); err != nil || got != v {
		t.Fatalf("a change that changes nothing: version %d of %d, %v", got, v, err)
	}
	// Letting go while an index is on its way: the change is made again,
	// to the root as the servers hold it.
	d.put = func() { go k.Release() }
	if _, err := h.Publish(ctx, add("later")); err != nil {
		t.Fatal(err)
	}
	if x, _, err := h.Read(ctx); err != nil || ids(x) != "backup later" {
		t.Fatalf("the index after letting go in the middle of a change: %q %v", ids(x), err)
	}
	if r := own(t, f); r.Root.Note != "two" {
		t.Fatalf("the note after it: %q", r.Root.Note)
	}
}

func TestChangesCommitsAndFoldsAtTheSameMomentAreAllKept(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	k, err := h.Hold(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	waiting := 0
	k.Keep(func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		return string(rune('a' + waiting)), nil
	}, nil)
	const each = 8
	var wg sync.WaitGroup
	errs := make(chan error, 3*each)
	for i := 0; i < each; i++ {
		wg.Add(3)
		go func(i int) {
			defer wg.Done()
			_, err := h.Publish(ctx, add("backup-"+string(rune('a'+i))))
			errs <- err
		}(i)
		go func(i int) {
			defer wg.Done()
			_, err := k.Fold(ctx, add("fold-"+string(rune('a'+i))), func() (func(bool), error) {
				mu.Lock()
				waiting = 0
				mu.Unlock()
				return nil, nil
			})
			errs <- err
		}(i)
		go func() {
			defer wg.Done()
			mu.Lock()
			waiting++
			mu.Unlock()
			_, _, err := k.Commit(ctx)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := len(k.Index().Snapshots); n != 2*each {
		t.Fatalf("%d snapshots of %d", n, 2*each)
	}
	k.Release()
	x, _, err := h.Read(ctx)
	if err != nil || len(x.Snapshots) != 2*each {
		t.Fatalf("the servers hold %d snapshots of %d: %v", len(x.Snapshots), 2*each, err)
	}
	_ = f
}

func TestNothingIsHeldOverARootThatDoesNotOpenOrAnUnsureReading(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	if _, err := h.Publish(ctx, add("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Publish(ctx, add("b")); err != nil {
		t.Fatal(err)
	}
	f.StaleRoot = true
	if _, err := h.Hold(ctx); err == nil {
		t.Fatal("the head was held on a root older than the one this device confirmed")
	}
	f.StaleRoot = false
	f.SetUnopenable(f.Device)
	if _, err := h.Hold(ctx); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("held over a root that does not open: %v", err)
	}
	// Neither left the head held.
	if h.holder() != nil {
		t.Fatal("a failed hold left the head held")
	}
}
