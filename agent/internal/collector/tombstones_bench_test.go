package collector

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// inFrames splits a share census as a node's hub channel does
// (transport's chunks): wire.ShareChunk entries a frame, the shares that
// appeared first, then the ones that went away, then the tombstones, and
// More on every frame but the last.
func inFrames(d wire.ShareCensus) []*wire.ShareCensus {
	var out []*wire.ShareCensus
	added, removed, tombs := d.Added, d.Removed, d.Tombstones
	first := true
	for first || len(added) > 0 || len(removed) > 0 || len(tombs) > 0 {
		first = false
		c := &wire.ShareCensus{Since: d.Since, Generation: d.Generation, Added: []wire.ShareEntry{}, Removed: []wire.ShareKey{}, Tombstones: []wire.TombstoneEntry{}}
		room := wire.ShareChunk
		take := min(room, len(added))
		c.Added, added, room = added[:take], added[take:], room-take
		take = min(room, len(removed))
		c.Removed, removed, room = removed[:take], removed[take:], room-take
		take = min(room, len(tombs))
		c.Tombstones, tombs = tombs[:take], tombs[take:]
		c.More = len(added) > 0 || len(removed) > 0 || len(tombs) > 0
		out = append(out, c)
	}
	return out
}

// manyTombstones is a node's list of n tombstones of one owner.
func manyTombstones(owner identity.Key, n int) []wire.TombstoneEntry {
	out := make([]wire.TombstoneEntry, n)
	for i := range out {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(i))
		si, dh := sha256.Sum256(append([]byte("tomb si"), b[:]...)), sha256.Sum256(append([]byte("tomb dh"), b[:]...))
		copy(out[i].StorageIndex[:], si[:16])
		out[i].Owner, out[i].DescriptorHash = owner, dh
	}
	return out
}

// BenchmarkTombstoneCensus measures what one storage node's share census
// costs the hub when the node keeps as many tombstones as the community's
// storage nodes did in December 2026, after a member's conversion: twenty
// thousand, which travel in fifty frames with every census that follows
// a share added or removed. rows/op is what the census wrote to the table.
// Run it with
//
//	go test -run '^$' -bench TombstoneCensus -benchtime 20x ./internal/collector
func BenchmarkTombstoneCensus(b *testing.B) {
	p, alive := largeTable(b, 150829)
	var device identity.Key
	for d := range alive {
		device = d
		break
	}
	owner := identity.Key(sha256.Sum256([]byte("owner tombstones")))
	tombs := manyTombstones(owner, 20000)
	now := time.Now()
	gen := uint64(1000)
	census := func(b *testing.B) {
		gen++
		si := sha256.Sum256([]byte(fmt.Sprint("new share", gen)))
		d := wire.ShareCensus{Since: gen - 1, Generation: gen, Tombstones: tombs, Added: []wire.ShareEntry{{Owner: owner, Number: 0, Size: 1000, K: 2, N: 4}}}
		copy(d.Added[0].StorageIndex[:], si[:16])
		for _, f := range inFrames(d) {
			if err := p.apply(device, f, now); err != nil {
				b.Fatal(err)
			}
		}
	}
	census(b) // the hub has the list already: what follows is every census after
	var before int64
	if err := p.db.QueryRow(`SELECT total_changes()`).Scan(&before); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		census(b)
	}
	b.StopTimer()
	var after int64
	if err := p.db.QueryRow(`SELECT total_changes()`).Scan(&after); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(after-before)/float64(b.N), "rows/op")
}

// BenchmarkPlacementTombstones measures a status on a table of the
// community's size by how many tombstones the hub knows: none; about what
// it knew in December 2026, when it kept only the last frame of each
// node's list; what the nodes held then, seventy thousand on three
// servers each for the old copies of a conversion; and as many records
// of purges, whose objects have no share left. Run it with
//
//	go test -run '^$' -bench PlacementTombstones -benchtime 3x ./internal/collector
func BenchmarkPlacementTombstones(b *testing.B) {
	p, alive := largeTable(b, 150829)
	enc := manifest.Encoding{K: 2, N: 4}
	now := time.Now()
	for _, c := range []struct {
		n      int
		purged bool
	}{{0, false}, {1500, false}, {70000, false}, {70000, true}} {
		if _, err := p.db.Exec(`DELETE FROM tombstones`); err != nil {
			b.Fatal(err)
		}
		// Each object's first three shares' holders say it is deleted, as
		// the servers of an object an owner's cleanup reached do. A purged
		// one is under an index no share is left under.
		si, name := "si", fmt.Sprint(c.n, " tombstones")
		if c.purged {
			si, name = "randomblob(16)", fmt.Sprint(c.n, " records of purges")
		}
		if _, err := p.db.Exec(`INSERT INTO tombstones (device, si, owner, dhash, purged)
			SELECT device, `+si+`, owner, dhash, ? FROM shares WHERE n < 3 AND si IN (SELECT si FROM shares WHERE n = 0 ORDER BY si LIMIT ?)`, c.purged, c.n/3); err != nil {
			b.Fatal(err)
		}
		b.Run(name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				p.last = nil
				if _, _, err := p.compute(now, alive, len(alive), enc, nil); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
