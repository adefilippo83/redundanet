package repair

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/transport"
)

// An object a seat wrote (RFC 0005), whose key came from no secret of the
// member, is repaired as any other: the hub counts its shares, a storage
// node makes the lost one again from the shares that are left, with no
// key at all, and stores it under the descriptor the seat signed. A
// device of the member reads the object through the share that was made.
func TestAnObjectOfASeatIsRepairedWithoutTheOwner(t *testing.T) {
	restore := transport.SetCensusTiming(500*time.Millisecond, 200*time.Millisecond)
	defer restore()
	g, members := newGrid(t)
	ctx, cancel := context.WithTimeout(g.ctx, 5*time.Minute)
	defer cancel()

	seat := deviceOf(t, members[0].seed, identity.RoleSeat)
	g.permit(seat.dev.ID())
	ep, err := transport.Start(g.ctx, transport.Config{Identity: seat.tls, Device: seat.dev.ID(), Allow: g.allow, Hubs: []transport.HubAddr{{Key: g.hubKey, UDP: g.hub.UDPAddr().String()}},
		Listen: "127.0.0.1:0", LoopbackCandidates: true, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ep.Close() })
	for _, s := range g.m.Storage {
		ep.Connect(s.Device)
	}
	sc := shareproto.NewClient(ep.OpenStream)
	var own [32]byte
	copy(own[:], seat.dev.Seed())
	own[7] ^= 0x33
	data := pattern(2*object.DefaultSegmentSize+777, 9)
	spool := bytes.NewReader(data)
	ph, err := object.HashSpool(spool, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := object.EncodeOwnKey(spool, int64(len(data)), ph, object.DefaultParams(2, 3), own, members[0].key)
	if err != nil {
		t.Fatal(err)
	}
	sd, err := object.Sign(enc.Descriptor, seat.dev, seat.cert)
	if err != nil {
		t.Fatal(err)
	}
	rc, err := enc.ReadCap()
	if err != nil {
		t.Fatal(err)
	}
	blocks := make([][][]byte, 3)
	for i := range blocks {
		blocks[i] = make([][]byte, enc.Geometry().Segments())
	}
	if err := enc.Shares(ctx, func(share, seg int, b []byte) error { blocks[share][seg] = append([]byte(nil), b...); return nil }); err != nil {
		t.Fatal(err)
	}
	// One share on each node, as a device that stores places them.
	for n, m := range members {
		n := uint8(n)
		if err := sc.PutShare(ctx, m.dev.ID(), sd, n, func(s int) ([]byte, error) { return blocks[n][s], nil }); err != nil {
			t.Fatalf("the seat stores share %d: %v", n, err)
		}
	}
	si := rc.Key.StorageIndex()
	eventually(t, 60*time.Second, "the placement table to show the seat's object placed", func() bool {
		o, ok := g.object(si)
		return ok && o.Placed && o.Spread == 3
	})

	// One node dies, and its share stops counting. The clock is moved
	// only when the hub has let the node's channel go: a census of the
	// node that the hub took after it would count the node as seen then.
	victim := g.nodes[members[2].dev.ID()]
	g.stopNode(victim)
	eventually(t, 60*time.Second, "the hub to let the dead node's channel go", func() bool {
		for _, cl := range g.hub.Status().Clients {
			if cl.Device == members[2].dev.ID().String() {
				return false
			}
		}
		return true
	})
	g.advance(73 * time.Hour)
	eventually(t, 60*time.Second, "the dead node's share to stop counting", func() bool {
		o, ok := g.object(si)
		return ok && o.Spread == 2 && o.Need == "repair" && len(o.Missing) == 1 && o.Missing[0] == 2
	})

	// The hub issues a task and a surviving node makes the share again.
	// The seat is gone by then, as a device that came for an hour is.
	_ = ep.Close()
	g.col.Schedule(ctx)
	if st := g.col.Status(); st.Grid.RepairRunning != 1 {
		t.Fatalf("no task issued for a seat's object: %+v", st.Grid)
	}
	eventually(t, 90*time.Second, "the seat's object to be fully placed again", func() bool {
		o, ok := g.object(si)
		return ok && o.Placed && len(o.Shares) == 3
	})
	g.col.Schedule(ctx)
	if st := g.col.Status(); st.Grid.RepairRunning != 0 || st.Grid.RepairDone != 1 || st.Grid.RepairFailed != 0 {
		t.Fatalf("after the repair of a seat's object: %+v", st.Grid)
	}

	// A device of the member reads it, the share that was made among the
	// ones it is read from: only two nodes are left.
	e := g.laptop(members[0])
	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a device of the member reads the repaired object: %v", err)
	}
	h, err := e.Check(ctx, rc)
	if err != nil || !h.Placed || len(h.Shares) != 3 {
		t.Fatalf("the seat's object after the repair: %+v %v", h, err)
	}
	// A storage node did the work. The seat was gone, and the device of
	// the member came after.
	var made *node
	for _, n := range g.nodes {
		if n != victim && n.worker.Status().Done == 1 {
			made = n
		}
	}
	if made == nil {
		t.Fatal("no worker reports a task done")
	}
}
