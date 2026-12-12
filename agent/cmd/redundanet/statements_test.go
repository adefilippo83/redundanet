package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// What a restore test found becomes a statement only for a hub that asked,
// with the test's counts and nothing of its paths.
func TestRestoreTestStatement(t *testing.T) {
	dir := t.TempDir()
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "lab", Device: dev.ID(), Roles: []string{identity.RoleClient}, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 6, 11, 30, 25, 0, time.UTC)
	v := &restore.Verification{At: at, Snapshot: "2026-12-06T09:10:28Z", Sampled: 20, Verified: 18, Bytes: 40960, Compared: 17, Unchanged: 18,
		Failed: []string{"/home/anna/documents/payroll.xlsx: differs from the unchanged source", "/home/anna/documents/notes.txt: not enough shares"}}
	v.SnapshotAt = time.Date(2026, 12, 6, 9, 10, 28, 0, time.UTC)
	// A test that took a sample of one snapshot: nothing is said of a walk.
	told := jobs.Tested{V: v, Sets: 2, SetsTested: 1, Files: 1300, Bytes: 8702264}

	out := statement.Open(dir, dev.ID())
	if signed, err := restoreTestStatement(out, dev, cert, told); err != nil || signed != nil {
		t.Fatalf("a statement for a hub that did not ask: %v, %d bytes", err, len(signed))
	}
	if _, err := os.Stat(filepath.Join(dir, "statements.json")); err == nil {
		t.Fatal("a file was written on a device no hub asked")
	}
	if err := out.Held(map[string]uint64{statement.KindRestoreTest: 4}); err != nil {
		t.Fatal(err)
	}
	signed, err := restoreTestStatement(out, dev, cert, told)
	if err != nil || signed == nil {
		t.Fatalf("the statement: %v", err)
	}
	s, err := statement.Decode(signed)
	if err != nil {
		t.Fatal(err)
	}
	h, err := s.Verify("lab")
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.RestoreTest()
	if err != nil {
		t.Fatal(err)
	}
	if h.Seq != 5 || !h.At.Equal(at) || h.Device != dev.ID() || h.Member != seed.MemberKey() ||
		!st.SnapshotAt.Equal(v.SnapshotAt) || st.Sets != 2 || st.SetsTested != 1 || st.Files != 1300 || st.Bytes != 8702264 ||
		st.Sampled != 20 || st.Read != 18 || st.ReadBytes != 40960 || st.Compared != 17 || st.Failed != 2 || st.CycleDays != 0 || !st.CycleSince.IsZero() {
		t.Fatalf("the statement says %+v", st)
	}
	for _, private := range []string{"anna", "payroll", "documents", "notes", "xlsx", "home", "shares", "differs"} {
		if bytes.Contains(signed, []byte(private)) {
			t.Errorf("the statement carries %q", private)
		}
	}
	// It waits for the hub, and the next one has the next number.
	if got := out.Pending(map[string]uint64{statement.KindRestoreTest: 4}, at); len(got) != 1 || !bytes.Equal(got[0], signed) {
		t.Fatalf("%d statements wait for the hub", len(got))
	}
	next, err := restoreTestStatement(out, dev, cert, told)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := statement.Decode(next); s == nil {
		t.Fatal("the second statement does not read")
	} else if h, err := s.Verify("lab"); err != nil || h.Seq != 6 {
		t.Fatalf("the second statement: %v, number %d", err, h.Seq)
	}

	// What the transport asks and tells: a hub that holds more than this
	// device signed moves the next number on, is sent what it has not
	// acknowledged, and what it says it kept waits no longer.
	send, acked := statementHooks(out, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := send(map[string]uint64{statement.KindRestoreTest: 20}); len(got) != 2 || !bytes.Equal(got[0], signed) || !bytes.Equal(got[1], next) {
		t.Fatalf("%d statements for the hub whose channel came up", len(got))
	}
	acked(wire.StatementAck{Kind: statement.KindRestoreTest, Seq: 5})
	if got := send(map[string]uint64{statement.KindRestoreTest: 20}); len(got) != 1 || !bytes.Equal(got[0], next) {
		t.Fatalf("%d statements wait after one was acknowledged", len(got))
	}
	after, err := restoreTestStatement(out, dev, cert, told)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := statement.Decode(after); s == nil {
		t.Fatal("the third statement does not read")
	} else if h, err := s.Verify("lab"); err != nil || h.Seq != 21 {
		t.Fatalf("the statement after the hub said it holds number 20: %v, number %d", err, h.Seq)
	}
	// A test that walks says how far the walk is.
	told.Walk = &jobs.Coverage{Since: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC), Days: 90, Files: 1250, Bytes: 8700000, DoneFiles: 640, DoneBytes: 4100200}
	told.Files, told.Bytes = told.Walk.Files, told.Walk.Bytes
	walking, err := restoreTestStatement(out, dev, cert, told)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := statement.Decode(walking); s == nil {
		t.Fatal("the walking test's statement does not read")
	} else if _, err := s.Verify("lab"); err != nil {
		t.Fatal(err)
	} else if st, err := s.RestoreTest(); err != nil || !st.CycleSince.Equal(told.Walk.Since) || st.CycleFiles != 640 || st.CycleBytes != 4100200 || st.CycleDays != 90 ||
		st.Files != 1250 || st.Bytes != 8700000 {
		t.Fatalf("the walking test's statement says %+v, %v", st, err)
	}
	// A hub that asks for a kind this program cannot sign is sent nothing.
	if got := send(map[string]uint64{"something-later": 0}); len(got) != 0 {
		t.Fatalf("%d statements for a hub that asked for another kind", len(got))
	}
}

// heldFake is a store that holds what the test says.
type heldFake struct {
	generation uint64
	owners     []store.OwnerInventory
}

func (h heldFake) Inventory() (uint64, []store.OwnerInventory, error) {
	return h.generation, h.owners, nil
}

// What a storage device says of the days its scrub closed: for a hub that
// asked, the scrub of each day and, once, what it holds.
func TestStorageStatements(t *testing.T) {
	dir := t.TempDir()
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "lab", Device: dev.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 8, 0, 10, 0, 0, time.UTC)
	since := time.Date(2026, 11, 6, 3, 0, 0, 0, time.UTC)
	days := []store.ScrubDay{
		{Day: "2026-12-06", Shares: 40, Bytes: 9000, Checked: 3, Failed: 1, Unreadable: 0, AllSince: since},
		{Day: "2026-12-07", Shares: 40, Bytes: 9000, Checked: 2, Failed: 0, Unreadable: 1},
	}
	var a, b identity.Key
	a[0], b[0] = 1, 2
	holds := heldFake{generation: 77, owners: []store.OwnerInventory{{Owner: a, Shares: 30, Bytes: 7000, List: [32]byte{1}}, {Owner: b, Shares: 10, Bytes: 2000, List: [32]byte{2}}}}

	out := statement.Open(dir, dev.ID())
	// Nobody asked: nothing is signed.
	if signed, err := storageStatements(out, dev, cert, holds, days, now); err != nil || len(signed) != 0 {
		t.Fatalf("for a hub that did not ask: %d statements, %v", len(signed), err)
	}
	// A hub asks for the scrub only.
	if err := out.Held(map[string]uint64{statement.KindScrub: 0}); err != nil {
		t.Fatal(err)
	}
	signed, err := storageStatements(out, dev, cert, holds, days, now)
	if err != nil || len(signed) != 2 || signed[0].kind != statement.KindScrub || signed[1].kind != statement.KindScrub {
		t.Fatalf("for a hub that asked for the scrub: %d statements, %v", len(signed), err)
	}
	for i, s := range signed {
		st, err := statement.Decode(s.signed)
		if err != nil {
			t.Fatal(err)
		}
		h, err := st.Verify("lab")
		if err != nil {
			t.Fatal(err)
		}
		sc, err := st.Scrub()
		if err != nil {
			t.Fatal(err)
		}
		d := days[i]
		if h.Seq != uint64(i+1) || !h.At.Equal(now) || sc.Day != d.Day || sc.Shares != d.Shares || sc.Bytes != d.Bytes || sc.Checked != d.Checked || sc.Failed != d.Failed ||
			sc.Unreadable != d.Unreadable || !sc.AllSince.Equal(d.AllSince) {
			t.Errorf("the scrub of %s: number %d, %+v", d.Day, h.Seq, sc)
		}
	}
	// A hub asks for both: a scrub for each day, and one inventory, of
	// the last day.
	if err := out.Held(map[string]uint64{statement.KindScrub: 2, statement.KindInventory: 5}); err != nil {
		t.Fatal(err)
	}
	signed, err = storageStatements(out, dev, cert, holds, days, now)
	if err != nil || len(signed) != 3 || signed[2].kind != statement.KindInventory {
		t.Fatalf("for a hub that asked for both: %d statements, %v", len(signed), err)
	}
	st, err := statement.Decode(signed[2].signed)
	if err != nil {
		t.Fatal(err)
	}
	h, err := st.Verify("lab")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := st.Inventory()
	if err != nil || h.Seq != 6 || inv.Day != "2026-12-07" || inv.Generation != 77 || len(inv.Owners) != 2 || inv.Owners[0].Member != a || inv.Owners[0].Shares != 30 ||
		inv.Owners[1].Bytes != 2000 || inv.Owners[0].List[0] != 1 || inv.Owners[1].List[0] != 2 {
		t.Fatalf("the inventory: number %d, %+v, %v", h.Seq, inv, err)
	}
	// No day closed: nothing to say, not even of what is held.
	if signed, err := storageStatements(out, dev, cert, holds, nil, now); err != nil || len(signed) != 0 {
		t.Fatalf("with no day closed: %d statements, %v", len(signed), err)
	}
	// An inventory too long to travel is not signed, and says so; the
	// day's scrub is.
	var many []store.OwnerInventory
	for i := 0; i < 800; i++ {
		var k identity.Key
		k[0], k[1] = byte(i>>8), byte(i)
		many = append(many, store.OwnerInventory{Owner: k, Shares: 1, Bytes: 1})
	}
	signed, err = storageStatements(out, dev, cert, heldFake{generation: 78, owners: many}, days[1:], now)
	if err == nil || len(signed) != 1 || signed[0].kind != statement.KindScrub {
		t.Fatalf("with 800 members to list: %d statements, %v", len(signed), err)
	}
	// The number an inventory would have had is not used up.
	signed, err = storageStatements(out, dev, cert, holds, days[1:], now)
	if err != nil || len(signed) != 2 {
		t.Fatal(err)
	}
	if st, _ := statement.Decode(signed[1].signed); st == nil {
		t.Fatal("the inventory does not read")
	} else if h, err := st.Verify("lab"); err != nil || h.Seq != 7 {
		t.Fatalf("the inventory after one that was too long: number %d, %v", h.Seq, err)
	}
}

// A storage device's day, end to end on one machine: its store scrubs,
// the day ends, the maintenance closes it, and what a hub asked for is
// signed with what the store counted and holds.
func TestAStorageDevicesDay(t *testing.T) {
	root := filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 21, 0, 0, 0, time.UTC)
	st, err := store.Open(store.Config{Root: root, RecordPath: filepath.Join(t.TempDir(), "storage-id"), Now: func() time.Time { return now },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "lab", Device: dev.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: now, Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	out := statement.Open(t.TempDir(), dev.ID())
	if err := out.Held(map[string]uint64{statement.KindScrub: 0, statement.KindInventory: 0}); err != nil {
		t.Fatal(err)
	}
	var signed []signedStatement
	closed := func(days []store.ScrubDay) {
		got, err := storageStatements(out, dev, cert, st, days, now)
		if err != nil {
			t.Error(err)
		}
		signed = append(signed, got...)
	}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	tick := func() { storeTick(context.Background(), st, nil, nil, nil, nil, closed, lg) }

	// An empty store, a day and a night: nothing to say.
	tick()
	now = now.Add(24 * time.Hour)
	tick()
	if len(signed) != 0 {
		t.Fatalf("an empty store signed %d statements", len(signed))
	}
	// It takes a share of a member's object on the 7th, and its scrub
	// reads the share again.
	content := bytes.Repeat([]byte("a share to scrub\n"), 400)
	r := bytes.NewReader(content)
	hash, err := object.HashSpool(r, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := object.Encode(r, int64(len(content)), hash, object.Params{K: 2, N: 4, SegmentSize: 4096, Cipher: object.CipherAESGCM}, object.ConvergenceSecret(seed.Secret()), seed.MemberKey())
	if err != nil {
		t.Fatal(err)
	}
	blocks := make([][]byte, enc.Geometry().Segments())
	if err := enc.Shares(context.Background(), func(share, seg int, b []byte) error {
		if share == 1 {
			blocks[seg] = append([]byte(nil), b...)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sd, err := object.Sign(enc.Descriptor, dev, cert)
	if err != nil {
		t.Fatal(err)
	}
	put, err := st.BeginPut(sd, 1)
	if err != nil {
		t.Fatal(err)
	}
	for seg := put.Resume(); seg < put.Segments(); seg++ {
		if err := put.WriteBlock(seg, blocks[seg]); err != nil {
			t.Fatal(err)
		}
	}
	if err := put.Complete(); err != nil {
		t.Fatal(err)
	}
	tick()
	if len(signed) != 0 {
		t.Fatalf("before the day ended: %d statements", len(signed))
	}
	// The day ends: the next tick closes it and signs both statements.
	scrubbedAt := now
	now = time.Date(2026, 12, 8, 0, 5, 0, 0, time.UTC)
	tick()
	if len(signed) != 2 || signed[0].kind != statement.KindScrub || signed[1].kind != statement.KindInventory {
		t.Fatalf("after the day ended: %d statements", len(signed))
	}
	sc, err := statement.Decode(signed[0].signed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sc.Verify("lab"); err != nil {
		t.Fatal(err)
	}
	// The tick of the 8th scrubbed again before it closed the 7th: the
	// share was last checked on the 8th, and the 7th counts its own one.
	if day, err := sc.Scrub(); err != nil || day.Day != "2026-12-07" || day.Shares != 1 || day.Bytes == 0 || day.Checked != 1 || day.Failed != 0 || day.Unreadable != 0 ||
		!day.AllSince.Equal(now) || !scrubbedAt.Before(now) {
		t.Fatalf("the scrub of the day: %+v, %v", day, err)
	}
	inv, err := statement.Decode(signed[1].signed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inv.Verify("lab"); err != nil {
		t.Fatal(err)
	}
	held, err := inv.Inventory()
	if err != nil || held.Day != "2026-12-07" || len(held.Owners) != 1 || held.Owners[0].Member != seed.MemberKey() || held.Owners[0].Shares != 1 || held.Generation == 0 {
		t.Fatalf("the inventory of the day: %+v, %v", held, err)
	}
	// Its hash is the one over the share the store was given.
	dhash, err := sd.Descriptor.Hash()
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(append(append(append([]byte{}, sd.Descriptor.StorageIndex[:]...), 1), dhash[:]...))
	if !bytes.Equal(held.Owners[0].List, want[:]) {
		t.Errorf("the inventory's hash is not the one over the share held")
	}
	// The same day is not said twice.
	tick()
	if len(signed) != 2 {
		t.Fatalf("the same day gave %d statements", len(signed))
	}
}

// A device signs what each run of a backup set did, once a hub asked for
// such statements: times, counts and sizes, and how the run ended. It
// says neither which set it was nor where its folders are, and a run that
// failed is signed as one.
func TestBackupStatement(t *testing.T) {
	dir := t.TempDir()
	seed, err := identity.NewSeed()
	if err != nil {
		t.Fatal(err)
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "lab", Device: dev.ID(), Roles: []string{identity.RoleClient}, IssuedAt: time.Now(), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 7, 2, 14, 9, 0, time.UTC)
	good := jobs.Ran{Started: at.Add(-13 * time.Minute), At: at, Sets: 2, Oldest: at.Add(-20 * time.Hour),
		Result: &backup.Result{Snapshot: snapshot.Snapshot{ID: "2026-12-07T02:01:09Z", Started: at.Add(-13 * time.Minute), Finished: at, Set: "payroll-of-the-office",
			Folders: []string{"/home/anna/documents"}, Top: "a capability nobody else may have", Files: 5320, Bytes: 42_000_000_000, Uploaded: 310_000_000, Skipped: 3},
			Reasons: map[string]int64{"permission denied": 3}}}

	out := statement.Open(dir, dev.ID())
	if signed, err := backupStatement(out, dev, cert, good); err != nil || signed != nil {
		t.Fatalf("a statement for a hub that did not ask: %v, %d bytes", err, len(signed))
	}
	if _, err := os.Stat(filepath.Join(dir, "statements.json")); err == nil {
		t.Fatal("a file was written on a device no hub asked")
	}
	// A hub that asks for restore tests alone gets no backup's.
	if err := out.Held(map[string]uint64{statement.KindRestoreTest: 4}); err != nil {
		t.Fatal(err)
	}
	if signed, err := backupStatement(out, dev, cert, good); err != nil || signed != nil {
		t.Fatalf("a statement of a kind the hub did not ask for: %v, %d bytes", err, len(signed))
	}
	if err := out.Held(map[string]uint64{statement.KindRestoreTest: 4, statement.KindBackup: 30}); err != nil {
		t.Fatal(err)
	}
	signed, err := backupStatement(out, dev, cert, good)
	if err != nil || signed == nil {
		t.Fatalf("the statement: %v", err)
	}
	read := func(signed []byte) (*statement.Head, *statement.Backup) {
		t.Helper()
		s, err := statement.Decode(signed)
		if err != nil {
			t.Fatal(err)
		}
		h, err := s.Verify("lab")
		if err != nil {
			t.Fatal(err)
		}
		st, err := s.Backup()
		if err != nil {
			t.Fatal(err)
		}
		return h, st
	}
	h, st := read(signed)
	if h.Seq != 31 || !h.At.Equal(at) || h.Device != dev.ID() || h.Member != seed.MemberKey() || !st.Started.Equal(good.Started) || st.Sets != 2 || !st.Oldest.Equal(good.Oldest) ||
		st.Files != 5320 || st.Bytes != 42_000_000_000 || st.Uploaded != 310_000_000 || st.Skipped != 3 || st.Partial || st.Failed || !st.Done() {
		t.Fatalf("the statement says %+v", st)
	}
	for _, private := range []string{"payroll", "office", "anna", "documents", "home", "capability", "permission", "denied", "2026-12-07T02:01:09Z"} {
		if bytes.Contains(signed, []byte(private)) {
			t.Errorf("the statement carries %q", private)
		}
	}
	// A run that published what it had and stopped, and one that failed
	// and published nothing; a device with a set never backed up.
	partial := good
	partial.Partial, partial.At = true, at.Add(time.Hour)
	if h, st := read(mustSign(t, out, dev, cert, partial)); h.Seq != 32 || !st.Partial || st.Failed || st.Done() || st.Files != 5320 {
		t.Errorf("a run that stopped part way: number %d, %+v", h.Seq, st)
	}
	failed := jobs.Ran{Started: at.Add(2 * time.Hour), At: at.Add(2*time.Hour + time.Second), Failed: true, Sets: 2}
	if h, st := read(mustSign(t, out, dev, cert, failed)); h.Seq != 33 || !st.Failed || st.Partial || st.Done() || st.Files != 0 || st.Bytes != 0 || !st.Oldest.IsZero() || st.Sets != 2 {
		t.Errorf("a run that failed: number %d, %+v", h.Seq, st)
	}
	// They wait for the hub in the order they were signed.
	if got := out.Pending(map[string]uint64{statement.KindBackup: 30}, at.Add(3*time.Hour)); len(got) != 3 || !bytes.Equal(got[0], signed) {
		t.Fatalf("%d statements wait for the hub", len(got))
	}
}

func mustSign(t *testing.T, out *statement.Outbox, dev *identity.DeviceKey, cert *identity.SignedCertificate, ran jobs.Ran) []byte {
	t.Helper()
	signed, err := backupStatement(out, dev, cert, ran)
	if err != nil || signed == nil {
		t.Fatalf("the statement: %v", err)
	}
	return signed
}
