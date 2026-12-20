package cleanup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// BenchmarkGrid is a device's day on a real grid in one process: a hub,
// two storage servers and a laptop that talk over the mesh as they do in
// the field, on the loopback interface. One round is a first backup of
// many small files, the run after it with nothing changed, a first backup
// of one large file, a restore of each, and a cleanup. What it reports is
// what a member waits for: milliseconds per small file, megabytes per
// second for the large one.
//
// On loopback a round trip costs nothing, so the figures are the work of
// the two ends. What a home link adds is seen by giving the loopback
// interface that link's delay and rate before the run, on Linux as root:
//
//	tc qdisc add dev lo root netem delay 35ms rate 20mbit
//	go test -c -o grid.test ./internal/cleanup
//	./grid.test -test.run '^$' -test.bench Grid -test.benchtime 1x
//	tc qdisc del dev lo root
//
// REDUNDANET_BENCH_FILES and REDUNDANET_BENCH_MB set the number of small
// files (200) and the size of the large one (32), and
// REDUNDANET_BENCH_PER_FOLDER how many small files a folder holds (100):
// fewer are more folders, which is what a cleanup's walk reads.
func BenchmarkGrid(b *testing.B) {
	files, mb := benchEnv(b, "REDUNDANET_BENCH_FILES", 200), benchEnv(b, "REDUNDANET_BENCH_MB", 32)
	perFolder := benchEnv(b, "REDUNDANET_BENCH_PER_FOLDER", 100)
	g, e, laptop, db := newGrid(b)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Hour)
	defer cancel()
	run := func(name, folder string) *backup.Result {
		b.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(),
			Set: backup.Set{Name: name, Folders: []string{folder}}, Retention: snapshot.Retention{Days: 7}, Now: g.clock, Log: g.log})
		if err != nil {
			b.Fatal(err)
		}
		return res
	}
	back := func(res *backup.Result, want int) {
		b.Helper()
		rep, err := restore.Restore(ctx, e, &res.Snapshot, nil, b.TempDir(), restore.Options{})
		if err != nil || rep.Files != int64(want) || len(rep.Exceptions) != 0 {
			b.Fatalf("restored %d files of %d: %v %v", rep.Files, want, err, rep.Exceptions)
		}
	}
	var storeSmall, unchanged, storeBig, restoreSmall, restoreBig, clean time.Duration
	timed := func(d *time.Duration, f func()) {
		start := time.Now()
		f()
		*d += time.Since(start)
	}
	b.ResetTimer()
	for round := 0; round < b.N; round++ {
		b.StopTimer()
		// New content every round: what the servers hold already is not
		// stored again.
		small, big := filepath.Join(b.TempDir(), "small"), filepath.Join(b.TempDir(), "big")
		for i := 0; i < files; i++ {
			dir := filepath.Join(small, fmt.Sprintf("d%03d", i/perFolder))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%05d.bin", i)), noise(2048, uint64(round)<<32|uint64(i)), 0o644); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.MkdirAll(big, 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(big, "big.bin"), noise(mb<<20, uint64(round)<<32|1<<31), 0o644); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		var smallRun, bigRun *backup.Result
		timed(&storeSmall, func() { smallRun = run("small", small) })
		g.advance(time.Hour) // a snapshot is named by its second
		timed(&unchanged, func() { run("small", small) })
		timed(&storeBig, func() { bigRun = run("big", big) })
		if os.Getenv("REDUNDANET_BENCH_BIG_FIRST") != "" {
			timed(&restoreBig, func() { back(bigRun, 1) })
			timed(&restoreSmall, func() { back(smallRun, files) })
		} else {
			timed(&restoreSmall, func() { back(smallRun, files) })
			timed(&restoreBig, func() { back(bigRun, 1) })
		}
		timed(&clean, func() {
			if _, err := Run(ctx, Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log}); err != nil {
				b.Fatal(err)
			}
		})
		g.advance(time.Hour)
	}
	perFile := func(d time.Duration) float64 { return float64(d.Milliseconds()) / float64(b.N*files) }
	perSecond := func(d time.Duration) float64 { return float64(b.N*mb) / d.Seconds() }
	b.ReportMetric(perFile(storeSmall), "ms/file-stored")
	b.ReportMetric(perFile(unchanged), "ms/file-unchanged")
	b.ReportMetric(perFile(restoreSmall), "ms/file-restored")
	b.ReportMetric(perSecond(storeBig), "MiB/s-stored")
	b.ReportMetric(perSecond(restoreBig), "MiB/s-restored")
	b.ReportMetric(float64(clean.Milliseconds())/float64(b.N), "ms/cleanup")
}

// benchEnv is a size a benchmark takes from the environment.
func benchEnv(b *testing.B, name string, otherwise int) int {
	v := os.Getenv(name)
	if v == "" {
		return otherwise
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		b.Fatalf("%s=%q: a number above zero", name, v)
	}
	return n
}

// noise is n bytes that no other seed gives and that do not compress.
func noise(n int, seed uint64) []byte {
	out := make([]byte, n)
	x := seed*0x9e3779b97f4a7c15 + 0x2545f4914f6cdd1d
	for i := 0; i+8 <= n; i += 8 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out[i], out[i+1], out[i+2], out[i+3] = byte(x), byte(x>>8), byte(x>>16), byte(x>>24)
		out[i+4], out[i+5], out[i+6], out[i+7] = byte(x>>32), byte(x>>40), byte(x>>48), byte(x>>56)
	}
	return out
}
