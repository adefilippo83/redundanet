package membership

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/semver"
)

func seed(b byte) identity.Seed {
	var s identity.Seed
	s[0] = b
	return s
}

// repo serves a manifest and its signature like the repository's raw URL.
type repo struct {
	mu   sync.Mutex
	srv  *httptest.Server
	data map[string][]byte
	down bool
}

func newRepo(t *testing.T) *repo {
	r := &repo{data: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		b, ok := r.data[req.URL.Path]
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *repo) publish(t *testing.T, op *manifest.OperatorKey, yaml string, at time.Time) {
	t.Helper()
	sig, err := manifest.Sign(op, []byte(yaml), at)
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := sig.Encode()
	r.mu.Lock()
	r.data["/manifests/manifest.yaml"] = []byte(yaml)
	r.data["/manifests/manifest.sig"] = enc
	r.mu.Unlock()
}

type world struct {
	op, op2      *manifest.OperatorKey
	hub          *identity.DeviceKey
	alice, bob   identity.Seed
	aliceStorage *identity.DeviceKey
}

func newWorld(t *testing.T) *world {
	w := &world{alice: seed(1), bob: seed(2)}
	var err error
	if w.op, err = manifest.NewOperatorKey(); err != nil {
		t.Fatal(err)
	}
	if w.op2, err = manifest.NewOperatorKey(); err != nil {
		t.Fatal(err)
	}
	w.hub, _ = identity.NewDeviceKey()
	w.aliceStorage, _ = identity.NewDeviceKey()
	return w
}

// manifestYAML builds a manifest; withBob adds a second member, ops is the
// operators list to declare.
func (w *world) manifestYAML(revision int, withBob bool, ops ...*manifest.OperatorKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema: 3\nrevision: %d\nnetwork:\n  name: testnet\n  encoding: {k: 1, n: 2}\n  signature_max_age_days: 30\noperators:\n", revision)
	for i, o := range ops {
		fmt.Fprintf(&b, "  - name: op%d\n    key: %s\n", i, o.Public())
	}
	fmt.Fprintf(&b, "hubs:\n  - name: hub\n    relay: hub.example.org:4433\n    key: %s\nmembers:\n  - name: alice\n    key: %s\n    contribution_gb: 100\n    joined: 2026-01-01\n    status: active\n", w.hub.ID(), w.alice.MemberKey())
	if withBob {
		fmt.Fprintf(&b, "  - name: bob\n    key: %s\n    contribution_gb: 0\n    allocation_gb: 5\n    sponsor: {member: reserve, gb: 5}\n    joined: 2026-02-01\n    status: active\n", w.bob.MemberKey())
	}
	fmt.Fprintf(&b, "storage:\n  - member: alice\n    device: %s\n    name: falcon\n", w.aliceStorage.ID())
	return b.String()
}

func (w *world) descriptor(r *repo) *Descriptor {
	return &Descriptor{Network: "testnet", Repository: r.srv.URL, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}, Operators: []identity.Key{w.op.Public()}}
}

func peerFor(t *testing.T, s identity.Seed, serial uint64) identity.Peer {
	t.Helper()
	d, _ := identity.NewDeviceKey()
	sc, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: d.ID(), Roles: []string{identity.RoleClient}, IssuedAt: time.Now(), Serial: serial})
	if err != nil {
		t.Fatal(err)
	}
	return identity.Peer{Device: d.ID(), Member: s.MemberKey(), Certificate: sc}
}

func fetchFrom(r *repo) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, url string) ([]byte, error) { return httpFetch(ctx, url) }
}

func TestDescriptorRoundTrip(t *testing.T) {
	w := newWorld(t)
	d := &Descriptor{Network: "testnet", Repository: "https://raw.example.org/repo/main", Hubs: []HubHint{{Key: w.hub.ID(), Relay: "h:4433"}}, Operators: []identity.Key{w.op.Public()}}
	s, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s, "rn3:net:") {
		t.Fatal(s)
	}
	back, err := ParseDescriptor("  " + s + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if back.Network != "testnet" || back.Operators[0] != w.op.Public() || back.Hubs[0].Relay != "h:4433" {
		t.Fatalf("%+v", back)
	}
	if _, err := ParseDescriptor("rn3:net:!!!"); err == nil {
		t.Fatal("garbage parsed")
	}
	if _, err := (&Descriptor{Network: "x"}).Encode(); err == nil {
		t.Fatal("a descriptor without operators encoded")
	}
	path := filepath.Join(t.TempDir(), "network.yaml")
	if err := SaveDescriptor(path, d); err != nil {
		t.Fatal(err)
	}
	if l, err := LoadDescriptor(path); err != nil || l.Repository != d.Repository {
		t.Fatalf("load: %v", err)
	}
}

func TestFirstFetchThenOfflineStart(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	alice := peerFor(t, w.alice, 1)
	if err := m.Allow(alice); err == nil {
		t.Fatal("a member was allowed before any manifest")
	}
	hub := identity.Peer{Device: w.hub.ID()}
	if err := m.Allow(hub); err != nil {
		t.Fatalf("the descriptor's hub was refused before the manifest: %v", err)
	}
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != 1 || st.LastError != "" {
		t.Fatalf("status after fetch: %+v", st)
	}
	if err := m.Allow(alice); err != nil {
		t.Fatalf("alice refused: %v", err)
	}
	if err := m.Allow(peerFor(t, w.bob, 1)); err == nil {
		t.Fatal("bob allowed before he is a member")
	}
	for _, f := range []string{fileManifest, fileSignature, fileTrust, DescriptorFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("%s not written", f)
		}
	}
	// A restart with the repository down runs on the last good copy.
	r.mu.Lock()
	r.down = true
	r.mu.Unlock()
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m2.Refresh(context.Background())
	if st := m2.Status(); st.Revision != 1 || st.LastError == "" {
		t.Fatalf("offline restart: %+v", st)
	}
	if err := m2.Allow(alice); err != nil {
		t.Fatalf("alice refused after an offline restart: %v", err)
	}
}

// A command run beside the agent fetched a newer revision and kept it in
// the data directory: the agent fetches at once and does not wait for its
// turn. What it then follows is what the network serves, checked as
// always; the file only told it to look.
func TestARevisionACommandStoredBringsTheFetchForward(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(5, false, w.op), time.Now())
	dir := t.TempDir()
	var fetches atomic.Int32
	counted := func(ctx context.Context, url string) ([]byte, error) {
		if strings.HasSuffix(url, fileManifest) {
			fetches.Add(1)
		}
		return httpFetch(ctx, url)
	}
	// The agent: its own turn is an hour away.
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: counted, Interval: time.Hour, Look: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	if st := m.Status(); st.Revision != 5 || fetches.Load() != 1 {
		t.Fatalf("after the start: revision %d, %d fetches", st.Revision, fetches.Load())
	}
	time.Sleep(60 * time.Millisecond)
	if n := fetches.Load(); n != 1 {
		t.Fatalf("%d fetches with nothing new on disk", n)
	}
	fetched := m.Status().LastFetch
	// Revision 6 admits bob; a command fetches it and keeps it.
	r.publish(t, w.op, w.manifestYAML(6, true, w.op), time.Now())
	command, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	command.Refresh(context.Background())
	if st := command.Status(); st.Revision != 6 {
		t.Fatalf("the command follows revision %d", st.Revision)
	}
	// The agent follows a revision from the moment it has it and saves it
	// to the data directory after that; its fetch is over, and its files
	// are written, when it says when it fetched last. Until then a file
	// written beside it, as the one below is, is replaced by its own.
	deadline := time.Now().Add(5 * time.Second)
	for st := m.Status(); (st.Revision != 6 || !st.LastFetch.After(fetched)) && time.Now().Before(deadline); st = m.Status() {
		time.Sleep(5 * time.Millisecond)
	}
	if st := m.Status(); st.Revision != 6 || !st.LastFetch.After(fetched) {
		t.Fatalf("the agent follows revision %d, and its fetch for it is over: %v", st.Revision, st.LastFetch.After(fetched))
	}
	if err := m.Allow(peerFor(t, w.bob, 1)); err != nil {
		t.Errorf("bob, whom revision 6 admits: %v", err)
	}
	after := fetches.Load()
	time.Sleep(60 * time.Millisecond)
	if n := fetches.Load(); n != after {
		t.Errorf("%d fetches more once the agent had caught up", n-after)
	}

	// A file that names a revision the network does not serve, whoever
	// wrote it, costs one fetch and changes nothing: it is not what the
	// agent follows.
	other, _ := manifest.NewOperatorKey()
	sig, err := manifest.Sign(other, []byte(w.manifestYAML(99, true, other)), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := sig.Encode()
	if err := os.WriteFile(filepath.Join(dir, fileSignature), enc, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for fetches.Load() == after && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(80 * time.Millisecond)
	if n := fetches.Load(); n != after+1 {
		t.Errorf("%d fetches for a revision on disk the network does not serve, want one", n-after)
	}
	if st := m.Status(); st.Revision != 6 {
		t.Errorf("the agent follows revision %d after a file it did not fetch named 99", st.Revision)
	}
}

func TestNewerRevisionAppliesOlderIsIgnored(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(5, false, w.op), time.Now())
	applied := 0
	m, err := Open(Config{DataDir: t.TempDir(), Descriptor: w.descriptor(r), Fetch: fetchFrom(r), OnApply: func(*manifest.Manifest) { applied++ }})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	bob := peerFor(t, w.bob, 1)
	if err := m.Allow(bob); err == nil {
		t.Fatal("bob allowed at revision 5")
	}
	r.publish(t, w.op, w.manifestYAML(6, true, w.op), time.Now())
	m.Refresh(context.Background())
	if err := m.Allow(bob); err != nil {
		t.Fatalf("bob refused at revision 6: %v", err)
	}
	if applied != 2 {
		t.Fatalf("OnApply ran %d times", applied)
	}
	// A rollback to an older revision is refused and the newer one stays.
	r.publish(t, w.op, w.manifestYAML(4, false, w.op), time.Now())
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != 6 || !strings.Contains(st.LastError, "older") {
		t.Fatalf("after a rollback attempt: %+v", st)
	}
	if err := m.Allow(bob); err != nil {
		t.Fatal("bob lost access to a rollback")
	}
	// The same revision again is a no-op.
	r.publish(t, w.op, w.manifestYAML(6, true, w.op), time.Now())
	m.Refresh(context.Background())
	if applied != 2 {
		t.Fatal("an unchanged manifest was re-applied")
	}
}

func TestUntrustedSignerIsIgnoredAndRotationNeedsATrustedOne(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	// A manifest signed by a key nobody pinned changes nothing, even if it
	// lists itself as the operator.
	r.publish(t, w.op2, w.manifestYAML(2, true, w.op2), time.Now())
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != 1 || !strings.Contains(st.LastError, "not one this device trusts") {
		t.Fatalf("after a rogue manifest: %+v", st)
	}
	// Rotation: the trusted key signs a manifest that adds op2; from then on
	// op2's signatures count and op's no longer do, after op leaves.
	r.publish(t, w.op, w.manifestYAML(2, false, w.op, w.op2), time.Now())
	m.Refresh(context.Background())
	if m.Status().Revision != 2 {
		t.Fatal("rotation manifest not applied")
	}
	r.publish(t, w.op2, w.manifestYAML(3, true, w.op2), time.Now())
	m.Refresh(context.Background())
	if m.Status().Revision != 3 {
		t.Fatalf("manifest signed by the rotated-in key not applied: %+v", m.Status())
	}
	r.publish(t, w.op, w.manifestYAML(4, false, w.op), time.Now())
	m.Refresh(context.Background())
	if m.Status().Revision != 4-1 {
		t.Fatalf("the rotated-out key still signs: %+v", m.Status())
	}
	// The pinned set survives a restart.
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m2.mu.RLock()
	trusted := m2.trusted
	m2.mu.RUnlock()
	if len(trusted) != 1 || trusted[0] != w.op2.Public() {
		t.Fatalf("pinned operators after restart: %v", trusted)
	}
}

func TestExpiryAdmitsOnlyKnownDevices(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, true, w.op), time.Now().Add(-31*24*time.Hour))
	m, err := Open(Config{DataDir: t.TempDir(), Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	if !m.Status().Expired {
		t.Fatal("a 31-day-old signature with a 30-day limit is not expired")
	}
	alice := peerFor(t, w.alice, 1)
	if err := m.Allow(alice); err == nil {
		t.Fatal("a device never seen was admitted on an expired manifest")
	}
	// Re-signing lifts it; devices seen while fresh stay admitted after the
	// next expiry.
	r.publish(t, w.op, w.manifestYAML(2, true, w.op), time.Now())
	m.Refresh(context.Background())
	if err := m.Allow(alice); err != nil {
		t.Fatalf("alice refused on a fresh manifest: %v", err)
	}
	m.mu.Lock()
	m.expired = true
	m.mu.Unlock()
	if err := m.Allow(alice); err != nil {
		t.Fatal("a device seen while fresh was refused after expiry")
	}
	if err := m.Allow(peerFor(t, w.bob, 1)); err == nil {
		t.Fatal("a new device was admitted after expiry")
	}
	if err := m.Allow(identity.Peer{Device: w.hub.ID(), Certificate: alice.Certificate}); err != nil {
		t.Fatal("a listed hub was refused after expiry")
	}
}

func TestRevocationsPersist(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	lost := peerFor(t, w.alice, 7)
	if err := m.Allow(lost); err != nil {
		t.Fatal(err)
	}
	rv, _ := identity.Revoke(w.alice, identity.Revocation{Network: "testnet", Device: lost.Device, Serial: 7})
	if added, err := m.AddRevocation(rv); err != nil || !added {
		t.Fatalf("a revocation of a listed member: added %v, %v", added, err)
	}
	if added, err := m.AddRevocation(rv); err != nil || added {
		t.Fatalf("a duplicate revocation: added %v, %v", added, err)
	}
	if err := m.Allow(lost); err == nil {
		t.Fatal("a revoked device was admitted")
	}
	if err := m.Allow(peerFor(t, w.alice, 8)); err != nil {
		t.Fatal("another device of the member was refused")
	}
	other, _ := identity.Revoke(w.alice, identity.Revocation{Network: "othernet", Device: lost.Device, Serial: 7})
	if _, err := m.AddRevocation(other); err == nil {
		t.Fatal("a revocation for another network was accepted")
	}
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if len(m2.Revocations()) != 1 {
		t.Fatalf("%d revocations after restart", len(m2.Revocations()))
	}
	if err := m2.Allow(lost); err == nil {
		t.Fatal("a revoked device was admitted after a restart")
	}
	// A new manifest keeps the revocations.
	r.publish(t, w.op, w.manifestYAML(2, true, w.op), time.Now())
	m2.Refresh(context.Background())
	if err := m2.Allow(lost); err == nil {
		t.Fatal("a new manifest forgot the revocation")
	}
}

func TestMinVersion(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	y := strings.Replace(w.manifestYAML(1, false, w.op), "  encoding: {k: 1, n: 2}\n", "  encoding: {k: 1, n: 2}\n  min_version: 3.2.0\n", 1)
	r.publish(t, w.op, y, time.Now())
	m, err := Open(Config{DataDir: t.TempDir(), Descriptor: w.descriptor(r), Fetch: fetchFrom(r), Version: "3.1.9"})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	if m.Status().NeedsUpdate != "3.2.0" {
		t.Fatalf("%+v", m.Status())
	}
	if semver.Less("3.10.0", "3.9.0") || !semver.Less("3.9.0", "3.10.0") || !semver.Less("3.2.0-alpha.1", "3.2.0") {
		t.Fatal("version compare is lexical")
	}
}

// The list holds one record per certificate, the earliest date, only of
// members the manifest lists, and a bounded number for each.
func TestRevocationsAreBounded(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	lost := peerFor(t, w.alice, 7)
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	revoke := func(s identity.Seed, device identity.Key, serial uint64, when time.Time) *identity.SignedRevocation {
		t.Helper()
		rv, err := identity.Revoke(s, identity.Revocation{Network: "testnet", Device: device, Serial: serial, RevokedAt: when})
		if err != nil {
			t.Fatal(err)
		}
		return rv
	}

	// The same certificate with another date: a later one changes nothing,
	// an earlier one takes the place of the record kept.
	if added, err := m.AddRevocation(revoke(w.alice, lost.Device, 7, at)); err != nil || !added {
		t.Fatalf("first record: added %v, %v", added, err)
	}
	for i := 1; i <= 20; i++ {
		if added, err := m.AddRevocation(revoke(w.alice, lost.Device, 7, at.Add(time.Duration(i)*time.Hour))); err != nil || added {
			t.Fatalf("a later record for the same certificate: added %v, %v", added, err)
		}
	}
	if added, err := m.AddRevocation(revoke(w.alice, lost.Device, 7, at.Add(-time.Hour))); err != nil || !added {
		t.Fatalf("an earlier record for the same certificate: added %v, %v", added, err)
	}
	if got := m.Revocations(); len(got) != 1 || !got[0].Revocation.RevokedAt.Equal(at.Add(-time.Hour)) {
		t.Fatalf("kept: %d records, first dated %v", len(got), got[0].Revocation.RevokedAt)
	}

	// A key the manifest does not list: correctly signed, and kept nowhere
	// that lasts.
	for i := 0; i < 3*maxHeldRevocations; i++ {
		stranger := seed(byte(200))
		stranger[1] = byte(i)
		if added, err := m.AddRevocation(revoke(stranger, lost.Device, uint64(i), at)); err != nil || added {
			t.Fatalf("a record of an unlisted member: added %v, %v", added, err)
		}
	}
	m.mu.Lock()
	held := len(m.held)
	m.mu.Unlock()
	if held != maxHeldRevocations {
		t.Fatalf("%d records wait, the bound is %d", held, maxHeldRevocations)
	}
	if got := m.Revocations(); len(got) != 1 {
		t.Fatalf("%d records kept after those of unlisted members", len(got))
	}

	// A listed member cannot fill the list either.
	for i := 0; i < maxRevocationsPerMember-1; i++ {
		if added, err := m.AddRevocation(revoke(w.alice, lost.Device, uint64(1000+i), at)); err != nil || !added {
			t.Fatalf("record %d of a listed member: added %v, %v", i, added, err)
		}
	}
	if _, err := m.AddRevocation(revoke(w.alice, lost.Device, 5000, at)); !errors.Is(err, ErrTooManyRevocations) {
		t.Fatalf("one record over the bound: %v", err)
	}
	if err := m.Allow(lost); err == nil {
		t.Fatal("the revoked device was admitted")
	}
}

// Records that arrive together are all kept, in memory and in the file:
// a member that revokes several seats sends them at once, and each comes
// from every hub and from the member's device. Each wrote its own copy of
// the list through one file name: one of them then said that its record
// was not kept, or an older copy was written last and the file lacked a
// record.
func TestRevocationsThatArriveTogetherAreAllKept(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	file := filepath.Join(dir, fileRevocations)
	const together = 8
	total := 0
	for round := 0; round < 12; round++ {
		var records []*identity.SignedRevocation
		for i := 0; i < together; i++ {
			d, _ := identity.NewDeviceKey()
			rv, err := identity.Revoke(w.alice, identity.Revocation{Network: "testnet", Device: d.ID(), Serial: uint64(1000*round + i), RevokedAt: at})
			if err != nil {
				t.Fatal(err)
			}
			records = append(records, rv)
		}
		// Each record twice, as from two hubs.
		errs := make(chan error, 2*together)
		added := make(chan bool, 2*together)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, rv := range append(records, records...) {
			wg.Add(1)
			go func(rv *identity.SignedRevocation) {
				defer wg.Done()
				<-start
				ok, err := m.AddRevocation(rv)
				errs <- err
				added <- ok
			}(rv)
		}
		close(start)
		wg.Wait()
		close(errs)
		close(added)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: a record that arrived with others was not kept: %v", round, err)
			}
		}
		news := 0
		for ok := range added {
			if ok {
				news++
			}
		}
		if news != together {
			t.Fatalf("round %d: %d records were new to the list, of %d that arrived twice", round, news, together)
		}
		total += together
		if got := len(m.Revocations()); got != total {
			t.Fatalf("round %d: the list holds %d records, %d arrived", round, got, total)
		}
		if got := len(loadRevocations(file, slog.New(slog.DiscardHandler))); got != total {
			t.Fatalf("round %d: the file holds %d records, %d arrived", round, got, total)
		}
	}
	if _, err := os.Stat(file + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file on its way was left behind: %v", err)
	}
}

// A record that arrives before the manifest that lists its member is not
// lost: it applies when that manifest does.
func TestARevocationWaitsForTheManifestThatListsItsMember(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	lost := peerFor(t, w.bob, 3)
	rv, _ := identity.Revoke(w.bob, identity.Revocation{Network: "testnet", Device: lost.Device, Serial: 3})
	if added, err := m.AddRevocation(rv); err != nil || added {
		t.Fatalf("a record of a member not listed yet: added %v, %v", added, err)
	}
	if got := m.Revocations(); len(got) != 0 {
		t.Fatalf("%d records kept before the member is listed", len(got))
	}

	r.publish(t, w.op, w.manifestYAML(2, true, w.op), time.Now())
	m.Refresh(context.Background())
	if got := m.Revocations(); len(got) != 1 {
		t.Fatalf("%d records after the manifest that lists the member", len(got))
	}
	if err := m.Allow(lost); err == nil {
		t.Fatal("the revoked device was admitted")
	}
	if err := m.Allow(peerFor(t, w.bob, 4)); err != nil {
		t.Fatalf("the member's other device: %v", err)
	}
	// And it is on disk.
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if err := m2.Allow(lost); err == nil {
		t.Fatal("the revoked device was admitted after a restart")
	}
}

// A file an earlier version filled with many records for one certificate
// comes down to one at the next start.
func TestRevocationsOnDiskCollapseAtLoad(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	r.publish(t, w.op, w.manifestYAML(1, false, w.op), time.Now())
	dir := t.TempDir()
	m, err := Open(Config{DataDir: dir, Descriptor: w.descriptor(r), Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	m.Refresh(context.Background())
	lost := peerFor(t, w.alice, 7)
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var many []*identity.SignedRevocation
	for i := 0; i < 50; i++ {
		rv, _ := identity.Revoke(w.alice, identity.Revocation{Network: "testnet", Device: lost.Device, Serial: 7, RevokedAt: at.Add(time.Duration(50-i) * time.Minute)})
		many = append(many, rv)
	}
	if err := saveRevocations(filepath.Join(dir, fileRevocations), many); err != nil {
		t.Fatal(err)
	}
	m2, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	got := m2.Revocations()
	if len(got) != 1 || !got[0].Revocation.RevokedAt.Equal(at.Add(time.Minute)) {
		t.Fatalf("%d records after load", len(got))
	}
	if onDisk := loadRevocations(filepath.Join(dir, fileRevocations), m2.log); len(onDisk) != 1 {
		t.Fatalf("%d records left on disk", len(onDisk))
	}
	if err := m2.Allow(lost); err == nil {
		t.Fatal("the revoked device was admitted")
	}
}

// sources are addresses a device may fetch its member list at, each
// answering as a repository does, or not at all: an address this test
// makes up serves what the test puts there, and counts who asked.
type sources struct {
	mu    sync.Mutex
	at    map[string]map[string][]byte // by address, then by path
	down  map[string]bool
	asked map[string]int // fetches of the list itself, by address
}

func newSources(addresses ...string) *sources {
	s := &sources{at: map[string]map[string][]byte{}, down: map[string]bool{}, asked: map[string]int{}}
	for _, a := range addresses {
		s.at[a] = map[string][]byte{}
	}
	return s
}

func (s *sources) publish(t *testing.T, address string, op *manifest.OperatorKey, yaml string) {
	t.Helper()
	sig, err := manifest.Sign(op, []byte(yaml), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := sig.Encode()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at[address]["/manifests/manifest.yaml"], s.at[address]["/manifests/manifest.sig"] = []byte(yaml), enc
}

func (s *sources) set(address string, down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down[address] = down
}

// took is how often each address was asked for the list since the last
// look, as "address=count" in the order given.
func (s *sources) took(addresses ...string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, a := range addresses {
		out = append(out, fmt.Sprint(s.asked[a]))
		s.asked[a] = 0
	}
	return strings.Join(out, " ")
}

func (s *sources) fetch(_ context.Context, url string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for address, files := range s.at {
		path, ok := strings.CutPrefix(url, address)
		if !ok || !strings.HasPrefix(path, "/") {
			continue
		}
		// However the address was written: one with a slash too many is
		// asked all the same, and counted.
		if strings.HasSuffix(path, "/manifests/"+fileManifest) {
			s.asked[address]++
		}
		if s.down[address] {
			return nil, fmt.Errorf("%s: nothing answers", url)
		}
		if b, ok := files[path]; ok {
			return b, nil
		}
		return nil, fmt.Errorf("%s: HTTP 404", url)
	}
	return nil, fmt.Errorf("%s: no such host", url)
}

// A device takes its member list from a hub the list names when the
// address it was given does not give it: a network whose first hub is
// lost still reaches its devices with the next revision.
func TestTheListComesFromAHubWhenItsOwnAddressIsAway(t *testing.T) {
	w := newWorld(t)
	second, _ := identity.NewDeviceKey()
	third, _ := identity.NewDeviceKey()
	const own, one, two = "https://first.example.org/n/testnet", "https://first.example.org/n/testnet/", "https://second.example.org/n/testnet"
	// The list names two hubs with where each serves it. The first hub's
	// is the address the device was given, written with a slash more.
	list := func(revision int, withBob bool, op *manifest.OperatorKey) string {
		y := w.manifestYAML(revision, withBob, op)
		hubs := fmt.Sprintf("hubs:\n  - name: hub\n    relay: hub.example.org:4433\n    status: %s\n    key: %s\n  - name: hub-two\n    relay: two.example.org:4433\n    status: %s\n    key: %s\n  - name: hub-three\n    relay: three.example.org:4433\n    key: %s\n",
			one, w.hub.ID(), two, second.ID(), third.ID())
		i, j := strings.Index(y, "hubs:\n"), strings.Index(y, "members:\n")
		return y[:i] + hubs + y[j:]
	}
	s := newSources(own, two)
	s.publish(t, own, w.op, list(5, false, w.op))
	s.publish(t, two, w.op, list(5, false, w.op))
	var logged bytes.Buffer
	m, err := Open(Config{DataDir: t.TempDir(), Fetch: s.fetch, Log: slog.New(slog.NewTextHandler(&logged, nil)),
		Descriptor: &Descriptor{Network: "testnet", Repository: own, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}, Operators: []identity.Key{w.op.Public()}}})
	if err != nil {
		t.Fatal(err)
	}
	said := func(msg string) int { return strings.Count(logged.String(), `msg="`+msg) }
	const fromHub, again, failed = "the member list came from a hub it names: the address this device was given did not give it", "the member list comes from the address this device was given again", "manifest refresh failed"
	ctx := context.Background()

	// Before any list is in force no hub is known to ask.
	s.set(own, true)
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 0 || st.LastError == "" || st.Source != "" || s.took(own, two) != "1 0" || said(failed) != 1 {
		t.Fatalf("the first fetch with the device's own address away: %+v", st)
	}
	// Its own address answers: that is the one asked, and no hub.
	s.set(own, false)
	m.Refresh(ctx)
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 5 || st.Hubs != 3 || st.LastError != "" || st.Source != "" || s.took(own, two) != "2 0" {
		t.Fatalf("with its own address there: %+v", st)
	}

	// Its own address is away, and the second hub has revision 6: taken
	// from there, said once however long it lasts, and the status says
	// where the list came from and no error.
	s.set(own, true)
	s.publish(t, two, w.op, list(6, true, w.op))
	for i := 0; i < 3; i++ {
		m.Refresh(ctx)
	}
	st := m.Status()
	if st.Revision != 6 || st.Members != 2 || st.LastError != "" || st.Source != two || s.took(own, two) != "3 3" || said(fromHub) != 1 || said(failed) != 1 {
		t.Fatalf("with its own address away and a hub ahead: %+v\n%s", st, logged.String())
	}
	if err := m.Allow(peerFor(t, w.bob, 1)); err != nil {
		t.Errorf("bob, whom the revision taken from the hub admits: %v", err)
	}
	// What came from a hub is kept as any list is: a device that starts
	// with nothing reachable has it.
	if on, err := os.ReadFile(filepath.Join(m.cfg.DataDir, fileSignature)); err != nil {
		t.Errorf("the list taken from a hub is not on disk: %v", err)
	} else if sig, err := manifest.ParseSignature(on); err != nil || sig.Revision != 6 {
		t.Errorf("the signature file on disk after a list came from a hub: %v", err)
	}

	// Its own address is back, with the same revision: asked alone
	// again, and said once.
	s.publish(t, own, w.op, list(6, true, w.op))
	s.set(own, false)
	m.Refresh(ctx)
	m.Refresh(ctx)
	if st := m.Status(); st.Source != "" || st.LastError != "" || s.took(own, two) != "2 0" || said(again) != 1 || said(fromHub) != 1 {
		t.Fatalf("with its own address back: %+v\n%s", st, logged.String())
	}

	// Its own address answers with an older list than the one in force,
	// as a hub does that was restored and has not caught up: the hubs are
	// asked, and one that is ahead gives the next.
	s.publish(t, own, w.op, list(5, false, w.op))
	s.publish(t, two, w.op, list(7, true, w.op))
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 7 || st.Source != two || st.LastError != "" || s.took(own, two) != "1 1" || said(fromHub) != 2 {
		t.Fatalf("with its own address behind: %+v\n%s", st, logged.String())
	}

	// A hub cannot make a list: one signed by a key the device does not
	// trust changes nothing, and the fetch has failed.
	stranger, _ := manifest.NewOperatorKey()
	s.set(own, true)
	s.publish(t, two, stranger, list(8, true, stranger))
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 7 || st.Source != "" || st.LastError == "" || s.took(own, two) != "1 1" {
		t.Fatalf("with a hub that gives a list nobody trusted signed: %+v", st)
	}
	// Nor can it take the device back to an older one.
	s.publish(t, two, w.op, list(6, true, w.op))
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 7 || st.Source != "" || st.LastError == "" || s.took(own, two) != "1 1" {
		t.Fatalf("with a hub that gives an older list: %+v", st)
	}
	// Every address away: an error, as before there were hubs to ask.
	s.set(two, true)
	before := said(failed)
	m.Refresh(ctx)
	if st := m.Status(); st.Revision != 7 || st.LastError == "" || st.Source != "" || s.took(own, two) != "1 1" || said(failed) != before+1 {
		t.Fatalf("with every address away: %+v", st)
	}
	// The hub that has no address for its status, and the first hub,
	// whose address is the device's own, are not asked: two fetches of
	// the list for three hubs.
	s.set(two, false)
	s.publish(t, two, w.op, list(7, true, w.op))
	m.Refresh(ctx)
	if st := m.Status(); st.Source != two || st.LastError != "" || s.took(own, two) != "1 1" {
		t.Fatalf("with the hub back at the revision in force: %+v", st)
	}
}
