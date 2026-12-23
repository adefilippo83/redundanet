package object

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// newSeat is a seat of the member with seed seedByte: a device key, a
// certificate whose one role is the seat's, and a secret of its own that
// its objects' keys are made from. It holds nothing of the member's.
func newSeat(t *testing.T, seedByte, deviceByte byte) (*owner, [32]byte) {
	t.Helper()
	var s identity.Seed
	s[0] = seedByte
	devSeed := make([]byte, 32)
	devSeed[0] = deviceByte
	dev, err := identity.DeviceKeyFromSeed(devSeed)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleSeat},
		IssuedAt: time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC), Serial: 2})
	if err != nil {
		t.Fatal(err)
	}
	var own [32]byte
	for i := range own {
		own[i] = deviceByte ^ byte(i)
	}
	return &owner{seed: s, member: s.MemberKey(), dev: dev, cert: cert}, own
}

func encodeOwnKey(t *testing.T, o *owner, own [32]byte, data []byte, p Params) *encoded {
	t.Helper()
	spool := bytes.NewReader(data)
	h, err := HashSpool(spool, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	e, err := EncodeOwnKey(spool, int64(len(data)), h, p, own, o.member)
	if err != nil {
		t.Fatal(err)
	}
	blocks := make([][][]byte, p.N)
	for i := range blocks {
		blocks[i] = make([][]byte, e.Geometry().Segments())
	}
	if err := e.Shares(context.Background(), func(share, segment int, b []byte) error {
		blocks[share][segment] = append([]byte(nil), b...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rc, err := e.ReadCap()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := Sign(e.Descriptor, o.dev, o.cert)
	if err != nil {
		t.Fatal(err)
	}
	return &encoded{Encoded: e, cap: rc, blocks: blocks, signed: sd}
}

// forge signs a descriptor with a device's key and certificate past the
// rule Sign keeps, as a program other than this agent could.
func forge(t *testing.T, d Descriptor, o *owner) *SignedDescriptor {
	t.Helper()
	body, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return &SignedDescriptor{Descriptor: d, Signature: o.dev.Sign(domainDescriptor, body), Certificate: *o.cert}
}

// An object a seat wrote has a descriptor of version 2: its key came from
// the seat's own secret. A device that holds the member secret reads it,
// and does not hold it to that secret, which it was never made from.
func TestAnObjectOfASeatIsRead(t *testing.T) {
	member := newOwner(t, 1, 11)
	seat, own := newSeat(t, 1, 31)
	data := pattern(2*DefaultSegmentSize+77, 6)
	p := DefaultParams(2, 4)
	e := encodeOwnKey(t, seat, own, data, p)
	if e.Descriptor.Version != DescriptorOwnKey || e.Descriptor.Owner != member.member {
		t.Fatalf("version %d, owner %s", e.Descriptor.Version, e.Descriptor.Owner.Short())
	}
	if err := e.signed.Verify("testnet"); err != nil {
		t.Fatal(err)
	}
	// Read by a device of the member, by a seat (which has no secret to
	// give), and by a device with another secret: all three alike.
	other := newOwner(t, 2, 22)
	for name, conv := range map[string]*[32]byte{"the member's secret": &member.conv, "no secret": nil, "another secret": &other.conv} {
		for _, shares := range [][]int{{0, 1}, {2, 3}, {1, 3}} {
			got, err := decode(t, e, conv, shares...)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("read with %s from the shares %v: %v", name, shares, err)
			}
		}
	}
	// What is held is still held: a block, the capability, the descriptor.
	bad := *e
	bad.blocks = [][][]byte{{append([]byte(nil), e.blocks[0][0]...), e.blocks[0][1], e.blocks[0][2]}, e.blocks[1], e.blocks[2], e.blocks[3]}
	bad.blocks[0][0][5] ^= 1
	if _, err := decode(t, &bad, &member.conv, 0, 1); err == nil {
		t.Fatal("a changed block of a seat's object was read")
	}
	rc := e.cap
	rc.Key[3] ^= 1
	var out bytes.Buffer
	if err := Decode(context.Background(), &out, rc, &e.Descriptor, &member.conv, e.sources(0, 1)); !errors.Is(err, ErrMismatch) {
		t.Fatalf("another key: %v", err)
	}

	// The same bytes by the same seat are the same object; by another
	// seat, and by a device of the member, they are other objects.
	again := encodeOwnKey(t, seat, own, data, p)
	if again.cap != e.cap {
		t.Fatal("the same bytes stored twice by one seat are two objects")
	}
	seat2, own2 := newSeat(t, 1, 32)
	e2 := encodeOwnKey(t, seat2, own2, data, p)
	m := encodeAll(t, member, data, p)
	if e2.Key == e.Key || m.Key == e.Key || e2.Key.StorageIndex() == e.Key.StorageIndex() || m.Key.StorageIndex() == e.Key.StorageIndex() {
		t.Fatal("another seat's object, or the member's, has the seat's key")
	}
	// With the member's own secret in the seat's place the key is the
	// member's, and the object is still another: the version is in the
	// descriptor, and the capability names the descriptor.
	same := encodeOwnKey(t, seat, member.conv, data, p)
	if same.Key != m.Key {
		t.Fatal("the key does not come from the secret and the plaintext alone")
	}
	if same.cap == m.cap || same.cap.DescriptorHash == m.cap.DescriptorHash {
		t.Fatal("an object of version 2 has the capability of the same object of version 1")
	}

	// An object of version 1 is held to the member's secret as before.
	if _, err := decode(t, m, &other.conv, 0, 1); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("an object of version 1 read with another member's secret: %v", err)
	}
	// And cannot be read as one of version 2, to get past that: the
	// capability names the descriptor as it was written.
	as2 := m.Descriptor
	as2.Version = DescriptorOwnKey
	if err := Decode(context.Background(), &out, m.cap, &as2, &other.conv, m.sources(0, 1)); !errors.Is(err, ErrMismatch) {
		t.Fatalf("an object of version 1 read as one of version 2: %v", err)
	}
}

// A seat signs version 2 and nothing else, and nobody else signs version
// 2: where it is signed, and wherever it is read.
func TestWhoSignsWhichVersion(t *testing.T) {
	member := newOwner(t, 1, 11)
	seat, own := newSeat(t, 1, 31)
	data := pattern(5000, 9)
	p := DefaultParams(2, 4)
	v1 := encodeAll(t, member, data, p)
	v2 := encodeOwnKey(t, seat, own, data, p)

	if _, err := Sign(v1.Descriptor, seat.dev, seat.cert); err == nil || !strings.Contains(err.Error(), "a seat signs") {
		t.Fatalf("a seat signed a descriptor of version 1: %v", err)
	}
	if _, err := Sign(v2.Descriptor, member.dev, member.cert); err == nil || !strings.Contains(err.Error(), "signed by a seat only") {
		t.Fatalf("a device that is no seat signed a descriptor of version 2: %v", err)
	}
	if err := forge(t, v1.Descriptor, seat).Verify("testnet"); err == nil || !strings.Contains(err.Error(), "a seat signs") {
		t.Fatalf("a descriptor of version 1 that a seat signed verified: %v", err)
	}
	if err := forge(t, v2.Descriptor, member).Verify("testnet"); err == nil || !strings.Contains(err.Error(), "signed by a seat only") {
		t.Fatalf("a descriptor of version 2 that a device that is no seat signed verified: %v", err)
	}
	// The two that are right, forged the same way, verify: the rule is
	// what refused the two above, and not the forging.
	for _, sd := range []*SignedDescriptor{forge(t, v1.Descriptor, member), forge(t, v2.Descriptor, seat), v1.signed, v2.signed} {
		if err := sd.Verify("testnet"); err != nil {
			t.Fatal(err)
		}
	}
	// It comes back from its encoding as it went, and still verifies.
	raw, err := v2.signed.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeSignedDescriptor(raw)
	if err != nil || back.Verify("testnet") != nil || back.Descriptor.Version != DescriptorOwnKey {
		t.Fatalf("a seat's signed descriptor through its encoding: %v", err)
	}

	// A version nobody knows is refused whole, by whoever signed it.
	for _, version := range []uint8{0, 3, 255} {
		d := v1.Descriptor
		d.Version = version
		for _, o := range []*owner{member, seat} {
			if _, err := Sign(d, o.dev, o.cert); err == nil {
				t.Errorf("a descriptor of version %d was signed", version)
			}
			if err := forge(t, d, o).Verify("testnet"); err == nil || !strings.Contains(err.Error(), "version") {
				t.Errorf("a descriptor of version %d verified: %v", version, err)
			}
		}
		var out bytes.Buffer
		if err := Decode(context.Background(), &out, v1.cap, &d, nil, v1.sources(0, 1)); err == nil {
			t.Errorf("an object of version %d was read", version)
		}
	}
}

// The bytes of a seat's object are pinned as the member's are: every
// agent of a network reads them.
func TestKnownAnswersOfASeat(t *testing.T) {
	seat, own := newSeat(t, 1, 31)
	data := pattern(3*DefaultSegmentSize+123, 0)
	e := encodeOwnKey(t, seat, own, data, DefaultParams(2, 4))
	got := map[string]string{
		"member":          seat.member.String(),
		"plaintext_hash":  e.PlaintextHash.String(),
		"key":             enc32(e.Key[:]),
		"storage_index":   e.Key.StorageIndex().String(),
		"ciphertext_hash": e.Descriptor.CiphertextHash.String(),
		"share_root_0":    e.Descriptor.ShareRoots[0].String(),
		"descriptor_hash": e.cap.DescriptorHash.String(),
		"read_cap":        e.cap.String(),
	}
	for k, v := range knownAnswersOfASeat {
		if got[k] != v {
			t.Errorf("%s: got %s, want %s", k, got[k], v)
		}
	}
	// The member and the plaintext are those of the member's own known
	// answers: what differs is the key, and what follows from it.
	if got["member"] != knownAnswers["member"] || got["plaintext_hash"] != knownAnswers["plaintext_hash"] {
		t.Fatal("the seat's known answers are not of the same member and bytes as the member's")
	}
	if got["key"] == knownAnswers["key"] || got["descriptor_hash"] == knownAnswers["descriptor_hash"] {
		t.Fatal("the seat's object is the member's")
	}
	// The descriptor, written out: the record of version 1 with a 2.
	raw, err := e.Descriptor.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := identity.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 10 || fields["version"] != uint64(2) {
		t.Fatalf("a descriptor of version 2 has %d fields and says version %v", len(fields), fields["version"])
	}
}

var knownAnswersOfASeat = map[string]string{
	"member":          "k7befm2kl4rlvlkuerza2pkeyxfaqkhif7k32s4zgqmi7y4zkt4q",
	"plaintext_hash":  "yfpjtkvmkg2yni2t52u22hsupmb4zaweb5uk767tlafoykjnyoea",
	"key":             "2eyqoqkvpht3as2qb2q7ih6osshur62yiau24iawy2g6kqtsyzxa",
	"storage_index":   "dil5qf35ypyeapajfv3hzdhp3e",
	"ciphertext_hash": "v36ivo2wswp5ty2iv4uz4utzhvor6dmkp63c6j2ajbzmf6dhkfhq",
	"share_root_0":    "j4qnty6zuhpbrkhdrig62bmadktxfo56277uikul43bbzbqamaoa",
	"descriptor_hash": "ikajnvw6wxxxxfqpo53f4a7eb7sjsud4sqqsjpmdjks6yfwari3q",
	"read_cap":        "rn:r1:2eyqoqkvpht3as2qb2q7ih6osshur62yiau24iawy2g6kqtsyzxa:ikajnvw6wxxxxfqpo53f4a7eb7sjsud4sqqsjpmdjks6yfwari3q:3145851",
}
