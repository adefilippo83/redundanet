package shareproto

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// has waits for what the server holds of an object to be as wanted: a put
// that was left is known to the server a moment after the client let go.
func hasSoon(t *testing.T, w *world, c *Client, o *obj, want func(*Presence) bool) *Presence {
	t.Helper()
	var p *Presence
	for i := 0; i < 100; i++ {
		var err error
		p, err = c.Has(w.ctx, w.server.dev.ID(), o.sd.Descriptor.Owner, o.sd.Descriptor.StorageIndex)
		if err != nil {
			t.Fatal(err)
		}
		if want(p) {
			return p
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the server holds %+v", p)
	return nil
}

func complete(p *Presence, n uint8) bool {
	if p == nil {
		return false
	}
	for _, c := range p.Complete {
		if c == n {
			return true
		}
	}
	return false
}

// A share of an object of one segment is stored in one exchange, the
// block leaving with the request, whatever the server holds of it: nothing,
// a share that was begun, every block of one never completed, or the
// share itself.
func TestAShareOfOneSegmentIsSentWhole(t *testing.T) {
	w := newWorld(t)
	c, ctx, _ := client(t, w, w.server)
	peer := w.server.dev.ID()
	o := encode(t, w.server, 5000, 1)
	if o.sd.Descriptor.Geometry().Segments() != 1 {
		t.Fatal("the object of this test has one segment")
	}
	si := o.sd.Descriptor.StorageIndex

	// Nothing held: stored and complete.
	if err := c.PutWhole(ctx, peer, o.sd, 1, o.blocks[1][0]); err != nil {
		t.Fatal(err)
	}
	if p := hasSoon(t, w, c, o, func(p *Presence) bool { return complete(p, 1) }); len(p.Complete) != 1 || len(p.Partial) != 0 {
		t.Fatalf("after the first share: %+v", p)
	}
	var got []byte
	if _, err := c.GetShare(ctx, peer, w.server.key, si, 1, 0, 0, o.sd.Descriptor.Geometry(), func(_ int, b []byte) error { got = b; return nil }); err != nil || !bytes.Equal(got, o.blocks[1][0]) {
		t.Fatalf("the share does not read back: %v", err)
	}
	// Held already: nothing to do, and no error.
	if err := c.PutWhole(ctx, peer, o.sd, 1, o.blocks[1][0]); err != nil {
		t.Fatalf("a share the server holds: %v", err)
	}
	// Begun and left before a block went: the server reads the block.
	ps, err := c.BeginPut(ctx, peer, o.sd, 2)
	if err != nil {
		t.Fatal(err)
	}
	ps.Abandon()
	hasSoon(t, w, c, o, func(p *Presence) bool { _, ok := p.Partial[2]; return p != nil && ok })
	if err := c.PutWhole(ctx, peer, o.sd, 2, o.blocks[2][0]); err != nil {
		t.Fatalf("a share that was begun: %v", err)
	}
	hasSoon(t, w, c, o, func(p *Presence) bool { return complete(p, 2) })
	// Its one block received and the share never completed: the server
	// names no segment, reads no block and completes what it has.
	left, err := w.st.BeginPut(o.sd, 3)
	if err != nil {
		t.Fatal(err)
	}
	if err := left.WriteBlock(0, o.blocks[3][0]); err != nil {
		t.Fatal(err)
	}
	left.Abort()
	if p := hasSoon(t, w, c, o, func(p *Presence) bool { return p != nil && p.Partial[3] == 1 }); complete(p, 3) {
		t.Fatalf("a share left with its block is complete: %+v", p)
	}
	if err := c.PutWhole(ctx, peer, o.sd, 3, o.blocks[3][0]); err != nil {
		t.Fatalf("a share whose block the server had: %v", err)
	}
	if p := hasSoon(t, w, c, o, func(p *Presence) bool { return complete(p, 3) }); len(p.Complete) != 3 || len(p.Partial) != 0 {
		t.Fatalf("at the end: %+v", p)
	}
}

// What a server refuses of a put it refuses of one sent whole, with the
// same status, and a block that is not the share's is not kept.
func TestAShareSentWholeIsRefusedAsAnyOther(t *testing.T) {
	w := newWorld(t)
	c, ctx, _ := client(t, w, w.server)
	peer := w.server.dev.ID()
	o := encode(t, w.server, 5000, 2)

	// Not the share's block: the server checks it against the signed root.
	wrong := append([]byte(nil), o.blocks[0][0]...)
	wrong[7] ^= 1
	if err := c.PutWhole(ctx, peer, o.sd, 0, wrong); !isStatus(err, StatusBad) {
		t.Fatalf("a block that is not the share's: %v", err)
	}
	hasSoon(t, w, c, o, func(p *Presence) bool { return p == nil || (!complete(p, 0) && len(p.Partial) == 0) })
	if err := c.PutWhole(ctx, peer, o.sd, 0, o.blocks[0][0]); err != nil {
		t.Fatalf("the right block after the wrong one: %v", err)
	}
	// Over the owner's cap.
	w.pol.mu.Lock()
	w.pol.capFor[w.server.key] = 100
	w.pol.mu.Unlock()
	if err := c.PutWhole(ctx, peer, o.sd, 1, o.blocks[1][0]); !isStatus(err, StatusQuota) {
		t.Fatalf("over the cap: %v", err)
	}
	w.pol.mu.Lock()
	delete(w.pol.capFor, w.server.key)
	w.pol.mu.Unlock()
	// Another member's device.
	stranger := newMember(t, 2, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[stranger.key] = true
	w.pol.mu.Unlock()
	sc, sctx, _ := client(t, w, stranger)
	if err := sc.PutWhole(sctx, peer, o.sd, 1, o.blocks[1][0]); !isStatus(err, StatusRefused) {
		t.Fatalf("another member storing the object: %v", err)
	}
	if p := hasSoon(t, w, c, o, func(p *Presence) bool { return complete(p, 0) }); len(p.Complete) != 1 || len(p.Partial) != 0 {
		t.Fatalf("after the refusals: %+v", p)
	}

	// An object of more segments is not sent this way, and a block of
	// the wrong size is not sent at all: neither reaches the server.
	big := encode(t, w.server, 3*8192, 3)
	if err := c.PutWhole(ctx, peer, big.sd, 0, big.blocks[0][0]); err == nil {
		t.Fatal("an object of three segments was sent whole")
	}
	if err := c.PutWhole(ctx, peer, o.sd, 2, o.blocks[2][0][:10]); err == nil {
		t.Fatal("a block of the wrong size was sent")
	}
	if p, err := c.Has(ctx, peer, w.server.key, big.sd.Descriptor.StorageIndex); err != nil || p != nil {
		t.Fatalf("the server heard of the larger object: %+v %v", p, err)
	}
}

// A block the server never reads, because it holds the share, costs the
// connection nothing. A connection carries a bounded number of streams at
// once, and a server that kept a stream until it had read it to the end
// would be out of them after about a thousand such puts: it lets go of
// the stream when it has answered (Handle, since 3.0.0), and this is what
// sending a block ahead of the answer rests on.
func TestSharesSentWholeAndNotReadReleaseTheirStreams(t *testing.T) {
	w := newWorld(t)
	c, ctx, _ := client(t, w, w.server)
	peer := w.server.dev.ID()
	o := encode(t, w.server, 5000, 4)
	if err := c.PutWhole(ctx, peer, o.sd, 0, o.blocks[0][0]); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1300; i++ {
		if err := c.PutWhole(ctx, peer, o.sd, 0, o.blocks[0][0]); err != nil {
			t.Fatalf("put %d of a share the server holds: %v", i, err)
		}
	}
}

// A storage node is a server of its own backups, over an in-process pair
// in place of the mesh: a share sent whole goes the same way there, and a
// block its own server does not read, because it holds the share or
// refuses it, blocks nothing.
func TestAShareIsSentWholeToThisDevicesOwnServer(t *testing.T) {
	w := newWorld(t)
	self := identity.Peer{Device: w.server.dev.ID(), Member: w.server.key, Certificate: w.server.cert}
	c := NewClient(LocalOpener(self, w.srv.Handle))
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Second)
	defer cancel()
	peer := w.server.dev.ID()
	// A segment as large as the test's parameters allow: its block is the
	// largest a share of one segment has.
	o := encode(t, w.server, int(params.SegmentSize), 5)
	if o.sd.Descriptor.Geometry().Segments() != 1 {
		t.Fatal("the object of this test has one segment")
	}
	for n := uint8(0); n < 2; n++ {
		if err := c.PutWhole(ctx, peer, o.sd, n, o.blocks[n][0]); err != nil {
			t.Fatalf("share %d: %v", n, err)
		}
	}
	p, err := c.Has(ctx, peer, w.server.key, o.sd.Descriptor.StorageIndex)
	if err != nil || p == nil || len(p.Complete) != 2 || len(p.Partial) != 0 {
		t.Fatalf("has: %+v %v", p, err)
	}
	var got []byte
	if _, err := c.GetShare(ctx, peer, w.server.key, o.sd.Descriptor.StorageIndex, 1, 0, 0, o.sd.Descriptor.Geometry(), func(_ int, b []byte) error { got = b; return nil }); err != nil || !bytes.Equal(got, o.blocks[1][0]) {
		t.Fatalf("the share does not read back: %v", err)
	}
	for i := 0; i < 200; i++ {
		if err := c.PutWhole(ctx, peer, o.sd, 0, o.blocks[0][0]); err != nil {
			t.Fatalf("put %d of a share the server holds: %v", i, err)
		}
	}
	w.pol.mu.Lock()
	w.pol.capFor[w.server.key] = 100
	w.pol.mu.Unlock()
	for i := 0; i < 200; i++ {
		if err := c.PutWhole(ctx, peer, o.sd, 2, o.blocks[2][0]); !isStatus(err, StatusQuota) {
			t.Fatalf("put %d over the cap: %v", i, err)
		}
	}
	w.pol.mu.Lock()
	delete(w.pol.capFor, w.server.key)
	w.pol.mu.Unlock()
	if err := c.PutWhole(ctx, peer, o.sd, 2, o.blocks[2][0]); err != nil {
		t.Fatalf("with room again: %v", err)
	}
}
