package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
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
	snap := &snapshot.Snapshot{ID: "2026-12-06T09:10:28Z", Started: time.Date(2026, 12, 6, 9, 10, 28, 0, time.UTC), Set: "payroll-documents",
		Folders: []string{"/home/anna/documents"}, Files: 1300, Bytes: 8702264}

	out := statement.Open(dir, dev.ID())
	if signed, err := restoreTestStatement(out, dev, cert, v, snap, 2, 1); err != nil || signed != nil {
		t.Fatalf("a statement for a hub that did not ask: %v, %d bytes", err, len(signed))
	}
	if _, err := os.Stat(filepath.Join(dir, "statements.json")); err == nil {
		t.Fatal("a file was written on a device no hub asked")
	}
	if err := out.Held(map[string]uint64{statement.KindRestoreTest: 4}); err != nil {
		t.Fatal(err)
	}
	signed, err := restoreTestStatement(out, dev, cert, v, snap, 2, 1)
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
		!st.SnapshotAt.Equal(snap.Started) || st.Sets != 2 || st.SetsTested != 1 || st.Files != 1300 || st.Bytes != 8702264 ||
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
	next, err := restoreTestStatement(out, dev, cert, v, snap, 2, 1)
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
	after, err := restoreTestStatement(out, dev, cert, v, snap, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := statement.Decode(after); s == nil {
		t.Fatal("the third statement does not read")
	} else if h, err := s.Verify("lab"); err != nil || h.Seq != 21 {
		t.Fatalf("the statement after the hub said it holds number 20: %v, number %d", err, h.Seq)
	}
	// A hub that asks for a kind this program cannot sign is sent nothing.
	if got := send(map[string]uint64{"something-later": 0}); len(got) != 0 {
		t.Fatalf("%d statements for a hub that asked for another kind", len(got))
	}
}
