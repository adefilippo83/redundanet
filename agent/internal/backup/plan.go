package backup

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// The bar of a run measures the time its work takes, not the bytes on
// disk. Bytes on disk would put a daily run at 99% at once and leave it
// there for as long as its one new file takes; bytes to send alone would
// stand still through ten thousand small files, each of which costs the
// same questions and answers as a large one, and through the files whose
// objects are asked of the servers in their turn.
//
// So everything the run does is weighed in one unit, a byte sent, and the
// bar is the weight behind the run over the weight the count found ahead
// of it. The weights are estimates for a home uplink of about a megabyte a
// second: they decide how evenly the bar moves, never whether it reaches
// the end, and the time left is taken from the pace observed and not from
// them.
const (
	fileWeight   = 128       // a file looked at: its name, its size, its row in the scan cache
	probeWeight  = 32 << 10  // one question to the servers about an object they hold
	objectWeight = 256 << 10 // an object stored, beside its bytes: the questions and answers around it
	hashShare    = 64        // bytes read and hashed weigh one byte sent
)

// countLimit is how long the count may hold a run back. A tree that takes
// longer to list (a folder on a slow network share) is backed up without
// totals, as every run was before there was a count.
const countLimit = 10 * time.Minute

// fileKind is what the run does with a file, as far as that can be told
// without reading it.
type fileKind int

const (
	kindInline   fileKind = iota // tiny: kept in its directory's object
	kindKept                     // unchanged, and the last snapshot holds it
	kindProbed                   // unchanged, and its objects are asked of the servers first
	kindAbsent                   // to be read, but evicted to the cloud: the run lists it and reads nothing
	kindRehashed                 // unchanged, and read again in the rolling re-hash
	kindChanged                  // new or changed: read and stored
)

// kind mirrors the decisions scanFile and stillStored take and takes none
// itself: the bar is all it is used for. key is the file's scan key; it is
// not looked at when there is no row. absent says the file's bytes are not
// on this computer (see dataless): a file the run would read is then one
// it can only list, and one it does read after all is work found on the
// way.
func (r *run) kind(p string, size int64, key string, row *localdb.ScanRow, absent bool) fileKind {
	switch {
	case size < snapshot.InlineMax:
		return kindInline
	case row != nil && row.Key == key && !r.rehash[p]:
		if r.lastSnapshot.IsZero() || row.LastSeen.Before(r.lastSnapshot) || r.confirm[p] {
			return kindProbed
		}
		return kindKept
	case absent:
		return kindAbsent
	case row == nil || row.Key != key:
		return kindChanged
	}
	return kindRehashed
}

// probes is how many objects stillStored asks the servers about for a row.
func probes(row *localdb.ScanRow) int64 {
	if row.Cap != "" {
		return 1
	}
	return int64(len(row.Chunks))
}

// sendWeight is a file's bytes and the objects they are stored as.
func sendWeight(size int64) int64 {
	objects := int64(1)
	if size > snapshot.ChunkSize {
		objects = (size + snapshot.ChunkSize - 1) / snapshot.ChunkSize
	}
	return size + objects*objectWeight
}

// weight is what a file of a kind adds to the run: the look at it, and
// then the questions about its objects, or the reading of it, or the
// reading and the storing.
func weight(kind fileKind, size int64, row *localdb.ScanRow) int64 {
	w := int64(fileWeight)
	switch kind {
	case kindProbed:
		w += probes(row) * probeWeight
	case kindRehashed:
		w += size / hashShare
	case kindChanged:
		w += size/hashShare + sendWeight(size)
	}
	return w
}

// count walks the set as the run will, reading names, sizes and the scan
// cache and no file's contents, and fills in what the run has ahead of it.
// It decides nothing about what is backed up: when it is interrupted, or
// takes longer than countLimit, the totals stay unknown and the run goes
// on as it would without them.
func (r *run) count(ctx context.Context) {
	started := clock()
	first := r.lastSnapshot.IsZero()
	var files, bytes, work, ahead, changed int64
	var walk func(root, dir string) bool
	walk = func(root, dir string) bool {
		items, err := os.ReadDir(dir)
		if err != nil {
			return true // the run lists it as skipped
		}
		before := changed
		for _, it := range items {
			if ctx.Err() != nil || clock().Sub(started) > countLimit {
				return false
			}
			p := filepath.Join(dir, it.Name())
			if r.excluded(root, p, it.IsDir()) {
				continue
			}
			switch mode := it.Type(); {
			case mode.IsDir():
				if !walk(root, p) {
					return false
				}
			case mode.IsRegular():
				// Lstat as the run does, and not the directory's own record
				// of the file: on Windows that one can be out of date, and
				// the scan key is made from this.
				fi, err := os.Lstat(p)
				if err != nil || cloudPlaceholder(fi) {
					continue
				}
				var row *localdb.ScanRow
				key := ""
				if fi.Size() >= snapshot.InlineMax {
					if row, _ = r.cfg.DB.LookupScan(p); row != nil {
						key = scanKey(p, fi)
					}
				}
				kind := r.kind(p, fi.Size(), key, row, dataless(fi))
				if kind == kindChanged {
					changed++
					work += fi.Size()
				}
				files++
				bytes += fi.Size()
				ahead += weight(kind, fi.Size(), row)
				r.mu.Lock()
				r.prog.TotalFiles, r.prog.TotalBytes = files, bytes
				r.tick()
				r.mu.Unlock()
			}
		}
		// The directory's own object: stored on the first run, and after
		// it when something below changed.
		if first || changed != before {
			ahead += objectWeight
		}
		return true
	}
	for _, folder := range r.cfg.Set.Folders {
		abs, err := filepath.Abs(folder)
		if err != nil {
			abs = folder
		}
		if ProbeFolder(abs) != nil {
			continue
		}
		if !walk(abs, abs) {
			r.mu.Lock()
			r.prog.TotalFiles, r.prog.TotalBytes = 0, 0
			r.mu.Unlock()
			r.log.Info("the files were not counted; the run shows no totals", "interrupted", ctx.Err() != nil)
			return
		}
	}
	r.mu.Lock()
	r.prog.TotalFiles, r.prog.TotalBytes, r.prog.Work, r.prog.ahead, r.prog.Counted = files, bytes, work, ahead, true
	r.mu.Unlock()
}

// estimator says how long the rest of a run takes, from how fast the work
// went lately. It answers nothing until it has watched for a while, and
// nothing when the work stood still.
type estimator struct {
	since   time.Time // the first observation
	samples []sample
}

type sample struct {
	at    time.Time
	units int64
}

// The pace is measured over the last quarter of the run, never less than
// estimateWindow and never more than estimateLongest: a long run gets a
// steady answer and a change of network still shows within half an hour.
const (
	estimateEvery   = 5 * time.Second  // between samples
	estimateWindow  = 2 * time.Minute  // the shortest stretch the pace is measured over
	estimateLongest = 30 * time.Minute // and the longest
	estimateAfter   = 30 * time.Second // nothing is said before this much was watched
)

// observe records the work done at a time.
func (e *estimator) observe(at time.Time, units int64) {
	if n := len(e.samples); n == 0 {
		e.since = at
	} else if at.Sub(e.samples[n-1].at) < estimateEvery {
		return
	}
	e.samples = append(e.samples, sample{at, units})
	window := min(max(at.Sub(e.since)/4, estimateWindow), estimateLongest)
	for len(e.samples) > 1 && at.Sub(e.samples[1].at) >= window {
		e.samples = e.samples[1:]
	}
}

// left is the time the remaining work takes at the pace observed, zero
// when that is not known.
func (e *estimator) left(at time.Time, units, total int64) time.Duration {
	if len(e.samples) == 0 || total <= units {
		return 0
	}
	first := e.samples[0]
	span, moved := at.Sub(first.at), units-first.units
	if span < estimateAfter || moved <= 0 {
		return 0
	}
	left := time.Duration(float64(total-units) / float64(moved) * float64(span))
	if left < time.Second {
		return time.Second
	}
	return left
}
