package collector

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A network of the size of the community's, made up: seven storage
// devices of five members, 2-of-4, as many objects as asked for and a
// quarter as many again that are deleted. It is what the page's speed is
// measured on, and what TestPageAtScale renders for working on its look.
type scale struct {
	w       *world
	m       *manifest.Manifest
	servers []identity.Key
	members []identity.Key
}

func newScale(t testing.TB, objects int) *scale {
	t.Helper()
	s := &scale{}
	names := []string{"north", "south", "east", "west", "middle", "reader"}
	give := []int{1800, 1000, 500, 500, 500, 0}
	m := &manifest.Manifest{Revision: 20, Network: manifest.Network{Name: "trial", RepairAfterHours: 72, Encoding: manifest.Encoding{K: 2, N: 4}},
		Hubs: []manifest.Hub{{Name: "hub-one", Key: hubKey}, {Name: "hub-two", Key: key(8), Status: "https://hub-two.example/"}}}
	for i, n := range names {
		k := key(byte(20 + i))
		s.members = append(s.members, k)
		alloc := 400
		m.Members = append(m.Members, manifest.Member{Name: n, Key: k, ContributionGB: give[i], AllocationGB: &alloc, Status: "active"})
	}
	for i, d := range []struct {
		member int
		name   string
	}{{0, "north-1"}, {0, "north-2"}, {1, "south-1"}, {1, "south-2"}, {2, "east-1"}, {3, "west-1"}, {4, "middle-1"}} {
		k := key(byte(40 + i))
		s.servers = append(s.servers, k)
		m.Storage = append(m.Storage, manifest.StorageDevice{Member: names[d.member], Device: k, Name: d.name})
	}
	s.m = m
	w := &world{now: time.Date(2026, 9, 29, 0, 0, 0, 0, time.UTC)}
	dir := t.TempDir()
	c, err := New(Config{Device: hubKey, Manifest: func() *manifest.Manifest { return m }, Placement: filepath.Join(dir, "placement.sqlite"),
		History: filepath.Join(dir, "history.sqlite"), Version: "3.0.94",
		Started: w.now, Now: func() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }})
	if err != nil {
		t.Fatal(err)
	}
	c.SetLive(func() hub.Status { w.mu.Lock(); defer w.mu.Unlock(); return w.live })
	w.c = c
	t.Cleanup(func() { _ = c.Close() })
	s.w = w

	// Every object on four of the seven servers, the four moving round
	// with the object's number; every fifth is deleted. The lists go in
	// as a node sends them: in chunks.
	lists := make([][]wire.ShareEntry, len(s.servers))
	stones := make([][]wire.TombstoneEntry, len(s.servers))
	total := objects + objects/4
	for i := 0; i < total; i++ {
		owner := s.members[i%5]
		var si [16]byte
		binary.BigEndian.PutUint64(si[:], uint64(i)+1)
		for n := 0; n < 4; n++ {
			at := (i + n*(1+i%2)) % len(s.servers)
			if i%2 == 1 && n == 3 {
				at = (i + 5) % len(s.servers) // keep the four apart: 0, 2, 4 and 5 from i
			}
			e := wire.ShareEntry{StorageIndex: si, Number: uint8(n), Owner: owner, Size: 2_300_000, K: 2, N: 4}
			copy(e.DescriptorHash[:], si[:])
			lists[at] = append(lists[at], e)
			if i >= objects {
				ts := wire.TombstoneEntry{Owner: owner, StorageIndex: si}
				copy(ts.DescriptorHash[:], si[:])
				stones[at] = append(stones[at], ts)
			}
		}
	}
	for i, dev := range s.servers {
		peer := identity.Peer{Device: dev, Member: s.members[i%5]}
		const chunk = 20000
		for from := 0; from < len(lists[i]); from += chunk {
			to := min(from+chunk, len(lists[i]))
			sc := &wire.ShareCensus{Since: 0, Generation: 1, Added: lists[i][from:to], More: to < len(lists[i])}
			if !sc.More {
				sc.Tombstones = stones[i]
			}
			c.RecordShares(peer, sc)
		}
	}
	s.beat(nil)
	return s
}

// beat records a heartbeat of every server but the ones away, and has the
// hub hold a channel to them.
func (s *scale) beat(away map[int]bool) {
	var live hub.Status
	now := s.w.c.cfg.Now()
	for i, dev := range s.servers {
		if away[i] {
			continue
		}
		live.Clients = append(live.Clients, hub.ClientStatus{Device: dev.String(), Carrier: "udp", Since: now.Add(-time.Hour)})
		var peers []wire.CensusPeer
		for j, other := range s.servers {
			if j != i && !away[j] {
				peers = append(peers, wire.CensusPeer{Device: other, Direct: (i+j)%5 != 0, Relay: true})
			}
		}
		checked := &wire.CensusChecked{Shares: uint64(120000 - 9000*i), Days: 30}
		cs := wire.Census{Version: "3.0.94", Uptime: 86400 * 3, OS: "linux/arm64", Roles: []string{identity.RoleStorage, identity.RoleKeyless}, Manifest: 20, Peers: peers,
			Storage: &wire.CensusStorage{FreeBytes: uint64(380+60*i) * 1e9, TotalBytes: uint64(500+80*i) * 1e9, State: "ok", Shares: 132000, Bytes: 123e9,
				Verified: now.Add(-20 * 24 * time.Hour), Checked: checked}}
		if i < 4 {
			cs.Roles = []string{identity.RoleClient, identity.RoleStorage}
			cs.Backup = &wire.CensusBackup{LastBackup: now.Add(-3 * time.Hour), LastVerify: now.Add(-48 * time.Hour), VerifyOK: true, VerifyStreak: 2 + i}
		}
		s.w.c.Record(identity.Peer{Device: dev, Member: s.members[i%5]}, "udp", cs)
	}
	s.w.setLive(live)
}

// Run with REDUNDANET_PAGE_TRIAL=DIR: ninety days of a network of the
// community's size, with a few devices away for a while, written as the
// four answers the hub gives, and what each cost.
func TestPageAtScale(t *testing.T) {
	dir := os.Getenv("REDUNDANET_PAGE_TRIAL")
	if dir == "" {
		t.Skip("set REDUNDANET_PAGE_TRIAL=DIR to render ninety days of a network of the community's size into DIR")
	}
	began := time.Now()
	s := newScale(t, 186000)
	t.Logf("the table was filled in %v", time.Since(began).Round(time.Millisecond))
	// The first status reads every share of the table and counts what
	// every object can lose; the hub does that off its listener, and
	// again only after a share list changed the table.
	began = time.Now()
	if st := s.w.c.Status(); st.Grid == nil || st.Grid.Spare["2"] != 186000 {
		t.Fatalf("the grid: %+v", st.Grid)
	}
	t.Logf("the first status, which reads the table: %v", time.Since(began).Round(time.Millisecond))
	// A sample every two hours for ninety days: the days and the events
	// are those of a hub that sampled every five minutes, twenty-four
	// times thinner.
	defer func(d time.Duration) { sampleEvery = d }(sampleEvery)
	sampleEvery = 2 * time.Hour
	for step := 0; step < 90*12; step++ {
		day := step / 12
		away := map[int]bool{}
		if day == 31 && step%12 >= 4 && step%12 < 7 {
			away[4] = true // east-1, six hours
		}
		if day >= 58 && day < 61 {
			away[6] = true // middle-1, three days
		}
		if day == 77 && step%12 == 9 {
			away[1] = true // north-2, one sample
		}
		s.w.advance(2 * time.Hour)
		s.beat(away)
		s.w.c.Sample()
	}
	began = time.Now()
	st := s.w.c.Status()
	first := time.Since(began)
	began = time.Now()
	st = s.w.c.Status()
	again := time.Since(began)
	began = time.Now()
	hist, err := s.w.c.hist.read(st)
	if err != nil {
		t.Fatal(err)
	}
	read := time.Since(began)
	began = time.Now()
	page, err := s.w.c.renderWith(st, hist)
	if err != nil {
		t.Fatal(err)
	}
	rendered := time.Since(began)
	t.Logf("a status of a table that did not change: %v; the next: %v; the history read: %v; the page rendered: %v",
		first.Round(time.Millisecond), again.Round(time.Millisecond), read.Round(time.Microsecond), rendered.Round(time.Microsecond))
	// What a request costs once that is done.
	h := s.w.c.Handler()
	for _, path := range []string{"/", "/status.json", "/history.json", "/metrics"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Accept-Encoding", "gzip, br")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Header().Get("Content-Encoding") != "gzip" {
			t.Fatalf("%s: %d, encoded %q", path, rec.Code, rec.Header().Get("Content-Encoding"))
		}
		sent := rec.Body.Len()
		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		began = time.Now()
		const n = 2000
		for i := 0; i < n; i++ {
			h.ServeHTTP(httptest.NewRecorder(), req)
		}
		t.Logf("%-14s %6d bytes, %5d sent, %v a request", path, len(plain), sent, (time.Since(began) / n).Round(time.Microsecond))
		name := map[string]string{"/": "page.html", "/status.json": "status.json", "/history.json": "history.json", "/metrics": "metrics.txt"}[path]
		if err := os.WriteFile(filepath.Join(dir, name), plain, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = page
}

// The counts of what the objects can lose are made once for a reading of
// the table, in one pass over the objects.
func BenchmarkSafetyCounts(b *testing.B) {
	s := newScale(b, 186000)
	objects, _, err := s.w.c.Objects()
	if err != nil {
		b.Fatal(err)
	}
	members := map[identity.Key]string{}
	for _, d := range s.m.Storage {
		members[d.Device] = d.Member
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		countSafety(objects, members)
	}
}
