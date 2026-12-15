package membership

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// put serves a list at an address as its newest, signed by signers in
// that order. With kept set the address serves it under its number too,
// as one that keeps every revision does.
func (s *sources) put(t *testing.T, address string, kept bool, text string, signers ...*manifest.OperatorKey) {
	t.Helper()
	now := time.Now()
	sig, err := manifest.Sign(signers[0], []byte(text), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range signers[1:] {
		if added, err := sig.Cosign(k, []byte(text), now); err != nil || !added {
			t.Fatalf("cosign: %v %v", added, err)
		}
	}
	enc, _ := sig.Encode()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at[address]["/manifests/manifest.yaml"], s.at[address]["/manifests/manifest.sig"] = []byte(text), enc
	if kept {
		under := fmt.Sprintf("/manifests/revisions/%d/", sig.Revision)
		s.at[address][under+"manifest.yaml"], s.at[address][under+"manifest.sig"] = []byte(text), enc
	}
}

// under puts the pair an address serves as its newest under another
// number, which no address that keeps its revisions does.
func (s *sources) under(address string, number int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := fmt.Sprintf("/manifests/revisions/%d/", number)
	s.at[address][at+"manifest.yaml"], s.at[address][at+"manifest.sig"] = s.at[address]["/manifests/manifest.yaml"], s.at[address]["/manifests/manifest.sig"]
}

// numbered counts what a device asks for by number.
type numbered struct {
	mu    sync.Mutex
	asked []string
	from  func(context.Context, string) ([]byte, error)
}

func (n *numbered) fetch(ctx context.Context, url string) ([]byte, error) {
	if i := strings.Index(url, "/manifests/revisions/"); i >= 0 {
		n.mu.Lock()
		n.asked = append(n.asked, url[i+len("/manifests/revisions/"):])
		n.mu.Unlock()
	}
	return n.from(ctx, url)
}

// took is what was asked for by number since the last look, in order, as
// "3/manifest.yaml 3/manifest.sig".
func (n *numbered) took() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := strings.Join(n.asked, " ")
	n.asked = nil
	return out
}

// pairs is "3/manifest.yaml 3/manifest.sig 4/..." for the numbers given.
func pairs(numbers ...int) string {
	var out []string
	for _, n := range numbers {
		out = append(out, fmt.Sprintf("%d/manifest.yaml %d/manifest.sig", n, n))
	}
	return strings.Join(out, " ")
}

// listsOnly is "3/manifest.yaml 4/manifest.yaml" for the numbers given:
// what is asked of an address that has none of them.
func listsOnly(numbers ...int) string {
	var out []string
	for _, n := range numbers {
		out = append(out, fmt.Sprintf("%d/manifest.yaml", n))
	}
	return strings.Join(out, " ")
}

const awayAt = "https://lists.example.org/n/testnet"

// awayDevice is a device of a network that asks two of three operators
// (a, b, c), at revision 2, which fetches at awayAt. The address keeps
// revisions by number when kept is set.
func awayDevice(t *testing.T, kept bool) (w *world, s *sources, n *numbered, m *Membership, a, b, c *manifest.OperatorKey) {
	t.Helper()
	w = newWorld(t)
	a, b, c = w.op, w.op2, operatorKey(t)
	s = newSources(awayAt)
	n = &numbered{from: s.fetch}
	s.put(t, awayAt, kept, w.manifestYAML(1, false, a), a)
	m, err := Open(Config{DataDir: t.TempDir(), Fetch: n.fetch,
		Descriptor: &Descriptor{Network: "testnet", Repository: awayAt, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}, Operators: []identity.Key{a.Public()}}})
	if err != nil {
		t.Fatal(err)
	}
	applied(t, m, 1, "the first list")
	s.put(t, awayAt, kept, w.withQuorum(2, 2, a, b, c), a, b)
	applied(t, m, 2, "the list that sets two of three")
	if got := n.took(); got != "" {
		t.Fatalf("a device that follows asked for revisions by number: %s", got)
	}
	return w, s, n, m, a, b, c
}

func operatorsAre(got []identity.Key, want ...*manifest.OperatorKey) bool {
	if len(got) != len(want) {
		return false
	}
	have := make([]string, len(got))
	for i, k := range got {
		have[i] = k.String()
	}
	wanted := make([]string, len(want))
	for i, k := range want {
		wanted[i] = k.Public().String()
	}
	sort.Strings(have)
	sort.Strings(wanted)
	return strings.Join(have, " ") == strings.Join(wanted, " ")
}

// A device was off while the operators changed twice. The newest list is
// signed by two operators it has never heard of. It asks for the revisions
// in between, takes each on the signatures of the operators in force at
// that moment, and arrives at the newest: where it would be had it been
// there.
func TestADeviceThatWasAwayAsksForTheRevisionsInBetween(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	d, e := operatorKey(t), operatorKey(t)
	_ = c
	// While it is away: c gives way to d, a revision of the new three, a
	// gives way to e, and a revision that d and e sign.
	s.put(t, awayAt, true, w.withQuorum(2, 3, a, b, d), a, b)
	s.put(t, awayAt, true, w.withQuorum(2, 4, a, b, d), b, d)
	s.put(t, awayAt, true, w.withQuorum(2, 5, b, d, e), b, d)
	s.put(t, awayAt, true, w.withQuorum(2, 6, b, d, e), d, e)

	applied(t, m, 6, "the newest list, signed by two operators the device never knew")
	if got := n.took(); got != pairs(3, 4, 5) {
		t.Errorf("asked for by number: %q, want the three in between, each once, in order", got)
	}
	if !operatorsAre(trustOf(m), b, d, e) || quorumOf(m) != 2 {
		t.Errorf("the operators after the walk: %d keys, quorum %d", len(trustOf(m)), quorumOf(m))
	}
	// What it kept is the newest list and its operators: a start from the
	// directory is where the device was.
	again, err := Open(Config{DataDir: m.cfg.DataDir, Fetch: n.fetch})
	if err != nil {
		t.Fatal(err)
	}
	if st := again.Status(); st.Revision != 6 || !operatorsAre(trustOf(again), b, d, e) || quorumOf(again) != 2 {
		t.Errorf("started again: revision %d, %d keys, quorum %d", st.Revision, len(trustOf(again)), quorumOf(again))
	}
	s.put(t, awayAt, true, w.withQuorum(2, 7, b, d, e), e, b)
	applied(t, again, 7, "the next list, signed by two of the operators it arrived at")
	if got := n.took(); got != "" {
		t.Errorf("a device that follows again asked for revisions by number: %s", got)
	}
}

// The same on a network without a quorum, handed from one key to another
// in two revisions while the device was away: the newest list is signed by
// a key the device does not know at all.
func TestAHandOverWhileADeviceWasAway(t *testing.T) {
	w := newWorld(t)
	a, b := w.op, w.op2
	s := newSources(awayAt)
	n := &numbered{from: s.fetch}
	s.put(t, awayAt, true, w.manifestYAML(1, false, a), a)
	m, err := Open(Config{DataDir: t.TempDir(), Fetch: n.fetch,
		Descriptor: &Descriptor{Network: "testnet", Repository: awayAt, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}, Operators: []identity.Key{a.Public()}}})
	if err != nil {
		t.Fatal(err)
	}
	applied(t, m, 1, "the first list")
	s.put(t, awayAt, true, w.manifestYAML(2, false, a, b), a)
	s.put(t, awayAt, true, w.manifestYAML(3, false, b), b)
	s.put(t, awayAt, true, w.manifestYAML(4, true, b), b)
	applied(t, m, 4, "the newest list, signed by the key the network was handed to")
	if got := n.took(); got != pairs(2, 3) {
		t.Errorf("asked for by number: %q", got)
	}
	if !operatorsAre(trustOf(m), b) {
		t.Errorf("the operators after the walk: %v", trustOf(m))
	}
}

// An address that keeps no revisions leaves the device where it was, as
// before, with the reason it always gave and what it tried. It is not
// asked the same again for an hour; a newer list is a new question.
func TestAnAddressThatKeepsNoRevisions(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, false)
	d, e := operatorKey(t), operatorKey(t)
	s.put(t, awayAt, false, w.withQuorum(2, 3, a, b, d), a, b)
	s.put(t, awayAt, false, w.withQuorum(2, 4, a, b, d), b, d)
	s.put(t, awayAt, false, w.withQuorum(2, 5, b, d, e), b, d)
	s.put(t, awayAt, false, w.withQuorum(2, 6, b, d, e), d, e)

	refused(t, m, 2, "one this device trusts", "the newest list at an address that keeps no revisions")
	if st := m.Status(); !strings.Contains(st.LastError, "the revisions between 2 and 6 were asked for by number, and none could be taken") {
		t.Errorf("the reason does not say what was tried: %q", st.LastError)
	}
	// The list of each number was asked for, and no signature file of a
	// list that is not there.
	if got := n.took(); got != listsOnly(3, 4, 5) {
		t.Errorf("asked for by number: %q", got)
	}
	// Five minutes later: not asked again, and the reason says since when.
	refused(t, m, 2, "one this device trusts", "the same list again")
	if st := m.Status(); !strings.Contains(st.LastError, "the revisions between 2 and 6 were asked for 0s ago and did not bring this device there") {
		t.Errorf("the reason on the second fetch: %q", st.LastError)
	}
	if got := n.took(); got != "" {
		t.Errorf("asked again within the hour: %q", got)
	}
	// An hour later it is.
	m.mu.Lock()
	was := m.asked[awayAt]
	was.at = time.Now().Add(-betweenAgain - time.Second)
	m.asked[awayAt] = was
	m.mu.Unlock()
	refused(t, m, 2, "none could be taken", "the same list an hour later")
	if got := n.took(); got != listsOnly(3, 4, 5) {
		t.Errorf("asked for by number an hour later: %q", got)
	}
	// A newer list is another question, asked at once.
	s.put(t, awayAt, false, w.withQuorum(2, 7, b, d, e), d, e)
	refused(t, m, 2, "the revisions between 2 and 7 were asked for by number", "a newer list")
	if got := n.took(); got != listsOnly(3, 4, 5, 6) {
		t.Errorf("asked for by number for a newer list: %q", got)
	}
	if !operatorsAre(trustOf(m), a, b, c) || quorumOf(m) != 2 {
		t.Errorf("the operators changed without a list taken: %d keys, quorum %d", len(trustOf(m)), quorumOf(m))
	}
}

// An address is taken not to keep revisions after eight numbers in a row
// that it lacks, however many there are in between.
func TestAnAddressIsNotAskedForEveryNumber(t *testing.T) {
	w, s, n, m, _, _, _ := awayDevice(t, false)
	d, e := operatorKey(t), operatorKey(t)
	s.put(t, awayAt, false, w.withQuorum(2, 40, d, e, operatorKey(t)), d, e)
	refused(t, m, 2, "one this device trusts", "a list far ahead at an address that keeps no revisions")
	if got := n.took(); got != listsOnly(3, 4, 5, 6, 7, 8, 9, 10) {
		t.Errorf("asked for by number: %q", got)
	}
}

// A number no revision has is passed over: the walk goes on with the next.
func TestANumberNoRevisionHas(t *testing.T) {
	w, s, n, m, a, b, _ := awayDevice(t, true)
	d := operatorKey(t)
	s.put(t, awayAt, true, w.withQuorum(2, 3, a, b, d), a, b)
	// No revision 4.
	s.put(t, awayAt, true, w.withQuorum(2, 5, a, b, d), b, d)
	s.put(t, awayAt, true, w.withQuorum(2, 6, a, b, d), d, b)
	// The device knows b of the two that signed 6: short by one.
	applied(t, m, 6, "the newest list past a number no revision has")
	if got := n.took(); got != pairs(3)+" 4/manifest.yaml "+pairs(5) {
		t.Errorf("asked for by number: %q", got)
	}
}

// Numbers missing here and there do not add up: only eight in a row end
// the asking.
func TestNumbersMissingHereAndThere(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	d := operatorKey(t)
	// Every other number from 3 to 23 has a revision; the last of them
	// brings in d, and the newest is signed by b and d.
	for rev := 3; rev <= 21; rev += 2 {
		s.put(t, awayAt, true, w.withQuorum(2, rev, a, b, c), a, b)
	}
	s.put(t, awayAt, true, w.withQuorum(2, 23, a, b, d), a, b)
	s.put(t, awayAt, true, w.withQuorum(2, 25, a, b, d), b, d)
	applied(t, m, 25, "the newest list past eleven numbers that no revision has, none of them eight in a row")
	if got := strings.Count(n.took(), "manifest.sig"); got != 11 {
		t.Errorf("%d revisions fetched by number, want the 11 there are", got)
	}
}

// A list that is refused for anything but its signatures is not a reason
// to ask for revisions: one of another network, signed by two operators
// the device knows, however far ahead.
func TestOnlyAListShortOfOperatorsAsksForRevisions(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	other := strings.Replace(w.withQuorum(2, 9, a, b, c), "name: testnet", "name: othernet", 1)
	s.put(t, awayAt, true, other, a, b)
	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != 2 || !strings.Contains(st.LastError, `manifest is for network "othernet"`) || strings.Contains(st.LastError, "by number") {
		t.Fatalf("a list of another network that two operators signed: revision %d, %q", st.Revision, st.LastError)
	}
	if got := n.took(); got != "" {
		t.Errorf("asked for by number: %q", got)
	}
}

// What is under a number is taken as any fetched list is and on no other
// terms: signed by enough of the operators in force, for this network, a
// higher revision, and the revision of that number.
func TestARevisionInBetweenIsTakenOnItsSignaturesOnly(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	d, e, x, y := operatorKey(t), operatorKey(t), operatorKey(t), operatorKey(t)

	// Under 3: a list two strangers signed, which names them operators.
	// Under 4: one signed by b and by d, whom only the real revision 3
	// made an operator. The newest: signed by d and e.
	s.put(t, awayAt, true, w.withQuorum(2, 3, x, y, a), x, y)
	s.put(t, awayAt, true, w.withQuorum(2, 4, a, b, d), b, d)
	s.put(t, awayAt, false, w.withQuorum(2, 5, b, d, e), d, e)
	refused(t, m, 2, "one this device trusts", "a newest list reached only through a forged revision")
	if st := m.Status(); !strings.Contains(st.LastError, "none could be taken") {
		t.Errorf("the reason: %q", st.LastError)
	}
	if got := n.took(); got != pairs(3, 4) {
		t.Errorf("asked for by number: %q", got)
	}
	if !operatorsAre(trustOf(m), a, b, c) || quorumOf(m) != 2 {
		t.Errorf("a revision that was not taken changed the operators: %d keys, quorum %d", len(trustOf(m)), quorumOf(m))
	}

	// A list that is not taken does not end the walk: the next number is
	// asked, and taken when it counts.
	w5, s5, n5, m5, a5, b5, c5 := awayDevice(t, true)
	d5 := operatorKey(t)
	s5.put(t, awayAt, true, w5.withQuorum(2, 3, x, y, a5), x, y)
	s5.put(t, awayAt, true, w5.withQuorum(2, 4, a5, b5, d5), a5, b5)
	s5.put(t, awayAt, false, w5.withQuorum(2, 5, a5, b5, d5), b5, d5)
	_ = c5
	applied(t, m5, 5, "a newest list past a forged revision and a real one")
	if got := n5.took(); got != pairs(3, 4) {
		t.Errorf("asked for by number: %q", got)
	}

	// One operator's signature under a number is one of two there too.
	w2, s2, n2, m2, a2, b2, _ := awayDevice(t, true)
	d2, e2 := operatorKey(t), operatorKey(t)
	s2.put(t, awayAt, true, w2.withQuorum(2, 3, a2, b2, d2), a2)
	s2.put(t, awayAt, false, w2.withQuorum(2, 4, b2, d2, e2), d2, e2)
	refused(t, m2, 2, "one this device trusts", "a revision in between with one signature of two")
	if got := n2.took(); got != pairs(3) {
		t.Errorf("asked for by number: %q", got)
	}

	// A list of a later revision put under an earlier number is not the
	// revision of that number, and is not taken there, though two
	// operators the device knows signed it.
	w3, s3, _, m3, a3, b3, c3 := awayDevice(t, true)
	d3, e3 := operatorKey(t), operatorKey(t)
	s3.put(t, awayAt, false, w3.withQuorum(2, 9, a3, b3, c3), a3, b3)
	s3.under(awayAt, 3)
	s3.put(t, awayAt, false, w3.withQuorum(2, 5, b3, d3, e3), d3, e3)
	refused(t, m3, 2, "one this device trusts", "a later revision under an earlier number")

	// A list of another network under a number is not taken.
	w4, s4, _, m4, a4, b4, c4 := awayDevice(t, true)
	other := strings.Replace(w4.withQuorum(2, 3, a4, b4, c4), "name: testnet", "name: othernet", 1)
	s4.put(t, awayAt, true, other, a4, b4)
	s4.put(t, awayAt, false, w4.withQuorum(2, 4, a4, b4, c4), operatorKey(t), operatorKey(t))
	refused(t, m4, 2, "one this device trusts", "a list of another network under a number")
}

// A device that has no list yet has a descriptor and no revision to count
// from: it does not ask. Neither does one whose operator keys a new
// descriptor replaced, which waits for a list signed by the new keys.
func TestWhoDoesNotAskForRevisions(t *testing.T) {
	w := newWorld(t)
	a, b := w.op, w.op2
	s := newSources(awayAt)
	n := &numbered{from: s.fetch}
	s.put(t, awayAt, true, w.manifestYAML(1, false, a), a)
	s.put(t, awayAt, true, w.manifestYAML(2, false, a, b), a)
	s.put(t, awayAt, true, w.manifestYAML(3, false, b), b)
	s.put(t, awayAt, true, w.manifestYAML(4, false, b), b)
	descriptor := func(keys ...*manifest.OperatorKey) *Descriptor {
		d := &Descriptor{Network: "testnet", Repository: awayAt, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}}
		for _, k := range keys {
			d.Operators = append(d.Operators, k.Public())
		}
		return d
	}
	// It joins with a descriptor from before the hand-over.
	m, err := Open(Config{DataDir: t.TempDir(), Fetch: n.fetch, Descriptor: descriptor(a)})
	if err != nil {
		t.Fatal(err)
	}
	refused(t, m, 0, "one this device trusts", "joining with a descriptor from before a hand-over")
	if got := n.took(); got != "" {
		t.Errorf("a device without a list asked for revisions by number: %s", got)
	}

	// A device at revision 2 is given a descriptor with another key, and
	// the newest list is signed by a key that is neither.
	away, s2, n2, m2, a2, b2, c2 := awayDevice(t, true)
	fresh, x, y := operatorKey(t), operatorKey(t), operatorKey(t)
	s2.put(t, awayAt, true, away.withQuorum(2, 3, a2, b2, c2), a2, b2)
	s2.put(t, awayAt, true, away.withQuorum(2, 4, x, y, a2), x, y)
	d := descriptor(fresh)
	d.Hubs = []HubHint{{Key: away.hub.ID(), Relay: "hub.example.org:4433"}}
	waiting, err := Open(Config{DataDir: m2.cfg.DataDir, Fetch: n2.fetch, Descriptor: d, Anchor: true})
	if err != nil {
		t.Fatal(err)
	}
	if !waiting.Status().AwaitingOperators {
		t.Fatalf("the device does not wait for the new keys: %+v", waiting.Status())
	}
	refused(t, waiting, 2, "one this device trusts", "a device that waits for a list signed by new keys")
	if got := n2.took(); got != "" {
		t.Errorf("a device that waits for new keys asked for revisions by number: %s", got)
	}
}

// The device's own address keeps no revisions and a hub the list names
// does: the device arrives through the hub, and says where its list came
// from.
func TestTheRevisionsInBetweenComeFromAHub(t *testing.T) {
	w := newWorld(t)
	a, b, c, d, e := w.op, w.op2, operatorKey(t), operatorKey(t), operatorKey(t)
	const own, hub = "https://lists.example.org/n/testnet", "https://hub.example.org/n/testnet"
	list := func(revision int, ops ...*manifest.OperatorKey) string {
		y := w.withQuorum(2, revision, ops...)
		hubs := fmt.Sprintf("hubs:\n  - name: hub\n    relay: hub.example.org:4433\n    status: %s\n    key: %s\n", hub, w.hub.ID())
		i, j := strings.Index(y, "hubs:\n"), strings.Index(y, "members:\n")
		return y[:i] + hubs + y[j:]
	}
	s := newSources(own, hub)
	n := &numbered{from: s.fetch}
	both := func(text string, signers ...*manifest.OperatorKey) {
		s.put(t, own, false, text, signers...)
		s.put(t, hub, true, text, signers...)
	}
	both(strings.Replace(list(1, a), "  operator_quorum: 2\n", "", 1), a)
	m, err := Open(Config{DataDir: t.TempDir(), Fetch: n.fetch,
		Descriptor: &Descriptor{Network: "testnet", Repository: own, Hubs: []HubHint{{Key: w.hub.ID(), Relay: "hub.example.org:4433"}}, Operators: []identity.Key{a.Public()}}})
	if err != nil {
		t.Fatal(err)
	}
	applied(t, m, 1, "the first list")
	both(list(2, a, b, c), a, b)
	applied(t, m, 2, "two of three")
	both(list(3, a, b, d), a, b)
	both(list(4, b, d, e), b, d)
	both(list(5, b, d, e), d, e)
	n.took()

	m.Refresh(context.Background())
	if st := m.Status(); st.Revision != 5 || st.LastError != "" || st.Source != hub {
		t.Fatalf("with a hub that keeps the revisions: %+v", st)
	}
	// Its own address was asked first and had none; the hub had both.
	if got := n.took(); got != listsOnly(3, 4)+" "+pairs(3, 4) {
		t.Errorf("asked for by number: %q", got)
	}
}

// No more than sixty-four revisions are asked for in one fetch. A device
// further behind goes on from where it got to at its next fetch.
func TestSoManyRevisionsAtOnce(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	d, e, f := operatorKey(t), operatorKey(t), operatorKey(t)
	const last = 2 + betweenMost + 4
	for rev := 3; rev < last-1; rev++ {
		s.put(t, awayAt, true, w.withQuorum(2, rev, a, b, c), a, b)
	}
	// The last but one hands the network to three other keys, signed by
	// two of the ones in force and two of its own; the newest is theirs.
	s.put(t, awayAt, true, w.withQuorum(2, last-1, d, e, f), a, b, d, e)
	s.put(t, awayAt, true, w.withQuorum(2, last, d, e, f), d, e)

	refused(t, m, 2+betweenMost, "one this device trusts", "a device more revisions behind than one fetch asks for")
	if st := m.Status(); !strings.Contains(st.LastError, fmt.Sprintf("the revisions between 2 and %d were asked for by number, and %d taken", last, betweenMost)) {
		t.Errorf("the reason: %q", st.LastError)
	}
	if got := strings.Count(n.took(), "manifest.yaml"); got != betweenMost {
		t.Errorf("%d lists asked for by number in one fetch, want %d", got, betweenMost)
	}
	// Each one taken was kept: a device started again there goes on from
	// where it got to, not from where it began.
	again, err := Open(Config{DataDir: m.cfg.DataDir, Fetch: n.fetch})
	if err != nil {
		t.Fatal(err)
	}
	if st := again.Status(); st.Revision != 2+betweenMost {
		t.Fatalf("started again after sixty-four revisions: at revision %d", st.Revision)
	}
	applied(t, again, last, "the same device at its next fetch")
	if got := strings.Count(n.took(), "manifest.yaml"); got != 3 {
		t.Errorf("%d lists asked for by number at the next fetch, want the 3 left", got)
	}
	if !operatorsAre(trustOf(again), d, e, f) {
		t.Errorf("the operators at the end")
	}
	// The device that was not started again goes on the same way.
	applied(t, m, last, "the device that kept running, at its next fetch")
}

// Nothing is asked for by number when the list that does not count is the
// very next revision: there is none in between.
func TestTheNextRevisionHasNoneInBetween(t *testing.T) {
	w, s, n, m, a, b, c := awayDevice(t, true)
	s.put(t, awayAt, true, w.withQuorum(2, 3, a, b, c), operatorKey(t), operatorKey(t))
	refused(t, m, 2, "one this device trusts", "the next revision, signed by strangers")
	if st := m.Status(); strings.Contains(st.LastError, "by number") {
		t.Errorf("the reason speaks of revisions in between: %q", st.LastError)
	}
	if got := n.took(); got != "" {
		t.Errorf("asked for by number: %q", got)
	}
}
