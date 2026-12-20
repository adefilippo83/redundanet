package restore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// flights is an engine that knows which files are read from it at the
// same time. A read of anything else, a listing, goes straight through.
type flights struct {
	engine.Engine
	t *testing.T

	mu    sync.Mutex
	files map[string]int64 // the files' capabilities and sizes
	gets  map[string]int
	now   int    // files being read
	bytes int64  // and their sizes together
	most  int    // the most files read at once
	over  string // the first time two files and more were over the room's bytes together

	// What a test asks of it.
	meet int                      // the files wait until so many are read at once, once
	met  chan struct{}            // closed then
	slow map[string]time.Duration // how long a read takes, by capability
	lost map[string]bool          // what the servers no longer have
	stay chan struct{}            // the files wait here until their context ends
}

func newFlights(t *testing.T, e engine.Engine) *flights {
	return &flights{Engine: e, t: t, files: map[string]int64{}, gets: map[string]int{}, met: make(chan struct{}),
		slow: map[string]time.Duration{}, lost: map[string]bool{}}
}

func (f *flights) Get(ctx context.Context, rc object.ReadCap, out io.Writer, rng *engine.Range) error {
	c := rc.String()
	f.mu.Lock()
	f.gets[c]++
	size, file := f.files[c]
	slow, lost := f.slow[c], f.lost[c]
	if file {
		f.now++
		f.bytes += size
		f.most = max(f.most, f.now)
		if f.now > 1 && f.bytes > bytesAtOnce && f.over == "" {
			f.over = fmt.Sprintf("%d files of %d bytes together", f.now, f.bytes)
		}
		if f.meet > 0 && f.now == f.meet {
			select {
			case <-f.met:
			default:
				close(f.met)
			}
		}
	}
	f.mu.Unlock()
	if file {
		defer func() {
			f.mu.Lock()
			f.now--
			f.bytes -= size
			f.mu.Unlock()
		}()
		if f.meet > 0 {
			select {
			case <-f.met:
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Second):
				f.t.Errorf("%d files were never read at the same time", f.meet)
				f.mu.Lock()
				select {
				case <-f.met:
				default:
					close(f.met) // said once: the others do not wait
				}
				f.mu.Unlock()
			}
		}
		if f.stay != nil {
			select {
			case <-f.stay:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if slow > 0 {
		select {
		case <-time.After(slow):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if lost {
		return engine.ErrNotReadable
	}
	return f.Engine.Get(ctx, rc, out, rng)
}

// stored is a file whose bytes are an object of their own.
func (f *flights) stored(name, content string) snapshot.Entry {
	f.t.Helper()
	rc, err := f.Engine.Put(context.Background(), strings.NewReader(content), int64(len(content)))
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.files[rc.String()] = int64(len(content))
	f.mu.Unlock()
	return snapshot.Entry{Name: []byte(name), UTF8: true, Kind: snapshot.KindFile, Size: int64(len(content)), Mode: 0o644, Cap: rc.String()}
}

// atOnce sets how much a restore has in flight, for one test.
func atOnce(t *testing.T, files int, bytes int64) {
	was, wasBytes := filesAtOnce, bytesAtOnce
	filesAtOnce, bytesAtOnce = files, bytes
	t.Cleanup(func() { filesAtOnce, bytesAtOnce = was, wasBytes })
}

// contents is what is under a folder: every file's bytes by its path.
func contents(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range below(t, root) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		out[p] = string(b)
	}
	return out
}

// A restore reads several files at the same time, as many as it has room
// for and no more, and what it writes is what the snapshot has.
func TestARestoreReadsSeveralFilesAtOnce(t *testing.T) {
	f := newFlights(t, fake())
	f.meet = filesAtOnce
	_, target, _ := place(t)
	want := map[string]string{}
	var top []snapshot.Entry
	for _, d := range []string{"", "one", "two"} {
		var entries []snapshot.Entry
		for i := 0; i < 15; i++ {
			name := fmt.Sprintf("f%02d.txt", i)
			content := strings.Repeat(d+"/"+name+"\n", 20)
			entries = append(entries, f.stored(name, content))
			want[path.Join(d, name)] = content
		}
		if d == "" {
			top = append(top, entries...)
		} else {
			top = append(top, sub(d, dir(t, f.Engine, entries...)))
		}
	}
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, top...)))}
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil || rep.Files != 45 || rep.Dirs != 2 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	got := contents(t, target)
	if len(got) != len(want) {
		t.Fatalf("%d files restored of %d: %v", len(got), len(want), below(t, target))
	}
	for p, content := range want {
		if got[p] != content {
			t.Fatalf("%s was restored as %q", p, got[p])
		}
	}
	if f.most != filesAtOnce {
		t.Fatalf("%d files were read at once; a restore has room for %d", f.most, filesAtOnce)
	}
	for c, n := range f.gets {
		if n != 1 {
			t.Fatalf("an object was read %d times: %s", n, c[:12])
		}
	}
}

// The files in flight are bounded in bytes too: a file of more than the
// room is read alone, and two that do not fit together are read one
// after the other.
func TestALargeFileIsReadAlone(t *testing.T) {
	atOnce(t, 8, 10_000)
	f := newFlights(t, fake())
	_, target, _ := place(t)
	var entries []snapshot.Entry
	for _, size := range []int{9000, 9001, 9002, 50_000} {
		en := f.stored(fmt.Sprintf("large-%d", size), strings.Repeat("x", size))
		// Long enough to be read with another, were it let in beside it.
		f.slow[en.Cap] = 100 * time.Millisecond
		entries = append(entries, en)
	}
	for i := 0; i < 20; i++ {
		entries = append(entries, f.stored(fmt.Sprintf("small-%02d", i), strings.Repeat(fmt.Sprint(i%10), 100+i)))
	}
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, entries...)))}
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil || rep.Files != 24 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	if f.over != "" {
		t.Fatalf("read at the same time: %s; the room is %d bytes", f.over, bytesAtOnce)
	}
	if got := contents(t, target); len(got) != 24 || len(got["large-50000"]) != 50_000 {
		t.Fatalf("restored: %v", below(t, target))
	}
}

// The exceptions of a restore are listed in the order of the snapshot,
// whichever file came back first.
func TestTheExceptionsOfARestoreAreInTheSnapshotsOrder(t *testing.T) {
	f := newFlights(t, fake())
	_, target, _ := place(t)
	lost := func(name string, takes time.Duration) snapshot.Entry {
		en := f.stored(name, "the bytes of "+name)
		f.lost[en.Cap], f.slow[en.Cap] = true, takes
		return en
	}
	gone := sub("c3-unreadable", dir(t, f.Engine, file("never", "x")))
	f.lost[gone.Cap] = true
	// In a listing the names are in the order of their bytes.
	src := dir(t, f.Engine,
		file("F", "the first of two names that differ in case"),
		lost("a-lost", 300*time.Millisecond), // the first to be asked for and the last to fail
		snapshot.Entry{Name: []byte("b-skipped"), UTF8: true, Kind: snapshot.KindSkipped, Reason: "unreadable"},
		sub("c", dir(t, f.Engine, file("..", "x"), lost("c1-lost", 150*time.Millisecond), gone, f.stored("c4", "comes back"))),
		lost("d-lost", 0),
		sub("e", dir(t, f.Engine, lost("e1-lost", 0))),
		file("f", "the second"),
		lost("z-lost", 0),
	)
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", src))}
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// One line each, each about its entry; the texts of two differ on
	// Windows, where the name ".." is written under another.
	want := []string{"a-lost: ", "b-skipped: not in the snapshot (unreadable)", "..: ", "c1-lost: ", "c3-unreadable: ", "d-lost: ", "e1-lost: ", "f: restored as f.restored-duplicate", "z-lost: "}
	if len(rep.Exceptions) != len(want) {
		t.Fatalf("%d exceptions of %d:\n%s", len(rep.Exceptions), len(want), strings.Join(rep.Exceptions, "\n"))
	}
	for i, w := range want {
		if !strings.Contains(rep.Exceptions[i], w) {
			t.Fatalf("exception %d is not the one about %q:\n%s", i+1, w, strings.Join(rep.Exceptions, "\n"))
		}
	}
	// F, f and c4 on every system; ".." too where it is written under
	// another name.
	if got := below(t, target); int(rep.Files) != len(got) || rep.Files < 3 || rep.Dirs != 2 {
		t.Fatalf("report: %+v; restored: %v", rep, got)
	}
}

// A folder's time is set after everything in it is written, also what is
// written last and deep below it.
func TestAFoldersTimeIsSetAfterWhatIsInIt(t *testing.T) {
	f := newFlights(t, fake())
	at := func(day int) int64 { return time.Date(2021, 3, day, 12, 0, 0, 0, time.UTC).UnixNano() }
	folder := func(name string, day int, entries ...snapshot.Entry) snapshot.Entry {
		en := sub(name, dir(t, f.Engine, entries...))
		en.Mtime = at(day)
		return en
	}
	several := func(prefix string, takes time.Duration) []snapshot.Entry {
		var out []snapshot.Entry
		for i := 0; i < 12; i++ {
			en := f.stored(fmt.Sprintf("%s-%02d", prefix, i), fmt.Sprintf("%s %d", prefix, i))
			f.slow[en.Cap] = takes
			out = append(out, en)
		}
		return out
	}
	// The files of the folders above come back after the folders below
	// them are whole, and the deepest file last of all.
	last := f.stored("last", "the last to come back")
	f.slow[last.Cap] = 300 * time.Millisecond
	deep := folder("deep", 4, append(several("deep", 0), last)...)
	mid := folder("mid", 3, append(several("mid", 60*time.Millisecond), deep, folder("empty", 5))...)
	src := dir(t, f.Engine, append(several("top", 120*time.Millisecond), folder("outer", 2, mid, file("kept-in-the-listing", "x")))...)
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", src))}
	// Whether this system sets a folder's time at all, the way a restore
	// does it.
	_, target, probe := place(t)
	root, err := os.OpenRoot(probe)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("folder", 0o755); err != nil {
		t.Fatal(err)
	}
	day := time.Unix(0, at(1))
	_ = root.Chtimes("folder", day, day)
	if fi, err := root.Stat("folder"); err != nil || fi.ModTime().Unix() != day.Unix() {
		t.Skipf("a folder's time is not set on this system: %v", err)
	}
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil || rep.Files != 38 || rep.Dirs != 4 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	for p, day := range map[string]int{"outer": 2, "outer/mid": 3, "outer/mid/deep": 4, "outer/mid/empty": 5} {
		fi, err := os.Stat(filepath.Join(target, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		if got, want := fi.ModTime().Unix(), time.Unix(0, at(day)).Unix(); got != want {
			t.Errorf("%s has the time %s; the snapshot has %s", p, fi.ModTime().UTC(), time.Unix(0, at(day)).UTC())
		}
	}
}

// A link whose name is too long for the file that holds a name beside it
// is restored as it was when no name was held: at its name, beside itself
// when it is there, and over itself when the restore overwrites.
func TestALinkWithALongNameIsRestored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	e := fake()
	_, target, _ := place(t)
	long := strings.Repeat("l", 244)
	if f, err := os.Create(filepath.Join(target, long+restoring)); err == nil {
		_ = f.Close()
		t.Skip("this disk takes a name of 258 bytes")
	}
	restored := func(to string, opts Options) *Report {
		t.Helper()
		snap := &snapshot.Snapshot{Top: dir(t, e, sub("/src", dir(t, e, link(long, to))))}
		rep, err := Restore(context.Background(), e, snap, []string{"/src"}, target, opts)
		if err != nil || rep.Symlinks != 1 {
			t.Fatalf("restore: %+v, %v", rep, err)
		}
		return rep
	}
	points := func(name, to string) {
		t.Helper()
		if got, err := os.Readlink(filepath.Join(target, name)); err != nil || got != to {
			t.Fatalf("the link points to %q, not to %q: %v", got, to, err)
		}
	}
	if rep := restored("first", Options{}); len(rep.Exceptions) != 0 {
		t.Fatalf("exceptions: %q", rep.Exceptions)
	}
	points(long, "first")
	if rep := restored("second", Options{}); len(rep.Exceptions) != 1 || !strings.Contains(rep.Exceptions[0], "exists: written as") {
		t.Fatalf("exceptions: %q", rep.Exceptions)
	}
	points(long, "first")
	points(long+".restored", "second")
	if rep := restored("third", Options{Overwrite: true}); len(rep.Exceptions) != 0 {
		t.Fatalf("exceptions: %q", rep.Exceptions)
	}
	points(long, "third")
}

// Two entries that are one file to the target are not written into each
// other: the one that comes second to the name is written beside it. The
// disk says which file is which, so the two names here are two links to
// one file.
func TestANameIsHeldWhileItIsWritten(t *testing.T) {
	folder := t.TempDir()
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	d := &dest{root: root, base: folder}
	take := func(p string, overwrite bool, want string) *held {
		t.Helper()
		got, h, err := d.take(p, overwrite)
		if err != nil || got != want {
			t.Fatalf("%s was to be written at %s: at %s, %v", p, want, got, err)
		}
		return h
	}
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(folder, p))
		return string(b)
	}
	x := take("x", false, "x")
	if _, err := x.f.WriteString("first"); err != nil {
		t.Fatal(err)
	}
	// The same name again, from a folder that is this one under another
	// name.
	again := take("x", false, "x.restored")
	// And another name the disk takes for the same file: a second link
	// to it, where the disk makes one of a file that is open.
	left := 2
	linked := os.Link(filepath.Join(folder, "x"+restoring), filepath.Join(folder, "y"+restoring))
	if linked != nil {
		t.Logf("no second link to the file here, and that part is not tried: %v", linked)
	} else {
		left = 3
		y := take("y", false, "y.restored")
		if _, err := y.f.WriteString("second"); err != nil {
			t.Fatal(err)
		}
		if err := d.done("y.restored", y); err != nil {
			t.Fatal(err)
		}
		if read("y.restored") != "second" {
			t.Fatalf("y.restored is %q", read("y.restored"))
		}
	}
	d.drop("x.restored", again)
	if err := d.done("x", x); err != nil {
		t.Fatal(err)
	}
	if read("x") != "first" {
		t.Fatalf("x is %q", read("x"))
	}
	if linked == nil {
		// The second link goes once the file is closed: no system minds
		// that.
		if err := os.Remove(filepath.Join(folder, "y"+restoring)); err != nil {
			t.Fatal(err)
		}
	}
	// What is whole is found by the one that comes after it, and written
	// over only by a restore that overwrites.
	d.drop("x.restored", take("x", false, "x.restored"))
	d.drop("x", take("x", true, "x"))
	// A file left by a restore that did not end is written over.
	if err := os.WriteFile(filepath.Join(folder, "z"+restoring), []byte("half of an older restore"), 0o600); err != nil {
		t.Fatal(err)
	}
	z := take("z", false, "z")
	if _, err := z.f.WriteString("whole"); err != nil {
		t.Fatal(err)
	}
	if err := d.done("z", z); err != nil {
		t.Fatal(err)
	}
	if read("x") != "first" || read("z") != "whole" {
		t.Fatalf("x is %q and z is %q", read("x"), read("z"))
	}
	if got := below(t, folder); len(got) != left || len(d.writing) != 0 {
		t.Fatalf("left in the folder: %v; still held: %d", got, len(d.writing))
	}
}

// On a disk that does not tell two ways of writing an accent apart, two
// files whose names differ only in that are both restored, one beside the
// other, and none into the other.
func TestTwoNamesThatAreOneFileToTheDisk(t *testing.T) {
	one, other := "cafe\u0301.txt", "caf\u00e9.txt"
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, one), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(probe, other)); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	f := newFlights(t, fake())
	f.meet = 2
	_, target, _ := place(t)
	a, b := f.stored(one, strings.Repeat("the first of the two\n", 500)), f.stored(other, strings.Repeat("the second, as long\n", 500))
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, a, b)))}
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
	if err != nil || rep.Files != 2 || len(rep.Exceptions) != 1 || !strings.Contains(rep.Exceptions[0], "exists: written as") {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	got := map[string]bool{}
	for _, content := range contents(t, target) {
		got[content] = true
	}
	if len(got) != 2 || !got[strings.Repeat("the first of the two\n", 500)] || !got[strings.Repeat("the second, as long\n", 500)] {
		t.Fatalf("restored: %v", below(t, target))
	}
}

// The folders of the top are restored one after the other: one of them
// can be inside another, and what the second writes finds what the first
// wrote.
func TestTheFoldersOfTheTopAreRestoredOneAfterTheOther(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("separators in a name are replaced on Windows")
	}
	f := newFlights(t, fake())
	_, target, _ := place(t)
	first := f.stored("f.txt", "from the folder above")
	f.slow[first.Cap] = 200 * time.Millisecond
	top := dir(t, f.Engine,
		sub("/src", dir(t, f.Engine, sub("in", dir(t, f.Engine, first)))),
		sub("/src/in", dir(t, f.Engine, f.stored("f.txt", "from the folder inside it"))),
	)
	rep, err := Restore(context.Background(), f, &snapshot.Snapshot{Top: top}, nil, target, Options{})
	if err != nil || rep.Files != 2 || len(rep.Exceptions) != 1 || rep.Exceptions[0] != "f.txt exists: written as f.txt.restored" {
		t.Fatalf("restore: %+v, %v", rep, err)
	}
	got := contents(t, target)
	if got["src/in/f.txt"] != "from the folder above" || got["src/in/f.txt.restored"] != "from the folder inside it" || len(got) != 2 {
		t.Fatalf("restored: %q", got)
	}
}

// A restore that is stopped with files in flight ends with that, reads
// nothing more, and leaves no half of a file.
func TestAStoppedRestoreLeavesNoHalfFile(t *testing.T) {
	f := newFlights(t, fake())
	f.meet, f.stay = filesAtOnce, make(chan struct{})
	_, target, _ := place(t)
	entries := []snapshot.Entry{file("kept-in-the-listing", "whole")}
	for i := 0; i < 30; i++ {
		entries = append(entries, f.stored(fmt.Sprintf("f%02d", i), strings.Repeat("x", 100+i)))
	}
	snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, entries...)))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-f.met
		cancel()
	}()
	rep, err := Restore(ctx, f, snap, []string{"/src"}, target, Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a stopped restore ended with %v", err)
	}
	if got := below(t, target); len(got) != 1 || got[0] != "kept-in-the-listing" || rep.Files != 1 {
		t.Fatalf("after the stop: %v, and the report says %+v", got, rep)
	}
	read := 0
	for c := range f.files {
		read += f.gets[c]
	}
	if read != filesAtOnce {
		t.Fatalf("%d files were asked for; %d were in flight when the restore was stopped", read, filesAtOnce)
	}
}

// What a caller asks to be told of the objects a restore reads, it is
// told by one goroutine at a time.
func TestARestoresCallerIsToldByOneAtATime(t *testing.T) {
	e := fake()
	f := newFlights(t, e)
	f.meet = filesAtOnce
	_, target, _ := place(t)
	var entries []snapshot.Entry
	for i := 0; i < 24; i++ {
		en := f.stored(fmt.Sprintf("f%02d", i), strings.Repeat("y", 200+i))
		rc, err := object.ParseReadCap(en.Cap)
		if err != nil {
			t.Fatal(err)
		}
		// Under a delete token on a server: what a caller is told of.
		if err := e.Delete(context.Background(), rc); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, en)
	}
	snap := &snapshot.Snapshot{Top: dir(t, e, sub("/src", dir(t, e, entries...)))}
	var busy atomic.Bool
	told := 0
	rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{Marked: func(object.ReadCap, *engine.Health) {
		if !busy.CompareAndSwap(false, true) {
			t.Error("the caller was told by two goroutines at once")
		}
		time.Sleep(time.Millisecond)
		told++
		busy.Store(false)
	}})
	if err != nil || rep.Files != 24 || told != 24 {
		t.Fatalf("restore: %+v, %v; told of %d objects", rep, err, told)
	}
}

// The test of a sample reads its files several at the same time, and
// tells of them in the sample's order.
func TestTheSampleTestReadsSeveralFilesAtOnce(t *testing.T) {
	w := newWalked(t)
	files := map[string]int{}
	for i := 0; i < 30; i++ {
		files[fmt.Sprintf("f%02d", i)] = 1000 + i
	}
	snap := w.set("docs", files)
	f := newFlights(t, w.e)
	for _, rc := range w.caps {
		f.files[rc.String()] = int64(rc.Size)
	}
	f.meet = filesAtOnce
	// Two of the sample do not come back, the first of them last.
	folder := snap.Folders[0]
	a, b := w.caps[filepath.Join(folder, "f03")].String(), w.caps[filepath.Join(folder, "f11")].String()
	f.lost[a], f.lost[b], f.slow[a] = true, true, 200*time.Millisecond
	v, err := Verify(context.Background(), f, snap, 20, w.at)
	if err != nil || v.Sampled != 20 || v.Verified != 18 || v.Compared != 18 || v.Unchanged != 18 || len(v.Failed) != 2 {
		t.Fatalf("the sample: %+v, %v", v, err)
	}
	if !strings.Contains(v.Failed[0], "f03: ") || !strings.Contains(v.Failed[1], "f11: ") {
		t.Fatalf("what did not come back, in the sample's order: %q", v.Failed)
	}
	if f.most != filesAtOnce {
		t.Fatalf("%d files were read at once; a test has room for %d", f.most, filesAtOnce)
	}
}

// The walking test reads several files at the same time, each once.
func TestTheWalkReadsSeveralFilesAtOnce(t *testing.T) {
	w := newWalked(t)
	files := map[string]int{}
	for i := 0; i < 30; i++ {
		files[fmt.Sprintf("f%02d", i)] = 1000 + i
		files[fmt.Sprintf("sub/g%02d", i)] = 500 + i
	}
	w.set("docs", files)
	f := newFlights(t, w.e)
	for _, rc := range w.caps {
		f.files[rc.String()] = int64(rc.Size)
	}
	f.meet = filesAtOnce
	w.eng = f
	began := w.at.Add(time.Hour)
	v, err := w.run(WalkOptions{Min: 100, For: time.Hour}, time.Second)
	if err != nil || v.Sampled != 60 || v.Verified != 60 || v.Compared != 60 || len(v.Failed) != 0 || v.Tested != 1 {
		t.Fatalf("the walk: %+v, %v", v, err)
	}
	if got := strings.Count(w.read(began), " ") + 1; got != 60 {
		t.Fatalf("%d files are noted as read back", got)
	}
	if f.most != filesAtOnce {
		t.Fatalf("%d files were read at once; a test has room for %d", f.most, filesAtOnce)
	}
	for c, n := range f.gets {
		if n != 1 {
			t.Fatalf("an object was read %d times: %s", n, c[:12])
		}
	}
}

// A test's part of the walk is counted with the files in flight: it
// begins no file beyond its part while those may still make it, and
// goes on when one of them did not come back.
func TestTheWalksPartWithFilesInFlight(t *testing.T) {
	w := newWalked(t)
	snap := w.set("docs", map[string]int{"a": 1000, "b": 1000, "c": 1000, "d": 1000, "e": 1000, "f": 1000, "g": 1000, "h": 1000})
	f := newFlights(t, w.e)
	for _, rc := range w.caps {
		f.files[rc.String()] = int64(rc.Size)
		// Long enough to be in flight when the next file is thought of.
		f.slow[rc.String()] = 100 * time.Millisecond
	}
	w.eng = f
	// A quarter of what the snapshot holds is two files of eight.
	began := w.at.Add(time.Hour)
	v, err := w.run(WalkOptions{Min: 1, For: time.Hour, Share: 0.25}, time.Second)
	if err != nil || v.Sampled != 2 || v.Bytes != 2000 || f.most != 2 {
		t.Fatalf("a quarter of the walk: %+v, %v; %d files at once", v, err, f.most)
	}
	if got := w.read(began); got != "docs/a docs/b" {
		t.Fatalf("a quarter of the walk read %q", got)
	}
	// The first of the next two does not come back: a third is read.
	f.lost[w.caps[filepath.Join(snap.Folders[0], "c")].String()] = true
	began = w.at.Add(time.Hour)
	v, err = w.run(WalkOptions{Min: 1, For: time.Hour, Share: 0.25}, time.Second)
	if err != nil || v.Sampled != 3 || v.Bytes != 2000 || len(v.Failed) != 1 {
		t.Fatalf("a quarter of the walk, one file lost: %+v, %v", v, err)
	}
	if got := w.read(began); got != "docs/d docs/e" {
		t.Fatalf("a quarter of the walk, one file lost, read %q", got)
	}
}

// A walking test with no bounds at all reads one file: the first is read
// whatever the bounds, and they are looked at before the second.
func TestAWalkWithNoBoundsReadsOneFile(t *testing.T) {
	w := newWalked(t)
	w.set("docs", map[string]int{"a": 1000, "b": 1000, "c": 1000})
	began := w.at.Add(time.Hour)
	v, err := w.run(WalkOptions{}, time.Second)
	if err != nil || v.Sampled != 1 || v.Verified != 1 {
		t.Fatalf("a walk with no bounds: %+v, %v", v, err)
	}
	if got := w.read(began); got != "docs/a" {
		t.Fatalf("a walk with no bounds read %q", got)
	}
}

// single is a device's records, clock and free space as a caller may
// have them: not made to be asked by two goroutines at once.
type single struct {
	t    *testing.T
	db   Records
	busy atomic.Bool
	now  time.Time
}

func (s *single) alone() func() {
	if !s.busy.CompareAndSwap(false, true) {
		s.t.Error("the caller's records, clock or free space were asked by two goroutines at once")
	}
	time.Sleep(200 * time.Microsecond)
	return func() { s.busy.Store(false) }
}

func (s *single) LeastRestored(folders []string, seen time.Time, after *localdb.Untested, limit int) ([]localdb.Untested, error) {
	defer s.alone()()
	// A few at a time, so the records are asked while files are in flight.
	return s.db.LeastRestored(folders, seen, after, min(limit, 3))
}

func (s *single) MarkRestored(p string, at time.Time) error {
	defer s.alone()()
	return s.db.MarkRestored(p, at)
}

// The records, the clock and the free space a walking test is given are
// asked by one goroutine at a time, with several files in flight.
func TestAWalksCallerIsAskedByOneAtATime(t *testing.T) {
	w := newWalked(t)
	files := map[string]int{}
	for i := 0; i < 40; i++ {
		files[fmt.Sprintf("f%02d", i)] = 800 + i
	}
	w.set("docs", files)
	f := newFlights(t, w.e)
	for _, rc := range w.caps {
		f.files[rc.String()] = int64(rc.Size)
	}
	f.meet = filesAtOnce
	s := &single{t: t, db: w.db, now: w.at.Add(time.Hour)}
	v, err := Walk(context.Background(), f, s, w.snaps, WalkOptions{Min: 1, For: time.Hour,
		Now:  func() time.Time { defer s.alone()(); s.now = s.now.Add(time.Second); return s.now },
		Room: func(string) (int64, error) { defer s.alone()(); return 1 << 40, nil },
	})
	if err != nil || v.Sampled != 40 || v.Verified != 40 || len(v.Failed) != 0 {
		t.Fatalf("the walk: %+v, %v", v, err)
	}
}
