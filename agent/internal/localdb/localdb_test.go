package localdb

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/object"
)

func TestObjectsAndRootVersion(t *testing.T) {
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	d, err := Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var h object.Hash
	h[0] = 7
	p := object.DefaultParams(2, 4)
	rc := object.ReadCap{Size: 99}
	rc.Key[0], rc.DescriptorHash[0] = 1, 2
	if got, _ := d.LookupObject(h, p); got != nil {
		t.Fatal("unknown hash found")
	}
	if err := d.RememberObject(Object{PlaintextHash: h, Params: p, Cap: rc, Placed: 3}); err != nil {
		t.Fatal(err)
	}
	got, err := d.LookupObject(h, p)
	if err != nil || got == nil || got.Cap != rc || got.Placed != 3 {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	if other, _ := d.LookupObject(h, object.DefaultParams(3, 6)); other != nil {
		t.Fatal("another encoding must be a miss")
	}
	under, _ := d.UnderPlaced()
	if len(under) != 1 || under[0].Cap != rc {
		t.Fatalf("under-placed: %+v", under)
	}
	_ = d.RememberObject(Object{PlaintextHash: h, Params: p, Cap: rc, Placed: 4})
	if under, _ = d.UnderPlaced(); len(under) != 0 {
		t.Fatal("a fully placed object listed as under-placed")
	}
	v1, _ := d.NextRootVersion()
	v2, _ := d.NextRootVersion()
	if v1 != 1 || v2 != 2 {
		t.Fatalf("versions %d %d", v1, v2)
	}
	_ = d.RecoverRootVersion(10)
	if v, _ := d.RootVersion(); v != 10 {
		t.Fatalf("recovered to %d", v)
	}
	_ = d.RecoverRootVersion(3)
	if v, _ := d.RootVersion(); v != 10 {
		t.Fatal("recovery lowered the counter")
	}
}

func TestLookupByCapAndRewriteCaps(t *testing.T) {
	d, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var h object.Hash
	h[0] = 1
	old := object.DefaultParams(2, 4)
	rc := object.ReadCap{Size: 10}
	rc.Key[0] = 1
	if err := d.RememberObject(Object{PlaintextHash: h, Params: old, Cap: rc, Placed: 4}); err != nil {
		t.Fatal(err)
	}
	o, err := d.LookupByCap(rc.String())
	if err != nil || o == nil || o.Params != old || o.PlaintextHash != h || o.Placed != 4 {
		t.Fatalf("lookup by cap: %+v %v", o, err)
	}
	if o, err := d.LookupByCap("rn:r1:nope"); err != nil || o != nil {
		t.Fatalf("unknown cap: %+v %v", o, err)
	}
	// Scan rows carry the old capability as a file and as a chunk; the
	// rewrite replaces both and leaves the rest alone.
	newRC := rc
	newRC.Key[1] = 2
	other := rc
	other.Key[2] = 3
	rows := []ScanRow{
		{Path: "/a", Key: "k", Size: 10, Cap: rc.String()},
		{Path: "/b", Key: "k", Size: 10, Chunks: []string{other.String(), rc.String()}},
		{Path: "/c", Key: "k", Size: 10, Cap: other.String()},
	}
	for _, r := range rows {
		if err := d.RememberScan(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.RewriteCaps(map[string]string{rc.String(): newRC.String()}); err != nil {
		t.Fatal(err)
	}
	a, _ := d.LookupScan("/a")
	b, _ := d.LookupScan("/b")
	c, _ := d.LookupScan("/c")
	if a.Cap != newRC.String() || len(b.Chunks) != 2 || b.Chunks[0] != other.String() || b.Chunks[1] != newRC.String() || c.Cap != other.String() {
		t.Fatalf("after the rewrite: %+v %+v %+v", a, b, c)
	}
}

func TestVerificationsAreKeptNewestFirst(t *testing.T) {
	d, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	base := time.Date(2026, 11, 4, 9, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		v := Verification{At: base.AddDate(0, 0, 7*i), Snapshot: "s", Sampled: 20, Verified: 20, Compared: 18}
		if i == 1 {
			v.Verified, v.Failed = 19, []string{"a.txt: read failed", "b.txt: differs from the unchanged source"}
		}
		if err := d.RememberVerification(v); err != nil {
			t.Fatal(err)
		}
	}
	vs, err := d.Verifications(10)
	if err != nil || len(vs) != 3 {
		t.Fatalf("verifications: %d %v", len(vs), err)
	}
	if !vs[0].At.Equal(base.AddDate(0, 0, 14)) || !vs[0].Passed() || vs[1].Passed() || len(vs[1].Failed) != 2 || vs[1].Failed[1] != "b.txt: differs from the unchanged source" || !vs[2].Passed() {
		t.Fatalf("order or content: %+v", vs)
	}
	if vs, _ := d.Verifications(1); len(vs) != 1 || !vs[0].At.Equal(base.AddDate(0, 0, 14)) {
		t.Fatalf("limit: %+v", vs)
	}
	if (Verification{}).Passed() {
		t.Fatal("an empty test passed")
	}
}

// The files of a set the servers have not answered for come oldest first,
// a part of the set's files per call. A file without an object is never
// one, and neither is a row of a file that is gone, of another set, or of
// a folder whose name only begins as the set's does.
func TestConfirmDue(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	d, err := Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	root := filepath.Join(t.TempDir(), "home")
	docs, more := filepath.Join(root, "docs"), filepath.Join(root, "more")
	in := func(dir string, names ...string) string { return filepath.Join(append([]string{dir}, names...)...) }
	lastRun := now.Add(-24 * time.Hour)
	long := now.Add(-20 * 24 * time.Hour)
	rows := []ScanRow{
		// The set's files, seen in its last run.
		{Path: in(docs, "never"), Cap: "c", LastSeen: lastRun},
		{Path: in(docs, "sub", "old"), Cap: "c", LastSeen: lastRun, LastConfirmed: long},
		{Path: in(docs, "new"), Chunks: []string{"a", "b"}, LastSeen: lastRun, LastConfirmed: now.Add(-time.Hour)},
		{Path: in(docs, "inline"), LastSeen: lastRun},
		// A second folder of the same set.
		{Path: in(more, "older"), Cap: "c", LastSeen: lastRun, LastConfirmed: long.Add(-time.Hour)},
		// Another set's file, and a folder whose name begins as the set's.
		{Path: in(root, "music", "song"), Cap: "c", LastSeen: lastRun},
		{Path: in(root, "docs2", "other"), Cap: "c", LastSeen: lastRun},
		{Path: in(root, "docs.txt"), Cap: "c", LastSeen: lastRun},
	}
	// Files of the set that are gone: more of them than the set has left,
	// none ever confirmed, so each is older than any file that is there.
	for i := 0; i < 40; i++ {
		rows = append(rows, ScanRow{Path: in(docs, "gone", fmt.Sprintf("f%02d", i)), Cap: "c", LastSeen: long})
	}
	for i, r := range rows {
		r.Key, r.Size, r.LastHashed = "k", 1000, now
		if err := d.RememberScan(r); err != nil {
			t.Fatal(i, err)
		}
	}
	before := now.Add(-13 * 24 * time.Hour)
	set := []string{docs, more}
	// Four files of the set with an object were seen in its last run:
	// one part in four is one file, the one confirmed longest ago.
	got, err := d.ConfirmDue(set, lastRun, before, 4, 100)
	if err != nil || len(got) != 1 || !got[in(docs, "never")] {
		t.Fatalf("one part in four: %v %v", got, err)
	}
	// One part in two is two, oldest first.
	got, err = d.ConfirmDue(set, lastRun, before, 2, 100)
	if err != nil || len(got) != 2 || !got[in(docs, "never")] || !got[in(more, "older")] {
		t.Fatalf("one part in two: %v %v", got, err)
	}
	// All that are due: the three not answered for in thirteen days, and
	// not the one confirmed an hour ago.
	got, err = d.ConfirmDue(set, lastRun, before, 1, 100)
	if err != nil || len(got) != 3 || !got[in(docs, "never")] || !got[in(docs, "sub", "old")] || !got[in(more, "older")] {
		t.Fatalf("all that are due: %v %v", got, err)
	}
	// Never more than the limit.
	if got, err = d.ConfirmDue(set, lastRun, before, 1, 2); err != nil || len(got) != 2 {
		t.Fatalf("the limit: %v %v", got, err)
	}
	// One folder of the set alone, and a folder with nothing under it.
	if got, err = d.ConfirmDue([]string{more}, lastRun, before, 1, 100); err != nil || len(got) != 1 || !got[in(more, "older")] {
		t.Fatalf("one folder: %v %v", got, err)
	}
	if got, err = d.ConfirmDue([]string{filepath.Join(root, "empty")}, lastRun, before, 1, 100); err != nil || len(got) != 0 {
		t.Fatalf("a folder with nothing under it: %v %v", got, err)
	}
	if got, err = d.ConfirmDue(nil, lastRun, before, 1, 100); err != nil || len(got) != 0 {
		t.Fatalf("no folders: %v %v", got, err)
	}
	// Seen since long ago, the gone files count as the set's again: that
	// is the caller's to say, and the choice is still oldest first.
	if got, err = d.ConfirmDue(set, long, before, 1, 100); err != nil || len(got) != 43 {
		t.Fatalf("seen since long ago: %d %v", len(got), err)
	}
	if row, _ := d.LookupScan(in(docs, "sub", "old")); row == nil || !row.LastConfirmed.Equal(long) {
		t.Fatalf("the confirmation did not come back: %+v", row)
	}
	if row, _ := d.LookupScan(in(docs, "never")); row == nil || !row.LastConfirmed.IsZero() {
		t.Fatalf("a row never confirmed: %+v", row)
	}
}

// A data directory outlives an identity replaced in place: the root
// counters are the old device key's, and the cache is the old member's.
func TestBindDropsWhatAnotherIdentityLeft(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var h object.Hash
	h[0] = 9
	p := object.DefaultParams(2, 4)
	fill := func() {
		t.Helper()
		if err := d.RememberObject(Object{PlaintextHash: h, Params: p, Cap: object.ReadCap{Size: 1}, Placed: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := d.NextRootVersion(); err != nil {
			t.Fatal(err)
		}
		if err := d.ConfirmRootVersion(1); err != nil {
			t.Fatal(err)
		}
	}
	// A database from before the record keeps what it has.
	fill()
	if found, err := d.Bind("alice", "laptop"); err != nil || found != BoundSame {
		t.Fatalf("first bind: %q %v", found, err)
	}
	if v, _ := d.RootConfirmed(); v != 1 {
		t.Fatalf("the first bind lost the confirmed version: %d", v)
	}
	// It survives a restart.
	_ = d.Close()
	if d, err = Open(dir, nil); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if found, _ := d.Bind("alice", "laptop"); found != BoundSame {
		t.Fatalf("same identity after a restart: %q", found)
	}
	if v, _ := d.RootConfirmed(); v != 1 {
		t.Fatalf("confirmed version after a restart: %d", v)
	}
	// A new device key of the same member: the counters go, the cache stays.
	if found, err := d.Bind("alice", "laptop-again"); err != nil || found != BoundDevice {
		t.Fatalf("new device: %q %v", found, err)
	}
	if v, _ := d.RootConfirmed(); v != 0 {
		t.Fatalf("a new device key kept the old one's confirmed version %d", v)
	}
	if v, _ := d.RootVersion(); v != 0 {
		t.Fatalf("a new device key kept the old one's counter %d", v)
	}
	if got, _ := d.LookupObject(h, p); got == nil {
		t.Fatal("the member's cache went with the device key")
	}
	// Another member: nothing stays.
	fill()
	if found, err := d.Bind("bob", "laptop-again"); err != nil || found != BoundMember {
		t.Fatalf("new member: %q %v", found, err)
	}
	if got, _ := d.LookupObject(h, p); got != nil {
		t.Fatal("another member's object is still in the cache")
	}
	if v, _ := d.RootConfirmed(); v != 0 {
		t.Fatalf("another member's confirmed version stayed: %d", v)
	}
	if found, _ := d.Bind("bob", "laptop-again"); found != BoundSame {
		t.Fatalf("bound twice: %q", found)
	}
}

// The files a restore test may read back come oldest read first, never
// read before all, each once to a caller that goes on from where it
// stopped; and the coverage counts what was read back since a time.
func TestLeastRestoredAndCoverage(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	d, err := Open(t.TempDir(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	sep := string(filepath.Separator)
	docs, photos, other := filepath.Join(sep+"home", "anna", "docs"), filepath.Join(sep+"home", "anna", "photos"), filepath.Join(sep+"home", "anna", "docs-old")
	seen := now.Add(-time.Hour)
	put := func(path string, size int64, at time.Time, stored bool) {
		t.Helper()
		r := ScanRow{Path: path, Key: "k", Size: size, LastSeen: at, LastHashed: at}
		if stored {
			r.Cap = "cap"
		}
		if err := d.RememberScan(r); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(docs, "a.txt"), 10, seen, true)
	put(filepath.Join(docs, "b.txt"), 20, seen, true)
	put(filepath.Join(docs, "sub", "c.txt"), 30, seen, true)
	put(filepath.Join(photos, "p.jpg"), 1000, seen, true)
	put(filepath.Join(docs, "gone.txt"), 5, seen.Add(-24*time.Hour), true) // not in the last backup
	put(filepath.Join(docs, "skipped.bin"), 7, seen, false)                // listed with a reason, nothing stored
	put(filepath.Join(other, "x.txt"), 9, seen, true)                      // a folder whose name only begins the same
	put(docs+"x", 9, seen, true)                                           // a file whose name only begins like the folder

	paths := func(us []Untested) (out []string) {
		for _, u := range us {
			out = append(out, strings.TrimPrefix(u.Path, filepath.Join(sep+"home", "anna")+sep))
		}
		return out
	}
	both := []string{docs, photos + sep} // a folder written with its separator is the same folder
	got, err := d.LeastRestored(both, seen, nil, 10)
	want := []string{filepath.Join("docs", "a.txt"), filepath.Join("docs", "b.txt"), filepath.Join("docs", "sub", "c.txt"), filepath.Join("photos", "p.jpg")}
	if err != nil || strings.Join(paths(got), " ") != strings.Join(want, " ") {
		t.Fatalf("never read back, by path: %v, %v", paths(got), err)
	}
	if none, err := d.LeastRestored(nil, seen, nil, 10); err != nil || len(none) != 0 {
		t.Fatalf("no folders: %v, %v", none, err)
	}
	// Read back at different times: the oldest comes first, the never
	// read ones before it.
	for file, at := range map[string]time.Time{filepath.Join(docs, "a.txt"): now.Add(-3 * time.Minute), filepath.Join(photos, "p.jpg"): now.Add(-5 * time.Minute)} {
		if err := d.MarkRestored(file, at); err != nil {
			t.Fatal(err)
		}
	}
	got, err = d.LeastRestored(both, seen, nil, 2)
	if err != nil || strings.Join(paths(got), " ") != filepath.Join("docs", "b.txt")+" "+filepath.Join("docs", "sub", "c.txt") {
		t.Fatalf("the first two: %v, %v", paths(got), err)
	}
	// Going on from the last one given, although one of the first two was
	// read back meanwhile: each file once.
	if err := d.MarkRestored(filepath.Join(docs, "b.txt"), now); err != nil {
		t.Fatal(err)
	}
	next, err := d.LeastRestored(both, seen, &got[1], 10)
	if err != nil || strings.Join(paths(next), " ") != filepath.Join("photos", "p.jpg")+" "+filepath.Join("docs", "a.txt")+" "+filepath.Join("docs", "b.txt") {
		t.Fatalf("after the first two: %v, %v", paths(next), err)
	}
	if next[0].Restored.Unix() != now.Add(-5*time.Minute).Unix() || next[0].Size != 1000 {
		t.Fatalf("what is said of a file: %+v", next[0])
	}
	if end, err := d.LeastRestored(both, seen, &next[2], 10); err != nil || len(end) != 0 {
		t.Fatalf("after the last: %v, %v", paths(end), err)
	}

	// Coverage: of the four stored files of the last backup, three were
	// read back, two of them in the last four minutes.
	c, err := d.RestoreCoverage(both, seen, now.Add(-4*time.Minute))
	if err != nil || c.Files != 4 || c.Bytes != 1060 || c.DoneFiles != 2 || c.DoneBytes != 30 || c.First.Unix() != now.Add(-5*time.Minute).Unix() {
		t.Fatalf("coverage of the last four minutes: %+v, %v", c, err)
	}
	c, err = d.RestoreCoverage(both, seen, now.Add(-time.Hour))
	if err != nil || c.DoneFiles != 3 || c.DoneBytes != 1030 {
		t.Fatalf("coverage of the last hour: %+v, %v", c, err)
	}
	c, err = d.RestoreCoverage([]string{photos}, seen, time.Time{})
	if err != nil || c.Files != 1 || c.DoneFiles != 1 || c.Bytes != 1000 {
		t.Fatalf("coverage of one folder: %+v, %v", c, err)
	}
	if c, err := d.RestoreCoverage([]string{other}, seen, time.Time{}); err != nil || c.Files != 1 || c.DoneFiles != 0 || !c.First.IsZero() {
		t.Fatalf("coverage of a folder no test read from: %+v, %v", c, err)
	}

	// A database from before the column: it is added with its index, and
	// nothing was read back. The index goes first, since SQLite keeps a
	// column an index names.
	dir := t.TempDir()
	old, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`DROP INDEX scan_restored`, `ALTER TABLE scan DROP COLUMN last_restored`} {
		if _, err := old.db.Exec(q); err != nil {
			_ = old.Close()
			t.Fatalf("%s: %v", q, err)
		}
	}
	err = old.RememberScanBefore(filepath.Join(docs, "a.txt"), seen)
	if cerr := old.Close(); err != nil || cerr != nil {
		t.Fatalf("a row and the close of a database from before the column: %v, %v", err, cerr)
	}
	again, err := Open(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var column, index int
	if err := again.db.QueryRow(`SELECT (SELECT COUNT(*) FROM pragma_table_info('scan') WHERE name = 'last_restored'),
		(SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'scan_restored')`).Scan(&column, &index); err != nil || column != 1 || index != 1 {
		t.Fatalf("the column and its index after opening: %d and %d, %v", column, index, err)
	}
	before, err := again.LeastRestored([]string{docs}, seen, nil, 10)
	if err != nil || len(before) != 1 || !before[0].Restored.IsZero() {
		t.Fatalf("a database from before the column: %+v, %v", before, err)
	}
	// And a test can mark its row from then on.
	if err := again.MarkRestored(before[0].Path, now); err != nil {
		t.Fatal(err)
	}
	if after, err := again.LeastRestored([]string{docs}, seen, nil, 10); err != nil || len(after) != 1 || after[0].Restored.Unix() != now.Unix() {
		t.Fatalf("after a test read it back: %+v, %v", after, err)
	}
}

// RememberScanBefore writes a row as a database from before last_restored
// had it.
func (d *DB) RememberScanBefore(path string, seen time.Time) error {
	_, err := d.db.Exec(`INSERT INTO scan (path, key, size, cap, last_seen, last_hashed) VALUES (?, 'k', 1, 'cap', ?, ?)`, path, seen.Unix(), seen.Unix())
	return err
}
