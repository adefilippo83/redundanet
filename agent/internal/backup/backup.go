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
	Now       func() time.Time
	Progress  func(Progress)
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
	questions    int64              // the objects of unchanged files the walk took an answer for
	prog         Progress
	reasons      map[string]int64
	lastSnapshot time.Time // when the last published snapshot of this set started, to the second; zero before the first
	changed      int64     // new and changed files met so far: a directory's object is new when this moved below it
	owed         int64     // of the file in hand: the weight the count saw ahead for it that is not behind the run yet
	reported     time.Time // the last report, on the clock that paces them
	estimate     estimator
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
	r := &run{cfg: cfg, log: cfg.Log.With("component", "backup", "set", cfg.Set.Name), start: cfg.Now(), reasons: map[string]int64{}}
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
	r.prog.Phase = "counting"
	r.report()
	r.count(ctx)
	r.prog.Phase = "scanning"
	r.report()

	var tops []snapshot.Entry
	partial := false
	for _, folder := range cfg.Set.Folders {
		abs, err := filepath.Abs(folder)
		if err != nil {
			abs = folder
		}
		// The probe first: a folder the system guards is listed with the
		// setting to change, not scanned into a tree of refusals.
		if err := ProbeFolder(abs); err != nil {
			name, u := snapshot.MakeName(abs)
			tops = append(tops, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: err.Error()})
			r.skip("folder unreadable")
			r.log.Warn("folder not backed up", "folder", abs, "err", err)
			continue
		}
		e, err := r.scanDir(ctx, abs, abs)
		if err != nil {
			// A folder that cannot be read at all is listed as skipped.
			name, u := snapshot.MakeName(abs)
			tops = append(tops, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: err.Error()})
			r.skip("folder unreadable")
			continue
		}
		name, u := snapshot.MakeName(abs)
		e.Name, e.UTF8 = name, u
		tops = append(tops, *e)
		if ctx.Err() != nil {
			partial = true
		}
	}
	stopAsking()
	// The top directory: one entry per configured folder, by its path.
	r.prog.Phase = "publishing"
	r.report()
	topCap, err := r.putDirectory(context.WithoutCancel(ctx), snapshot.NewDirectory(tops))
	if err != nil {
		return nil, err
	}
	snap := snapshot.Snapshot{ID: r.id, Started: r.start, Finished: cfg.Now(), Set: cfg.Set.Name, Folders: cfg.Set.Folders, Top: topCap,
		Files: r.prog.Files, Bytes: r.prog.Bytes, Uploaded: r.prog.Uploaded, Skipped: r.prog.Skipped, Partial: partial || ctx.Err() != nil}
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
	r.prog.Phase = "done"
	r.report()
	// asked is the objects of unchanged files the servers were asked
	// about: the files whose turn it was, and the ones that had been away.
	r.log.Info("backup published", "snapshot", snap.ID, "files", snap.Files, "bytes", snap.Bytes, "uploaded", snap.Uploaded, "skipped", snap.Skipped, "partial", snap.Partial, "root", version,
		"asked", r.questions, "took", clock().Sub(began).Round(time.Second))
	return &Result{Snapshot: snap, RootVersion: version, Reasons: r.reasons}, nil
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
// upload call it as often as they like.
func (r *run) tick() {
	if clock().Sub(r.reported) >= time.Second {
		r.report()
	}
}

// pay moves the bar by work done on the file in hand, by no more than the
// file still owes: what a file adds to the weight behind the run is what
// the count saw ahead for it, and work found on the way is added to both.
func (r *run) pay(units int64) {
	units = max(0, min(units, r.owed))
	r.owed -= units
	r.prog.behind += units
	r.tick()
}

// settle puts what the file in hand still owes behind the run: it is
// done with, stored or given up on.
func (r *run) settle() {
	r.prog.behind += r.owed
	r.owed = 0
	r.tick()
}

// found adds work the count did not see coming to what is ahead, and to
// what the file in hand owes.
func (r *run) found(units int64) {
	r.prog.ahead += units
	r.owed += units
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

// scanDir builds the directory object of dir, bottom-up.
func (r *run) scanDir(ctx context.Context, root, dir string) (*snapshot.Entry, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	changed := r.changed
	var entries []snapshot.Entry
	var files, bytesBelow int64
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			break
		}
		p := filepath.Join(dir, it.Name())
		name, u := snapshot.MakeName(it.Name())
		if r.excluded(root, p, it.IsDir()) {
			continue
		}
		mode := it.Type()
		switch {
		case mode.IsDir():
			sub, err := r.scanDir(ctx, root, p)
			if err != nil {
				entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: err.Error()})
				r.skip("directory unreadable")
				continue
			}
			sub.Name, sub.UTF8 = name, u
			files += sub.Entries
			bytesBelow += sub.Bytes
			entries = append(entries, *sub)
		case mode&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: err.Error()})
				r.skip("symlink unreadable")
				continue
			}
			entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSymlink, Target: target})
		case mode.IsRegular():
			e, err := r.scanFile(ctx, p)
			if err != nil {
				reason, detail := skipReason(ctx, err)
				entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: detail})
				r.skip(reason)
				continue
			}
			e.Name, e.UTF8 = name, u
			files++
			bytesBelow += e.Size
			entries = append(entries, *e)
		default:
			entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: "not a file, directory or symlink"})
			r.skip("special file")
		}
	}
	if ctx.Err() != nil {
		// Whatever the walk did not reach is listed, so the snapshot says
		// what it holds and what it does not.
		seen := map[string]bool{}
		for _, e := range entries {
			seen[string(e.Name)] = true
		}
		for _, it := range items {
			if !seen[it.Name()] && !r.excluded(root, filepath.Join(dir, it.Name()), it.IsDir()) {
				name, u := snapshot.MakeName(it.Name())
				entries = append(entries, snapshot.Entry{Name: name, UTF8: u, Kind: snapshot.KindSkipped, Reason: "interrupted"})
				r.skip("interrupted")
			}
		}
	}
	d := snapshot.NewDirectory(entries)
	capStr, err := r.putDirectory(context.WithoutCancel(ctx), d)
	// The directory's object is behind the run where the count saw it
	// ahead: on the first run, and when something below changed.
	if r.lastSnapshot.IsZero() || r.changed != changed {
		r.prog.behind += objectWeight
		r.tick()
	}
	if err != nil {
		return nil, err
	}
	e := &snapshot.Entry{Kind: snapshot.KindDir, Cap: capStr, Entries: files, Bytes: bytesBelow}
	if fi, err := os.Lstat(dir); err == nil {
		e.Mtime, e.Mode = fi.ModTime().UnixNano(), uint32(fi.Mode().Perm())
	}
	return e, nil
}

// scanFile stores one file: by the scan key when nothing changed, by hash
// otherwise, inline when tiny, as chunks when large.
func (r *run) scanFile(ctx context.Context, p string) (*snapshot.Entry, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if cloudPlaceholder(fi) {
		return nil, errPlaceholder
	}
	key := scanKey(p, fi)
	now := r.cfg.Now()
	r.prog.Current = p
	e := &snapshot.Entry{Kind: snapshot.KindFile, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Mode: uint32(fi.Mode().Perm())}
	r.prog.Files++
	r.prog.Bytes += fi.Size()
	r.prog.behind += fileWeight
	r.tick()
	if fi.Size() < snapshot.InlineMax {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		e.Inline = b
		return e, nil
	}
	row, _ := r.cfg.DB.LookupScan(p)
	// What the count took this file for, and so what it saw ahead for it
	// beside the look just taken: that is paid off as the file is asked
	// about, read and sent, and settled when the file is done with, stored
	// or given up on. This is for the bar and decides nothing below.
	kind := r.kind(p, fi.Size(), key, row, dataless(fi))
	if kind == kindChanged {
		r.changed++
	}
	r.owed = weight(kind, fi.Size(), row) - fileWeight
	defer r.settle()
	if row != nil && row.Key == key && !r.rehash[p] && r.stillStored(ctx, row) {
		e.Cap, e.Chunks = row.Cap, row.Chunks
		row.LastSeen = now
		_ = r.cfg.DB.RememberScan(*row)
		return e, nil
	}
	// From here the file is read. The bytes of a new or changed file are
	// dealt with when it is done with, however that ends.
	if kind == kindChanged {
		done := r.prog.Done
		defer func() { r.prog.Done = done + fi.Size() }()
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// A file is read twice at most, here and section by section when it is
	// chunked: each reading pays half of what reading it weighs.
	h := blake3.New()
	if _, err := io.Copy(h, &metered{r: f, read: func(n int64) { r.pay(n / (2 * hashShare)) }}); err != nil {
		return nil, err
	}
	var hash object.Hash
	copy(hash[:], h.Sum(nil))
	if fi2, err := f.Stat(); err == nil && scanKey(p, fi2) != key {
		return nil, errors.New("changed while being read")
	}
	newRow := localdb.ScanRow{Path: p, Key: key, Hash: hash, Size: fi.Size(), LastSeen: now, LastHashed: now, LastConfirmed: now}
	if fi.Size() <= snapshot.ChunkSize {
		capStr, err := r.storeSection(ctx, f, 0, fi.Size(), row, hash, kind == kindChanged)
		if err != nil {
			return nil, err
		}
		e.Cap, newRow.Cap = capStr, capStr
	} else {
		for off := int64(0); off < fi.Size(); off += snapshot.ChunkSize {
			n := min(int64(snapshot.ChunkSize), fi.Size()-off)
			capStr, err := r.storeSection(ctx, f, off, n, nil, object.Hash{}, kind == kindChanged)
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
func (r *run) stillStored(ctx context.Context, row *localdb.ScanRow) bool {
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
		r.questions++
		r.pay(probeWeight) // the count saw one question ahead for each object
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
	row.LastConfirmed = r.cfg.Now()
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
// of the engine by hash first, uploaded only when missing. foreseen says
// the count took the file for new or changed, so the section's bytes and
// its object are in what it found ahead; a section of a file it took for
// unchanged is added to that when it has to be sent after all.
func (r *run) storeSection(ctx context.Context, f *os.File, off, n int64, prev *localdb.ScanRow, known object.Hash, foreseen bool) (string, error) {
	sec := io.NewSectionReader(f, off, n)
	hash := known
	if hash == (object.Hash{}) {
		h := blake3.New()
		if _, err := io.Copy(h, sec); err != nil {
			return "", err
		}
		copy(hash[:], h.Sum(nil))
	}
	done := r.prog.Done
	if rc, ok, err := r.cfg.Engine.Has(ctx, hash, n); err == nil && ok {
		// Already stored: read, and dealt with without being sent.
		r.pay(n / (2 * hashShare))
		if foreseen {
			r.prog.Done = done + n
			r.pay(n + objectWeight)
		}
		return rc.String(), nil
	}
	if _, err := sec.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if !foreseen && r.prog.Counted {
		r.found(n + objectWeight)
		r.prog.Work += n
	}
	// The bar moves while the object is sent, not only once it is stored;
	// stored or refused, the section is behind the run afterwards.
	told := int64(0)
	rc, err := r.cfg.Engine.Put(engine.WithSendProgress(ctx, func(sent, _ int64) {
		if sent = min(sent, n); sent > told {
			r.prog.Done = done + sent
			r.pay(sent - told)
			told = sent
		}
	}), sec, n)
	r.prog.Done = done + n
	r.pay(n - told + objectWeight + n/(2*hashShare))
	if err != nil {
		return "", err
	}
	r.prog.Uploaded += n
	r.report()
	_ = prev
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
	if rc, ok, err := r.cfg.Engine.Has(ctx, hash, int64(len(b))); err == nil && ok {
		return rc.String(), nil
	}
	rc, err := r.cfg.Engine.Put(ctx, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", err
	}
	r.prog.Uploaded += int64(len(b))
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
