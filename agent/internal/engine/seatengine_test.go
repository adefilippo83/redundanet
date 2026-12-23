package engine

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// seatEngine is the engine of an agent that runs on a seat of the
// member: its certificate has the one role, and it is given no secret.
func (g *grid) seatEngine(t *testing.T, m *member) (*Native, *member) {
	t.Helper()
	seat := deviceOf(t, m.seed, identity.RoleSeat)
	ep := g.endpoint(t, seat, nil)
	for dev := range g.servers {
		ep.Connect(dev)
	}
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	e, err := New(Config{Network: "testnet", Member: m.key, Device: seat.dev, Cert: seat.cert,
		Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(ep.OpenStream), DB: db, SpoolDir: t.TempDir(), Timeout: 5 * time.Second, Now: g.clock, Log: g.log})
	if err != nil {
		t.Fatal(err)
	}
	return e, seat
}

// An agent on a seat stores an object and reads it, on storage servers
// that hold the seat to its list: the object has a descriptor of version
// 2 and a key from the seat's own secret, a device of the member reads
// it, the seat reads what a device of the member wrote, and the same
// bytes stored twice by the seat are one object. Everything a seat keeps
// none of, its engine refuses before a server is asked.
func TestTheEngineOfASeat(t *testing.T) {
	g, alice, _ := newGrid(t)
	laptop, _ := g.engineFor(t, alice)
	e, seat := g.seatEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	data := pattern(300_000, 0x51)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("a seat stores an object: %v", err)
	}
	desc, err := laptop.Describe(ctx, rc)
	if err != nil {
		t.Fatal(err)
	}
	if desc.Version != object.DescriptorOwnKey {
		t.Fatalf("the object a seat stored has a descriptor of version %d", desc.Version)
	}
	ph, err := object.HashSpool(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if rc.Key != object.DeriveKey(object.OwnSecret(seat.dev), ph, desc.Params()) {
		t.Fatal("the key of a seat's object is not from the seat's own secret")
	}
	if rc.Key == object.DeriveKey(object.ConvergenceSecret(alice.seed.Secret()), ph, desc.Params()) {
		t.Fatal("the key of a seat's object is the one the member's secret gives")
	}
	// The seat reads its own, whole and a range, and so does a device of
	// the member.
	for who, eng := range map[string]*Native{"the seat": e, "a device of the member": laptop} {
		var got bytes.Buffer
		if err := eng.Get(ctx, rc, &got, nil); err != nil || !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("%s reads the seat's object: %v", who, err)
		}
		got.Reset()
		if err := eng.Get(ctx, rc, &got, &Range{Offset: 70_000, Length: 1234}); err != nil || !bytes.Equal(got.Bytes(), data[70_000:71_234]) {
			t.Fatalf("%s reads a range of the seat's object: %v", who, err)
		}
	}
	// The same bytes again are the same object, found and not stored.
	if again, held, err := e.Has(ctx, ph, int64(len(data))); err != nil || !held || again != rc {
		t.Fatalf("the seat asks whether it holds the bytes: %v %v", held, err)
	}
	if again, err := e.Put(ctx, bytes.NewReader(data), int64(len(data))); err != nil || again != rc {
		t.Fatalf("the same bytes stored twice by a seat are two objects: %v", err)
	}
	// Another seat of the member makes another object of them.
	other, _ := g.seatEngine(t, alice)
	if rc2, err := other.Put(ctx, bytes.NewReader(data), int64(len(data))); err != nil || rc2.Key == rc.Key {
		t.Fatalf("another seat's object of the same bytes: %v", err)
	}

	// What a device of the member wrote, the seat reads, given its
	// capability: the last check, the key under the member's secret, is
	// the one it cannot make.
	theirs := pattern(120_000, 0x52)
	trc, err := laptop.Put(ctx, bytes.NewReader(theirs), int64(len(theirs)))
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := e.Get(ctx, trc, &got, nil); err != nil || !bytes.Equal(got.Bytes(), theirs) {
		t.Fatalf("the seat reads an object of the member: %v", err)
	}
	if h, err := e.Check(ctx, trc); err != nil || !h.Readable {
		t.Fatalf("the seat asks where an object of the member is: %+v %v", h, err)
	}

	// A seat keeps nothing.
	if _, err := e.PutRoot(ctx, Root{}); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat writes a root: %v", err)
	}
	if _, err := e.GetRoots(ctx, alice.key); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat reads the roots: %v", err)
	}
	if _, err := e.Usage(ctx); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat asks what the member holds: %v", err)
	}
	if _, err := e.ListObjects(ctx); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat lists the member's objects: %v", err)
	}
	if err := e.Delete(ctx, rc); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat deletes: %v", err)
	}
	if _, err := e.UndeleteByIndex(ctx, rc.Key.StorageIndex(), nil); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat brings an object back: %v", err)
	}
	if _, err := e.Repair(ctx, rc); !errors.Is(err, ErrSeat) {
		t.Errorf("a seat repairs: %v", err)
	}
	// And is still there after all it was refused.
	got.Reset()
	if err := laptop.Get(ctx, rc, &got, nil); err != nil || !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("the seat's object after what the seat was refused: %v", err)
	}
}

// The bytes of a seat's object that the member's cleanup deleted are
// stored again by the seat: its upload clears the tombstone, as an
// upload of the owner's does, and the object is whole and read again. A
// seat asks for nothing to be brought back, and needs not to.
func TestASeatStoresAgainWhatWasDeleted(t *testing.T) {
	g, alice, _ := newGrid(t)
	laptop, _ := g.engineFor(t, alice)
	e, _ := g.seatEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	data := pattern(200_000, 0x53)
	rc, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	g.advance(8 * 24 * time.Hour)
	res, err := laptop.DeleteByIndex(ctx, rc.Key.StorageIndex(), rc.DescriptorHash)
	if err != nil || res.Tombstoned != 2 || res.Answered != 2 {
		t.Fatalf("a device of the member deletes the seat's object: %+v %v", res, err)
	}
	if h, _ := laptop.Check(ctx, rc); h.Readable || !h.Tombstoned {
		t.Fatalf("the seat's object after the delete: %+v", h)
	}
	if _, held, _ := e.Has(ctx, object.Sum(data), int64(len(data))); held {
		t.Fatal("a seat counts its deleted object as held")
	}
	again, err := e.Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil || again != rc {
		t.Fatalf("a seat stores again the bytes of its deleted object: %v", err)
	}
	if h, _ := laptop.Check(ctx, rc); !h.Placed || h.Tombstoned {
		t.Fatalf("the seat's object after it was stored again: %+v", h)
	}
	for who, eng := range map[string]*Native{"the seat": e, "a device of the member": laptop} {
		var got bytes.Buffer
		if err := eng.Get(ctx, rc, &got, nil); err != nil || !bytes.Equal(got.Bytes(), data) {
			t.Fatalf("%s reads the object that was stored again: %v", who, err)
		}
	}
}

// A seat holds no key of the member: an engine with a seat's
// certificate that is handed the member's secret does not start.
func TestAnEngineOfASeatTakesNoSecret(t *testing.T) {
	g, alice, _ := newGrid(t)
	seat := deviceOf(t, alice.seed, identity.RoleSeat)
	db, err := localdb.Open(t.TempDir(), g.clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = New(Config{Network: "testnet", Member: alice.key, Secret: alice.seed.Secret(), Device: seat.dev, Cert: seat.cert,
		Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(nil), DB: db, SpoolDir: t.TempDir(), Log: g.log})
	if err == nil {
		t.Fatal("an engine on a seat started with the member's secret")
	}
}

// The secret a seat makes its objects' keys from is pinned: a seat that
// stores the same bytes after an update makes the same object.
func TestTheOwnSecretOfADeviceIsPinned(t *testing.T) {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	dev, err := identity.DeviceKeyFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	own := object.OwnSecret(dev)
	const want = "354cde23ffe4117268afd3e160b66e94dddde70931eb3dbb295ce7fe2b5869c3"
	if got := hex.EncodeToString(own[:]); got != want {
		t.Fatalf("the own secret of the fixed device key is %s", got)
	}
	var s identity.Seed
	copy(s[:], seed)
	if own == object.ConvergenceSecret(s.Secret()) {
		t.Fatal("the own secret is a member's convergence secret")
	}
}
