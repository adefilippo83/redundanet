package head

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

var t0 = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

func newHead(t *testing.T) (*Head, *engine.Fake) {
	t.Helper()
	var member, device identity.Key
	member[0], device[0] = 1, 2
	f := engine.NewFake(member, device, 2, 4)
	return New(Config{Engine: f, Member: member, Device: device, Now: func() time.Time { return t0 }}), f
}

// add is the change a backup run makes: one more snapshot.
func add(id string) func(*snapshot.Index) error {
	return func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: id, Started: t0, Finished: t0, Set: "home", Top: "top-of-" + id})
		return nil
	}
}

// own is this device's root as the servers return it.
func own(t *testing.T, f *engine.Fake) engine.RootView {
	t.Helper()
	roots, err := f.GetRoots(context.Background(), f.Member)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range roots.Views {
		if v.Device == f.Device {
			return v
		}
	}
	t.Fatal("the device has no root")
	return engine.RootView{}
}

func ids(x *snapshot.Index) string {
	var out []string
	for _, s := range x.Snapshots {
		out = append(out, s.ID)
	}
	return strings.Join(out, " ")
}

func TestADeviceWithNoRoot(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	x, named, err := h.Read(ctx)
	if err != nil || named || len(x.Snapshots) != 0 || x.Version != snapshot.IndexVersion || x.Device != f.Device.String() {
		t.Fatalf("a device that published nothing: %+v named=%v %v", x, named, err)
	}
	v, err := h.Publish(ctx, add("a"))
	if err != nil || v != 1 {
		t.Fatalf("the first root: version %d, %v", v, err)
	}
	x, named, err = h.Read(ctx)
	if err != nil || !named || ids(x) != "a" {
		t.Fatalf("after the first root: %q named=%v %v", ids(x), named, err)
	}
	if r := own(t, f); r.Root == nil || r.Root.IndexCap == "" || r.Root.Note != "" || !r.Root.WrittenAt.Equal(t0) {
		t.Fatalf("the first root: %+v", r.Root)
	}
}

// Two parts of the agent each read the index, worked for a while and
// published: the second used to publish its own copy and drop what the
// first had added. A change is made to the index as it is now.
func TestAChangeIsMadeToTheIndexAsItIsNow(t *testing.T) {
	h, _ := newHead(t)
	ctx := context.Background()
	if _, err := h.Publish(ctx, add("first")); err != nil {
		t.Fatal(err)
	}
	// Both look before either publishes.
	seenByBackup, _, err := h.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seenByConversion, _, err := h.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ids(seenByBackup) != "first" || ids(seenByConversion) != "first" {
		t.Fatalf("what each saw: %q, %q", ids(seenByBackup), ids(seenByConversion))
	}
	// The backup run adds its snapshot.
	if _, err := h.Publish(ctx, add("second")); err != nil {
		t.Fatal(err)
	}
	// The conversion puts a rewritten snapshot in the place of the one it
	// read, in whatever the index holds by now.
	if _, err := h.Publish(ctx, func(x *snapshot.Index) error {
		for i := range x.Snapshots {
			if s := &x.Snapshots[i]; s.ID == "first" && s.Top == "top-of-first" {
				s.Top = "converted"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	x, _, err := h.Read(ctx)
	if err != nil || ids(x) != "first second" || x.Snapshots[0].Top != "converted" || x.Snapshots[1].Top != "top-of-second" {
		t.Fatalf("after both: %+v %v", x.Snapshots, err)
	}
}

func TestChangesMadeAtTheSameMomentAreAllKept(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	const n = 24
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.Publish(ctx, add(fmt.Sprintf("s%02d", i)))
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	x, _, err := h.Read(ctx)
	if err != nil || len(x.Snapshots) != n {
		t.Fatalf("%d snapshots of %d: %v", len(x.Snapshots), n, err)
	}
	seen := map[string]bool{}
	for _, s := range x.Snapshots {
		seen[s.ID] = true
	}
	if len(seen) != n {
		t.Fatalf("%d different snapshots of %d", len(seen), n)
	}
	if v := own(t, f).Version; v != n {
		t.Fatalf("root version %d after %d changes", v, n)
	}
}

func TestTheNoteIsCarried(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	// Another build of the agent left a note in the root, and no index.
	const note = "what another build keeps here"
	if _, err := f.PutRoot(ctx, engine.Root{WrittenAt: t0, Note: note}); err != nil {
		t.Fatal(err)
	}
	if x, named, err := h.Read(ctx); err != nil || named || len(x.Snapshots) != 0 {
		t.Fatalf("a root with a note and no index: %+v named=%v %v", x, named, err)
	}
	for i, id := range []string{"a", "b", "c"} {
		if _, err := h.Publish(ctx, add(id)); err != nil {
			t.Fatal(err)
		}
		if r := own(t, f); r.Root == nil || r.Root.Note != note || r.Root.IndexCap == "" {
			t.Fatalf("after change %d the root carries %q", i+1, r.Root.Note)
		}
	}
	// A head made later, as after a restart, carries it too.
	var member, device identity.Key
	member[0], device[0] = 1, 2
	h2 := New(Config{Engine: f, Member: member, Device: device})
	if _, err := h2.Publish(ctx, add("d")); err != nil {
		t.Fatal(err)
	}
	if r := own(t, f); r.Root.Note != note {
		t.Fatalf("after a restart the root carries %q", r.Root.Note)
	}
	if x, _, err := h2.Read(ctx); err != nil || ids(x) != "a b c d" {
		t.Fatalf("the index: %q %v", ids(x), err)
	}
}

func TestNothingIsPublishedOverARootThatDoesNotOpen(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	if _, err := h.Publish(ctx, add("a")); err != nil {
		t.Fatal(err)
	}
	before, puts := own(t, f).Version, f.Puts
	f.SetUnopenable(f.Device)
	if _, _, err := h.Read(ctx); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("reading a root that does not open: %v", err)
	}
	ran := false
	v, err := h.Publish(ctx, func(x *snapshot.Index) error { ran = true; return add("b")(x) })
	if !errors.Is(err, ErrUnreadable) || v != 0 || ran {
		t.Fatalf("publishing over a root that does not open: version %d, change made %v, %v", v, ran, err)
	}
	if after := own(t, f).Version; after != before || f.Puts != puts {
		t.Fatalf("something was written: root %d then %d, %d uploads then %d", before, after, puts, f.Puts)
	}
}

func TestNothingIsBuiltOnAnUnsureReading(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if _, err := h.Publish(ctx, add(id)); err != nil {
			t.Fatal(err)
		}
	}
	before, puts := own(t, f).Version, f.Puts
	refused := func(why string) {
		t.Helper()
		if _, _, err := h.Read(ctx); !errors.Is(err, engine.ErrRootsUnsure) {
			t.Fatalf("reading %s: %v", why, err)
		}
		if v, err := h.Publish(ctx, add("c")); !errors.Is(err, engine.ErrRootsUnsure) || v != 0 {
			t.Fatalf("publishing %s: version %d, %v", why, v, err)
		}
	}
	f.RootsAnswered = 1 // of four servers; two are needed
	refused("on one answer of four")
	f.RootsAnswered = -1
	f.StaleRoot = true
	refused("on an older root than the one confirmed")
	f.StaleRoot = false
	if after := own(t, f).Version; after != before || f.Puts != puts {
		t.Fatalf("something was written: root %d then %d, %d uploads then %d", before, after, puts, f.Puts)
	}
	if _, err := h.Publish(ctx, add("c")); err != nil {
		t.Fatal(err)
	}
	if x, _, err := h.Read(ctx); err != nil || ids(x) != "a b c" {
		t.Fatalf("the index: %q %v", ids(x), err)
	}
}

func TestAChangeThatChangesNothingWritesNothing(t *testing.T) {
	h, f := newHead(t)
	ctx := context.Background()
	// On a device with no root yet, too.
	if v, err := h.Publish(ctx, func(*snapshot.Index) error { return nil }); err != nil || v != 0 || f.Puts != 0 {
		t.Fatalf("nothing changed on a new device: version %d, %d uploads, %v", v, f.Puts, err)
	}
	if _, err := h.Publish(ctx, add("a")); err != nil {
		t.Fatal(err)
	}
	before, puts := own(t, f).Version, f.Puts
	v, err := h.Publish(ctx, func(x *snapshot.Index) error {
		// A conversion whose snapshot retention let go meanwhile.
		for i := range x.Snapshots {
			if s := &x.Snapshots[i]; s.ID == "gone" {
				s.Top = "converted"
			}
		}
		return nil
	})
	if err != nil || v != before {
		t.Fatalf("a change that changed nothing: version %d, the root stands at %d, %v", v, before, err)
	}
	failed := errors.New("the change failed")
	if v, err := h.Publish(ctx, func(x *snapshot.Index) error { _ = add("b")(x); return failed }); !errors.Is(err, failed) || v != 0 {
		t.Fatalf("a change that failed: version %d, %v", v, err)
	}
	if after := own(t, f).Version; after != before || f.Puts != puts {
		t.Fatalf("something was written: root %d then %d, %d uploads then %d", before, after, puts, f.Puts)
	}
	if x, _, err := h.Read(ctx); err != nil || ids(x) != "a" {
		t.Fatalf("the index: %q %v", ids(x), err)
	}
}

// The rule the package stands for: nothing else in the module writes a
// device's root. The engine makes the record, the share protocol carries
// it and the store keeps it; whatever decides what a root says calls the
// head.
func TestOnlyTheHeadWritesARoot(t *testing.T) {
	module := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(module, "go.mod")); err != nil {
		t.Fatalf("the module's directory: %v", err)
	}
	may := map[string]bool{"internal/head": true, "internal/engine": true, "internal/shareproto": true}
	files := 0
	err := filepath.WalkDir(module, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		rel, err := filepath.Rel(module, path)
		if err != nil {
			return err
		}
		if dir := filepath.ToSlash(filepath.Dir(rel)); strings.Contains(string(b), ".PutRoot(") && !may[dir] {
			t.Errorf("%s writes a root; only internal/head does", filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("only %d source files were read; the walk is not looking at the module", files)
	}
}
