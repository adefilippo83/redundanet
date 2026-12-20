package restore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// tooLongFor skips a test of names that have no room for restoring after
// them where the disk takes the name with it, or does not take the name.
func tooLongFor(t *testing.T, folder, name string) {
	t.Helper()
	if f, err := os.Create(filepath.Join(folder, name+restoring)); err == nil {
		_ = f.Close()
		_ = os.Remove(filepath.Join(folder, name+restoring))
		t.Skipf("this disk takes a name of %d bytes", len(name+restoring))
	}
	f, err := os.Create(filepath.Join(folder, name))
	if err != nil {
		t.Skipf("this disk takes no name of %d bytes: %v", len(name), err)
	}
	_ = f.Close()
	if err := os.Remove(filepath.Join(folder, name)); err != nil {
		t.Fatal(err)
	}
}

// names lists what a folder holds.
func names(t *testing.T, folder string) []string {
	t.Helper()
	list, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

// A file whose name has no room for what a file is written under until it
// is whole was backed up and not restored, up to 3.0.73: the disk refused
// the longer name and the file was an exception. It is written under a
// short name in the same folder and given its own when it is whole, with
// its time and its bits, and nothing is left beside it.
func TestAFileWithALongNameIsRestored(t *testing.T) {
	_, target, _ := place(t)
	// 250 bytes: a name most disks take, with five bytes to spare.
	long, tiny := strings.Repeat("n", 246)+".txt", strings.Repeat("i", 250)
	tooLongFor(t, target, long)
	f := newFlights(t, fake())
	content := strings.Repeat("a file with a long name\n", 400)
	var bigCap string
	restored := func(content string, opts Options) *Report {
		t.Helper()
		big := f.stored(long, content)
		bigCap = big.Cap
		big.Mtime, big.Mode = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).UnixNano(), 0o640
		snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, big, file(tiny, "kept in the listing"), f.stored("short.txt", "beside it"))))}
		rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, opts)
		if err != nil {
			t.Fatalf("restore: %+v, %v", rep, err)
		}
		return rep
	}
	// What an agent that stopped in the middle of a restore left under
	// the file's short name is written over.
	if err := os.WriteFile(filepath.Join(target, beside(long)), []byte(strings.Repeat("left by a restore that stopped", 1000)), 0o600); err != nil {
		t.Fatal(err)
	}
	rep := restored(content, Options{})
	if rep.Files != 3 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v", rep)
	}
	got := contents(t, target)
	if got[long] != content || got[tiny] != "kept in the listing" || got["short.txt"] != "beside it" || len(got) != 3 {
		t.Fatalf("restored %v", names(t, target))
	}
	if n := names(t, target); len(n) != 3 {
		t.Fatalf("something was left beside the files: %v", n)
	}
	fi, err := os.Stat(filepath.Join(target, long))
	if err != nil {
		t.Fatal(err)
	}
	if fi.ModTime().Unix() != time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).Unix() {
		t.Fatalf("the file has the time %s", fi.ModTime().UTC())
	}

	// The names are there now, and neither has room for ".restored"
	// after it: the files are exceptions, what is there stays, and
	// nothing is left of the try.
	rep = restored("other bytes", Options{})
	if rep.Files != 1 || len(rep.Exceptions) != 3 {
		t.Fatalf("a restore over names with no room beside them: %+v", rep)
	}
	if got := contents(t, target); got[long] != content || got[tiny] != "kept in the listing" {
		t.Fatalf("a file that was there was changed by a restore that does not overwrite: %v", names(t, target))
	}
	if n := names(t, target); len(n) != 4 {
		t.Fatalf("something was left beside the files: %v", n)
	}
	// Where the disk says of the name itself that it is too long, the
	// file is not read from the servers for it first.
	if !runtime_windows() && f.gets[bigCap] != 0 {
		t.Fatalf("a file that has no name to be written under was read %d times", f.gets[bigCap])
	}

	// A restore that overwrites puts the new bytes there.
	if rep := restored("other bytes", Options{Overwrite: true}); rep.Files != 3 || len(rep.Exceptions) != 0 {
		t.Fatalf("a restore that overwrites: %+v", rep)
	}
	if got := contents(t, target); got[long] != "other bytes" {
		t.Fatalf("the file was not overwritten: %v", names(t, target))
	}
	if n := names(t, target); len(n) != 4 {
		t.Fatalf("something was left beside the files: %v", n)
	}
}

// A long name that still has room for ".restored" after it is written
// beside the file that is there, as a short one is.
func TestAFileWithALongNameIsWrittenBesideOneThatIsThere(t *testing.T) {
	_, target, _ := place(t)
	long := strings.Repeat("m", 244)
	tooLongFor(t, target, long)
	f := newFlights(t, fake())
	restored := func(content string) *Report {
		t.Helper()
		snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, f.stored(long, content))))}
		rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
		if err != nil || rep.Files != 1 {
			t.Fatalf("restore: %+v, %v", rep, err)
		}
		return rep
	}
	if rep := restored("the first"); len(rep.Exceptions) != 0 {
		t.Fatalf("exceptions: %q", rep.Exceptions)
	}
	if rep := restored("the second"); len(rep.Exceptions) != 1 || !strings.Contains(rep.Exceptions[0], "exists: written as") {
		t.Fatalf("exceptions: %q", rep.Exceptions)
	}
	got := contents(t, target)
	if got[long] != "the first" || got[long+".restored"] != "the second" || len(names(t, target)) != 2 {
		t.Fatalf("restored %v", names(t, target))
	}
}

// A file that is whole is given its name only if what is at the name is
// still what was there when the name was taken. The file it is written to
// meanwhile does not always hold the name: one written under a short name
// of its own is another file than its other spelling's, and the second of
// the two would be given the name over the first. Whatever came to the
// name meanwhile, the entry is written beside it.
func TestWhatCameToANameMeanwhileIsNotWrittenOver(t *testing.T) {
	folder := t.TempDir()
	root, err := os.OpenRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	d := &dest{root: root, base: folder}
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	whole := func(asked string, overwrite bool, content string) (*held, string) {
		t.Helper()
		p, h, err := d.take(asked, overwrite)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.f.WriteString(content); err != nil {
			t.Fatal(err)
		}
		return h, p
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// Nothing was at the name, and something is now.
	h, p := whole("free", false, "the entry")
	write("free", "came meanwhile")
	if got, err := d.done(p, h); err != nil || got != "free.restored" {
		t.Fatalf("an entry whose name was taken meanwhile was written at %q: %v", got, err)
	}
	if read("free") != "came meanwhile" || read("free.restored") != "the entry" {
		t.Fatalf("free: %q, free.restored: %q", read("free"), read("free.restored"))
	}

	// A file was at the name, to be overwritten, and another is now. It
	// came by a rename, as a restored file does.
	write("old", "to be overwritten")
	h, p = whole("old", true, "the entry")
	write("new", "came meanwhile")
	if err := os.Rename(filepath.Join(folder, "new"), filepath.Join(folder, "old")); err != nil {
		t.Fatal(err)
	}
	if got, err := d.done(p, h); err != nil || got != "old.restored" {
		t.Fatalf("an entry whose name another file took meanwhile was written at %q: %v", got, err)
	}
	if read("old") != "came meanwhile" || read("old.restored") != "the entry" {
		t.Fatalf("old: %q, old.restored: %q", read("old"), read("old.restored"))
	}

	// The file that was at the name is still the one there: overwritten.
	write("same", "to be overwritten")
	h, p = whole("same", true, "the entry")
	if got, err := d.done(p, h); err != nil || got != "same" || read("same") != "the entry" {
		t.Fatalf("a file to be overwritten: written at %q, %v", got, err)
	}

	// The name beside is taken too: the next one is.
	h, p = whole("twice", false, "the entry")
	write("twice", "came meanwhile")
	write("twice.restored", "and this")
	if got, err := d.done(p, h); err != nil || got != "twice.restored.restored" {
		t.Fatalf("an entry whose name and the name beside it were taken was written at %q: %v", got, err)
	}
	if read("twice") != "came meanwhile" || read("twice.restored") != "and this" {
		t.Fatal("a file that came meanwhile was written over")
	}

	// A link is written by the same rule.
	if runtime_windows() {
		return
	}
	p, h, err = d.take("door", false)
	if err != nil {
		t.Fatal(err)
	}
	write("door", "came meanwhile")
	if got, err := d.link(p, h, "somewhere"); err != nil || got != "door.restored" {
		t.Fatalf("a link whose name was taken meanwhile was written at %q: %v", got, err)
	}
	if to, err := os.Readlink(filepath.Join(folder, "door.restored")); err != nil || to != "somewhere" || read("door") != "came meanwhile" {
		t.Fatalf("door.restored points to %q: %v", to, err)
	}
	for _, n := range names(t, folder) {
		if strings.HasSuffix(n, restoring) {
			t.Fatalf("%s was left", n)
		}
	}
}

// Two names that are one file to the disk, one of them with no room for
// restoring after it: the two are written to two files, and the one that
// is whole second is written beside the first, whichever it is.
func TestALongNameAndItsOtherSpellingStayApart(t *testing.T) {
	// The second spelling is the longer one: the first has room for
	// restoring after it and the second has not, at some length that the
	// disk decides, since disks count a name's length in different units.
	probe := t.TempDir()
	if err := os.WriteFile(filepath.Join(probe, "\u00e9"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(probe, "e\u0301")); err != nil {
		t.Skip("this disk tells the two names apart")
	}
	takes := func(name string) bool {
		f, err := os.Create(filepath.Join(probe, name))
		if err != nil {
			return false
		}
		_ = f.Close()
		return os.Remove(filepath.Join(probe, name)) == nil
	}
	var one, other string
	for n := 225; n < 250 && one == ""; n++ {
		pad := strings.Repeat("n", n) + ".txt"
		if a, b := "\u00e9"+pad, "e\u0301"+pad; takes(a+restoring) && takes(b) && !takes(b+restoring) {
			one, other = a, b
		}
	}
	if one == "" {
		t.Skip("on this disk no name has room for restoring after it while its other spelling has none")
	}
	first, second := strings.Repeat("the first of the two\n", 500), strings.Repeat("the second, as long\n", 500)
	for _, last := range []string{one, other} {
		f := newFlights(t, fake())
		f.meet = 2
		_, target, _ := place(t)
		a, b := f.stored(one, first), f.stored(other, second)
		// Both are read at once, and the one named is whole last.
		slow := a
		if last == other {
			slow = b
		}
		f.slow[slow.Cap] = 300 * time.Millisecond
		snap := &snapshot.Snapshot{Top: dir(t, f.Engine, sub("/src", dir(t, f.Engine, a, b)))}
		rep, err := Restore(context.Background(), f, snap, []string{"/src"}, target, Options{})
		if err != nil || rep.Files != 2 || len(rep.Exceptions) != 1 || !strings.Contains(rep.Exceptions[0], "exists: written as") {
			t.Fatalf("with the name of %d bytes whole last: %+v, %v", len(last), rep, err)
		}
		got := map[string]bool{}
		for _, content := range contents(t, target) {
			got[content] = true
		}
		if len(got) != 2 || !got[first] || !got[second] || len(names(t, target)) != 2 {
			t.Fatalf("with the name of %d bytes whole last, restored: %d files", len(last), len(names(t, target)))
		}
	}
}

func runtime_windows() bool { return os.PathSeparator == '\\' }
