package membership

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// withQuorum is a manifest that sets `operator_quorum`.
func (w *world) withQuorum(quorum, revision int, ops ...*manifest.OperatorKey) string {
	const after = "  signature_max_age_days: 30\n"
	return strings.Replace(w.manifestYAML(revision, false, ops...), after, after+fmt.Sprintf("  operator_quorum: %d\n", quorum), 1)
}

// publishSigned serves a manifest with the signatures of signers: the
// first signs, the others add theirs.
func (r *repo) publishSigned(t *testing.T, text string, signers ...*manifest.OperatorKey) {
	t.Helper()
	now := time.Now()
	sig, err := manifest.Sign(signers[0], []byte(text), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range signers[1:] {
		if added, err := sig.Cosign(s, []byte(text), now); err != nil || !added {
			t.Fatalf("cosign: %v %v", added, err)
		}
	}
	enc, _ := sig.Encode()
	r.mu.Lock()
	r.data["/manifests/manifest.yaml"] = []byte(text)
	r.data["/manifests/manifest.sig"] = enc
	r.mu.Unlock()
}

func operatorKey(t *testing.T) *manifest.OperatorKey {
	t.Helper()
	k, err := manifest.NewOperatorKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func quorumOf(m *Membership) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.quorum
}

// refused fetches and expects the device to stay where it is, saying why.
func refused(t *testing.T, m *Membership, revision uint64, why, what string) {
	t.Helper()
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != revision || !strings.Contains(st.LastError, why) {
		t.Fatalf("%s: revision %d, %q; want it refused at revision %d with %q", what, st.Revision, st.LastError, revision, why)
	}
}

// applied fetches and expects the device to take the revision.
func applied(t *testing.T, m *Membership, revision uint64, what string) {
	t.Helper()
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != revision || st.LastError != "" {
		t.Fatalf("%s: revision %d, %q; want revision %d", what, st.Revision, st.LastError, revision)
	}
}

// A network goes from one operator to two of three. Each revision is
// counted against the operators and the quorum of the one the device has
// in force.
func TestARevisionTakesTheQuorumOfTheOneInForce(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3 := operatorKey(t)
	dir := joined(t, w, r)
	m, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.OperatorQuorum != 0 || len(st.SignedBy) != 1 || st.SignedBy[0] != "op0" {
		t.Fatalf("a network without a quorum: %+v", st)
	}

	// The revision that sets the quorum is signed under the rule before
	// it: by the one key in force.
	r.publishSigned(t, w.withQuorum(2, 2, w.op, w.op2, op3), w.op)
	applied(t, m, 2, "the revision that sets two of three, signed by the one operator")
	if st := m.Status(); st.OperatorQuorum != 2 || quorumOf(m) != 2 || len(trustOf(m)) != 3 {
		t.Fatalf("after it: %+v, quorum %d, trusted %d", st, quorumOf(m), len(trustOf(m)))
	}

	// From here on one signature is too few, whoever gives it.
	for _, one := range []*manifest.OperatorKey{w.op, w.op2, op3} {
		r.publishSigned(t, w.withQuorum(2, 3, w.op, w.op2, op3), one)
		refused(t, m, 2, "1 of the 2 operator signatures", "revision 3 with one signature")
	}
	// A stranger's signature beside an operator's does not make two.
	r.publishSigned(t, w.withQuorum(2, 3, w.op, w.op2, op3), w.op, operatorKey(t))
	refused(t, m, 2, "1 of the 2 operator signatures", "revision 3 signed by an operator and a stranger")
	// Two operators: applied, and the status names them.
	r.publishSigned(t, w.withQuorum(2, 3, w.op, w.op2, op3), op3, w.op)
	applied(t, m, 3, "revision 3 signed by two operators")
	if st := m.Status(); len(st.SignedBy) != 2 || st.SignedBy[0] != "op2" || st.SignedBy[1] != "op0" {
		t.Fatalf("who signed: %v", st.SignedBy)
	}
}

// What a revision says of the quorum is for the one after it. One operator
// cannot sign a revision that asks for one signature.
func TestARevisionCannotLowerTheBarForItself(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3 := operatorKey(t)
	dir := joined(t, w, r)
	m, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	r.publishSigned(t, w.withQuorum(2, 2, w.op, w.op2, op3), w.op)
	applied(t, m, 2, "two of three")

	// One key signs a revision without the quorum, with a quorum of one,
	// and with itself as the only operator: all refused.
	for what, text := range map[string]string{
		"that takes the key out":          w.manifestYAML(3, false, w.op, w.op2, op3),
		"that sets a quorum of one":       w.withQuorum(1, 3, w.op, w.op2, op3),
		"that lists one operator, itself": w.manifestYAML(3, false, w.op2),
	} {
		r.publishSigned(t, text, w.op2)
		refused(t, m, 2, "1 of the 2 operator signatures", "one operator signing a revision "+what)
	}
	if quorumOf(m) != 2 || len(trustOf(m)) != 3 {
		t.Fatalf("a refused revision changed the trust: quorum %d, %d keys", quorumOf(m), len(trustOf(m)))
	}

	// Two of them can lower it, and then one signs the next.
	r.publishSigned(t, w.withQuorum(1, 3, w.op, w.op2, op3), w.op2, op3)
	applied(t, m, 3, "two operators lowering the quorum to one")
	if st := m.Status(); st.OperatorQuorum != 0 || quorumOf(m) != 1 {
		t.Fatalf("after lowering: %+v, quorum %d", st, quorumOf(m))
	}
	r.publishSigned(t, w.withQuorum(1, 4, w.op, w.op2, op3), op3)
	applied(t, m, 4, "one operator under a quorum of one")
}

// The quorum is kept beside the pinned keys, so a restart asks the same,
// also offline and also when the signers of the list on disk have left.
func TestTheQuorumSurvivesARestart(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3, op4 := operatorKey(t), operatorKey(t)
	dir := joined(t, w, r)
	m, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	r.publishSigned(t, w.withQuorum(2, 2, w.op, w.op2, op3), w.op)
	applied(t, m, 2, "two of three")

	kept, err := loadTrust(filepath.Join(dir, fileTrust))
	if err != nil || kept.Quorum != 2 || len(kept.Keys) != 3 {
		t.Fatalf("operators.yaml: %+v %v", kept, err)
	}
	again, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if again.Status().Revision != 2 || quorumOf(again) != 2 || len(trustOf(again)) != 3 {
		t.Fatalf("after a restart: %+v, quorum %d", again.Status(), quorumOf(again))
	}
	r.publishSigned(t, w.withQuorum(2, 3, w.op, w.op2, op3), w.op)
	refused(t, again, 2, "1 of the 2 operator signatures", "one signature after a restart")

	// Two operators sign a list that names two others beside one of them:
	// the signers that stay are fewer than the quorum.
	r.publishSigned(t, w.withQuorum(2, 3, w.op2, op3, op4), w.op, w.op2)
	applied(t, again, 3, "a list whose signers mostly leave")
	later, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if later.Status().Revision != 3 || quorumOf(later) != 2 {
		t.Fatalf("the list on disk after its signers left: %+v, quorum %d", later.Status(), quorumOf(later))
	}
	if got := trustOf(later); len(got) != 3 || hasKey(got, w.op.Public()) || !hasKey(got, op4.Public()) {
		t.Fatalf("trusted after the signers left: %v", got)
	}
	r.publishSigned(t, w.withQuorum(2, 4, w.op2, op3, op4), op4)
	refused(t, later, 3, "1 of the 2 operator signatures", "one of the new operators alone")
	r.publishSigned(t, w.withQuorum(2, 4, w.op2, op3, op4), w.op, w.op2)
	refused(t, later, 3, "1 of the 2 operator signatures", "an operator who left, with one who stayed")
	r.publishSigned(t, w.withQuorum(2, 4, w.op2, op3, op4), op4, op3)
	applied(t, later, 4, "two of the new operators")

	// The list on disk is checked for every signature it carries.
	sigPath := filepath.Join(dir, fileSignature)
	raw, _ := os.ReadFile(sigPath)
	s, err := manifest.ParseSignature(raw)
	if err != nil || len(s.Cosignatures) != 1 {
		t.Fatalf("the signature file on disk: %+v %v", s, err)
	}
	s.Cosignatures[0].Signature = s.Signature
	spoiled, _ := s.Encode()
	if err := os.WriteFile(sigPath, spoiled, 0o644); err != nil {
		t.Fatal(err)
	}
	damaged, err := Open(Config{DataDir: dir, Fetch: func(context.Context, string) ([]byte, error) { return nil, os.ErrNotExist }})
	if err != nil {
		t.Fatal(err)
	}
	if damaged.Manifest() != nil {
		t.Fatal("a list on disk with a signature that does not verify was taken")
	}
}

// The list on disk decides whom the device trusts only when the pinned
// quorum signed it. One pinned operator's signature under a list that
// names that operator alone, put in the data directory, is taken as the
// policy it is and changes nothing about whose signatures count next.
func TestAListOnDiskThePinnedQuorumDidNotSignDoesNotDecideTrust(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3 := operatorKey(t)
	dir := joined(t, w, r)
	m, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	r.publishSigned(t, w.withQuorum(2, 2, w.op, w.op2, op3), w.op)
	applied(t, m, 2, "two of three")

	text := w.manifestYAML(3, false, w.op2)
	sig, err := manifest.Sign(w.op2, []byte(text), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := sig.Encode()
	if err := os.WriteFile(filepath.Join(dir, fileManifest), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, fileSignature), enc, 0o644); err != nil {
		t.Fatal(err)
	}
	after, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if got := trustOf(after); len(got) != 3 || quorumOf(after) != 2 {
		t.Fatalf("a list one pinned operator signed decided the trust: %d keys, quorum %d", len(got), quorumOf(after))
	}
	r.publishSigned(t, w.manifestYAML(4, true, w.op2), w.op2)
	refused(t, after, 3, "1 of the 2 operator signatures", "that operator alone, after the list on disk")
}

// A device that never applied a manifest has only the descriptor, and
// takes the quorum from it with the keys.
func TestAFirstJoinTakesTheDescriptorsQuorum(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3 := operatorKey(t)
	d := w.descriptorOf(r, w.op, w.op2, op3)
	d.Quorum = 2
	m, err := Open(Config{DataDir: t.TempDir(), Descriptor: d, Anchor: true, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	r.publishSigned(t, w.withQuorum(2, 5, w.op, w.op2, op3), w.op)
	m.Refresh(context.Background())
	if m.Manifest() != nil || !strings.Contains(m.Status().LastError, "1 of the 2 operator signatures") {
		t.Fatalf("a first list with one signature of two: %+v", m.Status())
	}
	r.publishSigned(t, w.withQuorum(2, 5, w.op, w.op2, op3), w.op2, op3)
	applied(t, m, 5, "a first list with two signatures")

	// The same descriptor without its quorum takes one signature, which is
	// why the quorum is in it.
	d1 := w.descriptorOf(r, w.op, w.op2, op3)
	loose, err := Open(Config{DataDir: t.TempDir(), Descriptor: d1, Anchor: true, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	r.publishSigned(t, w.withQuorum(2, 5, w.op, w.op2, op3), w.op)
	applied(t, loose, 5, "a descriptor without a quorum")
}

// A descriptor that replaces the operator keys brings its quorum: the
// list that ends the wait takes that many of the new keys.
func TestAReplacingDescriptorBringsItsQuorum(t *testing.T) {
	w := newWorld(t)
	r := newRepo(t)
	op3 := operatorKey(t)
	dir := joined(t, w, r)
	d := w.descriptorOf(r, w.op2, op3)
	d.Quorum = 2
	m, err := Open(Config{DataDir: dir, Descriptor: d, Anchor: true, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); !st.AwaitingOperators || st.OperatorQuorum != 2 || quorumOf(m) != 2 {
		t.Fatalf("after the new descriptor: %+v, quorum %d", st, quorumOf(m))
	}
	r.publishSigned(t, w.withQuorum(2, 2, w.op2, op3), w.op2)
	refused(t, m, 1, "1 of the 2 operator signatures", "one new key where the descriptor asks two")
	// A restart while waiting asks the same.
	waiting, err := Open(Config{DataDir: dir, Fetch: fetchFrom(r)})
	if err != nil {
		t.Fatal(err)
	}
	if !waiting.Status().AwaitingOperators || quorumOf(waiting) != 2 {
		t.Fatalf("after a restart while waiting: %+v, quorum %d", waiting.Status(), quorumOf(waiting))
	}
	refused(t, waiting, 1, "1 of the 2 operator signatures", "one new key after a restart")
	r.publishSigned(t, w.withQuorum(2, 2, w.op2, op3), w.op2, op3)
	applied(t, waiting, 2, "two new keys")
	if waiting.Status().AwaitingOperators {
		t.Fatal("the wait did not end")
	}
}

// A network without a quorum keeps its files byte for byte: the pinned
// keys as an agent from before wrote and reads them, and the descriptor.
func TestWithoutAQuorumTheFilesAreWhatTheyWere(t *testing.T) {
	w := newWorld(t)
	keys := []identity.Key{w.op.Public(), w.op2.Public()}
	path := filepath.Join(t.TempDir(), fileTrust)

	// operators.yaml, as the agent wrote it before there was a quorum.
	before, err := yaml.Marshal(map[string][]identity.Key{"operators": keys})
	if err != nil {
		t.Fatal(err)
	}
	for _, quorum := range []int{0, 1} {
		if err := saveTrust(path, manifest.Trust{Keys: keys, Quorum: quorum}); err != nil {
			t.Fatal(err)
		}
		if now, _ := os.ReadFile(path); string(now) != string(before) {
			t.Fatalf("operators.yaml with a quorum of %d:\n%s\nbefore:\n%s", quorum, now, before)
		}
	}
	// And the file from before reads as a quorum of one.
	if got, err := loadTrust(path); err != nil || got.Need() != 1 || len(got.Keys) != 2 {
		t.Fatalf("operators.yaml from before: %+v %v", got, err)
	}
	if err := saveTrust(path, manifest.Trust{Keys: keys, Quorum: 2}); err != nil {
		t.Fatal(err)
	}
	if got, err := loadTrust(path); err != nil || got.Quorum != 2 || len(got.Keys) != 2 {
		t.Fatalf("operators.yaml with a quorum of two: %+v %v", got, err)
	}

	// The descriptor, as it was encoded before it could carry a quorum.
	type descriptorBefore struct {
		Network    string         `cbor:"network"`
		Repository string         `cbor:"repository"`
		Hubs       []HubHint      `cbor:"hubs"`
		Operators  []identity.Key `cbor:"operators"`
	}
	hubs := []HubHint{{Key: w.hub.ID(), Relay: "h:4433"}}
	raw, err := identity.Marshal(descriptorBefore{Network: "testnet", Repository: "https://raw.example.org/repo/main", Hubs: hubs, Operators: keys})
	if err != nil {
		t.Fatal(err)
	}
	for _, quorum := range []int{0, 1} {
		d := &Descriptor{Network: "testnet", Repository: "https://raw.example.org/repo/main", Hubs: hubs, Operators: keys, Quorum: quorum}
		text, err := d.Encode()
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParseDescriptor(text)
		if err != nil || back.Quorum != 0 || back.Trust().Need() != 1 {
			t.Fatalf("a descriptor with a quorum of %d read back: %+v %v", quorum, back, err)
		}
		again, _ := identity.Marshal(back)
		if string(again) != string(raw) {
			t.Fatalf("a descriptor with a quorum of %d is not encoded as before", quorum)
		}
	}

	// With a quorum it carries it, through the link and through the file.
	d := &Descriptor{Network: "testnet", Repository: "https://raw.example.org/repo/main", Hubs: hubs, Operators: keys, Quorum: 2}
	text, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if back, err := ParseDescriptor(text); err != nil || back.Quorum != 2 || back.Trust().Need() != 2 || len(back.Trust().Keys) != 2 {
		t.Fatalf("a descriptor with a quorum of two: %+v %v", back, err)
	}
	file := filepath.Join(t.TempDir(), DescriptorFile)
	if err := SaveDescriptor(file, d); err != nil {
		t.Fatal(err)
	}
	if back, err := LoadDescriptor(file); err != nil || back.Quorum != 2 {
		t.Fatalf("network.yaml with a quorum of two: %+v %v", back, err)
	}
	// More signatures than keys could never be given.
	for _, quorum := range []int{3, -1} {
		bad := &Descriptor{Network: "testnet", Operators: keys, Quorum: quorum}
		if _, err := bad.Encode(); err == nil {
			t.Fatalf("a descriptor with a quorum of %d and two keys encoded", quorum)
		}
	}
}
