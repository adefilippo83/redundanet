package cleanup

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/transport"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// The exit test of M5's third slice, in process: a real grid of two
// storage servers, a backup from the owner's laptop, an object nothing
// references, the cleanup that tombstones it only past the immunity, a
// pruned snapshot whose objects become garbage, and the servers' purge
// after the window, all on a clock the test moves.

type member struct {
	seed identity.Seed
	key  identity.Key
	dev  *identity.DeviceKey
	cert *identity.SignedCertificate
	tls  *identity.TLSIdentity
}

func deviceOf(t *testing.T, s identity.Seed, roles ...string) *member {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: dev.ID(), Member: s.MemberKey(), Roles: roles, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	tlsID, err := identity.NewTLSIdentity(dev, cert)
	if err != nil {
		t.Fatal(err)
	}
	return &member{seed: s, key: s.MemberKey(), dev: dev, cert: cert, tls: tlsID}
}

type policy struct {
	convK, convN int // the encoding accounted at zero, when set
	m            *manifest.Manifest
	self         identity.Key
}

func (p *policy) Network() string { return "testnet" }
func (p *policy) MemberStatus(k identity.Key) (bool, bool) {
	mem := p.m.MemberByKey(k)
	return mem != nil && mem.Status == "active", false
}
func (p *policy) OwnerCap(identity.Key) int64  { return 1 << 40 }
func (p *policy) IsHub(identity.Key) bool      { return false }
func (p *policy) Device() identity.Key         { return p.self }
func (p *policy) Converting() (int, int, bool) { return p.convK, p.convN, p.convK > 0 }

type grid struct {
	t       *testing.T
	ctx     context.Context
	log     *slog.Logger
	m       *manifest.Manifest
	hub     *hub.Server
	hubKey  identity.Key
	mu      sync.Mutex
	allowed map[identity.Key]bool
	now     time.Time
	stores  []*store.Store
}

func (g *grid) allow(p identity.Peer) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.allowed[p.Device] {
		return errors.New("not admitted")
	}
	return nil
}

func (g *grid) permit(k identity.Key) {
	g.mu.Lock()
	g.allowed[k] = true
	g.mu.Unlock()
}

func (g *grid) clock() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now
}

func (g *grid) advance(d time.Duration) {
	g.mu.Lock()
	g.now = g.now.Add(d)
	g.mu.Unlock()
}

func (g *grid) endpoint(m *member, onStream func(identity.Peer, string, wire.Stream)) *transport.Endpoint {
	t := g.t
	t.Helper()
	g.permit(m.dev.ID())
	cfg := transport.Config{Identity: m.tls, Device: m.dev.ID(), Allow: g.allow, Hubs: []transport.HubAddr{{Key: g.hubKey, UDP: g.hub.UDPAddr().String()}},
		Listen: "127.0.0.1:0", LoopbackCandidates: true, Log: g.log}
	if onStream != nil {
		cfg.OnStream = onStream
	}
	ep, err := transport.Start(g.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ep.Close() })
	return ep
}

// newGrid is a hub, two storage servers of two members, and the first
// member's laptop with a native engine, under a 2-of-4 manifest.
func newGrid(t *testing.T) (*grid, *engine.Native, *member, *localdb.DB) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	g := &grid{t: t, ctx: ctx, allowed: map[identity.Key]bool{}, now: time.Now()}
	g.log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := deviceOf(t, identity.Seed{100}, identity.RoleHub)
	g.permit(h.dev.ID())
	hs, err := hub.Start(ctx, hub.Config{Identity: h.tls, Device: h.dev.ID(), Allow: g.allow, UDP: "127.0.0.1:0", Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	g.hub, g.hubKey = hs, h.dev.ID()
	alice := deviceOf(t, identity.Seed{1}, identity.RoleClient, identity.RoleStorage)
	bob := deviceOf(t, identity.Seed{2}, identity.RoleClient, identity.RoleStorage)
	g.m = &manifest.Manifest{Schema: 3, Revision: 1, Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}, QuotaHeadroom: 2},
		Members: []manifest.Member{{Name: "alice", Key: alice.key, ContributionGB: 100, Status: "active"}, {Name: "bob", Key: bob.key, ContributionGB: 100, Status: "active"}},
		Storage: []manifest.StorageDevice{{Member: "alice", Device: alice.dev.ID(), Name: "a"}, {Member: "bob", Device: bob.dev.ID(), Name: "b"}}}
	for _, m := range []*member{alice, bob} {
		root := filepath.Join(t.TempDir(), "disk")
		_ = os.Mkdir(root, 0o755)
		st, err := store.Open(store.Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "storage-id"), Floor: 1, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		g.stores = append(g.stores, st)
		srv := shareproto.NewServer(st, &policy{m: g.m, self: m.dev.ID()}, g.log)
		g.endpoint(m, srv.Handle)
	}
	laptop := deviceOf(t, alice.seed, identity.RoleClient)
	ep := g.endpoint(laptop, nil)
	for _, s := range g.m.Storage {
		ep.Connect(s.Device)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e, err := engine.New(engine.Config{Network: "testnet", Member: alice.key, Secret: alice.seed.Secret(), Device: laptop.dev, Cert: laptop.cert,
		Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(ep.OpenStream), DB: db, SpoolDir: t.TempDir(), Timeout: 5 * time.Second, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	return g, e, laptop, db
}

// A run over the native engine and real stores, which this package's grid
// is the place for: the files are counted, the bar never goes back, and
// at the end everything that was to be stored is dealt with. That the bar
// moves inside an object is the engine's contract test and the backup's
// own tests on the fake.
func TestBackupProgressOnTheGrid(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	defer cancel()
	src := t.TempDir()
	const small, large = 5000, 3*object.DefaultSegmentSize + 123
	for name, n := range map[string]int{"small.bin": small, "large.bin": large} {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*31 + n)
		}
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func() []backup.Progress {
		t.Helper()
		var seen []backup.Progress
		if _, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}},
			Now: g.clock, Log: g.log, Progress: func(p backup.Progress) { seen = append(seen, p) }}); err != nil {
			t.Fatal(err)
		}
		last := 0
		for _, p := range seen {
			if p.Percent < last || (p.Percent == 100) != (p.Phase == "done") || p.Done > p.Work {
				t.Fatalf("the bar: %d%% after %d%%, %+v", p.Percent, last, p)
			}
			last = p.Percent
		}
		return seen
	}
	seen := run()
	if end := seen[len(seen)-1]; !end.Counted || end.TotalFiles != 2 || end.TotalBytes != small+large || end.Work != small+large || end.Done != end.Work || end.Uploaded < small+large {
		t.Fatalf("the first run: %+v", end)
	}
	// The day after nothing is new: no work, and the bar still ends.
	g.advance(24 * time.Hour)
	seen = run()
	if end := seen[len(seen)-1]; !end.Counted || end.TotalFiles != 2 || end.Work != 0 || end.Done != 0 {
		t.Fatalf("the second run: %+v", end)
	}
}

func TestCleanupOnTheGrid(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	defer cancel()
	src := t.TempDir()
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("keep.bin", bytes.Repeat([]byte("k"), 5000))
	write("gone.bin", bytes.Repeat([]byte("g"), 6000))
	// A day of everything and no calendar buckets: the clock starts today,
	// and a monthly bucket keeps the first snapshot whenever the next one,
	// eight days on, falls in another month, which is the last week of
	// every month.
	retention := snapshot.Retention{Days: 1}
	run := func() *backup.Result {
		t.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}}, Retention: retention, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run()
	// An object nothing references.
	orphan, err := e.Put(ctx, bytes.NewReader(bytes.Repeat([]byte("o"), 7000)), 7000)
	if err != nil {
		t.Fatal(err)
	}
	gone, ok, _ := e.Has(ctx, object.Sum(bytes.Repeat([]byte("g"), 6000)), 6000)
	if !ok {
		t.Fatal("gone.bin's object is not stored")
	}
	cfg := Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log}

	// Within the immunity the orphan is garbage but every server refuses
	// the token; nothing is tombstoned.
	rep, err := Run(ctx, cfg)
	if err != nil || rep.Garbage != 1 || rep.Recent != 1 || rep.Tombstoned != 0 || rep.RootsAnswered != 2 || rep.Roots != 1 {
		t.Fatalf("within the immunity: %+v %v", rep, err)
	}
	// Past it, the orphan goes; the backup's objects stay.
	g.advance(8 * 24 * time.Hour)
	rep, err = Run(ctx, cfg)
	if err != nil || rep.Garbage != 1 || rep.Tombstoned != 1 {
		t.Fatalf("past the immunity: %+v %v", rep, err)
	}
	if h, _ := e.Check(ctx, orphan); !h.Tombstoned || h.Readable {
		t.Fatalf("the orphan after cleanup: %+v", h)
	}
	if h, _ := e.Check(ctx, gone); !h.Placed {
		t.Fatalf("a referenced object after cleanup: %+v", h)
	}
	// The owner still reads it within the window.
	var out bytes.Buffer
	if err := e.Get(ctx, orphan, &out, nil); err != nil || out.Len() != 7000 {
		t.Fatalf("the owner's read of a tombstoned object: %v", err)
	}

	// gone.bin is deleted and, days later, its snapshot is pruned: its
	// object, the old directory and the old index become garbage.
	if err := os.Remove(filepath.Join(src, "gone.bin")); err != nil {
		t.Fatal(err)
	}
	run()
	g.advance(8 * 24 * time.Hour)
	run()
	rep, err = Run(ctx, cfg)
	if err != nil {
		t.Fatalf("after the prune: %+v %v", rep, err)
	}
	if h, _ := e.Check(ctx, gone); !h.Tombstoned {
		t.Fatalf("gone.bin's object after the prune and cleanup: %+v (report %+v)", h, rep)
	}
	if rep.Reachable < 3 || rep.Tombstoned < 1 {
		t.Fatalf("report after the prune: %+v", rep)
	}

	// The servers purge after the window: the shares go, the record
	// stays, the owner's read fails, and the census says purged.
	g.advance(31 * 24 * time.Hour)
	for _, st := range g.stores {
		if n, err := st.PurgeTombstones(); err != nil || n < 2 {
			t.Fatalf("purge: %d %v", n, err)
		}
	}
	if err := e.Get(ctx, orphan, &out, nil); !errors.Is(err, engine.ErrNotReadable) {
		t.Fatalf("read after the purge: %v", err)
	}
	d, _ := g.stores[0].Census(0)
	purged := 0
	for _, tb := range d.Tombstones {
		if tb.Purged {
			purged++
		}
	}
	if purged < 2 {
		t.Fatalf("census after the purge: %+v", d.Tombstones)
	}
	// What the roots reference still reads.
	if h, _ := e.Check(ctx, orphanOrKeep(t, e, ctx)); !h.Placed {
		t.Fatalf("keep.bin after everything: %+v", h)
	}
}

// On real servers: an object a snapshot references and a cleanup that
// did not see it deleted, as one on another device does while a backup
// run has not published yet, comes back with the next cleanup. One that
// was purged does not, and the cleanup says it is missing.
func TestCleanupBringsBackOnTheGrid(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	defer cancel()
	src := t.TempDir()
	lostBytes := bytes.Repeat([]byte("l"), 6000)
	for name, b := range map[string][]byte{"keep.bin": bytes.Repeat([]byte("k"), 5000), "lost.bin": lostBytes} {
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}},
		Retention: snapshot.Retention{Days: 1}, Now: g.clock, Log: g.log}); err != nil {
		t.Fatal(err)
	}
	keep := orphanOrKeep(t, e, ctx)
	lost, ok, err := e.Has(ctx, object.Sum(lostBytes), int64(len(lostBytes)))
	if err != nil || !ok {
		t.Fatalf("lost.bin's object: %v %v", ok, err)
	}

	g.advance(8 * 24 * time.Hour)
	if _, err := e.DeleteByIndex(ctx, keep.Key.StorageIndex(), keep.DescriptorHash); err != nil {
		t.Fatal(err)
	}
	if h, _ := e.Check(ctx, keep); !h.Tombstoned {
		t.Fatalf("keep.bin's object after the token: %+v", h)
	}
	cfg := Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log}
	rep, err := Run(ctx, cfg)
	if err != nil || rep.UnderToken != 1 || rep.BroughtBack != 1 || rep.Garbage != 0 || rep.Missing != 0 {
		t.Fatalf("the cleanup after the token: %+v %v", rep, err)
	}
	if h, _ := e.Check(ctx, keep); h.Tombstoned || !h.Placed {
		t.Fatalf("keep.bin's object after the cleanup: %+v", h)
	}

	if _, err := e.DeleteByIndex(ctx, lost.Key.StorageIndex(), lost.DescriptorHash); err != nil {
		t.Fatal(err)
	}
	g.advance(31 * 24 * time.Hour)
	for _, st := range g.stores {
		if _, err := st.PurgeTombstones(); err != nil {
			t.Fatal(err)
		}
	}
	rep, err = Run(ctx, cfg)
	if err != nil || rep.Missing != 1 || rep.UnderToken != 0 || rep.BroughtBack != 0 {
		t.Fatalf("the cleanup after the purge: %+v %v", rep, err)
	}
}

// On real servers the restore test does it too, from what the read found:
// the file reads back, the test passes, the object comes back.
func TestTheRestoreTestBringsBackOnTheGrid(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 2*time.Minute)
	defer cancel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "keep.bin"), bytes.Repeat([]byte("k"), 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}},
		Retention: snapshot.Retention{Days: 1}, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	keep := orphanOrKeep(t, e, ctx)
	g.advance(8 * 24 * time.Hour)
	if _, err := e.DeleteByIndex(ctx, keep.Key.StorageIndex(), keep.DescriptorHash); err != nil {
		t.Fatal(err)
	}
	v, err := restore.Verify(ctx, e, &res.Snapshot, 5, g.clock())
	if err != nil || len(v.Failed) != 0 || v.Verified != 1 || v.UnderToken != 1 || v.BroughtBack != 1 {
		t.Fatalf("the restore test: %+v %v", v, err)
	}
	if h, _ := e.Check(ctx, keep); h.Tombstoned || !h.Placed {
		t.Fatalf("keep.bin's object after the test: %+v", h)
	}
}

func orphanOrKeep(t *testing.T, e *engine.Native, ctx context.Context) object.ReadCap {
	t.Helper()
	rc, ok, err := e.Has(ctx, object.Sum(bytes.Repeat([]byte("k"), 5000)), 5000)
	if err != nil || !ok {
		t.Fatalf("keep.bin's object: %v %v", ok, err)
	}
	return rc
}
