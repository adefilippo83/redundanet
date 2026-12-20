package collector

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// largeTable is a table of the size the community's hub had in December
// 2026: so many objects of nine owners, 2-of-4 on ten servers, one in
// forty short of a share.
func largeTable(tb testing.TB, objects int) (*placement, map[identity.Key]bool) {
	tb.Helper()
	p, err := openPlacement(filepath.Join(tb.TempDir(), "placement.sqlite"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = p.close() })
	alive := map[identity.Key]bool{}
	for _, d := range fillLargeTable(tb, p, objects) {
		alive[d] = true
	}
	return p, alive
}

// fillLargeTable writes largeTable's rows into a table, and answers its
// ten servers.
func fillLargeTable(tb testing.TB, p *placement, objects int) []identity.Key {
	tb.Helper()
	key := func(label string, i int) identity.Key {
		return identity.Key(sha256.Sum256([]byte(fmt.Sprint(label, i))))
	}
	var devices, owners []identity.Key
	for i := 0; i < 10; i++ {
		devices = append(devices, key("device", i))
	}
	for i := 0; i < 9; i++ {
		owners = append(owners, key("owner", i))
	}
	tx, err := p.db.Begin()
	if err != nil {
		tb.Fatal(err)
	}
	ins, err := tx.Prepare(`INSERT INTO shares (device, si, n, owner, size, k, nn, dhash) VALUES (?, ?, ?, ?, ?, 2, 4, ?)`)
	if err != nil {
		tb.Fatal(err)
	}
	hist, err := tx.Prepare(`INSERT INTO objects_owned (owner, si, first_seen, last_change, reached) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		tb.Fatal(err)
	}
	now := time.Now().Unix()
	for o := 0; o < objects; o++ {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(o))
		si, dh := sha256.Sum256(append([]byte("si"), b[:]...)), sha256.Sum256(append([]byte("dh"), b[:]...))
		owner := owners[o%len(owners)]
		for n := 0; n < 4; n++ {
			if o%40 == 0 && n == 3 {
				continue
			}
			if _, err := ins.Exec(devices[(o+n*3)%len(devices)][:], si[:16], n, owner[:], 1000+o%5000, dh[:]); err != nil {
				tb.Fatal(err)
			}
		}
		if _, err := hist.Exec(owner[:], si[:16], now-100000, now-90000, o%40 != 0); err != nil {
			tb.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatal(err)
	}
	return devices
}

// BenchmarkPlacement measures what a status costs the hub on a table of
// the community's size: as it was until agent 3.0.51, two readings of the
// table for every status; one reading, for a table that changed; and none,
// for a table that is as it was. Run it with
//
//	go test -run '^$' -bench Placement -benchtime 3x ./internal/collector
func BenchmarkPlacement(b *testing.B) {
	p, alive := largeTable(b, 150829)
	enc := manifest.Encoding{K: 2, N: 4}
	now := time.Now()
	b.Run("as it was", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, _, _, _, err := p.usageReference(nil, false); err != nil {
				b.Fatal(err)
			}
			if _, _, err := p.computeReference(now, alive, len(alive), enc, nil); err != nil {
				b.Fatal(err)
			}
		}
	})
	both := func(b *testing.B) {
		if _, _, err := p.compute(now, alive, len(alive), enc, nil); err != nil {
			b.Fatal(err)
		}
		if _, _, _, _, err := p.usage(nil, false); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("a table that changed", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			p.last = nil
			both(b)
		}
	})
	b.Run("a table as it was", func(b *testing.B) {
		both(b)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			both(b)
		}
	})
}
