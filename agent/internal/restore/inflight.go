package restore

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/flight"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A restore reads several files and folders at the same time. One after
// the other, each small file was a few exchanges with the storage
// servers and the connection stood idle between them. filesAtOnce of
// them are read at once and no more than bytesAtOnce of them together,
// so a large file is read alone, as every file was.
//
// What comes out is what one file after the other gave: the same files
// under the same names, the folders' times set after what is in them,
// and the exceptions listed in the order of the snapshot. One thing is
// not as it was: of two entries that are one file to the target (see
// take), the one written beside the other was the later in the listing,
// and is now the one that came second to the name.

// How much a restore and a restore test have in flight: what a backup has.
var (
	filesAtOnce = flight.AtOnce
	bytesAtOnce = flight.Bytes
)

// tree is one restore of a directory.
type tree struct {
	e    engine.Engine
	dst  *dest
	opts Options

	// Under mu: the files in flight all tell of themselves.
	mu    sync.Mutex
	rep   *Report
	notes []note
}

// note is an exception and the entry it is about: its place in each
// listing on the way down from the directory that is restored. Sorted by
// that, the exceptions are in the order of the snapshot.
type note struct {
	at   []int
	text string
}

// folder is a directory being restored.
type folder struct {
	parent *folder
	p      string // inside the destination; empty for the directory that is restored
	at     []int
	mtime  int64
	// Under the tree's mu: what is still being written in it, and one for
	// its listing while that is gone through.
	open int
}

// work is one piece of a restore: a directory whose listing is read and
// gone through, or a file that is read.
type work struct {
	in *folder         // the directory the entry is in
	i  int             // which of its entries
	en *snapshot.Entry // the entry
	p  string          // where it is written

	// Of a directory.
	dir     *folder
	listing *snapshot.Directory // when it is read already
}

// restoreTree recreates a directory's entries in the destination. top
// says the directory is the snapshot's top, whose names are whole folder
// paths.
func restoreTree(ctx context.Context, e engine.Engine, d *snapshot.Directory, dst *dest, top bool, opts Options, rep *Report) (*Report, error) {
	t := &tree{e: e, dst: dst, opts: opts, rep: rep}
	if marked := opts.Marked; marked != nil {
		// The caller's, and called by one goroutine at a time.
		var mu sync.Mutex
		t.opts.Marked = func(rc object.ReadCap, h *engine.Health) {
			mu.Lock()
			defer mu.Unlock()
			marked(rc, h)
		}
	}
	room := flight.NewRoom(filesAtOnce, bytesAtOnce)
	root := &folder{open: 1}
	var err error
	if !top {
		err = flight.Run(ctx, room, weight, []work{{dir: root, listing: d}}, t.do)
	}
	// The top names each folder by its whole path, and one of them can
	// be inside another: they are restored one after the other, as they
	// were, each with its files side by side, so that the second finds
	// what the first wrote.
	seen := map[string]bool{}
	for i := 0; top && err == nil && i < len(d.Entries); i++ {
		var first []work
		if first, err = t.entry(ctx, root, d, i, true, seen, nil); err == nil {
			err = flight.Run(ctx, room, weight, first, t.do)
		}
	}
	slices.SortStableFunc(t.notes, func(a, b note) int { return slices.Compare(a.at, b.at) })
	for _, n := range t.notes {
		rep.Exceptions = append(rep.Exceptions, n.text)
	}
	return rep, err
}

// weight is what a piece of work counts for in the room: a file's bytes,
// a listing's.
func weight(w work) int64 {
	if w.dir == nil {
		return w.en.Size
	}
	if w.listing != nil {
		return 0
	}
	rc, err := object.ParseReadCap(w.en.Cap)
	if err != nil {
		return 0
	}
	return int64(rc.Size)
}

// note lists an exception about entry i of a directory.
func (t *tree) note(in *folder, i int, format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.notes = append(t.notes, note{in.entry(i), fmt.Sprintf(format, args...)})
}

// entry is where entry i of the directory is in the snapshot.
func (f *folder) entry(i int) []int { return append(slices.Clip(f.at), i) }

// do reads a file, or reads a directory's listing and goes through it in
// its order. Its error ends the restore: only that the restore was
// stopped does.
func (t *tree) do(ctx context.Context, w work, push func(...work)) error {
	if w.dir == nil {
		if err := t.write(ctx, w); err != nil {
			return err
		}
		t.leave(w.in)
		return nil
	}
	d, err := w.listing, error(nil)
	if d == nil {
		if d, err = Directory(ctx, t.e, w.en.Cap); err != nil {
			if ctx.Err() != nil {
				return err
			}
			// The folder is there, empty, and is not counted.
			t.note(w.in, w.i, "%s: %v", t.dst.path(w.dir.p), err)
			t.leave(w.in)
			return nil
		}
	}
	// Names that collide on a case-insensitive or normalizing target are
	// detected before any write; one gets a suffix and is listed.
	seen := map[string]bool{}
	var later []work
	for i := range d.Entries {
		if later, err = t.entry(ctx, w.dir, d, i, false, seen, later); err != nil {
			return err
		}
	}
	// The last pushed is taken first: pushed in reverse, the entries are
	// taken in their order.
	slices.Reverse(later)
	push(later...)
	t.leave(w.dir)
	return nil
}

// write writes a file or a link and tells of it. The error is ctx's.
func (t *tree) write(ctx context.Context, w work) error {
	wrote, n, err := writeEntry(ctx, t.e, w.en, t.dst, w.p, t.opts)
	if err != nil && ctx.Err() != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	// Said of what was written: an entry that was to go beside another
	// and failed is an exception for its failure alone.
	if wrote != w.p && err == nil {
		t.notes = append(t.notes, note{w.in.entry(w.i), fmt.Sprintf("%s exists: written as %s", w.en.NameString(), filepath.Base(wrote))})
	}
	switch {
	case err != nil:
		t.notes = append(t.notes, note{w.in.entry(w.i), fmt.Sprintf("%s: %v", t.dst.path(w.p), err)})
	case w.en.Kind == snapshot.KindSymlink:
		t.rep.Symlinks++
	default:
		t.rep.Files++
		t.rep.Bytes += n
	}
	return nil
}

// leave says one thing less is being written in a directory. The last
// one makes the directory whole: its time is set, after everything in
// it, and it is one thing less in the directory it is in.
func (t *tree) leave(f *folder) {
	for f != nil {
		t.mu.Lock()
		f.open--
		whole := f.open == 0
		if whole && f.parent != nil {
			t.rep.Dirs++
		}
		t.mu.Unlock()
		if !whole {
			return
		}
		if f.parent != nil && f.mtime != 0 {
			at := time.Unix(0, f.mtime)
			_ = t.dst.root.Chtimes(f.p, at, at)
		}
		f = f.parent
	}
}

// entry deals with entry i of a directory's listing, in the listing's
// order: it settles the entry's name, makes a directory, writes what
// takes no server (a link, a file kept in the listing) and adds to later
// what does: a directory to read, a file to read. seen is the names the
// entries before it were given. The error is ctx's.
func (t *tree) entry(ctx context.Context, in *folder, d *snapshot.Directory, i int, top bool, seen map[string]bool, later []work) ([]work, error) {
	if err := ctx.Err(); err != nil {
		return later, err
	}
	en := &d.Entries[i]
	name, mapped := safeName(en)
	name, ok := localName(name, top)
	if !ok {
		t.note(in, i, "%s: not a name a restore writes", en.NameString())
		return later, nil
	}
	if seen[strings.ToLower(name)] {
		name += ".restored-duplicate"
		mapped = true
	}
	seen[strings.ToLower(name)] = true
	if mapped {
		t.note(in, i, "%s: restored as %s", en.NameString(), name)
	}
	w := work{in: in, i: i, en: en, p: filepath.Join(in.p, name)}
	switch {
	case en.Kind == snapshot.KindDir:
		if err := t.dst.root.MkdirAll(w.p, 0o755); err != nil {
			t.note(in, i, "%s: %v", t.dst.path(w.p), err)
			return later, nil
		}
		w.dir = &folder{parent: in, p: w.p, at: in.entry(i), mtime: en.Mtime, open: 1}
	case en.Kind == snapshot.KindSkipped:
		t.note(in, i, "%s: not in the snapshot (%s)", en.NameString(), en.Reason)
		return later, nil
	case en.Kind != snapshot.KindFile || (en.Cap == "" && len(en.Chunks) == 0):
		// A link, a file kept in the listing, or what a restore does not
		// write: no server is asked, and it is done here.
		return later, t.write(ctx, w)
	}
	t.mu.Lock()
	in.open++
	t.mu.Unlock()
	return append(later, w), nil
}
