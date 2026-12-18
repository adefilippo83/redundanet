package backup_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// device is one device with several backup sets, each a folder under root.
type device struct {
	t      *testing.T
	fake   *engine.Fake
	eng    engine.Engine // what the runs use: the fake, unless a test puts something before it
	db     *localdb.DB
	member identity.Key
	dev    identity.Key
	root   string
	now    time.Time
	files  []string
	decoys map[string]bool
	// sub is the folders of a set that has more than one, in the order
	// its runs walk them; a set without an entry is its one folder.
	sub map[string][]string
}

func newDevice(t *testing.T) *device {
	t.Helper()
	d := &device{t: t, root: filepath.Join(t.TempDir(), "home"), now: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)}
	d.member[0], d.dev[0] = 1, 2
	d.fake = engine.NewFake(d.member, d.dev, 2, 4)
	d.eng = d.fake
	db, err := localdb.Open(t.TempDir(), func() time.Time { return d.now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d.db = db
	// The rolling re-hash reads the files whose hashes are oldest, one in
	// a hundred of the known ones. These, in a set of their own that is
	// backed up once, stay the oldest, so that no file of a set under
	// test is read again and the questions are all a run does for them.
	d.decoys = map[string]bool{}
	for i := 0; i < 5; i++ {
		d.decoys[d.write("aside", fmt.Sprintf("decoy%d.bin", i))] = true
	}
	d.run("aside")
	return d
}

// write puts a file of 400 bytes, like no other, into a set's folder.
func (d *device) write(set, name string) string {
	d.t.Helper()
	p := filepath.Join(d.root, set, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Repeat(fmt.Sprintf("%s/%s ", set, name), 40)[:400]), 0o644); err != nil {
		d.t.Fatal(err)
	}
	old := d.now.Add(-48 * time.Hour)
	_ = os.Chtimes(p, old, old)
	d.files = append(d.files, p)
	return p
}

// run backs a set up, a minute after whatever the device did last.
func (d *device) run(set string, excludes ...string) *backup.Result {
	d.t.Helper()
	d.now = d.now.Add(time.Minute)
	for _, p := range d.files {
		if row, _ := d.db.LookupScan(p); row != nil && !d.decoys[p] {
			row.LastHashed = d.now
			if err := d.db.RememberScan(*row); err != nil {
				d.t.Fatal(err)
			}
		}
	}
	folders := []string{filepath.Join(d.root, set)}
	if sub := d.sub[set]; len(sub) > 0 {
		folders = nil
		for _, name := range sub {
			folders = append(folders, filepath.Join(d.root, set, name))
		}
	}
	res, err := backup.Run(context.Background(), backup.Config{Engine: d.eng, DB: d.db, Member: d.member, Device: d.dev,
		Set: backup.Set{Name: set, Folders: folders, Excludes: excludes}, Now: func() time.Time { return d.now }})
	if err != nil {
		d.t.Fatalf("the run of %s: %v", set, err)
	}
	return res
}

// confirmed is how many of the files the servers answered for at a time.
func (d *device) confirmed(at time.Time, files []string) int {
	d.t.Helper()
	n := 0
	for _, p := range files {
		row, err := d.db.LookupScan(p)
		if err != nil || row == nil {
			d.t.Fatalf("the row of %s: %v", p, err)
		}
		if row.LastConfirmed.Equal(at) {
			n++
		}
	}
	return n
}

// A device with several sets backs them up one after another, so the
// newest snapshot of the device is another set's. Measured against that
// one, every file of a set had been away since before the last snapshot,
// and every run asked the servers about every file it has.
func TestADeviceWithSeveralSetsAsksInTurn(t *testing.T) {
	d := newDevice(t)
	sets := []string{"documents", "pictures", "work"}
	for _, set := range sets {
		for i := 0; i < 6; i++ {
			d.write(set, fmt.Sprintf("sub/f%d.bin", i))
		}
	}
	for _, set := range sets {
		d.run(set)
	}
	// The day after, and the day after that: every file is in its set's
	// last snapshot, and its upload was the servers' answer.
	for day := 1; day <= 2; day++ {
		d.now = d.now.Add(24 * time.Hour)
		d.fake.Checks = 0
		for _, set := range sets {
			if res := d.run(set); res.Snapshot.Files != 6 || res.Snapshot.Uploaded != 0 {
				t.Fatalf("day %d, %s: %d files, %d bytes sent", day, set, res.Snapshot.Files, res.Snapshot.Uploaded)
			}
		}
		if d.fake.Checks != 0 {
			t.Fatalf("day %d: %d questions about files their sets' last snapshots hold", day, d.fake.Checks)
		}
	}
	// A file that sat out a run of its set is asked about when it is
	// back, as before: its set's last snapshot does not hold it.
	d.now = d.now.Add(24 * time.Hour)
	d.run("pictures", "f3.bin")
	d.run("work")
	d.now = d.now.Add(24 * time.Hour)
	d.fake.Checks = 0
	d.run("documents")
	d.run("work")
	if d.fake.Checks != 0 {
		t.Fatalf("%d questions in the sets nothing sat out of", d.fake.Checks)
	}
	d.run("pictures")
	if d.fake.Checks != 1 {
		t.Fatalf("%d questions for the one file that was away", d.fake.Checks)
	}
	// Two weeks on it is every file's turn, a part of each set in each of
	// its runs: no run asks about another set's files, and after a cycle
	// of runs every file has been answered for.
	d.now = d.now.Add(14 * 24 * time.Hour)
	asked := map[string]int{}
	for day := 0; day < 14; day++ {
		for _, set := range sets {
			d.fake.Checks = 0
			d.run(set)
			if d.fake.Checks != 1 {
				t.Fatalf("day %d, %s: %d questions, and one part in fourteen of six files is one", day, set, d.fake.Checks)
			}
			asked[set] += d.fake.Checks
		}
		d.now = d.now.Add(24 * time.Hour)
		if day == 5 {
			// By now each set's six files have had their turn.
			for _, set := range sets {
				var files []string
				for _, p := range d.files {
					if strings.Contains(p, string(filepath.Separator)+set+string(filepath.Separator)) {
						files = append(files, p)
					}
				}
				for _, p := range files {
					if row, _ := d.db.LookupScan(p); row == nil || row.LastConfirmed.Before(d.now.Add(-7*24*time.Hour)) {
						t.Fatalf("%s was not answered for in six runs of %s: %+v", p, set, row)
					}
				}
			}
			break
		}
	}
}

// The scan cache keeps the row of a file that is gone, and such a row is
// never confirmed again. Chosen among every row, oldest first, those rows
// took the turns: on a device with more of them than a run asks about, no
// file that is there was ever asked about in its turn.
func TestFilesThatAreGoneDoNotTakeTheTurns(t *testing.T) {
	d := newDevice(t)
	var files []string
	for i := 0; i < 28; i++ {
		files = append(files, d.write("work", fmt.Sprintf("f%02d.bin", i)))
	}
	// Sixty files that were there once: more than the set has now.
	var gone []string
	for i := 0; i < 60; i++ {
		gone = append(gone, d.write("work", fmt.Sprintf("old/g%02d.bin", i)))
	}
	// And another set's files, never confirmed since they were stored.
	for i := 0; i < 40; i++ {
		d.write("pictures", fmt.Sprintf("p%02d.bin", i))
	}
	d.run("work")
	d.run("pictures")
	for _, p := range gone {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	d.now = d.now.Add(24 * time.Hour)
	d.run("work")
	// Two weeks on: one part in fourteen of the 28 files that are there,
	// in every run, until all have been answered for.
	d.now = d.now.Add(14 * 24 * time.Hour)
	for day := 0; day < 14; day++ {
		d.fake.Checks = 0
		d.run("work")
		if d.fake.Checks != 2 || d.confirmed(d.now, files) != 2 {
			t.Fatalf("day %d: %d questions, %d of the set's files answered for", day, d.fake.Checks, d.confirmed(d.now, files))
		}
		d.now = d.now.Add(24 * time.Hour)
	}
	for _, p := range files {
		if row, _ := d.db.LookupScan(p); row == nil || row.LastConfirmed.Before(d.now.Add(-15*24*time.Hour)) {
			t.Fatalf("%s was not answered for in a cycle of runs: %+v", p, row)
		}
	}
}

// slowly is an engine whose servers take a moment to answer a question,
// and which notes how many questions were with them at once.
type slowly struct {
	*engine.Fake
	mu     sync.Mutex
	now    int
	most   int
	asked  map[string]int
	answer time.Duration
}

func (s *slowly) Check(ctx context.Context, rc object.ReadCap) (*engine.Health, error) {
	s.mu.Lock()
	s.now++
	s.most = max(s.most, s.now)
	s.asked[rc.String()]++
	s.mu.Unlock()
	select {
	case <-time.After(s.answer):
	case <-ctx.Done():
	}
	s.mu.Lock()
	s.now--
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.Fake.Check(ctx, rc)
}

// The questions of a run's confirmation are with the servers several at a
// time. One after another, each waited for the slowest server's answer.
func TestAConfirmationAsksSeveralAtATime(t *testing.T) {
	d := newDevice(t)
	var files []string
	for i := 0; i < 152; i++ {
		files = append(files, d.write("work", fmt.Sprintf("d%d/f%03d.bin", i%7, i)))
	}
	// Two files with the bytes of another: one object, one question.
	for _, name := range []string{"d0/twin-a.bin", "d6/twin-b.bin"} {
		p := filepath.Join(d.root, "work", name)
		b, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		d.files = append(d.files, p)
		files = append(files, p)
	}
	d.run("work")
	d.now = d.now.Add(24 * time.Hour)
	d.run("work")

	// The servers lose one object meanwhile.
	lost := files[137]
	row, err := d.db.LookupScan(lost)
	if err != nil || row == nil {
		t.Fatalf("the row of the file to lose: %v", err)
	}
	lostCap, err := object.ParseReadCap(row.Cap)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.fake.Delete(context.Background(), lostCap); err != nil {
		t.Fatal(err)
	}

	// Two weeks on every file is due. A run takes one part in fourteen of
	// the 154, which is 11 files, and a cycle of runs takes them all.
	d.now = d.now.Add(14 * 24 * time.Hour)
	slow := &slowly{Fake: d.fake, asked: map[string]int{}, answer: 30 * time.Millisecond}
	d.eng = slow
	all := map[string]bool{}
	for day := 0; day < 14; day++ {
		slow.mu.Lock()
		slow.asked = map[string]int{}
		slow.mu.Unlock()
		d.fake.Checks = 0
		res := d.run("work")
		due := d.confirmed(d.now, files)
		if due != 11 {
			t.Fatalf("day %d: %d files answered for", day, due)
		}
		// One question for each object in a run: the twins share theirs
		// with the first file, so a run in which two of the three are due
		// asks once for them.
		slow.mu.Lock()
		objects, twice := len(slow.asked), 0
		for c, n := range slow.asked {
			all[c] = true
			if n > 1 {
				twice++
			}
		}
		slow.mu.Unlock()
		if d.fake.Checks > due || d.fake.Checks < due-2 || objects != d.fake.Checks || twice != 0 {
			t.Fatalf("day %d: %d questions about %d objects for %d files, %d objects asked about twice", day, d.fake.Checks, objects, due, twice)
		}
		if res.Snapshot.Files != 154 {
			t.Fatalf("day %d: %d files in the snapshot", day, res.Snapshot.Files)
		}
		d.now = d.now.Add(24 * time.Hour)
	}
	// Eight ahead of the walk, and the walk's own when it comes to a
	// file nobody has asked about yet.
	slow.mu.Lock()
	most := slow.most
	slow.mu.Unlock()
	if most < 4 || most > 9 {
		t.Fatalf("%d questions were with the servers at once", most)
	}
	t.Logf("%d questions were with the servers at once", most)
	if len(all) != 152 {
		t.Fatalf("%d objects asked about in a cycle of runs", len(all))
	}
	for _, p := range files {
		if row, _ := d.db.LookupScan(p); row == nil || row.LastConfirmed.Before(d.now.Add(-15*24*time.Hour)) {
			t.Fatalf("%s was not answered for in a cycle of runs: %+v", p, row)
		}
	}
	// The object the servers lost was found out in its turn, and stored
	// again from the file.
	if d.fake.Tombstoned(lostCap) {
		t.Fatal("the lost object was not stored again")
	}
}

// held is an engine whose servers keep the first questions unanswered
// until one more has come, and which counts the questions about each
// object.
type held struct {
	*engine.Fake
	mu    sync.Mutex
	first int
	calls int
	open  chan struct{}
	asked map[string]int
	stuck bool
}

func (h *held) Check(ctx context.Context, rc object.ReadCap) (*engine.Health, error) {
	h.mu.Lock()
	h.calls++
	n := h.calls
	h.asked[rc.String()]++
	if n == h.first+1 {
		close(h.open)
	}
	h.mu.Unlock()
	if n <= h.first {
		select {
		case <-h.open:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Second):
			h.mu.Lock()
			h.stuck = true
			h.mu.Unlock()
		}
	}
	return h.Fake.Check(ctx, rc)
}

// The walk comes to a file whose turn it is before the asking ahead has:
// the walk asks, and the asking ahead passes the object when it comes to
// it. The walk used to leave no word of its question, and the object was
// asked about a second time for an answer nobody took.
//
// The order is forced here. The set has two folders, and its runs walk
// zz first, while the asking ahead goes by path and so begins in aa. Nine
// objects of aa are due and one of zz, the last by path. The servers
// answer none of the first eight questions until a ninth has come, and
// eight is as many as are asked at once: the asking ahead cannot get past
// aa, and the ninth question is the walk's, about the file in zz.
func TestAnObjectTheWalkAsksAboutIsNotAskedAboutAgain(t *testing.T) {
	d := newDevice(t)
	d.sub = map[string][]string{"work": {"zz", "aa"}}
	var files, due []string
	for i := 0; i < 130; i++ {
		p := d.write("work", fmt.Sprintf("aa/f%03d.bin", i))
		files = append(files, p)
		if i < 9 {
			due = append(due, p)
		}
	}
	for i := 0; i < 10; i++ {
		p := d.write("work", fmt.Sprintf("zz/f%03d.bin", i))
		files = append(files, p)
		if i == 5 {
			due = append(due, p)
		}
	}
	d.run("work")
	d.now = d.now.Add(24 * time.Hour)
	d.run("work")

	// Two weeks on, the servers have answered lately for every file but
	// the ten: those are one part in fourteen of the 140, a run's turn.
	d.now = d.now.Add(14 * 24 * time.Hour)
	isDue := map[string]bool{}
	for _, p := range due {
		isDue[p] = true
	}
	for _, p := range files {
		if isDue[p] {
			continue
		}
		row, err := d.db.LookupScan(p)
		if err != nil || row == nil {
			t.Fatalf("the row of %s: %v", p, err)
		}
		row.LastConfirmed = d.now
		if err := d.db.RememberScan(*row); err != nil {
			t.Fatal(err)
		}
	}
	hold := &held{Fake: d.fake, first: 8, open: make(chan struct{}), asked: map[string]int{}}
	d.eng = hold
	d.fake.Checks = 0
	res := d.run("work")

	hold.mu.Lock()
	defer hold.mu.Unlock()
	if hold.stuck {
		t.Fatal("the first questions were never followed by a ninth: the walk did not come to its file")
	}
	if res.Snapshot.Files != 140 || res.Snapshot.Uploaded != 0 {
		t.Fatalf("%d files, %d bytes sent", res.Snapshot.Files, res.Snapshot.Uploaded)
	}
	if got := d.confirmed(d.now, due); got != 10 {
		t.Fatalf("%d of the ten files answered for", got)
	}
	for c, n := range hold.asked {
		if n != 1 {
			t.Fatalf("%d questions about the object %s", n, c)
		}
	}
	if len(hold.asked) != 10 || d.fake.Checks != 10 {
		t.Fatalf("%d questions about %d objects for ten files", d.fake.Checks, len(hold.asked))
	}
}

// A run that is stopped while its questions are with the servers ends,
// and leaves nothing asking behind it.
func TestAStoppedRunStopsAsking(t *testing.T) {
	d := newDevice(t)
	for i := 0; i < 140; i++ {
		d.write("work", fmt.Sprintf("f%03d.bin", i))
	}
	d.run("work")
	d.now = d.now.Add(24 * time.Hour)
	d.run("work")
	d.now = d.now.Add(14 * 24 * time.Hour)
	slow := &slowly{Fake: d.fake, asked: map[string]int{}, answer: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Once the first questions are out.
		for {
			slow.mu.Lock()
			n := slow.now
			slow.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	done := make(chan error, 1)
	go func() {
		_, err := backup.Run(ctx, backup.Config{Engine: slow, DB: d.db, Member: d.member, Device: d.dev,
			Set: backup.Set{Name: "work", Folders: []string{filepath.Join(d.root, "work")}}, Now: func() time.Time { return d.now }})
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the stopped run did not end")
	}
	slow.mu.Lock()
	left := slow.now
	slow.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d questions still with the servers after the run", left)
	}
}
