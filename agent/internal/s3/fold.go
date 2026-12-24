package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A fold writes the listings of what changed and lists a new snapshot of
// each changed bucket in the device's index, which takes the changes it
// wrote out of the tail. It runs beside the changes that go on:
//
//   - under the lock it copies the listings that differ from the ones
//     stored and notes how many changes the copy holds (the plan);
//   - without the lock it stores them, the lowest folders first;
//   - the head then stores the index and writes the root, and only for
//     that one write of the root do the changes wait.
//
// A folder that changed again since the plan keeps its mark and is
// written by the next fold.

// dirPlan is one listing to write: the folder's children as they were
// when the plan was made.
type dirPlan struct {
	n       *node
	ver     uint64
	entries []snapshot.Entry
	kids    map[int]*dirPlan // by position in entries
	cap     string
	// made is what the folder was stored as when the plan was made, and
	// now what the fold stored it as (node.made).
	made, now map[[32]byte]string
}

type bucketPlan struct {
	b    *bucket
	name string
	ver  uint64
	root *dirPlan       // nil: the listing the bucket has is the one to list
	e    snapshot.Entry // the bucket's folder as the top listing names it
	sent int64
	base string // the top listing of the snapshot the plan was made on
	keep bool   // the bucket was set back: its newest snapshot is kept
	top  string
	// changed says the bucket differs from its newest snapshot, and the
	// fold makes it one. before says the fold makes an entry of what the
	// bucket holds, for the removal that waits for it (guard): of the
	// snapshot it makes, or of the newest one when nothing changed. at is
	// the time of that entry.
	changed, before bool
	at              time.Time
}

// planDir copies what differs under a folder. The caller holds the lock.
func planDir(n *node) *dirPlan {
	if n.e.Cap != "" && (!n.dirty || n.kids == nil) {
		return nil
	}
	p := &dirPlan{n: n, ver: n.ver, entries: make([]snapshot.Entry, 0, len(n.kids)), kids: map[int]*dirPlan{}, made: n.made}
	for _, k := range n.kids {
		i := len(p.entries)
		p.entries = append(p.entries, k.e)
		if k.isDir() {
			if kp := planDir(k); kp != nil {
				p.kids[i] = kp
			}
		}
	}
	return p
}

func (g *Gateway) putBytes(ctx context.Context, b []byte) (string, error) {
	g.sem <- struct{}{}
	defer func() { <-g.sem }()
	rc, err := g.cfg.Engine.Put(ctx, bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", err
	}
	g.stats.listing(len(b))
	return rc.String(), nil
}

// putListing stores a listing of a bucket and keeps it on the disk, so
// that it is never read back from the network.
func (g *Gateway) putListing(ctx context.Context, entries []snapshot.Entry) (string, error) {
	b, err := snapshot.NewBucketDirectory(entries).Encode()
	if err != nil {
		return "", err
	}
	capStr, err := g.putBytes(ctx, b)
	if err != nil {
		return "", err
	}
	g.cache.put(capStr, b)
	return capStr, nil
}

// putFolder stores a folder's listing and answers what stands for the
// folder and what it is stored as. Without pages that is one listing, as
// putListing stores it. With them, the pages that are among made, what
// the folder was stored as before, are not sent again.
func (g *Gateway) putFolder(ctx context.Context, entries []snapshot.Entry, made map[[32]byte]string) (string, map[[32]byte]string, error) {
	if !g.cfg.Pages {
		c, err := g.putListing(ctx, entries)
		return c, nil, err
	}
	var mu sync.Mutex
	now := map[[32]byte]string{}
	top, err := snapshot.WritePaged(snapshot.BucketEntryVersion, entries, func(listings [][]byte, pages bool) ([]string, error) {
		caps := make([]string, len(listings))
		var wg sync.WaitGroup
		var errs []error
		for i, b := range listings {
			h := sha256.Sum256(b)
			if c := made[h]; c != "" {
				caps[i] = c
				mu.Lock()
				now[h] = c
				mu.Unlock()
				g.stats.kept()
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				var c string
				var err error
				if pages {
					b, err = snapshot.Pack(b)
				}
				if err == nil {
					c, err = g.putBytes(ctx, b)
				}
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				g.cache.put(c, b)
				caps[i], now[h] = c, c
			}()
		}
		wg.Wait()
		return caps, errors.Join(errs...)
	})
	if err != nil {
		return "", nil, err
	}
	return top, now, nil
}

// writePlan stores a planned listing, those below it first.
func (g *Gateway) writePlan(ctx context.Context, p *dirPlan) (string, error) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	for i, kp := range p.kids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := g.writePlan(ctx, kp)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			p.entries[i].Cap = c
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return "", err
	}
	capStr, now, err := g.putFolder(ctx, p.entries, p.made)
	if err != nil {
		return "", err
	}
	p.cap, p.now = capStr, now
	return capStr, nil
}

// settle marks the folders a fold wrote as their listings, unless they
// changed since the plan. What a folder was stored as is the fold's
// either way: the snapshot the fold made names those listings, and the
// next fold of the folder sends only what is not among them. The caller
// holds the lock.
func (p *dirPlan) settle() {
	if p.n.ver == p.ver {
		p.n.e.Cap, p.n.dirty = p.cap, false
	}
	p.n.made = p.now
	for _, kp := range p.kids {
		kp.settle()
	}
}

func (g *Gateway) foldDue() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded || g.stale || g.folding || len(g.journal) == 0 {
		return false
	}
	now := g.cfg.Now()
	if now.Sub(g.failed) < 30*time.Second {
		return false
	}
	oldest := time.Unix(0, g.journal[0].At)
	return g.noteLen >= g.cfg.SoftTail || now.Sub(g.changed) >= g.cfg.Quiet || now.Sub(oldest) >= g.cfg.MaxAge
}

// begin takes the right to fold; nil when a fold is at work.
func (g *Gateway) begin() chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded || g.folding {
		return nil
	}
	g.folding, g.done = true, make(chan struct{})
	return g.done
}

func (g *Gateway) end(done chan struct{}, err error) {
	g.mu.Lock()
	g.folding = false
	switch {
	case errors.Is(err, errStale):
		// The index is not the one the plan was made on: the buckets are
		// read again, and the fold is made then.
		g.stale = true
	case err != nil:
		g.failed = g.cfg.Now()
	}
	g.mu.Unlock()
	close(done)
}

// startFold begins a fold in the background, unless one is at work.
func (g *Gateway) startFold(ctx context.Context) {
	done := g.begin()
	if done == nil {
		return
	}
	go func() {
		err := g.fold(ctx)
		g.end(done, err)
		if err != nil && ctx.Err() == nil {
			g.log.Warn("fold did not complete; it is tried again", "err", err)
		}
	}()
}

// Fold folds what waits now and returns when it is in the index. A fold
// at work is waited for first.
func (g *Gateway) Fold(ctx context.Context) error {
	for {
		g.mu.Lock()
		loaded, folding, wait := g.loaded, g.folding, g.done
		g.mu.Unlock()
		if !loaded {
			return errClosed
		}
		if folding {
			select {
			case <-wait:
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}
		done := g.begin()
		if done == nil {
			continue
		}
		err := g.fold(ctx)
		g.end(done, err)
		return err
	}
}

// fold is one fold; the caller took the right to it with begin.
func (g *Gateway) fold(ctx context.Context) error {
	start, before := time.Now(), g.Stats()
	// The plan.
	g.mu.Lock()
	k, epoch, cut := g.held, g.epoch, len(g.journal)
	var plans []*bucketPlan
	for _, b := range g.buckets {
		switch {
		case b.changed:
			plans = append(plans, &bucketPlan{b: b, name: b.name, ver: b.root.ver, root: planDir(b.root), e: b.root.e, sent: b.sent, base: b.top, keep: b.keep, changed: true, before: b.before})
		case b.before:
			plans = append(plans, &bucketPlan{b: b, name: b.name, ver: b.root.ver, e: b.root.e, base: b.top, top: b.top, before: true})
		}
	}
	var gone []string
	for name := range g.gone {
		gone = append(gone, name)
	}
	ups, upVer := g.planUploads()
	upBase := g.upTop
	g.mu.Unlock()
	if k == nil {
		return errClosed
	}
	if len(plans)+len(gone)+cut == 0 && ups == nil {
		return nil
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].name < plans[j].name })
	sort.Strings(gone)

	// The listings, while changes go on.
	for _, bp := range plans {
		if !bp.changed {
			continue
		}
		if bp.root != nil {
			c, err := g.writePlan(ctx, bp.root)
			if err != nil {
				return fmt.Errorf("a bucket's listings: %w", err)
			}
			bp.e.Cap = c
		}
		top, err := g.putListing(ctx, []snapshot.Entry{bp.e})
		if err != nil {
			return fmt.Errorf("a bucket's top listing: %w", err)
		}
		bp.top = top
	}
	emptyTop := ""
	if len(gone) > 0 {
		// A deleted bucket's last snapshot lists nothing and names no
		// folder: that is how a start tells it from one that is there.
		var err error
		if emptyTop, err = g.putListing(ctx, []snapshot.Entry{}); err != nil {
			return err
		}
	}
	upTop := ""
	if ups != nil && len(ups.all) > 0 {
		var err error
		if upTop, err = g.writeUploads(ctx, ups); err != nil {
			return fmt.Errorf("the uploads in progress: %w", err)
		}
	}

	// The index, as it is when the head stores it.
	change := func(x *snapshot.Index) error {
		now := g.cfg.Now()
		// The snapshots the plan was made on are still the newest of
		// their buckets: a conversion did not rewrite one meanwhile.
		newest := map[string]string{}
		for i := range x.Snapshots {
			newest[x.Snapshots[i].Set] = x.Snapshots[i].Top
		}
		for _, bp := range plans {
			if bp.base != "" && newest[setOf(bp.name)] != bp.base {
				return errStale
			}
		}
		if ups != nil && upBase != "" && newest[setOf(uploadsName)] != upBase {
			return errStale
		}
		// A snapshot is named by its time and the name is unique on the
		// device. A backup run's is its second; a bucket's has the
		// milliseconds, so that neither is ever the other's.
		id := func() (string, time.Time) {
			at := now.UTC().Truncate(time.Millisecond)
			for x.Find(at.Format(snapshotID)) != nil {
				at = at.Add(time.Millisecond)
			}
			return at.Format(snapshotID), at
		}
		for _, bp := range plans {
			if bp.changed && bp.keep {
				// The bucket was set back. What it was just before is its
				// newest snapshot, and that one goes into the set of the
				// kept ones, where it stays for the history days whatever
				// hour it is of.
				for i := len(x.Snapshots) - 1; i >= 0; i-- {
					if s := &x.Snapshots[i]; s.Set == setOf(bp.name) {
						if len(s.Folders) > 0 {
							s.Set = keptSetOf(bp.name)
						}
						break
					}
				}
			}
			if bp.changed {
				sid, at := id()
				x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: sid, Started: at, Finished: now, Set: setOf(bp.name), Folders: []string{bp.name},
					Top: bp.top, Files: bp.e.Entries, Bytes: bp.e.Bytes, Uploaded: bp.sent})
			}
			if bp.before {
				// What the bucket holds, before the removal that waits for
				// this fold: the same tree as its newest snapshot, under a
				// set of its own, where pruneBuckets keeps it by the time
				// of the removal and not by the hour it fell in.
				sid, at := id()
				x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: sid, Started: at, Finished: now, Set: beforeSetOf(bp.name), Folders: []string{bp.name},
					Top: bp.top, Files: bp.e.Entries, Bytes: bp.e.Bytes})
				bp.at = at
			}
		}
		for _, name := range gone {
			had := false
			for i := range x.Snapshots {
				had = had || x.Snapshots[i].Set == setOf(name)
			}
			if !had {
				continue // made and deleted between two folds
			}
			sid, at := id()
			x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: sid, Started: at, Finished: now, Set: setOf(name), Folders: []string{}, Top: emptyTop})
		}
		if ups != nil {
			// The uploads in progress have one snapshot, the newest.
			kept := x.Snapshots[:0:0]
			for _, s := range x.Snapshots {
				if s.Set != setOf(uploadsName) {
					kept = append(kept, s)
				}
			}
			x.Snapshots = kept
			if upTop != "" {
				sid, at := id()
				x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: sid, Started: at, Finished: now, Set: setOf(uploadsName), Folders: []string{uploadsName}, Top: upTop, Files: int64(ups.parts)})
			}
		}
		x.Snapshots = pruneBuckets(x.Snapshots, g.historyDays, g.pinned, now)
		return nil
	}
	// The root: from here the tail is what follows the changes the plan
	// held, and the changes wait for this one write.
	left := 0
	_, err := k.Fold(ctx, change, func() (func(bool), error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.epoch != epoch {
			return nil, errStale
		}
		g.cut = cut
		return func(ok bool) {
			g.mu.Lock()
			defer g.mu.Unlock()
			g.cut = 0
			if !ok {
				return
			}
			g.journal, g.sizes = append([]record(nil), g.journal[cut:]...), append([]int(nil), g.sizes[cut:]...)
			left = len(g.journal)
			g.folded = g.cfg.Now()
			if g.epoch != epoch {
				// The state was read again while the root was written: it
				// was built from the whole tail, and is folded again.
				g.stale = true
				return
			}
			for _, bp := range plans {
				if bp.changed {
					if bp.root != nil {
						bp.root.settle()
					}
					bp.b.top, bp.b.keep = bp.top, false
					bp.b.sent -= bp.sent
					if bp.b.root.ver == bp.ver {
						bp.b.changed = false
					}
				}
				if bp.before {
					// The entry has all that was stored until the plan.
					bp.b.before, bp.b.entered = false, bp.at
					if bp.b.root.ver == bp.ver {
						bp.b.fresh, bp.b.every = nil, false
					}
				}
			}
			for _, name := range gone {
				delete(g.gone, name)
			}
			if ups != nil {
				g.upSaved, g.upTop = upVer, upTop
			}
		}, nil
	})
	if err != nil {
		if errors.Is(err, errStale) {
			g.stats.abort()
		}
		return err
	}
	g.stats.fold(cut, time.Since(start))
	// What the fold stored, and the pages it found stored: counts, as
	// everything this log says of a bucket.
	after := g.Stats()
	g.log.Info("buckets folded", "buckets", len(plans), "deleted", len(gone), "changes", cut, "left_waiting", left, "ms", time.Since(start).Milliseconds(),
		"listings", after.Listings-before.Listings, "listing_bytes", after.ListingBytes-before.ListingBytes, "pages_kept", after.Kept-before.Kept)
	return nil
}

// beforeAll is for how long every entry of what a bucket held before a
// removal is kept. An entry older than beforeFresh holds nothing for a
// removal that comes now, which has one of its own made: so the entry a
// removal goes by is there for beforeAll less beforeFresh after it, an
// hour.
const (
	beforeAll   = 2 * time.Hour
	beforeFresh = time.Hour
)

// pruneBuckets applies a bucket's history to its snapshots and leaves
// every other set's alone: the newest stays, then the last of each hour
// for a day and the last of each day for the bucket's history days. What
// a bucket was when it was set back stays for those days too, and a
// bucket deleted longer ago than that is forgotten. It is the one place
// a state of a bucket is dropped.
//
// What a bucket held before a removal (beforeSetOf) is kept by the time
// of the removal: every entry for beforeAll, the first of each hour for
// a day and the first of each day for the history days. The first, where
// a state of the bucket is the last: nothing that comes later in the
// hour or in the day, such as what somebody who empties the bucket goes
// on to do, takes the place of the entry made before it began.
func pruneBuckets(snaps []snapshot.Snapshot, days func(bucket string) int, pinned func(id string) bool, now time.Time) []snapshot.Snapshot {
	keep := map[string]bool{}
	seen := map[string]bool{}
	// The first entry of each hour and of each day of what a bucket held
	// before a removal: the snapshots are in the order they were made.
	firstOf := map[string]bool{}
	for i := range snaps {
		s := &snaps[i]
		if !strings.HasPrefix(s.Set, snapshot.BucketSetPrefix+beforePrefix) {
			continue
		}
		for _, of := range []string{s.Set + "/h/" + s.Started.UTC().Format("2006-01-02T15"), s.Set + "/d/" + s.Started.UTC().Format("2006-01-02")} {
			if !seen[of] {
				seen[of], firstOf[of+"/"+s.ID] = true, true
			}
		}
	}
	for i := len(snaps) - 1; i >= 0; i-- {
		s := &snaps[i]
		name, ok := strings.CutPrefix(s.Set, snapshot.BucketSetPrefix)
		if !ok {
			keep[s.ID] = true
			continue
		}
		age := now.Sub(s.Started)
		if of, ok := strings.CutPrefix(name, keptPrefix); ok {
			keep[s.ID] = age <= time.Duration(days(of))*24*time.Hour
			continue
		}
		if of, ok := strings.CutPrefix(name, beforePrefix); ok {
			hour, day := s.Set+"/h/"+s.Started.UTC().Format("2006-01-02T15")+"/"+s.ID, s.Set+"/d/"+s.Started.UTC().Format("2006-01-02")+"/"+s.ID
			keep[s.ID] = age <= beforeAll || age <= 24*time.Hour && firstOf[hour] || age <= time.Duration(days(of))*24*time.Hour && firstOf[day]
			continue
		}
		if name != uploadsName && !bucketName.MatchString(name) {
			// A set under the buckets' prefix that this version does not
			// know is not thinned by its rules.
			keep[s.ID] = true
			continue
		}
		history := time.Duration(days(name)) * 24 * time.Hour
		if !seen[s.Set] {
			seen[s.Set] = true
			keep[s.ID] = len(s.Folders) > 0 || age <= history
			if !keep[s.ID] {
				seen[s.Set+"/forgotten"] = true
			}
			// The snapshot that says a bucket is deleted stands for no hour
			// and no day: the last one with keys in it does.
			if len(s.Folders) > 0 {
				seen[s.Set+"/h/"+s.Started.UTC().Format("2006-01-02T15")] = true
				seen[s.Set+"/d/"+s.Started.UTC().Format("2006-01-02")] = true
			}
			continue
		}
		if seen[s.Set+"/forgotten"] {
			continue
		}
		hour, day := s.Set+"/h/"+s.Started.UTC().Format("2006-01-02T15"), s.Set+"/d/"+s.Started.UTC().Format("2006-01-02")
		switch {
		case age <= 24*time.Hour && !seen[hour]:
			keep[s.ID] = true
		case age <= history && !seen[day]:
			keep[s.ID] = true
		}
		seen[hour], seen[day] = true, true
	}
	// A state a pointer is being made to stays, beside what the history
	// keeps.
	for i := range snaps {
		if pinned != nil && !keep[snaps[i].ID] && pinned(snaps[i].ID) {
			keep[snaps[i].ID] = true
		}
	}
	out := snaps[:0:0]
	for _, s := range snaps {
		if keep[s.ID] {
			out = append(out, s)
		}
	}
	return out
}

// waitFold waits for a fold that is at work to end.
func (g *Gateway) waitFold() {
	g.mu.Lock()
	folding, wait := g.folding, g.done
	g.mu.Unlock()
	if folding {
		<-wait
	}
}
