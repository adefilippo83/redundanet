package collector

import (
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// surplusObjects is the community's objects in December 2026, as the
// surplus rule sees them: 150,000 placed 2-of-4 objects over six storage
// servers, of which 80 hold a surplus copy no holder would give up, one
// server holding two share numbers, and 20 one a holder would.
func surplusObjects(devs []identity.Key) []Object {
	var out []Object
	holders := func(layout ...[]uint8) map[identity.Key][]uint8 {
		h := map[identity.Key][]uint8{}
		for i, shares := range layout {
			if len(shares) > 0 {
				h[devs[i]] = shares
			}
		}
		return h
	}
	for i := 0; i < 150000; i++ {
		var o Object
		o.StorageIndex[0], o.StorageIndex[1], o.StorageIndex[2] = byte(i), byte(i>>8), byte(i>>16)
		o.K, o.N, o.Placed, o.Readable, o.Target = 2, 4, true, true, 4
		switch {
		case i < 80: // pc-redundanet [0 2], ptlug-1 [1 3], falcon-1 [1], falcon [3]
			o.Holders, o.Surplus = holders([]uint8{0, 2}, []uint8{1, 3}, []uint8{1}, []uint8{3}), 2
		case i < 100: // one copy too many of 1 and of 3, over six servers
			o.Holders, o.Surplus = holders([]uint8{0}, []uint8{2}, []uint8{3, 2}, []uint8{1}, []uint8{1}, []uint8{3}), 3
		default:
			o.Holders = holders([]uint8{0}, []uint8{1}, []uint8{2}, []uint8{3})
		}
		o.Spread = len(o.Holders)
		out = append(out, o)
	}
	return out
}

// BenchmarkSurplusHints measures the hub's surplus pass of one scheduler
// tick over the community's objects; hints/op is how many it sends. Run
// it with
//
//	go test -run '^$' -bench SurplusHints ./internal/collector
func BenchmarkSurplusHints(b *testing.B) {
	var devs []identity.Key
	m := &manifest.Manifest{Revision: 1, Network: manifest.Network{Name: "demo", Encoding: manifest.Encoding{K: 2, N: 4}}}
	for i := 0; i < 6; i++ {
		d := key(byte(30 + i))
		devs = append(devs, d)
		m.Storage = append(m.Storage, manifest.StorageDevice{Member: "alice", Device: d, Name: fmt.Sprint("s", i)})
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c, err := New(Config{Device: hubKey, Manifest: func() *manifest.Manifest { return m }, Started: now, Now: func() time.Time { return now }, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		b.Fatal(err)
	}
	defer c.Close()
	sent := 0
	c.SetSend(func(identity.Key, byte, any) error { sent++; return nil })
	objects := surplusObjects(devs)
	in := planInput{now: now, objects: objects, servers: len(devs), listed: len(devs), targets: map[identity.Key]*target{}, running: map[objectKey]bool{}}
	in.settled = map[identity.Key]bool{} // every server on the list for long, as on a network that has run
	for _, d := range devs {
		in.targets[d] = &target{dev: d, room: 1 << 40}
		in.settled[d] = true
	}
	for _, hourly := range []bool{true, false} {
		name := "a tick in the same hour"
		if hourly {
			name = "the hourly look"
		}
		b.Run(name, func(b *testing.B) {
			sent = 0
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				c.mu.Lock()
				if hourly {
					c.rep.hinted = map[objectKey]time.Time{} // every tick an hour on
				}
				c.hintSurplus(now, objects, in)
				c.mu.Unlock()
			}
			b.ReportMetric(float64(sent)/float64(b.N), "hints/op")
		})
	}
}
