package statement

import (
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
	renamed.Kind = "scrub"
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
