package restore

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// pagedDir stores a folder in pages, a page packed as an agent stores
// one, and answers what stands for it and every listing it is stored as.
func pagedDir(t *testing.T, e engine.Engine, version int, entries ...snapshot.Entry) (string, []string) {
	t.Helper()
	var all []string
	top, err := snapshot.WritePaged(version, entries, func(bs [][]byte, pages bool) ([]string, error) {
		caps := make([]string, len(bs))
		for i, b := range bs {
			if pages {
				var err error
				if b, err = snapshot.Pack(b); err != nil {
					return nil, err
				}
			}
			rc, err := e.Put(context.Background(), bytes.NewReader(b), int64(len(b)))
			if err != nil {
				return nil, err
			}
			caps[i] = rc.String()
			all = append(all, caps[i])
		}
		return caps, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return top, all
}

// A folder kept in pages is browsed and restored as one folder: the
// pages are how it is stored and nothing a path or a file shows.
func TestAFolderInPagesIsRestored(t *testing.T) {
	defer snapshot.SetPageSize(2, 8)()
	ctx := context.Background()
	for _, version := range []int{snapshot.EntryVersion, snapshot.BucketEntryVersion} {
		e := fake()
		_, target, _ := place(t)
		inner := dir(t, e, file("deep.txt", "deep"))
		entries := []snapshot.Entry{sub("inner", inner)}
		for i := 0; i < 150; i++ {
			entries = append(entries, file(fmt.Sprintf("f%03d.txt", i), fmt.Sprintf("the file %d", i)))
		}
		many, listings := pagedDir(t, e, version, entries...)
		if len(listings) < 20 {
			t.Fatalf("the folder is stored as %d listings", len(listings))
		}
		snap := &snapshot.Snapshot{Top: dir(t, e, sub("/src", dir(t, e, sub("many", many), file("beside.txt", "beside"))))}

		// Browsed: the folder's entry, and its listing whole and in order.
		en, d, err := Browse(ctx, e, snap, []string{"/src", "many"})
		if err != nil || en.Cap != many || d == nil || d.Version != version || len(d.Entries) != 151 {
			t.Fatalf("version %d: browse: %+v %v", version, d, err)
		}
		if d.Entries[0].NameString() != "f000.txt" || d.Entries[150].NameString() != "inner" || d.Find("f077.txt") == nil {
			t.Fatalf("version %d: the listing is not the folder's names in order", version)
		}
		// A path through the pages, to a file and into a folder below.
		if en, _, err := Browse(ctx, e, snap, []string{"/src", "many", "f149.txt"}); err != nil || string(en.Inline) != "the file 149" {
			t.Fatalf("version %d: a file of the folder: %v", version, err)
		}
		if _, d, err := Browse(ctx, e, snap, []string{"/src", "many", "inner"}); err != nil || d == nil || d.Find("deep.txt") == nil {
			t.Fatalf("version %d: a folder below the pages: %v", version, err)
		}
		// Restored whole.
		rep, err := Restore(ctx, e, snap, []string{"/src"}, target, Options{})
		if err != nil || rep.Files != 152 || len(rep.Exceptions) != 0 {
			t.Fatalf("version %d: restore: %+v %v", version, rep, err)
		}
		if got := below(t, target); len(got) != 152 {
			t.Fatalf("version %d: %d files written", version, len(got))
		}
		// The folder named by the path is written into the target itself.
		for name, want := range map[string]string{"f000.txt": "the file 0", "f077.txt": "the file 77", "f149.txt": "the file 149"} {
			if b, err := os.ReadFile(filepath.Join(target, "many", name)); err != nil || string(b) != want {
				t.Fatalf("version %d: %s: %q %v", version, name, b, err)
			}
		}
		if b, err := os.ReadFile(filepath.Join(target, "many", "inner", "deep.txt")); err != nil || string(b) != "deep" {
			t.Fatalf("version %d: the file below the pages: %q %v", version, b, err)
		}

		// A page the servers lost: the folder is an exception by its
		// path, no file of it is written, and what is beside it is.
		rc, err := object.ParseReadCap(listings[0])
		if err != nil {
			t.Fatal(err)
		}
		e.Purge(rc)
		again := filepath.Join(target, "again")
		if err := os.MkdirAll(again, 0o755); err != nil {
			t.Fatal(err)
		}
		rep, err = Restore(ctx, e, snap, []string{"/src"}, again, Options{})
		if err != nil || rep.Files != 1 || len(rep.Exceptions) != 1 || !strings.Contains(rep.Exceptions[0], "many") {
			t.Fatalf("version %d: restore without a page: %+v %v", version, rep, err)
		}
		if got := below(t, again); len(got) != 1 || got[0] != "beside.txt" {
			t.Fatalf("version %d: without a page, written: %v", version, got)
		}
		if _, _, err := Browse(ctx, e, snap, []string{"/src", "many"}); err == nil {
			t.Fatalf("version %d: the folder was browsed without one of its pages", version)
		}
	}
}
