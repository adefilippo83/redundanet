package jobs

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// bucketListing stores a listing of a bucket, version 2.
func bucketListing(t *testing.T, f *engine.Fake, entries ...snapshot.Entry) string {
	t.Helper()
	b, err := snapshot.NewBucketDirectory(entries).Encode()
	if err != nil {
		t.Fatal(err)
	}
	rc, err := f.Put(context.Background(), bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return rc.String()
}

func named(name string, e snapshot.Entry) snapshot.Entry {
	e.Name, e.UTF8 = snapshot.MakeName(name)
	return e
}

// A device whose index holds a backup's snapshots and a bucket's, as a
// device with the S3 interface has, and as every other device of the
// member finds it. This version has no interface; it reads what one
// wrote.
func TestADeviceWithBucketsInItsIndex(t *testing.T) {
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
	src := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, size := range map[string]int{"a.bin": 5000, "b.bin": 7000} {
		if err := os.WriteFile(filepath.Join(src, name), make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hd := head.New(head.Config{Engine: fake, Member: member, Device: device, Now: clock})
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Head: hd, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// A backup set cannot take a bucket's name.
	if err := r.AddSet(backup.Set{Name: "s3:docs", Folders: []string{src}}); err == nil || !strings.Contains(err.Error(), "for buckets") {
		t.Fatalf("a backup set named as a bucket: %v", err)
	}
	if err := r.AddSet(backup.Set{Name: "docs", Folders: []string{src}}); err != nil {
		t.Fatal(err)
	}
	set, _ := Load(dir)
	if len(set.Sets) != 1 {
		t.Fatalf("sets: %+v", set.Sets)
	}
	first := r.RunSet(ctx, set.Sets[0], snapshot.DefaultRetention)
	if first == nil || first.LastErr != "" {
		t.Fatalf("run: %+v", first)
	}

	// The bucket "laptop": a small object kept in its entry, an object
	// below a folder, and a folder with nothing in it. Thirty states of
	// it in one day, and the interface's own set beside it.
	pack := bytes.Repeat([]byte("p"), 3000)
	packCap, err := fake.Put(ctx, bytes.NewReader(pack), int64(len(pack)))
	if err != nil {
		t.Fatal(err)
	}
	meta := func(etag string) *snapshot.ObjectMeta {
		return &snapshot.ObjectMeta{ETag: etag, Modified: now.UnixNano(), Type: "application/octet-stream"}
	}
	// A whole second: not every file system keeps a time to the nanosecond.
	stored := now.Add(-3 * time.Hour).Truncate(time.Second).UnixNano()
	data := bucketListing(t, fake, named("pack-1", snapshot.Entry{Kind: snapshot.KindFile, Size: 3000, Mtime: stored, Cap: packCap.String(), Object: meta("e1")}))
	bucket := bucketListing(t, fake,
		named("config", snapshot.Entry{Kind: snapshot.KindFile, Size: 5, Mtime: stored, Inline: []byte("hello"), Object: meta("e2")}),
		named("data", snapshot.Entry{Kind: snapshot.KindDir, Cap: data, Entries: 1, Bytes: 3000}),
		named("empty", snapshot.Entry{Kind: snapshot.KindDir, Cap: bucketListing(t, fake)}))
	top := bucketListing(t, fake, named("laptop", snapshot.Entry{Kind: snapshot.KindDir, Cap: bucket, Entries: 2, Bytes: 3005}))
	uploads := bucketListing(t, fake, named(".uploads", snapshot.Entry{Kind: snapshot.KindDir, Cap: bucketListing(t, fake)}))
	var last string
	if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
		for i := 0; i < 30; i++ {
			at := now.Add(time.Duration(i-40) * time.Minute)
			last = at.UTC().Format("2006-01-02T15:04:05.000Z")
			x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: last, Started: at, Finished: at, Set: "s3:laptop", Folders: []string{"laptop"}, Top: top, Files: 2, Bytes: 3005})
		}
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "uploads", Started: now, Finished: now, Set: "s3:.uploads", Folders: []string{".uploads"}, Top: uploads})
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// What a person is shown: the bucket as a set, and not the set the
	// interface keeps for itself.
	l, err := r.List(ctx)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Index == nil {
		t.Fatalf("list: %+v %v", l, err)
	}
	sets := map[string]int{}
	for _, s := range l.Devices[0].Index.Snapshots {
		sets[s.Set]++
	}
	if len(sets) != 2 || sets["docs"] != 1 || sets["s3:laptop"] != 30 {
		t.Fatalf("the sets shown: %v", sets)
	}
	// The bucket is browsed as a snapshot is, and an object's entry
	// carries its record.
	en, d, err := r.Browse(ctx, device, last, "laptop")
	if err != nil || en.Kind != snapshot.KindDir || d == nil || d.Version != snapshot.BucketEntryVersion || len(d.Entries) != 3 {
		t.Fatalf("browse: %+v %+v %v", en, d, err)
	}
	if o := d.Find("config").Object; o == nil || o.ETag != "e2" {
		t.Fatalf("the object's record: %+v", o)
	}
	// It is written out as a folder, the keys as files.
	target := t.TempDir()
	rep, err := r.doRestore(ctx, device, last, "", target, false)
	if err != nil || rep.Files != 2 || rep.Bytes != 3005 || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "laptop", "data", "pack-1")); err != nil || !bytes.Equal(b, pack) {
		t.Fatalf("the object written out: %d bytes, %v", len(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(target, "laptop", "config")); err != nil || string(b) != "hello" {
		t.Fatalf("the small object written out: %q %v", b, err)
	}
	if fi, err := os.Stat(filepath.Join(target, "laptop", "empty")); err != nil || !fi.IsDir() {
		t.Fatalf("the empty folder: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(target, "laptop", "config")); err != nil || fi.ModTime().UnixNano() != stored {
		t.Fatalf("the time the object was stored: %v", err)
	}

	// The next backup run: its retention thins none of the bucket's
	// states, and the files it saw in its last run are not asked of the
	// servers again because a bucket's snapshot is newer.
	now = now.Add(48 * time.Hour)
	second := r.RunSet(ctx, set.Sets[0], snapshot.Retention{Days: 0, Daily: 1})
	if second == nil || second.LastErr != "" || second.Last.Snapshot.Uploaded != 0 {
		t.Fatalf("the second run: %+v", second)
	}
	x, _, err := hd.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sets = map[string]int{}
	for _, s := range x.Snapshots {
		sets[s.Set]++
	}
	if sets["docs"] != 1 || sets["s3:laptop"] != 30 || sets["s3:.uploads"] != 1 {
		t.Fatalf("after a backup run with a retention of one day: %v", sets)
	}
	if x.Latest().Set != "docs" || x.LatestBackup().ID != second.Last.Snapshot.ID {
		t.Fatalf("the newest snapshot: %+v", x.Latest())
	}
	db.Close()

	// A local database that is new, and a bucket's state newer than any
	// backup: the restore test samples the backup's snapshot, which has
	// the files a test compares, and not the bucket's.
	if _, err := hd.Publish(ctx, func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "newest", Started: now.Add(time.Hour), Finished: now.Add(time.Hour), Set: "s3:laptop", Folders: []string{"laptop"}, Top: top, Files: 2, Bytes: 3005})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fresh, err := localdb.Open(t.TempDir(), clock)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	var tests []Tested
	again, err := New(Config{DataDir: dir, Engine: fake, DB: fresh, Member: member, Device: device, Head: hd, Now: clock,
		OnVerification: func(t Tested) { tests = append(tests, t) }})
	if err != nil {
		t.Fatal(err)
	}
	v := again.Verify(ctx)
	if v == nil || v.Sampled != 2 || v.Verified != 2 || v.Bytes != 12000 || v.Tested != 1 || len(tests) != 1 || tests[0].Files != 2 {
		t.Fatalf("the sample: %+v %+v", v, tests)
	}

	// A cleanup walks the bucket's listings with the backup's: what it
	// deletes is the indexes that were replaced and the backup that the
	// retention let go, and nothing of the bucket.
	c, err := again.RunCleanup(ctx, false, false)
	if err != nil || c.Garbage == 0 || c.Tombstoned != c.Garbage {
		t.Fatalf("cleanup: %+v %v", c, err)
	}
	for name, capStr := range map[string]string{"the object": packCap.String(), "its folder's listing": data, "the bucket's listing": bucket, "the top": top, "the uploads' top": uploads} {
		rc, err := object.ParseReadCap(capStr)
		if err != nil || fake.Tombstoned(rc) {
			t.Errorf("%s of the bucket was deleted: %v", name, err)
		}
	}
}

// A set that was named as a bucket before such names were set aside is
// still changed, and still run.
func TestABackupSetThatHadABucketsName(t *testing.T) {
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
	src := filepath.Join(t.TempDir(), "docs")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.bin"), make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f.Sets = append(f.Sets, backup.Set{Name: "s3:old", Folders: []string{src}})
	if err := f.Save(dir); err != nil {
		t.Fatal(err)
	}
	r, err := New(Config{DataDir: dir, Engine: fake, DB: db, Member: member, Device: device, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AddSet(backup.Set{Name: "s3:old", Folders: []string{src}, Excludes: []string{"*.tmp"}}); err != nil {
		t.Fatalf("a set that was there was not changed: %v", err)
	}
	set, _ := Load(dir)
	if rs := r.RunSet(context.Background(), set.Sets[0], snapshot.DefaultRetention); rs == nil || rs.LastErr != "" || rs.Last.Snapshot.Files != 1 {
		t.Fatalf("run: %+v", rs)
	}
}
