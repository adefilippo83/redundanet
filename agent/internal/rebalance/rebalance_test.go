package rebalance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/collector"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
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

// The exit test of M5's last slice, in process: a backup under 2-of-4,
// the manifest moves to 2-of-3 with a deadline, the owner's device
// converts its snapshots, the hub's conversion bar reaches the end, a
// restore reads the converted snapshot, the next backup reuses the new
// objects, and the old ones are garbage for the cleanup.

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
	g    *grid
	self identity.Key
}

func (p *policy) Network() string { return "testnet" }
func (p *policy) MemberStatus(k identity.Key) (bool, bool) {
	mem := p.g.manifest().MemberByKey(k)
	return mem != nil && mem.Status == "active", false
}
func (p *policy) OwnerCap(identity.Key) int64 { return 1 << 40 }
func (p *policy) IsHub(identity.Key) bool     { return false }
func (p *policy) Device() identity.Key        { return p.self }
func (p *policy) Converting() (int, int, bool) {
	e, ok := p.g.manifest().Converting(p.g.clock())
	return e.K, e.N, ok
}

type grid struct {
	t       *testing.T
	ctx     context.Context
	log     *slog.Logger
	hub     *hub.Server
	hubKey  identity.Key
	col     *collector.Collector
	mu      sync.Mutex
	m       *manifest.Manifest
	allowed map[identity.Key]bool
	now     time.Time
	stores  []*store.Store
}

func (g *grid) manifest() *manifest.Manifest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.m
}

func (g *grid) setManifest(m *manifest.Manifest) {
	g.mu.Lock()
	g.m = m
	g.mu.Unlock()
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

func shareCensus(st *store.Store) func(since uint64, frame func(*wire.ShareCensus) error) (uint64, error) {
	return func(since uint64, frame func(*wire.ShareCensus) error) (uint64, error) {
		if since > 0 {
			if gen, err := st.Generation(); err != nil || gen == since {
				return since, err
			}
		}
		d, err := st.Census(since)
		if err != nil {
			return since, err
		}
		out := &wire.ShareCensus{Since: d.Since, Generation: d.Generation, Added: []wire.ShareEntry{}, Removed: []wire.ShareKey{}, Tombstones: []wire.TombstoneEntry{}}
		for _, e := range d.Added {
			out.Added = append(out.Added, wire.ShareEntry{StorageIndex: e.StorageIndex, Number: e.Number, Owner: e.Owner, Size: e.Size, K: e.K, N: e.N, DescriptorHash: e.DescriptorHash})
		}
		for _, k := range d.Removed {
			out.Removed = append(out.Removed, wire.ShareKey{StorageIndex: k.StorageIndex, Number: k.Number})
		}
		return d.Generation, frame(out)
	}
}

func (g *grid) endpoint(m *member, onStream func(identity.Peer, string, wire.Stream), st *store.Store) *transport.Endpoint {
	t := g.t
	t.Helper()
	g.permit(m.dev.ID())
	cfg := transport.Config{Identity: m.tls, Device: m.dev.ID(), Allow: g.allow, Hubs: []transport.HubAddr{{Key: g.hubKey, UDP: g.hub.UDPAddr().String()}},
		Listen: "127.0.0.1:0", LoopbackCandidates: true, Log: g.log}
	if onStream != nil {
		cfg.OnStream = onStream
		cfg.Census = func() wire.Census {
			return wire.Census{Roles: []string{identity.RoleStorage}, Storage: &wire.CensusStorage{FreeBytes: 100 << 30, TotalBytes: 200 << 30, State: "ok", Floor: 1}}
		}
		cfg.ShareCensus = shareCensus(st)
	}
	ep, err := transport.Start(g.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ep.Close() })
	return ep
}

// newGrid is a hub with a collector, two storage servers of two members,
// and the first member's laptop with a native engine, under 2-of-4.
func newGrid(t *testing.T) (*grid, *engine.Native, *member, *localdb.DB) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	g := &grid{t: t, ctx: ctx, allowed: map[identity.Key]bool{}, now: time.Now()}
	g.log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	h := deviceOf(t, identity.Seed{100}, identity.RoleHub)
	g.permit(h.dev.ID())
	g.hubKey = h.dev.ID()
	alice := deviceOf(t, identity.Seed{1}, identity.RoleClient, identity.RoleStorage)
	bob := deviceOf(t, identity.Seed{2}, identity.RoleClient, identity.RoleStorage)
	g.m = &manifest.Manifest{Schema: 3, Revision: 1, Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}, QuotaHeadroom: 2, RepairAfterHours: 72},
		Hubs:    []manifest.Hub{{Name: "hub", Key: h.dev.ID()}},
		Members: []manifest.Member{{Name: "alice", Key: alice.key, ContributionGB: 100, Status: "active"}, {Name: "bob", Key: bob.key, ContributionGB: 100, Status: "active"}},
		Storage: []manifest.StorageDevice{{Member: "alice", Device: alice.dev.ID(), Name: "a"}, {Member: "bob", Device: bob.dev.ID(), Name: "b"}}}
	col, err := collector.New(collector.Config{Device: h.dev.ID(), Manifest: g.manifest, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = col.Close() })
	hs, err := hub.Start(ctx, hub.Config{Identity: h.tls, Device: h.dev.ID(), Allow: g.allow, UDP: "127.0.0.1:0", OnCensus: col.Record, OnShares: col.RecordShares, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	col.SetLive(hs.Status)
	g.hub, g.col = hs, col
	for _, m := range []*member{alice, bob} {
		root := filepath.Join(t.TempDir(), "disk")
		_ = os.Mkdir(root, 0o755)
		st, err := store.Open(store.Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "storage-id"), Floor: 1, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		g.stores = append(g.stores, st)
		srv := shareproto.NewServer(st, &policy{g: g, self: m.dev.ID()}, g.log)
		g.endpoint(m, srv.Handle, st)
	}
	laptop := deviceOf(t, alice.seed, identity.RoleClient)
	ep := g.endpoint(laptop, nil, nil)
	for _, s := range g.m.Storage {
		ep.Connect(s.Device)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e, err := engine.New(engine.Config{Network: "testnet", Member: alice.key, Secret: alice.seed.Secret(), Device: laptop.dev, Cert: laptop.cert,
		Manifest: g.manifest, Client: shareproto.NewClient(ep.OpenStream), DB: db, SpoolDir: t.TempDir(), Timeout: 5 * time.Second, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	return g, e, laptop, db
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestConversionOnTheGrid(t *testing.T) {
	restoreTiming := transport.SetCensusTiming(500*time.Millisecond, 200*time.Millisecond)
	defer restoreTiming()
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Minute)
	defer cancel()
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	files := map[string][]byte{"a.bin": bytes.Repeat([]byte("a"), 5000), "sub/b.bin": bytes.Repeat([]byte("b"), 70000), "sub/c.txt": []byte("tiny")}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func() *backup.Result {
		t.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}}, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	run()
	// A second, identical snapshot: it shares every object with the first,
	// so the conversion must touch each once.
	g.mu.Lock()
	g.now = g.now.Add(time.Hour)
	g.mu.Unlock()
	run()
	conv := func() *collector.Conversion {
		_, grid, err := g.col.Objects()
		if err != nil || grid == nil {
			return nil
		}
		return grid.Conversion
	}
	// Nothing to do without a transition.
	cfg := Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Now: g.clock, Log: g.log}
	st, err := Run(ctx, cfg)
	if err != nil || !st.Nothing {
		t.Fatalf("without a transition: %+v %v", st, err)
	}
	// The manifest moves to 2-of-3 with a deadline; the hub sees every
	// object under the old encoding.
	m2 := *g.manifest()
	m2.Network.Encoding = manifest.Encoding{K: 2, N: 3}
	m2.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 4}, To: manifest.Encoding{K: 2, N: 3}, Deadline: g.clock().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02")}
	g.setManifest(&m2)
	// The table holds seven objects once both servers have reported:
	// a.bin, sub/b.bin, two directories, the top, and the two indexes.
	eventually(t, 30*time.Second, "the hub to see the old encoding", func() bool {
		c := conv()
		return c != nil && c.Objects == 7 && c.Converted == 0
	})
	before := conv()
	// The owner converts: every object the snapshot references, the
	// directories and the index.
	st, err = Run(ctx, cfg)
	if err != nil || st.Nothing || st.Done != 2 || st.Snapshots != 2 || st.Objects == 0 || st.From != "2-of-4" || st.To != "2-of-3" {
		t.Fatalf("conversion: %+v %v", st, err)
	}
	// a.bin, sub/b.bin, the sub and folder directories, the top directory:
	// five objects in the walk, each once although two snapshots share
	// them; the index is published beside them.
	if st.Objects != 5 {
		t.Fatalf("%d objects re-encoded, want 5", st.Objects)
	}
	// The hub's bar reaches the end: as many converted as the old count,
	// and the old ones still there until the cleanup.
	// Seven new objects: the five of the walk and an index published after
	// each snapshot, so progress is durable. The old seven stay until the
	// cleanup.
	deadline := time.Now().Add(30 * time.Second)
	for {
		c := conv()
		if c != nil && c.Converted == 7 && c.Objects == before.Objects+7 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the conversion bar did not reach the end: before %+v, now %+v", before, c)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// A restore reads the converted snapshot.
	l, err := restore.List(ctx, e, laptop.key)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil || len(l.Devices[0].Index.Snapshots) != 2 {
		t.Fatalf("listing after conversion: %+v %v", l, err)
	}
	snap := l.Devices[0].Index.Snapshots[1]
	if d, err := e.Describe(ctx, mustCap(t, snap.Top)); err != nil || d.N != 3 {
		t.Fatalf("the top directory after conversion: %+v %v", d, err)
	}
	target := t.TempDir()
	rep, err := restore.Restore(ctx, e, &snap, nil, target, restore.Options{})
	if err != nil || rep.Files != 3 {
		t.Fatalf("restore after conversion: %+v %v", rep, err)
	}
	restored := map[string][]byte{}
	_ = filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			restored[filepath.Base(p)] = b
		}
		return nil
	})
	for name, b := range files {
		if got, ok := restored[filepath.Base(name)]; !ok || !bytes.Equal(got, b) {
			t.Fatalf("restored %s: present %v, same %v", name, ok, bytes.Equal(got, b))
		}
	}
	// Running again converts nothing: the scan rows carry the new
	// capabilities, so the next backup reuses them and references nothing old.
	if st, err := Run(ctx, cfg); err != nil || st.Objects != 0 {
		t.Fatalf("second run: %+v %v", st, err)
	}
	res := run()
	if res.Snapshot.Uploaded != 0 {
		t.Fatalf("the backup after conversion uploaded %d bytes", res.Snapshot.Uploaded)
	}
	if st, err := Run(ctx, cfg); err != nil || st.Objects != 0 {
		t.Fatalf("after the next backup: %+v %v", st, err)
	}
	// The old objects are garbage for the cleanup once past the immunity,
	// and so are the two indexes the conversion published, replaced by the
	// next backup's.
	g.mu.Lock()
	g.now = g.now.Add(8 * 24 * time.Hour)
	g.mu.Unlock()
	crep, err := cleanup.Run(ctx, cleanup.Config{Grid: e, Member: laptop.key, Now: g.clock, Log: g.log, Force: true})
	if err != nil || crep.Tombstoned != before.Objects+2 || crep.Reachable != 6 {
		t.Fatalf("cleanup after conversion: %+v %v (old objects %d)", crep, err, before.Objects)
	}
}

// flaky is a grid whose reads fail when fail says so; it counts the
// reads by the size of what was asked for.
type flaky struct {
	Grid
	mu   sync.Mutex
	fail func(size uint64, nth int) error
	gets map[uint64]int
}

func (f *flaky) Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *engine.Range) error {
	f.mu.Lock()
	f.gets[rc.Size]++
	nth := f.gets[rc.Size]
	f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(rc.Size, nth); err != nil {
			// Half an object first, as a read that broke midway leaves it.
			_, _ = w.Write([]byte("left over by the failed read"))
			return err
		}
	}
	return f.Grid.Get(ctx, rc, w, rng)
}

// A run that stopped inside a snapshot stored some of its objects. The
// next run finds them by their content and does not read them again, and
// a read that fails once is tried again instead of ending the run.
func TestAStoppedConversionDoesNotReadAgainWhatItStored(t *testing.T) {
	old := readPauses
	readPauses = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { readPauses = old }()
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Minute)
	defer cancel()
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	const small, large = 5000, 70000
	files := map[string][]byte{"a.bin": bytes.Repeat([]byte("a"), small), "sub/b.bin": bytes.Repeat([]byte("b"), large)}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Set: backup.Set{Name: "home", Folders: []string{src}}, Now: g.clock, Log: g.log}); err != nil {
		t.Fatal(err)
	}
	m2 := *g.manifest()
	m2.Network.Encoding = manifest.Encoding{K: 2, N: 3}
	m2.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 4}, To: manifest.Encoding{K: 2, N: 3}, Deadline: g.clock().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02")}
	g.setManifest(&m2)

	// The first run converts a.bin and cannot read sub/b.bin, however often
	// it tries: it stops inside the snapshot and publishes nothing.
	gone := errors.New("the servers are out of reach")
	f1 := &flaky{Grid: e, gets: map[uint64]int{}, fail: func(size uint64, _ int) error {
		if size == large {
			return gone
		}
		return nil
	}}
	cfg := Config{Grid: f1, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Now: g.clock, Log: g.log}
	st, err := Run(ctx, cfg)
	if !errors.Is(err, gone) || st.Done != 0 || st.Objects != 1 {
		t.Fatalf("the run that stops: %+v %v", st, err)
	}
	if f1.gets[small] != 1 || f1.gets[large] != 1+len(readPauses) {
		t.Fatalf("reads in the run that stops: %v, want a.bin once and sub/b.bin %d times", f1.gets, 1+len(readPauses))
	}

	// The second run does not read a.bin again, and gets past one failed
	// read of sub/b.bin without what that read left behind.
	f2 := &flaky{Grid: e, gets: map[uint64]int{}, fail: func(size uint64, nth int) error {
		if size == large && nth == 1 {
			return gone
		}
		return nil
	}}
	cfg.Grid = f2
	st, err = Run(ctx, cfg)
	if err != nil || st.Done != 1 || st.Found != 1 {
		t.Fatalf("the run that resumes: %+v %v", st, err)
	}
	if f2.gets[small] != 0 || f2.gets[large] != 2 {
		t.Fatalf("reads in the run that resumes: %v, want none of a.bin and two of sub/b.bin", f2.gets)
	}
	// sub/b.bin and the three directories above it; a.bin was found.
	if st.Objects != 4 {
		t.Fatalf("%d objects re-encoded, want 4", st.Objects)
	}
	l, err := restore.List(ctx, e, laptop.key)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil || len(l.Devices[0].Index.Snapshots) != 1 {
		t.Fatalf("listing after conversion: %+v %v", l, err)
	}
	snap := l.Devices[0].Index.Snapshots[0]
	target := t.TempDir()
	rep, err := restore.Restore(ctx, e, &snap, nil, target, restore.Options{})
	if err != nil || rep.Files != 2 {
		t.Fatalf("restore after conversion: %+v %v", rep, err)
	}
	restored := map[string][]byte{}
	_ = filepath.WalkDir(target, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			restored[filepath.Base(p)] = b
		}
		return nil
	})
	for name, b := range files {
		if got, ok := restored[filepath.Base(name)]; !ok || !bytes.Equal(got, b) {
			t.Fatalf("restored %s: present %v, same %v", name, ok, bytes.Equal(got, b))
		}
	}
	// Nothing is left to convert.
	if st, err := Run(ctx, cfg); err != nil || st.Objects != 0 || st.Found != 0 {
		t.Fatalf("a third run: %+v %v", st, err)
	}
}

func mustCap(t *testing.T, s string) object.ReadCap {
	t.Helper()
	rc, err := object.ParseReadCap(s)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// A backup run that publishes while a conversion is between two snapshots
// used to be dropped by the conversion's next root, which carried the
// list the conversion had read when it began. Each rewritten snapshot now
// goes into the index as it is at that moment.
func TestAConversionKeepsABackupPublishedMeanwhile(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Minute)
	defer cancel()
	src := t.TempDir()
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(src, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	later := func() {
		g.mu.Lock()
		g.now = g.now.Add(time.Hour)
		g.mu.Unlock()
	}
	// The one head of the device, as the agent has it.
	hd := head.New(head.Config{Engine: e, Member: laptop.key, Device: laptop.dev.ID(), Now: g.clock, Log: g.log})
	run := func() *backup.Result {
		t.Helper()
		res, err := backup.Run(ctx, backup.Config{Engine: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Head: hd,
			Set: backup.Set{Name: "home", Folders: []string{src}}, Now: g.clock, Log: g.log})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	write("a.bin", bytes.Repeat([]byte("a"), 5000))
	first := run()
	later()
	write("b.bin", bytes.Repeat([]byte("b"), 70000))
	second := run()

	// Another build of the agent left a note in the root.
	ownRoot := func() *engine.Root {
		t.Helper()
		roots, err := e.GetRoots(ctx, laptop.key)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range roots.Views {
			if v.Device == laptop.dev.ID() && v.Root != nil {
				return v.Root
			}
		}
		t.Fatal("the device's root is not there, or does not open")
		return nil
	}
	const note = "what another build keeps here"
	if _, err := e.PutRoot(ctx, engine.Root{WrittenAt: g.clock(), IndexCap: ownRoot().IndexCap, Note: note}); err != nil {
		t.Fatal(err)
	}

	m2 := *g.manifest()
	m2.Network.Encoding = manifest.Encoding{K: 2, N: 3}
	m2.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 4}, To: manifest.Encoding{K: 2, N: 3}, Deadline: g.clock().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02")}
	g.setManifest(&m2)

	// The conversion has published the first snapshot and begins the
	// second: a backup run publishes a third.
	var third *backup.Result
	cfg := Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Head: hd, Now: g.clock, Log: g.log,
		Progress: func(s Status) {
			if third == nil && s.Running && s.Snapshot == second.Snapshot.ID {
				later()
				write("c.bin", bytes.Repeat([]byte("c"), 9000))
				third = run()
			}
		}}
	st, err := Run(ctx, cfg)
	if err != nil || st.Done != 2 || st.Snapshots != 2 {
		t.Fatalf("conversion: %+v %v", st, err)
	}
	if third == nil {
		t.Fatal("no backup ran during the conversion")
	}
	snapshots := func() []snapshot.Snapshot {
		t.Helper()
		l, err := restore.List(ctx, e, laptop.key)
		if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil {
			t.Fatalf("listing: %+v %v", l, err)
		}
		return l.Devices[0].Index.Snapshots
	}
	encodingOf := func(s snapshot.Snapshot) int {
		t.Helper()
		d, err := e.Describe(ctx, mustCap(t, s.Top))
		if err != nil {
			t.Fatalf("the top directory of %s: %v", s.ID, err)
		}
		return int(d.N)
	}
	s := snapshots()
	if len(s) != 3 || s[0].ID != first.Snapshot.ID || s[1].ID != second.Snapshot.ID || s[2].ID != third.Snapshot.ID {
		t.Fatalf("the index after the conversion: %+v", s)
	}
	// The two the conversion walked are under the new encoding, and the
	// one the backup run added is the one that run published.
	if n1, n2 := encodingOf(s[0]), encodingOf(s[1]); n1 != 3 || n2 != 3 {
		t.Fatalf("the converted snapshots are 2-of-%d and 2-of-%d", n1, n2)
	}
	if s[2].Top != third.Snapshot.Top {
		t.Fatalf("the third snapshot is not the run's: %+v", s[2])
	}
	// Two roots by the conversion and one by the backup run, and the note
	// is in the last of them.
	if r := ownRoot(); r.Note != note {
		t.Fatalf("after the conversion the root carries %q", r.Note)
	}
	// The next conversion finds what the third still holds under the old
	// encoding.
	cfg.Progress = nil
	st, err = Run(ctx, cfg)
	if err != nil || st.Done != 3 || st.Snapshots != 3 {
		t.Fatalf("the next conversion: %+v %v", st, err)
	}
	s = snapshots()
	if len(s) != 3 || encodingOf(s[2]) != 3 {
		t.Fatalf("the index after the next conversion: %+v", s)
	}
	if r := ownRoot(); r.Note != note {
		t.Fatalf("after the next conversion the root carries %q", r.Note)
	}
	target := t.TempDir()
	rep, err := restore.Restore(ctx, e, &s[2], nil, target, restore.Options{})
	if err != nil || rep.Files != 3 {
		t.Fatalf("restore of the third snapshot: %+v %v", rep, err)
	}
}

// A bucket is a set of the device, and its snapshots are converted like
// any other: the listings keep their version and every object keeps its
// record, under the new encoding.
func TestAConversionConvertsABucket(t *testing.T) {
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Minute)
	defer cancel()
	put := func(b []byte) string {
		t.Helper()
		rc, err := e.Put(ctx, bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return rc.String()
	}
	listing := func(entries ...snapshot.Entry) string {
		t.Helper()
		b, err := snapshot.NewBucketDirectory(entries).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return put(b)
	}
	named := func(name string, en snapshot.Entry) snapshot.Entry {
		en.Name, en.UTF8 = snapshot.MakeName(name)
		return en
	}
	meta := func(etag string) *snapshot.ObjectMeta {
		return &snapshot.ObjectMeta{ETag: etag, Modified: g.clock().UnixNano(), Type: "application/octet-stream", User: map[string]string{"owner": "mae"}}
	}
	// The bucket "laptop" under 2-of-4: an object in one piece, one in two
	// chunks, one kept in its entry.
	pack := bytes.Repeat([]byte("pack"), 20000)
	c1, c2 := bytes.Repeat([]byte("one"), 30000), bytes.Repeat([]byte("two"), 30000)
	data := listing(
		named("pack-1", snapshot.Entry{Kind: snapshot.KindFile, Size: int64(len(pack)), Cap: put(pack), Object: meta("e1")}),
		named("pack-2", snapshot.Entry{Kind: snapshot.KindFile, Size: int64(len(c1) + len(c2)), Chunks: []string{put(c1), put(c2)}, Object: meta("e2-2")}))
	bucket := listing(
		named("config", snapshot.Entry{Kind: snapshot.KindFile, Size: 5, Inline: []byte("hello"), Object: meta("e3")}),
		named("data", snapshot.Entry{Kind: snapshot.KindDir, Cap: data, Entries: 2, Bytes: int64(len(pack) + len(c1) + len(c2))}))
	top := listing(named("laptop", snapshot.Entry{Kind: snapshot.KindDir, Cap: bucket, Entries: 3}))
	hd := head.New(head.Config{Engine: e, Member: laptop.key, Device: laptop.dev.ID(), Now: g.clock, Log: g.log})
	at := g.clock()
	if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "state-1", Started: at, Finished: at, Set: "s3:laptop", Folders: []string{"laptop"}, Top: top, Files: 3})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	m2 := *g.manifest()
	m2.Network.Encoding = manifest.Encoding{K: 2, N: 3}
	m2.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 4}, To: manifest.Encoding{K: 2, N: 3}, Deadline: g.clock().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02")}
	g.setManifest(&m2)
	st, err := Run(ctx, Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Head: hd, Now: g.clock, Log: g.log})
	// Three listings and three objects were stored again; the object kept
	// in its entry has none.
	if err != nil || st.Done != 1 || st.Snapshots != 1 || st.Objects != 6 {
		t.Fatalf("conversion: %+v %v", st, err)
	}
	x, _, err := hd.Read(ctx)
	if err != nil || len(x.Snapshots) != 1 || x.Snapshots[0].Top == top || x.Snapshots[0].Set != "s3:laptop" {
		t.Fatalf("the index after the conversion: %+v %v", x, err)
	}
	encoding := func(capStr string) int {
		t.Helper()
		d, err := e.Describe(ctx, mustCap(t, capStr))
		if err != nil {
			t.Fatalf("describe: %v", err)
		}
		return int(d.N)
	}
	snap := &x.Snapshots[0]
	if encoding(snap.Top) != 3 {
		t.Fatal("the top is still under the old encoding")
	}
	// Every listing is still a bucket's, and every object has its record.
	en, d, err := restore.Browse(ctx, e, snap, []string{"laptop"})
	if err != nil || d == nil || d.Version != snapshot.BucketEntryVersion || encoding(en.Cap) != 3 {
		t.Fatalf("the bucket's listing: %+v %v", d, err)
	}
	if o := d.Find("config").Object; o == nil || o.ETag != "e3" || o.User["owner"] != "mae" || string(d.Find("config").Inline) != "hello" {
		t.Fatalf("the small object's record: %+v", o)
	}
	en, d, err = restore.Browse(ctx, e, snap, []string{"laptop", "data"})
	if err != nil || d == nil || d.Version != snapshot.BucketEntryVersion || encoding(en.Cap) != 3 {
		t.Fatalf("the folder's listing: %+v %v", d, err)
	}
	p1, p2 := d.Find("pack-1"), d.Find("pack-2")
	if p1.Object == nil || p1.Object.ETag != "e1" || p2.Object == nil || p2.Object.ETag != "e2-2" || len(p2.Chunks) != 2 {
		t.Fatalf("the objects' records: %+v %+v", p1, p2)
	}
	for _, c := range append([]string{p1.Cap}, p2.Chunks...) {
		if encoding(c) != 3 {
			t.Fatal("an object of the bucket is still under the old encoding")
		}
	}
	// And it is written out as it was.
	target := t.TempDir()
	rep, err := restore.Restore(ctx, e, snap, nil, target, restore.Options{})
	if err != nil || rep.Files != 3 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore after the conversion: %+v %v", rep, err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "laptop", "data", "pack-2")); err != nil || !bytes.Equal(b, append(append([]byte{}, c1...), c2...)) {
		t.Fatalf("the object in chunks, written out: %d bytes, %v", len(b), err)
	}
	// A second run finds nothing left.
	st, err = Run(ctx, Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Head: hd, Now: g.clock, Log: g.log})
	if err != nil || st.Objects != 0 || st.Done != 1 {
		t.Fatalf("the second conversion: %+v %v", st, err)
	}
}

// A folder kept in pages is converted page by page: every page and every
// listing of pages is stored again under the new encoding, a page packed
// as it was, and the folder reads back whole.
func TestAConversionConvertsAFolderInPages(t *testing.T) {
	defer snapshot.SetPageSize(2, 8)()
	g, e, laptop, db := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 3*time.Minute)
	defer cancel()
	put := func(b []byte) string {
		t.Helper()
		rc, err := e.Put(ctx, bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return rc.String()
	}
	raw := func(capStr string) (*snapshot.Directory, bool) {
		t.Helper()
		var buf bytes.Buffer
		if err := e.Get(ctx, mustCap(t, capStr), &buf, nil); err != nil {
			t.Fatal(err)
		}
		_, packed, err := snapshot.Unpack(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		d, err := snapshot.DecodeDirectory(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return d, packed
	}
	// storedAs is every listing a folder is stored as, and how many of
	// them are packed.
	var storedAs func(capStr string) (all []string, packed int)
	storedAs = func(capStr string) ([]string, int) {
		d, isPacked := raw(capStr)
		all, packed := []string{capStr}, 0
		if isPacked {
			packed = 1
		}
		if d.Version == snapshot.PageEntryVersion {
			for _, en := range d.Entries {
				a, p := storedAs(en.Cap)
				all, packed = append(all, a...), packed+p
			}
		}
		return all, packed
	}
	meta := func(etag string) *snapshot.ObjectMeta {
		return &snapshot.ObjectMeta{ETag: etag, Modified: g.clock().UnixNano()}
	}
	// The bucket "laptop" under 2-of-4, with a folder of 41 objects: 40
	// kept in their entries and one on the network.
	pack := bytes.Repeat([]byte("pack"), 20000)
	entries := []snapshot.Entry{{Name: []byte("pack"), UTF8: true, Kind: snapshot.KindFile, Size: int64(len(pack)), Cap: put(pack), Object: meta("e-pack")}}
	for i := 0; i < 40; i++ {
		entries = append(entries, snapshot.Entry{Name: []byte(fmt.Sprintf("k%02d", i)), UTF8: true, Kind: snapshot.KindFile, Size: 1, Inline: []byte{byte('a' + i%26)}, Object: meta(fmt.Sprintf("e%02d", i))})
	}
	many, err := snapshot.WritePaged(snapshot.BucketEntryVersion, entries, func(listings [][]byte, pages bool) ([]string, error) {
		caps := make([]string, len(listings))
		for i, b := range listings {
			if pages {
				var err error
				if b, err = snapshot.Pack(b); err != nil {
					return nil, err
				}
			}
			caps[i] = put(b)
		}
		return caps, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	before, packedBefore := storedAs(many)
	if d, _ := raw(many); d.Version != snapshot.PageEntryVersion || len(before) < 8 || packedBefore != len(before)-1 {
		t.Fatalf("the folder before: version %d, %d listings, %d packed", d.Version, len(before), packedBefore)
	}
	listing := func(entries ...snapshot.Entry) string {
		t.Helper()
		b, err := snapshot.NewBucketDirectory(entries).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return put(b)
	}
	bucket := listing(snapshot.Entry{Name: []byte("many"), UTF8: true, Kind: snapshot.KindDir, Cap: many, Entries: 41, Bytes: int64(len(pack)) + 40})
	top := listing(snapshot.Entry{Name: []byte("laptop"), UTF8: true, Kind: snapshot.KindDir, Cap: bucket, Entries: 41})
	hd := head.New(head.Config{Engine: e, Member: laptop.key, Device: laptop.dev.ID(), Now: g.clock, Log: g.log})
	at := g.clock()
	if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "state-1", Started: at, Finished: at, Set: "s3:laptop", Folders: []string{"laptop"}, Top: top, Files: 41})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	m2 := *g.manifest()
	m2.Network.Encoding = manifest.Encoding{K: 2, N: 3}
	m2.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 4}, To: manifest.Encoding{K: 2, N: 3}, Deadline: g.clock().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02")}
	g.setManifest(&m2)
	st, err := Run(ctx, Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Head: hd, Now: g.clock, Log: g.log})
	// The top, the bucket's listing, every listing of the folder and the
	// one object on the network were stored again.
	if err != nil || st.Done != 1 || st.Snapshots != 1 || st.Objects != len(before)+3 {
		t.Fatalf("conversion: %+v %v, and the folder was %d listings", st, err, len(before))
	}
	x, _, err := hd.Read(ctx)
	if err != nil || len(x.Snapshots) != 1 || x.Snapshots[0].Top == top {
		t.Fatalf("the index after the conversion: %+v %v", x, err)
	}
	snap := &x.Snapshots[0]
	en, d, err := restore.Browse(ctx, e, snap, []string{"laptop", "many"})
	if err != nil || d == nil || d.Version != snapshot.BucketEntryVersion || len(d.Entries) != 41 || en.Cap == many {
		t.Fatalf("the folder after the conversion: %+v %v", d, err)
	}
	if o := d.Find("k07").Object; o == nil || o.ETag != "e07" || string(d.Find("k07").Inline) != "h" {
		t.Fatalf("an object's record: %+v", o)
	}
	// Still pages, packed as they were, and every one under the new
	// encoding, with the object a page names.
	after, packedAfter := storedAs(en.Cap)
	if top, _ := raw(en.Cap); top.Version != snapshot.PageEntryVersion || len(after) != len(before) || packedAfter != packedBefore {
		t.Fatalf("the folder after: version %d, %d listings of %d, %d packed of %d", top.Version, len(after), len(before), packedAfter, packedBefore)
	}
	for _, c := range append(after, d.Find("pack").Cap) {
		dsc, err := e.Describe(ctx, mustCap(t, c))
		if err != nil || dsc.N != 3 {
			t.Fatalf("a listing of the folder, or its object, is still under the old encoding (%v)", err)
		}
	}
	target := t.TempDir()
	rep, err := restore.Restore(ctx, e, snap, nil, target, restore.Options{})
	if err != nil || rep.Files != 41 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore after the conversion: %+v %v", rep, err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "laptop", "many", "pack")); err != nil || !bytes.Equal(b, pack) {
		t.Fatalf("the object on the network, written out: %d bytes, %v", len(b), err)
	}
	// A second run finds nothing left.
	st, err = Run(ctx, Config{Grid: e, DB: db, Member: laptop.key, Device: laptop.dev.ID(), Manifest: g.manifest, SpoolDir: t.TempDir(), Head: hd, Now: g.clock, Log: g.log})
	if err != nil || st.Objects != 0 {
		t.Fatalf("a second conversion: %+v %v", st, err)
	}
}
