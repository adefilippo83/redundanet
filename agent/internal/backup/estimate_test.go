package backup

import (
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

func TestEstimate(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	var e estimator
	if e.left(t0, 0, 1000) != 0 {
		t.Fatal("an estimate before anything was watched")
	}
	// 10 units a second, 6000 in all.
	e.observe(at(0), 0)
	e.observe(at(10), 100)
	if got := e.left(at(20), 200, 6000); got != 0 {
		t.Fatalf("an estimate after 20 s: %v", got)
	}
	if got := e.left(at(60), 600, 6000); got != 540*time.Second {
		t.Fatalf("after a minute at 10 a second: %v, want 9 minutes", got)
	}
	// The pace is the last stretch's, not the whole run's: after ten
	// minutes at a tenth of the pace the estimate follows the slow pace.
	for s := 60; s <= 660; s += 5 {
		e.observe(at(s), 600+int64(s-60))
	}
	if got := e.left(at(660), 1200, 6000); got != 4800*time.Second {
		t.Fatalf("after the pace dropped to 1 a second: %v, want 80 minutes", got)
	}
	// Work that stands still has no estimate, and work that is finished
	// has none either.
	var still estimator
	still.observe(at(0), 500)
	if still.left(at(60), 500, 6000) != 0 || e.left(at(660), 6000, 6000) != 0 {
		t.Fatal("an estimate for work that stood still or was finished")
	}
}

// The stretch the pace is measured over grows with the run, to half an
// hour: a long run does not swing with every large file, and still follows
// a change within the half hour.
func TestEstimateOfALongRun(t *testing.T) {
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	var e estimator
	units, total := int64(0), int64(10_000_000)
	step := func(seconds int, pace int64) (at time.Time) {
		for s := 0; s < seconds; s += 5 {
			t0, units = t0.Add(5*time.Second), units+5*pace
			e.observe(t0, units)
		}
		return t0
	}
	e.observe(t0, 0)
	now := step(4*3600, 100) // four hours at 100 a second
	if got, want := e.left(now, units, total), time.Duration((total-units)/100)*time.Second; got != want {
		t.Fatalf("at a steady pace: %v, want %v", got, want)
	}
	// Ten minutes at ten times the pace move the estimate by what ten
	// minutes are of the half hour, not to a tenth.
	now = step(600, 1000)
	slow, fast := time.Duration((total-units)/100)*time.Second, time.Duration((total-units)/1000)*time.Second
	if got := e.left(now, units, total); got <= fast*2 || got >= slow {
		t.Fatalf("after ten fast minutes: %v, between %v and %v wanted", got, fast*2, slow)
	}
	if span := now.Sub(e.samples[0].at); span < estimateLongest || span > estimateLongest+2*estimateEvery {
		t.Fatalf("the pace is measured over %v", span)
	}
	if n := len(e.samples); n > int(estimateLongest/estimateEvery)+2 {
		t.Fatalf("%d samples kept", n)
	}
}

func TestKindAndWeight(t *testing.T) {
	last := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	seen, away := last.Add(time.Minute), last.Add(-time.Hour)
	r := &run{lastSnapshot: last, rehash: map[string]bool{"/rehash": true}, confirm: map[string]bool{"/confirm": true}}
	one := &localdb.ScanRow{Key: "k", Cap: "cap", LastSeen: seen}
	chunked := &localdb.ScanRow{Key: "k", Chunks: []string{"a", "b", "c"}, LastSeen: seen}
	gone := &localdb.ScanRow{Key: "k", Cap: "cap", LastSeen: away}
	for _, c := range []struct {
		name   string
		path   string
		size   int64
		key    string
		row    *localdb.ScanRow
		kind   fileKind
		weight int64
	}{
		{"tiny, whatever the cache says", "/a", snapshot.InlineMax - 1, "other", one, kindInline, fileWeight},
		{"never seen", "/a", 1000, "", nil, kindChanged, fileWeight + 1000/hashShare + 1000 + objectWeight},
		{"changed", "/a", 1000, "other", one, kindChanged, fileWeight + 1000/hashShare + 1000 + objectWeight},
		{"changed, though its turn in the re-hash", "/rehash", 1000, "other", one, kindChanged, fileWeight + 1000/hashShare + 1000 + objectWeight},
		{"one chunk exactly", "/a", snapshot.ChunkSize, "", nil, kindChanged, fileWeight + snapshot.ChunkSize/hashShare + snapshot.ChunkSize + objectWeight},
		{"a byte into the second chunk", "/a", snapshot.ChunkSize + 1, "", nil, kindChanged, fileWeight + (snapshot.ChunkSize+1)/hashShare + snapshot.ChunkSize + 1 + 2*objectWeight},
		{"unchanged", "/a", 1000, "k", one, kindKept, fileWeight},
		{"its turn in the re-hash", "/rehash", 6400, "k", one, kindRehashed, fileWeight + 100},
		{"the re-hash before the confirmation", "/rehash", 6400, "k", gone, kindRehashed, fileWeight + 100},
		{"its turn in the confirmation", "/confirm", 1000, "k", one, kindProbed, fileWeight + probeWeight},
		{"chunked, in the confirmation", "/confirm", 1000, "k", chunked, kindProbed, fileWeight + 3*probeWeight},
		{"back after a run without it", "/a", 1000, "k", gone, kindProbed, fileWeight + probeWeight},
	} {
		kind := r.kind(c.path, c.size, c.key, c.row, false)
		if kind != c.kind || weight(kind, c.size, c.row) != c.weight {
			t.Errorf("%s: kind %d weight %d, want %d and %d", c.name, kind, weight(kind, c.size, c.row), c.kind, c.weight)
		}
		// Evicted to the cloud: a file the run would read weighs the look
		// at it alone, and one it does not read is what it was.
		want := c.kind
		if want == kindChanged || want == kindRehashed {
			want = kindAbsent
		}
		if kind := r.kind(c.path, c.size, c.key, c.row, true); kind != want || (want == kindAbsent && weight(kind, c.size, c.row) != fileWeight) {
			t.Errorf("%s, evicted: kind %d, want %d", c.name, kind, want)
		}
	}
	// Before the first snapshot every cached file is asked about.
	r.lastSnapshot = time.Time{}
	if kind := r.kind("/a", 1000, "k", one, false); kind != kindProbed {
		t.Errorf("before the first snapshot: kind %d", kind)
	}
}
