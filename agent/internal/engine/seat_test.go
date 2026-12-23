package engine

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// A device of the member, with the member secret in its hand, reads an
// object that a seat of the member wrote (RFC 0005): whole and a range of
// it, on a grid of real storage servers that held the seat to its list.
// The object's key came from the seat's own secret, so the reader does not
// hold it to the member's. An object of its own it still does.
func TestAnObjectOfASeatIsReadByADeviceOfTheMember(t *testing.T) {
	g, alice, bob := newGrid(t)
	e, _ := g.engineFor(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	seat := deviceOf(t, alice.seed, identity.RoleSeat)
	ep := g.endpoint(t, seat, nil)
	for dev := range g.servers {
		ep.Connect(dev)
	}
	c := shareproto.NewClient(ep.OpenStream)
	var own [32]byte
	copy(own[:], seat.dev.Seed())
	own[31] ^= 0x77
	data := pattern(2*object.DefaultSegmentSize+41, 5)
	spool := bytes.NewReader(data)
	ph, err := object.HashSpool(spool, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := object.EncodeOwnKey(spool, int64(len(data)), ph, object.DefaultParams(2, 4), own, alice.key)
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
	blocks := make([][][]byte, 4)
	for i := range blocks {
		blocks[i] = make([][]byte, enc.Geometry().Segments())
	}
	if err := enc.Shares(ctx, func(share, seg int, b []byte) error { blocks[share][seg] = append([]byte(nil), b...); return nil }); err != nil {
		t.Fatal(err)
	}
	// Three of the four shares: two on one server and one on the other.
	for n, dev := range map[uint8]identity.Key{0: alice.dev.ID(), 1: alice.dev.ID(), 2: bob.dev.ID()} {
		n := n
		if err := c.PutShare(ctx, dev, sd, n, func(s int) ([]byte, error) { return blocks[n][s], nil }); err != nil {
			t.Fatalf("the seat stores share %d: %v", n, err)
		}
	}

	var out bytes.Buffer
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("a device of the member reads a seat's object: %v", err)
	}
	out.Reset()
	rng := &Range{Offset: object.DefaultSegmentSize - 7, Length: 300}
	if err := e.Get(ctx, rc, &out, rng); err != nil || !bytes.Equal(out.Bytes(), data[rng.Offset:rng.Offset+rng.Length]) {
		t.Fatalf("a range of a seat's object: %v", err)
	}
	h, err := e.Check(ctx, rc)
	if err != nil || !h.Readable || h.Placed || len(h.Shares) != 3 {
		t.Fatalf("where a seat's object is: %+v %v", h, err)
	}
	// The owner's own repair does not make a seat's object again: it says
	// so, and stores nothing under a descriptor of its own.
	if _, err := e.Repair(ctx, rc); !errors.Is(err, ErrSeatsObject) {
		t.Fatalf("the owner's repair of a seat's object: %v", err)
	}
	if h, _ := e.Check(ctx, rc); h == nil || len(h.Shares) != 3 {
		t.Fatalf("after the repair that was not made: %+v", h)
	}
	// The same bytes stored by the device of the member are another
	// object, under the member's secret, and are held to it when read.
	mine, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if mine == rc || mine.Key == rc.Key {
		t.Fatal("the member's object of the same bytes is the seat's")
	}
	out.Reset()
	if err := e.Get(ctx, mine, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("the member's own object: %v", err)
	}
}
