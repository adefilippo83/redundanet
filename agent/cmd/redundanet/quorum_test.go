package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

// quorumRepo is a directory as an operator has it: key files, the
// manifest in force (the base) and the revision that replaces it.
type quorumRepo struct {
	t                 *testing.T
	dir               string
	keys              map[string]*manifest.OperatorKey
	hub, device       *identity.DeviceKey
	member            identity.Seed
	base, next, sigAt string
}

func newQuorumRepo(t *testing.T, names ...string) *quorumRepo {
	t.Helper()
	r := &quorumRepo{t: t, dir: t.TempDir(), keys: map[string]*manifest.OperatorKey{}}
	r.hub, _ = identity.NewDeviceKey()
	r.device, _ = identity.NewDeviceKey()
	r.member[0] = 7
	for _, n := range names {
		k, err := manifest.NewOperatorKey()
		if err != nil {
			t.Fatal(err)
		}
		if err := k.Save(r.key(n)); err != nil {
			t.Fatal(err)
		}
		r.keys[n] = k
	}
	r.base, r.next, r.sigAt = filepath.Join(r.dir, "base.yaml"), filepath.Join(r.dir, "manifest.yaml"), filepath.Join(r.dir, "manifest.sig")
	return r
}

func (r *quorumRepo) key(name string) string { return filepath.Join(r.dir, name+".key") }

// text is a manifest that lists operators by name and, when quorum is
// more than 0, sets `operator_quorum`.
func (r *quorumRepo) text(revision, quorum int, operators ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema: 3\nrevision: %d\nnetwork:\n  name: testnet\n  encoding: {k: 1, n: 2}\n", revision)
	if quorum > 0 {
		fmt.Fprintf(&b, "  operator_quorum: %d\n", quorum)
	}
	b.WriteString("operators:\n")
	for _, n := range operators {
		fmt.Fprintf(&b, "  - name: %s\n    key: %s\n", n, r.keys[n].Public())
	}
	fmt.Fprintf(&b, "hubs:\n  - name: hub\n    relay: hub.example.org:4433\n    key: %s\nmembers:\n  - name: alice\n    key: %s\n    contribution_gb: 100\n    joined: 2026-01-01\n    status: active\n"+
		"storage:\n  - member: alice\n    device: %s\n    name: falcon\n", r.hub.ID(), r.member.MemberKey(), r.device.ID())
	return b.String()
}

func (r *quorumRepo) write(path, text string) {
	r.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// run runs one of the manifest commands on the revision and returns what
// it printed.
func (r *quorumRepo) run(cmd func([]string, *bytes.Buffer) error, args ...string) (string, error) {
	var out bytes.Buffer
	err := cmd(append([]string{"--manifest", r.next}, args...), &out)
	return out.String(), err
}

func signCmd(args []string, out *bytes.Buffer) error   { return manifestSign(args, out) }
func cosignCmd(args []string, out *bytes.Buffer) error { return manifestCosign(args, out) }
func verifyCmd(args []string, out *bytes.Buffer) error { return manifestVerify(args, out) }

// Three operators, two must sign. The commands an operator runs, in the
// order they run them.
func TestTwoOperatorsSignARevision(t *testing.T) {
	r := newQuorumRepo(t, "anna", "bruno", "carla", "stranger")
	r.write(r.base, r.text(4, 2, "anna", "bruno", "carla"))
	r.write(r.next, r.text(5, 2, "anna", "bruno", "carla"))

	// Nobody signed yet: cosign has nothing to add to.
	if _, err := r.run(cosignCmd, "--key", r.key("bruno")); err == nil || !strings.Contains(err.Error(), "manifest sign") {
		t.Fatalf("cosign before any signature: %v", err)
	}
	// A key the manifest in force does not list is told so before it signs.
	if _, err := r.run(signCmd, "--key", r.key("stranger"), "--base", r.base); err == nil || !strings.Contains(err.Error(), "would not count") {
		t.Fatalf("a stranger's first signature with --base: %v", err)
	}
	if _, err := os.Stat(r.sigAt); err == nil {
		t.Fatal("a refused signature was written")
	}

	// Anna signs first.
	out, err := r.run(signCmd, "--key", r.key("anna"), "--base", r.base)
	if err != nil || !strings.Contains(out, "signed testnet revision 5") {
		t.Fatalf("the first signature: %q %v", out, err)
	}
	// One of two: the signatures are good and too few, said with names and
	// with a status of its own.
	out, err = r.run(verifyCmd, "--base", r.base)
	var status *exitError
	if !errors.As(err, &status) || status.status != statusTooFew {
		t.Fatalf("one of two: %q %v", out, err)
	}
	var few *manifest.QuorumError
	if !errors.As(err, &few) || few.Need != 2 {
		t.Fatalf("one of two is not a quorum error: %v", err)
	}
	if want := "testnet revision 5: 1 of the 2 signatures the network asks for; signed: anna; not yet: bruno, carla\n"; out != want {
		t.Fatalf("one of two says %q, want %q", out, want)
	}

	// A stranger's signature is refused with --base, and without it is
	// made and does not count.
	if _, err := r.run(cosignCmd, "--key", r.key("stranger"), "--base", r.base); err == nil || !strings.Contains(err.Error(), "would not count") {
		t.Fatalf("a stranger's signature with --base: %v", err)
	}
	if out, err := r.run(cosignCmd, "--key", r.key("stranger")); err != nil || !strings.Contains(out, "now carries 2") {
		t.Fatalf("a stranger's signature: %q %v", out, err)
	}
	if out, err := r.run(verifyCmd, "--base", r.base); !errors.As(err, &status) || !strings.Contains(out, "1 of the 2") {
		t.Fatalf("an operator and a stranger: %q %v", out, err)
	}

	// Signing anew would drop what the others signed: refused.
	before, _ := os.ReadFile(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("bruno")); err == nil || !strings.Contains(err.Error(), "manifest cosign") {
		t.Fatalf("signing anew over another operator's signature: %v", err)
	}
	if now, _ := os.ReadFile(r.sigAt); string(now) != string(before) {
		t.Fatal("a refused signature changed the file")
	}

	// Carla adds hers: the quorum is there.
	out, err = r.run(cosignCmd, "--key", r.key("carla"), "--base", r.base)
	if err != nil || !strings.Contains(out, "added the signature of operator") || !strings.Contains(out, "now carries 3") {
		t.Fatalf("the second operator: %q %v", out, err)
	}
	out, err = r.run(verifyCmd, "--base", r.base)
	if err != nil || !strings.Contains(out, "ok: testnet revision 5") || !strings.Contains(out, "by 2 operators (anna, carla) where the network asks for 2") {
		t.Fatalf("two of two: %q %v", out, err)
	}
	// Running it again adds nothing and is no error.
	before, _ = os.ReadFile(r.sigAt)
	out, err = r.run(cosignCmd, "--key", r.key("carla"), "--base", r.base)
	if err != nil || !strings.Contains(out, "already; nothing added") {
		t.Fatalf("the same operator again: %q %v", out, err)
	}
	if now, _ := os.ReadFile(r.sigAt); string(now) != string(before) {
		t.Fatal("signing a second time changed the file")
	}

	// The same file against keys given by hand.
	keys := r.keys["anna"].Public().String() + "," + r.keys["carla"].Public().String()
	if out, err := r.run(verifyCmd, "--trust", keys, "--quorum", "2"); err != nil || !strings.Contains(out, "by 2 operators") {
		t.Fatalf("--trust with --quorum 2: %q %v", out, err)
	}
	if _, err := r.run(verifyCmd, "--trust", r.keys["anna"].Public().String(), "--quorum", "2"); !errors.As(err, &status) {
		t.Fatalf("--quorum 2 with one trusted key that signed: %v", err)
	}
	if out, err := r.run(verifyCmd, "--trust", r.keys["anna"].Public().String()); err != nil || !strings.Contains(out, "by operator "+r.keys["anna"].Public().String()[:8]) {
		t.Fatalf("--trust one key: %q %v", out, err)
	}
	if _, err := r.run(verifyCmd, "--trust", keys, "--base", r.base); err == nil {
		t.Fatal("--trust and --base together were taken")
	}
	if _, err := r.run(verifyCmd, "--trust", keys, "--quorum", "0"); err == nil {
		t.Fatal("--quorum 0 was taken")
	}

	// The base is the manifest in force: not this revision, not a later
	// one, not another network's.
	if _, err := r.run(verifyCmd, "--base", r.next); err == nil || !strings.Contains(err.Error(), "not before") {
		t.Fatalf("the revision as its own base: %v", err)
	}
	other := filepath.Join(r.dir, "other.yaml")
	r.write(other, strings.Replace(r.text(4, 2, "anna", "bruno", "carla"), "name: testnet", "name: elsewhere", 1))
	if _, err := r.run(verifyCmd, "--base", other); err == nil || !strings.Contains(err.Error(), "elsewhere") {
		t.Fatalf("another network's manifest as the base: %v", err)
	}
}

// A revision is counted twice before it is published. Against the manifest
// in force, as a device counts that follows the network. And against its
// own operators and quorum, as a device counts that joins now with a
// descriptor made from it. The revision that sets a quorum satisfies the
// first with one signature and the second only with two.
func TestARevisionIsCountedForADeviceThatJoinsNow(t *testing.T) {
	r := newQuorumRepo(t, "anna", "bruno", "carla", "stranger")
	r.write(r.base, r.text(1, 0, "anna"))
	r.write(r.next, r.text(2, 2, "anna", "bruno", "carla"))
	var status *exitError
	var few *manifest.QuorumError

	if _, err := r.run(signCmd, "--key", r.key("anna"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	one, _ := os.ReadFile(r.sigAt)
	if strings.Contains(string(one), "cosignatures") {
		t.Fatalf("a file with one signature has the key of more:\n%s", one)
	}
	// Enough for the devices that follow, too few for one that joins:
	// said so, with the status that another signature mends.
	const joining = "testnet revision 2: 1 of the 2 signatures a device that joins now asks for, of this revision's own operators; signed: anna; not yet: bruno, carla\n"
	for _, args := range [][]string{{"--base", r.base}, nil} {
		out, err := r.run(verifyCmd, args...)
		if !errors.As(err, &status) || status.status != statusTooFew || !errors.As(err, &few) || !few.Joining || out != joining {
			t.Fatalf("verify %v of the revision that sets two of three, signed by the one operator in force: %q %v", args, out, err)
		}
	}
	// An operator the revision adds signs it for that count, also with
	// --base, which the manifest in force does not list them in. A key
	// neither lists is still told that its signature would not count.
	if _, err := r.run(cosignCmd, "--key", r.key("stranger"), "--base", r.base); err == nil || !strings.Contains(err.Error(), "would not count") {
		t.Fatalf("a stranger's signature with --base: %v", err)
	}
	if out, err := r.run(cosignCmd, "--key", r.key("bruno"), "--base", r.base); err != nil || !strings.Contains(out, "now carries 2") {
		t.Fatalf("the signature of an operator the revision adds: %q %v", out, err)
	}
	// Now both counts hold. Against the manifest in force one operator
	// counted; by itself, two of its own.
	if out, err := r.run(verifyCmd, "--base", r.base); err != nil || !strings.Contains(out, "ok: testnet revision 2") || !strings.Contains(out, "by operator "+r.keys["anna"].Public().String()[:8]) {
		t.Fatalf("against the manifest in force, with both signatures: %q %v", out, err)
	}
	if out, err := r.run(verifyCmd); err != nil || !strings.Contains(out, "by 2 operators (anna, bruno) where the network asks for 2") {
		t.Fatalf("by itself, with both signatures: %q %v", out, err)
	}

	// The other order: two of its own sign first, who are not in force.
	// Good for a device that joins, and none yet of what the devices that
	// follow ask, which the operator in force then adds. A revision is
	// signed in any order.
	os.Remove(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("bruno"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(cosignCmd, "--key", r.key("carla"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(verifyCmd); err != nil {
		t.Fatalf("by itself, signed by two of its own: %v", err)
	}
	out, err := r.run(verifyCmd, "--base", r.base)
	if !errors.As(err, &status) || status.status != statusTooFew || out != "testnet revision 2: 0 of the 1 signatures the network asks for; signed: nobody; not yet: anna\n" {
		t.Fatalf("against the manifest in force, signed by two it does not name: %q %v", out, err)
	}
	// A file that is not this manifest's is no count at all: with no operator
	// in force among the signers it is still not "none yet".
	r.write(r.next, r.text(2, 2, "anna", "carla", "bruno"))
	if _, err := r.run(verifyCmd, "--base", r.base); err == nil || errors.As(err, &status) {
		t.Fatalf("the signatures of another file, against the manifest in force: %v", err)
	}
	r.write(r.next, r.text(2, 2, "anna", "bruno", "carla"))
	if _, err := r.run(cosignCmd, "--key", r.key("anna"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(verifyCmd, "--base", r.base); err != nil || !strings.Contains(out, "ok: testnet revision 2") {
		t.Fatalf("with the operator in force added: %q %v", out, err)
	}
	// Signed by a stranger alone, nobody has signed for either count.
	os.Remove(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("stranger")); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(verifyCmd, "--base", r.base); !errors.As(err, &status) || !strings.Contains(out, "0 of the 1 signatures the network asks for; signed: nobody; not yet: anna") {
		t.Fatalf("signed by a stranger alone: %q %v", out, err)
	}

	// The network handed to another key in one step: the one who leaves
	// signs for the devices that follow, the one who comes for a device
	// that joins. With the first alone it is too few, by nobody of its own.
	r.write(r.next, r.text(2, 0, "bruno"))
	os.Remove(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("anna"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	out, err = r.run(verifyCmd, "--base", r.base)
	if !errors.As(err, &status) || status.status != statusTooFew || !strings.Contains(out, "0 of the 1 signatures a device that joins now asks for, of this revision's own operators; signed: nobody; not yet: bruno") {
		t.Fatalf("a revision that names another operator alone, signed by the one who leaves: %q %v", out, err)
	}
	if _, err := r.run(cosignCmd, "--key", r.key("bruno"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(verifyCmd, "--base", r.base); err != nil || !strings.Contains(out, "ok: testnet revision 2") {
		t.Fatalf("the same, signed by both: %q %v", out, err)
	}
	// Adding the other key first needs nothing more: the signer stays.
	r.write(r.next, r.text(2, 0, "anna", "bruno"))
	os.Remove(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("anna"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(verifyCmd, "--base", r.base); err != nil || !strings.Contains(out, "ok: testnet revision 2") {
		t.Fatalf("a revision that adds an operator, signed by the one in force: %q %v", out, err)
	}
}

// A network without a quorum signs and verifies as it always did.
func TestTheManifestCommandsWithoutAQuorum(t *testing.T) {
	r := newQuorumRepo(t, "anna", "bruno", "carla")
	r.write(r.base, r.text(1, 0, "anna"))
	r.write(r.next, r.text(2, 0, "anna"))

	if _, err := r.run(signCmd, "--key", r.key("anna"), "--base", r.base); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--base", r.base}, nil, {"--trust", r.keys["anna"].Public().String()}} {
		if out, err := r.run(verifyCmd, args...); err != nil || !strings.Contains(out, "ok: testnet revision 2") || !strings.Contains(out, "by operator "+r.keys["anna"].Public().String()[:8]) {
			t.Fatalf("verify %v: %q %v", args, out, err)
		}
	}
	// The same operator signing anew replaces the file, as before.
	if _, err := r.run(signCmd, "--key", r.key("anna")); err != nil {
		t.Fatalf("the one operator signing again: %v", err)
	}
	// A signature file of an earlier revision is no obstacle to signing,
	// and nothing to add a signature to.
	r.write(r.next, r.text(3, 0, "anna", "bruno"))
	if _, err := r.run(cosignCmd, "--key", r.key("bruno")); err == nil || !strings.Contains(err.Error(), "another content") {
		t.Fatalf("cosigning the signature file of the revision before: %v", err)
	}
	if _, err := r.run(signCmd, "--key", r.key("anna")); err != nil {
		t.Fatalf("the first signature of the next revision: %v", err)
	}
	// Signed by a key the file does not list, it is not consistent by
	// itself: nobody of its own signed.
	r.write(r.next, r.text(4, 0, "anna"))
	os.Remove(r.sigAt)
	if _, err := r.run(signCmd, "--key", r.key("carla")); err != nil {
		t.Fatal(err)
	}
	var status *exitError
	if out, err := r.run(verifyCmd); !errors.As(err, &status) || !strings.Contains(out, "signed: nobody; not yet: anna") {
		t.Fatalf("by itself, signed by a key it does not list: %q %v", out, err)
	}
}

// The descriptor printed from a manifest carries its quorum, and none
// where the manifest asks for one signature.
func TestTheDescriptorCarriesTheQuorum(t *testing.T) {
	r := newQuorumRepo(t, "anna", "bruno", "carla")
	descriptor := func(text string) *membership.Descriptor {
		t.Helper()
		r.write(r.next, text)
		out, err := printed(t, func() error {
			return networkDescriptor([]string{"--manifest", r.next, "--repository", "https://raw.example.org/repo/main"})
		})
		if err != nil {
			t.Fatal(err)
		}
		d, err := membership.ParseDescriptor(out)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := descriptor(r.text(1, 2, "anna", "bruno", "carla")); d.Quorum != 2 || len(d.Operators) != 3 {
		t.Fatalf("two of three: %+v", d)
	}
	for _, quorum := range []int{0, 1} {
		if d := descriptor(r.text(1, quorum, "anna", "bruno", "carla")); d.Quorum != 0 {
			t.Fatalf("a manifest with a quorum of %d gives a descriptor with %d", quorum, d.Quorum)
		}
	}
}
