package manifest

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// fixedKey is an operator key made from one byte, so that what it signs
// can be written down.
func fixedKey(b byte) *OperatorKey {
	seed := bytes.Repeat([]byte{b}, ed25519.SeedSize)
	return &OperatorKey{priv: ed25519.NewKeyFromSeed(seed)}
}

// quorumYAML is a small manifest that lists ops and, when quorum is not
// empty, sets `operator_quorum` to it as written.
func quorumYAML(revision int, quorum string, ops ...*OperatorKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema: 3\nrevision: %d\nnetwork:\n  name: testnet\n  encoding: {k: 1, n: 2}\n", revision)
	if quorum != "" {
		fmt.Fprintf(&b, "  operator_quorum: %s\n", quorum)
	}
	b.WriteString("operators:\n")
	for i, o := range ops {
		fmt.Fprintf(&b, "  - name: op%d\n    key: %s\n", i, o.Public())
	}
	fmt.Fprintf(&b, "hubs:\n  - name: hub\n    relay: hub.example.org:4433\n    key: %s\n", fixedKey(200).Public())
	fmt.Fprintf(&b, "members:\n  - name: alice\n    key: %s\n    contribution_gb: 100\n    joined: 2026-01-01\n    status: active\n", seed(1).MemberKey())
	fmt.Fprintf(&b, "storage:\n  - member: alice\n    device: %s\n    name: falcon\n", fixedKey(201).Public())
	return b.String()
}

var quorumDay = time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)

// signedBy signs data with the first key and adds the others' signatures.
func signedBy(t *testing.T, data string, ops ...*OperatorKey) *Signature {
	t.Helper()
	sig, err := Sign(ops[0], []byte(data), quorumDay)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range ops[1:] {
		added, err := sig.Cosign(o, []byte(data), quorumDay)
		if err != nil || !added {
			t.Fatalf("cosign: added %v, %v", added, err)
		}
	}
	// Through the file, as a device reads it.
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

func trustOf(quorum int, ops ...*OperatorKey) Trust {
	t := Trust{Quorum: quorum}
	for _, o := range ops {
		t.Keys = append(t.Keys, o.Public())
	}
	return t
}

// aboutQuorum is the problems Validate found that speak of the quorum.
func aboutQuorum(ps Problems) Problems {
	var out Problems
	for _, p := range ps {
		if strings.Contains(p.Msg, "operator_quorum") {
			out = append(out, p)
		}
	}
	return out
}

func TestOperatorQuorumKey(t *testing.T) {
	a, b, c := fixedKey(1), fixedKey(2), fixedKey(3)

	// Without the key it is 1, and Validate has nothing to say of it.
	m := mustParse(t, quorumYAML(1, "", a, b, c))
	if m.Network.OperatorQuorum != 1 || m.Trust().Need() != 1 || len(m.Trust().Keys) != 3 {
		t.Fatalf("without the key: quorum %d, trust %+v", m.Network.OperatorQuorum, m.Trust())
	}
	if ps := m.Validate(); len(ps.Errors()) != 0 || len(aboutQuorum(ps)) != 0 {
		t.Fatalf("without the key: %v", ps)
	}

	m = mustParse(t, quorumYAML(1, "2", a, b, c))
	if m.Network.OperatorQuorum != 2 || m.Trust().Need() != 2 {
		t.Fatalf("operator_quorum: 2 read as %d", m.Network.OperatorQuorum)
	}
	if ps := m.Validate(); len(ps.Errors()) != 0 || len(aboutQuorum(ps)) != 0 {
		t.Fatalf("two of three: %v", ps)
	}

	// The key in any other shape is an error, never "one". The first is
	// the key with nothing under it.
	for _, written := range []string{"", "two", `"2"`, "2.0", "2.5", "0", "-1", "{of: 2}", "[2]", "true"} {
		text := strings.Replace(quorumYAML(1, "2", a, b, c), "operator_quorum: 2", "operator_quorum: "+written, 1)
		if got, err := Parse([]byte(text)); err == nil || !strings.Contains(err.Error(), "operator_quorum") {
			t.Errorf("operator_quorum: %q was read as %+v, %v", written, got, err)
		}
	}

	// More than there are operators: no later revision could be signed.
	ps := mustParse(t, quorumYAML(1, "4", a, b, c)).Validate()
	if errs := ps.Errors(); len(errs) != 1 || !strings.Contains(errs[0].Msg, "operator_quorum is 4 and the manifest lists 3 operators") {
		t.Fatalf("four of three: %v", ps)
	}
	if _, err := Sign(a, []byte(quorumYAML(1, "4", a, b, c)), quorumDay); err == nil {
		t.Fatal("a manifest whose quorum nobody could meet was signed")
	}
	// All of them: allowed, with a warning, since one lost key stops it.
	ps = mustParse(t, quorumYAML(1, "3", a, b, c)).Validate()
	if q := aboutQuorum(ps); len(ps.Errors()) != 0 || len(q) != 1 || q[0].Level != "warning" || !strings.Contains(q[0].Msg, "one lost key") {
		t.Fatalf("three of three: %v", ps)
	}
	// One operator and a quorum of one is today's network: no warning.
	if ps := mustParse(t, quorumYAML(1, "1", a)).Validate(); len(ps.Errors()) != 0 || len(aboutQuorum(ps)) != 0 {
		t.Fatalf("one of one: %v", ps)
	}
	// A Manifest that was not parsed has no quorum set, which is one.
	if (&Manifest{}).Trust().Need() != 1 {
		t.Fatal("an unset quorum does not read as one")
	}
}

// A file with one signature is what it was before there could be more:
// the same keys in the same order, and the same signature over the same
// record. The values below were made by the code before the quorum.
func TestASignatureFileWithOneSignatureIsWhatItWas(t *testing.T) {
	a := fixedKey(1)
	data := quorumYAML(7, "", a)
	sig, err := Sign(a, []byte(data), quorumDay)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := sig.Encode()
	if err != nil {
		t.Fatal(err)
	}
	const want = `network: testnet
revision: 7
issued_at: 2027-01-10T09:00:00Z
sha256: b0624678b8ba3d9bcb4df6090e1d496a837a0ba351c268c8faadae95a6b889b4
operator: rkeohxlubhyzl7ks3mwtzos5olfgocn7dwkbeg7toseadnapn5oa
signature: mzosGT8VcpCI+cYpHuxbZskhCmdYEU1yVWfYwcJ9+iHw0fcQx0b278Q6mgM1YgQTjfcB1V1KxaRkL9Wzkvl+AA==
`
	if string(enc) != want {
		t.Fatalf("the file of one signature changed:\n%s\nwant:\n%s", enc, want)
	}
	// And with a second signature, the first lines stay and one key is added.
	added, err := sig.Cosign(fixedKey(2), []byte(data), quorumDay)
	if err != nil || !added {
		t.Fatal(added, err)
	}
	two, _ := sig.Encode()
	if !strings.HasPrefix(string(two), want+"cosignatures:\n") {
		t.Fatalf("the file of two signatures does not start as the file of one:\n%s", two)
	}
	var keys map[string]any
	if err := yaml.Unmarshal(two, &keys); err != nil || len(keys) != 7 {
		t.Fatalf("keys of the file: %v %v", keys, err)
	}
}

func TestAQuorumOfSignatures(t *testing.T) {
	a, b, c, stranger := fixedKey(1), fixedKey(2), fixedKey(3), fixedKey(9)
	data := quorumYAML(8, "", a, b, c)
	two := trustOf(2, a, b, c)

	// One signature where two are asked: good, and too few.
	_, err := signedBy(t, data, a).Verify([]byte(data), two)
	var few *QuorumError
	if !errors.As(err, &few) || few.Need != 2 || len(few.Signed) != 1 || few.Signed[0] != a.Public() || few.Revision != 8 {
		t.Fatalf("one of two: %v", err)
	}
	if !strings.Contains(err.Error(), "1 of the 2 operator signatures") {
		t.Fatalf("what it says: %v", err)
	}
	// Two: applied. Which two, and in what order, does not matter.
	for _, pair := range [][]*OperatorKey{{a, b}, {b, a}, {c, a}, {b, c}, {a, b, c}} {
		m, err := signedBy(t, data, pair...).Verify([]byte(data), two)
		if err != nil || m.Revision != 8 {
			t.Fatalf("two of three: %v", err)
		}
	}
	// A signature by a key outside the trust is not counted, wherever it
	// stands in the file.
	for _, signers := range [][]*OperatorKey{{a, stranger}, {stranger, a}} {
		if _, err := signedBy(t, data, signers...).Verify([]byte(data), two); !errors.As(err, &few) || len(few.Signed) != 1 {
			t.Fatalf("an operator and a stranger made two: %v", err)
		}
	}
	if m, err := signedBy(t, data, stranger, a, b).Verify([]byte(data), two); err != nil || m == nil {
		t.Fatalf("a stranger's signature beside two operators': %v", err)
	}
	// Nobody the device trusts signed: not a count, a refusal.
	if _, err := signedBy(t, data, stranger).Verify([]byte(data), two); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "is not one this device trusts") {
		t.Fatalf("a stranger alone: %v", err)
	}
	if _, err := signedBy(t, data, stranger, fixedKey(10)).Verify([]byte(data), two); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "none of the 2 operators that signed") {
		t.Fatalf("two strangers: %v", err)
	}

	// The same key twice is one operator, and the file is refused.
	twice := signedBy(t, data, a, b)
	twice.Cosignatures[0] = Cosignature{Operator: twice.Operator, Signature: twice.Signature}
	if _, err := twice.Verify([]byte(data), two); err == nil || !strings.Contains(err.Error(), "signs twice") {
		t.Fatalf("one operator signing twice: %v", err)
	}
	// A trusted operator's signature that does not verify makes the whole
	// file refused, also when the others are enough.
	bad := signedBy(t, data, a, b, c)
	bad.Cosignatures[1].Signature = bad.Cosignatures[0].Signature
	if _, err := bad.Verify([]byte(data), two); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a bad signature beside two good ones: %v", err)
	}
	// A stranger's bad signature is not looked at.
	odd := signedBy(t, data, a, b, stranger)
	odd.Cosignatures[1].Signature = "not base64 at all"
	if _, err := odd.Verify([]byte(data), two); err != nil {
		t.Fatalf("a stranger's unreadable signature: %v", err)
	}
	// A key that does not read is a file that does not read.
	odd.Cosignatures[1].Operator = "not a key"
	if _, err := odd.Verify([]byte(data), two); err == nil {
		t.Fatal("a cosignature with no key was passed over")
	}

	// Every signature is over the file: a changed file fails, with two.
	changed := strings.Replace(data, "contribution_gb: 100", "contribution_gb: 900", 1)
	if _, err := signedBy(t, data, a, b).Verify([]byte(changed), two); err == nil || !strings.Contains(err.Error(), "not the one that was signed") {
		t.Fatalf("a changed file: %v", err)
	}

	// The quorum is the caller's, not the file's: a manifest that asks one
	// signature of the next revision is not thereby good with one.
	easy := quorumYAML(8, "1", a, b, c)
	if _, err := signedBy(t, easy, a).Verify([]byte(easy), two); !errors.As(err, &few) {
		t.Fatalf("a manifest set its own bar: %v", err)
	}
	// And a manifest that asks three of the next is good with the one the
	// trust asks of it.
	hard := quorumYAML(8, "3", a, b, c)
	if _, err := signedBy(t, hard, a).Verify([]byte(hard), trustOf(1, a, b, c)); err != nil {
		t.Fatalf("the revision that sets a quorum, under the rule before it: %v", err)
	}
	// A quorum of nothing reads as one.
	if _, err := signedBy(t, data, a).Verify([]byte(data), trustOf(0, a)); err != nil {
		t.Fatalf("a trust without a quorum: %v", err)
	}

	// SignedBy is who counted, in the file's order.
	got, err := signedBy(t, data, c, stranger, a).SignedBy(two)
	if err != nil || len(got) != 2 || got[0] != c.Public() || got[1] != a.Public() {
		t.Fatalf("SignedBy: %v %v", got, err)
	}
	all, err := signedBy(t, data, c, stranger, a).Signers()
	if err != nil || len(all) != 3 || all[1] != stranger.Public() {
		t.Fatalf("Signers: %v %v", all, err)
	}
}

func TestCosign(t *testing.T) {
	a, b, c := fixedKey(1), fixedKey(2), fixedKey(3)
	data := []byte(quorumYAML(9, "", a, b, c))
	start := func() *Signature {
		sig, err := Sign(a, data, quorumDay)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}

	sig := start()
	first, _ := sig.Encode()
	added, err := sig.Cosign(b, data, quorumDay.Add(48*time.Hour))
	if err != nil || !added || len(sig.Cosignatures) != 1 || sig.Cosignatures[0].Operator != b.Public().String() {
		t.Fatalf("cosign: %v %v %+v", added, err, sig.Cosignatures)
	}
	// The record is the first signer's, to the second: the day stays.
	if !sig.IssuedAt.Equal(quorumDay) || sig.Operator != a.Public().String() {
		t.Fatalf("cosigning changed the record: %+v", sig)
	}
	if after, _ := sig.Encode(); !strings.HasPrefix(string(after), string(first)) {
		t.Fatal("cosigning changed what was there")
	}
	// Again by either: nothing added, nothing changed, no error.
	before, _ := sig.Encode()
	for _, k := range []*OperatorKey{a, b} {
		if added, err := sig.Cosign(k, data, quorumDay); err != nil || added {
			t.Fatalf("signing a second time: %v %v", added, err)
		}
	}
	if after, _ := sig.Encode(); string(after) != string(before) {
		t.Fatal("a second signature by the same operator changed the file")
	}

	// The operator signs the manifest they have, which must be the file's.
	other := []byte(strings.Replace(string(data), "contribution_gb: 100", "contribution_gb: 900", 1))
	if added, err := start().Cosign(b, other, quorumDay); err == nil || added || !strings.Contains(err.Error(), "another content") {
		t.Fatalf("cosigning another manifest: %v", err)
	}
	next := []byte(quorumYAML(10, "", a, b, c))
	if _, err := start().Cosign(b, next, quorumDay); err == nil {
		t.Fatal("cosigned the signature file of another revision")
	}
	// Not a manifest with blocking problems.
	broken := []byte(quorumYAML(9, "4", a, b, c))
	forBroken := start()
	forBroken.SHA256 = "x"
	if _, err := forBroken.Cosign(b, broken, quorumDay); err == nil || !strings.Contains(err.Error(), "blocking problems") {
		t.Fatalf("cosigning an invalid manifest: %v", err)
	}
	// Not beside a signature that does not verify.
	spoiled := start()
	spoiled.Signature = strings.Repeat("A", 86) + "=="
	if _, err := spoiled.Cosign(b, data, quorumDay); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("cosigning beside a bad signature: %v", err)
	}
	// Not a record dated ahead of this clock, beyond what two clocks differ.
	if _, err := start().Cosign(b, data, quorumDay.Add(-CosignSkew-time.Second)); err == nil || !strings.Contains(err.Error(), "ahead of this machine's clock") {
		t.Fatalf("cosigning a record from the future: %v", err)
	}
	if added, err := start().Cosign(b, data, quorumDay.Add(-CosignSkew)); err != nil || !added {
		t.Fatalf("cosigning within the skew: %v", err)
	}

	// What the second operator signed is the first one's bytes.
	sig = start()
	if _, err := sig.Cosign(c, data, quorumDay); err != nil {
		t.Fatal(err)
	}
	msg, _ := sig.message()
	for _, x := range []struct {
		key identity.Key
		sig string
	}{{a.Public(), sig.Signature}, {c.Public(), sig.Cosignatures[0].Signature}} {
		if err := sig.verifyOne(signer{key: x.key, sig: x.sig}, msg); err != nil {
			t.Fatalf("the signature of %s over the one record: %v", x.key.Short(), err)
		}
	}
}

// Joins counts as a device does that joins now: against the manifest's
// own operators and its own quorum.
func TestJoins(t *testing.T) {
	a, b, c, stranger := fixedKey(1), fixedKey(2), fixedKey(3), fixedKey(9)
	sets := quorumYAML(8, "2", a, b, c)
	var few *QuorumError

	// One of its own where it asks two: good and too few, for joining.
	_, err := signedBy(t, sets, a).Joins([]byte(sets))
	if !errors.As(err, &few) || !few.Joining || few.Need != 2 || len(few.Signed) != 1 || few.Signed[0] != a.Public() || !strings.Contains(err.Error(), "a device that joins now") {
		t.Fatalf("one of its own two: %v", err)
	}
	if m, err := signedBy(t, sets, c, a).Joins([]byte(sets)); err != nil || m.Revision != 8 {
		t.Fatalf("two of its own: %v", err)
	}
	// Nobody of its own is a count too, of none: an operator it names can
	// still add a signature.
	_, err = signedBy(t, sets, stranger).Joins([]byte(sets))
	if !errors.As(err, &few) || !few.Joining || len(few.Signed) != 0 || few.Need != 2 {
		t.Fatalf("signed by a stranger alone: %v", err)
	}
	// A stranger beside one of its own does not make two.
	if _, err := signedBy(t, sets, a, stranger).Joins([]byte(sets)); !errors.As(err, &few) || len(few.Signed) != 1 {
		t.Fatalf("one of its own and a stranger: %v", err)
	}
	// Without the key one of its own is enough, and with a quorum of one.
	for _, written := range []string{"", "1"} {
		plain := quorumYAML(8, written, a, b, c)
		if _, err := signedBy(t, plain, b).Joins([]byte(plain)); err != nil {
			t.Fatalf("one of its own, quorum %q: %v", written, err)
		}
	}
	// It is still this file and these signatures.
	changed := strings.Replace(sets, "contribution_gb: 100", "contribution_gb: 900", 1)
	if _, err := signedBy(t, sets, a, b).Joins([]byte(changed)); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "not the one that was signed") {
		t.Fatalf("a changed file: %v", err)
	}
	bad := signedBy(t, sets, a, b, c)
	bad.Cosignatures[1].Signature = bad.Cosignatures[0].Signature
	if _, err := bad.Joins([]byte(sets)); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a signature of its own that does not verify: %v", err)
	}
	// Signatures two of its own gave, with their keys, to a record that
	// names another network or another revision for these very bytes:
	// good signatures, and not of this manifest.
	for what, change := range map[string]func(*Signature){
		"another network":  func(s *Signature) { s.Network = "elsewhere" },
		"another revision": func(s *Signature) { s.Revision = 9 },
	} {
		forged := signedBy(t, sets, a)
		change(forged)
		msg, err := forged.message()
		if err != nil {
			t.Fatal(err)
		}
		forged.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(a.priv, msg))
		forged.Cosignatures = []Cosignature{{Operator: b.Public().String(), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(b.priv, msg))}}
		if _, err := forged.Joins([]byte(sets)); err == nil || errors.As(err, &few) || !strings.Contains(err.Error(), "network or revision differ") {
			t.Fatalf("signatures over a record for %s: %v", what, err)
		}
	}
	// What follows the network says it differently.
	_, err = signedBy(t, sets, a).Verify([]byte(sets), trustOf(2, a, b, c))
	if !errors.As(err, &few) || few.Joining || strings.Contains(err.Error(), "joins") {
		t.Fatalf("the count of a device that follows: %v", err)
	}
}
