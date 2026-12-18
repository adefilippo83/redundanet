package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// The restore test has a pass through the buckets of the S3 interface, on
// a quarter of its time, and counts what that read with what it read of
// the backup sets. A device with buckets and no backup is tested by that
// pass alone, and one without a bucket is not asked.
func TestTheRestoreTestReadsTheBuckets(t *testing.T) {
	ctx := context.Background()
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hd := head.New(head.Config{Engine: fake, Member: member, Device: device})
	var asked []time.Duration
	read, ok, failed := 3, 2, []string{"bkt/key: 4 bytes came back of 5"}
	var tests []Tested
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock, Head: hd,
		OnVerification: func(t Tested) { tests = append(tests, t) },
		Buckets: func(_ context.Context, lasting time.Duration) (int, int, int64, []string) {
			asked = append(asked, lasting)
			return read, ok, 100, failed
		}})
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	set, _ := Load(dir)
	if rs := r.RunSet(ctx, set.Sets[0], snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("run: %+v", rs)
	}
	// A backup and no bucket: the pass is not asked for.
	v := r.Verify(ctx)
	if v == nil || v.Sampled != 1 || v.Verified != 1 || len(v.Failed) != 0 || len(asked) != 0 {
		t.Fatalf("a test without a bucket: %+v, the buckets asked %d times", v, len(asked))
	}
	// What the interface keeps for itself, and the mark of a deleted
	// bucket, are no bucket either.
	bucket := func(set string, folders []string) {
		t.Helper()
		if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
			at := now.Add(time.Duration(len(x.Snapshots)) * time.Second)
			x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: at.Format(time.RFC3339), Set: set, Started: at, Finished: at, Folders: folders})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	bucket("s3:.uploads", []string{".uploads"})
	bucket("s3:gone", nil)
	now = now.Add(time.Hour) // a test is kept under its moment
	if v = r.Verify(ctx); v == nil || v.Sampled != 1 || len(asked) != 0 {
		t.Fatalf("a test with no bucket of a person: %+v, the buckets asked %d times", v, len(asked))
	}
	// A bucket: its pass has a quarter of the test's time, and what it
	// read is counted with the rest.
	bucket("s3:bkt", []string{"bkt"})
	now = now.Add(time.Hour)
	v = r.Verify(ctx)
	if len(asked) != 1 || asked[0] != defaultVerifyFor/4 {
		t.Fatalf("the buckets' pass was given %v", asked)
	}
	if v == nil || v.Sampled != 4 || v.Verified != 3 || v.Bytes != 5100 || len(v.Failed) != 1 || !strings.HasPrefix(v.Failed[0], "bkt/key") {
		t.Fatalf("a test with a bucket: %+v", v)
	}
	if len(tests) != 3 || tests[2].V.Sampled != 4 {
		t.Fatalf("what was told of the tests: %d", len(tests))
	}
	if vs, err := db.Verifications(5); err != nil || len(vs) != 3 || vs[0].Sampled != 4 || len(vs[0].Failed) != 1 {
		t.Fatalf("the tests kept: %+v %v", vs, err)
	}

	// A device with buckets and no backup: the pass is its test.
	var m2, d2 identity.Key
	m2[0], d2[0] = 3, 4
	fake2 := engine.NewFake(m2, d2, 2, 4)
	db2, err := localdb.Open(t.TempDir(), clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	hd2 := head.New(head.Config{Engine: fake2, Member: m2, Device: d2})
	asked, failed = nil, nil
	r2, err := New(Config{DataDir: t.TempDir(), Engine: fake2, DB: db2, Member: m2, Device: d2, Now: clock, Head: hd2,
		Buckets: func(_ context.Context, lasting time.Duration) (int, int, int64, []string) {
			asked = append(asked, lasting)
			return read, ok, 100, failed
		}})
	if err != nil {
		t.Fatal(err)
	}
	hd = hd2
	bucket("s3:bkt", []string{"bkt"})
	read, ok = 0, 0
	if v := r2.Verify(ctx); v != nil || len(asked) != 1 {
		t.Fatalf("buckets with no object in them made a test: %+v, asked %d times", v, len(asked))
	}
	read, ok = 7, 7
	if v := r2.Verify(ctx); v == nil || v.Sampled != 7 || v.Verified != 7 || v.Bytes != 100 || len(v.Failed) != 0 {
		t.Fatalf("the test of a device that has only buckets: %+v", v)
	}
	if vs, err := db2.Verifications(5); err != nil || len(vs) != 1 {
		t.Fatalf("the tests kept on it: %+v %v", vs, err)
	}
}

// The interface asks the jobs whether the allocation has room, and
// whether the last cleanup waits for --force.
func TestWhatTheInterfaceAsksTheJobs(t *testing.T) {
	ctx := context.Background()
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := engine.NewFake(member, device, 2, 4)
	// 100 GB contributed, 15% reserve, 2-of-4: 42 GB of data allowed.
	man := &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}, ReservePercent: 15},
		Members: []manifest.Member{{Name: "m", Key: member, ContributionGB: 100, Status: manifest.StatusActive}}}
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: func() time.Time { return now },
		Manifest: func() *manifest.Manifest { return man }})
	if err != nil {
		t.Fatal(err)
	}
	fake.UsageBytes = 10e9
	if err := r.Allowed(ctx); err != nil {
		t.Fatalf("under the allocation: %v", err)
	}
	// The measure is kept for five minutes, then taken again.
	fake.UsageBytes = 100e9
	now = now.Add(4 * time.Minute)
	if err := r.Allowed(ctx); err != nil {
		t.Fatalf("within five minutes of the measure: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if err := r.Allowed(ctx); !errors.Is(err, ErrBudget) {
		t.Fatalf("over the allocation: %v", err)
	}
	fake.UsageBytes = 10e9
	now = now.Add(6 * time.Minute)
	if err := r.Allowed(ctx); err != nil {
		t.Fatalf("under the allocation again: %v", err)
	}
	// A runner without a manifest never refuses.
	free, err := New(Config{DataDir: t.TempDir(), Engine: fake, DB: db, Member: member, Device: device})
	if err != nil {
		t.Fatal(err)
	}
	fake.UsageBytes = 100e9
	if err := free.Allowed(ctx); err != nil {
		t.Fatalf("without a manifest: %v", err)
	}

	if r.CleanupWaits() {
		t.Fatal("a cleanup waits on a device that never ran one")
	}
	r.mu.Lock()
	r.lastCleanup = &cleanup.Report{Error: "roots: no quorum"}
	r.mu.Unlock()
	if r.CleanupWaits() {
		t.Fatal("a cleanup that failed for another reason waits for --force")
	}
	r.mu.Lock()
	r.lastCleanup = &cleanup.Report{Error: cleanup.ErrTooMuch.Error() + ": 812 of 1000 objects"}
	r.mu.Unlock()
	if !r.CleanupWaits() {
		t.Fatal("a cleanup that refused to delete so much does not wait for --force")
	}
}
