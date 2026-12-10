package jobs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// handingOver is an engine whose servers go away at the first read or
// root reading after arm: as a self-update's handover takes the process's
// endpoint away while a job runs. onGo is called at that moment, as the
// agent tells the runner before it closes the endpoint.
type handingOver struct {
	*engine.Fake
	mu    sync.Mutex
	armed bool
	gone  bool
	reads bool // armed for the reads only: the roots were read before
	after int  // reads that still go through before the servers go
	onGo  func()
}

var errGone = errors.New("the endpoint is handing over")

func (e *handingOver) arm() {
	e.mu.Lock()
	e.armed, e.gone, e.reads = true, false, false
	e.mu.Unlock()
}

// armReads makes the servers go after the device's index and its first
// directory have read: among the directories and files of the test.
func (e *handingOver) armReads() {
	e.mu.Lock()
	e.armed, e.gone, e.reads, e.after = true, false, true, 2
	e.mu.Unlock()
}
func (e *handingOver) back() {
	e.mu.Lock()
	e.armed, e.gone = false, false
	e.mu.Unlock()
}

func (e *handingOver) away() bool {
	e.mu.Lock()
	if e.armed && !e.gone {
		e.gone = true
		e.mu.Unlock()
		e.onGo()
		return true
	}
	defer e.mu.Unlock()
	return e.gone
}

func (e *handingOver) Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *engine.Range) error {
	e.mu.Lock()
	pass := e.armed && !e.gone && e.after > 0
	if pass {
		e.after--
	}
	e.mu.Unlock()
	if !pass && e.away() {
		return errGone
	}
	return e.Fake.Get(ctx, rc, w, rng)
}

func (e *handingOver) GetRoots(ctx context.Context, member identity.Key) (*engine.Roots, error) {
	e.mu.Lock()
	reads := e.reads && !e.gone
	e.mu.Unlock()
	if !reads && e.away() {
		return nil, errGone
	}
	return e.Fake.GetRoots(ctx, member)
}

// A backup run or a restore test that fails because a self-update's
// handover took the servers away is set aside: the last run and the last
// test stand, no statement is told of, and nothing starts until the
// handover is over. After a probation that failed, the jobs run and are
// recorded as before.
func TestAJobCutShortByAHandoverIsSetAside(t *testing.T) {
	var member, device identity.Key
	member[0], device[0] = 1, 2
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	eng := &handingOver{Fake: engine.NewFake(member, device, 2, 4)}
	dir := t.TempDir()
	db, err := localdb.Open(dir, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	var told []string
	r, err := New(Config{DataDir: dir, Engine: eng, DB: db, Member: member, Device: device, Now: func() time.Time { return now },
		OnVerification: func(Tested) { told = append(told, "test") }, OnBackup: func(Ran) { told = append(told, "backup") }})
	if err != nil {
		t.Fatal(err)
	}
	eng.onGo = func() { r.HandingOver(true) }
	set := backup.Set{Name: "docs", Folders: []string{src}}
	if err := r.AddSet(set); err != nil {
		t.Fatal(err)
	}
	first := r.RunSet(context.Background(), set, snapshot.DefaultRetention)
	if first == nil || first.LastErr != "" || first.Last == nil {
		t.Fatalf("the first run: %+v", first)
	}
	firstAt := first.LastAt
	if v := r.Verify(context.Background()); v == nil || len(v.Failed) != 0 {
		t.Fatalf("the first test: %+v", v)
	}
	passed := r.LastVerify()
	told = nil

	// A restore test the handover cuts short, at its first question to
	// the servers, and while it reads the files back, as on 3 December
	// 2026, when a test read 17 files of 20.
	now = now.Add(8 * 24 * time.Hour)
	for _, arm := range []func(){eng.arm, eng.armReads} {
		eng.back()
		r.HandingOver(false)
		arm()
		r.Verify(context.Background())
		if r.LastVerify() != passed || len(told) != 0 {
			t.Fatalf("a test cut short: last %+v, told %v", r.LastVerify(), told)
		}
		r.mu.Lock()
		tried := r.verifyTried
		r.mu.Unlock()
		if !tried.IsZero() {
			t.Fatal("a test set aside counts as tried")
		}
	}
	if tests, _ := db.Verifications(10); len(tests) != 1 {
		t.Fatalf("%d tests on record, want the first only", len(tests))
	}
	// While the handover lasts nothing starts.
	if rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention); rs != nil {
		t.Fatalf("a run during the handover: %+v", rs)
	}
	if _, err := r.RunCleanup(context.Background(), false, false); !errors.Is(err, ErrHandingOver) {
		t.Fatalf("a cleanup during the handover: %v", err)
	}

	// The probation failed: this version goes on, and a backup run the next
	// handover cuts short leaves the last one as it was.
	eng.back()
	r.HandingOver(false)
	if !r.verifyDue() {
		t.Fatal("the test set aside is not due again")
	}
	if err := os.WriteFile(filepath.Join(src, "b.bin"), make([]byte, 6000), 0o644); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	eng.arm()
	rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention)
	if rs == nil || rs.LastErr != "" || rs.Last == nil || !rs.LastAt.Equal(firstAt) || rs.Running || len(told) != 0 {
		t.Fatalf("a run cut short: %+v, told %v", rs, told)
	}

	// Back again: both run and are recorded.
	eng.back()
	r.HandingOver(false)
	if rs := r.RunSet(context.Background(), set, snapshot.DefaultRetention); rs == nil || rs.LastErr != "" || rs.LastAt.Equal(firstAt) {
		t.Fatalf("the run after: %+v", rs)
	}
	if v := r.Verify(context.Background()); v == nil || v == passed || len(v.Failed) != 0 {
		t.Fatalf("the test after: %+v", v)
	}
	if len(told) != 2 {
		t.Fatalf("told after: %v", told)
	}
}
