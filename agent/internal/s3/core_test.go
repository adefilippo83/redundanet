package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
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
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// sweep is the cleanup there is, told what the roots' notes name, with
// nothing immune: whatever no root reaches is deleted.
func sweep(t *testing.T, e *engine.Fake) *cleanup.Report {
	t.Helper()
	m, _ := ids()
	rep, err := cleanup.Run(context.Background(), cleanup.Config{Grid: e, Member: m, Force: true})
	if err != nil || rep.Missing != 0 {
		t.Fatalf("cleanup: %+v %v", rep, err)
	}
	return rep
}

// What a bucket holds is restored by the restore there is, seen whole by
// the cleanup, and read again by a gateway that starts anew: from the
// root's tail before a fold and from the snapshot after it. A stop does
// nothing.
func TestABucketIsASnapshot(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/docs", nil, nil, nil), 200)
	files := map[string][]byte{"readme.txt": []byte("read me"), "data/00/pack": random(2<<20+5, 3), "data/01/pack": random(700<<10, 4), "empty": nil}
	for k, v := range files {
		r.put("docs", k, v)
	}
	check := func(r *rig, when string) {
		t.Helper()
		for k, v := range files {
			if got := r.get("docs", k); !bytes.Equal(got, v) {
				t.Fatalf("%s: %s differs", when, k)
			}
		}
		if got := r.keys("docs", "", 1000); len(got) != len(files) {
			t.Fatalf("%s: keys %v", when, got)
		}
	}
	check(r, "at once")
	// The bucket was folded when it was made, empty: the index names it.
	// What was written since is in the root's tail.
	if x := r.index(); len(x.Snapshots) != 1 || x.Snapshots[0].Set != "s3:docs" || x.Snapshots[0].Files != 0 || r.waiting() != len(files) {
		t.Fatalf("before any fold but the one that made the bucket: %+v, %d changes in the root", x.Snapshots, r.waiting())
	}
	// The cleanup counts what only the tail names.
	sweep(t, r.e)
	for _, rc := range r.capsAt("docs", "data/00/pack") {
		if r.e.Tombstoned(rc) {
			t.Fatal("the cleanup took a chunk of an object the tail names")
		}
	}

	// A stop does nothing, and the names are in the root's tail only.
	r.stop()
	r2 := start(t, r.e, r.dir, nil)
	check(r2, "from the tail")
	r2.fold()
	if r2.note() != "" {
		t.Fatal("a fold left changes in the root")
	}

	l, err := restore.List(ctx, r.e, m)
	if err != nil || len(l.Devices) != 1 || l.Devices[0].Device != d || l.Devices[0].Index == nil {
		t.Fatalf("restore list: %+v %v", l, err)
	}
	snap := l.Devices[0].Index.Latest()
	if snap.Set != "s3:docs" || snap.Files != int64(len(files)) {
		t.Fatalf("snapshot: %+v", snap)
	}
	to := t.TempDir()
	rep, err := restore.Restore(ctx, r.e, snap, nil, to, restore.Options{})
	if err != nil || len(rep.Exceptions) != 0 || rep.Files != int64(len(files)) {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	for k, v := range files {
		got, err := os.ReadFile(filepath.Join(to, "docs", filepath.FromSlash(k)))
		if err != nil || !bytes.Equal(got, v) {
			t.Fatalf("restored %s: %v", k, err)
		}
	}
	sweep(t, r.e)
	for _, rc := range r2.capsAt("docs", "data/00/pack") {
		if r.e.Tombstoned(rc) {
			t.Fatal("the cleanup took a chunk of an object the bucket holds")
		}
	}
	r2.stop()
	r3 := start(t, r.e, r.dir, nil)
	check(r3, "from the snapshot")
	if st := r3.g.Stats(); st.FromNetwork != 0 || st.FromDisk == 0 {
		t.Fatalf("a restart read %d listings from the network and %d from the disk", st.FromNetwork, st.FromDisk)
	}

	// A deleted bucket stays deleted, and its history stays in the index.
	for k := range files {
		r3.must(r3.do("DELETE", "/docs/"+k, nil, nil, nil), 204)
	}
	r3.must(r3.do("DELETE", "/docs", nil, nil, nil), 204)
	r3.stop()
	r4 := start(t, r.e, r.dir, nil)
	r4.must(r4.do("HEAD", "/docs", nil, nil, nil), 404)
	r4.fold()
	x := r4.index()
	// Between them is what the bucket held before its first key was
	// taken away, which is the same tree as the snapshot before.
	if n := len(x.Snapshots); n != 3 || x.Snapshots[1].Set != beforeSetOf("docs") || x.Snapshots[1].Top != x.Snapshots[0].Top || len(x.Snapshots[2].Folders) != 0 {
		t.Fatalf("%d snapshots after the bucket was deleted, want the one before, what it held before a removal and the one that says so", n)
	}
	rep, err = restore.Restore(ctx, r.e, &x.Snapshots[0], nil, t.TempDir(), restore.Options{})
	if err != nil || rep.Files != int64(len(files)) {
		t.Fatalf("restore of the snapshot before the delete: %+v %v", rep, err)
	}
	// Made again, it is another bucket, and the one before stays in the
	// history.
	r4.must(r4.do("PUT", "/docs", nil, nil, nil), 200)
	r4.put("docs", "again", []byte("again"))
	r4.stop()
	r5 := start(t, r.e, r.dir, nil)
	if got := fmt.Sprint(r5.keys("docs", "", 10)); got != "[again]" {
		t.Fatalf("a bucket made again holds %s", got)
	}
}

// A fold writes its listings beside the changes that go on: one that
// takes no key away does not wait for it, what was changed meanwhile
// stays in the root's tail, and both are there after a restart. A change
// that takes a key away waits (TestARemovalWhileAFoldIsAtWork).
func TestChangesGoOnDuringAFold(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	ge := &gated{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ge.Fake, "", func(c *Config) { c.Engine = ge })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	want := map[string][]byte{}
	for i := 0; i < 30; i++ {
		k := fmt.Sprintf("f%d/k%02d", i%3, i)
		want[k] = random(100+i, uint64(i))
		r.put("bkt", k, want[k])
	}
	arrived, open := ge.arm()
	folded := make(chan error, 1)
	go func() { folded <- r.g.Fold(ctx) }()
	<-arrived // the fold is at its first listing, and stays there
	for i := 0; i < 20; i++ {
		k := fmt.Sprintf("during/k%02d", i)
		want[k] = random(50+i, uint64(100+i))
		r.put("bkt", k, want[k])
	}
	if got := r.keys("bkt", "", 1000); len(got) != len(want) {
		t.Fatalf("%d keys during the fold, want %d", len(got), len(want))
	}
	select {
	case err := <-folded:
		t.Fatalf("the fold ended while its listing waited: %v", err)
	default:
	}
	if st := r.g.Stats(); st.DuringFold != 20 || st.Folds != 1 { // the one fold is the one that made the bucket
		t.Fatalf("%d changes written during the fold, %d folds done", st.DuringFold, st.Folds)
	}
	open()
	if err := <-folded; err != nil {
		t.Fatal(err)
	}
	// The index holds the thirty of before, the root's tail the rest.
	if n := r.waiting(); n != 20 {
		t.Fatalf("%d changes in the root after the fold, want the 20 made meanwhile", n)
	}
	if snap := r.index().Latest(); snap == nil || snap.Files != 30 {
		t.Fatalf("the fold's snapshot: %+v", snap)
	}
	// A key is taken away and another written again: the fifty are
	// folded first, and these two wait in the tail.
	r.must(r.do("DELETE", "/bkt/f0/k00", nil, nil, nil), 204)
	delete(want, "f0/k00")
	want["f1/k01"] = []byte("written again after the fold wrote the old one")
	r.put("bkt", "f1/k01", want["f1/k01"])
	if n, be := r.waiting(), r.befores("bkt"); n != 2 || len(be) != 1 || be[0].Files != 50 {
		t.Fatalf("after a key was taken away: %d changes in the root, entries %+v", n, be)
	}
	same := func(r *rig, when string) {
		t.Helper()
		if got := r.keys("bkt", "", 1000); len(got) != len(want) {
			t.Fatalf("%s: %d keys, want %d", when, len(got), len(want))
		}
		for k, v := range want {
			if got := r.get("bkt", k); !bytes.Equal(got, v) {
				t.Fatalf("%s: %s differs", when, k)
			}
		}
	}
	same(r, "after the fold")
	r.stop()
	r2 := start(t, r.e, r.dir, nil)
	same(r2, "after a restart")
	r2.fold()
	if r2.note() != "" {
		t.Fatal("the second fold left changes in the root")
	}
	if snap := r2.index().Latest(); snap.Files != int64(len(want)) {
		t.Fatalf("the second fold's snapshot holds %d files, want %d", snap.Files, len(want))
	}
	r2.stop()
	same(start(t, r.e, r.dir, nil), "from the snapshot")
}

// The tail is kept short by folds in the background, whoever writes, and
// nothing is lost on the way.
func TestTheTailStaysShort(t *testing.T) {
	const soft, hard = 2 << 10, 4 << 10
	r := start(t, nil, "", func(c *Config) { c.SoftTail, c.HardTail = soft, hard })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	const writers, each = 4, 60
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		go func() {
			for i := 0; i < each; i++ {
				k := fmt.Sprintf("/bkt/w%d/d%d/k%03d", w, i%5, i)
				if rp := r.do("PUT", k, nil, nil, random(120+i, uint64(w*1000+i))); rp.Status != 200 {
					errs <- fmt.Errorf("%s: %d %s", k, rp.Status, rp.Body)
					return
				}
			}
			errs <- nil
		}()
	}
	for w := 0; w < writers; w++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	st := r.g.Stats()
	// The hard limit is never passed: a group of changes that would pass
	// it is split, and the rest waits for the fold.
	if st.Folds < 2 || st.NoteMax > hard {
		t.Fatalf("folds %d, longest note %d of %d", st.Folds, st.NoteMax, hard)
	}
	t.Logf("%d changes in %d roots, %d folds, longest note %d bytes, %d writes waited for a fold", st.Records, st.Commits, st.Folds, st.NoteMax, st.Waits)
	r.stop()
	r2 := start(t, r.e, r.dir, nil)
	if got := r2.keys("bkt", "", 1000); len(got) != writers*each {
		t.Fatalf("%d keys after folds and a restart", len(got))
	}
	if !bytes.Equal(r2.get("bkt", "w2/d3/k003"), random(123, 2003)) {
		t.Fatal("an object differs")
	}
}

// A backup run and a bucket share the root through the head: the index
// keeps the bucket's snapshots and the run's, and the root the tail, also
// on a run of the agent that has the S3 interface off.
func TestABackupAndABucketShareTheRoot(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "one", random(400<<10, 5))
	r.fold()
	r.put("bkt", "two", random(500<<10, 6))

	db, err := localdb.Open(t.TempDir(), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "file.txt"), []byte("a file of a backup set"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(h *head.Head) {
		t.Helper()
		if _, err := backup.Run(ctx, backup.Config{Engine: r.e, DB: db, Member: m, Device: d, Set: backup.Set{Name: "home", Folders: []string{src}}, Head: h}); err != nil {
			t.Fatal(err)
		}
	}
	run(r.h)
	if r.waiting() != 1 {
		t.Fatalf("a backup run left %d changes in the root, want the one that waited", r.waiting())
	}
	r.put("bkt", "three", []byte("3"))
	r.fold()
	time.Sleep(1100 * time.Millisecond) // a run is named by its second
	run(r.h)
	r.put("bkt", "four", []byte("4"))
	r.stop()
	if sets := r.sets(); sets["home"] != 2 || sets["s3:bkt"] != 1 {
		t.Fatalf("snapshots by set: %v (a bucket keeps its newest of an hour)", sets)
	}
	// The agent runs with the S3 interface off: its backup goes through a
	// head that keeps no tail, and the note the root has stays.
	time.Sleep(1100 * time.Millisecond)
	run(head.New(head.Config{Engine: r.e, Member: m, Device: d}))
	if sets := r.sets(); sets["home"] != 3 || r.waiting() != 1 {
		t.Fatalf("after a run without the S3 interface: %v, %d changes in the root", sets, r.waiting())
	}
	r2 := start(t, r.e, r.dir, nil)
	if got := r2.keys("bkt", "", 100); fmt.Sprint(got) != "[four one three two]" {
		t.Fatalf("keys after the backups: %v", got)
	}
}

// A multipart upload goes on after a restart, from the root's tail and,
// once a fold took it out of the tail, from the tree the fold wrote. The
// cleanup keeps its parts either way.
func TestMultipart(t *testing.T) {
	ctx := context.Background()
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	var init struct{ UploadId string }
	rp := r.must(r.do("POST", "/bkt/big/file.bin", url.Values{"uploads": {""}}, map[string]string{"X-Amz-Meta-Mtime": "1650000000", "Content-Type": "application/x-test"}, nil), 200)
	if err := xml.Unmarshal(rp.Body, &init); err != nil || init.UploadId == "" {
		t.Fatalf("no upload id: %s", rp.Body)
	}
	id := url.Values{"uploadId": {init.UploadId}}
	parts := [][]byte{random(1<<20+100, 11), random(2<<20, 12), random(77, 13)}
	var done strings.Builder
	done.WriteString("<CompleteMultipartUpload>")
	whole := md5.New()
	var all []byte
	sendPart := func(r *rig, i int) {
		t.Helper()
		rp := r.must(r.do("PUT", "/bkt/big/file.bin", url.Values{"uploadId": {init.UploadId}, "partNumber": {fmt.Sprint(i + 1)}}, nil, parts[i]), 200)
		fmt.Fprintf(&done, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, rp.Header.Get("ETag"))
		whole.Write(md5sum(parts[i]))
		all = append(all, parts[i]...)
	}
	listed := func(r *rig, want int, when string) {
		t.Helper()
		if rp := r.must(r.do("GET", "/bkt/big/file.bin", id, nil, nil), 200); strings.Count(string(rp.Body), "<Part>") != want {
			t.Fatalf("%s: parts listed: %s", when, rp.Body)
		}
	}
	sendPart(r, 0)
	r.must(r.do("HEAD", "/bkt/big/file.bin", nil, nil, nil), 404)
	// From the tail.
	r.stop()
	r = start(t, r.e, r.dir, nil)
	listed(r, 1, "from the tail")
	sendPart(r, 1)
	// A fold takes the upload out of the tail and into a tree.
	r.fold()
	if sets := r.sets(); r.note() != "" || sets["s3:.uploads"] != 1 {
		t.Fatalf("after a fold with an upload in progress: note %q, sets %v", r.note(), sets)
	}
	sweep(t, r.e)
	r.stop()
	r = start(t, r.e, r.dir, nil)
	listed(r, 2, "from the tree")
	r.g.mu.Lock()
	var held []string
	for _, p := range r.g.uploads[init.UploadId].Parts {
		held = append(held, p.Caps...)
	}
	r.g.mu.Unlock()
	if len(held) != 4 { // 1 MiB + 100 bytes in two chunks, 2 MiB in two
		t.Fatalf("%d chunks held for two parts", len(held))
	}
	for _, c := range held {
		if r.e.Tombstoned(mustCap(t, c)) {
			t.Fatal("the cleanup took a part of an upload in progress")
		}
	}
	if rp := r.must(r.do("GET", "/bkt", url.Values{"uploads": {""}}, nil, nil), 200); strings.Count(string(rp.Body), "<Upload>") != 1 {
		t.Fatalf("uploads listed: %s", rp.Body)
	}
	sendPart(r, 2)
	done.WriteString("</CompleteMultipartUpload>")
	rp = r.must(r.do("POST", "/bkt/big/file.bin", id, nil, []byte(done.String())), 200)
	want := fmt.Sprintf("%s-3", hex.EncodeToString(whole.Sum(nil)))
	if !strings.Contains(string(rp.Body), want) {
		t.Fatalf("ETag of the whole: %s, want %s", rp.Body, want)
	}
	if !bytes.Equal(r.get("bkt", "big/file.bin"), all) {
		t.Fatal("the object is not its parts in order")
	}
	rp = r.must(r.do("GET", "/bkt/big/file.bin", nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", 1<<20+50, 3<<20+120)}, nil), 206)
	if !bytes.Equal(rp.Body, all[1<<20+50:3<<20+121]) {
		t.Fatal("a range across parts differs")
	}
	if rp := r.do("HEAD", "/bkt/big/file.bin", nil, nil, nil); rp.Header.Get("X-Amz-Meta-Mtime") != "1650000000" || rp.Header.Get("Content-Type") != "application/x-test" {
		t.Fatalf("metadata of the upload: %v", rp.Header)
	}
	r.must(r.do("POST", "/bkt/big/file.bin", id, nil, []byte(done.String())), 404)
	// The upload is over: the next fold drops its tree, and the restore
	// there is reads parts of any size as a file's chunks.
	r.fold()
	if sets := r.sets(); sets["s3:.uploads"] != 0 || sets["s3:bkt"] != 1 {
		t.Fatalf("after the upload was completed: %v", sets)
	}
	sweep(t, r.e)
	to := t.TempDir()
	rep, err := restore.Restore(ctx, r.e, r.index().Latest(), nil, to, restore.Options{})
	if err != nil || len(rep.Exceptions) != 0 {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	if got, _ := os.ReadFile(filepath.Join(to, "bkt", "big", "file.bin")); !bytes.Equal(got, all) {
		t.Fatal("the restored file is not the object")
	}
	if fi, _ := os.Stat(filepath.Join(to, "bkt", "big", "file.bin")); fi.ModTime().Unix() != 1650000000 {
		t.Fatalf("restored with the time %v, want the one the client named", fi.ModTime())
	}

	// An upload given up leaves nothing.
	rp = r.must(r.do("POST", "/bkt/other", url.Values{"uploads": {""}}, nil, nil), 200)
	_ = xml.Unmarshal(rp.Body, &init)
	r.must(r.do("PUT", "/bkt/other", url.Values{"uploadId": {init.UploadId}, "partNumber": {"1"}}, nil, random(5000, 14)), 200)
	r.fold()
	if sets := r.sets(); sets["s3:.uploads"] != 1 {
		t.Fatalf("an upload in progress: %v", sets)
	}
	r.must(r.do("DELETE", "/bkt/other", url.Values{"uploadId": {init.UploadId}}, nil, nil), 204)
	r.must(r.do("PUT", "/bkt/other", url.Values{"uploadId": {init.UploadId}, "partNumber": {"2"}}, nil, random(10, 15)), 404)
	r.fold()
	if sets := r.sets(); sets["s3:.uploads"] != 0 || r.note() != "" {
		t.Fatalf("after the upload was given up: %v, note %q", sets, r.note())
	}
}

func mustCap(t *testing.T, s string) object.ReadCap {
	t.Helper()
	rc, err := object.ParseReadCap(s)
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// Only the folders in use are in memory: the rest is read when asked for,
// from the device's disk, and from the network when the disk has it not.
func TestListingsOnDemand(t *testing.T) {
	r := start(t, nil, "", func(c *Config) { c.MemEntries = 40 })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	want := map[string][]byte{}
	for i := 0; i < 120; i++ {
		k := fmt.Sprintf("f%02d/k%02d", i%12, i)
		want[k] = random(60+i, uint64(i))
		r.put("bkt", k, want[k])
	}
	r.fold()
	want["f00/extra"] = []byte("extra")
	r.put("bkt", "f00/extra", want["f00/extra"]) // the change after which memory is looked at
	st := r.g.Stats()
	if st.Evicted == 0 || st.FromNetwork != 0 {
		t.Fatalf("%d folders dropped from memory, %d listings from the network", st.Evicted, st.FromNetwork)
	}
	same := func(r *rig, when string) {
		t.Helper()
		if got := r.keys("bkt", "", 1000); len(got) != len(want) {
			t.Fatalf("%s: %d keys, want %d", when, len(got), len(want))
		}
		for k, v := range want {
			if got := r.get("bkt", k); !bytes.Equal(got, v) {
				t.Fatalf("%s: %s differs", when, k)
			}
		}
	}
	same(r, "after folders were dropped")
	if now := r.g.Stats(); now.FromNetwork != 0 || now.FromDisk <= st.FromDisk {
		t.Fatalf("listings read again: %d from the network, %d from the disk", now.FromNetwork, now.FromDisk-st.FromDisk)
	}
	// Changes in folders that were dropped, while readers list and
	// folders go on being dropped.
	stop := make(chan struct{})
	read := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				read <- nil
				return
			default:
			}
			rp := r.do("GET", "/bkt", url.Values{"list-type": {"2"}, "max-keys": {"1000"}}, nil, nil)
			if n := strings.Count(string(rp.Body), "<Key>"); rp.Status != 200 || n < 119 || n > 180 {
				read <- fmt.Errorf("a listing during the changes: %d, %d keys", rp.Status, n)
				return
			}
		}
	}()
	want["f07/k07"] = []byte("written again")
	r.put("bkt", "f07/k07", want["f07/k07"])
	r.must(r.do("DELETE", "/bkt/f05/k05", nil, nil, nil), 204)
	delete(want, "f05/k05")
	for i := 0; i < 50; i++ {
		k := fmt.Sprintf("f%02d/n%02d", (i*5)%12, i)
		want[k] = random(40+i, uint64(500+i))
		r.put("bkt", k, want[k])
		if i%20 == 19 {
			r.fold()
		}
	}
	close(stop)
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	same(r, "after the changes")
	r.fold()
	r.stop()
	// From the disk alone, and from the network alone.
	r2 := start(t, r.e, r.dir, nil)
	same(r2, "after a restart")
	if st := r2.g.Stats(); st.FromNetwork != 0 {
		t.Fatalf("a restart with the listings on the disk read %d from the network", st.FromNetwork)
	}
	r2.stop()
	r3 := start(t, r.e, t.TempDir(), nil)
	same(r3, "without the disk's copies")
	if st := r3.g.Stats(); st.FromNetwork == 0 {
		t.Fatal("a start without the disk's copies read no listing from the network")
	}
}

// A bucket is a pointer to a tree: a copy as of an earlier day and a
// bucket set back are one change, and no object moves.
func TestACopyAndASetBack(t *testing.T) {
	ck := &clock{}
	r := start(t, nil, "", func(c *Config) { c.Now = ck.now })
	a, b, c := random(3000, 1), []byte("b"), random(2000, 3)
	r.must(r.do("PUT", "/live", nil, nil, nil), 200)
	r.put("live", "a", a)
	r.put("live", "dir/b", b)
	r.fold()
	ck.add(2 * time.Hour)
	r.put("live", "c", c)
	r.must(r.do("DELETE", "/live/a", nil, nil, nil), 204)
	r.fold()
	x := r.index()
	// Between them is what the bucket held before a was taken away.
	if len(x.Snapshots) != 3 || x.Snapshots[1].Set != beforeSetOf("live") || x.Snapshots[1].Files != 3 {
		t.Fatalf("%d snapshots, want one of each hour and what the bucket held before a key was taken away", len(x.Snapshots))
	}
	first, second := x.Snapshots[0].ID, x.Snapshots[2].ID
	puts := r.e.Puts

	point := func(name, from, at string, replace bool) int {
		return r.point(name, PointFrom{Bucket: from, At: at, Replace: replace})
	}
	keys := func(r *rig, bucket, want string) {
		t.Helper()
		if got := fmt.Sprint(r.keys(bucket, "", 100)); got != want {
			t.Fatalf("%s: keys %s, want %s", bucket, got, want)
		}
	}
	// A copy as of the first snapshot, under another name.
	mustBe(t, point("copy", "live", first, false), 200)
	if r.e.Puts != puts {
		t.Fatalf("a copy of a bucket stored %d objects", r.e.Puts-puts)
	}
	keys(r, "copy", "[a dir/b]")
	if !bytes.Equal(r.get("copy", "a"), a) {
		t.Fatal("the copy's object differs")
	}
	r.put("copy", "d", []byte("d"))
	keys(r, "live", "[c dir/b]")
	// The bucket set back.
	mustBe(t, point("live", "live", first, false), 409)
	mustBe(t, point("other", "live", "2020-01-01T00:00:00.000Z", false), 404)
	mustBe(t, point("other", "nobucket", "", false), 404)
	mustBe(t, point("live", "live", first, true), 200)
	keys(r, "live", "[a dir/b]")
	// A copy as it is now, changes that wait included.
	mustBe(t, point("now", "copy", "", false), 200)
	keys(r, "now", "[a d dir/b]")
	// What the bucket was just before it was set back is kept, though it
	// is of the same hour as what the bucket is now: under a set of its
	// own, which is not a bucket.
	if sets := r.sets(); sets["s3:.kept.live"] != 1 || sets["s3:live"] != 2 {
		t.Fatalf("after the bucket was set back: %v", sets)
	}
	r.must(r.do("HEAD", "/.kept.live", nil, nil, nil), 404)
	mustBe(t, point("was", "live", second, false), 200)
	keys(r, "was", "[c dir/b]")
	mustBe(t, r.point("was", PointFrom{Bucket: "was", At: second, Replace: true}), 404) // not a state of that bucket
	if e := r.g.commit(context.Background(), record{Op: opRemove, Bucket: "was"}); e == nil || e.Code != "BucketNotEmpty" {
		t.Fatalf("a bucket with keys was deleted: %v", e)
	}
	r.put("live", "e", []byte("e"))

	all := func(r *rig, when string) {
		t.Helper()
		keys(r, "live", "[a dir/b e]")
		keys(r, "copy", "[a d dir/b]")
		keys(r, "now", "[a d dir/b]")
		if !bytes.Equal(r.get("live", "a"), a) || !bytes.Equal(r.get("now", "dir/b"), b) {
			t.Fatalf("%s: an object differs", when)
		}
	}
	all(r, "at once")
	sweep(t, r.e)
	r.stop()
	r2 := start(t, r.e, r.dir, func(c *Config) { c.Now = ck.now })
	all(r2, "from the tail")
	r2.fold()
	sweep(t, r.e)
	for _, rc := range r2.capsAt("live", "a") {
		if r.e.Tombstoned(rc) {
			t.Fatal("the cleanup took an object two buckets name")
		}
	}
	r2.stop()
	r3 := start(t, r.e, r.dir, func(c *Config) { c.Now = ck.now })
	all(r3, "from the snapshots")
	// The kept state goes after the bucket's history days, as the last
	// state of a day does.
	history := func() int {
		n := 0
		for _, s := range r3.index().Snapshots {
			if s.Set == "s3:.kept.live" {
				n++
			}
		}
		return n
	}
	ck.add(6 * 24 * time.Hour)
	r3.put("live", "f", []byte("f"))
	r3.fold()
	if history() != 1 {
		t.Fatal("what a set-back replaced was dropped before its days")
	}
	ck.add(2 * 24 * time.Hour)
	r3.put("live", "g", []byte("g"))
	r3.fold()
	if history() != 0 {
		t.Fatal("what a set-back replaced was kept past its days")
	}
}

func mustBe(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("status %d, want %d", got, want)
	}
}

// A bucket goes on from another device of the member: the new device
// points a bucket of its own at the lost one's newest snapshot and takes
// the changes that device's root still carried.
func TestABucketIsTakenOver(t *testing.T) {
	ctx := context.Background()
	m, _ := ids()
	r := start(t, nil, "", nil)
	a, c := random(3000, 1), random(2000, 3)
	r.must(r.do("PUT", "/live", nil, nil, nil), 200)
	r.put("live", "a", a)
	r.put("live", "dir/b", []byte("b"))
	r.fold()
	r.put("live", "c", c) // told OK, in the root's tail only
	r.must(r.do("DELETE", "/live/dir/b", nil, nil, nil), 204)
	r.stop()

	// The device is lost; another of the member's starts with nothing.
	var lost identity.Key
	lost[0] = 9
	r.e.HandOver(lost)
	r2 := start(t, r.e, t.TempDir(), nil)
	r2.must(r2.do("HEAD", "/live", nil, nil, nil), 404)
	mustBe(t, r2.point("live", PointFrom{Device: m, Bucket: "live"}), 404) // no device of the member
	mustBe(t, r2.point("live", PointFrom{Device: lost, Bucket: "other"}), 404)
	mustBe(t, r2.point("live", PointFrom{Device: lost, Bucket: "live"}), 200)
	// It is folded before it is answered: this device's index names the
	// bucket, with what the lost device's root carried, and nothing waits.
	// Among the changes was a key taken away: what the bucket held before
	// that is this device's too.
	if x := r2.index(); len(x.Snapshots) != 2 || x.Snapshots[0].Set != beforeSetOf("live") || x.Snapshots[0].Files != 3 ||
		x.Snapshots[1].Set != "s3:live" || x.Snapshots[1].Files != 2 || r2.note() != "" {
		t.Fatalf("after the taking over: %+v, note %q", x.Snapshots, r2.note())
	}
	same := func(r *rig, when string) {
		t.Helper()
		if got := fmt.Sprint(r.keys("live", "", 100)); got != "[a c]" {
			t.Fatalf("%s: keys %s", when, got)
		}
		if !bytes.Equal(r.get("live", "a"), a) || !bytes.Equal(r.get("live", "c"), c) {
			t.Fatalf("%s: an object differs", when)
		}
	}
	same(r2, "taken over")
	r2.put("live", "d", []byte("d"))
	// The lost device's root goes; the bucket is whole without it.
	r2.fold()
	r.e.DropRoot(lost)
	sweep(t, r.e)
	for _, k := range []string{"a", "c"} {
		for _, rc := range r2.capsAt("live", k) {
			if r.e.Tombstoned(rc) {
				t.Fatalf("the cleanup took %s after the lost device's root went", k)
			}
		}
	}
	to := t.TempDir()
	rep, err := restore.Restore(ctx, r.e, r2.index().Latest(), nil, to, restore.Options{})
	if err != nil || len(rep.Exceptions) != 0 || rep.Files != 3 {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	if got, _ := os.ReadFile(filepath.Join(to, "live", "c")); !bytes.Equal(got, c) {
		t.Fatal("the restored file is not the object the lost device was told OK for")
	}
}

// A conversion rewrites a bucket's snapshot through the head: the tail
// stays in the root, a fold made on the old tree is given up, and the
// gateway goes on from the new tree with the changes that waited.
func TestAConversionRewritesABucket(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	ge := &gated{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ge.Fake, "", func(c *Config) { c.Engine = ge })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	one := random(3000, 1)
	r.put("bkt", "one", one)
	r.put("bkt", "dir/two", []byte("two"))
	r.fold()
	r.put("bkt", "late", []byte("late")) // waits in the tail

	// The conversion's work: every listing of the snapshot written anew.
	// Here the new ones differ by a mark on each file.
	const mark = 0o640
	old := r.index().Latest().Top
	var convert func(capStr string) string
	convert = func(capStr string) string {
		dl, err := r.g.listing(ctx, capStr, true)
		if err != nil {
			t.Fatal(err)
		}
		entries := append([]snapshot.Entry(nil), dl.Entries...)
		for i := range entries {
			if entries[i].Kind == snapshot.KindDir {
				entries[i].Cap = convert(entries[i].Cap)
			} else {
				entries[i].Mode = mark
			}
		}
		b, err := snapshot.NewBucketDirectory(entries).Encode()
		if err != nil {
			t.Fatal(err)
		}
		rc, err := r.e.Put(ctx, bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return rc.String()
	}
	converted := convert(old)

	// A fold is at its first listing when the conversion publishes.
	arrived, open := ge.arm()
	folded := make(chan error, 1)
	go func() { folded <- r.g.Fold(ctx) }()
	<-arrived
	if _, err := r.h.Publish(ctx, func(x *snapshot.Index) error {
		for i := range x.Snapshots {
			if x.Snapshots[i].Top == old {
				x.Snapshots[i].Top = converted
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r.waiting() != 1 {
		t.Fatalf("the conversion's root carries %d changes, want the one that waited", r.waiting())
	}
	open()
	if err := <-folded; !errors.Is(err, errStale) {
		t.Fatalf("a fold made on the tree before the conversion: %v", err)
	}
	if got := r.index().Latest().Top; got != converted {
		t.Fatal("the fold wrote a snapshot over the conversion's")
	}
	// The next change is made to the new tree.
	r.put("bkt", "after", []byte("after"))
	marked := func(r *rig, when string) {
		t.Helper()
		if got := fmt.Sprint(r.keys("bkt", "", 100)); got != "[after dir/two late one]" {
			t.Fatalf("%s: keys %s", when, got)
		}
		if !bytes.Equal(r.get("bkt", "one"), one) {
			t.Fatalf("%s: an object differs", when)
		}
		for _, k := range []string{"one", "dir/two"} {
			n, err := r.g.find(ctx, r.g.bucket("bkt"), strings.Split(k, "/"))
			if err != nil || n == nil || n.e.Mode != mark {
				t.Fatalf("%s: %s is not the converted tree's (%v)", when, k, err)
			}
		}
	}
	marked(r, "after the conversion")
	if st := r.g.Stats(); st.Aborts != 1 {
		t.Fatalf("%d folds given up", st.Aborts)
	}
	r.fold()
	if r.note() != "" {
		t.Fatal("the fold after the conversion left changes in the root")
	}
	r.stop()
	marked(start(t, r.e, r.dir, nil), "after a restart")
}

// The restore test of buckets: objects are read back in key order from
// where the last pass stopped, through the listings as the servers hold
// them, and what does not come back as stored is named.
func TestBucketsAreReadBack(t *testing.T) {
	ctx := context.Background()
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "a/1", []byte("inline"))
	r.put("bkt", "a/2", random(5000, 2))
	r.put("bkt", "b/3", random(3<<20+17, 3)) // four chunks
	r.put("bkt", "c", random(700, 4))
	r.fold()
	pass := func(min int) *ReadBackReport {
		t.Helper()
		rep, err := r.g.ReadBack(ctx, 0, min)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	before := r.g.Stats().FromNetwork
	if rep := pass(2); rep.Objects != 2 || rep.OK != 2 || rep.Bytes != 5006 || len(rep.Failed) != 0 {
		t.Fatalf("first pass: %+v", rep)
	}
	if r.g.Stats().FromNetwork == before {
		t.Fatal("the read-back took its listings from the disk")
	}
	if rep := pass(2); rep.Objects != 2 || rep.OK != 2 || rep.Bytes != 3<<20+17+700 {
		t.Fatalf("second pass: %+v", rep)
	}
	// After the last key, the first again; and an object the servers lost.
	r.e.Purge(r.capsAt("bkt", "a/2")[0])
	if rep := pass(2); rep.Objects != 2 || rep.OK != 1 || len(rep.Failed) != 1 || !strings.HasPrefix(rep.Failed[0], "bkt/a/2: ") {
		t.Fatalf("third pass: %+v", rep)
	}
	// Bytes that are not the ones the client stored.
	wrong := entryOf(nil, []byte("not what the tag says"), 21, &meta{ETag: strings.Repeat("0", 32)}, 0)
	if e := r.g.commit(ctx, record{Op: opPut, Bucket: "bkt", Key: "d", Entry: wrong}); e != nil {
		t.Fatal(e)
	}
	r.fold()
	// The pass goes on from where the third stopped, to the last key.
	rep := pass(100)
	if rep.Objects != 3 || rep.OK != 2 || len(rep.Failed) != 1 || !strings.HasPrefix(rep.Failed[0], "bkt/d: the bytes are not the ones the client stored") {
		t.Fatalf("the rest of the keys: %+v", rep)
	}
	if rep := pass(100); rep.Objects != 5 || rep.OK != 3 || len(rep.Failed) != 2 {
		t.Fatalf("a whole pass: %+v", rep)
	}
}

// An object nobody gave what S3 knows of one still has an ETag and a
// time.
func TestAnObjectWithoutItsOwnWords(t *testing.T) {
	if m := metaOf(&snapshot.Entry{Kind: snapshot.KindFile, Mtime: 5, Cap: "x"}); m.Modified != 5 || !strings.HasSuffix(m.ETag, "-0") {
		t.Fatalf("what S3 says of a file nobody gave any of it: %+v", m)
	}
}

// A root whose note is not a tail of this version is not written over:
// the interface does not come up, and a backup run still carries the
// note.
func TestANoteInAnotherFormIsNotWrittenOver(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	for _, note := range []string{"s3t2:AAAA", "what another tool keeps here", tail.Prefix + "!!!"} {
		e := engine.NewFake(m, d, 2, 4)
		if _, err := e.PutRoot(ctx, engine.Root{Note: note}); err != nil {
			t.Fatal(err)
		}
		r := start(t, e, "", nil)
		if rp := r.do("PUT", "/bkt", nil, nil, nil); rp.Status != 503 {
			t.Fatalf("over the note %q a bucket was made: %d %s", note, rp.Status, rp.Body)
		}
		if rp := r.do("GET", "/", nil, nil, nil); rp.Status != 503 {
			t.Fatalf("over the note %q the buckets were listed: %d", note, rp.Status)
		}
		if got := r.note(); got != note {
			t.Fatalf("the note %q became %q", note, got)
		}
		// The head is not held, and what publishes through it carries the
		// note unread.
		if _, err := r.h.Publish(ctx, func(x *snapshot.Index) error {
			x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "a backup run", Set: "home", Top: "top"})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if got := r.note(); got != note || len(r.index().Snapshots) != 1 {
			t.Fatalf("after a backup run the note %q is %q", note, got)
		}
		r.stop()
	}
}

// The cleanup counts what only the tail names, and stops at a note it
// cannot read.
func TestTheCleanupCountsTheTail(t *testing.T) {
	ctx := context.Background()
	m, _ := ids()
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	r.put("bkt", "folded", random(4000, 1))
	r.fold()
	r.put("bkt", "waits", random(5000, 2))
	rc := r.capsAt("bkt", "waits")[0]
	sweep(t, r.e)
	if r.e.Tombstoned(rc) {
		t.Fatal("the cleanup took an object the tail names")
	}
	// A note that does not decode stops the cleanup: nothing is deleted
	// on a reading of the roots that is not whole.
	var other identity.Key
	other[0] = 7
	r.e.AddRoot(other, engine.Root{Note: tail.Prefix + "!!!"})
	if _, err := cleanup.Run(ctx, cleanup.Config{Grid: r.e, Member: m, Force: true}); !errors.Is(err, cleanup.ErrUnreadable) {
		t.Fatalf("a cleanup over a note that does not decode: %v", err)
	}
}
