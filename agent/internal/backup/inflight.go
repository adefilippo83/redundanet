package backup

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A run has several files with the servers at the same time. One after
// the other, a file cost the questions and answers around its object and
// the link stood idle between them: a folder of small files took a few
// round trips for each, whatever the link could carry.
//
// The walk itself stays one: it goes through the folders in their order,
// and what it can tell of a file without the servers and without reading
// it, it does there, so a file the last snapshot holds is dealt with as it
// always was. A file that is to be asked about, read or stored is left to
// the background, filesAtOnce of them and no more than bytesAtOnce of
// them together, and the walk waits when there is no room: a file larger
// than that goes alone, as every file did, and what a run holds in memory
// and in the spool stays bounded. A folder's object is stored when the
// last thing in it is done with, by whoever did that, so the folders of a
// tree are stored side by side as well.
var (
	filesAtOnce       = 8
	bytesAtOnce int64 = 32 << 20
)

// room is how much the background holds now.
type room struct {
	mu    sync.Mutex
	files int
	bytes int64
	freed chan struct{} // closed when something leaves
}

// enter waits for room for one more piece of work of the given size and
// takes it; false when ctx has ended, room or not: a run that was stopped
// begins no other file. Only the walk enters, so nothing is kept waiting
// by what came after it.
func (m *room) enter(ctx context.Context, size int64) bool {
	size = min(size, bytesAtOnce)
	for {
		if ctx.Err() != nil {
			return false
		}
		m.mu.Lock()
		if m.files < filesAtOnce && (m.files == 0 || m.bytes+size <= bytesAtOnce) {
			m.files++
			m.bytes += size
			m.mu.Unlock()
			return true
		}
		freed := m.freed
		m.mu.Unlock()
		select {
		case <-freed:
		case <-ctx.Done():
			return false
		}
	}
}

func (m *room) leave(size int64) {
	size = min(size, bytesAtOnce)
	m.mu.Lock()
	m.files--
	m.bytes -= size
	close(m.freed)
	m.freed = make(chan struct{})
	m.mu.Unlock()
}

// folder is a directory whose object is in the making: an entry for each
// item the walk met, in the walk's order, some of them still to be filled
// in by the background.
type folder struct {
	path   string
	parent *folder
	slot   int // its entry in the parent
	// Under the run's tree lock until open is zero; nobody else's then.
	entries []snapshot.Entry
	open    int  // entries still to be filled in, and one for the walk while it lists the directory
	moved   bool // the count saw the directory's object ahead: the first run, or something below changed
	// Of a folder of the set, once open is zero.
	entry *snapshot.Entry
	err   error
}

// walk lists dir and deals with what is in it: a file the last snapshot
// holds, a link and a tiny file at once, a directory by walking it, and
// any other file by leaving it to the background. It returns when the
// directory is listed; the directory's own entry is put in its parent's
// (or kept, for a folder of the set) when everything below is done with.
// The error is the listing's.
func (r *run) walk(ctx context.Context, root, dir string, parent *folder, slot int) (*folder, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	d := &folder{path: dir, parent: parent, slot: slot, open: 1}
	changed := r.changed
	// add makes room for an item's entry and says where; filled says it
	// is there already.
	add := func(e snapshot.Entry, filled bool) int {
		r.tree.Lock()
		defer r.tree.Unlock()
		d.entries = append(d.entries, e)
		if !filled {
			d.open++
		}
		return len(d.entries) - 1
	}
	seen := map[string]bool{}
	for _, it := range items {
		if ctx.Err() != nil {
			break
		}
		p := filepath.Join(dir, it.Name())
		name, u := snapshot.MakeName(it.Name())
		if r.excluded(root, p, it.IsDir()) {
			continue
		}
		seen[it.Name()] = true
		skipped := func(counted, detail string) snapshot.Entry {
			r.skip(counted)
			return snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: detail}
		}
		mode := it.Type()
		switch {
		case mode.IsDir():
			i := add(snapshot.Entry{Name: name, UTF8: u}, false)
			if _, err := r.walk(ctx, root, p, d, i); err != nil {
				r.fill(d, i, skipped("directory unreadable", err.Error()))
			}
		case mode&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				add(skipped("symlink unreadable", err.Error()), true)
				continue
			}
			add(snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSymlink, Target: target}, true)
		case mode.IsRegular():
			done := func(e *snapshot.Entry, err error) snapshot.Entry {
				if err != nil {
					return skipped(skipReason(ctx, err))
				}
				e.Name, e.UTF8 = name, u
				return *e
			}
			e, w, err := r.look(p)
			if w == nil {
				add(done(e, err), true)
				continue
			}
			if w.kind == kindKept {
				// The last snapshot holds it and its turn to be asked
				// about has not come: nothing to wait for.
				add(done(r.store(ctx, w)), true)
				continue
			}
			i := add(snapshot.Entry{Name: name, UTF8: u}, false)
			if !r.room.enter(ctx, w.fi.Size()) {
				// The run was stopped while the file waited its turn: it
				// is listed as the ones the walk did not come to.
				r.settle(w)
				r.fill(d, i, skipped("interrupted", "interrupted"))
				continue
			}
			r.working.Add(1)
			go func() {
				defer r.working.Done()
				defer r.room.leave(w.fi.Size())
				r.fill(d, i, done(r.store(ctx, w)))
			}()
		default:
			add(skipped("special file", "not a file, directory or symlink"), true)
		}
	}
	if ctx.Err() != nil {
		// Whatever the walk did not reach is listed, so the snapshot says
		// what it holds and what it does not.
		for _, it := range items {
			if !seen[it.Name()] && !r.excluded(root, filepath.Join(dir, it.Name()), it.IsDir()) {
				name, u := snapshot.MakeName(it.Name())
				add(snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: "interrupted"}, true)
				r.skip("interrupted")
			}
		}
	}
	d.moved = r.lastSnapshot.IsZero() || r.changed != changed
	// The listing is over. When nothing below is still in the making the
	// directory's own object is next, in the background like a file's:
	// the walk waits for room and goes on.
	r.tree.Lock()
	d.open--
	last := d.open == 0
	r.tree.Unlock()
	if last {
		r.room.enter(r.bg, 0)
		r.working.Add(1)
		go func() {
			defer r.working.Done()
			defer r.room.leave(0)
			r.finish(d)
		}()
	}
	return d, nil
}

// fill puts an item's entry in its directory. Whoever fills the last one
// stores the directory's object as well.
func (r *run) fill(d *folder, i int, e snapshot.Entry) {
	r.tree.Lock()
	d.entries[i] = e
	d.open--
	last := d.open == 0
	r.tree.Unlock()
	if last {
		r.finish(d)
	}
}

// finish stores the object of a directory that has all its entries, and
// goes on with its parent when that was the parent's last.
func (r *run) finish(d *folder) {
	for {
		e, err := r.seal(d)
		if d.parent == nil {
			d.entry, d.err = e, err
			return
		}
		r.tree.Lock()
		p := d.parent
		slot := &p.entries[d.slot]
		if err != nil {
			slot.Kind, slot.Reason = snapshot.KindSkipped, err.Error()
		} else {
			e.Name, e.UTF8 = slot.Name, slot.UTF8
			*slot = *e
		}
		p.open--
		last := p.open == 0
		r.tree.Unlock()
		if err != nil {
			r.skip("directory unreadable")
		}
		if !last {
			return
		}
		d = p
	}
}

// seal builds a directory's object from its entries and stores it. It is
// stored after a stop too: the snapshot that is published then names what
// the run did store.
func (r *run) seal(d *folder) (*snapshot.Entry, error) {
	var files, bytesBelow int64
	for i := range d.entries {
		switch e := &d.entries[i]; e.Kind {
		case snapshot.KindDir:
			files += e.Entries
			bytesBelow += e.Bytes
		case snapshot.KindFile:
			files++
			bytesBelow += e.Size
		}
	}
	capStr, err := r.putDirectory(r.bg, snapshot.NewDirectory(d.entries))
	// The directory's object is behind the run where the count saw it
	// ahead: on the first run, and when something below changed.
	if d.moved {
		r.mu.Lock()
		r.prog.behind += objectWeight
		r.tick()
		r.mu.Unlock()
	}
	if err != nil {
		return nil, err
	}
	e := &snapshot.Entry{Kind: snapshot.KindDir, Cap: capStr, Entries: files, Bytes: bytesBelow}
	if fi, err := os.Lstat(d.path); err == nil {
		e.Mtime, e.Mode = fi.ModTime().UnixNano(), uint32(fi.Mode().Perm())
	}
	return e, nil
}

// storing is an object on its way to the servers.
type storing struct{ done chan struct{} }

// alone waits until nobody else in the run is storing the bytes of this
// hash and takes them; the function returned gives them back. Two files
// with the same bytes side by side would both find the object missing and
// both send it, to the same servers under the same name.
func (r *run) alone(ctx context.Context, hash object.Hash) (free func(), err error) {
	for {
		r.mu.Lock()
		s := r.storing[hash]
		if s == nil {
			s = &storing{done: make(chan struct{})}
			r.storing[hash] = s
			r.mu.Unlock()
			return func() {
				r.mu.Lock()
				delete(r.storing, hash)
				r.mu.Unlock()
				close(s.done)
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-s.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}
