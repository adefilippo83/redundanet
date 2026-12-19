package store

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// BenchmarkLargeStore measures what a storage server reads again and
// again, on an index of many shares: what an owner holds, which is asked
// before every share it accepts; the totals and the oldest check, which
// every heartbeat carries; a census since the last one, which follows
// every share that comes or goes and lists every tombstone again; and the whole census, which every new
// hub channel asks for, with the memory it takes.
//
// The index is made of rows only, 100,000 of them unless
// REDUNDANET_BENCH_SHARES says otherwise, a third of them one member's.
//
//	go test -run xxx -bench LargeStore -benchmem ./internal/store
func BenchmarkLargeStore(b *testing.B) {
	shares := 100_000
	if v := os.Getenv("REDUNDANET_BENCH_SHARES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1000 {
			b.Fatalf("REDUNDANET_BENCH_SHARES=%q: a number of at least 1000", v)
		}
		shares = n
	}
	root := filepath.Join(b.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		b.Fatal(err)
	}
	s, err := Open(Config{Root: root, RecordPath: filepath.Join(b.TempDir(), "node", "storage-id"), Floor: 1})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	members := fillRows(b, s, shares, 3, 1000)
	gen, err := s.Generation()
	if err != nil {
		b.Fatal(err)
	}
	b.Run("usage of an owner", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if u, err := s.Usage(members[i%len(members)]); err != nil || u == 0 {
				b.Fatal(u, err)
			}
		}
	})
	b.Run("totals and oldest check", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if n, _, err := s.Totals(); err != nil || n != int64(shares) {
				b.Fatal(n, err)
			}
			if _, err := s.VerifiedSince(); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("census since the last change", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			changes := 0
			if _, err := s.CensusPages(gen-1, 400, func(p *CensusDelta) error { changes += len(p.Added) + len(p.Removed); return nil }); err != nil || changes != 1 {
				b.Fatal(changes, err)
			}
		}
	})
	b.Run("whole census in pages", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			listed := 0
			if _, err := s.CensusPages(0, 400, func(p *CensusDelta) error { listed += len(p.Added); return nil }); err != nil || listed != shares {
				b.Fatal(listed, err)
			}
		}
	})
	b.Run("look at every file", func(b *testing.B) {
		// No row has a file: the count reads every row and finds that, and
		// the store is then left alone.
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if checked, _, err := s.DropMissing(context.Background()); err == nil || checked != shares {
				b.Fatal(checked, err)
			}
		}
	})
}
