package release

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

func newKeys(t *testing.T, n int) []*Key {
	t.Helper()
	out := make([]*Key, n)
	for i := range out {
		k, err := NewKey()
		if err != nil {
			t.Fatal(err)
		}
		out[i] = k
	}
	return out
}

func trustOf(quorum int, keys ...*Key) Trust {
	t := Trust{Quorum: quorum}
	for _, k := range keys {
		t.Keys = append(t.Keys, k.Public())
	}
	return t
}

// signedBy is a signature file of data by the keys given, the first one
// first, read back from its bytes as a device reads it.
func signedBy(t *testing.T, data []byte, now time.Time, keys ...*Key) *Signature {
	t.Helper()
	sig, err := Sign(keys[0], data, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys[1:] {
		if added, err := sig.Cosign(k, data, now); err != nil || !added {
			t.Fatalf("cosign: %v %v", added, err)
		}
	}
	enc, err := sig.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseSignature(enc)
	if err != nil {
		t.Fatal(err)
	}
	return back
}

func short(keys []identity.Key) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Short()
	}
	return strings.Join(out, " ")
}

// A file with one signature is what it always was, byte for byte: the
// key for more signatures is not written. This is the file every build
// from before reads.
func TestOneSignatureIsTheFileItAlwaysWas(t *testing.T) {
	k := newKeys(t, 1)[0]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(7, "3.0.0 stable"))
	sig, err := Sign(k, data, now)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := sig.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("revision: 7\nissued_at: 2026-12-15T09:00:00Z\nsha256: %s\nsigner: %s\nsignature: %s\n", sig.SHA256, k.Public(), sig.Signature)
	if string(enc) != want {
		t.Fatalf("a file with one signature:\n%s\nwant:\n%s", enc, want)
	}
	// With a second signature the first stays where it was, and the
	// record that is signed is the same.
	k2 := newKeys(t, 1)[0]
	if added, err := sig.Cosign(k2, data, now); err != nil || !added {
		t.Fatalf("cosign: %v %v", added, err)
	}
	enc2, _ := sig.Encode()
	if !strings.HasPrefix(string(enc2), want+"cosignatures:\n") {
		t.Fatalf("a file with two signatures does not begin with the file of one:\n%s", enc2)
	}
}

// A build with three release keys and a quorum of two installs from an
// index that two of them signed, and from no other.
func TestTheQuorumOfTheBuildsOwnKeys(t *testing.T) {
	k := newKeys(t, 4)
	a, b, c, stranger := k[0], k[1], k[2], k[3]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(3, "3.1.0 stable"))
	trust := trustOf(2, a, b, c)

	for _, tc := range []struct {
		what   string
		keys   []*Key
		signed int // -1: taken
	}{
		{"one release key", []*Key{a}, 1},
		{"another one", []*Key{c}, 1},
		{"a stranger", []*Key{stranger}, 0},
		{"a release key and a stranger", []*Key{b, stranger}, 1},
		{"a stranger and a release key", []*Key{stranger, b}, 1},
		{"two release keys", []*Key{a, b}, -1},
		{"two in the other order", []*Key{c, a}, -1},
		{"all three", []*Key{b, c, a}, -1},
		{"two and a stranger between them", []*Key{a, stranger, c}, -1},
	} {
		sig := signedBy(t, data, now, tc.keys...)
		idx, signed, err := sig.VerifyTrust(data, trust, now)
		var few *QuorumError
		if tc.signed >= 0 {
			if !errors.As(err, &few) || few.Need != 2 || len(few.Signed) != tc.signed || few.Revision != 3 || idx != nil {
				t.Errorf("signed by %s: %v (%d signed), want too few with %d", tc.what, err, len(signed), tc.signed)
			}
			if tc.signed == 1 && !strings.Contains(err.Error(), "carries 1 of the 2 release signatures this build asks for") {
				t.Errorf("signed by %s: the words: %v", tc.what, err)
			}
			continue
		}
		if err != nil || idx == nil || idx.Revision != 3 {
			t.Errorf("signed by %s: %v", tc.what, err)
			continue
		}
		// The keys that counted, in the file's order, and no stranger.
		var want []identity.Key
		for _, key := range tc.keys {
			if key != stranger {
				want = append(want, key.Public())
			}
		}
		if short(signed) != short(want) {
			t.Errorf("signed by %s: counted %s, want %s", tc.what, short(signed), short(want))
		}
	}

	// The quorum is the build's. The same file under a build that asks
	// three is short, and under one that asks one it is taken.
	two := signedBy(t, data, now, a, b)
	if _, _, err := two.VerifyTrust(data, trustOf(3, a, b, c), now); err == nil || !strings.Contains(err.Error(), "2 of the 3") {
		t.Errorf("two signatures under a build that asks three: %v", err)
	}
	if _, signed, err := two.VerifyTrust(data, trustOf(1, a, b, c), now); err != nil || len(signed) != 2 {
		t.Errorf("two signatures under a build that asks one: %v", err)
	}
	// Another index is not the one that was signed, whoever signed.
	if _, _, err := two.VerifyTrust([]byte(indexYAML(3, "3.1.1 stable")), trust, now); err == nil || !strings.Contains(err.Error(), "not the one that was signed") {
		t.Errorf("a changed index: %v", err)
	}
}

// What makes a build refuse the whole file, however many good signatures
// it carries, and what does not.
func TestASignatureThatDoesNotVerify(t *testing.T) {
	k := newKeys(t, 4)
	a, b, c, stranger := k[0], k[1], k[2], k[3]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(3, "3.1.0 stable"))
	trust := trustOf(2, a, b, c)
	other := signedBy(t, []byte(indexYAML(3, "3.9.9 stable")), now, c, stranger)

	// A release key's signature that is not over this record: refused,
	// with two good ones beside it.
	bad := signedBy(t, data, now, a, b)
	bad.Cosignatures = append(bad.Cosignatures, Cosignature{Signer: c.Public().String(), Signature: other.Signature})
	if _, _, err := bad.VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "the signature of "+c.Public().Short()+" does not verify") {
		t.Errorf("a release key's signature over another record: %v", err)
	}
	// The same as the first signature.
	first := signedBy(t, data, now, a, b)
	first.Signer, first.Signature, first.Cosignatures = c.Public().String(), other.Signature, append(first.Cosignatures, Cosignature{Signer: a.Public().String(), Signature: first.Signature})
	if _, _, err := first.VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Errorf("a first signature by a release key that does not verify: %v", err)
	}
	// One that is not base64 at all.
	garbled := signedBy(t, data, now, a, b)
	garbled.Cosignatures[0].Signature = "not base64 !"
	if _, _, err := garbled.VerifyTrust(data, trust, now); err == nil {
		t.Error("a release key's signature that does not read was passed over")
	}
	// The same key twice does not make two, and is refused whole.
	twice := signedBy(t, data, now, a)
	twice.Cosignatures = append(twice.Cosignatures, Cosignature{Signer: a.Public().String(), Signature: twice.Signature})
	if _, _, err := twice.VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "signed twice") {
		t.Errorf("one key twice: %v", err)
	}
	twice = signedBy(t, data, now, a, b)
	twice.Cosignatures = append(twice.Cosignatures, twice.Cosignatures[0])
	if _, _, err := twice.VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "signed twice") {
		t.Errorf("a second key twice, with two good signatures: %v", err)
	}
	// A key that does not read.
	unread := signedBy(t, data, now, a, b)
	unread.Cosignatures = append(unread.Cosignatures, Cosignature{Signer: "not-a-key", Signature: unread.Signature})
	if _, _, err := unread.VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "cosignatures[1]") {
		t.Errorf("a signer that does not read: %v", err)
	}

	// A stranger's signature is not counted and not looked at: one that
	// does not verify changes nothing.
	withStranger := signedBy(t, data, now, a, b)
	withStranger.Cosignatures = append(withStranger.Cosignatures, Cosignature{Signer: stranger.Public().String(), Signature: other.Cosignatures[0].Signature})
	if _, signed, err := withStranger.VerifyTrust(data, trust, now); err != nil || len(signed) != 2 {
		t.Errorf("two good signatures and a stranger's that does not verify: %v", err)
	}
	withStranger.Cosignatures[1].Signature = "not base64 !"
	if _, signed, err := withStranger.VerifyTrust(data, trust, now); err != nil || len(signed) != 2 {
		t.Errorf("two good signatures and a stranger's that does not read: %v", err)
	}
}

// Nothing an index says changes whom a build with several keys counts. A
// rotation record is a thing of a build with one key: a build with
// several goes on counting its own, and does not count the key the record
// names.
func TestAnIndexDoesNotChangeTheKeysOfABuildWithSeveral(t *testing.T) {
	k := newKeys(t, 4)
	a, b, c, next := k[0], k[1], k[2], k[3]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	rot, err := a.SignRotation(next.Public(), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(indexYAML(4, "3.1.0 stable") + fmt.Sprintf("rotations:\n  - new_key: %s\n    valid_from: %s\n    signature: %s\n", rot.NewKey, rot.ValidFrom.Format(time.RFC3339), rot.Signature))
	trust := trustOf(2, a, b, c)

	// The key the record retires still counts for this build.
	if _, signed, err := signedBy(t, data, now, a, b).VerifyTrust(data, trust, now); err != nil || len(signed) != 2 {
		t.Errorf("signed by two of the build's keys, one of which the index retires: %v", err)
	}
	// The key the record names does not.
	if _, _, err := signedBy(t, data, now, next, b).VerifyTrust(data, trust, now); err == nil || !strings.Contains(err.Error(), "1 of the 2") {
		t.Errorf("signed by the key a rotation names and one of the build's: %v", err)
	}
	// A build with the one key follows the record, as before: the key it
	// names counts, the one it retires does not, also among others.
	one := trustOf(1, a)
	if _, signed, err := signedBy(t, data, now, next).VerifyTrust(data, one, now); err != nil || short(signed) != next.Public().Short() {
		t.Errorf("a build with one key, signed by the key its rotation names: %v", err)
	}
	if _, signed, err := signedBy(t, data, now, b, next).VerifyTrust(data, one, now); err != nil || short(signed) != next.Public().Short() {
		t.Errorf("a build with one key, the key that counts among the signatures after the first: %v", err)
	}
	if _, _, err := signedBy(t, data, now, a).VerifyTrust(data, one, now); err == nil || !strings.Contains(err.Error(), "signed by "+a.Public().Short()+", the release key is "+next.Public().Short()) {
		t.Errorf("a build with one key, signed by the key that was retired: %v", err)
	}
	if _, _, err := signedBy(t, data, now, a, b).VerifyTrust(data, one, now); err == nil || !strings.Contains(err.Error(), "0 of the 1") {
		t.Errorf("a build with one key, two signatures and none by the key that counts: %v", err)
	}
}

// A build from before reads the first signature and nothing else. So an
// index whose first signature is the key such a build carries is taken by
// it, with any number of signatures after; the check of one key says the
// same of the file.
func TestABuildFromBeforeReadsTheFirstSignature(t *testing.T) {
	k := newKeys(t, 3)
	a, b, c := k[0], k[1], k[2]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(5, "3.1.0 stable"))
	sig := signedBy(t, data, now, a, b, c)
	enc, _ := sig.Encode()

	// What such a build has of the file: the five keys it knows.
	var old struct {
		Revision  uint64    `yaml:"revision"`
		IssuedAt  time.Time `yaml:"issued_at"`
		SHA256    string    `yaml:"sha256"`
		Signer    string    `yaml:"signer"`
		Signature string    `yaml:"signature"`
	}
	if err := yaml.Unmarshal(enc, &old); err != nil {
		t.Fatalf("a build from before does not read a file with more signatures: %v", err)
	}
	if old.Signer != a.Public().String() || old.Signature != sig.Signature || old.Revision != 5 || old.SHA256 != sig.SHA256 || !old.IssuedAt.Equal(now) {
		t.Fatalf("what a build from before reads: %+v", old)
	}
	if _, key, err := sig.Verify(data, a.Public(), now); err != nil || key != a.Public() {
		t.Errorf("the check of one key, the first signer's: %v", err)
	}
}

// Adding a signature: over the same record, to a file of this index whose
// signatures all verify, not ahead of this clock. A key that has signed
// adds nothing.
func TestCosign(t *testing.T) {
	k := newKeys(t, 3)
	a, b, c := k[0], k[1], k[2]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(6, "3.1.0 stable"))
	sig, err := Sign(a, data, now)
	if err != nil {
		t.Fatal(err)
	}
	// Later, on another machine: the time in the file stays the first
	// signer's.
	if added, err := sig.Cosign(b, data, now.Add(3*time.Hour)); err != nil || !added || len(sig.Cosignatures) != 1 || !sig.IssuedAt.Equal(now) {
		t.Fatalf("a second signature: %v %v", added, err)
	}
	for _, again := range []*Key{a, b} {
		if added, err := sig.Cosign(again, data, now); err != nil || added || len(sig.Cosignatures) != 1 {
			t.Errorf("a key that has signed already: %v %v, %d signatures after the first", added, err, len(sig.Cosignatures))
		}
	}
	// The signature that was added is over the record of the first: it
	// verifies as the first does.
	if _, signed, err := sig.VerifyTrust(data, trustOf(2, a, b, c), now); err != nil || len(signed) != 2 {
		t.Fatalf("after the second signature: %v", err)
	}

	refuses := func(what, why string, s *Signature, d []byte, at time.Time) {
		t.Helper()
		before := len(s.Cosignatures)
		if added, err := s.Cosign(c, d, at); err == nil || added || !strings.Contains(err.Error(), why) || len(s.Cosignatures) != before {
			t.Errorf("%s: %v %v", what, added, err)
		}
	}
	refuses("another index", "not the one that was signed", signedBy(t, data, now, a), []byte(indexYAML(6, "3.1.1 stable")), now)
	refuses("a file whose time is ahead of this clock", "ahead of this clock", signedBy(t, data, now.Add(CosignSkew+time.Second), a), data, now)
	if added, err := signedBy(t, data, now.Add(CosignSkew), a).Cosign(c, data, now); err != nil || !added {
		t.Errorf("a file whose time is ahead by no more than the skew: %v %v", added, err)
	}
	wrongRevision := signedBy(t, data, now, a)
	wrongRevision.Revision = 7
	refuses("a file that names another revision", "revision differs", wrongRevision, data, now)
	tampered := signedBy(t, data, now, a, b)
	tampered.Cosignatures[0].Signature = base64.StdEncoding.EncodeToString(make([]byte, 64))
	refuses("a file with a signature that does not verify", "does not verify", tampered, data, now)
	doubled := signedBy(t, data, now, a)
	doubled.Cosignatures = []Cosignature{{Signer: a.Public().String(), Signature: doubled.Signature}}
	refuses("a file one key signed twice", "signed twice", doubled, data, now)
}

// A trust that nobody could meet is said so, and a build without a key
// installs nothing.
func TestTrustCheck(t *testing.T) {
	k := newKeys(t, 3)
	a, b, c := k[0], k[1], k[2]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	data := []byte(indexYAML(2, "3.1.0 stable"))
	sig := signedBy(t, data, now, a, b, c)
	for what, trust := range map[string]Trust{
		"a quorum above the keys":   trustOf(4, a, b, c),
		"a quorum of none":          trustOf(0, a, b, c),
		"a quorum below none":       trustOf(-1, a),
		"one key listed twice":      trustOf(2, a, b, a),
		"an empty key among others": {Keys: []identity.Key{a.Public(), {}}, Quorum: 1},
	} {
		if err := trust.Check(); err == nil {
			t.Errorf("%s passes the check", what)
		}
		if _, _, err := sig.VerifyTrust(data, trust, now); err == nil {
			t.Errorf("%s: the index was taken", what)
		}
	}
	for what, trust := range map[string]Trust{"one key": trustOf(1, a), "two of three": trustOf(2, a, b, c), "three of three": trustOf(3, a, b, c), "no key": {}} {
		if err := trust.Check(); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if !(Trust{}).None() || trustOf(1, a).None() {
		t.Error("which trust has no key")
	}
	if _, _, err := sig.VerifyTrust(data, Trust{}, now); err == nil || !strings.Contains(err.Error(), "no release key") {
		t.Errorf("a build without a release key: %v", err)
	}
	if (Trust{}).Need() != 1 || trustOf(2, a, b).Need() != 2 {
		t.Error("how many a trust needs")
	}
}

// Which keys count for a build: its own when it carries several, and for
// one key the end of that key's rotation chain at the time asked.
func TestCounted(t *testing.T) {
	k := newKeys(t, 4)
	a, b, c, next := k[0], k[1], k[2], k[3]
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	rot, err := a.SignRotation(next.Public(), now)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := Parse([]byte(indexYAML(4, "3.1.0 stable") + fmt.Sprintf("rotations:\n  - new_key: %s\n    valid_from: %s\n    signature: %s\n", rot.NewKey, rot.ValidFrom.Format(time.RFC3339), rot.Signature)))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := trustOf(2, a, b, c).Counted(idx, now.Add(time.Hour)); err != nil || short(got) != short([]identity.Key{a.Public(), b.Public(), c.Public()}) {
		t.Errorf("a build with three keys: %s, %v", short(got), err)
	}
	if got, err := trustOf(1, a).Counted(idx, now.Add(time.Hour)); err != nil || short(got) != next.Public().Short() {
		t.Errorf("a build with one key, after its rotation: %s, %v", short(got), err)
	}
	if got, err := trustOf(1, a).Counted(idx, now.Add(-time.Hour)); err != nil || short(got) != a.Public().Short() {
		t.Errorf("a build with one key, before its rotation: %s, %v", short(got), err)
	}
	if _, err := trustOf(1, b).Counted(idx, now.Add(time.Hour)); err == nil || !strings.Contains(err.Error(), "not signed by the key it retires") {
		t.Errorf("a build with another key reading a rotation that key did not sign: %v", err)
	}
}
