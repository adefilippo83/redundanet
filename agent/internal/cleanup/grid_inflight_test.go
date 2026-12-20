package cleanup

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
)

// A backup with several files in flight on a real grid: the engine, the
// mesh and the storage servers as they are in the field, which the fake
// engine of the backup's own tests is not. A folder of small files, of
// files with the same bytes met side by side, of folders with the same
// listing and of a file of several segments is stored, and then: every
// file restores to its bytes, the day after nothing is sent again, which
// is every object found whole on the servers, and the cleanup reads
// everything the root names.
func TestSeveralFilesInFlightOnTheGrid(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 5*time.Minute)
	defer cancel()
	src := filepath.Join(t.TempDir(), "src")
	files := map[string][]byte{}
	write := func(rel string, b []byte) {
		t.Helper()
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		files[rel] = b
	}
	for i := 0; i < 96; i++ {
		write(fmt.Sprintf("d%d/e%d/f%03d.bin", i%4, i%3, i), noise(2000+17*i, uint64(i)))
	}
	twin := noise(40000, 1<<40)
	for i := 0; i < 16; i++ {
		write(fmt.Sprintf("twins/t%02d.bin", i), twin)
	}
	write("large/segments.bin", noise(3*object.DefaultSegmentSize+123, 1<<41))
	for i := 0; i < 8; i++ {
		if err := os.MkdirAll(filepath.Join(src, "empty", fmt.Sprintf("e%d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func() *backup.Result {
		t.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(),
			Set: backup.Set{Name: "home", Folders: []string{src}}, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run()
	var size int64
	for _, b := range files {
		size += int64(len(b))
	}
	if s := res.Snapshot; s.Files != int64(len(files)) || s.Bytes != size || s.Skipped != 0 || s.Partial {
		t.Fatalf("the snapshot: %+v, reasons %v", s, res.Reasons)
	}
	// The twins were sent once: what was sent is the bytes of the files
	// less fifteen twins, and the listings, which are well under a twin.
	if sent := res.Snapshot.Uploaded; sent < size-15*int64(len(twin)) || sent >= size-14*int64(len(twin)) {
		t.Fatalf("%d bytes sent for files of %d with sixteen twins of %d", sent, size, len(twin))
	}
	target := filepath.Join(t.TempDir(), "restored")
	rep, err := restore.Restore(ctx, e, &res.Snapshot, nil, target, restore.Options{})
	if err != nil || rep.Files != int64(len(files)) || len(rep.Exceptions) != 0 {
		t.Fatalf("the restore: %+v %v", rep, err)
	}
	restored := 0
	err = filepath.Walk(target, func(p string, fi os.FileInfo, err error) error {
		if err != nil || !fi.Mode().IsRegular() {
			return err
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		// A restore of a snapshot puts the set's folder under its own
		// path: the file is told by what follows the folder's name.
		rel := filepath.ToSlash(p)
		for name, want := range files {
			if len(rel) > len(name) && rel[len(rel)-len(name)-1:] == "/"+name {
				if !bytes.Equal(got, want) {
					return fmt.Errorf("%s was restored with other bytes", name)
				}
				restored++
			}
		}
		return nil
	})
	if err != nil || restored != len(files) {
		t.Fatalf("%d of %d files compared: %v", restored, len(files), err)
	}
	// The day after: every object is asked of the servers, found whole,
	// and nothing is sent.
	g.advance(24 * time.Hour)
	if again := run(); again.Snapshot.Uploaded != 0 || again.Snapshot.Files != int64(len(files)) || again.Snapshot.Skipped != 0 || again.Snapshot.Top != res.Snapshot.Top {
		t.Fatalf("the run after: %+v", again.Snapshot)
	}
	// And the cleanup reads all of it: the files' objects, one for the
	// twins, and the listings.
	report, err := Run(ctx, Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log})
	if err != nil || report.Failed != 0 || report.Incomplete != 0 || report.Reachable < 96+1+1 || report.Listed < report.Reachable {
		t.Fatalf("the cleanup: %+v %v", report, err)
	}
}
