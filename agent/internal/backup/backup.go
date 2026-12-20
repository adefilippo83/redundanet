// Package backup is the backup job of RFC 0001: scan the configured
// folders with change detection, deduplicate through the local database
// and the engine, upload what is new as objects, build the directory and
// index objects, publish the device's root, and keep retention. It is
// written against engine.Engine and tested with the fake.
package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zeebo/blake3"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/flight"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// Set is one backup set: folders and excludes.
type Set struct {
	Name     string   `yaml:"name" json:"name"`
	Folders  []string `yaml:"folders" json:"folders"`
	Excludes []string `yaml:"excludes,omitempty" json:"excludes,omitempty"` // base-name globs or relative path prefixes, beside the defaults
}

// DefaultExcludes are caches, the systems' own folders and the cloud
// providers' databases, by base name or by relative path prefix inside a
// folder: what no one wants restored, on every platform at once.
var DefaultExcludes = []string{
	// macOS
	".DS_Store", ".Trash", ".Trashes", "Library/Caches", ".Spotlight-V100", ".fseventsd", ".TemporaryItems", ".DocumentRevisions-V100",
	// Windows
	"Thumbs.db", "desktop.ini", "$RECYCLE.BIN", "System Volume Information", "pagefile.sys", "hiberfil.sys", "swapfile.sys", "~$*",
	"AppData/Local/Temp", "AppData/Local/Microsoft/Windows/INetCache",
	// Linux and everywhere
	".cache", ".dropbox.cache", "*.partial", "*.crdownload",
}

// Config runs one backup.
type Config struct {
	Engine    engine.Engine
	DB        *localdb.DB
	Member    identity.Key
	Device    identity.Key
	Set       Set
	Retention snapshot.Retention
	Log       *slog.Logger
	// Now and Progress are the caller's, and neither is called by two
	// goroutines at once, though a run deals with several files at a time.
	Now      func() time.Time
	Progress func(Progress)
	// Head writes this device's root. The agent has one for everything
	// that changes the device's index; a run given none makes its own.
	Head *head.Head
}

// Progress is what the page shows during a run.
type Progress struct {
	Phase    string `json:"phase"` // counting, scanning, publishing, done
	Files    int64  `json:"files"`
	Bytes    int64  `json:"bytes"`
	Uploaded int64  `json:"uploaded"`
	Skipped  int64  `json:"skipped"`
	Current  string `json:"current,omitempty"`
	// What the count before the run found: the files and bytes of the
	// set, and Work, the bytes of its new and changed files. The first
	// two grow while Phase is counting; all are final, and mean
	// something, once Counted is true. Counted stays false when the count
	// was interrupted or took too long, and the run then has no bar. Work
	// grows during the run by what the count could not foresee: a file
	// whose object the servers lost is stored again.
	TotalFiles int64 `json:"total_files,omitempty"`
	TotalBytes int64 `json:"total_bytes,omitempty"`
	Work       int64 `json:"work,omitempty"`
	Counted    bool  `json:"counted,omitempty"`
	// Done is how much of Work the run has dealt with: sent, found
	// already stored, or given up on.
	Done int64 `json:"done,omitempty"`
	// Percent is how far the run has come once Counted is true: it never
	// goes back, and it is 100 only when Phase is done. It weighs
	// everything the run does and not Done over Work alone: see plan.go.
	// SecondsLeft is the estimate for the rest, zero when there is none.
	Percent     int   `json:"percent,omitempty"`
	SecondsLeft int64 `json:"seconds_left,omitempty"`

	// The weight behind the run and the weight the count found ahead of
	// it, in the unit plan.go describes.
	behind, ahead int64
}

// Result is a finished run.
type Result struct {
	Snapshot    snapshot.Snapshot `json:"snapshot"`
	RootVersion uint64            `json:"root_version"`
	Reasons     map[string]int64  `json:"reasons,omitempty"` // why files were skipped, counted
}

// Errors a caller tells apart.
var (
	ErrNoFolders = errors.New("backup: the set has no folders")
)

type run struct {
	cfg          Config
	log          *slog.Logger
	start        time.Time
	id           string
	excludes     []string
	rehash       map[string]bool
	confirm      map[string]bool // unchanged files whose objects are asked of the servers in this run
	askMu        sync.Mutex
	answers      map[string]*answer // what the servers said of an object asked about ahead of the walk, by capability
	lastSnapshot time.Time          // when the last published snapshot of this set started, to the second; zero before the first
	changed      int64              // new and changed files met so far, the walk's own: a directory's object is new when this moved below it

	// The work in the background: see inflight.go.
	bg      context.Context // the run's context without its end: what is stored after a stop, so that the snapshot can be published
	room    *flight.Room
	working sync.WaitGroup
	tree    sync.Mutex               // guards every folder's entries and count
	storing map[object.Hash]*storing // the objects being stored now, by the hash of their bytes; under mu

	// What the run tells of itself, under mu: the files in flight all
	// move it.
	mu        sync.Mutex
	questions int64 // the objects of unchanged files the walk took an answer for
	prog      Progress
	reasons   map[string]int64
	reported  time.Time // the last report, on the clock that paces them
	estimate  estimator
}

// Run performs one backup of the set and publishes the root. When ctx
// ends mid-run, what is already stored is published as a partial
// snapshot and the rest is listed as skipped.
func Run(ctx context.Context, cfg Config) (*Result, error) {
	if cfg.Engine == nil || cfg.DB == nil {
		return nil, errors.New("backup: an engine and a database are required")
	}
	if len(cfg.Set.Folders) == 0 {
		return nil, ErrNoFolders
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Retention == (snapshot.Retention{}) {
		cfg.Retention = snapshot.DefaultRetention
	}
	began := clock()
	r := &run{cfg: cfg, log: cfg.Log.With("component", "backup", "set", cfg.Set.Name), start: cfg.Now(), reasons: map[string]int64{},
		bg: context.WithoutCancel(ctx), storing: map[object.Hash]*storing{}}
	r.room = flight.NewRoom(filesAtOnce, bytesAtOnce)
	r.id = r.start.UTC().Format(time.RFC3339)
	r.excludes = append(append([]string{}, DefaultExcludes...), cfg.Set.Excludes...)

	if cfg.Head == nil {
		cfg.Head = head.New(head.Config{Engine: cfg.Engine, Member: cfg.Member, Device: cfg.Device, Now: cfg.Now, Log: cfg.Log})
	}
	// The index as it is now, from this device's root; empty on the first
	// run. It is only looked at here: the run's snapshot is added at the
	// end to the index as it is then. A reading that cannot be built on
	// stops the run before it stores anything, and the next one tries
	// again.
	index, _, err := cfg.Head.Read(ctx)
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	// The newest snapshot of this set, which is the one that holds the
	// set's files: the root references what it names. The newest snapshot
	// of the device is another set's whenever the device has more than
	// one, and measured against that one every file of this set had been
	// away, and was asked of the servers in every run. To the second,
	// which is how exactly the scan cache dates a file: a file looked at
	// in the second the run began is one the run saw.
	if last := index.LatestOf(cfg.Set.Name); last != nil {
		r.lastSnapshot = last.Started.Truncate(time.Second)
	}
	// The rolling re-hash: about 1% of the known paths, oldest first.
	if rows, err := cfg.DB.OldestHashed(100); err == nil {
		r.rehash = rows
	}

	// The rolling confirmation: of the files of this set that its last
	// snapshot holds, the ones the servers have not answered for in
	// confirmEvery, a part in confirmCycle of them. Before the set's first
	// snapshot every file is asked about as it is met.
	if !r.lastSnapshot.IsZero() {
		var folders []string
		for _, folder := range cfg.Set.Folders {
			abs, err := filepath.Abs(folder)
			if err != nil {
				abs = folder
			}
			folders = append(folders, abs)
		}
		if rows, err := cfg.DB.ConfirmDue(folders, r.lastSnapshot, r.start.Add(-confirmEvery), confirmCycle, confirmMost); err == nil {
			r.confirm = rows
		}
	}
	// Their questions go to the servers several at a time from here on,
	// and the walk finds the answers waiting.
	stopAsking := r.askAhead(ctx)
	defer stopAsking()

	// The count first, so the run can say how far it is: see plan.go.
	r.phase("counting")
	r.count(ctx)
	r.phase("scanning")

	// The walk goes through the folders in their order and leaves what
	// takes the servers or a reading to the background (inflight.go); a
	// folder's entry is there when everything below it is done with.
	tops := make([]snapshot.Entry, len(cfg.Set.Folders))
	walked := make([]*folder, len(cfg.Set.Folders))
	for i, folder := range cfg.Set.Folders {
		abs, err := filepath.Abs(folder)
		if err != nil {
			abs = folder
		}
		name, u := snapshot.MakeName(abs)
		tops[i] = snapshot.Entry{Name: name, UTF8: u}
		// The probe first: a folder the system guards is listed with the
		// setting to change, not scanned into a tree of refusals.
		if err := ProbeFolder(abs); err != nil {
			tops[i].Kind, tops[i].Reason = snapshot.KindSkipped, err.Error()
			r.skip("folder unreadable")
			r.log.Warn("folder not backed up", "folder", abs, "err", err)
			continue
		}
		d, err := r.walk(ctx, abs, abs, nil, 0)
		if err != nil {
			// A folder that cannot be read at all is listed as skipped.
			tops[i].Kind, tops[i].Reason = snapshot.KindSkipped, err.Error()
			r.skip("folder unreadable")
			continue
		}
		walked[i] = d
	}
	r.working.Wait()
	for i, d := range walked {
		switch {
		case d == nil:
		case d.err != nil:
			// So is one whose own object could not be stored.
			tops[i].Kind, tops[i].Reason = snapshot.KindSkipped, d.err.Error()
			r.skip("folder unreadable")
		default:
			e := *d.entry
			e.Name, e.UTF8 = tops[i].Name, tops[i].UTF8
			tops[i] = e
		}
	}
	stopAsking()
	// The top directory: one entry per configured folder, by its path.
	r.phase("publishing")
	topCap, err := r.putDirectory(r.bg, snapshot.NewDirectory(tops))
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	snap := snapshot.Snapshot{ID: r.id, Started: r.start, Finished: cfg.Now(), Set: cfg.Set.Name, Folders: cfg.Set.Folders, Top: topCap,
		Files: r.prog.Files, Bytes: r.prog.Bytes, Uploaded: r.prog.Uploaded, Skipped: r.prog.Skipped, Partial: ctx.Err() != nil}
	r.mu.Unlock()
	// The snapshot goes into the index as it is now, which is not always
	// the one read when the run began: a conversion may have published
	// since.
	version, err := cfg.Head.Publish(context.WithoutCancel(ctx), func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snap)
		x.Snapshots = snapshot.Prune(x.Snapshots, cfg.Retention, cfg.Now())
		return nil
	})
	if err != nil && version == 0 {
		return nil, fmt.Errorf("backup: %w", err)
	}
	if err != nil {
		return &Result{Snapshot: snap, RootVersion: version, Reasons: r.reasons}, fmt.Errorf("backup: root version %d: %w", version, err)
	}
	r.phase("done")
	// asked is the objects of unchanged files the servers were asked
	// about: the files whose turn it was, and the ones that had been away.
	r.log.Info("backup published", "snapshot", snap.ID, "files", snap.Files, "bytes", snap.Bytes, "uploaded", snap.Uploaded, "skipped", snap.Skipped, "partial", snap.Partial, "root", version,
		"asked", r.questions, "took", clock().Sub(began).Round(time.Second))
	return &Result{Snapshot: snap, RootVersion: version, Reasons: r.reasons}, nil
}

// now reads the caller's clock for a file. The files of a run are dealt
// with side by side, and the clock, like the progress, was given by a
// caller who wrote it for one reader: both are under the same lock.
func (r *run) now() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.Now()
}

// clock paces the reports and the estimate. It is not cfg.Now, which
// dates what the run records and which a test holds still.
var clock = time.Now

// report tells the caller where the run is: how far, once the files are
// counted, and for how long still while they are being stored. The count
// is taken before the run and the folders change meanwhile, so what is
// ahead is never less than what is behind; the percentage never goes back
// when more work is found, and says 100 only when the run is done.
func (r *run) report() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reportLocked()
}

// phase moves the run to its next part and says so.
func (r *run) phase(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prog.Phase = name
	r.reportLocked()
}

func (r *run) reportLocked() {
	now := clock()
	r.reported = now
	r.prog.SecondsLeft = 0
	if r.prog.Counted {
		total := max(r.prog.ahead, r.prog.behind)
		switch {
		case r.prog.Phase == "done":
			r.prog.Percent = 100
		case total > 0:
			r.prog.Percent = max(r.prog.Percent, min(int(r.prog.behind*100/total), 99))
		}
		if r.prog.Phase == "scanning" {
			r.estimate.observe(now, r.prog.behind)
			r.prog.SecondsLeft = int64(r.estimate.left(now, r.prog.behind, total) / time.Second)
		}
	}
	if r.cfg.Progress != nil {
		r.cfg.Progress(r.prog)
	}
}

// tick reports when the last report is a second old: the walk and an
// upload call it as often as they like. With mu held.
func (r *run) tick() {
	if clock().Sub(r.reported) >= time.Second {
		r.reportLocked()
	}
}

// pay moves the bar by work done on a file, by no more than the file
// still owes: what a file adds to the weight behind the run is what the
// count saw ahead for it, and work found on the way is added to both.
func (r *run) pay(w *work, units int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	units = max(0, min(units, w.owed))
	w.owed -= units
	r.prog.behind += units
	r.tick()
}

// settle puts what a file still owes behind the run: it is done with,
// stored or given up on.
func (r *run) settle(w *work) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prog.behind += w.owed
	w.owed = 0
	r.tick()
}

// found adds work the count did not see coming to what is ahead, and to
// what the file owes.
func (r *run) found(w *work, units int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prog.ahead += units
	w.owed += units
}

// dealt says how many of a file's bytes the run has dealt with so far,
// of the bytes the count found to send.
func (r *run) dealt(w *work, bytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prog.Done += bytes - w.done
	w.done = bytes
}

// metered tells how many bytes were read through it.
type metered struct {
	r    io.Reader
	read func(n int64)
}

func (m *metered) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	if n > 0 {
		m.read(int64(n))
	}
	return n, err
}

func (r *run) skip(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prog.Skipped++
	r.reasons[reason]++
}

// excluded applies the base-name globs and the relative prefixes.
func (r *run) excluded(root, p string, isDir bool) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	rel = filepath.ToSlash(rel)
	base := path.Base(rel)
	for _, pat := range r.excludes {
		if strings.Contains(pat, "/") {
			if rel == pat || strings.HasPrefix(rel, pat+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(pat, base); ok {
			return true
		}
	}
	_ = isDir
	return false
}

// work is a file the walk has looked at and that is not done with yet:
// what was told of it without the servers and without reading it, and
// what it does to the bar.
type work struct {
	p    string
	fi   fs.FileInfo
	key  string
	row  *localdb.ScanRow
	kind fileKind
	e    *snapshot.Entry
	owed int64 // the weight the count saw ahead for it that is not behind the run yet
	done int64 // of its bytes, how many the run has dealt with so far
}

// look takes a file in: what can be told of it from its name, its size
// and the scan cache. A tiny file is done with here, kept in its
// directory's object; any other comes back as work, which store ends.
func (r *run) look(p string) (*snapshot.Entry, *work, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, nil, err
	}
	if cloudPlaceholder(fi) {
		return nil, nil, errPlaceholder
	}
	key := scanKey(p, fi)
	e := &snapshot.Entry{Kind: snapshot.KindFile, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Mode: uint32(fi.Mode().Perm())}
	r.mu.Lock()
	r.prog.Current = p
	r.prog.Files++
	r.prog.Bytes += fi.Size()
	r.prog.behind += fileWeight
	r.tick()
	r.mu.Unlock()
	if fi.Size() < snapshot.InlineMax {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, nil, err
		}
		e.Inline = b
		return e, nil, nil
	}
	row, _ := r.cfg.DB.LookupScan(p)
	// What the count took this file for, and so what it saw ahead for it
	// beside the look just taken: that is paid off as the file is asked
	// about, read and sent, and settled when the file is done with, stored
	// or given up on. This is for the bar, and for whether the file waits
	// its turn in the walk or is left to the background; it decides
	// nothing of what is stored.
	kind := r.kind(p, fi.Size(), key, row, dataless(fi))
	if kind == kindChanged {
		r.changed++
	}
	return e, &work{p: p, fi: fi, key: key, row: row, kind: kind, e: e, owed: weight(kind, fi.Size(), row) - fileWeight}, nil
}

// store ends a file the walk looked at: by the scan key when nothing
// changed, by hash otherwise, as chunks when large.
func (r *run) store(ctx context.Context, w *work) (*snapshot.Entry, error) {
	defer r.settle(w)
	p, fi, key, row, e := w.p, w.fi, w.key, w.row, w.e
	now := r.now()
	if row != nil && row.Key == key && !r.rehash[p] && r.stillStored(ctx, w) {
		e.Cap, e.Chunks = row.Cap, row.Chunks
		row.LastSeen = now
		_ = r.cfg.DB.RememberScan(*row)
		return e, nil
	}
	// From here the file is read. The bytes of a new or changed file are
	// dealt with when it is done with, however that ends.
	if w.kind == kindChanged {
		defer r.dealt(w, fi.Size())
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// A file is read twice at most, here and section by section when it is
	// chunked: each reading pays half of what reading it weighs.
	h := blake3.New()
	if _, err := io.Copy(h, &metered{r: f, read: func(n int64) { r.pay(w, n/(2*hashShare)) }}); err != nil {
		return nil, err
	}
	var hash object.Hash
	copy(hash[:], h.Sum(nil))
	if fi2, err := f.Stat(); err == nil && scanKey(p, fi2) != key {
		return nil, errors.New("changed while being read")
	}
	newRow := localdb.ScanRow{Path: p, Key: key, Hash: hash, Size: fi.Size(), LastSeen: now, LastHashed: now, LastConfirmed: now}
	if fi.Size() <= snapshot.ChunkSize {
		capStr, err := r.storeSection(ctx, w, f, 0, fi.Size(), hash)
		if err != nil {
			return nil, err
		}
		e.Cap, newRow.Cap = capStr, capStr
	} else {
		for off := int64(0); off < fi.Size(); off += snapshot.ChunkSize {
			n := min(int64(snapshot.ChunkSize), fi.Size()-off)
			capStr, err := r.storeSection(ctx, w, f, off, n, object.Hash{})
			if err != nil {
				return nil, err
			}
			e.Chunks = append(e.Chunks, capStr)
		}
		newRow.Chunks = e.Chunks
	}
	_ = r.cfg.DB.RememberScan(newRow)
	return e, nil
}

// An unchanged file's objects are asked of the servers again once they
// have gone confirmEvery without an answer, a part in confirmCycle of the
// known paths in one run and never more than confirmMost: a storage
// server can lose a share, or have said it held one it did not, and the
// owner's device is the only one that can store the object again when
// fewer than k are left.
const (
	confirmEvery = 13 * 24 * time.Hour
	confirmCycle = 14
	confirmMost  = 20000
)

// stillStored is the RFC's check before a root: a capability taken from
// the scan cache that the previous root may not reference is confirmed
// on the servers, which also touches it there. A file seen in the last
// published snapshot is referenced by the current root and is probed
// only when its turn in the rolling confirmation has come; one that was
// away longer, or any file before the first snapshot, is always probed.
// An object that is gone or tombstoned makes the file a miss, hashed and
// stored again. In the rolling confirmation an object is gone only when
// enough servers answered and fewer than k shares are left: see settled.
func (r *run) stillStored(ctx context.Context, w *work) bool {
	row := w.row
	away := r.lastSnapshot.IsZero() || row.LastSeen.Before(r.lastSnapshot)
	if !away && !r.confirm[row.Path] {
		return true
	}
	caps := row.Chunks
	if row.Cap != "" {
		caps = []string{row.Cap}
	}
	for _, c := range caps {
		rc, err := object.ParseReadCap(c)
		if err != nil {
			return false
		}
		h, err := r.check(ctx, c, rc)
		r.mu.Lock()
		r.questions++
		r.mu.Unlock()
		r.pay(w, probeWeight) // the count saw one question ahead for each object
		answered := err == nil && h != nil && settled(h)
		if !away && !answered {
			// Too few servers answered: the file keeps its turn.
			return true
		}
		if err != nil || h == nil || !h.Readable {
			if answered {
				// What the device remembers of the object is wrong too: the
				// upload asks the servers and not the cache.
				if o, _ := r.cfg.DB.LookupByCap(c); o != nil {
					_ = r.cfg.DB.Forget(o.PlaintextHash, o.Params)
				}
			}
			r.log.Info("a cached object is gone from the grid; the file is stored again", "err", err)
			return false
		}
	}
	row.LastConfirmed = r.now()
	return true
}

// confirmAtOnce is how many objects of the rolling confirmation are with
// the servers at the same time. One after another, a question's time is
// the slowest server's answer, and a run's confirmation was that times
// the files whose turn it was.
const confirmAtOnce = 8

// answer is what the servers said about one object that was asked about
// ahead of the walk. Whoever sets taken asks, and closes done once h and
// err are set.
type answer struct {
	taken bool
	done  chan struct{}
	h     *engine.Health
	err   error
}

// askAhead puts the questions of the rolling confirmation to the servers,
// confirmAtOnce at a time and in about the order the walk comes to their
// files. It decides nothing: the walk takes each answer as it would have
// taken its own, and asks for itself about an object this has not come
// to. The function returned stops the asking and waits for it to end.
func (r *run) askAhead(ctx context.Context) (stop func()) {
	if len(r.confirm) == 0 {
		return func() {}
	}
	paths := make([]string, 0, len(r.confirm))
	for p := range r.confirm {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	r.answers = map[string]*answer{}
	ctx, cancel := context.WithCancel(ctx)
	type question struct {
		cap string
		a   *answer
	}
	questions := make(chan question)
	var wg sync.WaitGroup
	for i := 0; i < confirmAtOnce; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for q := range questions {
				r.askMu.Lock()
				mine := !q.a.taken
				q.a.taken = true
				r.askMu.Unlock()
				if !mine {
					continue // the walk came to it first
				}
				if rc, err := object.ParseReadCap(q.cap); err != nil {
					q.a.err = err
				} else {
					q.a.h, q.a.err = r.cfg.Engine.Check(ctx, rc)
				}
				close(q.a.done)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(questions)
		for _, p := range paths {
			for _, c := range r.due(p) {
				r.askMu.Lock()
				a := r.answers[c]
				fresh := a == nil
				if fresh {
					a = &answer{done: make(chan struct{})}
					r.answers[c] = a
				}
				r.askMu.Unlock()
				if !fresh {
					continue // two files with the same bytes: one question
				}
				select {
				case questions <- question{c, a}:
				case <-ctx.Done():
					return
				}
			}
			if ctx.Err() != nil {
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}

// due is the objects the walk will ask the servers about for a file of
// the rolling confirmation: none when the file is gone, changed, tiny or
// to be read again, since the walk then asks no such question.
func (r *run) due(p string) []string {
	if r.rehash[p] {
		return nil
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || cloudPlaceholder(fi) || fi.Size() < snapshot.InlineMax {
		return nil
	}
	row, _ := r.cfg.DB.LookupScan(p)
	if row == nil || row.Key != scanKey(p, fi) {
		return nil
	}
	if row.Cap != "" {
		return []string{row.Cap}
	}
	return row.Chunks
}

// check asks the servers about an object, or takes the answer that was
// asked for ahead of the walk, waiting for it when the question is still
// with the servers. An object the asking ahead has not come to is the
// walk's, and is marked as taken here so that the asking ahead passes it:
// left unmarked it was asked about a second time, for an answer nobody
// took, whenever the walk came to a file first.
func (r *run) check(ctx context.Context, capStr string, rc object.ReadCap) (*engine.Health, error) {
	if r.answers == nil {
		return r.cfg.Engine.Check(ctx, rc) // nothing is asked ahead in this run
	}
	r.askMu.Lock()
	a := r.answers[capStr]
	if a == nil {
		a = &answer{done: make(chan struct{})}
		r.answers[capStr] = a
	}
	mine := !a.taken
	a.taken = true
	r.askMu.Unlock()
	if mine {
		a.h, a.err = r.cfg.Engine.Check(ctx, rc)
		close(a.done)
		return a.h, a.err
	}
	select {
	case <-a.done:
		return a.h, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// settled reports whether enough servers answered a placement check for
// "fewer than k shares" to mean the object is lost and not that its
// holders are away. An object placed in full survives the loss of n-k
// shares, and placement gives one server ceil(n/S) of them, so that many
// servers may be silent: the shares they could hold are the ones the
// encoding spares. Waiting for every server would wait for ever on a
// network where one is switched off. The cost of being wrong is an upload
// of shares that turn out to be surplus, which the hub releases.
func settled(h *engine.Health) bool {
	if h.Asked <= 0 || h.N <= 0 {
		return false
	}
	part := (h.N + h.Asked - 1) / h.Asked
	return (h.Asked-h.Answered)*part <= h.N-h.K
}

// storeSection stores a file's bytes, or a chunk, as one object: asked
// of the engine by hash first, uploaded only when missing. The count took
// a new or changed file's bytes and objects for work ahead; a section of
// a file it took for unchanged is added to that when it has to be sent
// after all.
func (r *run) storeSection(ctx context.Context, w *work, f *os.File, off, n int64, known object.Hash) (string, error) {
	foreseen := w.kind == kindChanged
	sec := io.NewSectionReader(f, off, n)
	hash := known
	if hash == (object.Hash{}) {
		h := blake3.New()
		if _, err := io.Copy(h, sec); err != nil {
			return "", err
		}
		copy(hash[:], h.Sum(nil))
	}
	// One file at a time stores these bytes: a second one with the same
	// finds them stored, as it did when files came one after the other.
	free, err := r.alone(ctx, hash)
	if err != nil {
		return "", err
	}
	defer free()
	done := w.done
	if rc, ok, err := r.cfg.Engine.Has(ctx, hash, n); err == nil && ok {
		// Already stored: read, and dealt with without being sent.
		r.pay(w, n/(2*hashShare))
		if foreseen {
			r.dealt(w, done+n)
			r.pay(w, n+objectWeight)
		}
		return rc.String(), nil
	}
	if _, err := sec.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if !foreseen {
		r.mu.Lock()
		counted := r.prog.Counted
		if counted {
			r.prog.Work += n
		}
		r.mu.Unlock()
		if counted {
			r.found(w, n+objectWeight)
		}
	}
	// The bar moves while the object is sent, not only once it is stored;
	// stored or refused, the section is behind the run afterwards.
	told := int64(0)
	rc, err := r.cfg.Engine.Put(engine.WithSendProgress(ctx, func(sent, _ int64) {
		if sent = min(sent, n); sent > told {
			r.dealt(w, done+sent)
			r.pay(w, sent-told)
			told = sent
		}
	}), sec, n)
	r.dealt(w, done+n)
	r.pay(w, n-told+objectWeight+n/(2*hashShare))
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.prog.Uploaded += n
	r.reportLocked()
	r.mu.Unlock()
	return rc.String(), nil
}

// putDirectory stores a directory object; an unchanged folder costs nothing.
func (r *run) putDirectory(ctx context.Context, d *snapshot.Directory) (string, error) {
	b, err := d.Encode()
	if err != nil {
		return "", err
	}
	return r.putBytes(ctx, b)
}

func (r *run) putBytes(ctx context.Context, b []byte) (string, error) {
	hash := object.Sum(b)
	// Two folders with the same listing, empty ones for a start, are one
	// object.
	free, err := r.alone(ctx, hash)
	if err != nil {
		return "", err
	}
	defer free()
	if rc, ok, err := r.cfg.Engine.Has(ctx, hash, int64(len(b))); err == nil && ok {
		return rc.String(), nil
	}
	rc, err := r.cfg.Engine.Put(ctx, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	r.prog.Uploaded += int64(len(b))
	r.mu.Unlock()
	return rc.String(), nil
}

// skipReason classifies a file that could not be read: the reason counted
// for the page, and the wording the snapshot entry keeps. A placeholder
// of a file evicted to the cloud (iCloud Drive's optimised storage, or
// another file provider's online-only file) fails with EDEADLK on macOS
// when a service is not allowed to fetch it; the backup lists it rather
// than pulling it down.
func skipReason(ctx context.Context, err error) (counted, detail string) {
	switch {
	case errors.Is(err, errPlaceholder):
		return "not on this computer", err.Error()
	case errors.Is(err, fs.ErrPermission):
		return "permission denied", err.Error()
	case ctx.Err() != nil:
		return "interrupted", err.Error()
	case errors.Is(err, syscall.EDEADLK):
		return "not on this computer", "evicted to the cloud, not on this computer: " + err.Error()
	}
	return "unreadable", err.Error()
}

// errPlaceholder is a file a cloud provider keeps online-only.
var errPlaceholder = errors.New("evicted to the cloud, not on this computer")

// SkipReasons words why files were skipped, most frequent first: "2 not on
// this computer, 1 permission denied". Empty when nothing was skipped.
func (res *Result) SkipReasons() string {
	reasons := make([]string, 0, len(res.Reasons))
	for reason := range res.Reasons {
		reasons = append(reasons, reason)
	}
	sort.Slice(reasons, func(i, j int) bool {
		if res.Reasons[reasons[i]] != res.Reasons[reasons[j]] {
			return res.Reasons[reasons[i]] > res.Reasons[reasons[j]]
		}
		return reasons[i] < reasons[j]
	})
	parts := make([]string, len(reasons))
	for i, reason := range reasons {
		parts[i] = fmt.Sprintf("%d %s", res.Reasons[reason], reason)
	}
	return strings.Join(parts, ", ")
}
