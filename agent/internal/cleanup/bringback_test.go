package cleanup

import (
	"context"
	"errors"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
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

// A root that does not read stops the cleanup, and nothing is deleted.
// What the member's other roots name is brought back all the same: a
// delete token runs out by the server's clock, and a root that does not
// read, whoever wrote it, must not keep one on an object that another
// root names until then.
func TestCleanupBringsBackBesideARootItCannotRead(t *testing.T) {
	for what, spoil := range map[string]func(w *world){
		"a root that does not open": func(w *world) {
			var other identity.Key
			other[0] = 9
			w.f.AddRoot(other, engine.Root{})
			w.f.SetUnopenable(other)
		},
		"a root whose index does not read": func(w *world) {
			var other identity.Key
			other[0] = 9
			var bogus object.ReadCap
			bogus.Size = 10
			w.f.AddRoot(other, engine.Root{WrittenAt: w.now, IndexCap: bogus.String()})
		},
		"a root whose note does not read": func(w *world) {
			var other identity.Key
			other[0] = 9
			w.f.AddRoot(other, engine.Root{WrittenAt: w.now, Note: "no note"})
		},
	} {
		t.Run(what, func(t *testing.T) {
			w := newWorld(t)
			ctx := context.Background()
			a := []byte("alpha")
			top := w.tree(map[string][]byte{"a.txt": a}, nil)
			w.f.AddRoot(w.device, engine.Root{WrittenAt: w.now, IndexCap: w.index(w.device, top)})
			ra := w.put(a)
			unreferenced := w.put([]byte("referenced by no root that reads"))
			if err := w.f.Delete(ctx, ra); err != nil {
				t.Fatal(err)
			}
			deletes := w.f.Deletes
			spoil(w)

			// A dry run stops the same way and brings nothing back.
			rep, err := w.run(true)
			if !errors.Is(err, ErrUnreadable) || rep.UnderToken != 1 || rep.BroughtBack != 0 || !w.f.Tombstoned(ra) {
				t.Fatalf("dry run: %+v %v", rep, err)
			}
			rep, err = w.run(false)
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("the cleanup went on beside what it could not read: %+v %v", rep, err)
			}
			if rep.UnderToken != 1 || rep.BroughtBack != 1 || w.f.Tombstoned(ra) {
				t.Fatalf("what the root that reads names was not brought back: %+v", rep)
			}
			if h, _ := w.f.Check(ctx, ra); !h.Placed {
				t.Fatalf("a.txt's object after the run: %+v", h)
			}
			if w.f.Deletes != deletes || w.f.Tombstoned(unreferenced) || rep.Garbage != 0 || rep.Tombstoned != 0 {
				t.Fatalf("something was deleted beside what could not be read: %+v, %d deletes", rep, w.f.Deletes-deletes)
			}
		})
	}
}
