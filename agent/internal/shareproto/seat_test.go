package shareproto

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// seatOf is a seat of a member: a device key and a certificate, signed
// with the member's phrase, whose one role is the seat's. It holds no
// secret of the member: its objects' keys come from a secret of its own.
func seatOf(t *testing.T, m *member) (*member, [32]byte) {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(m.seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: time.Now(), Serial: 9})
	if err != nil {
		t.Fatal(err)
	}
	tlsID, err := identity.NewTLSIdentity(dev, cert)
	if err != nil {
		t.Fatal(err)
	}
	var own [32]byte
	copy(own[:], dev.Seed())
	own[0] ^= 0x5a
	return &member{seed: m.seed, key: m.key, dev: dev, cert: cert, tls: tlsID}, own
}

// encodeOwn is encode for a seat: an object of version 2.
func encodeOwn(t *testing.T, seat *member, own [32]byte, n int, salt byte) *obj {
	t.Helper()
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i*13+1) ^ salt
	}
	r := bytes.NewReader(data)
	h, _ := object.HashSpool(r, int64(n))
	e, err := object.EncodeOwnKey(r, int64(n), h, params, own, seat.key)
	if err != nil {
		t.Fatal(err)
	}
	blocks := make([][][]byte, params.N)
	for i := range blocks {
		blocks[i] = make([][]byte, e.Geometry().Segments())
	}
	_ = e.Shares(context.Background(), func(share, seg int, b []byte) error { blocks[share][seg] = append([]byte(nil), b...); return nil })
	sd, err := object.Sign(e.Descriptor, seat.dev, seat.cert)
	if err != nil {
		t.Fatal(err)
	}
	rc, _ := e.ReadCap()
	return &obj{sd: sd, blocks: blocks, data: data, cap: rc}
}

// as is a client for a device as it is, on the mesh, connected to the
// storage server.
func as(t *testing.T, w *world, m *member) (*Client, context.Context) {
	t.Helper()
	ep := w.endpoint(t, m, nil)
	ep.Connect(w.server.dev.ID())
	ctx, cancel := context.WithTimeout(w.ctx, 60*time.Second)
	t.Cleanup(cancel)
	return NewClient(ep.OpenStream), ctx
}

// notASeats says that a request was refused because a seat made it, and
// for no other reason.
func notASeats(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == StatusRefused && se.Message == seatRefused
}

func refusedWith(err error, status, words string) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == status && strings.Contains(se.Message, words)
}

// forgedDelete is a delete token a seat signed, past the rule SignDelete
// keeps, as a program other than this agent could.
func forgedDelete(t *testing.T, m *member, si object.StorageIndex, dh object.Hash, issued time.Time) *DeleteToken {
	t.Helper()
	tk := &DeleteToken{Network: "testnet", Member: m.key, Device: m.dev.ID(), StorageIndex: si, DescriptorHash: dh, IssuedAt: issued.UTC().Truncate(time.Second), Certificate: *m.cert}
	body, err := identity.Marshal(deleteBody{tk.Network, tk.Member, tk.Device, tk.StorageIndex, tk.DescriptorHash, tk.IssuedAt})
	if err != nil {
		t.Fatal(err)
	}
	tk.Signature = m.dev.Sign(domainDelete, body)
	return tk
}

func forgedRoot(t *testing.T, m *member, version uint64, ciphertext []byte) *RootEnvelope {
	t.Helper()
	e := &RootEnvelope{Network: "testnet", Member: m.key, Device: m.dev.ID(), Version: version, Ciphertext: ciphertext, Certificate: *m.cert}
	body, err := identity.Marshal(rootBody{e.Network, e.Member, e.Device, e.Version, e.Ciphertext})
	if err != nil {
		t.Fatal(err)
	}
	e.Signature = m.dev.Sign(domainRoot, body)
	return e
}

// A storage server holds a seat to its list (RFC 0005), over the mesh,
// by the certificate the seat connected with. A seat stores an object it
// signed itself, reads a share of an object of its member and asks whether
// one is there. Everything else a device of the member may ask is refused
// to it, and what a seat signed is refused whoever brings it. Each of the
// refused requests, made by a device of the same member that is no seat,
// is taken: the refusal is the seat's.
func TestAStorageServerHoldsASeatToItsList(t *testing.T) {
	w := newWorld(t)
	server := w.server.dev.ID()
	alice := newMember(t, 2, identity.RoleClient)
	bob := newMember(t, 3, identity.RoleClient)
	w.pol.mu.Lock()
	w.pol.active[alice.key], w.pol.active[bob.key] = true, true
	w.pol.mu.Unlock()
	laptop, lctx, laptopDev := client(t, w, alice)
	bobs, bctx, _ := client(t, w, bob)
	seat, own := seatOf(t, alice)
	sc, sctx := as(t, w, seat)

	// What the member holds before the seat comes: an object and a root.
	mine := encode(t, alice, 3*8192+5, 4)
	mineSI := mine.sd.Descriptor.StorageIndex
	mineHash, _ := mine.sd.Descriptor.Hash()
	for n := uint8(0); n < 3; n++ {
		if err := put(t, lctx, laptop, server, mine, n); err != nil {
			t.Fatal(err)
		}
	}
	root, err := SignRoot("testnet", laptopDev.dev, laptopDev.cert, 7, []byte("the laptop's root"))
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.PutRoot(lctx, server, root); err != nil {
		t.Fatal(err)
	}
	theirs := encode(t, bob, 2*8192, 5)
	if err := put(t, bctx, bobs, server, theirs, 0); err != nil {
		t.Fatal(err)
	}

	// What a seat may ask.
	seats := encodeOwn(t, seat, own, 2*8192+9, 6)
	seatsSI := seats.sd.Descriptor.StorageIndex
	if seats.sd.Descriptor.Version != object.DescriptorOwnKey {
		t.Fatalf("a seat's object has a descriptor of version %d", seats.sd.Descriptor.Version)
	}
	for n := uint8(0); n < 2; n++ {
		if err := put(t, sctx, sc, server, seats, n); err != nil {
			t.Fatalf("a seat stores a share of its own object: %v", err)
		}
	}
	if p, err := sc.Has(sctx, server, alice.key, seatsSI); err != nil || p == nil || len(p.Complete) != 2 || p.Owner != alice.key {
		t.Fatalf("a seat asks whether its object is there: %+v %v", p, err)
	}
	read := func(c *Client, ctx context.Context, o *obj, conv *[32]byte) error {
		src := func(n int) Source {
			return Source{Share: n, Client: c, Peer: server, Owner: alice.key, StorageIndex: o.sd.Descriptor.StorageIndex, Geometry: o.sd.Descriptor.Geometry()}
		}
		srcs, release, err := Sources(ctx, 30*time.Second, []Source{src(0), src(1)})
		defer release()
		if err != nil {
			return err
		}
		var out bytes.Buffer
		if err := object.Decode(ctx, &out, o.cap, &o.sd.Descriptor, conv, srcs); err != nil {
			return err
		}
		if !bytes.Equal(out.Bytes(), o.data) {
			return errors.New("other bytes came back")
		}
		return nil
	}
	if err := read(sc, sctx, seats, nil); err != nil {
		t.Fatalf("a seat reads its own object: %v", err)
	}
	// An object of its member that another device wrote: the shares are
	// given, as to any device of the member. The key is the keeping
	// device's to give.
	if err := read(sc, sctx, mine, nil); err != nil {
		t.Fatalf("a seat reads a share of an object of its member: %v", err)
	}
	// And a device of the member reads what the seat wrote, with the
	// member's secret in its hand: nothing is held to it.
	if err := read(laptop, lctx, seats, &alice.conv); err != nil {
		t.Fatalf("a device of the member reads a seat's object: %v", err)
	}
	// Without naming the owner, a seat is answered for its member's.
	hasUnnamed := func(c *Client, ctx context.Context, si object.StorageIndex) (*Presence, error) {
		st, resp, err := c.exchange(ctx, server, &Request{Type: TypeHas, StorageIndex: si})
		if err != nil {
			return nil, err
		}
		done(st)
		return resp.Presence, nil
	}
	if p, err := hasUnnamed(sc, sctx, mineSI); err != nil || p == nil || p.Owner != alice.key {
		t.Fatalf("a seat's question that names no owner: %+v %v", p, err)
	}

	// What it may not.
	later := time.Now().Add(store.Immunity + 2*time.Hour)
	laptopToken, err := SignDelete("testnet", laptopDev.dev, laptopDev.cert, mineSI, mineHash, later)
	if err != nil {
		t.Fatal(err)
	}
	seatToken := forgedDelete(t, seat, mineSI, mineHash, later)
	seatRoot := forgedRoot(t, seat, 9, []byte("a seat's root"))
	rv, err := identity.Revoke(alice.seed, identity.Revocation{Network: "testnet", Device: laptopDev.dev.ID()})
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]error{}
	_, refused["a delete token of its own"] = sc.Delete(sctx, server, seatToken)
	_, refused["a delete token of a device of the member"] = sc.Delete(sctx, server, laptopToken)
	refused["an object brought back"] = sc.Undelete(sctx, server, mineSI)
	_, refused["the list of the member's objects"] = sc.List(sctx, server)
	refused["a root of its own"] = sc.PutRoot(sctx, server, seatRoot)
	refused["a root of a device of the member"] = sc.PutRoot(sctx, server, root)
	_, refused["the member's roots"] = sc.GetRoots(sctx, server, alice.key)
	_, refused["what the member holds"] = sc.Usage(sctx, server)
	refused["a revocation"] = sc.Revoke(sctx, server, rv)
	_, _, refused["a request nobody knows"] = sc.exchange(sctx, server, &Request{Type: "take-over"})
	_, _, refused["a status"] = sc.exchange(sctx, server, &Request{Type: TypeView})
	_, _, refused["an action"] = sc.exchange(sctx, server, &Request{Type: TypeAct, Action: "backup-run"})
	for what, err := range refused {
		if !notASeats(err) {
			t.Errorf("a seat asked for %s: %v", what, err)
		}
	}
	if _, err := SignDelete("testnet", seat.dev, seat.cert, mineSI, mineHash, later); err == nil {
		t.Error("a seat signed a delete token")
	}
	if _, err := SignRoot("testnet", seat.dev, seat.cert, 9, []byte("x")); err == nil {
		t.Error("a seat signed a root")
	}

	// Of what it may ask, only its own.
	if err := put(t, sctx, sc, server, mine, 3); !refusedWith(err, StatusRefused, "signed itself") {
		t.Errorf("a seat stored a share of an object another device signed: %v", err)
	}
	if err := put(t, sctx, sc, server, theirs, 1); !refusedWith(err, StatusRefused, "own member") {
		t.Errorf("a seat stored a share of another member's object: %v", err)
	}
	// A descriptor of version 1 with the seat's own signature, as a
	// program other than this agent could make it.
	asMember := *mine.sd
	body, _ := asMember.Descriptor.Encode()
	asMember.Signature, asMember.Certificate = seat.dev.Sign("object-descriptor", body), *seat.cert
	if err := sc.PutShare(sctx, server, &asMember, 3, func(s int) ([]byte, error) { return mine.blocks[3][s], nil }); !refusedWith(err, StatusBad, "a seat signs") {
		t.Errorf("a seat stored under a descriptor of version 1 that it signed: %v", err)
	}
	theirSI := theirs.sd.Descriptor.StorageIndex
	if _, err := sc.Has(sctx, server, bob.key, theirSI); !refusedWith(err, StatusRefused, "own member") {
		t.Errorf("a seat asked about another member's object: %v", err)
	}
	if _, err := sc.GetShare(sctx, server, bob.key, theirSI, 0, 0, 0, theirs.sd.Descriptor.Geometry(), func(int, []byte) error { return nil }); !refusedWith(err, StatusRefused, "own member") {
		t.Errorf("a seat read a share of another member's object: %v", err)
	}
	// By the storage index alone it is answered for its member's object
	// and never for another's: of this one its member holds nothing. A
	// device that is no seat is answered for the only object under the
	// index, as before objects were kept by owner.
	if p, err := hasUnnamed(sc, sctx, theirSI); err != nil || p != nil {
		t.Errorf("a seat asked about another member's object without naming the owner: %+v %v", p, err)
	}
	if p, err := hasUnnamed(laptop, lctx, theirSI); err != nil || p == nil || p.Owner != bob.key {
		t.Errorf("a device that is no seat asked the same: %+v %v", p, err)
	}

	// What a seat signed is refused whoever brings it.
	if _, err := laptop.Delete(lctx, server, seatToken); !refusedWith(err, StatusBad, "a seat signs no delete token") {
		t.Errorf("a delete token a seat signed, brought by a device of the member: %v", err)
	}
	if err := laptop.PutRoot(lctx, server, seatRoot); !refusedWith(err, StatusBad, "a seat signs no root") {
		t.Errorf("a root a seat signed, brought by a device of the member: %v", err)
	}

	// Nothing of the member's was touched by any of it.
	if p, err := laptop.Has(lctx, server, alice.key, mineSI); err != nil || p == nil || len(p.Complete) != 3 || p.Tombstoned {
		t.Fatalf("the member's object after the seat's requests: %+v %v", p, err)
	}
	roots, err := laptop.GetRoots(lctx, server, alice.key)
	if err != nil || len(roots) != 1 || roots[0].Version != 7 || roots[0].Device != laptopDev.dev.ID() {
		t.Fatalf("the member's roots after the seat's requests: %+v %v", roots, err)
	}
	w.pol.mu.Lock()
	revoked := len(w.pol.revoked)
	w.pol.mu.Unlock()
	if revoked != 0 {
		t.Fatalf("the server kept %d revocations a seat handed it", revoked)
	}
	listed, err := laptop.List(lctx, server)
	if err != nil || len(listed) != 2 {
		t.Fatalf("the member's objects: %+v %v", listed, err)
	}
	for _, l := range listed {
		if l.Tombstoned {
			t.Fatalf("an object of the member is tombstoned: %+v", l)
		}
	}

	// The same requests by a device of the member that is no seat: taken.
	if _, err := laptop.Usage(lctx, server); err != nil {
		t.Errorf("usage, by a device that is no seat: %v", err)
	}
	if err := laptop.Revoke(lctx, server, rv); err != nil {
		t.Errorf("a revocation, by a device that is no seat: %v", err)
	}
	// A share of the seat's object, under the seat's own descriptor: a
	// device of the member may store one, as it may of any object of its
	// member.
	if err := put(t, lctx, laptop, server, seats, 2); err != nil {
		t.Errorf("a share of a seat's object, stored by a device of the member: %v", err)
	}
	w.setNow(later.Add(time.Hour))
	if p, err := laptop.Delete(lctx, server, laptopToken); err != nil || p == nil || !p.Tombstoned {
		t.Errorf("a delete token, by a device that is no seat: %+v %v", p, err)
	}
	if err := laptop.Undelete(lctx, server, mineSI); err != nil {
		t.Errorf("an object brought back, by a device that is no seat: %v", err)
	}
	// The seat's own object is deleted by a device of the member, as the
	// keeping device's cleanup does.
	seatsHash, _ := seats.sd.Descriptor.Hash()
	tk, err := SignDelete("testnet", laptopDev.dev, laptopDev.cert, seatsSI, seatsHash, later)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := laptop.Delete(lctx, server, tk); err != nil || p == nil || !p.Tombstoned {
		t.Errorf("a seat's object deleted by a device of the member: %+v %v", p, err)
	}
}

// What a seat may ask is this list and nothing else. A request that is
// added to the protocol has to be written here, with the answer, before
// this test passes: it is not a seat's by being new.
func TestTheRequestsOfASeatArePinned(t *testing.T) {
	seats := map[string]bool{
		"TypePut": true, "TypeGet": true, "TypeHas": true, "TypeBucket": true,
		"TypePutRoot": false, "TypeGetRoots": false, "TypeDelete": false, "TypeUndelete": false, "TypeList": false,
		"TypeRevoke": false, "TypeSeatsEnded": false, "TypeUsage": false, "TypeView": false, "TypeAct": false,
	}
	src, err := os.ReadFile("proto.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^\s*(Type[A-Za-z]+)\s*=\s*"([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 13 {
		t.Fatalf("read %d request types from the protocol's source, fewer than there are", len(found))
	}
	for _, m := range found {
		name, typ := m[1], m[2]
		yes, known := seats[name]
		if !known {
			t.Errorf("%s is a request of the protocol and this test does not say whether a seat may make it", name)
			continue
		}
		if seatMay(typ) != yes {
			t.Errorf("%s (%q): a seat may ask it: %v, and the list says %v", name, typ, seatMay(typ), yes)
		}
		delete(seats, name)
	}
	for name := range seats {
		t.Errorf("%s is in this test and is no request of the protocol", name)
	}
	for _, typ := range []string{"", "take-over", "PUT", "put ", "roots"} {
		if seatMay(typ) {
			t.Errorf("a seat may ask %q, which is no request of the protocol", typ)
		}
	}
}

// A device of its member gives a seat no status and starts nothing for
// it. A question about a bucket is handed on with the seat's certificate,
// for the S3 interface to answer as it answers a seat.
func TestADeviceGivesASeatNoStatusAndStartsNothing(t *testing.T) {
	alice := newMember(t, 2, identity.RoleClient)
	seat, _ := seatOf(t, alice)
	var views, acts int
	var asked []identity.Peer
	remote := &Remote{Member: alice.key,
		View: func() ([]byte, error) { views++; return []byte(`{}`), nil },
		Act:  func(string) error { acts++; return nil },
		Bucket: func(_ context.Context, p identity.Peer, ask []byte) ([]byte, error) {
			asked = append(asked, p)
			return append([]byte("heard "), ask...), nil
		}}
	handle := Serve(nil, remote, nil)
	ctx := context.Background()
	far := remoteKey(t)
	sc := NewClient(LocalOpener(identity.Peer{Device: seat.dev.ID(), Member: seat.key, Certificate: seat.cert}, handle))
	if _, err := sc.View(ctx, far); !notASeats(err) {
		t.Errorf("a seat asked for a device's status: %v", err)
	}
	for _, action := range []string{"backup-run", "restore-test", "anything"} {
		if err := sc.Act(ctx, far, action); !notASeats(err) {
			t.Errorf("a seat started %q on a device: %v", action, err)
		}
	}
	if views != 0 || acts != 0 {
		t.Fatalf("a seat was given %d views and started %d things", views, acts)
	}
	if b, err := sc.Bucket(ctx, far, []byte("q")); err != nil || string(b) != "heard q" || len(asked) != 1 || !asked[0].Seat() || asked[0].Device != seat.dev.ID() {
		t.Fatalf("a seat's question about a bucket: %q %v, handed on %d times", b, err, len(asked))
	}
	// A device of the same member that is no seat: both are its own.
	lc := NewClient(LocalOpener(identity.Peer{Device: alice.dev.ID(), Member: alice.key, Certificate: alice.cert}, handle))
	if _, err := lc.View(ctx, far); err != nil || views != 1 {
		t.Errorf("a device that is no seat asked for the status: %v", err)
	}
	if err := lc.Act(ctx, far, "backup-run"); err != nil || acts != 1 {
		t.Errorf("a device that is no seat started something: %v", err)
	}
	if _, err := lc.Bucket(ctx, far, []byte("q")); err != nil || len(asked) != 2 || asked[1].Seat() {
		t.Errorf("a question of a device that is no seat: %v", err)
	}
	// A seat of another member is another member's device first.
	other := newMember(t, 3, identity.RoleClient)
	theirs, _ := seatOf(t, other)
	oc := NewClient(LocalOpener(identity.Peer{Device: theirs.dev.ID(), Member: theirs.key, Certificate: theirs.cert}, handle))
	if _, err := oc.Bucket(ctx, far, []byte("q")); !refusedWith(err, StatusRefused, "own member") || len(asked) != 2 {
		t.Errorf("another member's seat asked about a bucket: %v", err)
	}
}
