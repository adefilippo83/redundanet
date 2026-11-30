package backup_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// The world's files, as the count sees them: notes.txt is kept inline,
// report.bin and same.bin are one object each, big.bin is two chunks; the
// set has five directories (home, Library, docs, photos, photos/2026).
const (
	worldFiles = 4
	reportSize = 300_000
	bigSize    = 70 << 20
	worldBytes = 4 + 2*reportSize + bigSize
	worldDirs  = 5
)

// watched runs a backup under a clock that moves by step at every look,
// so that with a step of a second every tick reports, and returns each
// report in order. It checks what holds for every run: the percentage
// never goes back and is 100 only at the end, the bytes dealt with never
// pass the work, and no fraction is told before the files are counted.
func (w *world) watched(t *testing.T, ctx context.Context, step time.Duration, each func(backup.Progress)) ([]backup.Progress, *backup.Result) {
	t.Helper()
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	restore := backup.SetClock(func() time.Time { at = at.Add(step); return at })
	defer restore()
	var seen []backup.Progress
	res, err := backup.Run(ctx, backup.Config{Engine: w.fake, DB: w.db, Member: w.member, Device: w.device,
		Set: backup.Set{Name: "home", Folders: []string{w.src}}, Now: func() time.Time { return w.now },
		Progress: func(p backup.Progress) {
			seen = append(seen, p)
			if each != nil {
				each(p)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for i, p := range seen {
		switch {
		case p.Percent < last:
			t.Fatalf("report %d: the bar went back from %d: %+v", i, last, p)
		case p.Percent == 100 && p.Phase != "done", p.Percent > 100:
			t.Fatalf("report %d: %d%% before the end: %+v", i, p.Percent, p)
		case !p.Counted && (p.Percent != 0 || p.SecondsLeft != 0 || p.Work != 0):
			t.Fatalf("report %d: a fraction before the files were counted: %+v", i, p)
		case p.Counted && p.Done > p.Work:
			t.Fatalf("report %d: more dealt with than there was: %+v", i, p)
		case p.Phase != "scanning" && p.SecondsLeft != 0:
			t.Fatalf("report %d: a time left outside the scan: %+v", i, p)
		}
		last = p.Percent
	}
	if end := seen[len(seen)-1]; end.Phase != "done" || (end.Counted && end.Percent != 100) {
		t.Fatalf("the last report: %+v", end)
	}
	return seen, res
}

// published is the report made when the scan is over and the root is
// about to be written: everything the count saw ahead is behind the run
// then, exactly, when the folders did not change in between.
func published(t *testing.T, seen []backup.Progress) (p backup.Progress, ahead int64) {
	t.Helper()
	for _, p := range seen {
		if p.Phase != "publishing" {
			continue
		}
		behind, ahead := backup.Weights(p)
		if !p.Counted || behind != ahead || p.Percent != 99 || p.Done != p.Work {
			t.Fatalf("at the end of the scan: behind %d, ahead %d, %+v", behind, ahead, p)
		}
		return p, ahead
	}
	t.Fatal("no report of the publishing")
	return backup.Progress{}, 0
}

// hashedNow keeps the rolling re-hash off the two small files, so that it
// falls on big.bin and the test knows what it weighs.
func (w *world) hashedNow(t *testing.T) {
	t.Helper()
	for _, name := range []string{"report.bin", "same.bin"} {
		row, err := w.db.LookupScan(filepath.Join(w.src, "docs", name))
		if err != nil || row == nil {
			t.Fatalf("scan row of %s: %v", name, err)
		}
		row.LastHashed = w.now
		_ = w.db.RememberScan(*row)
	}
}

func TestProgressOfAFirstRun(t *testing.T) {
	w := newWorld(t)
	seen, _ := w.watched(t, context.Background(), time.Second, nil)
	if seen[0].Phase != "counting" || seen[0].Counted {
		t.Fatalf("the first report: %+v", seen[0])
	}
	// Every file is new: its bytes and its objects, and every directory's
	// object, are ahead. same.bin holds report.bin's bytes and is found
	// stored, which deals with it all the same.
	const work = 2*reportSize + bigSize
	p, ahead := published(t, seen)
	want := int64(worldFiles*backup.FileWeight + 2*(reportSize/backup.HashShare) + bigSize/backup.HashShare + work + 4*backup.ObjectWeight + worldDirs*backup.ObjectWeight)
	if ahead != want || p.TotalFiles != worldFiles || p.TotalBytes != worldBytes || p.Work != work || p.Files != worldFiles {
		t.Fatalf("ahead %d, want %d: %+v", ahead, want, p)
	}
	// The fake engine tells an object half sent, as the native one tells
	// each segment: the bar moves inside a chunk and not only between two.
	inside, middle := false, false
	for _, p := range seen {
		if p.Phase != "scanning" {
			continue
		}
		if p.Done > 2*reportSize && p.Done < work && (p.Done-2*reportSize)%(64<<20) != 0 {
			inside = true
		}
		middle = middle || (p.Percent > 0 && p.Percent < 99)
	}
	if !inside || !middle {
		t.Fatalf("the bar inside a chunk: %v; between the ends: %v", inside, middle)
	}
}

func TestProgressWhenLittleChanged(t *testing.T) {
	w := newWorld(t)
	if _, err := w.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Nothing changed: no work, and what is ahead is the files to look at
	// and the one read again in the rolling re-hash, which weighs a
	// sixty-fourth of its bytes.
	w.now = w.now.Add(24 * time.Hour)
	w.hashedNow(t)
	seen, _ := w.watched(t, context.Background(), time.Second, nil)
	p, ahead := published(t, seen)
	if want := int64(worldFiles*backup.FileWeight + bigSize/backup.HashShare); ahead != want || p.Work != 0 || p.Uploaded > 10_000 {
		t.Fatalf("ahead %d, want %d: %+v", ahead, want, p)
	}
	middle := false
	for _, p := range seen {
		middle = middle || (p.Phase == "scanning" && p.Percent > 0 && p.Percent < 99)
	}
	if !middle {
		t.Fatal("the bar did not move through a run with nothing to send")
	}
	// One file changed: its bytes and its object are the work, and the
	// two directories above it get a new object each.
	w.now = w.now.Add(24 * time.Hour)
	w.hashedNow(t)
	if err := os.WriteFile(filepath.Join(w.src, "docs", "report.bin"), pattern(400_000, 9), 0o640); err != nil {
		t.Fatal(err)
	}
	seen, _ = w.watched(t, context.Background(), time.Second, nil)
	p, ahead = published(t, seen)
	if want := int64(worldFiles*backup.FileWeight + bigSize/backup.HashShare + 400_000/backup.HashShare + 400_000 + 3*backup.ObjectWeight); ahead != want || p.Work != 400_000 || p.Uploaded < 400_000 {
		t.Fatalf("ahead %d, want %d: %+v", ahead, want, p)
	}
}

// A file whose turn it is in the rolling confirmation costs a question to
// the servers, which the count sees ahead; and when the servers lost its
// object, the bytes stored again are work the count could not foresee:
// they are added to what is ahead, and the bar does not go back for them.
func TestProgressOfAConfirmation(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.run(ctx); err != nil {
		t.Fatal(err)
	}
	rc, ok, _ := w.fake.Has(ctx, object.Sum(pattern(reportSize, 1)), reportSize)
	if !ok {
		t.Fatal("the report's object is not stored")
	}
	w.now = w.now.Add(14 * 24 * time.Hour)
	w.hashedNow(t)
	w.fake.Checks = 0
	seen, _ := w.watched(t, ctx, time.Second, nil)
	p, ahead := published(t, seen)
	asked := int64(w.fake.Checks)
	if want := int64(worldFiles*backup.FileWeight+bigSize/backup.HashShare) + asked*backup.ProbeWeight; asked == 0 || ahead != want || p.Work != 0 {
		t.Fatalf("%d questions, ahead %d, want %d: %+v", asked, ahead, want, p)
	}
	// The servers lose the object, and two weeks on the question finds out.
	if err := w.fake.Delete(ctx, rc); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(14 * 24 * time.Hour)
	w.hashedNow(t)
	w.fake.Checks = 0
	seen, _ = w.watched(t, ctx, time.Second, nil)
	p, ahead = published(t, seen)
	asked = int64(w.fake.Checks)
	want := int64(worldFiles*backup.FileWeight+bigSize/backup.HashShare) + asked*backup.ProbeWeight + reportSize + backup.ObjectWeight
	if asked == 0 || w.fake.Tombstoned(rc) || ahead != want || p.Work != reportSize {
		t.Fatalf("%d questions, stored again %v, ahead %d, want %d: %+v", asked, !w.fake.Tombstoned(rc), ahead, want, p)
	}
	// The count itself saw no work: it was found during the run.
	for _, p := range seen {
		if p.Phase == "scanning" {
			if p.Work != 0 {
				t.Fatalf("work foreseen for a file the count took for unchanged: %+v", p)
			}
			break
		}
	}
}

func TestAnInterruptedCountLeavesTheRunAsItWas(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	seen, res := w.watched(t, ctx, time.Second, func(p backup.Progress) {
		if p.Phase == "counting" {
			cancel()
		}
	})
	for _, p := range seen {
		if p.Counted || p.TotalFiles != 0 || p.TotalBytes != 0 {
			t.Fatalf("totals from a count that did not finish: %+v", p)
		}
	}
	if !res.Snapshot.Partial || res.RootVersion != 1 {
		t.Fatalf("the interrupted run did not publish what it had: %+v", res.Snapshot)
	}
}

// A count that takes too long is given up, and the run backs everything
// up without a bar, as a run did before there was a count.
func TestASlowCountIsGivenUp(t *testing.T) {
	w := newWorld(t)
	seen, res := w.watched(t, context.Background(), backup.CountLimit+time.Second, nil)
	for _, p := range seen {
		if p.Counted || p.Percent != 0 {
			t.Fatalf("a bar from a count that was given up: %+v", p)
		}
	}
	if res.Snapshot.Partial || res.Snapshot.Files != worldFiles || res.Snapshot.Skipped != 0 {
		t.Fatalf("the run after a count given up: %+v", res.Snapshot)
	}
}
