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
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A backup, a restore, a restore test and a cleanup with several files
// in flight on a real grid: the engine, the mesh and the storage servers
// as they are in the field, which the fake engine of their own tests is
// not. A folder of small files, of files with the same bytes met side by
// side, of folders with the same listing and of a file of several
// segments is stored, and then: every file restores to its bytes, the
// day after nothing is sent again, which is every object found whole on
// the servers, a restore test reads every file back and finds it its
// source, and the cleanup reads everything the root names and no more.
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
	// The set's folder is restored by its name, which is its path, so
	// what is in it comes directly under the target. A restore of the
	// whole snapshot makes a folder of that name instead, and where a path
	// is not a name a folder can have, as on Windows, it writes another
	// and lists that as an exception.
	top, err := filepath.Abs(src)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "restored")
	rep, err := restore.Restore(ctx, e, &res.Snapshot, []string{top}, target, restore.Options{})
	if err != nil || rep.Files != int64(len(files)) || len(rep.Exceptions) != 0 {
		t.Fatalf("the restore: %+v %v", rep, err)
	}
	restored := 0
	err = filepath.Walk(target, func(p string, fi os.FileInfo, err error) error {
		if err != nil || !fi.Mode().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(target, p)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		want, known := files[filepath.ToSlash(rel)]
		switch {
		case !known:
			return fmt.Errorf("%s was restored and was not in the folder", rel)
		case !bytes.Equal(got, want):
			return fmt.Errorf("%s was restored with other bytes", rel)
		}
		restored++
		return nil
	})
	if err != nil || restored != len(files) {
		t.Fatalf("%d of %d files compared: %v", restored, len(files), err)
	}
	// The day after: every object is asked of the servers, found whole,
	// and nothing is sent.
	g.advance(24 * time.Hour)
	again := run()
	if again.Snapshot.Uploaded != 0 || again.Snapshot.Files != int64(len(files)) || again.Snapshot.Skipped != 0 || again.Snapshot.Top != res.Snapshot.Top {
		t.Fatalf("the run after: %+v", again.Snapshot)
	}
	// A restore test that walks through all of it, several files at the
	// same time: each file comes back and is its source, the twins each
	// for itself.
	g.advance(time.Hour)
	v, err := restore.Walk(ctx, e, db, []*snapshot.Snapshot{&again.Snapshot}, restore.WalkOptions{Min: 1000, For: time.Hour, Now: g.clock})
	if err != nil || v.Sampled != len(files) || v.Verified != len(files) || v.Compared != len(files) || len(v.Failed) != 0 || v.Bytes != size {
		t.Fatalf("the restore test: %+v %v", v, err)
	}
	// And the cleanup reads all of it, several listings at the same
	// time: an object for each of the 96 files, one for the twins and
	// one for the file of several segments; the 22 listings (the folder,
	// the top that names it, d0 to d3 with three folders each, twins,
	// large, empty, and one for the eight empty folders in it, which
	// have the same listing); and the index.
	report, err := Run(ctx, Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log})
	if err != nil || report.Failed != 0 || report.Incomplete != 0 || report.Reachable != 98+22+1 || report.Listed < report.Reachable {
		t.Fatalf("the cleanup: %+v %v", report, err)
	}
}
