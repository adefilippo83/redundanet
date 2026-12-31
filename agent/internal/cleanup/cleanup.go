// Package cleanup is the owner's cleanup job of RFC 0001's "Deletion":
// it computes the reachable set over every root of the member, lists
// what the grid holds for the member, and sends a delete token for each
// object nothing references. It runs against the grid, never against the
// local cache, so a lost local database cannot cause a wrong deletion;
// it refuses to run without the root quorum, and refuses when a root or
// a directory could not be read, since a partial reachable set would
// delete live data. The servers add the rest of the invariant: the 7-day
// immunity on their own clocks, and the 30-day tombstone window.
//
// A root references what its index names and what its note names: the
// note carries the changes a device's buckets wait with (RFC 0003), and
// until they are folded into a snapshot nothing else names their objects.
// A note that is not read is a root that is not read: nothing is deleted.
package cleanup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/flight"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// Grid is what the job needs of the engine: reads for the walk, the
// listing, the token delivery by storage index, and taking a tombstone
// away from an object the roots still reference.
type Grid interface {
	engine.Engine
	engine.Undeleter
	ListObjects(ctx context.Context) (*engine.Listing, error)
	DeleteByIndex(ctx context.Context, si object.StorageIndex, dhash object.Hash) (*engine.DeleteResult, error)
}

// Config wires one run.
type Config struct {
	Grid   Grid
	Member identity.Key
	// Revocations lists the member's revocations; a root of a device
	// revoked longer ago than the tombstone window no longer keeps its
	// objects alive. That is a device every certificate of which was
	// revoked, serial 0: one the member no longer has. A revocation that
	// names a serial ends one certificate of a device that goes on with
	// another, a storage node that gave up its member's key (RFC 0006,
	// step 4), and what that node backed up is counted as before.
	Revocations func() []*identity.SignedRevocation
	DryRun      bool // compute and count, send nothing
	// Force lifts the bound on how much one run may delete.
	Force bool
	// LastReachable is how many objects the reachable set had at the last
	// run that completed on this device, 0 when none is known. A run that
	// would delete more than the bound goes on when the set is still what
	// it was.
	LastReachable int
	Parallel      int // listings read at once, and tokens in flight at once; default flight.AtOnce
	Now           func() time.Time
	Log           *slog.Logger
}

// Windows the job applies on its side.
const (
	tombstoneWindow = 30 * 24 * time.Hour
	immunity        = 7 * 24 * time.Hour
	// maxGarbageShare is how much of what the grid holds one run may
	// delete without --force: a guard against a wrong reachable set, on
	// top of the two-phase deletion. A conversion leaves more than that
	// behind, every object once more under the old encoding, with a
	// reachable set as large as before: the guard is not for that, so a
	// set no smaller than intactShare of the last completed run's lets
	// the run go on.
	maxGarbageShare = 0.5
	minGarbageGuard = 100
	intactShare     = 0.9
)

// Report is what a run found and did.
type Report struct {
	At            time.Time `json:"at"`
	DryRun        bool      `json:"dry_run,omitempty"`
	Servers       int       `json:"servers"`
	RootsAnswered int       `json:"roots_answered"` // servers that answered the roots query
	Roots         int       `json:"roots"`          // device roots walked
	RootsSkipped  int       `json:"roots_skipped"`  // revoked past the window
	Reachable     int       `json:"reachable"`      // distinct objects some root references
	Listed        int       `json:"listed"`         // distinct objects the servers hold for the member
	ListAnswered  int       `json:"list_answered"`  // servers that answered the listing
	Garbage       int       `json:"garbage"`        // listed, unreferenced, not yet tombstoned
	Tombstoned    int       `json:"tombstoned"`     // tokens the servers accepted this run
	Recent        int       `json:"recent"`         // refused for a recent touch; next run
	Incomplete    int       `json:"incomplete"`     // not every holder answered; next run
	Failed        int       `json:"failed"`         // other errors
	// UnderToken counts the objects the roots reference that a server
	// holds under a delete token all the same: a cleanup that ran while
	// they were not referenced yet, on another device, sent it. BroughtBack
	// is how many of them every such server gave back this run; the
	// others are tried again at the next. Missing counts the objects the
	// roots reference that no server holds, when every server answered:
	// lost, which no cleanup can mend.
	UnderToken  int `json:"under_token,omitempty"`
	BroughtBack int `json:"brought_back,omitempty"`
	Missing     int `json:"missing,omitempty"`
	// LastReachable is Reachable of the last run that completed, this
	// one included: a run that did not complete carries it on.
	LastReachable int    `json:"last_reachable,omitempty"`
	Error         string `json:"error,omitempty"`
	// Unanswered says the run ended for want of answers, not for what an
	// answer said: too few servers answered the roots query or the
	// listing, or a read failed while a server that was asked kept
	// silent. That is a device that is asleep or off the network more
	// often than anything else, so the run is due again sooner.
	Unanswered bool `json:"unanswered,omitempty"`
}

// Baseline is the reachable set's size at the last run that completed, as
// the next run's Config.LastReachable: what the report carries, or its
// own count when it completed and was written before reports carried one.
func (r *Report) Baseline() int {
	switch {
	case r == nil:
		return 0
	case r.LastReachable > 0:
		return r.LastReachable
	case r.Error == "" && !r.DryRun:
		return r.Reachable
	}
	return 0
}

// Errors a caller tells apart.
var (
	ErrQuorum     = errors.New("cleanup: too few servers answered the roots query to be sure every confirmed root was seen")
	ErrUnreadable = errors.New("cleanup: a root or an object of the reachable set could not be read; nothing deleted")
	ErrTooMuch    = errors.New("cleanup: refusing to delete that large a share of what the grid holds; run with --force if that is right")
	ErrNoListing  = errors.New("cleanup: no server listed the member's objects")
)

// Run performs one cleanup.
func Run(ctx context.Context, cfg Config) (*Report, error) {
	if cfg.Grid == nil || cfg.Member.IsZero() {
		return nil, errors.New("cleanup: a grid and a member are required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Parallel <= 0 {
		cfg.Parallel = flight.AtOnce
	}
	lg := cfg.Log.With("component", "cleanup")
	rep := &Report{At: cfg.Now(), DryRun: cfg.DryRun, LastReachable: cfg.LastReachable}
	fail := func(err error) (*Report, error) {
		rep.Error = err.Error()
		rep.Unanswered = errors.Is(err, engine.ErrUnreachable) || errors.Is(err, ErrQuorum) || errors.Is(err, ErrNoListing)
		return rep, err
	}

	// The roots, under quorum: any S-W+1 answers include every confirmed
	// root, with W a majority of S.
	roots, err := cfg.Grid.GetRoots(ctx, cfg.Member)
	if err != nil {
		return fail(err)
	}
	rep.Servers, rep.RootsAnswered = roots.Servers, roots.Answered
	w := roots.Servers/2 + 1
	if roots.Servers == 0 || roots.Answered < roots.Servers-w+1 {
		return fail(fmt.Errorf("%w: %d of %d", ErrQuorum, roots.Answered, roots.Servers))
	}
	// And this device's own root is not older than the one it confirmed:
	// what only a newer root references would be taken for garbage.
	if err := roots.Trusted(); err != nil {
		return fail(fmt.Errorf("%w: %v", ErrQuorum, err))
	}
	revokedAt := map[identity.Key]time.Time{}
	if cfg.Revocations != nil {
		for _, r := range cfg.Revocations() {
			if r.Revocation.Member == cfg.Member && r.Revocation.Serial == 0 {
				revokedAt[r.Revocation.Device] = r.Revocation.RevokedAt
			}
		}
	}
	// The reachable set: every object any root references, through the
	// index, the snapshots, the directories, the files and their chunks,
	// and through the root's note.
	reachable := map[object.StorageIndex]bool{}
	listings := &walker{g: cfg.Grid, room: flight.NewRoom(cfg.Parallel, listingBytes), reachable: reachable, walked: map[object.StorageIndex]bool{}}
	noted := 0
	add := func(capStr string) error {
		rc, err := object.ParseReadCap(capStr)
		if err != nil {
			return err
		}
		reachable[rc.Key.StorageIndex()] = true
		return nil
	}
	// read is what one root names. A root, a note or a listing that does
	// not read stops the cleanup, and nothing is deleted: what it names is
	// not known. The run still goes on to the other roots, because what
	// those name and a server holds under a delete token is brought back
	// below, whatever became of this one. What was counted for a root
	// before it stopped reading stays counted: it is named.
	read := func(v engine.RootView) error {
		if v.Root == nil {
			return fmt.Errorf("%w: the root of device %s does not open with this member's key", ErrUnreadable, v.Device.Short())
		}
		rep.Roots++
		// What the note names, whichever device of the member wrote the
		// root: the objects of changes that wait for a fold, and listings
		// that are walked as a snapshot's top is.
		objects, named, err := tail.Names(v.Root.Note)
		if err != nil {
			return fmt.Errorf("%w: the note in the root of device %s: %v", ErrUnreadable, v.Device.Short(), err)
		}
		before := len(reachable)
		err = func() error {
			for _, c := range objects {
				if err := add(c); err != nil {
					return fmt.Errorf("%w: the note in the root of device %s: %v", ErrUnreadable, v.Device.Short(), err)
				}
			}
			for _, c := range named {
				if err := listings.walk(ctx, c); err != nil {
					return fmt.Errorf("%w: a listing the note in the root of device %s names: %w", ErrUnreadable, v.Device.Short(), err)
				}
			}
			return nil
		}()
		noted += len(reachable) - before
		if err != nil || v.Root.IndexCap == "" {
			return err
		}
		if err := add(v.Root.IndexCap); err != nil {
			return fmt.Errorf("%w: %v", ErrUnreadable, err)
		}
		x, err := fetchIndex(ctx, cfg.Grid, v.Root.IndexCap)
		if err != nil {
			return fmt.Errorf("%w: index of device %s: %w", ErrUnreadable, v.Device.Short(), err)
		}
		for _, snap := range x.Snapshots {
			if err := listings.walk(ctx, snap.Top); err != nil {
				return fmt.Errorf("%w: snapshot %s of device %s: %w", ErrUnreadable, snap.ID, v.Device.Short(), err)
			}
		}
		return nil
	}
	// stopped is the first thing that did not read.
	var stopped error
	for _, v := range roots.Views {
		if at, ok := revokedAt[v.Device]; ok && cfg.Now().Sub(at) > tombstoneWindow {
			rep.RootsSkipped++
			continue
		}
		if err := read(v); err != nil && stopped == nil {
			stopped = err
		}
	}
	rep.Reachable = len(reachable)
	if noted > 0 {
		lg.Info("the roots' notes name objects", "objects", noted)
	}

	// What the grid holds, minus what is reachable or already tombstoned.
	listing, err := cfg.Grid.ListObjects(ctx)
	if err != nil {
		if stopped != nil {
			return fail(stopped)
		}
		return fail(err)
	}
	rep.Listed, rep.ListAnswered = len(listing.Objects), listing.Answered
	if listing.Answered == 0 {
		if stopped != nil {
			return fail(stopped)
		}
		return fail(ErrNoListing)
	}
	// What the roots reference and a server holds under a delete token
	// all the same is brought back first, whatever comes of the rest. A
	// cleanup on another device sent the token while nothing referenced
	// it yet, as nothing references the objects of a backup run until it
	// publishes; within the window the token is the owner's to take back.
	everyServer := listing.Answered == listing.Servers
	var back []*engine.ListedObject
	for si := range reachable {
		o, held := listing.Objects[si]
		switch {
		case !held:
			if everyServer {
				rep.Missing++
			}
		case len(o.TombstonedOn) > 0:
			back = append(back, o)
		}
	}
	rep.UnderToken = len(back)
	if len(back) > 0 && !cfg.DryRun {
		rep.BroughtBack = bringBack(ctx, cfg, back, lg)
	}
	if rep.UnderToken > 0 {
		lg.Warn("objects the snapshots reference were under a delete token", "objects", rep.UnderToken, "brought_back", rep.BroughtBack, "dry_run", cfg.DryRun)
	}
	if rep.Missing > 0 {
		lg.Warn("objects the snapshots reference are held by no storage server", "objects", rep.Missing)
	}
	// Something did not read: what it names is not known, so nothing is
	// taken for garbage. What the other roots name was brought back above:
	// a root that does not read must not keep a delete token on an object
	// another root names until the token's window has run.
	if stopped != nil {
		return fail(stopped)
	}

	var garbage []*engine.ListedObject
	for si, o := range listing.Objects {
		if reachable[si] || o.Tombstoned {
			continue
		}
		garbage = append(garbage, o)
	}
	sort.Slice(garbage, func(i, j int) bool { return bytes.Compare(garbage[i].StorageIndex[:], garbage[j].StorageIndex[:]) < 0 })
	rep.Garbage = len(garbage)
	if !cfg.Force && len(garbage) > minGarbageGuard && float64(len(garbage)) > maxGarbageShare*float64(len(listing.Objects)) {
		if cfg.LastReachable <= 0 {
			return fail(fmt.Errorf("%w: %d of %d objects", ErrTooMuch, len(garbage), len(listing.Objects)))
		}
		if float64(rep.Reachable) < intactShare*float64(cfg.LastReachable) {
			return fail(fmt.Errorf("%w: %d of %d objects, and the reachable set went from %d objects to %d since the last cleanup that completed", ErrTooMuch, len(garbage), len(listing.Objects), cfg.LastReachable, rep.Reachable))
		}
		lg.Info("more than half of what the grid holds is unreferenced and the reachable set is what it was: going on", "garbage", len(garbage), "listed", len(listing.Objects), "reachable", rep.Reachable, "last_reachable", cfg.LastReachable)
	}
	if cfg.DryRun || len(garbage) == 0 {
		lg.Info("cleanup", "dry_run", cfg.DryRun, "reachable", rep.Reachable, "listed", rep.Listed, "garbage", rep.Garbage)
		if !cfg.DryRun {
			rep.LastReachable = rep.Reachable
		}
		return rep, nil
	}

	// Tokens, a few at a time.
	var mu sync.Mutex
	sem := make(chan struct{}, cfg.Parallel)
	var wg sync.WaitGroup
	for _, o := range garbage {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(o *engine.ListedObject) {
			defer wg.Done()
			defer func() { <-sem }()
			_, err := cfg.Grid.DeleteByIndex(ctx, o.StorageIndex, o.DescriptorHash)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				rep.Tombstoned++
			case errors.Is(err, engine.ErrRecentlyTouched):
				rep.Recent++
			case errors.Is(err, engine.ErrIncomplete):
				rep.Incomplete++
			default:
				rep.Failed++
				lg.Info("delete token not delivered", "si", o.StorageIndex.String()[:8], "err", err)
			}
		}(o)
	}
	wg.Wait()
	lg.Info("cleanup", "reachable", rep.Reachable, "listed", rep.Listed, "garbage", rep.Garbage, "tombstoned", rep.Tombstoned, "recent", rep.Recent, "incomplete", rep.Incomplete, "failed", rep.Failed)
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	rep.LastReachable = rep.Reachable
	return rep, nil
}

// bringBack asks the servers that hold the objects under a delete token
// to take it away, a few objects at a time, and says how many came back.
// One that did not is tried again by the next run, which finds it as this
// one did.
func bringBack(ctx context.Context, cfg Config, objs []*engine.ListedObject, lg *slog.Logger) int {
	var mu sync.Mutex
	sem := make(chan struct{}, cfg.Parallel)
	var wg sync.WaitGroup
	back := 0
	for _, o := range objs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(o *engine.ListedObject) {
			defer wg.Done()
			defer func() { <-sem }()
			res, err := cfg.Grid.UndeleteByIndex(ctx, o.StorageIndex, o.TombstonedOn)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && res.Cleared > 0:
				back++
			case err != nil:
				lg.Info("not brought back yet", "si", o.StorageIndex.String()[:8], "err", err)
			}
		}(o)
	}
	wg.Wait()
	return back
}

// readPauses is how long a read that failed for want of an answer waits
// before each further try. Most such failures are a laptop that slept or
// changed network: the connections to the servers come back within a
// minute, and a walk that ended at the first of them was the whole
// cleanup lost, since nothing is deleted on a reachable set that is not
// whole. A read that failed for what the servers said, an object none of
// them holds, is not tried again: waiting does not bring it back.
var readPauses = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// read reads an object of the reachable set into memory.
func read(ctx context.Context, g Grid, rc object.ReadCap) ([]byte, error) {
	for try := 0; ; try++ {
		var buf bytes.Buffer
		err := g.Get(ctx, rc, &buf, nil)
		if err == nil {
			return buf.Bytes(), nil
		}
		if ctx.Err() != nil || try >= len(readPauses) || !errors.Is(err, engine.ErrUnreachable) {
			return nil, err
		}
		t := time.NewTimer(readPauses[try])
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

func fetchIndex(ctx context.Context, g Grid, capStr string) (*snapshot.Index, error) {
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return nil, err
	}
	b, err := read(ctx, g, rc)
	if err != nil {
		return nil, err
	}
	return snapshot.DecodeIndex(b)
}

// listingBytes is how many bytes of listings a walk reads at the same
// time: what a backup has in flight.
var listingBytes = flight.Bytes

// walker reads the listings of the reachable set. A snapshot of a large
// folder is thousands of listings, and one after the other each was a
// few exchanges with the servers: they are read several at once, as many
// as the cleanup does anything at once and no more than listingBytes of
// them together, so a listing larger than that is read alone.
type walker struct {
	g    Grid
	room *flight.Room
	// Under mu while a walk goes on; the cleanup's own between walks.
	mu        sync.Mutex
	reachable map[object.StorageIndex]bool
	walked    map[object.StorageIndex]bool
}

// walk adds a directory object and everything below it. A directory
// already walked is not read again: unchanged folders share their
// objects across snapshots, which is what keeps the walk small. What was
// walked is kept apart from what was reached: an object reached as a
// file's bytes, or as one a note names, is still read when a listing
// names it as a folder. It returns when everything below is read, or
// with the first listing that did not read, after which no other is
// begun: a reachable set that is not whole is one nothing is deleted on.
func (w *walker) walk(ctx context.Context, capStr string) error {
	size := func(capStr string) int64 {
		rc, err := object.ParseReadCap(capStr)
		if err != nil {
			return 0 // said when the listing is come to
		}
		return int64(rc.Size)
	}
	return flight.Run(ctx, w.room, size, []string{capStr}, w.listing)
}

// listing reads one directory object, adds what it names and pushes the
// directories in it.
func (w *walker) listing(ctx context.Context, capStr string, push func(...string)) error {
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		return err
	}
	si := rc.Key.StorageIndex()
	w.mu.Lock()
	seen := w.walked[si]
	w.walked[si], w.reachable[si] = true, true
	w.mu.Unlock()
	if seen {
		return nil
	}
	b, err := read(ctx, w.g, rc)
	if err != nil {
		return err
	}
	d, err := snapshot.DecodeDirectory(b)
	if err != nil {
		return err
	}
	var below []string
	var named []object.StorageIndex
	for _, en := range d.Entries {
		switch en.Kind {
		case snapshot.KindDir, snapshot.KindPage:
			// A page of a folder kept in pages is a listing too, read
			// and walked as a folder's is.
			below = append(below, en.Cap)
		case snapshot.KindFile:
			if en.Cap != "" {
				c, err := object.ParseReadCap(en.Cap)
				if err != nil {
					return err
				}
				named = append(named, c.Key.StorageIndex())
			}
			for _, ch := range en.Chunks {
				c, err := object.ParseReadCap(ch)
				if err != nil {
					return err
				}
				named = append(named, c.Key.StorageIndex())
			}
		}
	}
	w.mu.Lock()
	for _, si := range named {
		w.reachable[si] = true
	}
	w.mu.Unlock()
	push(below...)
	return nil
}

var _ Grid = (*engine.Native)(nil)
var _ Grid = (*engine.Fake)(nil)
