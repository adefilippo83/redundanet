package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newPlace is a disk's folder and a node's record path, with no store yet.
func newPlace(t *testing.T) (root, record string) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "disk")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(t.TempDir(), "node", "storage-id")
}

func sameMarker(t *testing.T, root, record string) string {
	t.Helper()
	mk, err := os.ReadFile(filepath.Join(root, markerName))
	if err != nil {
		t.Fatal(err)
	}
	rec, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if string(mk) != string(rec) || len(strings.TrimSpace(string(mk))) != 32 {
		t.Fatalf("the marker is %q and the record %q", mk, rec)
	}
	return string(mk)
}

// The agent and a command beside it may open a new store in the same
// moment. One of them makes the marker and the record, and every one of
// them has the store: none writes a marker of its own over the other's,
// which left a disk and a record that disagree for good, and none takes
// the moment between the two files for a disk the node does not know.
func TestTheFirstOpeningIsOnePrograms(t *testing.T) {
	for round := 0; round < 40; round++ {
		root, record := newPlace(t)
		const programs = 12
		errs := make([]error, programs)
		var ready, done sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < programs; i++ {
			ready.Add(1)
			done.Add(1)
			go func(i int) {
				defer done.Done()
				s := &Store{cfg: Config{Root: root, RecordPath: record}}
				ready.Done()
				<-start
				errs[i] = s.establish()
			}(i)
		}
		ready.Wait()
		close(start)
		done.Wait()
		// Every opening that failed is said, not the first alone: which
		// of them failed, and how, is what tells a failure apart.
		failed := false
		for i, err := range errs {
			if err != nil {
				failed = true
				t.Errorf("round %d, opening %d: %v", round, i, err)
			}
		}
		if failed {
			t.FailNow()
		}
		sameMarker(t, root, record)
		if _, err := os.Stat(record + ".new"); err == nil {
			t.Fatalf("round %d: the record's draft was left", round)
		}
	}
}

// The same through Open, with the index: several openings of a store
// nobody has opened, at once.
func TestOpeningsOfANewStoreAtOnce(t *testing.T) {
	for round := 0; round < 6; round++ {
		root, record := newPlace(t)
		const programs = 6
		stores := make([]*Store, programs)
		errs := make([]error, programs)
		var done sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < programs; i++ {
			done.Add(1)
			go func(i int) {
				defer done.Done()
				<-start
				stores[i], errs[i] = Open(Config{Root: root, RecordPath: record, Floor: 1})
			}(i)
		}
		close(start)
		done.Wait()
		for i, err := range errs {
			if stores[i] != nil {
				if err := stores[i].Close(); err != nil {
					t.Error(err)
				}
			}
			if err != nil {
				t.Errorf("round %d, opening %d: %v", round, i, err)
			}
		}
		if t.Failed() {
			return
		}
		sameMarker(t, root, record)
	}
}

// An opening that finds a marker made a moment ago and no record waits
// for the record: the program that made the marker is about to write it.
func TestAnOpeningWaitsForTheRecord(t *testing.T) {
	root, record := newPlace(t)
	const v = "000102030405060708090a0b0c0d0e0f\n"
	if err := os.WriteFile(filepath.Join(root, markerName), []byte(v), 0o644); err != nil {
		t.Fatal(err)
	}
	const after = 300 * time.Millisecond
	wrote := make(chan error, 1)
	go func() {
		time.Sleep(after)
		wrote <- (&Store{cfg: Config{Root: root, RecordPath: record}}).record(v)
	}()
	began := time.Now()
	s, err := Open(Config{Root: root, RecordPath: record, Floor: 1})
	took := time.Since(began)
	if werr := <-wrote; werr != nil {
		t.Fatal(werr)
	}
	if err != nil {
		t.Fatalf("an opening beside the first: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if took < after/2 {
		t.Fatalf("the opening took %v: it did not wait for the record", took)
	}
	if got := sameMarker(t, root, record); got != v {
		t.Fatalf("the marker is %q: it was written over", got)
	}
}

// A marker with no record is another node's disk. An old one is said at
// once, a young one when no record came, and neither is written over.
func TestAMarkerWithNoRecord(t *testing.T) {
	const v = "f0f1f2f3f4f5f6f7f8f9fafbfcfdfeff\n"
	refused := func(t *testing.T, root, record string) time.Duration {
		t.Helper()
		began := time.Now()
		s, err := Open(Config{Root: root, RecordPath: record, Floor: 1})
		took := time.Since(began)
		if err == nil {
			_ = s.Close()
			t.Fatal("a store was opened on a disk the node has no record of")
		}
		if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "this node has no record of") {
			t.Fatalf("the refusal: %v", err)
		}
		if mk, rerr := os.ReadFile(filepath.Join(root, markerName)); rerr != nil || string(mk) != v {
			t.Fatalf("the marker after the refusal: %q, %v", mk, rerr)
		}
		if _, serr := os.Stat(record); serr == nil {
			t.Fatal("a record was written for another node's disk")
		}
		return took
	}
	t.Run("old", func(t *testing.T) {
		root, record := newPlace(t)
		marker := filepath.Join(root, markerName)
		if err := os.WriteFile(marker, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(marker, old, old); err != nil {
			t.Fatal(err)
		}
		if took := refused(t, root, record); took > establishWait/2 {
			t.Fatalf("an old marker was waited on for %v", took)
		}
	})
	t.Run("young", func(t *testing.T) {
		was := establishWait
		establishWait = 400 * time.Millisecond
		t.Cleanup(func() { establishWait = was })
		root, record := newPlace(t)
		if err := os.WriteFile(filepath.Join(root, markerName), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
		if took := refused(t, root, record); took < 200*time.Millisecond || took > 20*time.Second {
			t.Fatalf("a young marker was waited on for %v", took)
		}
	})
}

// A first opening that cannot write its record leaves no marker: the next
// one begins again, where a marker with no record would be refused for
// good.
func TestAFirstOpeningThatCannotWriteItsRecord(t *testing.T) {
	root, record := newPlace(t)
	// A folder where the record's draft goes: the record cannot be
	// written, and reads as one that is not there.
	if err := os.MkdirAll(record+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(Config{Root: root, RecordPath: record, Floor: 1})
	if err == nil {
		_ = s.Close()
		t.Fatal("a store was opened with no record of it")
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatalf("the opening did not come to write its record: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(root, markerName)); serr == nil {
		t.Fatal("the marker was left with no record")
	}
	if err := os.Remove(record + ".new"); err != nil {
		t.Fatal(err)
	}
	s, err = Open(Config{Root: root, RecordPath: record, Floor: 1})
	if err != nil {
		t.Fatalf("the opening after it: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	sameMarker(t, root, record)
}

// A record that cannot be read in the moment another program puts it in
// place is looked at again, as one that is not there yet: Windows refuses
// to open a file while its rename has it. Here the record is a folder for
// that moment, which no system reads as a file.
func TestARecordThatCannotBeReadForAMoment(t *testing.T) {
	root, record := newPlace(t)
	if err := os.WriteFile(filepath.Join(root, markerName), []byte("0123456789abcdef0123456789abcdef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(record, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Store{cfg: Config{Root: root, RecordPath: record}}
	done := make(chan error, 1)
	go func() { done <- s.establish() }()
	select {
	case err := <-done:
		t.Fatalf("the opening did not wait for a record it could not read: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	// The opening looks at the folder every few milliseconds, and Windows
	// refuses to remove one that is open in that instant.
	for try := 0; ; try++ {
		err := os.Remove(record)
		if err == nil {
			break
		}
		if try == 100 {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.record("0123456789abcdef0123456789abcdef\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("the opening after the record was there: %v", err)
	}
	sameMarker(t, root, record)
}

// What SQLite says when another program holds the index is known for
// what it is, under whatever an opening wrapped it in, and no other
// error is taken for it.
func TestTheIndexHeldByAnotherProgram(t *testing.T) {
	file := filepath.Join(t.TempDir(), "index.sqlite")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(0)")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	one, two := open(), open()
	if _, err := one.Exec(`CREATE TABLE t (a INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := one.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	_, err := two.Exec(`INSERT INTO t (a) VALUES (1)`)
	if _, rerr := one.Exec(`ROLLBACK`); rerr != nil {
		t.Fatal(rerr)
	}
	if err == nil {
		t.Fatal("a write beside a write was taken")
	}
	if !busy(err) || !busy(fmt.Errorf("store: index: %w", err)) {
		t.Fatalf("not known as an index another program holds: %v", err)
	}
	_, err = two.Exec(`INSERT INTO nothing (a) VALUES (1)`)
	if err == nil || busy(err) || busy(ErrUnavailable) || busy(nil) {
		t.Fatalf("taken for an index another program holds: %v", err)
	}
}
