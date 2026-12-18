package engine

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A server the transport has had no path to for a while is not asked what
// it holds and is not offered a share. The request to it would wait the
// moment a request gives such a peer and then fail, and a question to
// every server took that long each time: with one server switched off, a
// run that asked about 20,000 objects waited eleven hours for it.
func TestAServerOutOfReachIsNotWaitedFor(t *testing.T) {
	g, alice, bob := newGrid(t)
	laptop := deviceOf(t, alice.seed, identity.RoleClient)
	ep := g.endpoint(t, laptop, nil)
	for dev := range g.servers {
		ep.Connect(dev)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var mu sync.Mutex
	opened := map[identity.Key]int{}
	away := map[identity.Key]bool{}
	everyone := false
	client := shareproto.NewClient(func(ctx context.Context, peer identity.Key) (wire.Stream, string, error) {
		mu.Lock()
		opened[peer]++
		mu.Unlock()
		return ep.OpenStream(ctx, peer)
	})
	e, err := New(Config{Network: "testnet", Member: alice.key, Secret: alice.seed.Secret(), Device: laptop.dev, Cert: laptop.cert,
		Manifest: func() *manifest.Manifest { return g.m }, Client: client, DB: db, SpoolDir: t.TempDir(), Timeout: 5 * time.Second, Now: g.clock, Log: g.log,
		NoPath: func(k identity.Key) bool {
			mu.Lock()
			defer mu.Unlock()
			return everyone || away[k]
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	streams := func(dev identity.Key) int {
		mu.Lock()
		defer mu.Unlock()
		n := opened[dev]
		opened[dev] = 0
		return n
	}
	aliceServer, bobServer := alice.dev.ID(), bob.dev.ID()

	// Both servers in reach: an object is placed in full, and a check
	// asks both.
	first := pattern(100_000, 1)
	rc, err := e.Put(ctx, bytes.NewReader(first), int64(len(first)))
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.Check(ctx, rc)
	if err != nil || h.Asked != 2 || h.Answered != 2 || !h.Placed {
		t.Fatalf("with both servers in reach: %+v %v", h, err)
	}
	if streams(aliceServer) == 0 || streams(bobServer) == 0 {
		t.Fatal("a server in reach was not asked")
	}

	// Bob's server out of reach: it is counted as asked and not as
	// answering, and no stream is opened to it.
	mu.Lock()
	away[bobServer] = true
	mu.Unlock()
	h, err = e.Check(ctx, rc)
	if err != nil || h.Asked != 2 || h.Answered != 1 || !h.Readable || h.Placed {
		t.Fatalf("with one server out of reach: %+v %v", h, err)
	}
	if a, b := streams(aliceServer), streams(bobServer); a == 0 || b != 0 {
		t.Fatalf("a check opened %d streams to the server in reach and %d to the one out of reach", a, b)
	}
	// An upload offers it nothing: every share goes to the server in
	// reach in one pass, which is where the second pass put them when the
	// offer to the other had been waited for and refused.
	second := pattern(120_000, 2)
	rc2, err := e.Put(ctx, bytes.NewReader(second), int64(len(second)))
	if err != nil {
		t.Fatal(err)
	}
	if a, b := streams(aliceServer), streams(bobServer); a == 0 || b != 0 {
		t.Fatalf("an upload opened %d streams to the server in reach and %d to the one out of reach", a, b)
	}
	if h, err = e.Check(ctx, rc2); err != nil || !h.Readable || len(h.Holders[aliceServer]) != 4 || len(h.Holders[bobServer]) != 0 {
		t.Fatalf("the object stored with one server out of reach: %+v %v", h, err)
	}
	// And the question whether the member stores these bytes already.
	if got, ok, err := e.Has(ctx, object.Sum(second), int64(len(second))); err != nil || !ok || got != rc2 {
		t.Fatalf("has, with one server out of reach: %v %v", ok, err)
	}
	if b := streams(bobServer); b != 0 {
		t.Fatalf("%d streams to the server out of reach", b)
	}

	// It is back: asked again at once.
	mu.Lock()
	away[bobServer] = false
	mu.Unlock()
	streams(aliceServer)
	if h, err = e.Check(ctx, rc); err != nil || h.Answered != 2 || !h.Placed {
		t.Fatalf("with the server back: %+v %v", h, err)
	}
	if streams(bobServer) == 0 {
		t.Fatal("the server that came back was not asked")
	}

	// Whatever the transport says of it, this device's own server is
	// reached in process and is never left out.
	mu.Lock()
	everyone = true
	mu.Unlock()
	if e.noPath(laptop.dev.ID()) || !e.noPath(bobServer) {
		t.Fatal("the device's own key is taken for a server out of reach")
	}
	if h, err = e.Check(ctx, rc); err != nil || h.Asked != 2 || h.Answered != 0 {
		t.Fatalf("with every server out of reach: %+v %v", h, err)
	}
}
