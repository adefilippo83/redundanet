package cleanup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// paged stores a folder of n files in pages, a page packed as an agent
// stores one, and answers what stands for the folder, every listing it
// is stored as and the files' objects.
func (w *world) paged(n int) (top string, listings, files []object.ReadCap) {
	w.t.Helper()
	var entries []snapshot.Entry
	for i := 0; i < n; i++ {
		rc := w.put([]byte(fmt.Sprintf("the file %d of a folder in pages", i)))
		files = append(files, rc)
		entries = append(entries, snapshot.Entry{Name: []byte(fmt.Sprintf("k%03d", i)), UTF8: true, Kind: snapshot.KindFile, Size: int64(rc.Size), Cap: rc.String(),
			Object: &snapshot.ObjectMeta{ETag: fmt.Sprintf("e%03d", i), Modified: w.now.UnixNano()}})
	}
	top, err := snapshot.WritePaged(snapshot.BucketEntryVersion, entries, func(bs [][]byte, pages bool) ([]string, error) {
		caps := make([]string, len(bs))
		for i, b := range bs {
			if pages {
				var err error
				if b, err = snapshot.Pack(b); err != nil {
					return nil, err
				}
			}
			rc := w.put(b)
			listings = append(listings, rc)
			caps[i] = rc.String()
		}
		return caps, nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return top, listings, files
}

// A folder kept in pages is walked page by page: what a page names is
// referenced, and so is every page.
func TestCleanupWalksAFolderInPages(t *testing.T) {
	defer snapshot.SetPageSize(2, 8)()
	w := newWorld(t)
	ctx := context.Background()
	folder, listings, files := w.paged(120)
	if len(listings) < 20 {
		t.Fatalf("the folder is stored as %d listings", len(listings))
	}
	top := w.tree(nil, map[string]string{"bucket": folder})
	if _, err := w.f.PutRoot(ctx, engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
		t.Fatal(err)
	}
	garbage := w.put([]byte("a page nothing names any more"))
	rep, err := w.run(false)
	// Reachable: the index, the top, the folder's listings and its files.
	if err != nil || rep.Reachable != 2+len(listings)+len(files) || rep.Garbage != 1 || rep.Tombstoned != 1 || !w.f.Tombstoned(garbage) {
		t.Fatalf("run: %+v %v, with %d listings and %d files", rep, err, len(listings), len(files))
	}
	for _, rc := range append(append([]object.ReadCap(nil), listings...), files...) {
		if w.f.Tombstoned(rc) {
			t.Fatal("the cleanup took a page of the folder, or a file a page names")
		}
	}
}

// A page that does not read stops the cleanup like any listing that does
// not: what it names is not known, and nothing is deleted.
func TestCleanupDeletesNothingBesideAPageItCannotRead(t *testing.T) {
	defer snapshot.SetPageSize(2, 8)()
	for _, which := range []string{"a page of files", "a listing of pages"} {
		w := newWorld(t)
		ctx := context.Background()
		folder, listings, _ := w.paged(120)
		// The pages of files are stored first, the listings of pages over
		// them after, and what stands for the folder last.
		lost := listings[0]
		if which == "a listing of pages" {
			lost = listings[len(listings)-2]
			var buf bytes.Buffer
			if err := w.f.Get(ctx, lost, &buf, nil); err != nil {
				t.Fatal(err)
			}
			if d, err := snapshot.DecodeDirectory(buf.Bytes()); err != nil || d.Version != snapshot.PageEntryVersion {
				t.Fatalf("the listing to lose is not one of pages: %v", err)
			}
		}
		top := w.tree(nil, map[string]string{"bucket": folder})
		if _, err := w.f.PutRoot(ctx, engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
			t.Fatal(err)
		}
		w.put([]byte("nothing names this"))
		w.f.Purge(lost)
		rep, err := w.run(false)
		if !errors.Is(err, ErrUnreadable) || w.f.Deletes != 0 {
			t.Fatalf("%s gone: %+v %v, %d deletes", which, rep, err, w.f.Deletes)
		}
	}
}
