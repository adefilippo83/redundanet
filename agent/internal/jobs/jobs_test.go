package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

func TestRunnerRunsVerifiesAndRestores(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	_ = os.WriteFile(filepath.Join(src, "b.txt"), []byte("hello"), 0o644)
	var tests []Tested
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: func() time.Time { return now },
		OnVerification: func(t Tested) { tests = append(tests, t) }})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddSet(backup.Set{Name: "bad", Folders: []string{filepath.Join(src, "missing")}}); err == nil {
		t.Fatal("a missing folder was accepted")
	}
	again, _ := Load(dir)
	if len(again.Sets) != 1 || again.Sets[0].Folders[0] != src || again.Every != 24*time.Hour {
		t.Fatalf("saved file: %+v", again)
	}
	rs := r.RunSet(context.Background(), again.Sets[0], snapshot.DefaultRetention)
	if rs == nil || rs.LastErr != "" || rs.Last.Snapshot.Files != 2 || rs.Running {
		t.Fatalf("run: %+v", rs)
	}
	st := r.Status()
	if len(st.Runs) != 1 || st.Runs[0].Last == nil || st.Sets[0].Name != "docs" {
		t.Fatalf("status: %+v", st)
	}
	at, partial := r.LastBackup()
	if !at.Equal(now) || partial {
		t.Fatalf("last backup %v partial %v", at, partial)
	}
	v := r.Verify(context.Background())
	if v == nil || v.Sampled != 1 || v.Verified != 1 || v.Compared != 1 {
		t.Fatalf("verify: %+v", v)
	}
	// Whoever signs a statement of the test is told of it once: what it
	// found, with the size of what was read back and when the snapshot
	// was made, the one set of the one the device has, and how far the
	// walk is. The file of five bytes is kept in its directory and is not
	// one the walk counts: the one of 5000 is all there is to walk
	// through, and it was read.
	if len(tests) != 1 || tests[0].V != v || v.Sampled != 1 || v.Bytes != 5000 || v.Tested != 1 || !v.SnapshotAt.Equal(now) ||
		tests[0].Sets != 1 || tests[0].SetsTested != 1 || tests[0].Files != 1 || tests[0].Bytes != 5000 {
		t.Fatalf("told of the restore test: %+v, %d bytes read back", tests, v.Bytes)
	}
	if w := tests[0].Walk; w == nil || w.Days != 90 || w.Files != 1 || w.DoneFiles != 1 || w.DoneBytes != 5000 || !w.Since.Equal(now) {
		t.Fatalf("how far the walk is: %+v", w)
	}
	if st := r.Status(); st.Coverage == nil || st.Coverage.DoneFiles != 1 || st.Coverage.Files != 1 || st.VerifyFor != "10m0s" {
		t.Fatalf("the status says of the walk: %+v, a test reads for %s", st.Coverage, st.VerifyFor)
	}
	target := filepath.Join(t.TempDir(), "out")
	if err := r.StartRestore(device, rs.Last.Snapshot.ID, src, target, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if s := r.Status().Restore; s != nil && !s.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	s := r.Status().Restore
	if s == nil || s.Running || s.Err != "" || s.Report == nil || s.Report.Files != 2 {
		t.Fatalf("restore: %+v", s)
	}
	if b, _ := os.ReadFile(filepath.Join(target, "b.txt")); string(b) != "hello" {
		t.Fatal("restored content differs")
	}
	if err := r.RemoveSet("docs"); err != nil || len(r.Status().Sets) != 0 {
		t.Fatalf("remove: %v", err)
	}
}

func TestStreakCountsWeeksInARow(t *testing.T) {
	pass := func(d time.Time) localdb.Verification { return localdb.Verification{At: d, Sampled: 20, Verified: 20} }
	fail := func(d time.Time) localdb.Verification {
		return localdb.Verification{At: d, Sampled: 20, Verified: 19, Failed: []string{"x"}}
	}
	wed := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC) // ISO week 45
	week := func(n int) time.Time { return wed.AddDate(0, 0, -7*n) }
	if got := streak(nil, wed); got != 0 {
		t.Fatalf("no tests: %d", got)
	}
	// Four weeks in a row ending this week.
	if got := streak([]localdb.Verification{pass(week(0)), pass(week(1)), pass(week(2)), pass(week(3))}, wed); got != 4 {
		t.Fatalf("four weeks: %d", got)
	}
	// This week has no test yet: the streak counts from last week.
	if got := streak([]localdb.Verification{pass(week(1)), pass(week(2))}, wed); got != 2 {
		t.Fatalf("this week pending: %d", got)
	}
	// A failed week breaks it; a passing test later in the same week mends it.
	if got := streak([]localdb.Verification{pass(week(0)), fail(week(1)), pass(week(2))}, wed); got != 1 {
		t.Fatalf("a failed week: %d", got)
	}
	if got := streak([]localdb.Verification{pass(week(0)), fail(week(1)), pass(week(1).Add(time.Hour)), pass(week(2))}, wed); got != 3 {
		t.Fatalf("a mended week: %d", got)
	}
	// A gap of a week breaks it.
	if got := streak([]localdb.Verification{pass(week(0)), pass(week(2)), pass(week(3))}, wed); got != 1 {
		t.Fatalf("a gap: %d", got)
	}
	// Two tests in one week count once.
	if got := streak([]localdb.Verification{pass(week(0)), pass(week(0).Add(time.Hour)), pass(week(1))}, wed); got != 2 {
		t.Fatalf("two in a week: %d", got)
	}
}

func TestLoadMovesTheMonthlyDefaultToWeekly(t *testing.T) {
	dir := t.TempDir()
	// A file an earlier version saved with its monthly default.
	old := "sets: []\nevery: 24h0m0s\nverify_every: 720h0m0s\nretention:\n    days: 7\n    daily: 30\n    weekly: 12\n    monthly: 12\n"
	if err := os.WriteFile(filepath.Join(dir, fileName), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := Load(dir)
	if err != nil || f.VerifyEvery != 7*24*time.Hour || f.Version != fileVersion {
		t.Fatalf("old default: %+v %v", f, err)
	}
	if err := f.Save(dir); err != nil {
		t.Fatal(err)
	}
	// Saved as version 2: a monthly test set on purpose now stays.
	f.VerifyEvery = 30 * 24 * time.Hour
	if err := f.Save(dir); err != nil {
		t.Fatal(err)
	}
	if g, err := Load(dir); err != nil || g.VerifyEvery != 30*24*time.Hour {
		t.Fatalf("explicit monthly on version 2: %+v %v", g, err)
	}
	// A missing file has the weekly default.
	if g, err := Load(t.TempDir()); err != nil || g.VerifyEvery != 7*24*time.Hour || g.Version != fileVersion {
		t.Fatalf("defaults: %+v %v", g, err)
	}
}

// The restore test is recorded in the local database: the status lists
// it, the streak counts it, and a new runner on the same database still
// knows the last one.
func TestRestoreTestsAreRecordedAndSurviveARestart(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	clock := func() time.Time { return now }
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status().LastVerify != nil || r.VerifyStreak() != 0 {
		t.Fatal("a fresh runner has a restore test")
	}
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	if rs := r.RunSet(context.Background(), backup.Set{Name: "docs", Folders: []string{src}}, snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("run: %+v", rs)
	}
	// Two weekly tests.
	if v := r.Verify(context.Background()); v == nil || v.Verified != 1 {
		t.Fatalf("verify: %+v", v)
	}
	now = now.AddDate(0, 0, 7)
	if v := r.Verify(context.Background()); v == nil || v.Verified != 1 {
		t.Fatalf("second verify: %+v", v)
	}
	st := r.Status()
	if len(st.Verifications) != 2 || !st.Verifications[0].At.Equal(now) || !st.Verifications[0].Passed() || st.VerifyStreak != 2 || st.VerifyEvery != "168h0m0s" {
		t.Fatalf("status: %+v", st)
	}
	// A new runner on the same database: the last test is still known.
	r2, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	if v := r2.LastVerify(); v == nil || !v.At.Equal(now) || v.Verified != 1 {
		t.Fatalf("after a restart: %+v", v)
	}
	if r2.VerifyStreak() != 2 {
		t.Fatalf("streak after a restart: %d", r2.VerifyStreak())
	}
}

// A folder the service cannot read is refused when the set is added, and
// one that becomes unreadable later shows on the status with what to do.
func TestSetsReportFoldersTheServiceCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("an unreadable folder needs a non-root unix user")
	}
	var member, device identity.Key
	member[0], device[0] = 1, 2
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device})
	if err != nil {
		t.Fatal(err)
	}
	guarded := filepath.Join(t.TempDir(), "guarded")
	_ = os.Mkdir(guarded, 0o000)
	t.Cleanup(func() { _ = os.Chmod(guarded, 0o755) })
	if err := r.AddSet(backup.Set{Name: "g", Folders: []string{guarded}}); err == nil || !strings.Contains(err.Error(), guarded) {
		t.Fatalf("an unreadable folder was accepted: %v", err)
	}
	open := filepath.Join(t.TempDir(), "open")
	_ = os.Mkdir(open, 0o755)
	if err := r.AddSet(backup.Set{Name: "o", Folders: []string{open}}); err != nil {
		t.Fatal(err)
	}
	if st := r.Status(); len(st.Runs) != 1 || len(st.Runs[0].Needs) != 0 {
		t.Fatalf("a readable set needs nothing: %+v", st.Runs)
	}
	_ = os.Chmod(open, 0o000)
	t.Cleanup(func() { _ = os.Chmod(open, 0o755) })
	if st := r.Status(); len(st.Runs[0].Needs) != 1 || !strings.Contains(st.Runs[0].Needs[0], open) {
		t.Fatalf("a folder that became unreadable: %+v", st.Runs)
	}
}

// TestLastRunSurvivesARestart: the last run of a set is kept on disk, so
// a restart, a self-update most often, does not read as a set that never
// ran.
func TestLastRunSurvivesARestart(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	clock := func() time.Time { return now }
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	if rs := r.RunSet(context.Background(), backup.Set{Name: "docs", Folders: []string{src}}, snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("run: %+v", rs)
	}
	r2, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	st := r2.Status()
	if len(st.Runs) != 1 || st.Runs[0].Set != "docs" || !st.Runs[0].LastAt.Equal(now) || st.Runs[0].Last == nil || st.Runs[0].Last.Snapshot.Files != 1 || st.Runs[0].LastErr != "" || st.Runs[0].Running {
		t.Fatalf("after a restart: %+v", st.Runs)
	}
}

// TestLimitsAreSavedAndApplied: the bandwidth caps live in the jobs file,
// reach the limiters on load and on every change, and refuse nonsense.
func TestLimitsAreSavedAndApplied(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	dir := t.TempDir()
	db, err := localdb.Open(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var got [][2]int
	cfg := Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device,
		OnLimits: func(up, down int) { got = append(got, [2]int{up, down}) }}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != [2]int{0, 0} {
		t.Fatalf("limits on load: %v", got)
	}
	if err := r.SetLimits(500, 0); err != nil || len(got) != 2 || got[1] != [2]int{500, 0} {
		t.Fatalf("set: %v %v", err, got)
	}
	if err := r.SetLimits(-1, 0); err == nil {
		t.Fatal("a negative cap was accepted")
	}
	st := r.Status()
	if st.UploadKBps != 500 || st.DownloadKBps != 0 {
		t.Fatalf("status: %d %d", st.UploadKBps, st.DownloadKBps)
	}
	r2, err := New(cfg)
	if err != nil || len(got) != 3 || got[2] != [2]int{500, 0} || r2.Status().UploadKBps != 500 {
		t.Fatalf("after a restart: %v %v", err, got)
	}
}

// TestSettingsPersistAndReconfigure: schedule, retention and a set's
// excludes change through the runner, are checked, saved, and come back
// after a restart.
func TestSettingsPersistAndReconfigure(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	dir := t.TempDir()
	db, err := localdb.Open(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cfg := Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSchedule(30*time.Minute, 48*time.Hour, 48*time.Hour); err == nil {
		t.Fatal("a half-hourly backup was accepted")
	}
	if err := r.SetSchedule(2*time.Hour, 48*time.Hour, 72*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := r.SetRetention(snapshot.Retention{Days: 0}); err == nil {
		t.Fatal("a zero-day retention was accepted")
	}
	if err := r.SetRetention(snapshot.Retention{Days: 3, Daily: 10, Weekly: 4, Monthly: 6}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetExcludes("nope", []string{"*.iso"}); err == nil {
		t.Fatal("excludes of a missing set were accepted")
	}
	if err := r.SetExcludes("docs", []string{"*.iso", "cache/"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.reconf:
	default:
		t.Fatal("the scheduler was not woken")
	}
	r2, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st := r2.Status()
	if st.Every != "2h0m0s" || st.VerifyEvery != "48h0m0s" || st.CleanupEvery != "72h0m0s" || st.Retention != (snapshot.Retention{Days: 3, Daily: 10, Weekly: 4, Monthly: 6}) || len(st.Sets) != 1 || len(st.Sets[0].Excludes) != 2 {
		t.Fatalf("after a restart: %+v", st)
	}
}

// TestBudgetRefusesARunWhenUsedUp: with the servers holding more than the
// member's allocation stands for, a run is refused and says so; below it
// the run goes ahead and the budget shows the use.
func TestBudgetRefusesARunWhenUsedUp(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	dir := t.TempDir()
	db, err := localdb.Open(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fake := engine.NewFake(member, device, 2, 4)
	// 100 GB contributed, 15% reserve, 2-of-4: 42 GB of data allowed.
	man := &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}, ReservePercent: 15},
		Members: []manifest.Member{{Name: "m", Key: member, ContributionGB: 100, Status: manifest.StatusActive}}}
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Manifest: func() *manifest.Manifest { return man }})
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	fake.UsageBytes = 100e9 // share bytes: 50 GB of data, above 42
	rs := r.RunSet(context.Background(), backup.Set{Name: "docs", Folders: []string{src}}, snapshot.DefaultRetention)
	if rs == nil || !strings.Contains(rs.LastErr, "allocation is used up") || fake.Puts != 0 {
		t.Fatalf("over the allocation: %+v, %d puts", rs, fake.Puts)
	}
	if b := r.Status().Budget; b == nil || !b.Exhausted || b.AllowedGB != 42 || b.UsedGB < 49.9 {
		t.Fatalf("budget: %+v", b)
	}
	fake.UsageBytes = 10e9 // 5 GB of data
	rs = r.RunSet(context.Background(), backup.Set{Name: "docs", Folders: []string{src}}, snapshot.DefaultRetention)
	if rs == nil || rs.LastErr != "" || rs.Last == nil {
		t.Fatalf("under the allocation: %+v", rs)
	}
	if b := r.Status().Budget; b == nil || b.Exhausted || b.UsedGB > 5.1 {
		t.Fatalf("budget after: %+v", b)
	}
}

// A conversion that did not complete is tried again within minutes, one
// that did (or had nothing to do) waits hours, and so does a look that
// found a run already going. The first look is minutes after start, so a
// release's restart does not put the conversion off.
func TestWhenTheConversionLooksAgain(t *testing.T) {
	if got := rebalanceAfter(errors.New("snapshot x: no server answered")); got != rebalanceRetry {
		t.Fatalf("after a failed run: %v", got)
	}
	if got := rebalanceAfter(fmt.Errorf("wrapped: %w", ErrRebalancing)); got != rebalanceEvery {
		t.Fatalf("while another run is going: %v", got)
	}
	if got := rebalanceAfter(nil); got != rebalanceEvery {
		t.Fatalf("after a complete run: %v", got)
	}
	if rebalanceFirst > 15*time.Minute || rebalanceRetry > 30*time.Minute || rebalanceRetry >= rebalanceEvery {
		t.Fatalf("first %v, retry %v, every %v", rebalanceFirst, rebalanceRetry, rebalanceEvery)
	}
}

// The restore test and the cleanup are due their interval after the last
// one on record, and a restart, which every release is, does not start
// the count again.
func TestTheWeeklyJobsAreCountedFromTheLastOneAcrossARestart(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	open := func() *Runner {
		r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	if !r.verifyDue() || !r.cleanupDue() {
		t.Fatal("jobs that never ran are not due")
	}
	set := backup.Set{Name: "docs", Folders: []string{src}}
	if err := r.AddSet(set); err != nil {
		t.Fatal(err)
	}
	if rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("run: %+v", rs)
	}
	if v := r.Verify(context.Background()); v == nil || v.Verified != 1 {
		t.Fatalf("verify: %+v", v)
	}
	// A dry run is not a cleanup.
	if _, err := r.RunCleanup(context.Background(), true, false); err != nil {
		t.Fatal(err)
	}
	if !r.cleanupDue() {
		t.Fatal("a dry run put the cleanup off")
	}
	if rep, err := r.RunCleanup(context.Background(), false, false); err != nil || rep == nil {
		t.Fatalf("cleanup: %+v, %v", rep, err)
	}
	if r.verifyDue() || r.cleanupDue() {
		t.Fatal("due again right after running")
	}
	// Six days and a restart later neither is due; a day after that both.
	now = now.AddDate(0, 0, 6)
	r = open()
	if rep := r.Status().LastCleanup; rep == nil || rep.Error != "" {
		t.Fatalf("the last cleanup after a restart: %+v", rep)
	} else if rep.Reachable == 0 || rep.Baseline() != rep.Reachable {
		// What the next cleanup compares its reachable set with.
		t.Fatalf("the size of the reachable set was not kept: %+v", rep)
	}
	if r.verifyDue() || r.cleanupDue() {
		t.Fatal("a restart made the jobs due early")
	}
	now = now.AddDate(0, 0, 1)
	r = open()
	if !r.verifyDue() || !r.cleanupDue() {
		t.Fatal("not due a week after the last one, across restarts")
	}
}

func TestAJobThatDidNotCompleteIsTriedAgainAfterADay(t *testing.T) {
	t0 := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	week := 7 * 24 * time.Hour
	for _, c := range []struct {
		name        string
		done, tried time.Time
		every       time.Duration
		want        time.Time
	}{
		{"never ran", time.Time{}, time.Time{}, week, time.Time{}.Add(week)},
		{"completed", t0, t0, week, t0.Add(week)},
		{"failed since, late in the week", t0, t0.Add(week), week, t0.Add(week + retryAfter)},
		{"failed since, early in the week", t0, t0.Add(time.Hour), week, t0.Add(week)},
		{"never completed, tried", time.Time{}, t0, week, t0.Add(retryAfter)},
		{"an interval shorter than the pause", time.Time{}, t0, 2 * time.Hour, t0.Add(2 * time.Hour)},
	} {
		if got := nextRun(c.done, c.tried, c.every, retryAfter); !got.Equal(c.want) {
			t.Errorf("%s: next run %v, want %v", c.name, got, c.want)
		}
	}
	// A cleanup report with an error counts as an attempt, also after a
	// restart.
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := t0
	clock := func() time.Time { return now }
	dir := t.TempDir()
	db, err := localdb.Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := saveCleanup(dir, &cleanup.Report{At: t0, Error: "too few servers answered"}); err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	now = t0.Add(23 * time.Hour)
	if r.cleanupDue() {
		t.Fatal("a failed cleanup is tried again within the day")
	}
	now = t0.Add(25 * time.Hour)
	if !r.cleanupDue() {
		t.Fatal("a failed cleanup is not tried again after a day")
	}
	// One that ended for want of answers, as a laptop's does when it
	// comes due in its sleep, is tried again after an hour, also after a
	// restart; and after the hour again when that one ends the same way.
	if got, want := nextRun(t0, t0.Add(week), week, retrySoon), t0.Add(week+retrySoon); !got.Equal(want) {
		t.Errorf("failed for want of answers, late in the week: next run %v, want %v", got, want)
	}
	for _, at := range []time.Time{t0, t0.Add(retrySoon + time.Minute)} {
		if err := saveCleanup(dir, &cleanup.Report{At: at, Error: "too few servers answered", Unanswered: true}); err != nil {
			t.Fatal(err)
		}
		r, err = New(Config{DataDir: dir, Engine: engine.NewFake(member, device, 2, 4), DB: db, Member: member, Device: device, Now: clock})
		if err != nil {
			t.Fatal(err)
		}
		now = at.Add(retrySoon - time.Minute)
		if r.cleanupDue() {
			t.Fatal("a cleanup that got no answers is tried again within the hour")
		}
		now = at.Add(retrySoon + time.Minute)
		if !r.cleanupDue() {
			t.Fatal("a cleanup that got no answers is not tried again after an hour")
		}
	}
	// The report keeps the mark through the file.
	if rep := loadCleanup(dir); rep == nil || !rep.Unanswered {
		t.Fatalf("the report read back: %+v", rep)
	}
}

// A device whose records name no file, as after its local database was
// lost, tests a sample of its newest snapshot as the servers hold it, and
// says nothing of a walk.
func TestTheTestWithoutRecordsTakesASample(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	fake := engine.NewFake(member, device, 2, 4)
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	_ = os.WriteFile(filepath.Join(src, "b.bin"), make([]byte, 7000), 0o644)
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	set, _ := Load(dir)
	if rs := r.RunSet(context.Background(), set.Sets[0], snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("run: %+v", rs)
	}
	db.Close()

	// The same device with a local database that is new: the snapshot is
	// on the servers, and nothing here says which files it has.
	fresh, err := localdb.Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	var tests []Tested
	again, err := New(Config{DataDir: dir, Engine: fake, DB: fresh, Member: member, Device: device, Now: func() time.Time { return now },
		OnVerification: func(t Tested) { tests = append(tests, t) }})
	if err != nil {
		t.Fatal(err)
	}
	v := again.Verify(context.Background())
	if v == nil || v.Sampled != 2 || v.Verified != 2 || v.Compared != 2 || v.Bytes != 12000 || v.Tested != 1 {
		t.Fatalf("the sample: %+v", v)
	}
	if len(tests) != 1 || tests[0].Walk != nil || tests[0].Files != 2 || tests[0].Bytes != 12000 || tests[0].Sets != 1 || tests[0].SetsTested != 1 {
		t.Fatalf("told of the sample: %+v", tests)
	}
}

// rootless is an engine that can be told to fail when a run publishes its
// record, as servers that do not take it would make it.
type rootless struct {
	*engine.Fake
	fail bool
}

func (e *rootless) PutRoot(ctx context.Context, root engine.Root) (uint64, error) {
	if e.fail {
		return 7, errors.New("no server took the record")
	}
	return e.Fake.PutRoot(ctx, root)
}

// Whoever signs a statement of a backup run is told of each one, however
// it ended: when it began and ended, what its snapshot holds, and since
// when every set of the device has a backup that ended well.
func TestEachRunOfASetIsTold(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	// The clock stands still unless a step makes each reading a tick later.
	var tick time.Duration
	clock := func() time.Time { now = now.Add(tick); return now }
	fake := engine.NewFake(member, device, 2, 4)
	eng := &rootless{Fake: fake}
	dir := t.TempDir()
	db, err := localdb.Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	man := &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}, ReservePercent: 15},
		Members: []manifest.Member{{Name: "m", Key: member, ContributionGB: 100, Status: manifest.StatusActive}}}
	var told []Ran
	open := func() *Runner {
		t.Helper()
		r, err := New(Config{DataDir: dir, Engine: eng, DB: db, Member: member, Device: device, Now: clock, Manifest: func() *manifest.Manifest { return man },
			OnBackup: func(ran Ran) { told = append(told, ran) }})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	sets := map[string]backup.Set{}
	for _, name := range []string{"docs", "photos"} {
		files := map[string]int{"docs": 2, "photos": 3}[name]
		src := filepath.Join(t.TempDir(), name)
		_ = os.MkdirAll(src, 0o755)
		for i := 0; i < files; i++ {
			_ = os.WriteFile(filepath.Join(src, fmt.Sprint("f", i, ".bin")), bytes.Repeat([]byte{byte(i + 1)}, 5000+i), 0o644)
		}
		sets[name] = backup.Set{Name: name, Folders: []string{src}}
		if err := r.AddSet(sets[name]); err != nil {
			t.Fatal(err)
		}
	}
	run := func(r *Runner, ctx context.Context, name string) Ran {
		t.Helper()
		before := len(told)
		if rs := r.RunSet(ctx, sets[name], snapshot.DefaultRetention); rs == nil {
			t.Fatalf("the run of %s did not start", name)
		}
		if len(told) != before+1 {
			t.Fatalf("a run of %s was told %d times", name, len(told)-before)
		}
		return told[len(told)-1]
	}
	first := now
	// The first set: it ended well, and the other has no backup yet.
	ran := run(r, context.Background(), "docs")
	if ran.Failed || ran.Partial || ran.Result == nil || ran.Result.Snapshot.Files != 2 || ran.Result.Snapshot.Bytes != 10001 || ran.Result.Snapshot.Uploaded == 0 ||
		!ran.Started.Equal(first) || !ran.At.Equal(first) || ran.Sets != 2 || !ran.Oldest.IsZero() {
		t.Fatalf("the first run: %+v", ran)
	}
	// The second, an hour later: every set is backed up since the first.
	now = now.Add(time.Hour)
	second := now
	if ran = run(r, context.Background(), "photos"); ran.Failed || ran.Partial || ran.Result.Snapshot.Files != 3 || !ran.Started.Equal(second) || ran.Sets != 2 || !ran.Oldest.Equal(first) {
		t.Fatalf("the second set's run: %+v", ran)
	}
	// A run that is refused, the allocation being used up: it failed, it
	// published nothing, and the sets are as fresh as they were.
	now = now.Add(time.Hour)
	fake.UsageBytes = 100e9
	if ran = run(r, context.Background(), "docs"); !ran.Failed || ran.Partial || ran.Result != nil || !ran.Started.Equal(now) || !ran.Oldest.Equal(first) {
		t.Fatalf("a run that was refused: %+v", ran)
	}
	fake.UsageBytes = 0
	// A run that is stopped before it ends: what it publishes is partial,
	// and it is not the set's good run.
	now = now.Add(time.Hour)
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	ran = run(r, stopped, "docs")
	if ran.Failed == ran.Partial || !ran.Oldest.Equal(first) {
		t.Fatalf("a run that was stopped is neither failed nor partial, or counts as a good one: %+v", ran)
	}
	if ran.Partial && ran.Result == nil || ran.Failed && ran.Result != nil {
		t.Fatalf("a run that was stopped: %+v", ran)
	}
	// A run whose record the servers did not take ended in an error: the
	// runner keeps what it has of it, and the statement says nothing of a
	// snapshot. It is not the set's good run.
	now = now.Add(time.Hour)
	eng.fail = true
	if ran = run(r, context.Background(), "docs"); !ran.Failed || ran.Partial || ran.Result != nil || !ran.Oldest.Equal(first) {
		t.Fatalf("a run whose record was not taken: %+v", ran)
	}
	eng.fail = false
	seen := false
	for _, rs := range r.Status().Runs {
		if rs.Set != "docs" {
			continue
		}
		if seen = true; rs.Last == nil || rs.LastErr == "" || !rs.DoneAt.Equal(first) || !rs.LastAt.Equal(now) {
			t.Fatalf("the status after it: %+v", rs)
		}
	}
	if !seen {
		t.Fatal("the status has no run of the set")
	}
	// After a restart the runner still knows each set's last good run,
	// which for the first set is not its last run.
	r = open()
	for _, rs := range r.Status().Runs {
		if want := map[string]time.Time{"docs": first, "photos": second}[rs.Set]; !rs.DoneAt.Equal(want) {
			t.Fatalf("after a restart the last good run of %s is said to be %s, and it is %s", rs.Set, rs.DoneAt, want)
		}
	}
	now = now.Add(time.Hour)
	third := now
	if ran = run(r, context.Background(), "docs"); ran.Failed || ran.Partial || !ran.Oldest.Equal(second) {
		t.Fatalf("after a restart, a good run of the first set: %+v", ran)
	}
	now = now.Add(time.Hour)
	if ran = run(r, context.Background(), "photos"); !ran.Oldest.Equal(third) {
		t.Fatalf("then one of the second: %+v", ran)
	}
	if st := r.Status(); len(st.Runs) != 2 {
		t.Fatalf("the status: %+v", st.Runs)
	} else {
		for _, rs := range st.Runs {
			if want := map[string]time.Time{"docs": third, "photos": now}[rs.Set]; !rs.DoneAt.Equal(want) {
				t.Errorf("the last good run of %s is said to be %s, and it is %s", rs.Set, rs.DoneAt, want)
			}
		}
	}
	// A set taken away is no longer one of the device's.
	if err := r.RemoveSet("photos"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if ran = run(r, context.Background(), "docs"); ran.Sets != 1 || !ran.Oldest.Equal(now) {
		t.Fatalf("with one set left: %+v", ran)
	}
	// A run is known by the moment its snapshot is known by, which is
	// not the moment the runner took it up, and it ends after it began.
	before := now
	tick = time.Second
	ran = run(r, context.Background(), "docs")
	tick = 0
	if ran.Result == nil || !ran.Started.Equal(ran.Result.Snapshot.Started) || !ran.Started.After(before.Add(time.Second)) || !ran.At.After(ran.Started) || !ran.Oldest.Equal(ran.At) {
		t.Fatalf("a run on a clock that moves, from %s: %+v", before, ran)
	}

	// A file of last runs from before the runner noted the last good one:
	// a last run that ended well is it, one that did not is not.
	old := t.TempDir()
	saved := `[{"set":"good","last_at":"2026-12-01T03:00:00Z","last":{"snapshot":{"id":"x","files":4},"root_version":1}},
		{"set":"partial","last_at":"2026-12-02T03:00:00Z","last":{"snapshot":{"id":"y","files":4,"partial":true},"root_version":1}},
		{"set":"failed","last_at":"2026-12-03T03:00:00Z","last_error":"no server answered"}]`
	if err := os.WriteFile(filepath.Join(old, runsFile), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	runs := loadRuns(old)
	if len(runs) != 3 || !runs["good"].DoneAt.Equal(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)) || !runs["partial"].DoneAt.IsZero() || !runs["failed"].DoneAt.IsZero() {
		t.Fatalf("a file from before: %+v %+v %+v", runs["good"], runs["partial"], runs["failed"])
	}
}

// A device's clock can be set back, between runs or in the middle of one.
// What is told of a run then has no time after the run's own end, so that
// a statement of it can be signed.
func TestARunOnAClockThatWentBack(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var tick time.Duration
	clock := func() time.Time { now = now.Add(tick); return now }
	eng := &rootless{Fake: engine.NewFake(member, device, 2, 4)}
	dir := t.TempDir()
	db, err := localdb.Open(dir, clock)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var told []Ran
	r, err := New(Config{DataDir: dir, Engine: eng, DB: db, Member: member, Device: device, Now: clock, OnBackup: func(ran Ran) { told = append(told, ran) }})
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "docs")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644)
	set := backup.Set{Name: "docs", Folders: []string{src}}
	if err := r.AddSet(set); err != nil {
		t.Fatal(err)
	}
	if rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention); rs == nil || rs.LastErr != "" || len(told) != 1 || !told[0].Oldest.Equal(now) {
		t.Fatalf("the first run: %+v, told %+v", rs, told)
	}
	// Set back an hour, and the next run ends in an error: the set's good
	// run is an hour ahead of the clock, and is told as now.
	now = now.Add(-time.Hour)
	eng.fail = true
	if rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention); rs == nil || len(told) != 2 {
		t.Fatalf("the second run: %+v", rs)
	}
	if ran := told[1]; !ran.Failed || !ran.Oldest.Equal(now) || !ran.At.Equal(now) || ran.Started.After(ran.At) {
		t.Fatalf("a run after the clock was set back: %+v at %s", ran, now)
	}
	eng.fail = false
	// Going back while a run is under way: it began no later than it ended.
	tick = -time.Second
	rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention)
	tick = 0
	if rs == nil || rs.LastErr != "" || len(told) != 3 {
		t.Fatalf("the third run: %+v", rs)
	}
	if ran := told[2]; ran.Failed || ran.Result == nil || !ran.Result.Snapshot.Started.After(ran.At) || !ran.Started.Equal(ran.At) || ran.Oldest.After(ran.At) {
		t.Fatalf("a run on a clock going back: %+v", ran)
	}
}

// unread is an engine that can be told not to give objects of one size
// back, as servers that lost a file's shares would.
type unread struct {
	*engine.Fake
	size uint64
}

func (e *unread) Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *engine.Range) error {
	if e.size != 0 && rc.Size == e.size {
		return errors.New("too few servers hold it")
	}
	return e.Fake.Get(ctx, rc, w, rng)
}

// A walk begins when the test that begins it does. Whoever signs a
// statement of a test is told a beginning of the walk that is never after
// the test's own: the same moment for the test that begins the walk,
// though it reads its files seconds later, and the test's own moment when
// the device's records would say a later one, because the test read
// nothing back or because the clock was set back since.
func TestAWalkBeginsWithItsTest(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	// Every reading of the clock is in a later second than the one
	// before, so a test never ends in the second it began in.
	now := time.Date(2026, 12, 7, 15, 54, 35, 0, time.UTC)
	clock := func() time.Time { now = now.Add(1500 * time.Millisecond); return now }
	second := func(at time.Time) time.Time { return at.UTC().Truncate(time.Second) }
	device1 := func(files map[string]int) (*Runner, *unread, string, *[]Tested, func()) {
		t.Helper()
		eng := &unread{Fake: engine.NewFake(member, device, 2, 4)}
		dir := t.TempDir()
		db, err := localdb.Open(dir, clock)
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "docs")
		if err := os.MkdirAll(src, 0o755); err != nil {
			db.Close()
			t.Fatal(err)
		}
		for name, size := range files {
			if err := os.WriteFile(filepath.Join(src, name), make([]byte, size), 0o644); err != nil {
				db.Close()
				t.Fatal(err)
			}
		}
		tests := &[]Tested{}
		r, err := New(Config{DataDir: dir, Engine: eng, DB: db, Member: member, Device: device, Now: clock, OnVerification: func(x Tested) { *tests = append(*tests, x) }})
		if err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if rs := r.RunSet(context.Background(), r.Status().Sets[0], snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
			db.Close()
			t.Fatalf("the backup: %+v", rs)
		}
		return r, eng, src, tests, func() { db.Close() }
	}

	// A test that reads both files back: the walk began when it did, and
	// the clock has gone on to a later second by the time it is told.
	r, eng, src, tests, done := device1(map[string]int{"a.bin": 5000, "c.bin": 9000})
	defer done()
	v := r.Verify(context.Background())
	if v == nil || v.Verified != 2 || len(*tests) != 1 || (*tests)[0].Walk == nil {
		t.Fatalf("a test of two files: %+v, told %+v", v, *tests)
	}
	if w := (*tests)[0].Walk; !w.Since.Equal(second(v.At)) || w.DoneFiles != 2 || !second(now).After(second(v.At)) {
		t.Errorf("the test began at %s and its walk at %s, with %d files read back by %s", v.At, w.Since, w.DoneFiles, now)
	}
	first := (*tests)[0].Walk.Since

	// A new file that does not come back, on a clock set back a day: the
	// records have the two files read at a moment that is now ahead, and
	// the walk the statement tells of did not begin after its test.
	if err := os.WriteFile(filepath.Join(src, "d.bin"), make([]byte, 7000), 0o644); err != nil {
		t.Fatal(err)
	}
	if rs := r.RunSet(context.Background(), r.Status().Sets[0], snapshot.DefaultRetention); rs == nil || rs.LastErr != "" {
		t.Fatalf("the second backup: %+v", rs)
	}
	eng.size = 7000
	now = now.Add(-24 * time.Hour)
	v = r.Verify(context.Background())
	if v == nil || v.Sampled != 1 || v.Verified != 0 || len(v.Failed) != 1 || len(*tests) != 2 || (*tests)[1].Walk == nil {
		t.Fatalf("a test of a file that does not come back: %+v, told %d", v, len(*tests))
	}
	if w := (*tests)[1].Walk; !w.Since.Equal(second(v.At)) || !first.After(second(v.At)) {
		t.Errorf("on a clock set back the test began at %s and its walk at %s; the files were read at %s", v.At, w.Since, first)
	}

	// A device with more files than one test reads: the second test goes
	// on with the walk the first began, and tells the same beginning.
	many := map[string]int{}
	for i := 0; i < 60; i++ {
		many[fmt.Sprintf("f%02d.bin", i)] = 3000
	}
	r3, _, _, tests3, done3 := device1(many)
	defer done3()
	one := r3.Verify(context.Background())
	two := r3.Verify(context.Background())
	if one == nil || two == nil || one.Verified != 20 || two.Verified != 20 || len(*tests3) != 2 || (*tests3)[0].Walk == nil || (*tests3)[1].Walk == nil {
		t.Fatalf("two tests of sixty files: %+v, %+v, told %d", one, two, len(*tests3))
	}
	if a, b := (*tests3)[0].Walk, (*tests3)[1].Walk; !a.Since.Equal(second(one.At)) || !b.Since.Equal(a.Since) || a.DoneFiles != 20 || b.DoneFiles != 40 || !second(two.At).After(a.Since) {
		t.Errorf("the walk began at %s by its first test, which began at %s, and at %s by its second: %d and %d files read back", a.Since, one.At, b.Since, a.DoneFiles, b.DoneFiles)
	}

	// A device whose first test reads nothing back: the walk begins with
	// that test, not when the count was made after it.
	r2, eng2, _, tests2, done2 := device1(map[string]int{"a.bin": 5000})
	defer done2()
	eng2.size = 5000
	v = r2.Verify(context.Background())
	if v == nil || v.Sampled != 1 || v.Verified != 0 || len(*tests2) != 1 || (*tests2)[0].Walk == nil {
		t.Fatalf("a first test that reads nothing back: %+v, told %d", v, len(*tests2))
	}
	if w := (*tests2)[0].Walk; !w.Since.Equal(second(v.At)) || w.DoneFiles != 0 || !second(now).After(second(v.At)) {
		t.Errorf("the test began at %s and its walk at %s, with %d files read back by %s", v.At, w.Since, w.DoneFiles, now)
	}
}
