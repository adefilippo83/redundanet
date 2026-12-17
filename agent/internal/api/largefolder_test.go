package api

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// A folder with more items in it than a signed record may have is listed
// by the CLI's client, restored from, read back by the restore test and
// walked by the cleanup. The snapshot is written here as a backup writes
// it, since a real folder of that size takes minutes to make on Windows.
func TestALargeFolderIsReadBack(t *testing.T) {
	const items = 1<<16 + 1
	var member, device identity.Key
	member[0], device[0] = 1, 2
	dir := t.TempDir()
	db, err := localdb.Open(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	grid := engine.NewFake(member, device, 2, 4)
	put := func(b []byte, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		rc, err := grid.Put(ctx, bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return rc.String()
	}
	body := strings.Repeat("a photo ", 100)
	photo := put([]byte(body), nil)
	entries := make([]snapshot.Entry, items)
	for i := range entries {
		entries[i] = snapshot.Entry{Name: fmt.Appendf(nil, "IMG_%06d.jpg", i), UTF8: true, Kind: snapshot.KindFile, Size: int64(len(body)), Mode: 0o600, Cap: photo}
	}
	folder := put(snapshot.NewDirectory(entries).Encode())
	root := filepath.Join(t.TempDir(), "photos")
	top := put(snapshot.NewDirectory([]snapshot.Entry{{Name: []byte(root), UTF8: true, Kind: snapshot.KindDir, Mode: 0o700, Cap: folder, Entries: items}}).Encode())
	began := time.Now().Add(-time.Hour)
	snap := snapshot.Snapshot{ID: began.UTC().Format(time.RFC3339), Started: began, Finished: began, Set: "photos", Folders: []string{root}, Top: top, Files: items}
	index := &snapshot.Index{Version: snapshot.IndexVersion, Device: device.String(), Snapshots: []snapshot.Snapshot{snap}}
	if _, err := grid.PutRoot(ctx, engine.Root{WrittenAt: began, IndexCap: put(index.Encode())}); err != nil {
		t.Fatal(err)
	}

	runner, err := jobs.New(jobs.Config{DataDir: dir, Engine: grid, DB: db, Member: member, Device: device})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := Start(ctx, Config{Addr: "127.0.0.1:0", DataDir: dir, Jobs: runner, Snapshot: func() Snapshot { return Snapshot{Device: device.String(), Jobs: ptr(runner.Status())} }})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := os.ReadFile(filepath.Join(dir, tokenFile))
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(srv.Addr(), strings.TrimSpace(string(tok)))

	_, listed, err := c.RestoreBrowse(ctx, device.String(), snap.ID, root)
	if err != nil {
		t.Fatalf("browse: %v", err)
	}
	if listed == nil || len(listed.Entries) != items {
		t.Fatalf("browse listed %+v", listed)
	}
	last := string(entries[items-1].Name)
	target := filepath.Join(t.TempDir(), last) // a file is restored as the target itself
	if err := c.RestoreStart(ctx, RestoreRequest{Device: device.String(), Snapshot: snap.ID, Path: root + "/" + last, Target: target}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for st := runner.Status().Restore; st == nil || st.Running; st = runner.Status().Restore {
		if time.Now().After(deadline) {
			t.Fatal("the restore did not end")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st := runner.Status().Restore; st.Err != "" || st.Report == nil || st.Report.Files != 1 || len(st.Report.Exceptions) != 0 {
		t.Fatalf("restore: %+v, %+v", st, st.Report)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != body {
		t.Fatalf("restored %d bytes, %v", len(b), err)
	}
	if v := runner.Verify(ctx); v == nil || v.Verified == 0 || len(v.Failed) != 0 {
		t.Fatalf("restore test: %+v", v)
	}
	if rep, err := c.BackupCleanup(ctx, false, false); err != nil || rep.Error != "" || rep.Reachable != 4 || rep.Garbage != 0 {
		t.Fatalf("cleanup: %+v %v", rep, err)
	}
}
