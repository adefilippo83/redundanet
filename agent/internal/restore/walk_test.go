package restore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// walked is a device for the walking test: folders on disk, a snapshot of
// each as the servers hold it, and the device's records of what it stored.
type walked struct {
	t     *testing.T
	e     *engine.Fake
	eng   engine.Engine // what a test reads through: e, unless the test puts something before it
	db    *localdb.DB
	home  string
	at    time.Time
	caps  map[string]object.ReadCap // by path
	snaps []*snapshot.Snapshot
}

func newWalked(t *testing.T) *walked {
	t.Helper()
	db, err := localdb.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	w := &walked{t: t, e: fake(), db: db, home: t.TempDir(), at: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC), caps: map[string]object.ReadCap{}}
	w.eng = w.e
	return w
}

// set backs a folder up by hand: its files, at most one folder deep, each
// an object of its own, with the directories that list them and the rows
// the device's records would have.
func (w *walked) set(name string, files map[string]int) *snapshot.Snapshot {
	w.t.Helper()
	folder := filepath.Join(w.home, name)
	top, below := []snapshot.Entry{}, map[string][]snapshot.Entry{}
	snap := &snapshot.Snapshot{ID: name, Started: w.at, Set: name, Folders: []string{folder}}
	var rels []string
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		p := filepath.Join(folder, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			w.t.Fatal(err)
		}
		content := bytes.Repeat([]byte(name+"/"+rel+"\n"), files[rel]/len(name+"/"+rel+"\n")+1)[:files[rel]]
		if err := os.WriteFile(p, content, 0o644); err != nil {
			w.t.Fatal(err)
		}
		fi, err := os.Lstat(p)
		if err != nil {
			w.t.Fatal(err)
		}
		rc, err := w.e.Put(context.Background(), bytes.NewReader(content), int64(len(content)))
		if err != nil {
			w.t.Fatal(err)
		}
		w.caps[p] = rc
		en := snapshot.Entry{Name: []byte(filepath.Base(p)), UTF8: true, Kind: snapshot.KindFile, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Mode: 0o644, Cap: rc.String()}
		if d := filepath.Dir(filepath.FromSlash(rel)); d == "." {
			top = append(top, en)
		} else {
			below[d] = append(below[d], en)
		}
		if err := w.db.RememberScan(localdb.ScanRow{Path: p, Key: "k", Size: fi.Size(), Cap: rc.String(), LastSeen: w.at.Add(time.Minute), LastHashed: w.at}); err != nil {
			w.t.Fatal(err)
		}
		snap.Files++
		snap.Bytes += fi.Size()
	}
	for d, entries := range below {
		top = append(top, sub(d, dir(w.t, w.e, entries...)))
	}
	snap.Top = dir(w.t, w.e, snapshot.Entry{Name: []byte(folder), UTF8: true, Kind: snapshot.KindDir, Cap: dir(w.t, w.e, top...)})
	w.snaps = append(w.snaps, snap)
	return snap
}

// run is one test, with a clock that moves on by step each time it is
// read.
func (w *walked) run(o WalkOptions, step time.Duration) (*Verification, error) {
	w.at = w.at.Add(time.Hour)
	now := w.at
	o.Now = func() time.Time { now = now.Add(step); return now }
	return Walk(context.Background(), w.eng, w.db, w.snaps, o)
}

// read is which files the device's records say a test read back at or
// after a time, by name.
func (w *walked) read(since time.Time) string {
	var out []string
	for _, s := range w.snaps {
		all, err := w.db.LeastRestored(s.Folders, s.Started, nil, 1000)
		if err != nil {
			w.t.Fatal(err)
		}
		for _, u := range all {
			if !u.Restored.IsZero() && !u.Restored.Before(since) {
				out = append(out, filepath.ToSlash(strings.TrimPrefix(u.Path, w.home+string(filepath.Separator))))
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// The test walks: run after run it reads the files no test read for
// longest, from every set, each file once, until all were read, and then
// begins again with the first.
func TestWalkGoesThroughEverything(t *testing.T) {
	w := newWalked(t)
	w.set("docs", map[string]int{"a.txt": 1000, "b.txt": 2000, "sub/c.txt": 3000, "sub/d.txt": 4000})
	w.set("photos", map[string]int{"p1.jpg": 5000, "p2.jpg": 6000})
	// Two files a test, whatever the time: one from each set while both
	// have files nobody read.
	for i, want := range []struct {
		read  string
		bytes int64
		sets  int
	}{
		{"docs/a.txt photos/p1.jpg", 6000, 2},
		{"docs/b.txt photos/p2.jpg", 8000, 2},
		{"docs/sub/c.txt docs/sub/d.txt", 7000, 1},
		{"docs/a.txt photos/p1.jpg", 6000, 2}, // around again, the first read first
	} {
		began := w.at.Add(time.Hour)
		v, err := w.run(WalkOptions{Min: 2}, time.Second)
		if err != nil {
			t.Fatalf("test %d: %v", i+1, err)
		}
		if got := w.read(began); got != want.read || v.Sampled != 2 || v.Verified != 2 || v.Compared != 2 || v.Unchanged != 2 || len(v.Failed) != 0 ||
			v.Bytes != want.bytes || v.Tested != want.sets || v.Snapshot == "" || !v.SnapshotAt.Equal(w.snaps[0].Started) {
			t.Fatalf("test %d read %q: %+v", i+1, got, v)
		}
		// Each file is noted with the moment the test began, though the
		// clock moved on between them: nothing is noted after it.
		if got := w.read(v.At); got != want.read {
			t.Fatalf("test %d, which began at %s, noted then %q", i+1, v.At, got)
		}
		if got := w.read(v.At.Add(time.Second)); got != "" {
			t.Fatalf("test %d, which began at %s, noted later %q", i+1, v.At, got)
		}
	}
	// A test with all the time there is reads each file once and stops.
	began := w.at.Add(time.Hour)
	v, err := w.run(WalkOptions{Min: 100, For: time.Hour}, time.Second)
	if err != nil || v.Sampled != 6 || v.Verified != 6 || v.Bytes != 21000 || v.Tested != 2 {
		t.Fatalf("a test without a bound: %+v, %v", v, err)
	}
	if got := w.read(began); strings.Count(got, " ") != 5 {
		t.Fatalf("a test without a bound read %q", got)
	}
}

// What ends a test: its time, looked at between files once the least
// number is read, or its part of the walk done.
func TestWalkEnds(t *testing.T) {
	w := newWalked(t)
	w.set("docs", map[string]int{"a": 1000, "b": 1000, "c": 1000, "d": 1000, "e": 1000, "f": 1000, "g": 1000, "h": 1000})
	// Ten minutes, with a clock that moves two minutes each time it is
	// read: once at the start and once after each file.
	v, err := w.run(WalkOptions{Min: 1, For: 10 * time.Minute}, 2*time.Minute)
	if err != nil || v.Sampled != 5 {
		t.Fatalf("ten minutes at two minutes a file: %+v, %v", v, err)
	}
	// The least number is read although the time is up after the first.
	v, err = w.run(WalkOptions{Min: 3, For: time.Minute}, time.Hour)
	if err != nil || v.Sampled != 3 {
		t.Fatalf("three files whatever the time: %+v, %v", v, err)
	}
	// A quarter of what the snapshot holds is two files of eight.
	v, err = w.run(WalkOptions{Min: 1, For: time.Hour, Share: 0.25}, time.Second)
	if err != nil || v.Sampled != 2 || v.Bytes != 2000 {
		t.Fatalf("a quarter of the walk: %+v, %v", v, err)
	}
	// The least number comes before the share too.
	v, err = w.run(WalkOptions{Min: 4, For: time.Hour, Share: 0.01}, time.Second)
	if err != nil || v.Sampled != 4 {
		t.Fatalf("four files whatever the share: %+v, %v", v, err)
	}
}

// A clock set back while a test runs does not make the test read a file
// twice: what it read is noted with the moment it began, and a file noted
// then is one this very test read.
func TestWalkOnAClockSetBack(t *testing.T) {
	w := newWalked(t)
	w.set("docs", map[string]int{"a": 1000, "b": 1000, "c": 1000})
	began := w.at.Add(time.Hour)
	readings := 0
	v, err := Walk(context.Background(), w.eng, w.db, w.snaps, WalkOptions{Min: 100, For: time.Hour, Now: func() time.Time {
		// The first reading is the test's beginning; every later one is
		// a day before it.
		if readings++; readings == 1 {
			return began
		}
		return began.Add(-24 * time.Hour)
	}})
	if err != nil || v.Sampled != 3 || v.Verified != 3 || len(v.Failed) != 0 || !v.At.Equal(began) {
		t.Fatalf("three files on a clock set back: %+v, %v", v, err)
	}
	if got := w.read(began); got != "docs/a docs/b docs/c" {
		t.Fatalf("noted with the test's beginning: %q", got)
	}
}

// What a walk makes of files that are not as the snapshot has them.
func TestWalkAndWhatChanged(t *testing.T) {
	w := newWalked(t)
	s := w.set("docs", map[string]int{"changed": 1000, "gone-from-disk": 1000, "lost": 1000, "ok": 5000, "sub/inside": 6000})
	folder := s.Folders[0]
	// Changed since the snapshot: read back, and not compared.
	if err := os.WriteFile(filepath.Join(folder, "changed"), []byte("another content, another size"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Deleted from the folder since: read back, and not compared.
	if err := os.Remove(filepath.Join(folder, "gone-from-disk")); err != nil {
		t.Fatal(err)
	}
	// Its object is no longer on the servers: it does not come back.
	w.eng = &counting{Engine: w.e, gets: map[string]int{}, lost: map[string]bool{w.caps[filepath.Join(folder, "lost")].String(): true}}
	// In the records and not in the snapshot: a file that came later.
	if err := w.db.RememberScan(localdb.ScanRow{Path: filepath.Join(folder, "later"), Key: "k", Size: 5, Cap: "cap", LastSeen: w.at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	// In the records as a file, and a directory in the snapshot: what was
	// a file when the records were made and is a folder now.
	if err := w.db.RememberScan(localdb.ScanRow{Path: filepath.Join(folder, "sub"), Key: "k", Size: 5, Cap: "cap", LastSeen: w.at.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	// And one that would not fit where it is read back to: there is room
	// for the files of 1000 bytes and not for the one of 5000.
	v, err := w.run(WalkOptions{Min: 100, For: time.Hour, Room: func(string) (int64, error) { return roomToSpare + 2000, nil }}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if v.Sampled != 3 || v.Verified != 2 || v.Compared != 0 || v.Unchanged != 0 || len(v.Failed) != 1 || !strings.HasPrefix(v.Failed[0], filepath.Join(folder, "lost")+": ") {
		t.Fatalf("with no room for the file of 5000 bytes: %+v", v)
	}
	// With room, the ones that did not fit are read and compared; the
	// lost one is tried first again, since no test read it back. What is
	// a directory in the snapshot is passed over, and the file inside it
	// is read as any other.
	began := w.at.Add(time.Hour)
	v, err = w.run(WalkOptions{Min: 3, For: 0}, time.Second)
	if err != nil || v.Sampled != 3 || v.Verified != 2 || v.Compared != 2 || len(v.Failed) != 1 || v.Bytes != 11000 {
		t.Fatalf("the next test: %+v, %v", v, err)
	}
	if got := w.read(began); got != "docs/ok docs/sub/inside" {
		t.Fatalf("the next test read %q", got)
	}

	// A device whose records name nothing.
	empty := newWalked(t)
	empty.snaps = w.snaps
	if _, err := Walk(context.Background(), w.e, empty.db, w.snaps, WalkOptions{Min: 20, For: time.Minute}); !errors.Is(err, ErrNothingToWalk) {
		t.Fatalf("records that name no file: %v", err)
	}
}

// counting counts what a test asks the servers for, and has lost what it
// is told to have lost.
type counting struct {
	engine.Engine
	mu   sync.Mutex // a test reads several files at the same time
	gets map[string]int
	lost map[string]bool
}

func (c *counting) Get(ctx context.Context, rc object.ReadCap, out io.Writer, rng *engine.Range) error {
	c.mu.Lock()
	c.gets[rc.String()]++
	lost := c.lost[rc.String()]
	c.mu.Unlock()
	if lost {
		return engine.ErrNotReadable
	}
	return c.Engine.Get(ctx, rc, out, rng)
}

// A directory is read from the servers once in a test, however many of
// its files the test reads.
func TestWalkReadsADirectoryOnce(t *testing.T) {
	w := newWalked(t)
	s := w.set("docs", map[string]int{"a": 1000, "b": 1000, "sub/c": 1000, "sub/d": 1000})
	c := &counting{Engine: w.e, gets: map[string]int{}}
	v, err := Walk(context.Background(), c, w.db, w.snaps, WalkOptions{Min: 100, For: time.Hour})
	if err != nil || v.Sampled != 4 {
		t.Fatalf("%+v, %v", v, err)
	}
	if c.gets[s.Top] != 1 {
		t.Errorf("the top directory was read %d times", c.gets[s.Top])
	}
	for capStr, n := range c.gets {
		if n != 1 {
			t.Errorf("an object was read %d times: %s", n, capStr[:12])
		}
	}
	if len(c.gets) != 3+4 {
		t.Errorf("%d objects read: three directories and four files are 7", len(c.gets))
	}
}
