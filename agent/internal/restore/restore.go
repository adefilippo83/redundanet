// Package restore reads snapshots back: list a member's device roots and
// their indexes, browse a snapshot's folders without downloading what is
// not asked for, restore a path with safe writes, and verify a sample of
// files unattended (RFC 0001, "Restore" and "Restore test").
package restore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/flight"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// DeviceIndex is one device's root and the index it points to.
type DeviceIndex struct {
	Device  identity.Key
	Version uint64
	Index   *snapshot.Index
	Err     string // why the index could not be read, if it could not
}

// Listing is what a member can restore from.
type Listing struct {
	Devices  []DeviceIndex
	Answered int
	Servers  int
}

// List fetches every device root of the member and its index.
func List(ctx context.Context, e engine.Engine, member identity.Key) (*Listing, error) {
	roots, err := e.GetRoots(ctx, member)
	if err != nil {
		return nil, err
	}
	l := &Listing{Answered: roots.Answered, Servers: roots.Servers}
	for _, v := range roots.Views {
		d := DeviceIndex{Device: v.Device, Version: v.Version}
		switch {
		case v.Root == nil:
			d.Err = "the root could not be opened with this member's key"
		case v.Root.IndexCap == "":
			d.Err = "no backup yet"
		default:
			x, err := fetchIndex(ctx, e, v.Root.IndexCap)
			if err != nil {
				d.Err = err.Error()
			} else {
				d.Index = x
			}
		}
		l.Devices = append(l.Devices, d)
	}
	sort.Slice(l.Devices, func(i, j int) bool { return l.Devices[i].Device.Less(l.Devices[j].Device) })
	return l, nil
}

func fetchIndex(ctx context.Context, e engine.Engine, capStr string) (*snapshot.Index, error) {
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := e.Get(ctx, rc, &buf, nil); err != nil {
		return nil, err
	}
	return snapshot.DecodeIndex(buf.Bytes())
}

// Directory fetches a folder's listing, whole: the one directory object
// of a folder with few names, or every page of a folder that is kept in
// pages (snapshot.Unpaged), several at a time. A page that does not read
// is the folder's listing that does not read.
func Directory(ctx context.Context, e engine.Engine, capStr string) (*snapshot.Directory, error) {
	one := func(ctx context.Context, capStr string) (*snapshot.Directory, error) {
		rc, err := object.ParseReadCap(capStr)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		if err := read(ctx, e, rc, &buf); err != nil {
			return nil, err
		}
		return snapshot.DecodeDirectory(buf.Bytes())
	}
	d, err := one(ctx, capStr)
	if err != nil {
		return nil, err
	}
	return snapshot.Unpaged(ctx, d, one)
}

// Browse walks from a snapshot's top down the path elements and returns
// the entry reached and, for a directory, its listing. An empty path is
// the top.
func Browse(ctx context.Context, e engine.Engine, snap *snapshot.Snapshot, elems []string) (*snapshot.Entry, *snapshot.Directory, error) {
	entry := &snapshot.Entry{Kind: snapshot.KindDir, Cap: snap.Top}
	for _, name := range elems {
		if entry.Kind != snapshot.KindDir {
			return nil, nil, snapshot.ErrNotFound
		}
		d, err := Directory(ctx, e, entry.Cap)
		if err != nil {
			return nil, nil, err
		}
		next := d.Find(name)
		if next == nil {
			return nil, nil, snapshot.ErrNotFound
		}
		entry = next
	}
	if entry.Kind != snapshot.KindDir {
		return entry, nil, nil
	}
	d, err := Directory(ctx, e, entry.Cap)
	if err != nil {
		return nil, nil, err
	}
	return entry, d, nil
}

// Resolve turns a path string into the element list Browse takes. The
// top directory names folders by their absolute path, which contains
// separators, so the longest folder name that prefixes the path is the
// first element and the rest is split on slashes. An empty path is the
// top.
func Resolve(ctx context.Context, e engine.Engine, snap *snapshot.Snapshot, p string) ([]string, error) {
	p = slashes(p)
	if p == "" || p == "/" {
		return nil, nil
	}
	top, err := Directory(ctx, e, snap.Top)
	if err != nil {
		return nil, err
	}
	// The top entry is matched on a slash-normalised form, since the path
	// may be typed on another platform than the one that backed it up, but
	// the element handed on is the entry's own name.
	best, bestName := "", ""
	for _, en := range top.Entries {
		name := slashes(en.NameString())
		if (p == name || strings.HasPrefix(p, strings.TrimSuffix(name, "/")+"/")) && len(name) > len(best) {
			best, bestName = name, en.NameString()
		}
	}
	if best == "" {
		return nil, snapshot.ErrNotFound
	}
	elems := []string{bestName}
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimPrefix(p, best), "/"), "/") {
		if part != "" {
			elems = append(elems, part)
		}
	}
	return elems, nil
}

// slashes turns both separators into "/", whatever the platform: a backup
// made on Windows is browsed from a Mac with the names it has, and the
// other way round. A Unix name containing a backslash is split like a
// path here, so browse it by elements instead.
func slashes(p string) string { return strings.ReplaceAll(filepath.ToSlash(p), `\`, "/") }

// Options steer a restore.
type Options struct {
	Overwrite bool // replace existing files; otherwise they are kept with a suffix
	Log       *slog.Logger
	// Marked is told of each object read back that a server holds under
	// a delete token, with where its shares were; nil to not ask. The
	// engine says so with the read (engine.WithReadHealth).
	Marked func(rc object.ReadCap, h *engine.Health)
}

// get reads an object into w, telling opts.Marked when the object is
// under a delete token somewhere.
func get(ctx context.Context, e engine.Engine, rc object.ReadCap, w io.Writer, opts Options) error {
	if opts.Marked != nil {
		ctx = engine.WithReadHealth(ctx, func(rc object.ReadCap, h *engine.Health) {
			if h != nil && h.Tombstoned {
				opts.Marked(rc, h)
			}
		})
	}
	return read(ctx, e, rc, w)
}

// A restore that reads for an hour meets a network that is away for a
// moment: the laptop slept, the Wi-Fi dropped. A read that failed then
// says nothing of the object, and listed as an exception it was a file
// the member had to restore again by hand. So a read that failed for
// want of an answer is tried again after a pause, up to readPauses, and
// only then is what it read an exception.
//
// The pauses are for a network that comes back. Where it does not, or
// where an object's servers are gone for good, waiting again for every
// file would stretch a restore by hours: once a read has used every pause
// and still was not answered, nothing else of that restore is waited for.

// readPauses is how long a read that failed for want of an answer waits
// before each further try. A variable for the tests.
var readPauses = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// patience is what one restore, or one restore test, has of it.
type patience struct {
	log *slog.Logger

	mu   sync.Mutex
	gone bool // a read used every pause and was not answered
}

type patienceKey struct{}

// withPatience makes the reads under ctx wait for servers that give no
// answer. Without it a read is tried once, as a listing for the page is.
func withPatience(ctx context.Context, log *slog.Logger) context.Context {
	if log == nil {
		log = slog.Default()
	}
	return context.WithValue(ctx, patienceKey{}, &patience{log: log})
}

// again says whether a read that failed for want of an answer, try times
// so far, is to be tried once more, after waiting its pause.
func (p *patience) again(ctx context.Context, try int) bool {
	p.mu.Lock()
	if !p.gone && try >= len(readPauses) {
		p.gone = true
		p.log.Warn("the storage servers gave no answer after every wait; what they do not answer from here on is not waited for")
	}
	gone := p.gone
	p.mu.Unlock()
	if gone {
		return false
	}
	p.log.Info("a read was not answered by the storage servers; trying again", "in", readPauses[try].String())
	t := time.NewTimer(readPauses[try])
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// unanswered says a read failed while a server gave no answer, or was not
// asked for being out of reach: the object may well be there.
func unanswered(err error) bool {
	return errors.Is(err, engine.ErrUnreachable) || errors.Is(err, engine.ErrOutOfReach)
}

// read reads an object into w, with the patience of ctx. A try that
// failed part of the way leaves w as it was before it: w is a file or a
// buffer, and anything else is read into once.
func read(ctx context.Context, e engine.Engine, rc object.ReadCap, w io.Writer) error {
	p, _ := ctx.Value(patienceKey{}).(*patience)
	back := rewinder(w)
	for try := 0; ; try++ {
		err := e.Get(ctx, rc, w, nil)
		if err == nil || p == nil || back == nil || !unanswered(err) || ctx.Err() != nil {
			return err
		}
		if !p.again(ctx, try) {
			if stopped := ctx.Err(); stopped != nil {
				// Stopped while it waited: that is how it ended.
				return stopped
			}
			return err
		}
		if back() != nil {
			return err
		}
	}
}

// rewinder is what takes w back to where it is now, or nil when w is not
// something that can be taken back.
func rewinder(w io.Writer) func() error {
	switch w := w.(type) {
	case *os.File:
		at, err := w.Seek(0, io.SeekCurrent)
		if err != nil {
			return nil
		}
		return func() error {
			if err := w.Truncate(at); err != nil {
				return err
			}
			_, err := w.Seek(at, io.SeekStart)
			return err
		}
	case *bytes.Buffer:
		at := w.Len()
		return func() error {
			w.Truncate(at)
			return nil
		}
	}
	return nil
}

// marked is an object a restore test read back from the newest snapshot
// and found under a delete token.
type marked struct {
	rc object.ReadCap
	h  *engine.Health
}

// bringBack is the restore test's part in the cleanup's: the file it read
// back uses an object that a server holds under a delete token, which the
// owner may take back within the window. The servers that hold it so are
// asked to, and the test notes it; it passes on what it read back.
func bringBack(ctx context.Context, e engine.Engine, v *Verification, found []marked) {
	u, ok := e.(engine.Undeleter)
	for _, m := range found {
		v.UnderToken++
		if !ok {
			continue
		}
		holders := make([]identity.Key, 0, len(m.h.Ghosts))
		for dev := range m.h.Ghosts {
			holders = append(holders, dev)
		}
		if res, err := u.UndeleteByIndex(ctx, m.rc.Key.StorageIndex(), holders); err == nil && res.Cleared > 0 {
			v.BroughtBack++
		}
	}
}

// Report is what a restore did; Exceptions makes it "complete with
// exceptions", never plain complete.
type Report struct {
	Files      int64    `json:"files"`
	Bytes      int64    `json:"bytes"`
	Dirs       int64    `json:"dirs"`
	Symlinks   int64    `json:"symlinks"`
	Exceptions []string `json:"exceptions,omitempty"`
}

// dest is where a restore writes: the folder the member chose, opened as
// a root, so that no name, no ".." and no symlink takes a write out of
// it. A snapshot is data from the grid, written by whoever held the
// member's secret and a certified device at the time, which after a theft
// is not the member; its names and links are not trusted to stay inside.
type dest struct {
	root *os.Root
	base string // the folder's path, for messages

	// The files being written now, each under the name it has until it
	// is whole. See take.
	mu      sync.Mutex
	writing []os.FileInfo
}

func (d *dest) path(rel string) string { return filepath.Join(d.base, rel) }

// localName is the path, relative to the folder being written, that an
// entry's name stands for, and whether a restore writes it at all. Below
// the top a name is one path element. The top directory names each folder
// by its whole path, so there the separators stay and the folder is
// recreated under the target; no element may be "..".
func localName(name string, top bool) (string, bool) {
	if top {
		name = strings.TrimLeft(filepath.ToSlash(name), "/")
		for _, el := range strings.Split(name, "/") {
			if el == ".." {
				return "", false
			}
		}
		name = filepath.FromSlash(name)
	} else if strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator) {
		return "", false
	}
	name = filepath.Clean(name)
	if name == "." || !filepath.IsLocal(name) {
		return "", false
	}
	return name, true
}

// Restore writes the entry at path elems of a snapshot into target: a
// file becomes target itself, a directory is recreated under it. Nothing
// is written outside target (see dest). Every file is written under a
// temporary name and renamed when complete and verified; mtime and
// permission bits come after the data, directory mtimes after their
// children; ownership and the set-user-ID, set-group-ID and sticky bits
// are not restored.
func Restore(ctx context.Context, e engine.Engine, snap *snapshot.Snapshot, elems []string, target string, opts Options) (*Report, error) {
	ctx = withPatience(ctx, opts.Log)
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	entry, dir, err := Browse(ctx, e, snap, elems)
	if err != nil {
		return nil, err
	}
	rep := &Report{}
	if entry.Kind == snapshot.KindDir {
		if err := os.MkdirAll(target, 0o755); err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(target)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		return restoreTree(ctx, e, dir, &dest{root: root, base: target}, len(elems) == 0, opts, rep)
	}
	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return rep, restoreEntry(ctx, e, entry, &dest{root: root, base: filepath.Dir(target)}, filepath.Base(target), opts, rep)
}

// restoring ends the name a file is written under until it is whole.
const restoring = ".rn3-restoring"

// restoreEntry writes one file or symlink at p, a path inside the
// destination.
func restoreEntry(ctx context.Context, e engine.Engine, en *snapshot.Entry, dst *dest, p string, opts Options, rep *Report) error {
	wrote, n, err := writeEntry(ctx, e, en, dst, p, opts)
	if err != nil {
		return err
	}
	if wrote != p {
		rep.Exceptions = append(rep.Exceptions, fmt.Sprintf("%s exists: written as %s", en.NameString(), filepath.Base(wrote)))
	}
	if en.Kind == snapshot.KindSymlink {
		rep.Symlinks++
		return nil
	}
	rep.Files++
	rep.Bytes += n
	return nil
}

// A restore writes several files at the same time, and two names of a
// snapshot can be one file to the target: names that differ in case, or
// in how an accent is written, on a disk that tells neither apart, and
// the names of two folders that are one there. One file after the other,
// the second found the first and was written beside it. Side by side the
// second would be written into the first while that is half written. So
// whatever is written holds its name for as long: the file it is written
// to until it is whole is known by what the disk says it is, not by its
// name, and what comes to a name that is held is written beside it, as
// what comes to a name that exists is.

// held is the file an entry is written to until it is whole, and what the
// disk says that file is.
type held struct {
	f   *os.File
	is  os.FileInfo
	tmp string // the name the file has until it is whole
	// was is what the entry's own name was when it was taken: nil for
	// nothing there. See settle.
	was os.FileInfo
}

// take settles where an entry that asks for p is written, and holds that
// name: p; or p with ".restored" after it, when p exists and the restore
// does not overwrite, or when another entry of this restore is being
// written there. It answers the name, and the open and empty file the
// entry is written to until it is whole. Whoever takes a name gives it
// back with done, with link or with drop.
func (d *dest) take(p string, overwrite bool) (string, *held, error) {
	for asked := p; ; p += ".restored" {
		h, err := d.hold(p + restoring)
		if err != nil {
			// The name with restoring after it is not one this disk
			// takes: most often p is as long as a name may be. The file
			// is written under a short name of its own in the same
			// folder. Up to 3.0.73 such a file was not restored.
			var second error
			if h, second = d.hold(beside(p)); second != nil {
				return p, nil, err
			}
		}
		if h == nil {
			continue // another entry is being written there
		}
		// Looked at with the name held: an entry that was written there
		// a moment ago is seen, and none is written there from now on.
		was, err := d.root.Lstat(p)
		if errors.Is(err, syscall.ENAMETOOLONG) {
			// A name the disk does not take at all, which is how a name
			// with ".restored" after it can come out: said now, and
			// not after the whole file was read for it.
			d.drop(h)
			return p, nil, err
		}
		if err != nil || overwrite || p != asked {
			if err == nil {
				h.was = was
			}
			return p, h, nil
		}
		d.drop(h)
	}
}

// beside is the name a file is written under until it is whole when its
// own name with restoring after it is not a name the disk takes: short,
// in the same folder, and the same for the same name, so that a restore
// of the same file writes over what a restore that did not end left.
func beside(p string) string {
	sum := sha256.Sum256([]byte(filepath.Base(p)))
	return filepath.Join(filepath.Dir(p), ".rn3-"+hex.EncodeToString(sum[:12])+restoring)
}

// hold opens the file an entry is written to until it is whole, and
// answers nil when another entry of this restore is being written to that
// same file. A file left there by a restore that did not end is written
// over.
func (d *dest) hold(tmp string) (*held, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	// A symlink left under the temporary name is removed, never written
	// through, even when it points inside the destination.
	if fi, err := d.root.Lstat(tmp); err == nil && !fi.Mode().IsRegular() {
		if err := d.root.Remove(tmp); err != nil {
			return nil, err
		}
	}
	// Not emptied by the opening: it may be the one another entry is
	// writing.
	f, err := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	is, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	for _, other := range d.writing {
		if os.SameFile(other, is) {
			_ = f.Close()
			return nil, nil
		}
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, err
	}
	d.writing = append(d.writing, is)
	return &held{f: f, is: is, tmp: tmp}, nil
}

// leave closes a file and takes it out of those being written, after
// change did what ends its writing: under the same lock as hold, so that
// no other entry opens the file between the two.
func (d *dest) leave(h *held, change func(closed error) error) error {
	closed := h.f.Close()
	d.mu.Lock()
	defer d.mu.Unlock()
	err := change(closed)
	d.writing = slices.DeleteFunc(d.writing, func(other os.FileInfo) bool { return other == h.is })
	return err
}

// settle is where an entry that took p is written now that it is whole:
// p, unless what is at p is no longer what was there when the name was
// taken. Then something was written there meanwhile, and the entry goes
// beside it, as one that comes to a name that exists does.
//
// The file an entry is written to holds its name against the other
// entries of the restore only where the two would be written to the same
// file. That is so for two names that are one to the disk, and not for a
// name written under a short name of its own (see beside), whose other
// spelling would be written to another file and then given the same
// name, the one over the other. So the name is looked at again, here,
// under the lock every entry of the restore is given its name under. The
// caller holds that lock.
func (d *dest) settle(p string, h *held) string {
	for {
		now, err := d.root.Lstat(p)
		if err != nil || (h.was != nil && os.SameFile(h.was, now)) {
			return p
		}
		// From here on it is a name of its own, to be free.
		p, h = p+".restored", &held{}
	}
}

// done gives the file its name, and says which: the entry at p is whole.
func (d *dest) done(p string, h *held) (string, error) {
	err := d.leave(h, func(closed error) error {
		if closed == nil {
			p = d.settle(p, h)
			closed = d.root.Rename(h.tmp, p)
		}
		if closed != nil {
			_ = d.root.Remove(h.tmp)
		}
		return closed
	})
	return p, err
}

// link writes a symlink where a file would be given its name, and says
// where: the name is held for a link as for a file, and the file that
// held it goes.
func (d *dest) link(p string, h *held, target string) (string, error) {
	err := d.leave(h, func(error) error {
		_ = d.root.Remove(h.tmp)
		p = d.settle(p, h)
		return symlink(d, target, p)
	})
	return p, err
}

// drop removes the file: nothing was written at its entry's name, or not
// all of it.
func (d *dest) drop(h *held) {
	_ = d.leave(h, func(error) error { return d.root.Remove(h.tmp) })
}

// writeEntry writes a file or a symlink at p, or beside it (see take),
// and says where and how many bytes the file has. The file is written
// under another name until it is whole.
func writeEntry(ctx context.Context, e engine.Engine, en *snapshot.Entry, dst *dest, p string, opts Options) (string, int64, error) {
	if en.Kind != snapshot.KindFile && en.Kind != snapshot.KindSymlink {
		return p, 0, fmt.Errorf("cannot restore a %s", en.Kind)
	}
	p, h, err := dst.take(p, opts.Overwrite)
	if err != nil {
		return p, 0, err
	}
	if en.Kind == snapshot.KindSymlink {
		p, err := dst.link(p, h, en.Target)
		return p, 0, err
	}
	n, err := fill(ctx, e, en, h.f, opts)
	if err == nil && n != en.Size {
		err = fmt.Errorf("restored %d bytes, the snapshot says %d", n, en.Size)
	}
	if err != nil {
		dst.drop(h)
		return p, 0, err
	}
	if p, err = dst.done(p, h); err != nil {
		return p, 0, err
	}
	if en.Mode != 0 {
		_ = dst.root.Chmod(p, os.FileMode(en.Mode).Perm())
	}
	if en.Mtime != 0 {
		t := time.Unix(0, en.Mtime)
		_ = dst.root.Chtimes(p, t, t)
	}
	return p, n, nil
}

// symlink writes a link at p, in the place of what is there.
func symlink(dst *dest, target, p string) error {
	_ = dst.root.Remove(p)
	if err := dst.root.Symlink(target, p); err != nil {
		if runtime.GOOS == "windows" {
			return fmt.Errorf("symlink not created on this account: %w", err)
		}
		return err
	}
	return nil
}

// fill writes a file's bytes to w and says how many.
func fill(ctx context.Context, e engine.Engine, en *snapshot.Entry, w io.Writer, opts Options) (int64, error) {
	switch {
	case en.Inline != nil || (en.Cap == "" && len(en.Chunks) == 0):
		n, err := w.Write(en.Inline)
		return int64(n), err
	case en.Cap != "":
		rc, err := object.ParseReadCap(en.Cap)
		if err != nil {
			return 0, err
		}
		return int64(rc.Size), get(ctx, e, rc, w, opts)
	}
	var n int64
	for _, c := range en.Chunks {
		rc, err := object.ParseReadCap(c)
		if err != nil {
			return n, err
		}
		if err := get(ctx, e, rc, w, opts); err != nil {
			return n, err
		}
		n += int64(rc.Size)
	}
	return n, nil
}

// safeName maps a name the target cannot hold to an escaped form and says
// whether it did.
func safeName(en *snapshot.Entry) (string, bool) {
	name := string(en.Name)
	if !en.UTF8 {
		return fmt.Sprintf("%x.invalid-name", en.Name), true
	}
	if runtime.GOOS != "windows" {
		return name, false
	}
	mapped := false
	for _, c := range `<>:"/\|?*` {
		if strings.ContainsRune(name, c) {
			name = strings.ReplaceAll(name, string(c), "_")
			mapped = true
		}
	}
	upper := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	for _, r := range []string{"CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "LPT1", "LPT2", "LPT3"} {
		if upper == r {
			name, mapped = "_"+name, true
		}
	}
	if t := strings.TrimRight(name, ". "); t != name {
		name, mapped = t+"_", true
	}
	return name, mapped
}

// Verification is a restore test's outcome.
type Verification struct {
	At       time.Time `json:"at"`
	Snapshot string    `json:"snapshot"`
	// SnapshotAt is when the newest snapshot read from was made, and
	// Tested how many sets the test read from: one, for a test of a
	// sample of one snapshot.
	SnapshotAt time.Time `json:"snapshot_at,omitzero"`
	Tested     int       `json:"tested,omitempty"`
	Sampled    int       `json:"sampled"`
	Verified   int       `json:"verified"`        // read back and matched the capability's key
	Bytes      int64     `json:"bytes,omitempty"` // the size of the files read back
	Compared   int       `json:"compared"`        // also matched the source file, which was unchanged
	Failed     []string  `json:"failed,omitempty"`
	Unchanged  int       `json:"unchanged"` // sources that still matched the snapshot's size and mtime
	// UnderToken counts the objects of files read back that a server held
	// under a delete token, and BroughtBack those taken back from it: the
	// files read back all the same, and the test passes on them.
	UnderToken  int `json:"under_token,omitempty"`
	BroughtBack int `json:"brought_back,omitempty"`
}

// Verify restores a sample of files from a snapshot into a temporary
// directory and compares each with its source when the source is
// unchanged. Every read verifies against the capability's key on its own.
func Verify(ctx context.Context, e engine.Engine, snap *snapshot.Snapshot, sample int, now time.Time) (*Verification, error) {
	ctx = withPatience(ctx, nil)
	v := &Verification{At: now, Snapshot: snap.ID, SnapshotAt: snap.Started, Tested: 1}
	var files []sampled
	if err := collect(ctx, e, snap.Top, "", &files, sample*8); err != nil {
		return v, err
	}
	if len(files) == 0 {
		return v, nil
	}
	// Spread the sample over the collected files.
	step := len(files) / sample
	if step < 1 {
		step = 1
	}
	tmp, err := os.MkdirTemp("", "rn3-verify-")
	if err != nil {
		return v, err
	}
	defer os.RemoveAll(tmp)
	root, err := os.OpenRoot(tmp)
	if err != nil {
		return v, err
	}
	defer root.Close()
	scratch := &dest{root: root, base: tmp}
	// The sample is read back several files at the same time, as a
	// restore reads them (see restoreTree), and told of in its order.
	var picked []int
	for i := 0; i < len(files) && len(picked) < sample; i += step {
		picked = append(picked, i)
	}
	backs := make([]back, len(picked))
	room := flight.NewRoom(filesAtOnce, bytesAtOnce)
	var reading sync.WaitGroup
	for k, i := range picked {
		f := &files[i]
		if !room.Enter(ctx, f.entry.Size) {
			backs[k].err = ctx.Err()
			continue
		}
		reading.Add(1)
		go func() {
			defer reading.Done()
			defer room.Leave(f.entry.Size)
			backs[k] = readBack(ctx, e, &f.entry, scratch, fmt.Sprintf("f%d", i), f.source)
		}()
	}
	reading.Wait()
	for k, i := range picked {
		f, b := &files[i], backs[k]
		v.Sampled++
		v.UnderToken += b.underToken
		v.BroughtBack += b.broughtBack
		if b.err != nil {
			v.Failed = append(v.Failed, f.path+": "+b.err.Error())
			continue
		}
		v.Verified++
		v.Bytes += f.entry.Size
		if b.unchanged {
			v.Unchanged++
			if b.same {
				v.Compared++
			} else {
				v.Failed = append(v.Failed, f.path+": differs from the unchanged source")
			}
		}
	}
	return v, nil
}

// back is how reading one file back went.
type back struct {
	err                     error // it did not come back
	unchanged               bool  // its source still looks like the snapshot's file
	same                    bool  // and has the bytes that came back
	underToken, broughtBack int   // see bringBack
}

// readBack is one file of a restore test: it restores the file into the
// scratch directory under a name of its own, compares what came back with
// the source when the source still looks like the snapshot's file, and
// removes it.
func readBack(ctx context.Context, e engine.Engine, en *snapshot.Entry, scratch *dest, name, source string) back {
	var b back
	var found []marked
	opts := Options{Overwrite: true, Log: slog.Default(), Marked: func(rc object.ReadCap, h *engine.Health) { found = append(found, marked{rc, h}) }}
	b.err = restoreEntry(ctx, e, en, scratch, name, opts, &Report{})
	var tokens Verification
	bringBack(ctx, e, &tokens, found)
	b.underToken, b.broughtBack = tokens.UnderToken, tokens.BroughtBack
	if b.err != nil {
		return b
	}
	defer func() { _ = scratch.root.Remove(name) }()
	if fi, err := os.Lstat(source); err == nil && fi.Mode().IsRegular() && fi.Size() == en.Size && fi.ModTime().UnixNano() == en.Mtime {
		b.unchanged = true
		same, err := sameContent(source, scratch.path(name))
		b.same = err == nil && same
	}
	return b
}

type sampled struct {
	path, source string
	entry        snapshot.Entry
}

// collect walks the snapshot breadth-first until it has enough files.
func collect(ctx context.Context, e engine.Engine, capStr, prefix string, out *[]sampled, limit int) error {
	d, err := Directory(ctx, e, capStr)
	if err != nil {
		return err
	}
	var dirs []snapshot.Entry
	for _, en := range d.Entries {
		p := en.NameString()
		if prefix != "" {
			p = filepath.Join(prefix, p)
		}
		switch en.Kind {
		case snapshot.KindFile:
			if len(*out) < limit {
				*out = append(*out, sampled{path: p, source: p, entry: en})
			}
		case snapshot.KindDir:
			dirs = append(dirs, en)
		}
	}
	for _, en := range dirs {
		if len(*out) >= limit {
			break
		}
		p := en.NameString()
		if prefix != "" {
			p = filepath.Join(prefix, p)
		}
		if err := collect(ctx, e, en.Cap, p, out, limit); err != nil {
			return err
		}
	}
	return nil
}

func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	ba, bb := make([]byte, 1<<16), make([]byte, 1<<16)
	for {
		na, ea := io.ReadFull(fa, ba)
		nb, eb := io.ReadFull(fb, bb)
		if na != nb || !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		if ea != nil || eb != nil {
			if (ea == io.EOF || ea == io.ErrUnexpectedEOF) && (eb == io.EOF || eb == io.ErrUnexpectedEOF) {
				return true, nil
			}
			if ea != nil && eb != nil {
				return false, errors.Join(ea, eb)
			}
			return false, nil
		}
	}
}

// TargetName is the name a restored entry called name gets on this
// machine: its own, or the escaped form a name the file system cannot hold
// is restored under. A caller that picks where one entry goes uses it.
func TargetName(name string) string {
	n, _ := safeName(&snapshot.Entry{Name: []byte(name), UTF8: true})
	return n
}
