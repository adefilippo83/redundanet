package cleanup

import (
	"context"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
)

// An object the roots reference that a server holds under a delete token
// all the same, as a cleanup on another device leaves the objects of a
// backup run that had not published yet, is brought back. Once purged,
// nothing brings it back, and the run says so.
func TestCleanupBringsBackWhatTheRootsReference(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	a, b := []byte("alpha"), []byte("bravo")
	top := w.tree(map[string][]byte{"a.txt": a, "b.txt": b}, nil)
	w.f.AddRoot(w.device, engine.Root{WrittenAt: w.now, IndexCap: w.index(w.device, top)})
	ra, rb := w.put(a), w.put(b)
	if err := w.f.Delete(ctx, ra); err != nil {
		t.Fatal(err)
	}

	// A dry run counts it and brings nothing back.
	rep, err := w.run(true)
	if err != nil || rep.UnderToken != 1 || rep.BroughtBack != 0 || rep.Garbage != 0 || !w.f.Tombstoned(ra) {
		t.Fatalf("dry run: %+v %v", rep, err)
	}
	rep, err = w.run(false)
	if err != nil || rep.UnderToken != 1 || rep.BroughtBack != 1 || rep.Garbage != 0 || rep.Missing != 0 || w.f.Tombstoned(ra) {
		t.Fatalf("run: %+v %v", rep, err)
	}
	if h, _ := w.f.Check(ctx, ra); !h.Placed {
		t.Fatalf("a.txt's object after the run: %+v", h)
	}
	// The next run finds nothing to bring back.
	if rep, err = w.run(false); err != nil || rep.UnderToken != 0 || rep.BroughtBack != 0 {
		t.Fatalf("the next run: %+v %v", rep, err)
	}

	// Purged: held by no server, which no cleanup mends.
	w.f.Purge(rb)
	rep, err = w.run(false)
	if err != nil || rep.Missing != 1 || rep.UnderToken != 0 {
		t.Fatalf("after the purge: %+v %v", rep, err)
	}
}
