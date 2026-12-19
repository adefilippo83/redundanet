// Package jobs runs the backup, restore test and restore jobs inside the
// agent: the configuration file of backup sets, the schedule, one run at a
// time, and the status the local page and the census show.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/rebalance"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// File is backup.yaml in the data directory.
type File struct {
	Version      int                `yaml:"version"` // of this file's defaults; 2 made the restore test weekly
	Sets         []backup.Set       `yaml:"sets"`
	Every        time.Duration      `yaml:"every"`         // between runs of each set; default 24h
	VerifyEvery  time.Duration      `yaml:"verify_every"`  // between restore tests; default 7 days
	VerifyFor    time.Duration      `yaml:"verify_for"`    // how long one restore test goes on reading; default 10 minutes
	CleanupEvery time.Duration      `yaml:"cleanup_every"` // between cleanups of unreferenced objects; default 7 days
	Retention    snapshot.Retention `yaml:"retention"`
	// The bandwidth caps (RFC F8) on this device's mesh traffic, in
	// kilobytes per second; 0 is none.
	UploadKBps   int `yaml:"upload_kbps,omitempty"`
	DownloadKBps int `yaml:"download_kbps,omitempty"`
}

const fileName = "backup.yaml"

// runsFile keeps the last run of every set across restarts, so a
// self-update does not read as sets that never ran, on the page, in
// `backup list` and in migrate-node's checks.
const runsFile = "runs.json"

// cleanupFile keeps the report of the last cleanup across restarts: the
// page shows it, and the scheduler counts the next cleanup from it.
const cleanupFile = "cleanup.json"

// The restore test and the cleanup are due by the clock on the wall,
// counted from the last one on record, so a restart, which every release
// is, and a laptop's sleep do not put them off. The scheduler looks every
// dueEvery; one that did not complete is tried again after retryAfter, or
// after its own interval when that is shorter. A cleanup that ended for
// want of answers (cleanup.Report.Unanswered) is tried again after
// retrySoon: a laptop whose cleanup comes due in its sleep found the
// servers silent, waited a day, and found them silent again the next
// night, week after week.
const (
	dueEvery   = 10 * time.Minute
	retryAfter = 24 * time.Hour
	retrySoon  = time.Hour
)

// Defaults of the file.
const (
	fileVersion        = 2
	defaultVerifyEvery = 7 * 24 * time.Hour
	// A restore test reads verifyFiles files whatever the time, and then
	// goes on for defaultVerifyFor, or until it has read its part of a
	// walk through everything in walkWithin.
	verifyFiles      = 20
	defaultVerifyFor = 10 * time.Minute
	walkWithin       = 90 * 24 * time.Hour
	oldVerifyEvery   = 30 * 24 * time.Hour // the default files of version 1 were saved with
)

// Load reads the configuration; a missing file is an empty one. A file
// saved by an earlier version with the monthly restore test it then
// defaulted to moves to the weekly one: the month the G2 gate measures
// is made of weekly tests.
func Load(dir string) (*File, error) {
	f := &File{Version: fileVersion, Every: 24 * time.Hour, VerifyEvery: defaultVerifyEvery, VerifyFor: defaultVerifyFor, CleanupEvery: 7 * 24 * time.Hour, Retention: snapshot.DefaultRetention}
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	f.Version = 0
	if err := yaml.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("jobs: %s: %w", fileName, err)
	}
	if f.Version < 2 && f.VerifyEvery == oldVerifyEvery {
		f.VerifyEvery = defaultVerifyEvery
	}
	f.Version = fileVersion
	if f.Every <= 0 {
		f.Every = 24 * time.Hour
	}
	if f.VerifyEvery <= 0 {
		f.VerifyEvery = defaultVerifyEvery
	}
	if f.VerifyFor <= 0 {
		f.VerifyFor = defaultVerifyFor
	}
	if f.CleanupEvery <= 0 {
		f.CleanupEvery = 7 * 24 * time.Hour
	}
	if f.Retention == (snapshot.Retention{}) {
		f.Retention = snapshot.DefaultRetention
	}
	return f, nil
}

// Save writes the configuration.
func (f *File) Save(dir string) error {
	b, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, fileName+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, fileName))
}

// Find returns a set by name.
func (f *File) Find(name string) *backup.Set {
	for i := range f.Sets {
		if f.Sets[i].Name == name {
			return &f.Sets[i]
		}
	}
	return nil
}

// RunStatus is the last run of one set, and the run in progress.
type RunStatus struct {
	Set      string           `json:"set"`
	Running  bool             `json:"running"`
	Progress *backup.Progress `json:"progress,omitempty"`
	LastAt   time.Time        `json:"last_at,omitempty"`
	Last     *backup.Result   `json:"last,omitempty"`
	LastErr  string           `json:"last_error,omitempty"`
	// DoneAt is when the set's last run that ended well ended: a snapshot
	// of everything it set out to store. A later run that failed or
	// stopped part way leaves it as it is.
	DoneAt time.Time `json:"done_at,omitzero"`
	// Needs lists the set's folders the service cannot read right now,
	// each with the setting to change; checked when the status is asked.
	Needs []string `json:"needs,omitempty"`
}

// RestoreStatus is the restore in progress or the last one.
type RestoreStatus struct {
	Running bool            `json:"running"`
	Device  string          `json:"device,omitempty"`
	Snap    string          `json:"snapshot,omitempty"`
	Path    string          `json:"path,omitempty"`
	Target  string          `json:"target,omitempty"`
	At      time.Time       `json:"at,omitempty"`
	Report  *restore.Report `json:"report,omitempty"`
	Err     string          `json:"error,omitempty"`
}

// Status is everything the page shows about the jobs.
type Status struct {
	Sets         []backup.Set       `json:"sets"`
	Every        string             `json:"every"`
	VerifyEvery  string             `json:"verify_every"`
	VerifyFor    string             `json:"verify_for"`
	UploadKBps   int                `json:"upload_kbps"`
	DownloadKBps int                `json:"download_kbps"`
	CleanupEvery string             `json:"cleanup_every"`
	Retention    snapshot.Retention `json:"retention"`
	// Budget is what the member stores against their allocation, as the
	// last run attempt measured it; nil before the first.
	Budget     *Budget               `json:"budget,omitempty"`
	Runs       []RunStatus           `json:"runs"`
	LastVerify *restore.Verification `json:"last_verify,omitempty"`
	// Verifications are the newest restore tests first, as the device
	// kept them; VerifyStreak is how many weeks in a row had a passing
	// one, counting back from this week.
	Verifications []localdb.Verification `json:"verifications,omitempty"`
	VerifyStreak  int                    `json:"verify_streak"`
	// Coverage is how far the restore tests have walked through what the
	// sets hold; nil before the first backup.
	Coverage    *Coverage         `json:"coverage,omitempty"`
	Restore     *RestoreStatus    `json:"restore,omitempty"`
	LastCleanup *cleanup.Report   `json:"last_cleanup,omitempty"`
	Cleaning    bool              `json:"cleaning"`
	Rebalance   *rebalance.Status `json:"rebalance,omitempty"` // the conversion running or last run
}

// Coverage is how far the restore tests have walked through the files
// the device's sets hold as objects of their own: of so many files and
// bytes, so many were read back since the walk began. A walk is meant to
// end within Days; Since is its beginning, or Days ago when it began
// before that.
type Coverage struct {
	Since     time.Time `json:"since"`
	Days      int       `json:"days"`
	Files     int64     `json:"files"`
	Bytes     int64     `json:"bytes"`
	DoneFiles int64     `json:"done_files"`
	DoneBytes int64     `json:"done_bytes"`
}

// Tested is a restore test that ran, as whoever signs a statement of it
// is told: what it found, how many backup sets the device has and from
// how many the test read, what the snapshots it read from hold, and how
// far the walk is. Walk is nil for a test that took a sample of one
// snapshot, which is what a device does whose records name no file.
type Tested struct {
	V          *restore.Verification
	Sets       int
	SetsTested int
	Files      int64
	Bytes      int64
	Walk       *Coverage
}

// Ran is one run of a backup set, as a signed statement of the run tells
// it: when it began and ended, what its snapshot holds, how it ended,
// and what that leaves true of the device's sets together.
type Ran struct {
	// Started is when the run began: for a run with a snapshot, the
	// moment the snapshot is known by.
	Started time.Time
	At      time.Time
	// Failed says the run ended in an error: Result is nil then, since
	// nothing is to be said of a snapshot, not even of one whose record
	// may not have reached the servers. Partial says the run published
	// what it had stored and no more.
	Result  *backup.Result
	Failed  bool
	Partial bool
	// Sets is the device's backup sets, and Oldest the oldest of their
	// last runs that ended well, zero while a set has none.
	Sets   int
	Oldest time.Time
}

// Config wires the runner.
type Config struct {
	DataDir string
	Engine  engine.Engine
	DB      *localdb.DB
	Member  identity.Key
	Device  identity.Key
	// Revocations lists the member's revoked devices, for the cleanup; nil
	// when the agent runs from a manifest file.
	Revocations func() []*identity.SignedRevocation
	// OnLimits receives the bandwidth caps, on load and whenever they
	// change, for the limiters that pace the mesh streams.
	OnLimits func(uploadKBps, downloadKBps int)
	// Manifest is the current manifest, for the conversion job; nil means
	// no conversion ever runs.
	Manifest func() *manifest.Manifest
	// OnVerification is told of each restore test that ran: what a signed
	// statement of the test says.
	OnVerification func(t Tested)
	// OnBackup is told of each run of a backup set, however it ended.
	OnBackup func(ran Ran)
	// Room is the free space of a directory, for the restore test, which
	// passes over a file that would not fit where it reads back to; nil
	// does not look.
	Room     func(dir string) (int64, error)
	SpoolDir string
	Log      *slog.Logger
	Now      func() time.Time
	// Head writes this device's root: the one head of the process, which
	// the backup runs and the conversion publish through, so neither
	// drops what the other published. The runner makes one when nil.
	Head *head.Head
	// Buckets, when set, is the restore test's pass through the buckets
	// of the S3 interface, for the time given: how many objects it read,
	// how many came back as stored, their bytes, and what failed. A
	// failure names a bucket and a key, as a file's names its path.
	Buckets func(ctx context.Context, lasting time.Duration) (read, ok int, bytes int64, failed []string)
}

// Runner schedules and runs the jobs.
type Runner struct {
	cfg  Config
	log  *slog.Logger
	mu   sync.Mutex
	file *File
	runs map[string]*RunStatus
	busy bool
	kick chan string
	// reconf wakes the scheduler when the intervals changed.
	reconf chan struct{}
	budget *Budget

	lastVerify  *restore.Verification
	restore     *RestoreStatus
	lastCleanup *cleanup.Report
	cleaning    bool
	rebalance   *rebalance.Status
	conv        conversionSaid // what the heartbeat says of the conversion
	// When this process last started a restore test and a cleanup, for
	// the pause after one that did not complete.
	verifyTried, cleanupTried time.Time
	// handovers counts the self-update handovers that took this process's
	// network endpoint away, and handingOver says one is under way: a job
	// that fails while it is did not fail on its own, and is set aside
	// rather than recorded. See HandingOver.
	handovers   uint64
	handingOver bool
	// cover is the restore tests' coverage as the status last counted it,
	// and covered when that was.
	cover   *Coverage
	covered time.Time
}

// New loads the configuration.
func New(cfg Config) (*Runner, error) {
	if cfg.Engine == nil || cfg.DB == nil || cfg.DataDir == "" {
		return nil, errors.New("jobs: engine, db and data dir are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	f, err := Load(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	if cfg.Head == nil {
		cfg.Head = head.New(head.Config{Engine: cfg.Engine, Member: cfg.Member, Device: cfg.Device, Now: cfg.Now, Log: cfg.Log})
	}
	r := &Runner{cfg: cfg, log: cfg.Log.With("component", "jobs"), file: f, runs: loadRuns(cfg.DataDir), kick: make(chan string, 8), reconf: make(chan struct{}, 1)}
	for _, s := range f.Sets {
		if snapshot.IsBucketSet(s.Name) {
			// Made before such names were set aside. It is backed up as it
			// was, and its snapshots are no longer thinned: remove the set
			// and add it under another name.
			r.log.Warn("a backup set has a name that is for buckets; its snapshots are all kept, and a set under another name is thinned as before", "set", s.Name)
		}
	}
	// The last restore test survives a restart: the census says when it
	// was, and the page what it found.
	if vs, err := cfg.DB.Verifications(1); err == nil && len(vs) == 1 {
		r.lastVerify = fromRecord(vs[0])
	}
	r.lastCleanup = loadCleanup(cfg.DataDir)
	r.conv = loadConversion(cfg.DataDir)
	if cfg.OnLimits != nil {
		cfg.OnLimits(f.UploadKBps, f.DownloadKBps)
	}
	return r, nil
}

// Budget is the member's use of their allocation: what the storage servers
// hold for the member, counted as the data it stands for (share bytes
// times k/n), against the manifest's allocation. A run is refused once
// the allocation is used up; the servers bound it with headroom anyway.
type Budget struct {
	UsedGB    float64   `json:"used_gb"`
	AllowedGB int       `json:"allowed_gb"`
	Servers   int       `json:"servers"`  // storage servers asked
	Answered  int       `json:"answered"` // that answered; the use is a lower bound when fewer
	At        time.Time `json:"at"`
	Exhausted bool      `json:"exhausted"`
}

// ErrBudget is a run refused for a used-up allocation.
var ErrBudget = errors.New("the member's allocation is used up")

// checkBudget asks the servers what they hold for the member and sets the
// budget; nil when it cannot be known (no manifest, no allocation, no
// server answering), which never blocks a run.
func (r *Runner) checkBudget(ctx context.Context) *Budget {
	if r.cfg.Manifest == nil {
		return nil
	}
	man := r.cfg.Manifest()
	if man == nil {
		return nil
	}
	mem := man.MemberByKey(r.cfg.Member)
	if mem == nil {
		return nil
	}
	allowed := man.Allocation(mem.Name)
	if allowed <= 0 || man.Network.Encoding.N == 0 {
		return nil
	}
	uctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	u, err := r.cfg.Engine.Usage(uctx)
	if err != nil || u.Answered == 0 {
		r.log.Warn("the member's use of the allocation could not be measured", "err", err)
		return nil
	}
	e := man.Network.Encoding
	logical := u.Bytes * int64(e.K) / int64(e.N)
	b := &Budget{UsedGB: float64(logical) / 1e9, AllowedGB: allowed, Servers: u.Servers, Answered: u.Answered, At: r.cfg.Now(), Exhausted: logical >= int64(allowed)*1e9}
	r.mu.Lock()
	r.budget = b
	r.mu.Unlock()
	return b
}

// Allowed says whether the member's allocation has room, as a backup run
// asks before it starts: the S3 interface asks it before it takes a
// body. The measure is kept for five minutes.
func (r *Runner) Allowed(ctx context.Context) error {
	r.mu.Lock()
	b := r.budget
	r.mu.Unlock()
	if b == nil || r.cfg.Now().Sub(b.At) > 5*time.Minute {
		b = r.checkBudget(ctx)
	}
	if b != nil && b.Exhausted {
		return fmt.Errorf("%w: %.1f of %d GB", ErrBudget, b.UsedGB, b.AllowedGB)
	}
	return nil
}

// CleanupWaits says the device's last cleanup refused to delete so large
// a share of what the member holds, and waits for `backup cleanup
// --force`.
func (r *Runner) CleanupWaits() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastCleanup != nil && strings.HasPrefix(r.lastCleanup.Error, cleanup.ErrTooMuch.Error())
}

// SetSchedule changes the intervals and wakes the scheduler.
func (r *Runner) SetSchedule(every, verifyEvery, cleanupEvery time.Duration) error {
	if every < time.Hour || verifyEvery < 24*time.Hour || cleanupEvery < 24*time.Hour {
		return errors.New("jobs: backups run at most hourly, restore tests and cleanups at most daily")
	}
	r.mu.Lock()
	r.file.Every, r.file.VerifyEvery, r.file.CleanupEvery = every, verifyEvery, cleanupEvery
	err := r.file.Save(r.cfg.DataDir)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case r.reconf <- struct{}{}:
	default:
	}
	return nil
}

// SetVerifyFor changes how long one restore test goes on reading.
func (r *Runner) SetVerifyFor(d time.Duration) error {
	if d < time.Minute || d > 24*time.Hour {
		return errors.New("jobs: a restore test reads for a minute at least and a day at most")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.file.VerifyFor = d
	return r.file.Save(r.cfg.DataDir)
}

// SetRetention changes the retention policy for the next run.
func (r *Runner) SetRetention(ret snapshot.Retention) error {
	if ret.Days < 1 || ret.Daily < 0 || ret.Weekly < 0 || ret.Monthly < 0 {
		return errors.New("jobs: retention keeps everything for at least a day; the daily, weekly and monthly counts are 0 or more")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.file.Retention = ret
	return r.file.Save(r.cfg.DataDir)
}

// SetExcludes replaces a set's own excludes, beside the defaults.
func (r *Runner) SetExcludes(set string, excludes []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.file.Find(set)
	if cur == nil {
		return errors.New("jobs: no such set")
	}
	cur.Excludes = excludes
	return r.file.Save(r.cfg.DataDir)
}

// SetLimits saves the bandwidth caps, in kilobytes per second, 0 for none,
// and applies them at once.
func (r *Runner) SetLimits(uploadKBps, downloadKBps int) error {
	if uploadKBps < 0 || downloadKBps < 0 {
		return errors.New("jobs: a bandwidth cap is 0 or a number of kilobytes per second")
	}
	r.mu.Lock()
	r.file.UploadKBps, r.file.DownloadKBps = uploadKBps, downloadKBps
	err := r.file.Save(r.cfg.DataDir)
	r.mu.Unlock()
	if err != nil {
		return err
	}
	if r.cfg.OnLimits != nil {
		r.cfg.OnLimits(uploadKBps, downloadKBps)
	}
	return nil
}

func fromRecord(v localdb.Verification) *restore.Verification {
	return &restore.Verification{At: v.At, Snapshot: v.Snapshot, Sampled: v.Sampled, Verified: v.Verified, Compared: v.Compared, Unchanged: v.Unchanged, Failed: v.Failed}
}

func toRecord(v *restore.Verification) localdb.Verification {
	return localdb.Verification{At: v.At, Snapshot: v.Snapshot, Sampled: v.Sampled, Verified: v.Verified, Compared: v.Compared, Unchanged: v.Unchanged, Failed: v.Failed}
}

// streak counts the weeks in a row with a passing restore test, counting
// back from the week of now. A week with no test yet, this one, does not
// break the streak; the first week without one before it does.
func streak(tests []localdb.Verification, now time.Time) int {
	passed := map[[2]int]bool{}
	for _, v := range tests {
		if v.Passed() {
			y, w := v.At.UTC().ISOWeek()
			passed[[2]int{y, w}] = true
		}
	}
	n := 0
	t := now.UTC()
	y, w := t.ISOWeek()
	if !passed[[2]int{y, w}] {
		t = t.AddDate(0, 0, -7) // this week has had no test yet
	}
	for {
		y, w := t.ISOWeek()
		if !passed[[2]int{y, w}] {
			return n
		}
		n++
		t = t.AddDate(0, 0, -7)
	}
}

// Status snapshots the runner.
func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := Status{Sets: append([]backup.Set{}, r.file.Sets...), Every: r.file.Every.String(), VerifyEvery: r.file.VerifyEvery.String(), VerifyFor: r.file.VerifyFor.String(),
		LastVerify: r.lastVerify, LastCleanup: r.lastCleanup, Cleaning: r.cleaning, Coverage: r.coverageLocked(),
		UploadKBps: r.file.UploadKBps, DownloadKBps: r.file.DownloadKBps, CleanupEvery: r.file.CleanupEvery.String(), Retention: r.file.Retention, Budget: r.budget}
	if vs, err := r.cfg.DB.Verifications(8); err == nil {
		st.Verifications = vs
	}
	st.VerifyStreak = r.VerifyStreak()
	if r.rebalance != nil {
		cp := *r.rebalance
		st.Rebalance = &cp
	}
	if r.restore != nil {
		cp := *r.restore
		st.Restore = &cp
	}
	for _, s := range r.file.Sets {
		rs := RunStatus{Set: s.Name}
		if cur := r.runs[s.Name]; cur != nil {
			rs = *cur
		}
		rs.Needs = backup.Needs(s)
		st.Runs = append(st.Runs, rs)
	}
	return st
}

// AddSet creates or replaces a set and saves the file.
func (r *Runner) AddSet(s backup.Set) error {
	if s.Name == "" || len(s.Folders) == 0 {
		return errors.New("jobs: a set needs a name and at least one folder")
	}
	// A set so named is a bucket's: its snapshots are no backup's, and a
	// backup's retention leaves them alone. One that was there before the
	// names were set aside may be changed, not made.
	if snapshot.IsBucketSet(s.Name) {
		r.mu.Lock()
		had := r.file.Find(s.Name) != nil
		r.mu.Unlock()
		if !had {
			return fmt.Errorf("jobs: a set's name cannot begin with %q: such names are for buckets", snapshot.BucketSetPrefix)
		}
	}
	for i, f := range s.Folders {
		abs, err := filepath.Abs(f)
		if err != nil {
			return err
		}
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			return fmt.Errorf("jobs: %s is not a directory", f)
		}
		// The service probes the folder as it will read it: a folder the
		// system guards is refused here with the setting to change.
		if err := backup.ProbeFolder(abs); err != nil {
			return fmt.Errorf("jobs: %w", err)
		}
		s.Folders[i] = abs
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur := r.file.Find(s.Name); cur != nil {
		*cur = s
	} else {
		r.file.Sets = append(r.file.Sets, s)
	}
	return r.file.Save(r.cfg.DataDir)
}

// RemoveSet deletes a set; its snapshots stay in the index.
func (r *Runner) RemoveSet(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, s := range r.file.Sets {
		if s.Name == name {
			r.file.Sets = append(r.file.Sets[:i], r.file.Sets[i+1:]...)
			return r.file.Save(r.cfg.DataDir)
		}
	}
	return errors.New("jobs: no such set")
}

// RunNow asks for a run of one set, or of every set with "".
func (r *Runner) RunNow(set string) {
	select {
	case r.kick <- set:
	default:
	}
}

// Run is the scheduler: a run of every set at each interval, the restore
// test and the cleanup when they are due (see dueEvery), and runs asked
// for in between.
func (r *Runner) Run(ctx context.Context) {
	r.mu.Lock()
	every := r.file.Every
	r.mu.Unlock()
	t := time.NewTicker(every)
	defer t.Stop()
	due := time.NewTicker(dueEvery)
	defer due.Stop()
	// A conversion runs while the manifest declares a transition: soon
	// after start, once the first backup run has had its say, again
	// shortly after a run that did not complete, and a few times a day
	// once one has.
	rb := time.NewTimer(rebalanceFirst)
	defer rb.Stop()
	// The first run shortly after start, so a new set is not a day away.
	first := time.NewTimer(2 * time.Minute)
	defer first.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			r.runAll(ctx, "")
		case <-t.C:
			r.runAll(ctx, "")
		case name := <-r.kick:
			switch name {
			case "verify":
				r.verify(ctx)
			case "cleanup":
				_, _ = r.RunCleanup(ctx, false, false)
			case "rebalance":
				_, _ = r.RunRebalance(ctx)
			default:
				r.runAll(ctx, name)
			}
		case <-due.C:
			if r.verifyDue() {
				r.verify(ctx)
			}
			if r.cleanupDue() {
				_, _ = r.RunCleanup(ctx, false, false)
			}
		case <-rb.C:
			var err error
			if r.transitionDeclared() {
				_, err = r.RunRebalance(ctx)
			}
			rb.Reset(rebalanceAfter(err))
		case <-r.reconf:
			r.mu.Lock()
			every = r.file.Every
			r.mu.Unlock()
			t.Reset(every)
		}
	}
}

// nextRun is when a job is due: its interval after the last one that
// completed, and not before the pause after an attempt since then. A job
// that never ran is due at once.
func nextRun(done, tried time.Time, every, pause time.Duration) time.Time {
	next := done.Add(every)
	if tried.After(done) {
		if retry := tried.Add(min(every, pause)); retry.After(next) {
			next = retry
		}
	}
	return next
}

// verifyDue says whether the restore test is due: its interval after the
// last one on record.
func (r *Runner) verifyDue() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	var done time.Time
	if r.lastVerify != nil {
		done = r.lastVerify.At
	}
	return !r.cfg.Now().Before(nextRun(done, r.verifyTried, r.file.VerifyEvery, retryAfter))
}

// cleanupDue says whether the cleanup is due: its interval after the last
// one that completed. A report with an error is an attempt, and one that
// ended for want of answers is tried again sooner.
func (r *Runner) cleanupDue() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	var done time.Time
	tried, pause := r.cleanupTried, retryAfter
	if rep := r.lastCleanup; rep != nil {
		if rep.Error == "" {
			done = rep.At
		} else {
			if rep.At.After(tried) {
				tried = rep.At
			}
			if rep.Unanswered {
				pause = retrySoon
			}
		}
	}
	return !r.cfg.Now().Before(nextRun(done, tried, r.file.CleanupEvery, pause))
}

// When a device looks for objects to convert while a transition is
// declared. The first look comes after the first backup run (two minutes
// after start), so a restart, which every release is, does not put the
// conversion off by hours. A run that did not complete, which is mostly
// servers out of reach, is tried again shortly: it resumes where it
// stopped, and what it stored already is found and not read again (see
// internal/rebalance). A run that completed
// left nothing to convert, and backups since the transition write the new
// encoding, so the look after it is rare: it reads every directory of
// every snapshot again from the servers.
const (
	rebalanceFirst = 10 * time.Minute
	rebalanceRetry = 15 * time.Minute
	rebalanceEvery = 6 * time.Hour
)

// rebalanceAfter is how long the loop waits after a look: shortly when the
// run did not complete, except when it was another run's turn (a member
// started one by hand, and that one reports for itself).
func rebalanceAfter(err error) time.Duration {
	if err != nil && !errors.Is(err, ErrRebalancing) {
		return rebalanceRetry
	}
	return rebalanceEvery
}

func (r *Runner) transitionDeclared() bool {
	if r.cfg.Manifest == nil {
		return false
	}
	m := r.cfg.Manifest()
	return m != nil && m.Network.EncodingTransition != nil
}

// ErrRebalancing says a conversion is already running.
var ErrRebalancing = errors.New("jobs: a conversion is already running")

// RunRebalance converts this device's snapshots to the manifest's
// encoding now, one run at a time, and keeps the status for the page.
func (r *Runner) RunRebalance(ctx context.Context) (*rebalance.Status, error) {
	g, ok := r.cfg.Engine.(rebalance.Grid)
	if !ok || r.cfg.Manifest == nil {
		return nil, errors.New("jobs: this engine cannot convert objects")
	}
	r.mu.Lock()
	if r.rebalance != nil && r.rebalance.Running {
		r.mu.Unlock()
		return nil, ErrRebalancing
	}
	r.rebalance = &rebalance.Status{Running: true}
	r.mu.Unlock()
	st, err := rebalance.Run(ctx, rebalance.Config{Grid: g, DB: r.cfg.DB, Member: r.cfg.Member, Device: r.cfg.Device, Manifest: r.cfg.Manifest, SpoolDir: r.cfg.SpoolDir,
		Head: r.cfg.Head, Now: r.cfg.Now, Log: r.log, Progress: func(s rebalance.Status) {
			r.mu.Lock()
			cp := s
			r.rebalance = &cp
			r.noteConversion(s, false, false)
			r.mu.Unlock()
		}})
	if st != nil {
		r.mu.Lock()
		cp := *st
		cp.Running = false
		r.rebalance = &cp
		r.endConversion(cp, err != nil)
		r.mu.Unlock()
	} else {
		r.mu.Lock()
		r.rebalance = &rebalance.Status{At: r.cfg.Now(), Err: err.Error()}
		r.mu.Unlock()
	}
	if err != nil {
		r.log.Warn("conversion did not complete", "err", err)
	}
	return st, err
}

// conversionSaid is what the heartbeat says of this device's conversion:
// the snapshots under the new encoding, of how many, and the encoding
// converted to, as "k-of-n".
type conversionSaid struct {
	done, of int
	to       string
	ok       bool
}

// noteConversion keeps what a conversion run found, for the heartbeat. A
// run starts its count of snapshots again from none, so one that is on
// its way or that stopped on an error does not unsay an earlier run that
// found everything converted to the same encoding: new backups are
// written under it, and nothing goes back. The caller holds mu.
func (r *Runner) noteConversion(st rebalance.Status, ended, failed bool) {
	switch {
	case ended && !failed && st.Nothing:
		// No change of encoding declared, or nothing of this device's to
		// convert: nothing to say.
		r.conv = conversionSaid{}
	case st.Snapshots == 0:
		// The run has not read its snapshots yet, or stopped before.
	case (!ended || failed) && r.conv.ok && r.conv.to == st.To && r.conv.done == r.conv.of:
	default:
		r.conv = conversionSaid{done: st.Done, of: st.Snapshots, to: st.To, ok: true}
	}
}

// conversionFile keeps what the last conversion run found across restarts.
// A run counts a snapshot only once it has walked all of it, which on a
// device of a hundred thousand files takes an hour, so the first run
// after a start would say "none converted" for that long, and the hub's
// page would call what is left under the old encoding still to convert
// after every update. With the last run's word kept, a run on its way
// does not unsay it (see noteConversion).
const conversionFile = "conversion.json"

// savedConversion is conversionFile's content.
type savedConversion struct {
	Done int    `json:"done"`
	Of   int    `json:"of"`
	To   string `json:"to"`
}

func loadConversion(dir string) conversionSaid {
	if dir == "" {
		return conversionSaid{}
	}
	b, err := os.ReadFile(filepath.Join(dir, conversionFile))
	if err != nil {
		return conversionSaid{}
	}
	var s savedConversion
	if json.Unmarshal(b, &s) != nil || s.Of <= 0 || s.Done < 0 || s.Done > s.Of || s.To == "" {
		return conversionSaid{}
	}
	return conversionSaid{done: s.Done, of: s.Of, to: s.To, ok: true}
}

func saveConversion(dir string, c conversionSaid) error {
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, conversionFile)
	if !c.ok {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(savedConversion{Done: c.done, Of: c.of, To: c.to})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// endConversion notes what a run that ended found, and keeps it across
// restarts. The caller holds mu.
func (r *Runner) endConversion(st rebalance.Status, failed bool) {
	before := r.conv
	r.noteConversion(st, true, failed)
	if r.conv == before {
		return
	}
	if err := saveConversion(r.cfg.DataDir, r.conv); err != nil {
		r.log.Warn("the conversion's progress was not saved", "err", err)
	}
}

// Conversion is how far this device's conversion is, for the heartbeat:
// the snapshots under the new encoding, of how many, and the encoding
// converted to, as "k-of-n". ok is false before a run has read its
// snapshots, and when the last run found nothing to convert.
func (r *Runner) Conversion() (done, of int, to string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conv.done, r.conv.of, r.conv.to, r.conv.ok
}

// ErrCleaning says a cleanup is already running.
var ErrCleaning = errors.New("jobs: a cleanup is already running")

// ErrHandingOver says a job was not started: the agent is handing over to
// an update, and has no network until the new version or this one is
// back, a minute or two.
var ErrHandingOver = errors.New("jobs: the agent is handing over to an update; try again in a few minutes")

// HandingOver tells the runner that a self-update's handover takes the
// process's network endpoint away (true), or that it is back after a
// probation that failed (false). While it is away no job starts, and a
// backup run, restore test or cleanup that fails meanwhile is set aside:
// not recorded and not told to a hub as a statement, since every server
// it asked failed for the handover's sake, not for the data's. The new
// version runs it again, or this one at its next time.
func (r *Runner) HandingOver(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.handovers++
	}
	r.handingOver = on
}

// handedOver says whether a handover is under way, or began since mark
// was taken from r.handovers. The caller holds the lock.
func (r *Runner) handedOver(mark uint64) bool {
	return r.handingOver || r.handovers != mark
}

// RunCleanup runs the owner's cleanup now, one at a time, and keeps the
// report for the page. It runs beside a backup, which the 7-day immunity
// on the servers and the probe before a root make safe.
func (r *Runner) RunCleanup(ctx context.Context, dryRun, force bool) (*cleanup.Report, error) {
	g, ok := r.cfg.Engine.(cleanup.Grid)
	if !ok {
		return nil, errors.New("jobs: this engine cannot list or delete objects")
	}
	r.mu.Lock()
	if r.cleaning {
		r.mu.Unlock()
		return nil, ErrCleaning
	}
	if r.handingOver {
		r.mu.Unlock()
		return nil, ErrHandingOver
	}
	r.cleaning = true
	if !dryRun {
		r.cleanupTried = r.cfg.Now()
	}
	last := r.lastCleanup.Baseline()
	mark := r.handovers
	r.mu.Unlock()
	rep, err := cleanup.Run(ctx, cleanup.Config{Grid: g, Member: r.cfg.Member, Revocations: r.cfg.Revocations, DryRun: dryRun, Force: force, LastReachable: last, Now: r.cfg.Now, Log: r.log})
	r.mu.Lock()
	r.cleaning = false
	if err != nil && r.handedOver(mark) {
		// Set aside: the last cleanup's report stands, and this one is due
		// again.
		if !dryRun {
			r.cleanupTried = time.Time{}
		}
		r.mu.Unlock()
		r.log.Info("cleanup set aside: the agent was handing over to an update; it runs again", "err", err)
		return rep, err
	}
	if rep != nil && !dryRun {
		r.lastCleanup = rep
		if serr := saveCleanup(r.cfg.DataDir, rep); serr != nil {
			r.log.Warn("last cleanup not saved", "err", serr)
		}
	}
	r.mu.Unlock()
	if err != nil {
		r.log.Warn("cleanup did not complete", "err", err)
	}
	return rep, err
}

func (r *Runner) runAll(ctx context.Context, only string) {
	r.mu.Lock()
	sets := append([]backup.Set{}, r.file.Sets...)
	retention := r.file.Retention
	r.mu.Unlock()
	for _, s := range sets {
		if only != "" && s.Name != only {
			continue
		}
		r.RunSet(ctx, s, retention)
	}
}

// longRun is how long a backup run goes before its first uploads may
// have been deleted under it: a day short of the immunity a server gives
// a fresh upload. Until the run publishes, no root references what it
// stored, and a cleanup on another device of the member takes it for
// garbage once the immunity has run.
const longRun = 6 * 24 * time.Hour

// RunSet runs one set now, one job at a time. After a run as long as
// longRun that published a snapshot, the cleanup runs at once: it brings
// back what the snapshot references and a server holds under a delete
// token, instead of a week later.
func (r *Runner) RunSet(ctx context.Context, s backup.Set, retention snapshot.Retention) *RunStatus {
	rs, ran := r.runSet(ctx, s, retention)
	if ran != nil && r.cfg.OnBackup != nil {
		r.cfg.OnBackup(*ran)
	}
	if ran != nil && ran.Result != nil && ran.At.Sub(ran.Started) >= longRun && ctx.Err() == nil {
		r.log.Info("the backup run was long enough for a cleanup elsewhere to delete what it stored first: cleaning up now", "set", s.Name, "took", ran.At.Sub(ran.Started).Round(time.Minute))
		_, _ = r.RunCleanup(ctx, false, false)
	}
	return rs
}

// ended notes how a run of a set ended and answers what a statement of
// it tells. The caller holds the lock.
func (r *Runner) ended(rs *RunStatus, started time.Time, res *backup.Result, err error) *Ran {
	now := r.cfg.Now()
	ran := &Ran{Started: started, At: now, Sets: len(r.file.Sets)}
	if err != nil || res == nil {
		ran.Failed = true
	} else {
		ran.Result, ran.Partial = res, res.Snapshot.Partial
		if !res.Snapshot.Started.IsZero() {
			ran.Started = res.Snapshot.Started
		}
	}
	if !ran.Failed && !ran.Partial {
		rs.DoneAt = now
	}
	// Every set was backed up since the oldest of their last good runs,
	// which is no time at all while one of them has none.
	for i, set := range r.file.Sets {
		done := time.Time{}
		if other := r.runs[set.Name]; other != nil {
			done = other.DoneAt
		}
		if done.IsZero() {
			ran.Oldest = time.Time{}
			break
		}
		if i == 0 || done.Before(ran.Oldest) {
			ran.Oldest = done
		}
	}
	// A clock that was set back leaves times after this one: nothing
	// began or was backed up later than now, as far as a statement goes.
	if ran.Started.After(now) {
		ran.Started = now
	}
	if ran.Oldest.After(now) {
		ran.Oldest = now
	}
	return ran
}

func (r *Runner) runSet(ctx context.Context, s backup.Set, retention snapshot.Retention) (*RunStatus, *Ran) {
	r.mu.Lock()
	if r.busy || r.handingOver {
		r.mu.Unlock()
		return nil, nil
	}
	r.busy = true
	rs := r.runs[s.Name]
	if rs == nil {
		rs = &RunStatus{Set: s.Name}
		r.runs[s.Name] = rs
	}
	rs.Running, rs.Progress = true, &backup.Progress{Phase: "starting"}
	started := r.cfg.Now()
	mark := r.handovers
	before := *rs // what stands if the run is set aside
	r.mu.Unlock()
	if b := r.checkBudget(ctx); b != nil && b.Exhausted {
		err := fmt.Errorf("backup: %w: %.1f of %d GB; prune snapshots or ask the operator for a larger allocation", ErrBudget, b.UsedGB, b.AllowedGB)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.busy = false
		rs.Running, rs.Progress, rs.LastAt, rs.LastErr = false, nil, r.cfg.Now(), err.Error()
		r.log.Warn("backup refused", "set", s.Name, "err", err)
		ran := r.ended(rs, started, nil, err)
		if serr := saveRuns(r.cfg.DataDir, r.runs); serr != nil {
			r.log.Warn("last run not saved", "err", serr)
		}
		return rs, ran
	}
	res, err := backup.Run(ctx, backup.Config{Engine: r.cfg.Engine, DB: r.cfg.DB, Member: r.cfg.Member, Device: r.cfg.Device, Set: s, Retention: retention,
		Head: r.cfg.Head, Log: r.log, Now: r.cfg.Now, Progress: func(p backup.Progress) {
			r.mu.Lock()
			cp := p
			rs.Progress = &cp
			r.mu.Unlock()
		}})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.busy = false
	if err != nil && r.handedOver(mark) {
		// The servers went away with the endpoint, not with the data: the
		// run is set aside, and the last one stands as it was.
		*rs = before
		rs.Running, rs.Progress = false, nil
		r.log.Info("backup run set aside: the agent was handing over to an update; it runs again", "set", s.Name, "err", err)
		return rs, nil
	}
	rs.Running, rs.Progress, rs.LastAt = false, nil, r.cfg.Now()
	rs.Last, rs.LastErr = res, ""
	if err != nil {
		rs.LastErr = err.Error()
		r.log.Warn("backup failed", "set", s.Name, "err", err)
	}
	ran := r.ended(rs, started, res, err)
	if err := saveRuns(r.cfg.DataDir, r.runs); err != nil {
		r.log.Warn("last run not saved", "err", err)
	}
	return rs, ran
}

// savedRun is one set's last run as runsFile keeps it.
type savedRun struct {
	Set     string         `json:"set"`
	LastAt  time.Time      `json:"last_at"`
	Last    *backup.Result `json:"last,omitempty"`
	LastErr string         `json:"last_error,omitempty"`
	DoneAt  time.Time      `json:"done_at,omitzero"`
}

func loadRuns(dir string) map[string]*RunStatus {
	runs := map[string]*RunStatus{}
	b, err := os.ReadFile(filepath.Join(dir, runsFile))
	if err != nil {
		return runs
	}
	var saved []savedRun
	if json.Unmarshal(b, &saved) != nil {
		return runs
	}
	for _, sr := range saved {
		if sr.Set != "" {
			rs := &RunStatus{Set: sr.Set, LastAt: sr.LastAt, Last: sr.Last, LastErr: sr.LastErr, DoneAt: sr.DoneAt}
			// A file from before the field: a last run that ended well is
			// the set's last good one.
			if rs.DoneAt.IsZero() && rs.Last != nil && rs.LastErr == "" && !rs.Last.Snapshot.Partial {
				rs.DoneAt = rs.LastAt
			}
			runs[sr.Set] = rs
		}
	}
	return runs
}

func saveRuns(dir string, runs map[string]*RunStatus) error {
	var saved []savedRun
	for _, rs := range runs {
		if !rs.LastAt.IsZero() {
			saved = append(saved, savedRun{Set: rs.Set, LastAt: rs.LastAt, Last: rs.Last, LastErr: rs.LastErr, DoneAt: rs.DoneAt})
		}
	}
	sort.Slice(saved, func(i, j int) bool { return saved[i].Set < saved[j].Set })
	b, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, runsFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, runsFile))
}

func loadCleanup(dir string) *cleanup.Report {
	b, err := os.ReadFile(filepath.Join(dir, cleanupFile))
	if err != nil {
		return nil
	}
	var rep cleanup.Report
	if json.Unmarshal(b, &rep) != nil || rep.At.IsZero() {
		return nil
	}
	return &rep
}

func saveCleanup(dir string, rep *cleanup.Report) error {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, cleanupFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, cleanupFile))
}

// verify is the unattended restore test on this device's latest snapshot.
// hasBuckets says whether an index names a bucket.
func hasBuckets(x *snapshot.Index) bool {
	for i := range x.Snapshots {
		if s := &x.Snapshots[i]; snapshot.IsBucketSet(s.Set) && !snapshot.IsHiddenSet(s.Set) && len(s.Folders) > 0 {
			return true
		}
	}
	return false
}

func (r *Runner) verify(ctx context.Context) {
	r.mu.Lock()
	if r.handingOver {
		r.mu.Unlock()
		return
	}
	r.verifyTried = r.cfg.Now()
	mark := r.handovers
	r.mu.Unlock()
	recorded := false
	l, err := restore.List(ctx, r.cfg.Engine, r.cfg.Member)
	if err != nil {
		r.mu.Lock()
		aside := r.handedOver(mark)
		if aside {
			r.verifyTried = time.Time{} // due again: the roots went with the endpoint
		}
		r.mu.Unlock()
		if aside {
			r.log.Info("restore test set aside: the agent was handing over to an update; it runs again", "err", err)
			return
		}
		r.log.Warn("restore test: roots", "err", err)
		return
	}
	for _, d := range l.Devices {
		if d.Device != r.cfg.Device || d.Index == nil || d.Index.Latest() == nil {
			continue
		}
		r.mu.Lock()
		names := map[string]bool{}
		for _, s := range r.file.Sets {
			names[s.Name] = true
		}
		every, lasting := r.file.VerifyEvery, r.file.VerifyFor
		r.mu.Unlock()
		// The newest snapshot of every set the device has, as the servers
		// hold the index.
		var snaps []*snapshot.Snapshot
		for i := len(d.Index.Snapshots) - 1; i >= 0; i-- {
			if s := &d.Index.Snapshots[i]; names[s.Set] {
				snaps = append(snaps, s)
				delete(names, s.Set)
			}
		}
		// The test walks: the files no test read back for longest, from
		// every set, for its time or until it has done its part of a walk
		// through everything in walkWithin.
		var v *restore.Verification
		told := Tested{}
		bucketsOnly := false
		err := restore.ErrNothingToWalk
		if len(snaps) > 0 {
			v, err = restore.Walk(ctx, r.cfg.Engine, r.cfg.DB, snaps, restore.WalkOptions{Min: verifyFiles, For: lasting,
				Share: float64(every) / float64(walkWithin), Now: r.cfg.Now, Room: r.cfg.Room})
		}
		if errors.Is(err, restore.ErrNothingToWalk) {
			// The device's records name no file: a sample of the newest
			// snapshot a backup run made, as before the test walked. A
			// device that has only buckets has none, and nothing to test
			// this way.
			snap := d.Index.LatestBackup()
			switch {
			case snap != nil:
				v, err = restore.Verify(ctx, r.cfg.Engine, snap, verifyFiles, r.cfg.Now())
				told.Files, told.Bytes = snap.Files, snap.Bytes
				r.mu.Lock()
				if r.file.Find(snap.Set) == nil && v != nil {
					v.Tested = 0 // the snapshot's set was removed since: none of the sets the device has
				}
				r.mu.Unlock()
			case r.cfg.Buckets != nil && hasBuckets(d.Index):
				// Buckets and no backup: the test is the buckets' pass.
				v, err, bucketsOnly = &restore.Verification{At: r.cfg.Now()}, nil, true
			default:
				continue
			}
		} else if v != nil {
			told.Walk = r.coverage(snaps)
			// A walk did not begin after the test that tells of it. A
			// test notes what it reads back at the moment it began, so
			// the walk it begins has that moment; the count says a later
			// one when the test read nothing back, which makes the walk
			// begin as the count is made, or when the clock was set
			// back since the files were read.
			if at := v.At.UTC().Truncate(time.Second); told.Walk.Since.After(at) {
				told.Walk.Since = at
			}
			told.Files, told.Bytes = told.Walk.Files, told.Walk.Bytes
		}
		if v != nil && r.cfg.Buckets != nil && hasBuckets(d.Index) {
			// A bucket has no records of a scan to walk by. Its pass reads
			// on from where the last test stopped, each object whole, on a
			// quarter of the test's time.
			read, ok, size, failed := r.cfg.Buckets(ctx, lasting/4)
			v.Sampled += read
			v.Verified += ok
			v.Bytes += size
			v.Failed = append(v.Failed, failed...)
			if bucketsOnly && read == 0 && len(failed) == 0 {
				continue // buckets with no object in them: nothing was tested
			}
		}
		r.mu.Lock()
		if (err != nil || (v != nil && len(v.Failed) > 0)) && r.handedOver(mark) {
			// What did not come back did not for the handover's sake: the
			// test is set aside and due again. The files it did read back
			// stay noted for the walk.
			r.verifyTried = time.Time{}
			r.mu.Unlock()
			r.log.Info("restore test set aside: the agent was handing over to an update; it runs again", "err", err)
			return
		}
		r.mu.Unlock()
		if err != nil {
			r.log.Warn("restore test failed to run", "err", err)
		}
		r.mu.Lock()
		r.lastVerify = v
		r.covered = time.Time{} // the status counts the coverage again
		told.Sets = len(r.file.Sets)
		r.mu.Unlock()
		recorded = true
		if v != nil {
			if err := r.cfg.DB.RememberVerification(toRecord(v)); err != nil {
				r.log.Warn("restore test not recorded", "err", err)
			}
			if r.cfg.OnVerification != nil {
				told.V, told.SetsTested = v, v.Tested
				r.cfg.OnVerification(told)
			}
			r.log.Info("restore test", "sampled", v.Sampled, "verified", v.Verified, "compared", v.Compared, "failed", len(v.Failed), "bytes", v.Bytes, "sets", v.Tested, "weeks_in_a_row", r.VerifyStreak())
			if v.UnderToken > 0 {
				r.log.Warn("restore test: objects of the files read back were under a delete token", "objects", v.UnderToken, "brought_back", v.BroughtBack)
			}
		}
	}
	// No test was recorded, as when the device's own index did not read:
	// when a handover began meanwhile, that was why, and it is due again.
	r.mu.Lock()
	aside := !recorded && r.handedOver(mark)
	if aside {
		r.verifyTried = time.Time{}
	}
	r.mu.Unlock()
	if aside {
		r.log.Info("restore test set aside: the agent was handing over to an update; it runs again")
	}
}

// coverage counts how far the walk is through the files of some
// snapshots, as the device's records have them.
func (r *Runner) coverage(snaps []*snapshot.Snapshot) *Coverage {
	now := r.cfg.Now()
	since := now.Add(-walkWithin)
	c := &Coverage{Days: int(walkWithin / (24 * time.Hour))}
	var first time.Time
	for _, s := range snaps {
		got, err := r.cfg.DB.RestoreCoverage(s.Folders, s.Started, since)
		if err != nil {
			r.log.Warn("restore test: coverage not counted", "err", err)
			continue
		}
		c.Files, c.Bytes, c.DoneFiles, c.DoneBytes = c.Files+got.Files, c.Bytes+got.Bytes, c.DoneFiles+got.DoneFiles, c.DoneBytes+got.DoneBytes
		if !got.First.IsZero() && (first.IsZero() || got.First.Before(first)) {
			first = got.First
		}
	}
	// The walk began with the earliest read-back the records still have,
	// or Days ago when that is longer ago; with nothing read back, now.
	switch {
	case first.IsZero():
		c.Since = now
	case first.After(since):
		c.Since = first
	default:
		c.Since = since
	}
	c.Since = c.Since.UTC().Truncate(time.Second)
	return c
}

// coverageLocked is the coverage for the status: of the last run of each
// set, as this device recorded it, counted at most once a minute. The
// caller holds the lock.
func (r *Runner) coverageLocked() *Coverage {
	now := r.cfg.Now()
	if r.cover != nil && !r.covered.IsZero() && now.Sub(r.covered) >= 0 && now.Sub(r.covered) < time.Minute {
		return r.cover
	}
	var snaps []*snapshot.Snapshot
	for _, set := range r.file.Sets {
		if rs := r.runs[set.Name]; rs != nil && rs.Last != nil {
			snap := rs.Last.Snapshot
			snaps = append(snaps, &snap)
		}
	}
	if len(snaps) == 0 {
		return nil
	}
	r.cover, r.covered = r.coverage(snaps), now
	return r.cover
}

// VerifyStreak is the weeks in a row with a passing restore test, for the
// census and the page.
func (r *Runner) VerifyStreak() int {
	vs, err := r.cfg.DB.Verifications(60)
	if err != nil {
		return 0
	}
	return streak(vs, r.cfg.Now())
}

// Verify runs the restore test now.
func (r *Runner) Verify(ctx context.Context) *restore.Verification {
	r.verify(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastVerify
}

// StartRestore runs a restore in the background; one at a time.
func (r *Runner) StartRestore(device identity.Key, snapID string, path string, target string, overwrite bool) error {
	r.mu.Lock()
	if r.restore != nil && r.restore.Running {
		r.mu.Unlock()
		return errors.New("jobs: a restore is already running")
	}
	st := &RestoreStatus{Running: true, Device: device.String(), Snap: snapID, Path: path, Target: target, At: r.cfg.Now()}
	r.restore = st
	r.mu.Unlock()
	go func() {
		ctx := context.Background()
		rep, err := r.doRestore(ctx, device, snapID, path, target, overwrite)
		r.mu.Lock()
		defer r.mu.Unlock()
		st.Running, st.Report = false, rep
		if err != nil {
			st.Err = err.Error()
		}
	}()
	return nil
}

func (r *Runner) doRestore(ctx context.Context, device identity.Key, snapID string, path string, target string, overwrite bool) (*restore.Report, error) {
	snap, err := r.snapshot(ctx, device, snapID)
	if err != nil {
		return nil, err
	}
	elems, err := restore.Resolve(ctx, r.cfg.Engine, snap, path)
	if err != nil {
		return nil, err
	}
	return restore.Restore(ctx, r.cfg.Engine, snap, elems, target, restore.Options{Overwrite: overwrite, Log: r.log})
}

// snapshot finds a device's snapshot by id, among all the index names.
func (r *Runner) snapshot(ctx context.Context, device identity.Key, snapID string) (*snapshot.Snapshot, error) {
	l, err := restore.List(ctx, r.cfg.Engine, r.cfg.Member)
	if err != nil {
		return nil, err
	}
	for _, d := range l.Devices {
		if d.Device != device || d.Index == nil {
			continue
		}
		snap := d.Index.Find(snapID)
		if snap == nil {
			return nil, errors.New("jobs: no such snapshot")
		}
		return snap, nil
	}
	return nil, errors.New("jobs: no such device")
}

// LastBackup is the newest completed backup and whether it was partial,
// for the census.
func (r *Runner) LastBackup() (time.Time, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var at time.Time
	partial := false
	for _, rs := range r.runs {
		if rs.Last != nil && rs.LastErr == "" && rs.LastAt.After(at) {
			at, partial = rs.LastAt, rs.Last.Snapshot.Partial
		}
	}
	return at, partial
}

// LastVerify is the last restore test, for the census.
func (r *Runner) LastVerify() *restore.Verification {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastVerify
}

// List is what the member can restore from, as a person is shown it: a
// bucket is a set like any other, and a set the interface keeps for
// itself (the uploads in parts that are still open) is left out.
func (r *Runner) List(ctx context.Context) (*restore.Listing, error) {
	l, err := restore.List(ctx, r.cfg.Engine, r.cfg.Member)
	if err != nil {
		return nil, err
	}
	for i := range l.Devices {
		x := l.Devices[i].Index
		if x == nil {
			continue
		}
		shown := x.Snapshots[:0:0]
		for _, s := range x.Snapshots {
			if !snapshot.IsHiddenSet(s.Set) {
				shown = append(shown, s)
			}
		}
		x.Snapshots = shown
	}
	return l, nil
}

// Browse walks a snapshot of a device down a path string.
func (r *Runner) Browse(ctx context.Context, device identity.Key, snapID string, path string) (*snapshot.Entry, *snapshot.Directory, error) {
	snap, err := r.snapshot(ctx, device, snapID)
	if err != nil {
		return nil, nil, err
	}
	elems, err := restore.Resolve(ctx, r.cfg.Engine, snap, path)
	if err != nil {
		return nil, nil, err
	}
	return restore.Browse(ctx, r.cfg.Engine, snap, elems)
}
