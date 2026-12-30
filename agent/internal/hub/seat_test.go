package hub

import (
	"context"
	"crypto/tls"
	"log/slog"
	"os"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// welcomed is channel, with the Welcome the hub sent.
func welcomed(t *testing.T, s *Server, hubKey identity.Key, id *identity.TLSIdentity) (*tls.Conn, wire.Welcome) {
	t.Helper()
	allow := func(identity.Peer) error { return nil }
	conn, err := tls.Dial("tcp", s.TCPAddr().String(), id.ClientConfig(hubKey, allow))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := wire.NewWriter(conn).Message(wire.FrameHello, wire.Hello{}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	typ, payload, err := wire.ReadFrame(conn)
	if err != nil || typ != wire.FrameWelcome {
		t.Fatalf("no welcome: type %d, %v", typ, err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	var w wire.Welcome
	if err := identity.UnmarshalLenient(payload, &w); err != nil {
		t.Fatal(err)
	}
	return conn, w
}

// until reads a channel's frames up to the first of a type, and returns
// the types that came before it.
func until(t *testing.T, conn *tls.Conn, want byte) []byte {
	t.Helper()
	var before []byte
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	for {
		typ, _, err := wire.ReadFrame(conn)
		if err != nil {
			t.Fatalf("no frame of type %d: %v (before it: %v)", want, err, before)
		}
		if typ == want {
			return before
		}
		before = append(before, typ)
	}
}

// A hub connects a seat and relays for it, and that is all (RFC 0005): it
// takes from it no census, no share census, no task report, no statement
// and no revocation, and asks it for no statement. The same frames from a
// device that is no seat are taken, each once.
func TestAHubTakesNoReportFromASeat(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	hubKey, hubID := testDevice(t, 100, identity.RoleHub)
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	var mu sync.Mutex
	took := map[identity.Key]map[string]int{}
	take := func(p identity.Peer, what string) {
		mu.Lock()
		defer mu.Unlock()
		if took[p.Device] == nil {
			took[p.Device] = map[string]int{}
		}
		took[p.Device][what]++
	}
	s, err := Start(ctx, Config{Identity: hubID, Device: hubKey, Allow: func(identity.Peer) error { return nil }, UDP: "127.0.0.1:0", TCP: "127.0.0.1:0", Log: log,
		OnCensus:     func(p identity.Peer, _ string, _ wire.Census) { take(p, "census") },
		OnShares:     func(p identity.Peer, _ *wire.ShareCensus) { take(p, "shares") },
		OnTaskReport: func(p identity.Peer, _ *wire.TaskReport) { take(p, "task report") },
		OnRevocation: func(p identity.Peer, _ *identity.SignedRevocation) bool { take(p, "revocation"); return true },
		Statements: func(p identity.Peer) map[string]uint64 {
			take(p, "asked for statements")
			return map[string]uint64{"backup": 3}
		},
		OnStatement: func(p identity.Peer, _ []byte) *wire.StatementAck { take(p, "statement"); return &wire.StatementAck{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = s.Close() })

	seatKey, seatID := testDevice(t, 1, identity.RoleSeat)
	plainKey, plainID := testDevice(t, 1, identity.RoleClient)
	watcherKey, watcherID := testDevice(t, 2, identity.RoleClient)
	seat, seatWelcome := welcomed(t, s, hubKey, seatID)
	plain, plainWelcome := welcomed(t, s, hubKey, plainID)
	watcher, _ := welcomed(t, s, hubKey, watcherID)
	waitFor(t, 5*time.Second, "the three devices on the hub", func() bool {
		return connected(s, seatKey) && connected(s, plainKey) && connected(s, watcherKey)
	})
	if len(seatWelcome.Statements) != 0 {
		t.Fatalf("the hub asked a seat for statements: %v", seatWelcome.Statements)
	}
	if plainWelcome.Statements["backup"] != 3 {
		t.Fatalf("the hub did not ask a device that is no seat for its statements: %v", plainWelcome.Statements)
	}

	var memberSeed identity.Seed
	memberSeed[0] = 1
	report := func(conn *tls.Conn, of identity.Key, serial uint64) []byte {
		t.Helper()
		w := wire.NewWriter(conn)
		rv, err := identity.Revoke(memberSeed, identity.Revocation{Network: "testnet", Device: of, Serial: serial})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []struct {
			typ byte
			v   any
		}{
			{wire.FrameCensus, wire.Census{Version: "9.9.9"}},
			{wire.FrameShares, wire.ShareCensus{}},
			{wire.FrameTaskReport, wire.TaskReport{}},
			{wire.FrameRevocation, rv},
		} {
			if err := w.Message(f.typ, f.v); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Frame(wire.FrameStatement, []byte("a statement")); err != nil {
			t.Fatal(err)
		}
		// The hub reads a channel's frames in turn: when the pong is
		// here, it is done with everything before the ping.
		if err := w.Frame(wire.FramePing, nil); err != nil {
			t.Fatal(err)
		}
		return until(t, conn, wire.FramePong)
	}

	if before := report(seat, watcherKey, 1); len(before) != 0 {
		t.Fatalf("the hub answered a seat's reports with the frames %v", before)
	}
	mu.Lock()
	n := len(took[seatKey])
	mu.Unlock()
	if n != 0 {
		t.Fatalf("the hub took from a seat: %v", took[seatKey])
	}
	// Its revocation went to nobody.
	_ = watcher.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if typ, _, err := wire.ReadFrame(watcher); err == nil {
		t.Fatalf("a frame of type %d reached another device after a seat's reports", typ)
	}
	_ = watcher.SetReadDeadline(time.Time{})

	// The seat's channel is up, and the hub brings it together with
	// another device as it does any device.
	if !connected(s, seatKey) {
		t.Fatal("the hub dropped the seat's channel")
	}
	if err := wire.NewWriter(seat).Message(wire.FrameConnect, wire.Connect{Peer: plainKey}); err != nil {
		t.Fatal(err)
	}
	until(t, seat, wire.FrameCandidates)
	until(t, plain, wire.FrameCandidates)

	// The same from a device that is no seat: each is taken.
	before := report(plain, watcherKey, 2)
	if len(before) != 1 || before[0] != wire.FrameStatementAck {
		t.Fatalf("a device that is no seat was answered %v before its pong, not one acknowledgement of its statement", before)
	}
	mu.Lock()
	got := took[plainKey]
	mu.Unlock()
	for _, what := range []string{"asked for statements", "census", "shares", "task report", "revocation", "statement"} {
		if got[what] != 1 {
			t.Errorf("from a device that is no seat the hub took %q %d times, not once", what, got[what])
		}
	}
	until(t, watcher, wire.FrameRevocation)
}

// What a hub takes from a seat is this list and nothing else. A frame
// that is added to the protocol has to be written here, with the answer,
// before this test passes: it is not a seat's by being new.
func TestTheFramesOfASeatArePinned(t *testing.T) {
	seats := map[string]bool{
		"FrameHello": true, "FrameConnect": true, "FrameSeek": true, "FrameRelay": true, "FramePing": true, "FramePong": true,
		// From a device, and not from a seat.
		"FrameCensus": false, "FrameShares": false, "FrameTaskReport": false, "FrameRevocation": false, "FrameSeatsEnded": false, "FrameStatement": false,
		// From a hub to a device: a hub reads none of them from anybody.
		"FrameWelcome": false, "FrameCandidates": false, "FrameError": false, "FrameTask": false, "FrameRelease": false, "FrameStatementAck": false,
	}
	src, err := os.ReadFile("../wire/wire.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^\s*(Frame[A-Za-z]+)\s+byte\s*=\s*([0-9]+)`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 17 {
		t.Fatalf("read %d frame types from the protocol's source, fewer than there are", len(found))
	}
	allowed := map[byte]bool{}
	for _, m := range found {
		name := m[1]
		yes, known := seats[name]
		if !known {
			t.Errorf("%s is a frame of the protocol and this test does not say whether a hub takes it from a seat", name)
			continue
		}
		var typ byte
		for _, c := range m[2] {
			typ = typ*10 + byte(c-'0')
		}
		if seatFrame(typ) != yes {
			t.Errorf("%s (%d): a hub takes it from a seat: %v, and the list says %v", name, typ, seatFrame(typ), yes)
		}
		allowed[typ] = yes
		delete(seats, name)
	}
	for name := range seats {
		t.Errorf("%s is in this test and is no frame of the protocol", name)
	}
	for typ := 0; typ < 256; typ++ {
		if seatFrame(byte(typ)) && !allowed[byte(typ)] {
			t.Errorf("a hub takes a frame of type %d from a seat, which the list does not name", typ)
		}
	}
}
