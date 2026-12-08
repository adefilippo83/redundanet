package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// testNet is a hub and a membership policy that knows a fixed set of
// devices, all on loopback.
type testNet struct {
	t       *testing.T
	ctx     context.Context
	cancel  context.CancelFunc
	hub     *hub.Server
	hubKey  identity.Key
	mu      sync.RWMutex
	allowed map[identity.Key]bool
	census  map[identity.Key][]wire.Census
	shares  map[identity.Key][]*wire.ShareCensus
	revoked []*identity.SignedRevocation // what the hub was handed and keeps
	log     *slog.Logger
}

func (n *testNet) shareCensuses(k identity.Key) []*wire.ShareCensus {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]*wire.ShareCensus(nil), n.shares[k]...)
}

func (n *testNet) censuses(k identity.Key) []wire.Census {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return append([]wire.Census(nil), n.census[k]...)
}

func (n *testNet) permit(k identity.Key) {
	n.mu.Lock()
	n.allowed[k] = true
	n.mu.Unlock()
}

func seed(b byte) identity.Seed {
	var s identity.Seed
	s[0] = b
	return s
}

func device(t *testing.T, s identity.Seed, roles ...string) (*identity.DeviceKey, *identity.TLSIdentity) {
	t.Helper()
	d, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: d.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	id, err := identity.NewTLSIdentity(d, sc)
	if err != nil {
		t.Fatal(err)
	}
	return d, id
}

func newTestNet(t *testing.T, tcp bool) *testNet { return newTestNetProbe(t, tcp, "") }

// newTestNetProbe is a test network whose hub has the NAT probe's second
// port when probe is an address.
func newTestNetProbe(t *testing.T, tcp bool, probe string, edit ...func(*hub.Config)) *testNet {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n := &testNet{t: t, ctx: ctx, cancel: cancel, allowed: map[identity.Key]bool{}, census: map[identity.Key][]wire.Census{}, shares: map[identity.Key][]*wire.ShareCensus{}}
	n.log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	if os.Getenv("TRANSPORT_TEST_LOG") != "" {
		n.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	hd, hid := device(t, seed(100), identity.RoleHub)
	n.hubKey = hd.ID()
	n.permit(n.hubKey)
	tcpAddr := ""
	if tcp {
		tcpAddr = "127.0.0.1:0"
	}
	onCensus := func(p identity.Peer, _ string, c wire.Census) {
		n.mu.Lock()
		n.census[p.Device] = append(n.census[p.Device], c)
		n.mu.Unlock()
	}
	onShares := func(p identity.Peer, c *wire.ShareCensus) {
		n.mu.Lock()
		n.shares[p.Device] = append(n.shares[p.Device], c)
		n.mu.Unlock()
	}
	onRevocation := func(_ identity.Peer, r *identity.SignedRevocation) bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		for _, have := range n.revoked {
			if have.Revocation == r.Revocation {
				return false // known already: the hub passes on only what is new
			}
		}
		n.revoked = append(n.revoked, r)
		return true
	}
	revocations := func() []*identity.SignedRevocation {
		n.mu.RLock()
		defer n.mu.RUnlock()
		return append([]*identity.SignedRevocation(nil), n.revoked...)
	}
	cfg := hub.Config{Identity: hid, Device: hd.ID(), Allow: n.allow, UDP: "127.0.0.1:0", TCP: tcpAddr, Probe: probe, OnCensus: onCensus, OnShares: onShares, OnRevocation: onRevocation, Revocations: revocations, Log: n.log}
	for _, f := range edit {
		f(&cfg)
	}
	h, err := hub.Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	n.hub = h
	t.Cleanup(func() { cancel(); _ = h.Close() })
	return n
}

func (n *testNet) allow(p identity.Peer) error {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if !n.allowed[p.Device] {
		return errNotAllowed
	}
	return nil
}

var errNotAllowed = &notAllowed{}

type notAllowed struct{}

func (*notAllowed) Error() string { return "not in the manifest" }

// echo answers every stream with its own bytes.
func echo(_ identity.Peer, _ string, s wire.Stream) {
	_, _ = io.Copy(s, s)
	_ = s.Close()
}

func (n *testNet) endpoint(s identity.Seed, allowed bool, edit func(*Config)) (*Endpoint, identity.Key) {
	n.t.Helper()
	d, id := device(n.t, s, identity.RoleClient, identity.RoleStorage)
	if allowed {
		n.permit(d.ID())
	}
	hubAddr := HubAddr{Key: n.hubKey, UDP: n.hub.UDPAddr().String()}
	if a := n.hub.TCPAddr(); a != nil {
		hubAddr.TCP = a.String()
	}
	cfg := Config{Identity: id, Device: d.ID(), Allow: n.allow, Hubs: []HubAddr{hubAddr}, Listen: "127.0.0.1:0", LoopbackCandidates: true, OnStream: echo, Log: n.log}
	if edit != nil {
		edit(&cfg)
	}
	ep, err := Start(n.ctx, cfg)
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { _ = ep.Close() })
	return ep, d.ID()
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func roundTrip(t *testing.T, ep *Endpoint, peer identity.Key, msg string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, path, err := ep.OpenStream(ctx, peer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	b, err := io.ReadAll(st)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != msg {
		t.Fatalf("echo over %s: got %q", path, b)
	}
	return path
}

func TestRelayThenDirect(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	b, bID := n.endpoint(seed(2), true, nil)
	_ = b
	s := a.Connect(bID)
	eventually(t, 10*time.Second, "a relay connection", func() bool { return s.Best() != "" })
	first := roundTrip(t, a, bID, "hello over whatever is up")
	eventually(t, 10*time.Second, "the direct path", func() bool { return s.Best() == PathDirect })
	if p := roundTrip(t, a, bID, "hello over the direct path"); p != PathDirect {
		t.Fatalf("stream went over %s", p)
	}
	eventually(t, 10*time.Second, "both paths", func() bool {
		st := a.Status()
		return len(st.Sessions) == 1 && st.Sessions[0].Relay && st.Sessions[0].Direct != ""
	})
	if st := a.Status(); st.Hubs[0].Carrier != "udp" || st.Hubs[0].Observed == "" {
		t.Fatalf("hub status: %+v", st.Hubs[0])
	}
	t.Logf("first stream over %s, then direct", first)
	// The listener side learned who the peer is.
	eventually(t, 5*time.Second, "the peer's member on the listener side", func() bool {
		bs := b.Status()
		return len(bs.Sessions) == 1 && bs.Sessions[0].Member == seed(1).MemberKey().String()
	})
}

func TestDirectLossFallsBackToRelay(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	_, bID := n.endpoint(seed(2), true, nil)
	s := a.Connect(bID)
	eventually(t, 10*time.Second, "the direct path", func() bool { return s.Best() == PathDirect })
	s.mu.Lock()
	direct := s.directConn
	s.mu.Unlock()
	_ = direct.CloseWithError(0, "cable pulled")
	eventually(t, 5*time.Second, "fallback to the relay", func() bool { return s.Best() == PathRelay })
	if p := roundTrip(t, a, bID, "still here"); p != PathRelay {
		t.Fatalf("stream went over %s", p)
	}
}

func TestStrangerIsRefused(t *testing.T) {
	n := newTestNet(t, false)
	a, aID := n.endpoint(seed(1), true, nil)
	x, xID := n.endpoint(seed(3), false, nil)
	eventually(t, 10*time.Second, "the stranger's hub channel to fail", func() bool {
		st := x.Status()
		return len(st.Hubs) == 1 && !st.Hubs[0].Up && st.Hubs[0].LastError != ""
	})
	// The stranger cannot reach a member directly either: a's listener
	// refuses the handshake, so no session ever gets a connection.
	x.Connect(aID)
	time.Sleep(2 * time.Second)
	if len(a.Status().Sessions) != 0 {
		t.Fatal("a member accepted a stranger")
	}
	_ = xID
}

func TestTCPCarrier(t *testing.T) {
	n := newTestNet(t, true)
	_, aID := n.endpoint(seed(1), true, nil)
	c, _ := n.endpoint(seed(4), true, func(cfg *Config) { cfg.TCPOnly = true })
	eventually(t, 10*time.Second, "the TCP channel", func() bool {
		st := c.Status()
		return len(st.Hubs) == 1 && st.Hubs[0].Up && st.Hubs[0].Carrier == "tcp"
	})
	s := c.Connect(aID)
	eventually(t, 10*time.Second, "a connection through the TCP-carried relay", func() bool { return s.Best() != "" })
	roundTrip(t, c, aID, "over tcp 443, so to speak")
	hs := n.hub.Status()
	if len(hs.Clients) != 2 {
		t.Fatalf("hub clients: %d", len(hs.Clients))
	}
}

func TestRecheckClosesTheNoLongerAdmitted(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	_, bID := n.endpoint(seed(2), true, nil)
	s := a.Connect(bID)
	// Both paths up before the policy changes; a handshake still in flight
	// is refused when it completes, which the second half checks.
	eventually(t, 10*time.Second, "both paths", func() bool { st := s.status(); return st.Direct != "" && st.Relay })
	n.mu.Lock()
	delete(n.allowed, bID)
	n.mu.Unlock()
	// A handshake that began under the old policy completes now: filing
	// its connection must refuse it.
	s.mu.Lock()
	late := s.directConn
	s.mu.Unlock()
	s.setConn(late, PathDirect)
	if late.Context().Err() == nil {
		t.Fatal("a connection completed after the policy change was filed")
	}
	a.Recheck()
	eventually(t, 10*time.Second, "both connections to close", func() bool { return s.Best() == "" })
	// The session keeps asking for a rendezvous; no connection may come of
	// it while b is not admitted.
	time.Sleep(3 * time.Second)
	if st := s.status(); st.Direct != "" || st.Relay {
		t.Fatalf("a connection to a device no longer admitted was filed: %+v", st)
	}
}

func TestCensusReachesTheHub(t *testing.T) {
	old := censusEvery.Load()
	censusEvery.Store(int64(200 * time.Millisecond))
	t.Cleanup(func() { censusEvery.Store(old) })
	n := newTestNet(t, false)
	a, ak := n.endpoint(seed(1), true, func(c *Config) {
		c.Census = func() wire.Census {
			return wire.Census{Version: "test", Roles: []string{identity.RoleStorage}, Storage: &wire.CensusStorage{FreeBytes: 5, TotalBytes: 10, State: "ok"}}
		}
	})
	_, bk := n.endpoint(seed(2), true, nil)
	a.Connect(bk)
	eventually(t, 10*time.Second, "a census from a naming b", func() bool {
		for _, c := range n.censuses(ak) {
			if c.Version != "test" || c.Storage == nil || c.Storage.FreeBytes != 5 {
				continue
			}
			for _, p := range c.Peers {
				if p.Device == bk && (p.Relay || p.Direct) {
					return true
				}
			}
		}
		return false
	})
	if len(n.censuses(bk)) != 0 {
		t.Fatal("an endpoint without a census source must send none")
	}
}

// A self-update's candidate binds the same ports right after the running
// process closes them, so Close must release the UDP socket, which quic-go
// does not do for a socket it did not open.
func TestCloseReleasesThePorts(t *testing.T) {
	n := newTestNet(t, true)
	udp, tcp := n.hub.UDPAddr().String(), n.hub.TCPAddr().String()
	if err := n.hub.Close(); err != nil {
		t.Fatal(err)
	}
	for _, a := range []struct{ network, addr string }{{"udp", udp}, {"tcp", tcp}} {
		if a.network == "udp" {
			pc, err := net.ListenPacket("udp", a.addr)
			if err != nil {
				t.Fatalf("hub left %s bound: %v", a.addr, err)
			}
			_ = pc.Close()
		} else {
			ln, err := net.Listen("tcp", a.addr)
			if err != nil {
				t.Fatalf("hub left %s bound: %v", a.addr, err)
			}
			_ = ln.Close()
		}
	}

	m := newTestNet(t, false)
	ep, _ := m.endpoint(seed(1), true, nil)
	addr := ep.LocalAddr().String()
	if err := ep.Close(); err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp", addr)
	if err != nil {
		t.Fatalf("endpoint left %s bound: %v", addr, err)
	}
	_ = pc.Close()
}

func TestShareCensusReachesTheHubInChunks(t *testing.T) {
	old := censusEvery.Load()
	censusEvery.Store(int64(200 * time.Millisecond))
	t.Cleanup(func() { censusEvery.Store(old) })
	n := newTestNet(t, false)
	var mu sync.Mutex
	gen := uint64(1)
	entries := make([]wire.ShareEntry, wire.ShareChunk+5) // more than one chunk
	for i := range entries {
		entries[i].StorageIndex[0], entries[i].Number, entries[i].Size = byte(i), uint8(i%4), 4096
	}
	_, ak := n.endpoint(seed(1), true, func(c *Config) {
		c.Census = func() wire.Census { return wire.Census{Version: "test"} }
		c.ShareCensus = func(since uint64) (*wire.ShareCensus, error) {
			mu.Lock()
			defer mu.Unlock()
			if since == gen {
				return nil, nil
			}
			if since == 0 {
				return &wire.ShareCensus{Since: 0, Generation: gen, Added: entries}, nil
			}
			return &wire.ShareCensus{Since: since, Generation: gen, Removed: []wire.ShareKey{{StorageIndex: entries[0].StorageIndex, Number: 0}}}, nil
		}
	})
	eventually(t, 10*time.Second, "the full census in two chunks", func() bool {
		cs := n.shareCensuses(ak)
		return len(cs) >= 2 && cs[0].More && !cs[1].More && len(cs[0].Added)+len(cs[1].Added) == len(entries) && cs[1].Generation == gen
	})
	// The generation moves: only the delta travels.
	mu.Lock()
	gen = 2
	mu.Unlock()
	eventually(t, 10*time.Second, "the delta", func() bool {
		cs := n.shareCensuses(ak)
		last := cs[len(cs)-1]
		return last.Since == 1 && last.Generation == 2 && len(last.Removed) == 1 && len(last.Added) == 0
	})
	before := len(n.shareCensuses(ak))
	time.Sleep(700 * time.Millisecond)
	if len(n.shareCensuses(ak)) != before {
		t.Fatal("an unchanged generation must send nothing")
	}
}

func TestNoStreamToOneself(t *testing.T) {
	n := newTestNet(t, false)
	ep, id := n.endpoint(seed(1), true, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := ep.OpenStream(ctx, id); !errors.Is(err, ErrSelf) {
		t.Fatalf("stream to oneself: %v", err)
	}
	if p := ep.Connect(id).Best(); p != "" {
		t.Fatalf("a path to oneself: %q", p)
	}
	if st := ep.Status(); len(st.Sessions) != 0 {
		t.Fatalf("a session with oneself: %+v", st.Sessions)
	}
}

// TestRevocationSpreadsThroughTheHub: a device hands its member's signed
// revocation to the hub; the hub keeps it, sends it to every connected
// device at once, and to a device that connects later.
func TestRevocationSpreadsThroughTheHub(t *testing.T) {
	n := newTestNet(t, false)
	var mu sync.Mutex
	got := map[identity.Key][]*identity.SignedRevocation{}
	receive := func(dev identity.Key) func(*Config) {
		return func(c *Config) {
			c.OnRevocation = func(r *identity.SignedRevocation) {
				mu.Lock()
				got[dev] = append(got[dev], r)
				mu.Unlock()
			}
		}
	}
	a, aID := n.endpoint(seed(1), true, nil)
	_, bID := n.endpoint(seed(2), true, nil)
	eventually(t, 10*time.Second, "both channels up", func() bool {
		return len(a.Status().Hubs) == 1 && a.Status().Hubs[0].Up && len(n.hub.Status().Clients) == 2
	})
	_ = bID
	// b's endpoint was made before got knew its key; make the receivers now.
	b2, b2ID := n.endpoint(seed(3), true, receive(seed(3).MemberKey()))
	eventually(t, 10*time.Second, "b2 up", func() bool { return len(b2.Status().Hubs) == 1 && b2.Status().Hubs[0].Up })
	rv, err := identity.Revoke(seed(1), identity.Revocation{Network: "testnet", Device: aID})
	if err != nil {
		t.Fatal(err)
	}
	if sent := a.SendRevocation(rv); sent != 1 {
		t.Fatalf("sent to %d hubs", sent)
	}
	eventually(t, 10*time.Second, "the hub kept it and b2 received it", func() bool {
		n.mu.RLock()
		kept := len(n.revoked)
		n.mu.RUnlock()
		mu.Lock()
		defer mu.Unlock()
		return kept == 1 && len(got[seed(3).MemberKey()]) == 1 && got[seed(3).MemberKey()][0].Revocation.Device == aID
	})
	_ = b2ID
	// A device that connects afterwards is sent what the hub keeps.
	late, _ := n.endpoint(seed(4), true, receive(seed(4).MemberKey()))
	eventually(t, 10*time.Second, "the late device received it on connect", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(late.Status().Hubs) == 1 && len(got[seed(4).MemberKey()]) == 1
	})
}

// TestAPeerLongOutOfReachFailsFast: a request to a peer that has had no
// connection for a while does not spend its whole deadline waiting for
// one, which is what made every operation take as long as its timeout
// while one storage server was switched off. A peer only just asked for
// still gets the full wait, and one that comes back is reached again.
func TestAPeerLongOutOfReachFailsFast(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	absent, absentID := device(t, seed(2), identity.RoleClient, identity.RoleStorage)
	peer := absent.ID()
	n.permit(peer)

	// Just asked for: the wait is the caller's deadline.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	_, _, err := a.OpenStream(ctx, peer)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrNoPath) {
		t.Fatalf("a peer just asked for: %v", err)
	}

	// Out of reach for long: a short wait, then ErrNoPath.
	s := a.Connect(peer).session
	s.mu.Lock()
	s.down = time.Now().Add(-2 * noPathAfter)
	s.mu.Unlock()
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	start := time.Now()
	_, _, err = a.OpenStream(ctx, peer)
	cancel()
	if !errors.Is(err, ErrNoPath) {
		t.Fatalf("a peer long out of reach: %v", err)
	}
	if took := time.Since(start); took > noPathWait+3*time.Second {
		t.Fatalf("the request waited %v for a peer long out of reach", took)
	}

	// It comes back: connected, and no longer taken for unreachable.
	n.endpoint(seed(3), false, func(c *Config) { c.Identity, c.Device = absentID, peer })
	eventually(t, 30*time.Second, "the returned peer to connect", func() bool { return a.Connect(peer).Best() != "" })
	if s.noPath() {
		t.Fatal("a connected peer is still taken for unreachable")
	}
	roundTrip(t, a, peer, "back")
}

// listening waits until an endpoint takes punch packets. It does from the
// first time its loop reads, a moment after it starts, and a packet that
// came before that is not kept: a test that sends one packet and counts
// the answers has to know the endpoint is there for it. An open is sent
// under a name the endpoint has no session for, which is answered and
// changes nothing, until one is answered.
func listening(t *testing.T, e *Endpoint) {
	t.Helper()
	sock, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	open := make([]byte, punchLen)
	copy(open, punchMagic)
	open[len(punchMagic)] = punchOpen
	open[len(punchMagic)+1] = 0xfe // nobody's key
	buf := make([]byte, 2048)
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := sock.WriteToUDP(open, e.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		_ = sock.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		if _, _, err := sock.ReadFromUDP(buf); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the endpoint answers no punch packet")
		}
	}
}

// A punch packet confirms an address only as the answer to a punch of this
// device: an open confirms nothing, an ack with a number this device never
// sent confirms nothing, and what a session remembers is bounded.
func TestOnlyAnEchoedPunchConfirmsAnAddress(t *testing.T) {
	n := newTestNet(t, false)
	a, aID := n.endpoint(seed(1), true, nil)
	absent, _ := device(t, seed(2), identity.RoleClient, identity.RoleStorage)
	peer := absent.ID()
	n.permit(peer)
	s := a.Connect(peer).session
	confirmed := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.seen)
	}

	// Somebody who knows the peer's key, on a socket of their own.
	forger, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer forger.Close()
	packet := func(kind byte, nonce uint64) []byte {
		b := make([]byte, punchLen)
		copy(b, punchMagic)
		b[len(punchMagic)] = kind
		copy(b[len(punchMagic)+1:], peer[:])
		binary.BigEndian.PutUint64(b[len(punchMagic)+33:], nonce)
		return b
	}
	send := func(kind byte, nonce uint64) {
		t.Helper()
		if _, err := forger.WriteToUDP(packet(kind, nonce), a.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}

	// An open is still answered, since that is what opens a mapping, with
	// its own number and this device's key.
	listening(t, a)
	send(punchOpen, 7)
	buf := make([]byte, 2048)
	_ = forger.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, _, err := forger.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("no answer to an open: %v", err)
	}
	want := make([]byte, punchLen)
	copy(want, punchMagic)
	want[len(punchMagic)] = punchAck
	copy(want[len(punchMagic)+1:], aID[:])
	binary.BigEndian.PutUint64(want[len(punchMagic)+33:], 7)
	if !bytes.Equal(buf[:got], want) {
		t.Fatalf("the answer to an open: %x", buf[:got])
	}
	send(punchAck, 7)
	send(punchAck, 0)
	time.Sleep(300 * time.Millisecond)
	if c := confirmed(); c != 0 {
		t.Fatalf("%d addresses confirmed by packets that answer nothing", c)
	}

	// The answer to a punch of this session counts, for a while.
	s.mu.Lock()
	s.nonces[0] = punchNonce{value: 0xfeedface, at: time.Now()}
	s.nonces[1] = punchNonce{value: 0xdecafbad, at: time.Now().Add(-2 * punchNonceLife)}
	s.mu.Unlock()
	send(punchAck, 0xdecafbad) // too old
	time.Sleep(300 * time.Millisecond)
	if c := confirmed(); c != 0 {
		t.Fatalf("%d addresses confirmed by an answer to a punch long over", c)
	}
	send(punchAck, 0xfeedface)
	eventually(t, 5*time.Second, "the echoed answer to confirm its address", func() bool { return confirmed() == 1 })

	// However many addresses answer, a session keeps a bounded number.
	for port := 20000; port < 20000+3*maxConfirmed; port++ {
		s.confirmed(&net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	}
	if c := confirmed(); c != maxConfirmed {
		t.Fatalf("%d addresses remembered, the bound is %d", c, maxConfirmed)
	}
}

// An address whose direct dial fails is forgotten, so it does not stay the
// one every later attempt goes to.
func TestAFailedDirectDialForgetsTheAddress(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	absent, _ := device(t, seed(2), identity.RoleClient, identity.RoleStorage)
	peer := absent.ID()
	n.permit(peer)
	s := a.Connect(peer).session

	// A socket that answers nothing, and the session not the dialer yet, so
	// confirming it starts no dial of its own.
	silent, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	addr := silent.LocalAddr().(*net.UDPAddr)
	s.mu.Lock()
	s.dialer = false
	s.seen[addr.String()] = true
	s.direct = addr
	s.mu.Unlock()

	s.dialDirect(addr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.direct != nil || s.seen[addr.String()] {
		t.Fatalf("after a failed dial the address is still remembered: direct %v, seen %v", s.direct, s.seen)
	}
}

// A punch that arrives from an address the hub never named, as a router
// that gives another port per destination makes it, is punched back at:
// the answer to that punch is what tells this device the address. A
// device with no session for the name sends the plain answer and nothing
// more, and a session punches back at a bounded number of addresses in
// one rendezvous period.
func TestAPunchFromAnUnexpectedAddressIsPunchedBack(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	absent, _ := device(t, seed(2), identity.RoleClient, identity.RoleStorage)
	peer := absent.ID()
	n.permit(peer)
	stranger, _ := device(t, seed(3), identity.RoleClient)
	packet := func(from identity.Key, kind byte, nonce uint64) []byte {
		b := make([]byte, punchLen)
		copy(b, punchMagic)
		b[len(punchMagic)] = kind
		copy(b[len(punchMagic)+1:], from[:])
		binary.BigEndian.PutUint64(b[len(punchMagic)+33:], nonce)
		return b
	}
	// What a socket gets back for one open: the kinds, and the number in
	// the punch back, if any.
	exchange := func(from identity.Key) (kinds []byte, nonce uint64, sock *net.UDPConn) {
		t.Helper()
		sock, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sock.Close() })
		if _, err := sock.WriteToUDP(packet(from, punchOpen, 7), a.LocalAddr()); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 2048)
		for {
			_ = sock.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
			got, _, err := sock.ReadFromUDP(buf)
			if err != nil {
				return kinds, nonce, sock
			}
			if got != punchLen {
				t.Fatalf("a packet of %d bytes for one of %d", got, punchLen)
			}
			kind := buf[len(punchMagic)]
			kinds = append(kinds, kind)
			if kind == punchOpen {
				nonce = binary.BigEndian.Uint64(buf[len(punchMagic)+33:])
			}
		}
	}

	listening(t, a)
	if kinds, _, _ := exchange(stranger.ID()); len(kinds) != 1 || kinds[0] != punchAck {
		t.Fatalf("with no session for the name: %v", kinds)
	}
	s := a.Connect(peer).session
	kinds, nonce, sock := exchange(peer)
	if len(kinds) != 2 || kinds[0] != punchAck || kinds[1] != punchOpen {
		t.Fatalf("with a session: %v", kinds)
	}
	// The answer to the punch back confirms the address it came from.
	if _, err := sock.WriteToUDP(packet(peer, punchAck, nonce), a.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "the punched-back address to be confirmed", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.seen[sock.LocalAddr().String()]
	})
	// A confirmed address is not punched back at again.
	if _, err := sock.WriteToUDP(packet(peer, punchOpen, 8), a.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	s.mu.Lock()
	backs := s.backs
	s.mu.Unlock()
	if backs != 1 {
		t.Fatalf("%d punches back after one new address", backs)
	}
	// And the number of addresses is bounded for the period.
	opens := 0
	for i := 0; i < punchBacks+4; i++ {
		kinds, _, _ := exchange(peer)
		for _, k := range kinds {
			if k == punchOpen {
				opens++
			}
		}
	}
	if opens != punchBacks-1 {
		t.Fatalf("%d more punches back, the bound leaves %d", opens, punchBacks-1)
	}
}

// A container runtime's bridge is no address a peer can use; a bridge an
// administrator made carries the LAN.
func TestInsideOnlyInterfaces(t *testing.T) {
	for name, want := range map[string]bool{
		"docker0": true, "br-0a1b2c3d4e5f": true, "veth1a2b3c4": true, "virbr0": true, "cni0": true, "podman1": true,
		"eth0": false, "en0": false, "br0": false, "br-lan": false, "vmbr0": false, "br-0a1b2c3d4e5g": false, "wlan0": false, "bridge0": false,
	} {
		if got := insideOnly(name); got != want {
			t.Errorf("insideOnly(%q) = %v", name, got)
		}
	}
}

// TestStatementsGoToAHubThatAsks: a hub whose welcome names the kinds of
// signed statements it takes is sent what the device has for it when the
// channel comes up and whatever the device signs after that, and the
// device hears what the hub kept. A hub that does not ask is sent none,
// and is not asked what to send.
func TestStatementsGoToAHubThatAsks(t *testing.T) {
	var mu sync.Mutex
	var kept [][]byte
	n := newTestNetProbe(t, false, "", func(c *hub.Config) {
		c.Statements = func(identity.Peer) map[string]uint64 { return map[string]uint64{"restore-test": 7} }
		c.OnStatement = func(_ identity.Peer, payload []byte) *wire.StatementAck {
			mu.Lock()
			defer mu.Unlock()
			kept = append(kept, append([]byte(nil), payload...))
			if payload[0] == 0 { // one the hub does not take: no acknowledgement
				return nil
			}
			return &wire.StatementAck{Kind: "restore-test", Seq: uint64(payload[0])}
		}
	})
	var held map[string]uint64
	var acks []wire.StatementAck
	a, _ := n.endpoint(seed(1), true, func(c *Config) {
		c.Statements = func(h map[string]uint64) [][]byte {
			mu.Lock()
			defer mu.Unlock()
			held = h
			return [][]byte{{8}, {9}}
		}
		c.OnStatementAck = func(ack wire.StatementAck) {
			mu.Lock()
			defer mu.Unlock()
			acks = append(acks, ack)
		}
	})
	eventually(t, 10*time.Second, "the hub kept what waited, in order, and said so", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(kept) == 2 && kept[0][0] == 8 && kept[1][0] == 9 && len(acks) == 2 && acks[0].Seq == 8 && acks[1].Seq == 9 && acks[0].Kind == "restore-test"
	})
	mu.Lock()
	if len(held) != 1 || held["restore-test"] != 7 {
		t.Errorf("what the hub's welcome said it holds: %v", held)
	}
	mu.Unlock()
	if sent := a.SendStatement("restore-test", []byte{10}); sent != 1 {
		t.Fatalf("a new statement was sent to %d hubs", sent)
	}
	if sent := a.SendStatement("scrub", []byte{11}); sent != 0 {
		t.Fatalf("a statement of a kind the hub did not ask for was sent to %d hubs", sent)
	}
	if sent := a.SendStatement("restore-test", []byte{0}); sent != 1 {
		t.Fatalf("sent to %d hubs", sent)
	}
	eventually(t, 10*time.Second, "the new one kept and acknowledged, the refused one not", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(kept) == 4 && kept[2][0] == 10 && kept[3][0] == 0 && len(acks) == 3 && acks[2].Seq == 10
	})
	// The channel is as it was: a refused statement costs nothing else.
	if st := a.Status(); len(st.Hubs) != 1 || !st.Hubs[0].Up {
		t.Fatalf("the hub channel after a statement the hub did not take: %+v", st.Hubs)
	}

	// A hub that takes no statements.
	plain := newTestNet(t, false)
	asked := false
	b, _ := plain.endpoint(seed(2), true, func(c *Config) {
		c.Statements = func(map[string]uint64) [][]byte { asked = true; return [][]byte{{1}} }
	})
	eventually(t, 10*time.Second, "the channel to the plain hub", func() bool {
		st := b.Status()
		return len(st.Hubs) == 1 && st.Hubs[0].Up
	})
	if sent := b.SendStatement("restore-test", []byte{1}); sent != 0 || asked {
		t.Fatalf("a hub that did not ask was sent %d statements, and the device was asked for them: %v", sent, asked)
	}
	// A hub with only one of the two hooks asks for nothing either.
	half := newTestNetProbe(t, false, "", func(c *hub.Config) {
		c.Statements = func(identity.Peer) map[string]uint64 { return map[string]uint64{"restore-test": 0} }
	})
	c, _ := half.endpoint(seed(3), true, func(c *Config) {
		c.Statements = func(map[string]uint64) [][]byte { asked = true; return nil }
	})
	eventually(t, 10*time.Second, "the channel to the hub that cannot keep statements", func() bool {
		st := c.Status()
		return len(st.Hubs) == 1 && st.Hubs[0].Up
	})
	if sent := c.SendStatement("restore-test", []byte{1}); sent != 0 || asked {
		t.Fatalf("a hub that cannot keep statements was sent %d", sent)
	}
}

// anotherHub starts one more hub of the test network, under the same
// policy, and answers it with where a device reaches it.
func (n *testNet) anotherHub(s byte) (*hub.Server, HubAddr) {
	n.t.Helper()
	hd, hid := device(n.t, seed(s), identity.RoleHub)
	n.permit(hd.ID())
	h, err := hub.Start(n.ctx, hub.Config{Identity: hid, Device: hd.ID(), Allow: n.allow, UDP: "127.0.0.1:0", Log: n.log})
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(func() { _ = h.Close() })
	return h, HubAddr{Key: hd.ID(), UDP: h.UDPAddr().String()}
}

// on says whether a hub has a device's channel.
func on(h *hub.Server, k identity.Key) bool {
	for _, c := range h.Status().Clients {
		if c.Device == k.String() {
			return true
		}
	}
	return false
}

// hubsOf is an endpoint's hub channels as its status has them: each hub's
// short key, in order, with "down" after one whose channel is not up.
func hubsOf(e *Endpoint) string {
	var out string
	for _, h := range e.Status().Hubs {
		out += " " + h.Hub
		if !h.Up {
			out += " down"
		}
	}
	return out
}

// The hubs of a running endpoint are the manifest's as it is now: one a
// revision adds is dialled without a restart, one it takes off is told
// goodbye and dialled no more, and a hub that stays keeps the channel it
// has. Until this, a device learned of a second hub at its next start.
func TestTheHubsFollowTheManifest(t *testing.T) {
	n := newTestNet(t, false)
	second, secondAt := n.anotherHub(101)
	a, ak := n.endpoint(seed(1), true, nil)
	b, bk := n.endpoint(seed(2), true, nil)
	firstAt := a.cfg.Hubs[0]
	first, two := " "+firstAt.Key.Short(), " "+firstAt.Key.Short()+" "+secondAt.Key.Short()
	eventually(t, 10*time.Second, "both devices on the first hub", func() bool { return on(n.hub, ak) && on(n.hub, bk) })
	if on(second, ak) || hubsOf(a) != first {
		t.Fatalf("before any revision lists the second hub: on it %v, hubs%s", on(second, ak), hubsOf(a))
	}
	since := a.Status().Hubs[0].Since

	// A revision lists one more.
	a.SetHubs([]HubAddr{firstAt, secondAt})
	eventually(t, 10*time.Second, "a channel to the hub the revision added", func() bool { return on(second, ak) && hubsOf(a) == two })
	if st := a.Status().Hubs[0]; !st.Since.Equal(since) || st.Reconnects != 0 {
		t.Errorf("the first hub's channel was not kept: up since %s, was %s; %d reconnects", st.Since, since, st.Reconnects)
	}
	if on(second, bk) || hubsOf(b) != first {
		t.Errorf("a device that was told nothing: on the second hub %v, hubs%s", on(second, bk), hubsOf(b))
	}
	// The same list again, as every revision that changes something else
	// gives it: both channels stay.
	sinceSecond := a.Status().Hubs[1].Since
	a.SetHubs([]HubAddr{firstAt, secondAt})
	time.Sleep(300 * time.Millisecond)
	if st := a.Status().Hubs; len(st) != 2 || !st[0].Since.Equal(since) || !st[1].Since.Equal(sinceSecond) || st[0].Reconnects+st[1].Reconnects != 0 {
		t.Errorf("the same hubs listed again: %+v", st)
	}
	// The order is the manifest's: the first hub that is up is the one
	// asked for a peer.
	a.SetHubs([]HubAddr{secondAt, firstAt})
	if got, want := hubsOf(a), " "+secondAt.Key.Short()+" "+firstAt.Key.Short(); got != want {
		t.Errorf("the hubs in another order:%s, want%s", got, want)
	}
	if st := a.Status().Hubs; !st[0].Since.Equal(sinceSecond) || !st[1].Since.Equal(since) {
		t.Errorf("a channel was opened again for a change of order: %+v", st)
	}

	// A revision takes the first hub off: it hears the goodbye, well
	// before the half minute after which it would give a silent device
	// up, and the devices reach each other through the second.
	b.SetHubs([]HubAddr{firstAt, secondAt})
	eventually(t, 10*time.Second, "the other device on the second hub", func() bool { return on(second, bk) })
	a.SetHubs([]HubAddr{secondAt})
	b.SetHubs([]HubAddr{secondAt})
	eventually(t, 10*time.Second, "the first hub to hear both devices go", func() bool { return !on(n.hub, ak) && !on(n.hub, bk) })
	if got := hubsOf(a); got != " "+secondAt.Key.Short() {
		t.Errorf("after the first hub was taken off:%s", got)
	}
	a.Connect(bk)
	roundTrip(t, a, bk, "through the hub that is left")
	// It is not dialled again.
	time.Sleep(1500 * time.Millisecond)
	if on(n.hub, ak) || on(n.hub, bk) {
		t.Error("a hub the manifest no longer lists was dialled again")
	}

	// A hub listed at another address is left where it was and dialled
	// there: at this one a socket is bound and nothing answers, and the
	// status says so.
	deaf, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer deaf.Close()
	gone := secondAt
	gone.UDP = deaf.LocalAddr().String()
	a.SetHubs([]HubAddr{gone})
	eventually(t, 10*time.Second, "the second hub to hear the device go", func() bool { return !on(second, ak) })
	if got := hubsOf(a); got != " "+secondAt.Key.Short()+" down" {
		t.Errorf("a hub listed where nothing answers:%s", got)
	}
	a.SetHubs([]HubAddr{secondAt})
	eventually(t, 10*time.Second, "the hub at its address again", func() bool { return on(second, ak) && hubsOf(a) == " "+secondAt.Key.Short() })

	// No hub at all, which no manifest that validates gives: every channel
	// closes. And an endpoint that closed takes no hubs.
	a.SetHubs(nil)
	eventually(t, 10*time.Second, "the last hub to hear the device go", func() bool { return !on(second, ak) })
	if got := hubsOf(a); got != "" {
		t.Errorf("no hubs listed:%s", got)
	}
	_ = a.Close()
	a.SetHubs([]HubAddr{firstAt, secondAt})
	time.Sleep(500 * time.Millisecond)
	if on(n.hub, ak) || on(second, ak) || hubsOf(a) != "" {
		t.Errorf("a closed endpoint dialled a hub: hubs%s", hubsOf(a))
	}
}

// A hub that was left while its welcome was awaited is left all the same:
// the carrier closes. The read that waits for the welcome does not look at
// the context, so without that the channel would stay for as long as the
// hub kept it, sending nothing, with the agent's status not listing it.
func TestAHubLeftBeforeItsWelcome(t *testing.T) {
	n := newTestNet(t, true)
	hd, hid := device(t, seed(102), identity.RoleHub)
	n.permit(hd.ID())
	ln, err := tls.Listen("tcp", "127.0.0.1:0", hid.ServerConfig(n.allow))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// It takes the device's hello and says nothing: opened counts the
	// carriers it has, closed the ones the device closed.
	opened, closed := make(chan struct{}, 8), make(chan struct{}, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if err := c.(*tls.Conn).Handshake(); err != nil {
					return
				}
				if _, _, err := wire.ReadFrame(c); err != nil {
					return
				}
				opened <- struct{}{}
				_, _ = io.Copy(io.Discard, c)
				closed <- struct{}{}
			}()
		}
	}()
	silent := HubAddr{Key: hd.ID(), TCP: ln.Addr().String()}
	a, _ := n.endpoint(seed(1), true, func(c *Config) { c.TCPOnly = true })
	a.SetHubs([]HubAddr{a.cfg.Hubs[0], silent})
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("the hub that says nothing was not dialled")
	}
	eventually(t, 10*time.Second, "the first hub's channel beside one that gives no welcome", func() bool {
		return hubsOf(a) == " "+n.hubKey.Short()+" "+hd.ID().Short()+" down"
	})
	a.SetHubs([]HubAddr{a.cfg.Hubs[0]})
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("the carrier to a hub that was left stayed open")
	}
	select {
	case <-opened:
		t.Fatal("a hub that was left was dialled again")
	case <-time.After(2500 * time.Millisecond):
	}
}
