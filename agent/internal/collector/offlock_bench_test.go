package collector

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// BenchmarkHeartbeatWhileTheTableIsRead measures the longest a device's
// heartbeat waits for the collector while the hub computes a status or
// runs a tick, on a table that changed: the reading of the table under
// the collector's lock, as it was until agent 3.0.73, and the status and
// the tick as they are, with the table read off the lock. The table is
// largeTable's, of the community's size, or of RN3_OBJECTS objects. Run
// it with
//
//	RN3_OBJECTS=1000000 go test -run '^$' -bench HeartbeatWhile -benchtime 3x ./internal/collector
func BenchmarkHeartbeatWhileTheTableIsRead(b *testing.B) {
	objects := 150829
	if s := os.Getenv("RN3_OBJECTS"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			b.Fatalf("RN3_OBJECTS: %q", s)
		}
		objects = n
	}
	signer, err := identity.NewDeviceKey()
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now()
	m := &manifest.Manifest{Revision: 1, Network: manifest.Network{Name: "large", RepairAfterHours: 72, Encoding: manifest.Encoding{K: 2, N: 4}},
		Hubs: []manifest.Hub{{Name: "hub", Key: signer.ID()}}, Members: []manifest.Member{{Name: "alice", Key: alice, ContributionGB: 100, Status: "active"}}}
	var mu sync.Mutex
	var live hub.Status
	c, err := New(Config{Device: signer.ID(), Signer: signer, Manifest: func() *manifest.Manifest { return m },
		Placement: filepath.Join(b.TempDir(), "placement.sqlite"), Started: now.Add(-time.Hour), Now: time.Now})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = c.Close() })
	c.SetLive(func() hub.Status { mu.Lock(); defer mu.Unlock(); return live })
	c.SetSend(func(identity.Key, byte, any) error { return nil })
	devices := fillLargeTable(b, c.pl, objects)
	census := wire.Census{Roles: []string{identity.RoleStorage}, Worker: true, Storage: &wire.CensusStorage{FreeBytes: 100 << 30, TotalBytes: 200 << 30, State: "ok", Floor: 10 << 30}}
	for _, d := range devices {
		m.Storage = append(m.Storage, manifest.StorageDevice{Member: "alice", Device: d, Name: d.Short()})
		live.Clients = append(live.Clients, hub.ClientStatus{Device: d.String(), Member: alice.String()})
		c.Record(identity.Peer{Device: d, Member: alice}, "udp", census)
	}
	ctx := context.Background()
	measure := func(b *testing.B, during func()) {
		var sum time.Duration
		for i := 0; i < b.N; i++ {
			c.mu.Lock()
			c.pl.last = nil
			c.mu.Unlock()
			stop, done := make(chan struct{}), make(chan struct{})
			var worst time.Duration
			go func() {
				defer close(done)
				for {
					select {
					case <-stop:
						return
					default:
					}
					began := time.Now()
					c.Record(identity.Peer{Device: devices[0], Member: alice}, "udp", census)
					worst = max(worst, time.Since(began))
					time.Sleep(time.Millisecond)
				}
			}()
			during()
			close(stop)
			<-done
			sum += worst
		}
		b.ReportMetric(float64(sum.Microseconds())/float64(b.N)/1000, "ms-longest-wait")
	}
	b.Run("the table read under the lock, as it was", func(b *testing.B) {
		measure(b, func() {
			at := time.Now()
			c.mu.Lock()
			defer c.mu.Unlock()
			alive, servers := c.aliveServers(at, m)
			if _, _, err := c.pl.compute(at, alive, servers, m.Network.Encoding, nil); err != nil {
				b.Fatal(err)
			}
		})
	})
	b.Run("a status", func(b *testing.B) {
		measure(b, func() {
			if st := c.Status(); st.Grid == nil || st.Grid.Objects != objects {
				b.Fatalf("the status: %+v", st.Grid)
			}
		})
	})
	b.Run("a tick", func(b *testing.B) {
		measure(b, func() { c.Schedule(ctx) })
	})
}
