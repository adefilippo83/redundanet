package jobs

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A run as long as the immunity a server gives a fresh upload is
// followed by a cleanup at once: what another device's cleanup deleted
// under it while no root referenced it is brought back. A shorter one is
// not.
func TestALongRunIsFollowedByACleanup(t *testing.T) {
	for _, c := range []struct {
		name  string
		step  time.Duration // how far the clock moves at each reading
		clean bool
	}{{"a run of minutes", time.Second, false}, {"a run of more than six days", 4 * 24 * time.Hour, true}} {
		t.Run(c.name, func(t *testing.T) {
			var member, device identity.Key
			member[0], device[0] = 1, 2
			var mu sync.Mutex
			now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
			clock := func() time.Time {
				mu.Lock()
				defer mu.Unlock()
				now = now.Add(c.step)
				return now
			}
			dir := t.TempDir()
			db, err := localdb.Open(dir, clock)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			src := filepath.Join(t.TempDir(), "docs")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644); err != nil {
				t.Fatal(err)
			}
			r, err := New(Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device, Now: clock})
			if err != nil {
				t.Fatal(err)
			}
			set := backup.Set{Name: "docs", Folders: []string{src}}
			if err := r.AddSet(set); err != nil {
				t.Fatal(err)
			}
			rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention)
			if rs == nil || rs.LastErr != "" || rs.Last == nil {
				t.Fatalf("run: %+v", rs)
			}
			took := rs.Last.Snapshot.Finished.Sub(rs.Last.Snapshot.Started)
			if long := took >= longRun; long != c.clean {
				t.Fatalf("the run took %v: the test needs it long %v", took, c.clean)
			}
			if got := r.Status().LastCleanup; (got != nil) != c.clean {
				t.Fatalf("cleanup after the run: %+v, want one %v", got, c.clean)
			}
		})
	}
}
