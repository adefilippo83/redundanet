package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/report"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

// `report verify` reads a file and nothing else: the keys to trust come
// from the command line, as a key or as a descriptor, and the command
// ends with an error for a report that does not check.
func TestReportVerify(t *testing.T) {
	op, err := manifest.NewOperatorKey()
	if err != nil {
		t.Fatal(err)
	}
	stranger, _ := manifest.NewOperatorKey()
	hub, _ := identity.NewDeviceKey()
	dev, _ := identity.NewDeviceKey()
	var seed identity.Seed
	seed[0] = 9
	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	text := fmt.Sprintf("schema: 3\nrevision: 4\nnetwork:\n  name: acme\n  encoding: {k: 1, n: 2}\n  signature_max_age_days: 30\noperators:\n  - name: op\n    key: %s\n"+
		"hubs:\n  - name: hub-acme\n    relay: hub.example.org:4433\n    key: %s\nmembers:\n  - name: accounts\n    key: %s\n    contribution_gb: 100\n    joined: 2026-01-01\n    status: active\n"+
		"storage:\n  - member: accounts\n    device: %s\n    name: nas-accounts\n", op.Public(), hub.ID(), seed.MemberKey(), dev.ID())
	sig, err := manifest.Sign(op, []byte(text), from)
	if err != nil {
		t.Fatal(err)
	}
	sigFile, _ := sig.Encode()
	cert, err := identity.Issue(seed, identity.Certificate{Network: "acme", Device: dev.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: from, Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	st, err := statement.SignRestoreTest(dev, cert, statement.RestoreTest{Head: statement.Head{Seq: 1, At: from.Add(50 * time.Hour)}, SnapshotAt: from.Add(49 * time.Hour),
		Sets: 1, SetsTested: 1, Files: 40, Bytes: 4_000_000, Sampled: 20, Read: 20, ReadBytes: 2_000_000, Compared: 20})
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := st.Encode()
	sum, msum := sha256.Sum256(sent), sha256.Sum256([]byte(text))
	body, signature, err := report.Seal(hub, report.Record{Network: "acme", From: from, To: to, Made: to.Add(time.Minute),
		Revisions:  []report.Revision{{Revision: 4, SHA256: msum[:]}},
		Statements: []report.Statement{{Kind: statement.KindRestoreTest, Device: dev.ID(), Seq: 1, SHA256: sum[:], Received: from.Add(51 * time.Hour)}},
		Devices:    []report.Device{{Device: dev.ID(), Member: seed.MemberKey(), Roles: []string{"client", "storage"}, Days: 31, Version: "3.0.51"}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := (&report.File{Record: body, Signature: signature, Revisions: map[uint64]report.Published{4: {Manifest: []byte(text), Signature: sigFile}},
		Statements: map[string][]byte{report.StatementName(statement.KindRestoreTest, dev.ID(), 1): sent}}).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "acme-2026-12.rnreport")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	descriptor, err := (&membership.Descriptor{Network: "acme", Repository: "https://hub.example.org/n/acme", Hubs: []membership.HubHint{{Key: hub.ID(), Relay: "hub.example.org:4433"}},
		Operators: []identity.Key{op.Public()}}).Encode()
	if err != nil {
		t.Fatal(err)
	}

	// With the operator's key, before the file or after it, and with the
	// network's descriptor.
	for name, args := range map[string][]string{
		"the key after the file":  {path, "--trust", op.Public().String()},
		"the key before the file": {"--trust", op.Public().String(), path},
		"the descriptor":          {path, "--trust", descriptor},
		"two keys":                {path, "--trust", stranger.Public().String(), "--trust", op.Public().String()},
	} {
		var out bytes.Buffer
		if err := reportVerify(args, &out); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out.String())
		}
		text := out.String()
		for _, want := range []string{"Evidence report of the network acme for December 2026 (UTC)", "signed by the hub hub-acme (" + hub.ID().Short() + ")",
			"accounts  " + dev.ID().Short() + "  1      1 ", "20 of 20, 2.0 MB", "nas-accounts", "\nok\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the output lacks %q:\n%s", name, want, text)
			}
		}
		if strings.Contains(text, "built for") {
			t.Errorf("%s: it says it used the built-in operators", name)
		}
	}

	// A report of one member, which says whose it is before anything else.
	own, ownSignature, err := report.Seal(hub, report.Record{Network: "acme", Member: seed.MemberKey(), From: from, To: to, Made: to.Add(time.Minute),
		Revisions:  []report.Revision{{Revision: 4, SHA256: msum[:]}},
		Statements: []report.Statement{{Kind: statement.KindRestoreTest, Device: dev.ID(), Seq: 1, SHA256: sum[:], Received: from.Add(51 * time.Hour)}},
		Devices:    []report.Device{{Device: dev.ID(), Member: seed.MemberKey(), Roles: []string{"client", "storage"}, Days: 31, Version: "3.0.87"}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err = (&report.File{Record: own, Signature: ownSignature, Revisions: map[uint64]report.Published{4: {Manifest: []byte(text), Signature: sigFile}},
		Statements: map[string][]byte{report.StatementName(statement.KindRestoreTest, dev.ID(), 1): sent}}).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	ownPath := filepath.Join(t.TempDir(), "acme-accounts-2026-12.rnreport")
	if err := os.WriteFile(ownPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	var one bytes.Buffer
	if err := reportVerify([]string{ownPath, "--trust", op.Public().String()}, &one); err != nil {
		t.Fatalf("a member's report: %v\n%s", err, one.String())
	}
	for _, want := range []string{"Evidence report of the member accounts (" + seed.MemberKey().Short() + ") of the network acme for December 2026 (UTC)\n",
		"one member's report", "SCRUBS, INVENTORIES AND RETENTION  not in a member's report", "20 of 20, 2.0 MB", "\nok\n"} {
		if !strings.Contains(one.String(), want) {
			t.Errorf("a member's report: the output lacks %q:\n%s", want, one.String())
		}
	}

	// What does not check ends with an error, after saying why.
	var out bytes.Buffer
	if err := reportVerify([]string{path, "--trust", stranger.Public().String()}, &out); !errors.Is(err, errReportDoesNotCheck) ||
		!strings.Contains(out.String(), "THIS REPORT DOES NOT CHECK") || !strings.Contains(out.String(), "is not signed by an operator you trust") || strings.Contains(out.String(), "\nok\n") {
		t.Errorf("with a key that signed nothing: %v\n%s", err, out.String())
	}
	// No key at all: this program was not built for the network "acme",
	// so it has no operators to fall back on, and says what to give.
	out.Reset()
	if err := reportVerify([]string{path}, &out); err == nil || !strings.Contains(err.Error(), "--trust") || out.Len() != 0 {
		t.Errorf("without a key to trust: %v\n%s", err, out.String())
	}
	for name, args := range map[string][]string{
		"no file":                     {"--trust", op.Public().String()},
		"two files":                   {path, path, "--trust", op.Public().String()},
		"a file that is not there":    {filepath.Join(t.TempDir(), "none.rnreport"), "--trust", op.Public().String()},
		"what is no key":              {path, "--trust", "the operator, trust me"},
		"a flag the command has not":  {path, "--force"},
		"a file that is not a report": {filepath.Join(filepath.Dir(path), "notes.txt"), "--trust", op.Public().String()},
	} {
		if name == "a file that is not a report" {
			if err := os.WriteFile(args[0], []byte("not a report"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out.Reset()
		if err := reportVerify(args, &out); err == nil || strings.Contains(out.String(), "\nok\n") {
			t.Errorf("%s: %v\n%s", name, err, out.String())
		}
	}
	if err := runReport(nil); err == nil || !strings.Contains(err.Error(), "usage: report verify") {
		t.Errorf("`report` alone: %v", err)
	}
	if err := runReport([]string{"make"}); err == nil {
		t.Error("`report make` is taken")
	}
	if t.Failed() {
		return
	}
	out.Reset()
	_ = reportVerify([]string{path, "--trust", op.Public().String()}, &out)
	t.Logf("a report as `report verify` prints it:\n%s", out.String())
}
