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

// A hub takes from a storage node that holds no key what a storage node
// sends (RFC 0006): its census, its share census, its reports of repair
// tasks and its statements, and it asks it for its statements. It takes
// no revocation from it, and hands none on. A certificate with the
// storage role alone is held the same. The revocation of a device with
// the client role is taken and handed on.
func TestAHubTakesNoRevocationFromAKeylessDevice(t *testing.T) {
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
			return map[string]uint64{"scrub": 3}
		},
		OnStatement: func(p identity.Peer, _ []byte) *wire.StatementAck { take(p, "statement"); return &wire.StatementAck{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = s.Close() })

	nodeKey, nodeID := testDevice(t, 1, identity.RoleStorage, identity.RoleKeyless)
	bareKey, bareID := testDevice(t, 1, identity.RoleStorage)
	plainKey, plainID := testDevice(t, 1, identity.RoleClient, identity.RoleStorage)
	watcherKey, watcherID := testDevice(t, 2, identity.RoleClient)
	node, nodeWelcome := welcomed(t, s, hubKey, nodeID)
	bare, bareWelcome := welcomed(t, s, hubKey, bareID)
	plain, _ := welcomed(t, s, hubKey, plainID)
	watcher, _ := welcomed(t, s, hubKey, watcherID)
	waitFor(t, 5*time.Second, "the four devices on the hub", func() bool {
		return connected(s, nodeKey) && connected(s, bareKey) && connected(s, plainKey) && connected(s, watcherKey)
	})
	if nodeWelcome.Statements["scrub"] != 3 || bareWelcome.Statements["scrub"] != 3 {
		t.Fatalf("the hub did not ask a storage node that holds no key for its statements: %v, %v", nodeWelcome.Statements, bareWelcome.Statements)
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

	for name, d := range map[string]struct {
		conn *tls.Conn
		key  identity.Key
	}{"with the word": {node, nodeKey}, "the storage role alone": {bare, bareKey}} {
		before := report(d.conn, watcherKey, 1)
		if len(before) != 1 || before[0] != wire.FrameStatementAck {
			t.Fatalf("%s: it was answered %v before its pong, not one acknowledgement of its statement", name, before)
		}
		mu.Lock()
		got := map[string]int{}
		for k, v := range took[d.key] {
			got[k] = v
		}
		mu.Unlock()
		for _, what := range []string{"asked for statements", "census", "shares", "task report", "statement"} {
			if got[what] != 1 {
				t.Errorf("%s: the hub took %q %d times, not once", name, what, got[what])
			}
		}
		if got["revocation"] != 0 {
			t.Errorf("%s: the hub took a revocation from it", name)
		}
		// Its revocation went to nobody.
		_ = watcher.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		if typ, _, err := wire.ReadFrame(watcher); err == nil {
			t.Fatalf("%s: a frame of type %d reached another device after its reports", name, typ)
		}
		_ = watcher.SetReadDeadline(time.Time{})
		if !connected(s, d.key) {
			t.Fatalf("%s: the hub dropped its channel", name)
		}
	}
	// The hub brings it together with another device as it does any device.
	if err := wire.NewWriter(node).Message(wire.FrameConnect, wire.Connect{Peer: plainKey}); err != nil {
		t.Fatal(err)
	}
	until(t, node, wire.FrameCandidates)
	until(t, plain, wire.FrameCandidates)

	// The same from a storage node with the client role: all is taken.
	report(plain, watcherKey, 2)
	mu.Lock()
	got := took[plainKey]
	mu.Unlock()
	for _, what := range []string{"asked for statements", "census", "shares", "task report", "revocation", "statement"} {
		if got[what] != 1 {
			t.Errorf("from a storage node with the client role the hub took %q %d times, not once", what, got[what])
		}
	}
	until(t, watcher, wire.FrameRevocation)
}

// What a hub takes from a storage node that holds no key is this list
// and nothing else. A frame that is added to the protocol has to be
// written here, with the answer, before this test passes: it is not such
// a node's by being new.
func TestTheFramesOfAKeylessDeviceArePinned(t *testing.T) {
	takes := map[string]bool{
		"FrameHello": true, "FrameConnect": true, "FrameSeek": true, "FrameRelay": true, "FramePing": true, "FramePong": true,
		// What a storage node reports.
		"FrameCensus": true, "FrameShares": true, "FrameTaskReport": true, "FrameStatement": true,
		// From a device with the client role, and not from it.
		"FrameRevocation": false, "FrameSeatsEnded": false,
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
		yes, known := takes[name]
		if !known {
			t.Errorf("%s is a frame of the protocol and this test does not say whether a hub takes it from a storage node that holds no key", name)
			continue
		}
		var typ byte
		for _, c := range m[2] {
			typ = typ*10 + byte(c-'0')
		}
		if keylessFrame(typ) != yes {
			t.Errorf("%s (%d): a hub takes it from such a node: %v, and the list says %v", name, typ, keylessFrame(typ), yes)
		}
		allowed[typ] = yes
		delete(takes, name)
	}
	for name := range takes {
		t.Errorf("%s is in this test and is no frame of the protocol", name)
	}
	for typ := 0; typ < 256; typ++ {
		if keylessFrame(byte(typ)) && !allowed[byte(typ)] {
			t.Errorf("a hub takes a frame of type %d from such a node, which the list does not name", typ)
		}
	}
}
