package report

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

const network = "testnet"

var (
	from = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to   = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	made = time.Date(2027, 1, 1, 0, 0, 30, 0, time.UTC)
)

func seedOf(b byte) identity.Seed {
	var s identity.Seed
	for i := range s {
		s[i] = b + byte(i)
	}
	return s
}

func deviceOf(b byte) *identity.DeviceKey {
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = b ^ byte(i*7)
	}
	d, err := identity.DeviceKeyFromSeed(seed)
	if err != nil {
		panic(err)
	}
	return d
}

// world is a network with a month behind it: two operators, of which the
// second comes in with revision 10 and signs revision 11; a hub; anna with
// a laptop, bruno who joins in revision 10, and a storage device of the
// member "site".
type world struct {
	t                   *testing.T
	op, op2, stranger   *manifest.OperatorKey
	hub, otherHub       *identity.DeviceKey
	anna, bruno, site   identity.Seed
	laptop, bruno1, nas *identity.DeviceKey
	certs               map[identity.Key]*identity.SignedCertificate
	manifests           map[uint64]Published
	// The times the hub began to serve revisions 10 and 11.
	since10, since11 time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, hub: deviceOf(0xa0), otherHub: deviceOf(0xa1), anna: seedOf(1), bruno: seedOf(60), site: seedOf(120),
		laptop: deviceOf(0x20), bruno1: deviceOf(0x30), nas: deviceOf(0x40), certs: map[identity.Key]*identity.SignedCertificate{},
		manifests: map[uint64]Published{}, since10: from.Add(5 * 24 * time.Hour), since11: from.Add(20 * 24 * time.Hour)}
	var err error
	for _, k := range []**manifest.OperatorKey{&w.op, &w.op2, &w.stranger} {
		if *k, err = manifest.NewOperatorKey(); err != nil {
			t.Fatal(err)
		}
	}
	issue := func(s identity.Seed, d *identity.DeviceKey, roles ...string) {
		c, err := identity.Issue(s, identity.Certificate{Network: network, Device: d.ID(), Roles: roles, IssuedAt: from.Add(-24 * time.Hour), Serial: 1})
		if err != nil {
			t.Fatal(err)
		}
		w.certs[d.ID()] = c
	}
	issue(w.anna, w.laptop, identity.RoleClient)
	issue(w.bruno, w.bruno1, identity.RoleClient)
	issue(w.site, w.nas, identity.RoleClient, identity.RoleStorage)
	w.manifests[9] = w.signed(w.op, w.yaml(9, false, "", w.op), from.Add(-30*24*time.Hour))
	w.manifests[10] = w.signed(w.op, w.yaml(10, true, "", w.op, w.op2), w.since10.Add(-time.Minute))
	w.manifests[11] = w.signed(w.op2, w.yaml(11, true, "", w.op2), w.since11.Add(-time.Minute))
	return w
}

// yaml is a manifest of the network: with bruno or without, with a block
// of revocations or none, and the operators it names.
func (w *world) yaml(revision int, withBruno bool, revocations string, ops ...*manifest.OperatorKey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema: 3\nrevision: %d\nnetwork:\n  name: %s\n  encoding: {k: 1, n: 2}\n  signature_max_age_days: 30\noperators:\n", revision, network)
	for i, o := range ops {
		fmt.Fprintf(&b, "  - name: op%d\n    key: %s\n", i, o.Public())
	}
	fmt.Fprintf(&b, "hubs:\n  - name: hub-one\n    relay: hub.example.org:4433\n    key: %s\nmembers:\n", w.hub.ID())
	fmt.Fprintf(&b, "  - name: site\n    key: %s\n    contribution_gb: 1000\n    joined: 2026-01-01\n    status: active\n", w.site.MemberKey())
	fmt.Fprintf(&b, "  - name: anna\n    key: %s\n    contribution_gb: 0\n    allocation_gb: 5\n    sponsor: {member: site, gb: 5}\n    joined: 2026-02-01\n    status: active\n", w.anna.MemberKey())
	if withBruno {
		fmt.Fprintf(&b, "  - name: bruno\n    key: %s\n    contribution_gb: 0\n    allocation_gb: 5\n    sponsor: {member: site, gb: 5}\n    joined: 2026-12-06\n    status: active\n", w.bruno.MemberKey())
	}
	fmt.Fprintf(&b, "storage:\n  - member: site\n    device: %s\n    name: nas-one\n", w.nas.ID())
	return b.String() + revocations
}

// signed is a manifest as its operator signed it, at a time by the
// operator's clock; the month's first moment when none is given.
func (w *world) signed(op *manifest.OperatorKey, text string, at ...time.Time) Published {
	w.t.Helper()
	when := from
	if len(at) > 0 {
		when = at[0]
	}
	sig, err := manifest.Sign(op, []byte(text), when)
	if err != nil {
		w.t.Fatal(err)
	}
	enc, err := sig.Encode()
	if err != nil {
		w.t.Fatal(err)
	}
	return Published{Manifest: []byte(text), Signature: enc}
}

// sent is a statement as a device sent it.
func (w *world) sent(s *statement.Signed, err error) []byte {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := s.Encode()
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func (w *world) test(dev *identity.DeviceKey, seq uint64, at time.Time, change func(*statement.RestoreTest)) []byte {
	st := statement.RestoreTest{Head: statement.Head{Seq: seq, At: at}, SnapshotAt: at.Add(-time.Hour), Sets: 2, SetsTested: 2, Files: 555, Bytes: 107_000_000,
		Sampled: 20, Read: 20, ReadBytes: 19_000_000, Compared: 20, CycleSince: from.Add(24 * time.Hour), CycleFiles: int64(20 * seq), CycleBytes: int64(19_000_000 * seq), CycleDays: 90}
	if change != nil {
		change(&st)
	}
	return w.sent(statement.SignRestoreTest(dev, w.certs[dev.ID()], st))
}

// backup is the statement of a run of a backup set: one that ended well
// with a snapshot of 5,320 files, unless the test changes it.
func (w *world) backup(dev *identity.DeviceKey, seq uint64, at time.Time, change func(*statement.Backup)) []byte {
	st := statement.Backup{Head: statement.Head{Seq: seq, At: at}, Started: at.Add(-13 * time.Minute), Sets: 2, Oldest: at.Add(-20 * time.Hour),
		Files: 5320, Bytes: 42_000_000_000, Uploaded: 310_000_000, Skipped: 3}
	if change != nil {
		change(&st)
	}
	return w.sent(statement.SignBackup(dev, w.certs[dev.ID()], st))
}

func (w *world) scrub(seq uint64, day time.Time) []byte {
	return w.sent(statement.SignScrub(w.nas, w.certs[w.nas.ID()], statement.Scrub{Head: statement.Head{Seq: seq, At: day.Add(24*time.Hour + 5*time.Minute)}, Day: day.Format("2006-01-02"),
		Shares: 2887, Bytes: 1_234_000_000, Checked: 96, Failed: int64(seq - 1), Unreadable: 0, AllSince: from.Add(-240 * time.Hour)}))
}

func (w *world) inventory(seq uint64, day time.Time) []byte {
	list := sha256.Sum256([]byte(fmt.Sprint("list ", seq)))
	owners := []statement.InventoryOwner{{Member: w.anna.MemberKey(), Shares: 2000, Bytes: 900_000_000, List: list[:]}, {Member: w.bruno.MemberKey(), Shares: 887, Bytes: 334_000_000, List: list[:]}}
	if !owners[0].Member.Less(owners[1].Member) {
		owners[0], owners[1] = owners[1], owners[0]
	}
	return w.sent(statement.SignInventory(w.nas, w.certs[w.nas.ID()], statement.Inventory{Head: statement.Head{Seq: seq, At: day.Add(24*time.Hour + 5*time.Minute)},
		Day: day.Format("2006-01-02"), Generation: 9000 + seq, Owners: owners}))
}

// entry is a statement of the month: what the device sent and what the
// hub says of it.
type entry struct {
	kind      string
	device    *identity.DeviceKey
	seq       uint64
	received  time.Time
	sent      []byte
	compared  string
	differing int
}

// month is the statements of the world's month. Anna's laptop tested
// three times, and the hub never had the third of its four numbers;
// bruno's device tested once after he joined; the storage device signed
// two days.
func (w *world) month() []entry {
	day := func(n int) time.Time { return from.Add(time.Duration(n) * 24 * time.Hour) }
	return []entry{
		{statement.KindRestoreTest, w.laptop, 1, day(2).Add(time.Minute), w.test(w.laptop, 1, day(2), nil), "", 0},
		{statement.KindRestoreTest, w.laptop, 2, day(9).Add(time.Minute), w.test(w.laptop, 2, day(9), func(s *statement.RestoreTest) { s.Read, s.Failed = 18, 2 }), "", 0},
		{statement.KindRestoreTest, w.laptop, 4, day(23).Add(time.Minute), w.test(w.laptop, 4, day(23), nil), "", 0},
		{statement.KindRestoreTest, w.bruno1, 1, day(7).Add(time.Minute), w.test(w.bruno1, 1, day(7), nil), "", 0},
		{statement.KindScrub, w.nas, 1, day(11).Add(6 * time.Minute), w.scrub(1, day(10)), "", 0},
		{statement.KindScrub, w.nas, 2, day(12).Add(6 * time.Minute), w.scrub(2, day(11)), "", 0},
		{statement.KindInventory, w.nas, 1, day(11).Add(6 * time.Minute), w.inventory(1, day(10)), ComparedAgrees, 0},
		{statement.KindInventory, w.nas, 2, day(12).Add(6 * time.Minute), w.inventory(2, day(11)), ComparedDiffers, 1},
		// The backups, after the rest so that the tests that name an entry
		// by its place find it where it was. Anna's laptop ran four times:
		// twice well, both on one day, once without publishing anything
		// and once part way. Bruno's ran once, with a set of his never backed
		// up yet.
		{statement.KindBackup, w.laptop, 1, day(1).Add(3 * time.Hour), w.backup(w.laptop, 1, day(1).Add(3*time.Hour-time.Minute), nil), "", 0},
		{statement.KindBackup, w.laptop, 2, day(1).Add(5 * time.Hour), w.backup(w.laptop, 2, day(1).Add(5*time.Hour-time.Minute), func(b *statement.Backup) { b.Files, b.Bytes = 5400, 43_000_000_000 }), "", 0},
		{statement.KindBackup, w.laptop, 3, day(9).Add(3 * time.Hour), w.backup(w.laptop, 3, day(9).Add(3*time.Hour-time.Minute), func(b *statement.Backup) {
			b.Failed, b.Files, b.Bytes, b.Uploaded, b.Skipped = true, 0, 0, 0, 0
		}), "", 0},
		{statement.KindBackup, w.laptop, 4, day(10).Add(3 * time.Hour), w.backup(w.laptop, 4, day(10).Add(3*time.Hour-time.Minute), func(b *statement.Backup) { b.Partial = true }), "", 0},
		{statement.KindBackup, w.bruno1, 1, day(7).Add(3 * time.Hour), w.backup(w.bruno1, 1, day(7).Add(3*time.Hour-time.Minute), func(b *statement.Backup) { b.Oldest = time.Time{} }), "", 0},
	}
}

// build makes the report of the world's month: the record sealed by the
// hub, and the file. The changes are applied in turn: to the entries, to
// the record before it is sealed, and to the file after.
type changes struct {
	entries func([]entry) []entry
	record  func(*Record)
	hub     *identity.DeviceKey
	file    func(*File)
}

func sortRecord(r *Record) {
	for i := 1; i < len(r.Statements); i++ {
		for j := i; j > 0 && before(statementKey(r.Statements[j]), statementKey(r.Statements[j-1])); j-- {
			r.Statements[j], r.Statements[j-1] = r.Statements[j-1], r.Statements[j]
		}
	}
	for i := 1; i < len(r.Placement); i++ {
		for j := i; j > 0 && r.Placement[j].Member.Less(r.Placement[j-1].Member); j-- {
			r.Placement[j], r.Placement[j-1] = r.Placement[j-1], r.Placement[j]
		}
	}
	for i := 1; i < len(r.Devices); i++ {
		for j := i; j > 0 && r.Devices[j].Device.Less(r.Devices[j-1].Device); j-- {
			r.Devices[j], r.Devices[j-1] = r.Devices[j-1], r.Devices[j]
		}
	}
	for i := 1; i < len(r.Deletions); i++ {
		for j := i; j > 0 && r.Deletions[j].Member.Less(r.Deletions[j-1].Member); j-- {
			r.Deletions[j], r.Deletions[j-1] = r.Deletions[j-1], r.Deletions[j]
		}
	}
}

func (w *world) build(c changes) *File {
	w.t.Helper()
	entries := w.month()
	if c.entries != nil {
		entries = c.entries(entries)
	}
	f := &File{Revisions: map[uint64]Published{}, Statements: map[string][]byte{}}
	r := Record{Network: network, From: from, To: to, Made: made, Recorded: from.Add(6 * 24 * time.Hour),
		Missing: []Missing{{Kind: statement.KindRestoreTest, Device: w.laptop.ID(), First: 3, Last: 3}},
		Placement: []Placement{{Member: w.anna.MemberKey(), Objects: 2000, Placed: 1995, UnderPlaced: 5, Bytes: 450_000_000},
			{Member: w.bruno.MemberKey(), Objects: 887, Placed: 887, Bytes: 167_000_000}},
		Repairs:   Repairs{Ordered: 3, Done: 3},
		Deletions: []Deletion{{Member: w.anna.MemberKey(), Objects: 4}},
		Devices: []Device{{Device: w.laptop.ID(), Member: w.anna.MemberKey(), Roles: []string{"client"}, Days: 20, Version: "3.0.51"},
			{Device: w.bruno1.ID(), Member: w.bruno.MemberKey(), Roles: []string{"client"}, Days: 12, Version: "3.0.51"},
			{Device: w.nas.ID(), Member: w.site.MemberKey(), Roles: []string{"client", "storage"}, Days: 25, Version: "3.0.50"}}}
	for n, since := range map[uint64]time.Time{9: {}, 10: w.since10, 11: w.since11} {
		sum := sha256.Sum256(w.manifests[n].Manifest)
		r.Revisions = append(r.Revisions, Revision{Revision: n, SHA256: sum[:], Since: since})
		f.Revisions[n] = w.manifests[n]
	}
	for i := 1; i < len(r.Revisions); i++ {
		for j := i; j > 0 && r.Revisions[j].Revision < r.Revisions[j-1].Revision; j-- {
			r.Revisions[j], r.Revisions[j-1] = r.Revisions[j-1], r.Revisions[j]
		}
	}
	for _, e := range entries {
		sum := sha256.Sum256(e.sent)
		r.Statements = append(r.Statements, Statement{Kind: e.kind, Device: e.device.ID(), Seq: e.seq, SHA256: sum[:], Received: e.received, Compared: e.compared, Differing: e.differing})
		f.Statements[StatementName(e.kind, e.device.ID(), e.seq)] = e.sent
	}
	sortRecord(&r)
	if c.record != nil {
		c.record(&r)
	}
	hub := w.hub
	if c.hub != nil {
		hub = c.hub
	}
	body, sig, err := Seal(hub, r)
	if err != nil {
		w.t.Fatalf("the record was not sealed: %v", err)
	}
	f.Record, f.Signature = body, sig
	if c.file != nil {
		c.file(f)
	}
	return f
}

func (w *world) trust() []identity.Key { return []identity.Key{w.op.Public()} }

func TestAReportThatChecks(t *testing.T) {
	w := newWorld(t)
	f := w.build(changes{})
	res := Verify(f, w.trust())
	if !res.OK() {
		t.Fatalf("a good report does not check: %q", res.Problems)
	}
	if len(res.Manifests) != 3 || res.Latest().Revision != 11 || len(res.Statements) != 13 {
		t.Fatalf("%d manifests, %d statements", len(res.Manifests), len(res.Statements))
	}
	// Each statement under the revision that was in force when the hub
	// had it: anna's first under 9, bruno's under 10, her last under 11.
	under := map[string]uint64{}
	for _, c := range res.Statements {
		if !c.Good || c.Signed == nil {
			t.Errorf("the %s number %d is not good", c.Listed.Kind, c.Listed.Seq)
		}
		under[fmt.Sprint(c.Listed.Kind, " ", c.Listed.Device.Short(), " ", c.Listed.Seq)] = c.Revision
	}
	for what, revision := range map[string]uint64{
		fmt.Sprint(statement.KindRestoreTest, " ", w.laptop.ID().Short(), " ", 1): 9,
		fmt.Sprint(statement.KindRestoreTest, " ", w.bruno1.ID().Short(), " ", 1): 10,
		fmt.Sprint(statement.KindRestoreTest, " ", w.laptop.ID().Short(), " ", 4): 11,
		fmt.Sprint(statement.KindScrub, " ", w.nas.ID().Short(), " ", 2):          10,
	} {
		if under[what] != revision {
			t.Errorf("%s was checked under revision %d, and %d was in force", what, under[what], revision)
		}
	}

	// It is the same through a file: written, read, checked.
	raw, err := f.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.Bytes()
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatalf("the same report written twice is other bytes (%v)", err)
	}
	back, err := Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(back.Record, f.Record) || !bytes.Equal(back.Signature, f.Signature) || len(back.Revisions) != 3 || len(back.Statements) != 13 {
		t.Fatalf("the report read back is another")
	}
	res = Verify(back, w.trust())
	if !res.OK() {
		t.Fatalf("the report read back from its file does not check: %q", res.Problems)
	}
	// Either operator the first revision's signer is among will do, and a
	// stranger's key beside it changes nothing.
	if r := Verify(back, []identity.Key{w.stranger.Public(), w.op.Public()}); !r.OK() {
		t.Errorf("with a second trusted key: %q", r.Problems)
	}

	var out bytes.Buffer
	Print(&out, res)
	text := out.String()
	for _, want := range []string{
		"Evidence report of the network testnet for December 2026 (UTC)",
		"signed by the hub hub-one (" + w.hub.ID().Short() + ") on 2027-01-01 00:00:30 UTC",
		"the hub's daily records begin on 2026-12-07",
		"revision 9  signed 2026-11-01 00:00:00 UTC  in force when the month began",
		"revision 10  signed 2026-12-05 23:59:00 UTC  served by the hub since 2026-12-06 00:00:00 UTC\n",
		"revision 11  signed 2026-12-20 23:59:00 UTC  served by the hub since 2026-12-21 00:00:00 UTC\n",
		"anna    " + w.laptop.ID().Short() + "  3      2 ",
		"20 of 20, 19 MB",
		"555 files, 107 MB",
		"80 files, 76 MB since 2026-12-02, of a walk of 90 days",
		"bruno   " + w.bruno1.ID().Short() + "  1      1 ",
		"nas-one  " + w.nas.ID().Short() + "  2     192      1       0 ",
		"2026-12-12  2887 shares, 1.2 GB  2026-11-21",
		"nas-one  " + w.nas.ID().Short() + "  2       1      1       0 ",
		"2887 shares of 2 members, 1.2 GB",
		"anna    2000     1995          5             0           450 MB",
		"REPAIRS  ordered by the hub in the month: 3; done: 3; ended badly: 0",
		"anna: 4",
		"site    " + w.nas.ID().Short() + "  nas-one  client,storage  25          3.0.50",
		"restore-test, number 3, of device " + w.laptop.ID().Short(),
		"the 3 manifest revisions are signed by an operator you trust or by one the revision before names",
		"the 13 statements are in the file as the record lists them",
		"BACKUPS  as each device signed them, a run of one backup set each",
		"anna    " + w.laptop.ID().Short() + "  4     2           1        1       1 ",
		"2026-12-02 04:59:00 UTC  5400 files, 43 GB  2, each backed up since 2026-12-10 06:59:00 UTC",
		"bruno   " + w.bruno1.ID().Short() + "  1     1           0        0       1 ",
		"2026-12-08 02:59:00 UTC  5320 files, 42 GB  2, not every one backed up yet",
		"\nok\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the printed report lacks %q", want)
		}
	}
	if strings.Contains(text, "DOES NOT CHECK") || strings.Contains(text, "problem") || strings.Contains(text, "made before the month ended") {
		t.Errorf("a good report is printed with a problem:\n%s", text)
	}
	if t.Failed() {
		t.Logf("the printed report:\n%s", text)
	}

	// A hub that noted no time for any revision: each statement is still
	// checked under the revision that was in force, by when the operators
	// signed. Bruno's, had by the hub on the eighth, is under revision 10.
	untimed := w.build(changes{record: func(r *Record) {
		for i := range r.Revisions {
			r.Revisions[i].Since = time.Time{}
		}
	}})
	res = Verify(untimed, w.trust())
	if !res.OK() {
		t.Fatalf("a report whose hub noted no time for its revisions: %q", res.Problems)
	}
	for _, c := range res.Statements {
		want := map[uint64]uint64{1: 9, 2: 10, 4: 11}[c.Listed.Seq]
		if c.Listed.Device == w.bruno1.ID() {
			want = 10
		}
		if c.Listed.Kind == statement.KindRestoreTest && c.Revision != want {
			t.Errorf("without the hub's times, the restore test number %d of %s is under revision %d, and %d was in force", c.Listed.Seq, c.Listed.Device.Short(), c.Revision, want)
		}
	}
	out.Reset()
	Print(&out, res)
	if !strings.Contains(out.String(), "revision 10  signed 2026-12-05 23:59:00 UTC\n") || strings.Contains(out.String(), "served by the hub since") {
		t.Errorf("revisions the hub noted no time for are printed as:\n%s", out.String())
	}

	// A report made before the month ended says so.
	early := w.build(changes{record: func(r *Record) { r.Made = from.Add(25 * 24 * time.Hour) }})
	out.Reset()
	res = Verify(early, w.trust())
	Print(&out, res)
	if !res.OK() || !strings.Contains(out.String(), "made before the month ended") {
		t.Errorf("a report made on the 26th: %q\n%s", res.Problems, out.String())
	}
	// And one of a month with nothing in it but its manifest.
	empty := w.build(changes{entries: func([]entry) []entry { return nil }, record: func(r *Record) {
		r.Missing, r.Placement, r.Deletions, r.Devices, r.Repairs, r.Recorded = nil, nil, nil, nil, Repairs{}, time.Time{}
	}})
	out.Reset()
	res = Verify(empty, w.trust())
	Print(&out, res)
	if !res.OK() || strings.Count(out.String(), "  none\n") != 8 {
		t.Errorf("a report of a month with nothing in it: %q\n%s", res.Problems, out.String())
	}
}

func TestReportsThatDoNotCheck(t *testing.T) {
	w := newWorld(t)
	revoked := func() string {
		rv, err := identity.Revoke(w.anna, identity.Revocation{Network: network, Device: w.laptop.ID(), Serial: 0, RevokedAt: from.Add(19 * 24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("revocations:\n  - member: %s\n    device: %s\n    serial: 0\n    revoked_at: %s\n    signature: %s\n",
			w.anna.MemberKey(), w.laptop.ID(), rv.Revocation.RevokedAt.Format(time.RFC3339), base64.StdEncoding.EncodeToString(rv.Signature))
	}
	other := newWorld(t) // another network's people, with the same names
	swap := func(f *File, kind string, dev *identity.DeviceKey, seq uint64, data []byte) {
		f.Statements[StatementName(kind, dev.ID(), seq)] = data
	}
	relist := func(r *Record, kind string, dev *identity.DeviceKey, seq uint64, change func(*Statement)) {
		for i := range r.Statements {
			if s := &r.Statements[i]; s.Kind == kind && s.Device == dev.ID() && s.Seq == seq {
				change(s)
				return
			}
		}
		t.Fatalf("no %s number %d", kind, seq)
	}
	rehash := func(r *Record, kind string, dev *identity.DeviceKey, seq uint64, data []byte) {
		relist(r, kind, dev, seq, func(s *Statement) { sum := sha256.Sum256(data); s.SHA256 = sum[:] })
	}
	for name, c := range map[string]struct {
		trust   []identity.Key
		changes changes
		says    string
	}{
		"no key to trust": {[]identity.Key{}, changes{}, "no operator key to trust was given"},
		"a key that signed nothing": {[]identity.Key{w.stranger.Public()}, changes{},
			"revision 9, the first of the report, is not signed by an operator you trust"},
		"only the later operator's key": {[]identity.Key{w.op2.Public()}, changes{},
			"revision 9, the first of the report, is not signed by an operator you trust"},
		"a later revision signed by an operator the one before does not name": {nil, changes{file: func(f *File) {
			f.Revisions[10] = w.signed(w.stranger, string(w.manifests[10].Manifest))
		}}, "revision 10 is not signed by an operator revision 9 names"},
		"the last revision signed by the operator that was dropped": {nil, changes{record: func(r *Record) {
			p := w.signed(w.op, w.yaml(12, true, "", w.op2))
			sum := sha256.Sum256(p.Manifest)
			r.Revisions = append(r.Revisions, Revision{Revision: 12, SHA256: sum[:], Since: w.since11.Add(time.Hour)})
		}, file: func(f *File) { f.Revisions[12] = w.signed(w.op, w.yaml(12, true, "", w.op2)) }}, "revision 12 is not signed by an operator revision 11 names"},
		"a manifest changed after it was listed": {nil, changes{file: func(f *File) {
			p := f.Revisions[10]
			p.Manifest = append(append([]byte{}, p.Manifest...), '\n')
			f.Revisions[10] = p
		}}, "revision 10 in the file is not the manifest the record lists"},
		"a revision the file does not have":     {nil, changes{file: func(f *File) { delete(f.Revisions, 10) }}, "revision 10 is listed in the record and not whole in the file"},
		"a revision without its signature file": {nil, changes{file: func(f *File) { f.Revisions[11] = Published{Manifest: f.Revisions[11].Manifest} }}, "revision 11 is listed in the record and not whole in the file"},
		"a revision the record does not list":   {nil, changes{file: func(f *File) { f.Revisions[8] = w.signed(w.op, w.yaml(8, false, "", w.op)) }}, "revision 8 is in the file and not in the record"},
		"a manifest under another number": {nil, changes{record: func(r *Record) {
			r.Revisions[2].Revision = 12
		}, file: func(f *File) { f.Revisions[12] = f.Revisions[11]; delete(f.Revisions, 11) }}, "revision 12 of the report is another manifest"},
		"a revision said to be served before the one before it": {nil, changes{record: func(r *Record) { r.Revisions[2].Since = w.since10.Add(-time.Hour) }},
			"revision 11 is said to be served before revision 10 was"},
		"a hub the manifests do not name":      {nil, changes{hub: w.otherHub}, "which is no hub of revision 11"},
		"a record another key signed":          {nil, changes{file: func(f *File) { f.Signature = w.otherHub.Sign(Domain, f.Record) }}, "the record is not signed by the hub it names"},
		"a record signed under another domain": {nil, changes{file: func(f *File) { f.Signature = w.hub.Sign("restore-test", f.Record) }}, "the record is not signed by the hub it names"},
		"a statement the file does not have": {nil, changes{file: func(f *File) { delete(f.Statements, StatementName(statement.KindScrub, w.nas.ID(), 2)) }},
			"the scrub number 2 of device " + w.nas.ID().Short() + " is listed in the record and not in the file"},
		"a statement changed after it was listed": {nil, changes{file: func(f *File) {
			swap(f, statement.KindRestoreTest, w.laptop, 2, w.test(w.laptop, 2, from.Add(9*24*time.Hour), nil))
		}},
			"the restore-test number 2 of device " + w.laptop.ID().Short() + " in the file is not the statement the record lists"},
		"a statement the record does not list": {nil, changes{file: func(f *File) { swap(f, statement.KindRestoreTest, w.laptop, 5, w.test(w.laptop, 5, from, nil)) }},
			"restore-test/" + w.laptop.ID().String() + "-5.cbor is in the file and not in the record"},
		"a statement under another number": {nil, changes{record: func(r *Record) {
			rehash(r, statement.KindRestoreTest, w.bruno1, 1, w.test(w.bruno1, 2, from.Add(7*24*time.Hour), nil))
		}, file: func(f *File) {
			swap(f, statement.KindRestoreTest, w.bruno1, 1, w.test(w.bruno1, 2, from.Add(7*24*time.Hour), nil))
		}},
			"is listed as another kind, device or number than it is"},
		"a statement under another device": {nil, changes{record: func(r *Record) {
			rehash(r, statement.KindRestoreTest, w.bruno1, 1, w.test(w.laptop, 1, from, nil))
		}, file: func(f *File) { swap(f, statement.KindRestoreTest, w.bruno1, 1, w.test(w.laptop, 1, from, nil)) }},
			"is listed as another kind, device or number than it is"},
		"a statement signed by another device": {nil, changes{entries: func(es []entry) []entry {
			st, _ := statement.Decode(es[3].sent)
			st.Signature = w.laptop.Sign(st.Kind, st.Body)
			es[3].sent, _ = st.Encode()
			return es
		}}, "the restore-test number 1 of device " + w.bruno1.ID().Short() + " does not verify"},
		"a statement of another network's device": {nil, changes{entries: func(es []entry) []entry {
			st, _ := statement.Decode(es[3].sent)
			st.Certificate.Certificate.Network = "othernet"
			es[3].sent, _ = st.Encode()
			return es
		}}, "does not verify"},
		"bytes that are no statement": {nil, changes{entries: func(es []entry) []entry { es[4].sent = []byte("a scrub, honestly"); return es }}, "the scrub number 1 of device " + w.nas.ID().Short() + " does not read"},
		"a statement from before its member was admitted": {nil, changes{entries: func(es []entry) []entry { es[3].received = from.Add(3 * 24 * time.Hour); return es }},
			"the restore-test number 1 of device " + w.bruno1.ID().Short() + " is of a device revision 9 does not admit"},
		"a statement from before its member was admitted, by the operators' times": {nil, changes{entries: func(es []entry) []entry { es[3].received = from.Add(3 * 24 * time.Hour); return es }, record: func(r *Record) {
			for i := range r.Revisions {
				r.Revisions[i].Since = time.Time{}
			}
		}}, "the restore-test number 1 of device " + w.bruno1.ID().Short() + " is of a device revision 9 does not admit"},
		"a statement of a member of the same name in another network": {nil, changes{entries: func(es []entry) []entry {
			es[3].device, es[3].sent = other.bruno1, other.test(other.bruno1, 1, from.Add(7*24*time.Hour), nil)
			return es
		}, record: func(r *Record) {
			// The other world's keys are these, so the device is the same
			// and the member's key too: what differs is nothing. A member
			// the manifest does not have is the case below.
		}}, ""},
		"a statement of a device its member revoked": {nil, changes{record: func(r *Record) {
			p := w.signed(w.op2, w.yaml(11, true, revoked(), w.op2))
			sum := sha256.Sum256(p.Manifest)
			r.Revisions[2].SHA256 = sum[:]
		}, file: func(f *File) { f.Revisions[11] = w.signed(w.op2, w.yaml(11, true, revoked(), w.op2)) }},
			"the restore-test number 4 of device " + w.laptop.ID().Short() + " is of a device revision 11 does not admit"},
		"a statement of a member no revision has": {nil, changes{entries: func(es []entry) []entry {
			dev, seed := deviceOf(0x77), seedOf(200)
			cert, _ := identity.Issue(seed, identity.Certificate{Network: network, Device: dev.ID(), Roles: []string{identity.RoleClient}, IssuedAt: from, Serial: 1})
			s, _ := statement.SignRestoreTest(dev, cert, statement.RestoreTest{Head: statement.Head{Seq: 1, At: from.Add(time.Hour)}, SnapshotAt: from})
			sent, _ := s.Encode()
			return append(es, entry{statement.KindRestoreTest, dev, 1, from.Add(2 * time.Hour), sent, "", 0})
		}}, "is of a device revision 9 does not admit"},
		"a statement the hub had before the month": {nil, changes{record: func(r *Record) {
			relist(r, statement.KindRestoreTest, w.laptop, 1, func(s *Statement) { s.Received = from.Add(-time.Second) })
		}}, "is said to have reached the hub outside the month"},
		"a statement the hub had after the month": {nil, changes{record: func(r *Record) {
			relist(r, statement.KindRestoreTest, w.laptop, 4, func(s *Statement) { s.Received = to })
		}}, "is said to have reached the hub outside the month"},
		"a statement the hub had after it made the report": {nil, changes{record: func(r *Record) {
			r.Made = from.Add(22 * 24 * time.Hour)
		}}, "the restore-test number 4 of device " + w.laptop.ID().Short() + " is said to have reached the hub outside the month, or after the report was made"},
		"a restore test said to be compared": {nil, changes{record: func(r *Record) {
			relist(r, statement.KindRestoreTest, w.laptop, 1, func(s *Statement) { s.Compared = ComparedAgrees })
		}}, "is no inventory, and the record says what became of comparing it"},
		"a number missing that the record does not say is": {nil, changes{record: func(r *Record) { r.Missing = nil }},
			"go from 2 to 4, and the record does not say 3 is missing"},
		"a run of missing numbers that ends too soon": {nil, changes{entries: func(es []entry) []entry {
			es[2].seq, es[2].sent = 6, w.test(w.laptop, 6, from.Add(23*24*time.Hour), nil)
			return es
		}, record: func(r *Record) { r.Missing[0].Last = 4 }}, "go from 2 to 6, and the record does not say 5 is missing"},
		"a number both kept and missing": {nil, changes{record: func(r *Record) { r.Missing[0].First, r.Missing[0].Last = 2, 3 }},
			"the restore-test number 2 of device " + w.laptop.ID().Short() + " is listed as kept and as missing"},
	} {
		if c.says == "" {
			continue // a case kept for what it explains
		}
		trust := c.trust
		if trust == nil {
			trust = w.trust()
		}
		f := w.build(c.changes)
		// Through the file, as a reader has it.
		raw, err := f.Bytes()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		back, err := Read(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		res := Verify(back, trust)
		if res.OK() {
			t.Errorf("%s: it checks", name)
			continue
		}
		found := false
		for _, p := range res.Problems {
			found = found || strings.Contains(p, c.says)
		}
		if !found {
			t.Errorf("%s: the problems are %q, and none says %q", name, res.Problems, c.says)
		}
		var out bytes.Buffer
		Print(&out, res)
		if !strings.HasPrefix(out.String(), "THIS REPORT DOES NOT CHECK") || !strings.Contains(out.String(), "  problem: ") || strings.HasSuffix(out.String(), "\nok\n") {
			t.Errorf("%s is printed as if it checked:\n%s", name, out.String())
		}
	}

	// A missing run that covers a gap in two parts is as good as one.
	two := w.build(changes{entries: func(es []entry) []entry {
		es[2].seq, es[2].sent = 7, w.test(w.laptop, 7, from.Add(23*24*time.Hour), nil)
		return es
	}, record: func(r *Record) {
		r.Missing = []Missing{{statement.KindRestoreTest, w.laptop.ID(), 3, 4}, {statement.KindRestoreTest, w.laptop.ID(), 5, 6}}
	}})
	if res := Verify(two, w.trust()); !res.OK() {
		t.Errorf("a gap said in two runs: %q", res.Problems)
	}
	// A run before the first number the hub had in the month is the hub's
	// word, and one of a device with no statement in the month too.
	prior := w.build(changes{entries: func(es []entry) []entry { return es[1:] }, record: func(r *Record) {
		r.Missing = []Missing{{statement.KindRestoreTest, w.laptop.ID(), 1, 1}, {statement.KindRestoreTest, w.laptop.ID(), 3, 3}}
	}})
	if res := Verify(prior, w.trust()); !res.OK() {
		t.Errorf("a number missing before the month's first: %q", res.Problems)
	}

	// Many problems: fifty are spelled out, the rest counted.
	many := w.build(changes{file: func(f *File) {
		for i := 0; i < 80; i++ {
			f.Statements[StatementName("restore-test", w.laptop.ID(), uint64(100+i))] = []byte("x")
		}
	}})
	res := Verify(many, w.trust())
	if len(res.Problems) != mostProblems || res.More != 30 {
		t.Errorf("%d problems spelled out and %d more", len(res.Problems), res.More)
	}
	var out bytes.Buffer
	Print(&out, res)
	if !strings.Contains(out.String(), "and 30 more") {
		t.Error("the problems beyond fifty are not counted in print")
	}
}

func TestRecordsThatAreNone(t *testing.T) {
	w := newWorld(t)
	good := w.build(changes{})
	base, err := Parse(good.Record)
	if err != nil {
		t.Fatal(err)
	}
	if base.V != 1 || base.Hub != w.hub.ID() || len(base.Statements) != 13 || !base.From.Equal(from) || !base.To.Equal(to) {
		t.Fatalf("the record read back: %+v", base)
	}
	h := sha256.Sum256([]byte("x"))
	for name, change := range map[string]func(*Record){
		"no network":                        func(r *Record) { r.Network = "" },
		"not a month":                       func(r *Record) { r.To = r.To.Add(time.Hour) },
		"a month that starts on the second": func(r *Record) { r.From, r.To = r.From.Add(24*time.Hour), r.To.Add(24*time.Hour) },
		"two months":                        func(r *Record) { r.To = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC) },
		"made before its month":             func(r *Record) { r.Made = from.Add(-time.Second) },
		"no revision":                       func(r *Record) { r.Revisions = nil },
		"revisions out of order":            func(r *Record) { r.Revisions[0], r.Revisions[1] = r.Revisions[1], r.Revisions[0] },
		"a revision twice":                  func(r *Record) { r.Revisions[1].Revision = 9 },
		"a revision's short hash":           func(r *Record) { r.Revisions[0].SHA256 = h[:20] },
		"a statement's short hash":          func(r *Record) { r.Statements[0].SHA256 = nil },
		"statements out of order":           func(r *Record) { r.Statements[0], r.Statements[1] = r.Statements[1], r.Statements[0] },
		"a statement twice":                 func(r *Record) { r.Statements[1] = r.Statements[0] },
		"a statement with number zero":      func(r *Record) { r.Statements[0].Seq = 0 },
		"a statement of no kind":            func(r *Record) { r.Statements[0].Kind = "" },
		"an outcome nobody knows":           func(r *Record) { r.Statements[0].Compared = "probably" },
		"a count of members that differ, of an inventory that agrees": func(r *Record) {
			for i := range r.Statements {
				if r.Statements[i].Compared == ComparedAgrees {
					r.Statements[i].Differing = 2
				}
			}
		},
		"a missing run that ends before it begins": func(r *Record) { r.Missing[0].Last = 2 },
		"a missing run from zero":                  func(r *Record) { r.Missing[0].First = 0 },
		"missing runs that overlap": func(r *Record) {
			r.Missing = []Missing{{statement.KindRestoreTest, w.laptop.ID(), 3, 5}, {statement.KindRestoreTest, w.laptop.ID(), 5, 6}}
		},
		"more objects placed than the member has": func(r *Record) { r.Placement[0].Placed = r.Placement[0].Objects + 1 },
		"a count below zero":                      func(r *Record) { r.Placement[0].Bytes = -1 },
		"placement out of order":                  func(r *Record) { r.Placement[0], r.Placement[1] = r.Placement[1], r.Placement[0] },
		"repairs below zero":                      func(r *Record) { r.Repairs.Failed = -1 },
		"deletions below zero":                    func(r *Record) { r.Deletions[0].Objects = -4 },
		"a device heard on 32 days":               func(r *Record) { r.Devices[0].Days = 32 },
		"devices out of order":                    func(r *Record) { r.Devices[0], r.Devices[1] = r.Devices[1], r.Devices[0] },
	} {
		r := *base
		r.Revisions, r.Statements = append([]Revision{}, base.Revisions...), append([]Statement{}, base.Statements...)
		r.Missing, r.Placement = append([]Missing{}, base.Missing...), append([]Placement{}, base.Placement...)
		r.Deletions, r.Devices = append([]Deletion{}, base.Deletions...), append([]Device{}, base.Devices...)
		change(&r)
		if _, _, err := Seal(w.hub, r); err == nil {
			t.Errorf("%s: sealed", name)
		}
		// And as bytes somebody else encoded and signed.
		r.V, r.Hub = Version, w.hub.ID()
		body, err := identity.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(body); err == nil {
			t.Errorf("%s: read", name)
		}
		f := *good
		f.Record, f.Signature = body, w.hub.Sign(Domain, body)
		if res := Verify(&f, w.trust()); res.OK() || res.Record != nil || len(res.Problems) != 1 || !strings.HasPrefix(res.Problems[0], "the record does not read") {
			t.Errorf("%s: verified, or refused for another reason: %q", name, res.Problems)
		}
	}
	// A later version, and a field this version does not have.
	var m map[string]any
	if err := identity.UnmarshalLenient(good.Record, &m); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(){
		"a later version":                    func() { m["v"] = 2 },
		"a field this version does not have": func() { m["addresses"] = []string{"192.0.2.7"} },
	} {
		change()
		body, err := identity.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Parse(body); err == nil {
			t.Errorf("%s: read", name)
		}
		m["v"] = 1
		delete(m, "addresses")
	}
	var out bytes.Buffer
	Print(&out, Verify(&File{Record: []byte("no record")}, w.trust()))
	if !strings.HasPrefix(out.String(), "This file does not check as an evidence report.") || !strings.Contains(out.String(), "problem: the record does not read") {
		t.Errorf("a file whose record does not read is printed as:\n%s", out.String())
	}
}

// What the record's bytes are is pinned: a change to them is a change of
// format. The keys are made of fixed, published seeds and protect nothing.
func TestKnownAnswer(t *testing.T) {
	hub, dev := deviceOf(0xa0), deviceOf(0x20)
	member := seedOf(1).MemberKey()
	sum := func(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }
	r := Record{Network: network, From: from, To: to, Made: made, Recorded: from.Add(6 * 24 * time.Hour),
		Revisions: []Revision{{Revision: 9, SHA256: sum("nine")}, {Revision: 10, SHA256: sum("ten"), Since: from.Add(5 * 24 * time.Hour)}},
		Statements: []Statement{{Kind: "restore-test", Device: dev.ID(), Seq: 2, SHA256: sum("a test"), Received: from.Add(49 * time.Hour)},
			{Kind: "share-inventory", Device: dev.ID(), Seq: 1, SHA256: sum("an inventory"), Received: from.Add(73 * time.Hour), Compared: ComparedDiffers, Differing: 1}},
		Missing:   []Missing{{Kind: "restore-test", Device: dev.ID(), First: 1, Last: 1}},
		Placement: []Placement{{Member: member, Objects: 2887, Placed: 2882, UnderPlaced: 4, Unreadable: 1, Bytes: 617_000_000}},
		Repairs:   Repairs{Ordered: 3, Done: 2, Failed: 1},
		Deletions: []Deletion{{Member: member, Objects: 4}},
		Devices:   []Device{{Device: dev.ID(), Member: member, Roles: []string{"client", "storage"}, Days: 25, Version: "3.0.51"}}}
	body, sig, err := Seal(hub, r)
	if err != nil {
		t.Fatal(err)
	}
	const wantBody = "ae61760162746f1a6b36ec80636875625820a48aad3f096dd27fd9ea9073631921c433c724f4f2d78b40f5fda2b8f67284d36466726f6d1a6b0e0e00" +
		"646d6164651a6b36ec9e676465766963657381a56464617973181965726f6c65738266636c69656e746773746f7261676566646576696365582082ef" +
		"03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f75b541c7e911666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b" +
		"79d2ce327abf01ac57169e6776657273696f6e66332e302e3531676d697373696e6781a4646b696e646c726573746f72652d74657374646c61737401" +
		"6566697273740166646576696365582082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f75b541c7e911676e6574776f726b67746573" +
		"746e65746772657061697273a364646f6e6502666661696c656401676f72646572656403687265636f726465641a6b15f7006964656c6574696f6e73" +
		"81a2666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e676f626a656374730469706c6163656d65" +
		"6e7481a66562797465731a24c6ac40666d656d6265725820adfb803f5041e815299ec043d77aab56b6bdf4fb9b79d2ce327abf01ac57169e66706c61" +
		"636564190b42676f626a65637473190b476a756e7265616461626c65016c756e6465725f706c6163656404697265766973696f6e7382a26673686132" +
		"35365820edcd8e701a2df0cd66a39bae6aa156cf16fe2b9653ef65f7d31742e2352421e4687265766973696f6e09a36573696e63651a6b14a5806673" +
		"68613235365820e4432baa90819aaef51d2a7f8e148bf7e679610f3173752fabb4dcb2d0f418d3687265766973696f6e0a6a73746174656d656e7473" +
		"82a56373657102646b696e646c726573746f72652d7465737466646576696365582082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8714d1f" +
		"75b541c7e911667368613235365820a82639b6f8c3a6e536d8cc562c3b86ff4b012c84ab230c1e5be649aa9ad26d216872656365697665641a6b10bf" +
		"10a76373657101646b696e646f73686172652d696e76656e746f727966646576696365582082ef03d118574a12a1cdf166dac3848196fd2ec9967bf8" +
		"714d1f75b541c7e9116673686132353658200be414c62cfb50ff37c0368a428682bb54fb1897f75efb1fbcffc428cc0ab84668636f6d706172656467" +
		"646966666572736872656365697665641a6b12109069646966666572696e6701"
	const wantSig = "f7cbc353d8afa7cf41b50578e10479806a5fc836e9d0b6048f5d4009118a227fd6797a5896e5764af01a289fe0c691f5a1788dfe60cb8ad724a9c277c7c23b09"
	if got := hex.EncodeToString(body); got != wantBody {
		t.Errorf("the record encodes as\n%s", got)
	}
	if got := hex.EncodeToString(sig); got != wantSig {
		t.Errorf("the record is signed as\n%s", got)
	}
	back, err := Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	again, err := identity.Marshal(back)
	if err != nil || !bytes.Equal(again, body) {
		t.Errorf("the record read back and encoded again is other bytes (%v)", err)
	}
	if err := identity.VerifyDevice(hub.ID(), Domain, body, sig); err != nil {
		t.Error(err)
	}
	// A record without the optional fields leaves them out.
	r.Recorded, r.Revisions[1].Since, r.Statements[1].Compared, r.Statements[1].Differing = time.Time{}, time.Time{}, "", 0
	bare, _, err := Seal(hub, r)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"recorded", "since", "compared", "differing"} {
		if bytes.Contains(bare, []byte(field)) {
			t.Errorf("a record without %q carries the field", field)
		}
	}
}

func TestFilesThatAreNoReport(t *testing.T) {
	w := newWorld(t)
	good := w.build(changes{})
	type item struct {
		name string
		data []byte
		kind byte
	}
	archive := func(items ...item) []byte {
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		for _, it := range items {
			kind := it.kind
			if kind == 0 {
				kind = tar.TypeReg
			}
			h := &tar.Header{Name: it.name, Mode: 0o644, Size: int64(len(it.data)), Typeflag: kind}
			if kind != tar.TypeReg {
				h.Size, h.Linkname = 0, "report.cbor"
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if kind == tar.TypeReg {
				if _, err := tw.Write(it.data); err != nil {
					t.Fatal(err)
				}
			}
		}
		_ = tw.Close()
		return b.Bytes()
	}
	rec, sig := item{name: recordName, data: good.Record}, item{name: signatureName, data: []byte(base64.StdEncoding.EncodeToString(good.Signature) + "\n")}
	if f, err := Read(bytes.NewReader(archive(rec, sig))); err != nil || !bytes.Equal(f.Signature, good.Signature) {
		t.Fatalf("a file of a record and its signature: %v", err)
	}
	for name, c := range map[string]struct {
		raw  []byte
		says string
	}{
		"no archive":                    {[]byte("an evidence report, honestly"), "does not read as a report"},
		"nothing":                       {nil, "no record or no signature"},
		"no signature":                  {archive(rec), "no record or no signature"},
		"no record":                     {archive(sig), "no record or no signature"},
		"a signature that is no base64": {archive(rec, item{name: signatureName, data: []byte("!!")}), "report.sig"},
		"an entry twice":                {archive(rec, sig, rec), "twice"},
		"a link":                        {archive(rec, sig, item{name: "statements/scrub/link.cbor", kind: tar.TypeSymlink}), "not a plain file"},
		"a directory":                   {archive(rec, sig, item{name: "statements", kind: tar.TypeDir}), "not a plain file"},
		"a name no report has":          {archive(rec, sig, item{name: "notes.txt", data: []byte("hello")}), "not a name a report has"},
		"a name that climbs out":        {archive(rec, sig, item{name: "statements/../../etc/passwd.cbor", data: []byte("x")}), "not a name a report has"},
		"a name with a step back in it": {archive(rec, sig, item{name: "statements/../x.cbor", data: []byte("x")}), "not a name a report has"},
		"a name with a step in place":   {archive(rec, sig, item{name: "statements/./x.cbor", data: []byte("x")}), "not a name a report has"},
		"a name with a backslash":       {archive(rec, sig, item{name: "statements/scrub/a\\b.cbor", data: []byte("x")}), "not a name a report has"},
		"a name from the root":          {archive(rec, sig, item{name: "/report.cbor", data: []byte("x")}), "not a name a report has"},
		"a revision that is no number":  {archive(rec, sig, item{name: "revisions/ten/manifest.yaml", data: []byte("x")}), "not a name a report has"},
		"a revision written with zeros": {archive(rec, sig, item{name: "revisions/010/manifest.yaml", data: []byte("x")}), "not a name a report has"},
		"another file of a revision":    {archive(rec, sig, item{name: "revisions/10/notes.txt", data: []byte("x")}), "not a name a report has"},
		"a statement that is no cbor":   {archive(rec, sig, item{name: "statements/scrub/x.txt", data: []byte("x")}), "not a name a report has"},
		"a statement too deep":          {archive(rec, sig, item{name: "statements/scrub/a/b.cbor", data: []byte("x")}), "not a name a report has"},
		"an entry too long":             {archive(rec, sig, item{name: "statements/scrub/long.cbor", data: make([]byte, mostEntry+1)}), "longer than anything in a report"},
	} {
		if _, err := Read(bytes.NewReader(c.raw)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A file cut short.
	raw, err := good.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bytes.NewReader(raw[:len(raw)/2])); err == nil {
		t.Error("half a file reads as a report")
	}
}
