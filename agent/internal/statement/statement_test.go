package statement

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// The member, the device and the certificate of the tests, made of fixed
// bytes so that what is signed is the same on every run.
func signer(t *testing.T, network string) (*identity.DeviceKey, *identity.SignedCertificate) {
	t.Helper()
	var s identity.Seed
	for i := range s {
		s[i] = byte(i + 1)
	}
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(0xa0 + i)
	}
	dev, err := identity.DeviceKeyFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(s, identity.Certificate{Network: network, Device: dev.ID(), Roles: []string{identity.RoleClient},
		IssuedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	return dev, cert
}

func test() RestoreTest {
	return RestoreTest{
		Head:       Head{Seq: 7, At: time.Date(2026, 12, 6, 11, 30, 25, 900, time.FixedZone("", 3600))},
		SnapshotAt: time.Date(2026, 12, 6, 9, 10, 28, 0, time.UTC),
		Sets:       2, SetsTested: 1, Files: 1300, Bytes: 8702264,
		Sampled: 20, Read: 19, ReadBytes: 412345, Compared: 17, Failed: 1,
	}
}

func keysOf(t *testing.T, body []byte) []string {
	t.Helper()
	var m map[string]any
	if err := cbor.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The statement's bytes and its signature are pinned: a change to a field,
// to the order or to the domain is a change of format, and this test is
// what says so.
func TestKnownAnswers(t *testing.T) {
	dev, cert := signer(t, "kat")
	s, err := SignRestoreTest(dev, cert, test())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(s.Body), bodyKAT; got != want {
		t.Errorf("the statement's bytes:\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(s.Signature), signatureKAT; got != want {
		t.Errorf("the signature:\n got %s\nwant %s", got, want)
	}
	sent, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(sent)
	if got, want := hex.EncodeToString(sum[:]), sentKAT; got != want {
		t.Errorf("the statement as it is sent hashes to %s, expected %s (%d bytes)", got, want, len(sent))
	}
	if s.Kind != "restore-test" {
		t.Errorf("the kind, which is the domain signed under: %q", s.Kind)
	}
	// The same with the walk's fields, which a test that does not walk
	// leaves out whole.
	if got, want := strings.Join(keysOf(t, s.Body), " "), "at bytes compared device failed files member network read read_bytes sampled seq sets sets_tested snapshot_at v"; got != want {
		t.Errorf("the fields of a statement without a walk:\n got %s\nwant %s", got, want)
	}
	walking := test()
	walking.CycleSince, walking.CycleFiles, walking.CycleBytes, walking.CycleDays = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), 640, 4100200, 90
	w, err := SignRestoreTest(dev, cert, walking)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(w.Body), walkingKAT; got != want {
		t.Errorf("the bytes of a statement with a walk:\n got %s\nwant %s", got, want)
	}
	if got := keysOf(t, w.Body); len(got) != 20 {
		t.Errorf("the fields of a statement with a walk: %v", got)
	}
}

// What a statement carries: numbers, times, two keys and the network's
// name, and no other text.
func TestItCarriesNoText(t *testing.T) {
	dev, cert := signer(t, "kat")
	s, err := SignRestoreTest(dev, cert, test())
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := cbor.Unmarshal(s.Body, &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range m {
		switch v := v.(type) {
		case string:
			if k != "network" || v != "kat" {
				t.Errorf("%s is a text: %q", k, v)
			}
		case []byte:
			if (k != "member" && k != "device") || len(v) != 32 {
				t.Errorf("%s is %d bytes", k, len(v))
			}
		case uint64:
		default:
			t.Errorf("%s is a %T", k, v)
		}
	}
}

func TestVerify(t *testing.T) {
	dev, cert := signer(t, "kat")
	s, err := SignRestoreTest(dev, cert, test())
	if err != nil {
		t.Fatal(err)
	}
	sent, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(sent)
	if err != nil {
		t.Fatal(err)
	}
	h, err := back.Verify("kat")
	if err != nil {
		t.Fatal(err)
	}
	if h.Seq != 7 || h.Network != "kat" || h.Device != dev.ID() || h.Member != cert.Certificate.Member || h.V != 1 ||
		!h.At.Equal(time.Date(2026, 12, 6, 10, 30, 25, 0, time.UTC)) {
		t.Fatalf("the head: %+v", h)
	}
	st, err := back.RestoreTest()
	if err != nil {
		t.Fatal(err)
	}
	want := test()
	if st.Sampled != want.Sampled || st.Read != want.Read || st.ReadBytes != want.ReadBytes || st.Compared != want.Compared || st.Failed != want.Failed ||
		st.Files != want.Files || st.Bytes != want.Bytes || st.Sets != 2 || st.SetsTested != 1 || !st.SnapshotAt.Equal(want.SnapshotAt) || !st.CycleSince.IsZero() || st.CycleDays != 0 {
		t.Fatalf("the statement read back: %+v", st)
	}

	// A body signed by hand, for what SignRestoreTest would not make.
	by := func(change func(m map[string]any)) *Signed {
		var m map[string]any
		if err := cbor.Unmarshal(s.Body, &m); err != nil {
			t.Fatal(err)
		}
		change(m)
		body, err := identity.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return &Signed{Kind: KindRestoreTest, Body: body, Signature: dev.Sign(KindRestoreTest, body), Certificate: *cert}
	}
	if _, err := by(func(map[string]any) {}).Verify("kat"); err != nil {
		t.Fatalf("a body signed by hand as it was: %v", err)
	}
	other, otherCert := signer(t, "kat")
	_ = other
	stranger, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	var s2 identity.Seed
	s2[0] = 9
	strangerCert, err := identity.Issue(s2, identity.Certificate{Network: "kat", Device: stranger.ID(), Roles: []string{identity.RoleClient}, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	flipped := *s
	flipped.Body = append([]byte{}, s.Body...)
	flipped.Body[len(flipped.Body)-1] ^= 1
	resigned := *s
	resigned.Signature = stranger.Sign(KindRestoreTest, s.Body)
	swapped := *s
	swapped.Certificate = *strangerCert
	forged := *otherCert
	forged.Certificate.Serial = 4 // a certificate the member did not sign
	unsigned := *s
	unsigned.Certificate = forged
	renamed := *s
	renamed.Kind = "something-later"
	domain := *s
	domain.Signature = dev.Sign("delete-token", s.Body)
	for name, c := range map[string]struct {
		s       *Signed
		network string
		says    string
	}{
		"for another network":                         {s, "other", "for network"},
		"a count changed":                             {&flipped, "kat", "signature"},
		"signed by another device":                    {&resigned, "kat", "signature"},
		"with another device's certificate":           {&swapped, "kat", "signature"},
		"with a certificate the member did not sign":  {&unsigned, "kat", "certificate"},
		"a kind this program does not read":           {&renamed, "kat", "kind"},
		"signed under another domain":                 {&domain, "kat", "signature"},
		"a later version":                             {by(func(m map[string]any) { m["v"] = 2 }), "kat", "version"},
		"a field this version does not have":          {by(func(m map[string]any) { m["folder"] = "/home/anna" }), "kat", "restore test"},
		"naming another network than its certificate": {by(func(m map[string]any) { m["network"] = "other" }), "kat", "does not name"},
		"naming another member":                       {by(func(m map[string]any) { m["member"] = make([]byte, 32) }), "kat", "does not name"},
		"naming another device":                       {by(func(m map[string]any) { m["device"] = make([]byte, 32) }), "kat", "does not name"},
		"number zero":                                 {by(func(m map[string]any) { m["seq"] = 0 }), "kat", "starts at one"},
	} {
		if _, err := c.s.Verify(c.network); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// What is not this device's to sign.
	if _, err := SignRestoreTest(stranger, cert, test()); err == nil {
		t.Error("signed with a certificate that is another device's")
	}
	zero := test()
	zero.Seq = 0
	if _, err := SignRestoreTest(dev, cert, zero); err == nil {
		t.Error("signed with the number zero")
	}
	if _, err := Decode(append(sent, 0)); err == nil {
		t.Error("read a statement with something after it")
	}
}

// Made on 6 December 2026 by the code as it was first written, and read
// field by field before they were pinned.
const (
	bodyKAT      = "b06176016261741a6b15394163736571076472656164136473657473026562797465731a0084c9386566696c65731905146664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666661696c656401666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676e6574776f726b636b61746773616d706c65641468636f6d7061726564116a726561645f62797465731a00064ab96b736574735f746573746564016b736e617073686f745f61741a6b152684"
	signatureKAT = "624c90319a9b086530a82a72fc966263cff0881e84c0203e9764a070c1d2d3a3648cf2f5b73969eff31a8d247a3de40dbba2701d8a700fac4e0e8acd26b0dc02"
	sentKAT      = "cba70257c2407e91f05447344349fc1ce30f57dc41b906ce035c961b28ef1933"
	walkingKAT   = "b46176016261741a6b15394163736571076472656164136473657473026562797465731a0084c9386566696c65731905146664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666661696c656401666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676e6574776f726b636b61746773616d706c65641468636f6d7061726564116a6379636c655f64617973185a6a726561645f62797465731a00064ab96b6379636c655f62797465731a003e90686b6379636c655f66696c65731902806b6379636c655f73696e63651a6ae681006b736574735f746573746564016b736e617073686f745f61741a6b152684"
)

func scrubbed() Scrub {
	return Scrub{Head: Head{Seq: 12, At: time.Date(2026, 12, 7, 0, 10, 0, 0, time.UTC)}, Day: "2026-12-06", Shares: 585084, Bytes: 809836052480,
		Checked: 136, Failed: 1, Unreadable: 0, AllSince: time.Date(2026, 11, 6, 3, 20, 0, 0, time.UTC)}
}

func held(t *testing.T) Inventory {
	t.Helper()
	var a, b identity.Key
	a[0], b[0] = 1, 2
	return Inventory{Head: Head{Seq: 12, At: time.Date(2026, 12, 7, 0, 10, 0, 0, time.UTC)}, Day: "2026-12-06", Generation: 90210, Owners: []InventoryOwner{
		{Member: a, Shares: 40000, Bytes: 70 << 30, List: bytes.Repeat([]byte{0xaa}, 32)},
		{Member: b, Shares: 3, Bytes: 12000, List: bytes.Repeat([]byte{0xbb}, 32)},
	}}
}

// The storage device's two statements are pinned as the restore test's
// is.
func TestKnownAnswersOfAStorageDevice(t *testing.T) {
	dev, cert := signer(t, "kat")
	sc, err := SignScrub(dev, cert, scrubbed())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(sc.Body), scrubKAT; got != want {
		t.Errorf("the scrub's bytes:\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(sc.Signature), scrubSignatureKAT; got != want {
		t.Errorf("the scrub's signature:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(keysOf(t, sc.Body), " "), "all_since at bytes checked day device failed member network seq shares unreadable v"; got != want {
		t.Errorf("the scrub's fields:\n got %s\nwant %s", got, want)
	}
	never := scrubbed()
	never.AllSince = time.Time{}
	if n, err := SignScrub(dev, cert, never); err != nil || strings.Contains(strings.Join(keysOf(t, n.Body), " "), "all_since") {
		t.Errorf("a scrub with a share never checked says since when all were: %v", err)
	}
	inv, err := SignInventory(dev, cert, held(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(inv.Body), inventoryKAT; got != want {
		t.Errorf("the inventory's bytes:\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(inv.Signature), inventorySignatureKAT; got != want {
		t.Errorf("the inventory's signature:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(keysOf(t, inv.Body), " "), "at day device generation member network owners seq v"; got != want {
		t.Errorf("the inventory's fields:\n got %s\nwant %s", got, want)
	}
	// An inventory of nothing has an empty list, not none.
	nothing := held(t)
	nothing.Owners = nil
	if e, err := SignInventory(dev, cert, nothing); err != nil {
		t.Fatal(err)
	} else if st, err := e.Inventory(); err != nil || st.Owners == nil || len(st.Owners) != 0 {
		t.Errorf("an inventory of nothing: %+v, %v", st, err)
	}
}

func TestVerifyOfAStorageDevice(t *testing.T) {
	dev, cert := signer(t, "kat")
	sc, err := SignScrub(dev, cert, scrubbed())
	if err != nil {
		t.Fatal(err)
	}
	inv, err := SignInventory(dev, cert, held(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Signed{sc, inv} {
		sent, err := s.Encode()
		if err != nil {
			t.Fatal(err)
		}
		back, err := Decode(sent)
		if err != nil {
			t.Fatal(err)
		}
		if h, err := back.Verify("kat"); err != nil || h.Seq != 12 || h.Device != dev.ID() {
			t.Fatalf("%s: %+v, %v", s.Kind, h, err)
		}
		if _, err := back.Verify("other"); err == nil {
			t.Errorf("%s was taken for another network", s.Kind)
		}
		// One kind's body under another kind's name does not read.
		swapped := *back
		swapped.Kind = KindRestoreTest
		swapped.Signature = dev.Sign(KindRestoreTest, swapped.Body)
		if _, err := swapped.Verify("kat"); err == nil {
			t.Errorf("a %s was taken for a restore test", s.Kind)
		}
	}
	st, err := sc.Scrub()
	if err != nil || st.Day != "2026-12-06" || st.Shares != 585084 || st.Checked != 136 || st.Failed != 1 || st.Unreadable != 0 || st.AllSince.IsZero() {
		t.Fatalf("the scrub read back: %+v, %v", st, err)
	}
	got, err := inv.Inventory()
	if err != nil || got.Generation != 90210 || len(got.Owners) != 2 || got.Owners[0].Shares != 40000 || got.Owners[1].Bytes != 12000 || len(got.Owners[0].List) != 32 {
		t.Fatalf("the inventory read back: %+v, %v", got, err)
	}
	if _, err := sc.Inventory(); err == nil {
		t.Error("a scrub was read as an inventory")
	}

	// What is not signed, and what a reader refuses when someone signed
	// it all the same.
	for name, change := range map[string]func(*Scrub){
		"a day that is none":    func(s *Scrub) { s.Day = "2026-13-45" },
		"a day written loosely": func(s *Scrub) { s.Day = "2026-12-6" },
		"a moment for a day":    func(s *Scrub) { s.Day = "2026-12-06T00:00:00Z" },
		"no day":                func(s *Scrub) { s.Day = "" },
	} {
		bad := scrubbed()
		change(&bad)
		if _, err := SignScrub(dev, cert, bad); err == nil {
			t.Errorf("a scrub with %s was signed", name)
		}
		h, err := head(dev, cert, bad.Head)
		if err != nil {
			t.Fatal(err)
		}
		bad.Head = h
		if forced, err := seal(dev, cert, KindScrub, bad); err != nil {
			t.Fatal(err)
		} else if _, err := forced.Verify("kat"); err == nil {
			t.Errorf("a scrub with %s was taken", name)
		}
	}
	for name, change := range map[string]func(*Inventory){
		"members out of order": func(i *Inventory) { i.Owners[0], i.Owners[1] = i.Owners[1], i.Owners[0] },
		"a member twice":       func(i *Inventory) { i.Owners[1].Member = i.Owners[0].Member },
		"a hash too short":     func(i *Inventory) { i.Owners[0].List = i.Owners[0].List[:31] },
		"a day that is none":   func(i *Inventory) { i.Day = "yesterday" },
	} {
		bad := held(t)
		change(&bad)
		if _, err := SignInventory(dev, cert, bad); err == nil {
			t.Errorf("an inventory with %s was signed", name)
		}
		h, err := head(dev, cert, bad.Head)
		if err != nil {
			t.Fatal(err)
		}
		bad.Head = h
		if forced, err := seal(dev, cert, KindInventory, bad); err != nil {
			t.Fatal(err)
		} else if _, err := forced.Verify("kat"); err == nil {
			t.Errorf("an inventory with %s was taken", name)
		}
	}
	if !Known(KindScrub) || !Known(KindInventory) || !Known(KindRestoreTest) || Known("something-later") {
		t.Error("the kinds this program knows")
	}
}

const (
	scrubKAT              = "ad6176016261741a6b15f958636461796a323032362d31322d3036637365710c6562797465731b000000bc8dfd80006664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666661696c656401666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e667368617265731a0008ed7c67636865636b65641888676e6574776f726b636b617469616c6c5f73696e63651a6aed47606a756e7265616461626c6500"
	scrubSignatureKAT     = "f4004d7573e63d116f6ac490f2e025fa2fea1995037a0e97b5bf127e2afc12587124f88ba96b1afbca8a79f9cf028c8ad561ba59a3080435b3249036a5152001"
	inventoryKAT          = "a96176016261741a6b15f958636461796a323032362d31322d3036637365710c6664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e666f776e65727382a4646c6973745820aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa6562797465731b0000001180000000666d656d6265725820010000000000000000000000000000000000000000000000000000000000000066736861726573199c40a4646c6973745820bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb656279746573192ee0666d656d626572582002000000000000000000000000000000000000000000000000000000000000006673686172657303676e6574776f726b636b61746a67656e65726174696f6e1a00016062"
	inventorySignatureKAT = "cbe7773339ff205547818aa4d9fd3776d5dc2a3f426d5a70d7fc6b9fe7388750701c4eb40f49b2cde2a7f189e4324047425289064912b382e4b4104fa7ebaa08"
)

// ran is a backup run as a device states it: the second set of two, which
// ended well, as the twelfth statement of its kind.
func ran() Backup {
	at := time.Date(2026, 12, 7, 2, 14, 9, 0, time.UTC)
	return Backup{Head: Head{Seq: 12, At: at}, Started: at.Add(-13 * time.Minute), Sets: 2, Oldest: at.Add(-9 * time.Minute),
		Files: 5320, Bytes: 42_000_000_000, Uploaded: 310_000_000, Skipped: 3}
}

// The bytes of a backup's statement and its signature are pinned: a change
// to them is a change of format.
const (
	backupKAT          = "ad6176016261741a6b161671637365710c6473657473026562797465731b00000009c76524006566696c65731914c86664657669636558204fd099ccd47d7893dfe9ec24414ecb0d9b5420232aad30d91c465be33cbe65c4666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e666f6c646573741a6b161455676e6574776f726b636b617467736b69707065640367737461727465641a6b1613656875706c6f616465641a127a3980"
	backupSignatureKAT = "b5cdf012baecebebdca104f3ba90ea4a9bcbee730c196b20a287461307b46fa34c28af048d725fc41053cc345457d4970ba6daf2d46c1a331285bb5c3faacc01"
)

func TestKnownAnswersOfABackup(t *testing.T) {
	dev, cert := signer(t, "kat")
	b, err := SignBackup(dev, cert, ran())
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(b.Body), backupKAT; got != want {
		t.Errorf("the backup's bytes:\n got %s\nwant %s", got, want)
	}
	if got, want := hex.EncodeToString(b.Signature), backupSignatureKAT; got != want {
		t.Errorf("the backup's signature:\n got %s\nwant %s", got, want)
	}
	if got, want := strings.Join(keysOf(t, b.Body), " "), "at bytes device files member network oldest seq sets skipped started uploaded v"; got != want {
		t.Errorf("the backup's fields:\n got %s\nwant %s", got, want)
	}
	// A run that stopped part way says so, one that failed says so and
	// nothing of a snapshot, and a device with a set never backed up
	// leaves out since when all were.
	for name, c := range map[string]struct {
		change func(*Backup)
		fields string
	}{
		"partial":             {func(b *Backup) { b.Partial = true }, "at bytes device files member network oldest partial seq sets skipped started uploaded v"},
		"failed":              {func(b *Backup) { b.Failed, b.Files, b.Bytes, b.Uploaded, b.Skipped = true, 0, 0, 0, 0 }, "at bytes device failed files member network oldest seq sets skipped started uploaded v"},
		"a set without a run": {func(b *Backup) { b.Oldest = time.Time{} }, "at bytes device files member network seq sets skipped started uploaded v"},
	} {
		st := ran()
		c.change(&st)
		s, err := SignBackup(dev, cert, st)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.Join(keysOf(t, s.Body), " "); got != c.fields {
			t.Errorf("%s, the fields:\n got %s\nwant %s", name, got, c.fields)
		}
	}
}

func TestVerifyOfABackup(t *testing.T) {
	dev, cert := signer(t, "kat")
	b, err := SignBackup(dev, cert, ran())
	if err != nil {
		t.Fatal(err)
	}
	sent, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(sent)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := back.Verify("kat"); err != nil || h.Seq != 12 || h.Device != dev.ID() {
		t.Fatalf("a backup: %+v, %v", h, err)
	}
	if _, err := back.Verify("other"); err == nil {
		t.Error("a backup was taken for another network")
	}
	st, err := back.Backup()
	if err != nil || !st.Done() || st.Sets != 2 || st.Files != 5320 || st.Bytes != 42_000_000_000 || st.Uploaded != 310_000_000 || st.Skipped != 3 ||
		!st.Started.Equal(time.Date(2026, 12, 7, 2, 1, 9, 0, time.UTC)) || !st.Oldest.Equal(time.Date(2026, 12, 7, 2, 5, 9, 0, time.UTC)) {
		t.Fatalf("the backup read back: %+v, %v", st, err)
	}
	if !Known(KindBackup) {
		t.Error("the program does not know the kind it signs")
	}
	// One kind's body under another kind's name does not read, either way.
	swapped := *back
	swapped.Kind = KindRestoreTest
	swapped.Signature = dev.Sign(KindRestoreTest, swapped.Body)
	if _, err := swapped.Verify("kat"); err == nil {
		t.Error("a backup was taken for a restore test")
	}
	if _, err := back.RestoreTest(); err == nil {
		t.Error("a backup was read as a restore test")
	}
	if _, err := back.Scrub(); err == nil {
		t.Error("a backup was read as a scrub")
	}
	if _, err := swapped.Backup(); err == nil {
		t.Error("what calls itself a restore test was read as a backup")
	}
	// A clock reads finer than a second and a statement's times are whole
	// seconds: a run that began and ended within one second, on a device
	// whose only set it is, signs and reads.
	within := ran()
	within.Started, within.At = within.At.Add(700*time.Millisecond), within.At.Add(900*time.Millisecond)
	within.Oldest = within.At
	if s, err := SignBackup(dev, cert, within); err != nil {
		t.Errorf("a run within one second: %v", err)
	} else if st, err := s.Backup(); err != nil || !st.Started.Equal(ran().At) || !st.Oldest.Equal(ran().At) || !st.At.Equal(ran().At) {
		t.Errorf("a run within one second reads %+v, %v", st, err)
	}
	// Signed under another domain, it is nobody's backup.
	other := *back
	other.Signature = dev.Sign(KindScrub, other.Body)
	if _, err := other.Verify("kat"); err == nil {
		t.Error("a backup signed under the scrub's domain was taken")
	}
	// How a run ended.
	for name, c := range map[string]struct {
		change func(*Backup)
		done   bool
	}{"ended well": {func(*Backup) {}, true}, "partial": {func(b *Backup) { b.Partial = true }, false},
		"failed": {func(b *Backup) { b.Failed, b.Files, b.Bytes, b.Uploaded, b.Skipped = true, 0, 0, 0, 0 }, false}} {
		st := ran()
		c.change(&st)
		s, err := SignBackup(dev, cert, st)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := s.Backup()
		if err != nil || got.Done() != c.done {
			t.Errorf("%s: done %v, %v", name, got.Done(), err)
		}
	}
	// What is not signed, and what a reader refuses when someone signed
	// it all the same.
	for name, change := range map[string]func(*Backup){
		"a run that failed and holds files":  func(b *Backup) { b.Failed = true },
		"a run that failed and is partial":   func(b *Backup) { b.Failed, b.Partial, b.Files, b.Bytes, b.Uploaded, b.Skipped = true, true, 0, 0, 0, 0 },
		"a count below zero":                 func(b *Backup) { b.Files = -1 },
		"bytes below zero":                   func(b *Backup) { b.Uploaded = -5 },
		"fewer sets than none":               func(b *Backup) { b.Sets = -1 },
		"files skipped, fewer than none":     func(b *Backup) { b.Skipped = -1 },
		"a run that failed with bytes alone": func(b *Backup) { b.Failed, b.Files, b.Uploaded, b.Skipped = true, 0, 0, 0 },
		"a run that failed and sent bytes":   func(b *Backup) { b.Failed, b.Files, b.Bytes, b.Skipped = true, 0, 0, 0 },
		"a run that failed and skipped":      func(b *Backup) { b.Failed, b.Files, b.Bytes, b.Uploaded = true, 0, 0, 0 },
		"a run that ended before it began":   func(b *Backup) { b.Started = b.At.Add(time.Second) },
		"a run that never began":             func(b *Backup) { b.Started = time.Time{} },
		"a set backed up after the signing":  func(b *Backup) { b.Oldest = b.At.Add(time.Second) },
	} {
		st := ran()
		change(&st)
		if _, err := SignBackup(dev, cert, st); err == nil {
			t.Errorf("%s: signed", name)
		}
		h, err := head(dev, cert, st.Head)
		if err != nil {
			t.Fatal(err)
		}
		st.Head = h
		forced, err := seal(dev, cert, KindBackup, st)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := forced.Verify("kat"); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	// A field this version does not have is an error.
	var m map[string]any
	if err := identity.UnmarshalLenient(b.Body, &m); err != nil {
		t.Fatal(err)
	}
	m["set"] = "accounts"
	body, err := identity.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	named := &Signed{Kind: KindBackup, Body: body, Signature: dev.Sign(KindBackup, body), Certificate: b.Certificate}
	if _, err := named.Verify("kat"); err == nil {
		t.Error("a backup that names its set was read")
	}
}
