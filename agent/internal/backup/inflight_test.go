package backup_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// flights is an engine that sees the stores a run has with it at the
// same time, and can keep them there until a number of them have come.
type flights struct {
	*engine.Fake
	mu        sync.Mutex
	now       int           // stores in flight
	most      int           // the most there were at once
	bytesNow  int64         // their bytes
	bytesMost int64         // the most bytes at once, while more than one was in flight
	alone     map[int64]int // by size of an object: how often it was stored with another in flight
	puts      map[object.Hash]int

	// Every store waits until meet of them are in flight, the first time;
	// alone says one waited and the others did not come.
	meet    int
	met     chan struct{}
	waited  bool
	onStart func(n int) // told the number of each store as it comes
	fail    func(b []byte) error
	started int
}

func newFlights(f *engine.Fake, meet int) *flights {
	return &flights{Fake: f, meet: meet, met: make(chan struct{}), alone: map[int64]int{}, puts: map[object.Hash]int{}}
}

func (f *flights) Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error) {
	b, err := io.ReadAll(io.LimitReader(r, size))
	if err != nil {
		return object.ReadCap{}, err
	}
	f.mu.Lock()
	f.puts[object.Sum(b)]++
	f.started++
	n := f.started
	f.now++
	f.bytesNow += size
	f.most = max(f.most, f.now)
	if f.now > 1 {
		f.bytesMost = max(f.bytesMost, f.bytesNow)
		f.alone[size]++
	}
	if f.meet > 0 && f.now == f.meet && !f.waited {
		select {
		case <-f.met:
		default:
			close(f.met)
		}
	}
	met, onStart := f.met, f.onStart
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.now--
		f.bytesNow -= size
		f.mu.Unlock()
	}()
	if onStart != nil {
		onStart(n)
	}
	if f.meet > 0 {
		select {
		case <-met:
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			// The others did not come: whoever stores one file after the
			// other stands here. The first to give up lets everyone go.
			f.mu.Lock()
			if !f.waited {
				f.waited = true
				close(f.met)
			}
			f.mu.Unlock()
		}
	}
	if err := ctx.Err(); err != nil {
		return object.ReadCap{}, err
	}
	if f.fail != nil {
		if err := f.fail(b); err != nil {
			return object.ReadCap{}, err
		}
	}
	return f.Fake.Put(ctx, bytes.NewReader(b), size)
}

// tree is a set's folder made by a test, and what it takes to back it up.
type tree struct {
	t      *testing.T
	src    string
	member identity.Key
	device identity.Key
	now    time.Time
	files  map[string][]byte // by path below src, with slashes
}

func newTree(t *testing.T) *tree {
	t.Helper()
	tr := &tree{t: t, src: filepath.Join(t.TempDir(), "home"), now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC), files: map[string][]byte{}}
	tr.member[0], tr.device[0] = 1, 2
	if err := os.MkdirAll(tr.src, 0o755); err != nil {
		t.Fatal(err)
	}
	return tr
}

func (tr *tree) write(rel string, content []byte) {
	tr.t.Helper()
	p := filepath.Join(tr.src, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.WriteFile(p, content, 0o640); err != nil {
		tr.t.Fatal(err)
	}
	old := tr.now.Add(-48 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		tr.t.Fatal(err)
	}
	tr.files[rel] = content
}

// engineOf is a fake grid for the tree's member, and a database of the
// device, both new.
func (tr *tree) engineOf() (*engine.Fake, *localdb.DB) {
	tr.t.Helper()
	db, err := localdb.Open(tr.t.TempDir(), func() time.Time { return tr.now })
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.t.Cleanup(func() { _ = db.Close() })
	return engine.NewFake(tr.member, tr.device, 2, 4), db
}

func (tr *tree) run(ctx context.Context, e engine.Engine, db *localdb.DB, progress func(backup.Progress)) (*backup.Result, error) {
	return backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: tr.member, Device: tr.device,
		Set: backup.Set{Name: "home", Folders: []string{tr.src}}, Now: func() time.Time { return tr.now }, Progress: progress})
}

// restored restores the device's last snapshot from the fake and returns
// the files it wrote, by path below the set's folder, and the exceptions.
func (tr *tree) restored(f *engine.Fake) (map[string][]byte, *restore.Report) {
	tr.t.Helper()
	ctx := context.Background()
	listing, err := restore.List(ctx, f, tr.member)
	if err != nil || len(listing.Devices) != 1 || listing.Devices[0].Index == nil {
		tr.t.Fatalf("list: %v", err)
	}
	snap := listing.Devices[0].Index.Latest()
	target := filepath.Join(tr.t.TempDir(), "restored")
	rep, err := restore.Restore(ctx, f, snap, []string{tr.src}, target, restore.Options{})
	if err != nil {
		tr.t.Fatalf("restore: %v", err)
	}
	got := map[string][]byte{}
	err = filepath.Walk(target, func(p string, fi os.FileInfo, err error) error {
		if err != nil || !fi.Mode().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(target, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		got[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		tr.t.Fatalf("reading what was restored: %v", err)
	}
	return got, rep
}

func (tr *tree) same(got map[string][]byte) {
	tr.t.Helper()
	if len(got) != len(tr.files) {
		tr.t.Fatalf("%d files restored, %d were there", len(got), len(tr.files))
	}
	for rel, want := range tr.files {
		if !bytes.Equal(got[rel], want) {
			tr.t.Fatalf("%s restored with %d bytes, %d were there", rel, len(got[rel]), len(want))
		}
	}
}

// The clock and the progress a caller gives a run are never called by two
// goroutines at once, whatever the run has in flight: a caller's clock
// that steps, and a callback that writes what it is told, stay sound.
func TestTheCallersClockAndProgressHaveOneCaller(t *testing.T) {
	tr := newTree(t)
	for i := 0; i < 60; i++ {
		tr.write(fmt.Sprintf("d%d/file-%02d.bin", i%3, i), pattern(3000+i, byte(i)))
	}
	fake, _ := tr.engineOf()
	db, err := localdb.Open(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// Neither takes a lock: the race detector tells two callers at once,
	// and the count of those inside tells it without the detector.
	var inside atomic.Int32
	var twice atomic.Bool
	enter := func() {
		if inside.Add(1) > 1 {
			twice.Store(true)
		}
		time.Sleep(50 * time.Microsecond)
		inside.Add(-1)
	}
	at, reports := tr.now, 0
	// The clock that paces the reports steps a second at every reading,
	// so every look at it reports: the progress is told from wherever a
	// file is being dealt with. It takes no lock either.
	pace := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	defer backup.SetClock(func() time.Time { pace = pace.Add(time.Second); return pace })()
	res, err := backup.Run(context.Background(), backup.Config{Engine: newFlights(fake, 4), DB: db, Member: tr.member, Device: tr.device,
		Set: backup.Set{Name: "home", Folders: []string{tr.src}},
		Now: func() time.Time {
			enter()
			at = at.Add(time.Millisecond)
			return at
		},
		Progress: func(backup.Progress) {
			enter()
			reports++
		}})
	if err != nil || res.Snapshot.Files != 60 {
		t.Fatalf("the run: %v", err)
	}
	if twice.Load() {
		t.Fatal("the caller's clock or progress was called by two goroutines at once")
	}
	if reports < 60 || !at.After(tr.now.Add(60*time.Millisecond)) {
		t.Fatalf("%d reports, the clock read until %v", reports, at)
	}
}

// A run has as many files with the servers at once as it is allowed, and
// no more; and what it publishes is, to the byte, what a run that stores
// one file after the other publishes of the same folder.
func TestSeveralFilesAreWithTheServersAtOnce(t *testing.T) {
	atOnce, _ := backup.AtOnce()
	if atOnce < 2 {
		t.Fatalf("a run has %d files in flight", atOnce)
	}
	tr := newTree(t)
	for i := 0; i < 60; i++ {
		tr.write(fmt.Sprintf("d%d/e%d/file-%02d.bin", i%3, i%4, i), pattern(3000+i, byte(i)))
	}
	tr.write("tiny.txt", []byte("kept in the directory"))
	if err := os.Symlink("tiny.txt", filepath.Join(tr.src, "link")); err != nil {
		t.Fatal(err)
	}
	fake, db := tr.engineOf()
	fl := newFlights(fake, atOnce)
	res, err := tr.run(context.Background(), fl, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fl.waited {
		t.Fatalf("a file waited at the servers for %d to be there, and they did not come: the most at once was %d", atOnce, fl.most)
	}
	if fl.most != atOnce {
		t.Fatalf("%d stores were in flight at once, the run is allowed %d", fl.most, atOnce)
	}
	if s := res.Snapshot; s.Files != 61 || s.Skipped != 0 || s.Partial {
		t.Fatalf("snapshot: %+v", s)
	}
	got, rep := tr.restored(fake)
	if len(rep.Exceptions) != 0 || rep.Symlinks != 1 {
		t.Fatalf("restore: %+v", rep)
	}
	tr.same(got)
	// A folder's entry says how much is below it.
	var size int64
	for _, b := range tr.files {
		size += int64(len(b))
	}
	listing, err := restore.List(context.Background(), fake, tr.member)
	if err != nil {
		t.Fatal(err)
	}
	snap := listing.Devices[0].Index.Latest()
	_, set, err := restore.Browse(context.Background(), fake, snap, nil)
	if err != nil || len(set.Entries) != 1 || set.Entries[0].Entries != 61 || set.Entries[0].Bytes != size {
		t.Fatalf("the set's folder: %v, %+v; %d files and %d bytes are below it", err, set.Entries, 61, size)
	}
	_, top, err := restore.Browse(context.Background(), fake, snap, []string{tr.src})
	if err != nil || top.Find("d1") == nil || top.Find("d1").Entries != 20 || top.Find("tiny.txt") == nil {
		t.Fatalf("the folder d1: %v, %+v", err, top.Find("d1"))
	}

	// One file after the other, on a grid and a database of their own.
	defer backup.SetAtOnce(1, 1)()
	fake1, db1 := tr.engineOf()
	fl1 := newFlights(fake1, 0)
	res1, err := tr.run(context.Background(), fl1, db1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fl1.most != 1 {
		t.Fatalf("%d stores were in flight at once in a run that is allowed one", fl1.most)
	}
	a, b := res.Snapshot, res1.Snapshot
	if a.Top != b.Top || a.Files != b.Files || a.Bytes != b.Bytes || a.Uploaded != b.Uploaded || a.Skipped != b.Skipped {
		t.Fatalf("side by side:  %+v\none at a time: %+v", a, b)
	}
}

// What a run has in flight is bounded in bytes as well: small files go
// together as far as they fit, and a file larger than the bound goes
// alone, as every file did.
func TestALargeFileGoesAlone(t *testing.T) {
	const small, large = 300 << 10, 3 << 20
	defer backup.SetAtOnce(8, 1<<20)()
	tr := newTree(t)
	for i := 0; i < 9; i++ {
		tr.write(fmt.Sprintf("a-%d.bin", i), pattern(small, byte(i)))
	}
	tr.write("b-large.bin", pattern(large, 77))
	for i := 0; i < 9; i++ {
		tr.write(fmt.Sprintf("c-%d.bin", i), pattern(small, byte(100+i)))
	}
	fake, db := tr.engineOf()
	// Three of the small ones fit in the bound, and are waited for.
	fl := newFlights(fake, 3)
	if _, err := tr.run(context.Background(), fl, db, nil); err != nil {
		t.Fatal(err)
	}
	if fl.waited || fl.most < 3 {
		t.Fatalf("three small files did not come together: the most at once was %d", fl.most)
	}
	if fl.bytesMost > 1<<20 {
		t.Fatalf("%d bytes were in flight at once, the bound is %d", fl.bytesMost, 1<<20)
	}
	if n := fl.alone[large]; n != 0 {
		t.Fatal("the large file was stored with another in flight")
	}
	got, _ := tr.restored(fake)
	tr.same(got)
}

// Files with the same bytes side by side are one store, as they were one
// after the other: the second found the object stored. So are folders
// with the same listing.
func TestTheSameBytesAreStoredOnce(t *testing.T) {
	tr := newTree(t)
	twin := pattern(5000, 9)
	for i := 0; i < 24; i++ {
		tr.write(fmt.Sprintf("twins/copy-%02d.bin", i), twin)
	}
	for i := 0; i < 12; i++ {
		if err := os.MkdirAll(filepath.Join(tr.src, "empty", fmt.Sprintf("e%02d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fake, db := tr.engineOf()
	fl := newFlights(fake, 0)
	// Every store takes a while, so that the others are there meanwhile.
	fl.onStart = func(int) { time.Sleep(30 * time.Millisecond) }
	res, err := tr.run(context.Background(), fl, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	for hash, n := range fl.puts {
		if n != 1 {
			t.Fatalf("an object was stored %d times in one run (%x)", n, hash[:4])
		}
	}
	if n := fl.puts[object.Sum(twin)]; n != 1 {
		t.Fatalf("the twins were stored %d times", n)
	}
	// One file's bytes; the listings of the twins, of the empty folders
	// (one object for the twelve), of their parent, of the set's folder
	// and of the set; and the device's index.
	if res.Snapshot.Files != 24 || len(fl.puts) != 1+5+1 {
		t.Fatalf("%d files, %d objects stored", res.Snapshot.Files, len(fl.puts))
	}
	got, _ := tr.restored(fake)
	tr.same(got)
}

// The folders of a tree are stored side by side too: a tree of many
// small folders is as many objects as it has folders.
func TestFoldersAreStoredSideBySide(t *testing.T) {
	atOnce, _ := backup.AtOnce()
	tr := newTree(t)
	for i := 0; i < 40; i++ {
		tr.write(fmt.Sprintf("f%02d/note.txt", i), []byte(fmt.Sprintf("the note of folder %d", i)))
	}
	fake, db := tr.engineOf()
	fl := newFlights(fake, atOnce)
	if _, err := tr.run(context.Background(), fl, db, nil); err != nil {
		t.Fatal(err)
	}
	if fl.waited || fl.most != atOnce {
		t.Fatalf("the folders' objects did not come together: the most at once was %d, the run is allowed %d", fl.most, atOnce)
	}
	got, _ := tr.restored(fake)
	tr.same(got)
}

// A run that is stopped with files in flight publishes what it stored:
// every item of the folder is in the snapshot, as the file it is or as
// one that was not reached, and what the snapshot names restores.
func TestAStoppedRunWithFilesInFlight(t *testing.T) {
	tr := newTree(t)
	for i := 0; i < 40; i++ {
		tr.write(fmt.Sprintf("d%d/file-%02d.bin", i%4, i), pattern(4000+i, byte(i)))
	}
	fake, db := tr.engineOf()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fl := newFlights(fake, 0)
	// Stopped as the twelfth file reaches the servers, with others there.
	fl.onStart = func(n int) {
		if n == 12 {
			cancel()
		}
		time.Sleep(5 * time.Millisecond)
	}
	res, err := tr.run(ctx, fl, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Snapshot.Partial || res.RootVersion != 1 {
		t.Fatalf("a stopped run: %+v", res.Snapshot)
	}
	// Every item is in the snapshot: a file stored or listed as skipped,
	// a folder with every one of its files or listed as not reached.
	listing, err := restore.List(context.Background(), fake, tr.member)
	if err != nil {
		t.Fatal(err)
	}
	snap := listing.Devices[0].Index.Latest()
	_, top, err := restore.Browse(context.Background(), fake, snap, []string{tr.src})
	if err != nil || len(top.Entries) != 4 {
		t.Fatalf("the set's folder: %v, %+v", err, top)
	}
	stored, skipped := 0, 0
	for d := 0; d < 4; d++ {
		name := fmt.Sprintf("d%d", d)
		switch e := top.Find(name); {
		case e == nil:
			t.Fatalf("%s is not in the snapshot", name)
		case e.Kind == snapshot.KindSkipped:
			skipped++
			continue
		}
		_, dir, err := restore.Browse(context.Background(), fake, snap, []string{tr.src, name})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(dir.Entries) != 10 {
			t.Fatalf("%s lists %d of its 10 files", name, len(dir.Entries))
		}
		for _, e := range dir.Entries {
			switch e.Kind {
			case snapshot.KindFile:
				stored++
			case snapshot.KindSkipped:
				skipped++
			default:
				t.Fatalf("an entry of kind %v", e.Kind)
			}
		}
	}
	if stored == 0 || skipped == 0 || int64(skipped) != res.Snapshot.Skipped || res.Reasons["interrupted"] != int64(skipped) {
		t.Fatalf("%d stored and %d skipped; the snapshot counts %d skipped, by reason %v", stored, skipped, res.Snapshot.Skipped, res.Reasons)
	}
	got, rep := tr.restored(fake)
	if len(got) != stored || len(rep.Exceptions) != skipped {
		t.Fatalf("%d files restored and %d exceptions; the snapshot holds %d and lists %d as skipped", len(got), len(rep.Exceptions), stored, skipped)
	}
	for rel, b := range got {
		if !bytes.Equal(b, tr.files[rel]) {
			t.Fatalf("%s was restored with other bytes", rel)
		}
	}
	// The next run stores the rest.
	tr.now = tr.now.Add(time.Hour)
	res, err = tr.run(context.Background(), fake, db, nil)
	if err != nil || res.Snapshot.Partial || res.Snapshot.Skipped != 0 || res.Snapshot.Files != 40 {
		t.Fatalf("the run after: %+v %v", res.Snapshot, err)
	}
	got, _ = tr.restored(fake)
	tr.same(got)
}

// A run that is stopped while a file waits for its turn at the servers,
// the others still there, lists that file as it lists the ones the walk
// did not come to.
func TestAFileThatWaitedItsTurnWhenTheRunWasStopped(t *testing.T) {
	atOnce, _ := backup.AtOnce()
	tr := newTree(t)
	for i := 0; i < 20; i++ {
		tr.write(fmt.Sprintf("file-%02d.bin", i), pattern(4000+i, byte(i)))
	}
	fake, db := tr.engineOf()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fl := newFlights(fake, 0)
	// Every store stays with the servers until the test lets it go.
	release, there := make(chan struct{}), make(chan struct{}, 20)
	var once sync.Once
	letGo := func() { once.Do(func() { close(release) }) }
	defer letGo() // a test that fails leaves no store standing with its file open
	fl.onStart = func(int) {
		there <- struct{}{}
		<-release
	}
	type outcome struct {
		res *backup.Result
		err error
	}
	ended := make(chan outcome, 1)
	go func() {
		res, err := tr.run(ctx, fl, db, nil)
		ended <- outcome{res, err}
	}()
	for i := 0; i < atOnce; i++ {
		select {
		case <-there:
		case <-time.After(20 * time.Second):
			t.Fatalf("%d of %d stores came", i, atOnce)
		}
	}
	// The walk stands at the next file now, with no room for it, or is on
	// its way there: stopped, it lets no other file in, whichever it sees
	// first, the stop or the room that is made next.
	cancel()
	letGo()
	var res *backup.Result
	select {
	case o := <-ended:
		if o.err != nil {
			t.Fatal(o.err)
		}
		res = o.res
	case <-time.After(30 * time.Second):
		t.Fatal("the stopped run did not end")
	}
	// No file reached the servers after the stop; the listing of the
	// folder, the set's and the index did, which is what is published.
	if !res.Snapshot.Partial || res.Snapshot.Skipped != 20 || res.Reasons["interrupted"] != 20 || fl.started != atOnce+3 {
		t.Fatalf("the stopped run: %d skipped, partial %v, reasons %v, %d stores begun", res.Snapshot.Skipped, res.Snapshot.Partial, res.Reasons, fl.started)
	}
	listing, err := restore.List(context.Background(), fake, tr.member)
	if err != nil {
		t.Fatal(err)
	}
	_, top, err := restore.Browse(context.Background(), fake, listing.Devices[0].Index.Latest(), []string{tr.src})
	if err != nil || len(top.Entries) != 20 {
		t.Fatalf("the set's folder: %v", err)
	}
	for _, e := range top.Entries {
		if e.Kind != snapshot.KindSkipped || e.Reason == "" {
			t.Fatalf("a file of a run stopped before it stored any: %+v", e)
		}
	}
	if backup.EntersWhenStopped() {
		t.Fatal("a stopped run let a file in because there was room for it")
	}
}

// A file the servers do not take is listed with the reason, and the
// others around it are stored; a folder whose own object they do not take
// is listed in its parent the same way.
func TestWhatTheServersDoNotTakeIsListed(t *testing.T) {
	tr := newTree(t)
	for i := 0; i < 30; i++ {
		tr.write(fmt.Sprintf("d%d/file-%02d.bin", i%3, i), pattern(4000+i, byte(i)))
	}
	refused := errors.New("the servers are full")
	fake, db := tr.engineOf()
	fl := newFlights(fake, 0)
	// Every third file, and the listing of d2, which is the one object
	// with 10 entries that names file-29.
	fl.fail = func(b []byte) error {
		for i := 0; i < 30; i += 3 {
			if bytes.Equal(b, tr.files[fmt.Sprintf("d%d/file-%02d.bin", i%3, i)]) {
				return refused
			}
		}
		if d, err := snapshot.DecodeDirectory(b); err == nil && d.Find("file-29.bin") != nil {
			return refused
		}
		return nil
	}
	res, err := tr.run(context.Background(), fl, db, nil)
	if err != nil {
		t.Fatal(err)
	}
	// d0 holds the ten files that are refused; d2 is not there at all.
	if res.Snapshot.Partial || res.Snapshot.Skipped != 10+1 || res.Reasons["unreadable"] != 10 || res.Reasons["directory unreadable"] != 1 {
		t.Fatalf("snapshot: %+v, reasons %v", res.Snapshot, res.Reasons)
	}
	listing, err := restore.List(context.Background(), fake, tr.member)
	if err != nil {
		t.Fatal(err)
	}
	snap := listing.Devices[0].Index.Latest()
	_, top, err := restore.Browse(context.Background(), fake, snap, []string{tr.src})
	if err != nil || len(top.Entries) != 3 {
		t.Fatalf("the set's folder: %v, %+v", err, top)
	}
	if e := top.Find("d2"); e.Kind != snapshot.KindSkipped || e.Reason != refused.Error() || e.Cap != "" {
		t.Fatalf("the folder whose object was refused: %+v", e)
	}
	if e := top.Find("d0"); e.Kind != snapshot.KindDir || e.Entries != 0 {
		t.Fatalf("the folder whose files were refused: %+v", e)
	}
	_, d0, err := restore.Browse(context.Background(), fake, snap, []string{tr.src, "d0"})
	if err != nil || len(d0.Entries) != 10 {
		t.Fatalf("d0: %v", err)
	}
	for _, e := range d0.Entries {
		if e.Kind != snapshot.KindSkipped || e.Reason != refused.Error() {
			t.Fatalf("a file that was refused: %+v", e)
		}
	}
	got, rep := tr.restored(fake)
	if len(got) != 10 || len(rep.Exceptions) != 11 {
		t.Fatalf("%d files restored, %d exceptions", len(got), len(rep.Exceptions))
	}
	for rel, b := range got {
		if filepath.Dir(rel) != "d1" || !bytes.Equal(b, tr.files[rel]) {
			t.Fatalf("%s was restored", rel)
		}
	}
}

// The bar of a run with files in flight: it never goes back, the bytes
// dealt with never pass the work, and at the end of the scan everything
// the count saw ahead is behind the run, exactly.
func TestProgressWithFilesInFlight(t *testing.T) {
	tr := newTree(t)
	var work int64
	for i := 0; i < 80; i++ {
		b := pattern(2000+37*i, byte(i))
		tr.write(fmt.Sprintf("d%d/e%d/file-%02d.bin", i%5, i%2, i), b)
		work += int64(len(b))
	}
	fake, db := tr.engineOf()
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	defer backup.SetClock(func() time.Time { at = at.Add(time.Second); return at })()
	var seen []backup.Progress
	if _, err := tr.run(context.Background(), newFlights(fake, 4), db, func(p backup.Progress) { seen = append(seen, p) }); err != nil {
		t.Fatal(err)
	}
	last, done := 0, int64(0)
	var end backup.Progress
	for i, p := range seen {
		if p.Percent < last || p.Done < done || (p.Counted && p.Done > p.Work) || (p.Percent == 100 && p.Phase != "done") {
			t.Fatalf("report %d after %d%% and %d bytes: %+v", i, last, done, p)
		}
		last, done = p.Percent, p.Done
		if p.Phase == "publishing" {
			end = p
		}
	}
	behind, ahead := backup.Weights(end)
	// 80 files, each read and stored as an object; 5+10 folders and the
	// set's own.
	want := int64(80*backup.FileWeight) + work + 80*backup.ObjectWeight + 16*backup.ObjectWeight
	for i := 0; i < 80; i++ {
		want += int64(2000+37*i) / backup.HashShare
	}
	if !end.Counted || behind != ahead || ahead != want || end.Done != work || end.Work != work || end.Files != 80 || end.Uploaded < work {
		t.Fatalf("at the end of the scan: behind %d, ahead %d, want %d: %+v", behind, ahead, want, end)
	}
}
