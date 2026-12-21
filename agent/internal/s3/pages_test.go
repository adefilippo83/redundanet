package s3

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// paged makes a gateway write its folders in pages, and whole makes it
// write each as one listing, whatever REDUNDANET_TEST_PAGES says.
func paged(c *Config) { c.Pages = true }
func whole(c *Config) { c.Pages = false }

// smallPages makes a page a few names long while a test runs, so that a
// folder of a few hundred keys is pages under pages under pages.
func smallPages(t *testing.T) { t.Cleanup(snapshot.SetPageSize(2, 8)) }

// raw is one listing as the servers hold it: a listing of pages is not
// read through.
func (r *rig) raw(capStr string) *snapshot.Directory {
	r.t.Helper()
	rc, err := object.ParseReadCap(capStr)
	if err != nil {
		r.t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := r.e.Get(context.Background(), rc, &buf, nil); err != nil {
		r.t.Fatal(err)
	}
	d, err := snapshot.DecodeDirectory(buf.Bytes())
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// folderCap is what stands for a folder in a bucket's newest snapshot.
func (r *rig) folderCap(bucket string, path ...string) string {
	r.t.Helper()
	snap := r.index().LatestOf(snapshot.BucketSetPrefix + bucket)
	if snap == nil {
		r.t.Fatalf("no snapshot of %s", bucket)
	}
	e, _, err := restore.Browse(context.Background(), r.e, snap, append([]string{bucket}, path...))
	if err != nil {
		r.t.Fatal(err)
	}
	return e.Cap
}

// storedAs is every listing a folder is stored as: its own, and below a
// listing of pages every page.
func (r *rig) storedAs(capStr string) []string {
	r.t.Helper()
	out := []string{capStr}
	if d := r.raw(capStr); d.Version == snapshot.PageEntryVersion {
		for _, e := range d.Entries {
			out = append(out, r.storedAs(e.Cap)...)
		}
	}
	return out
}

func TestAFolderInPages(t *testing.T) {
	ctx := context.Background()
	smallPages(t)
	r := start(t, nil, "", paged)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	want := map[string][]byte{}
	put := func(r *rig, k string, v []byte) {
		want[k] = v
		r.put("bkt", k, v)
	}
	for i := 0; i < 240; i++ {
		put(r, fmt.Sprintf("big/k%03d", i), random(40+i, uint64(i)))
		if i%40 == 39 {
			r.fold() // as a tool sends a folder: in order, folded on the way
		}
	}
	put(r, "small/a", []byte("a"))
	put(r, "top", random(3000, 7))
	r.fold()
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
	same(r, "written")
	// The folder with many names is a listing of pages, every page
	// packed. The one with few is the listing it always was.
	big := r.folderCap("bkt", "big")
	if d := r.raw(big); d.Version != snapshot.PageEntryVersion {
		t.Fatalf("a folder of 240 keys is one listing of version %d", d.Version)
	}
	if as := r.storedAs(big); len(as) < 40 {
		t.Fatalf("a folder of 240 keys is stored as %d listings", len(as))
	}
	if d := r.raw(r.folderCap("bkt", "small")); d.Version != snapshot.BucketEntryVersion || len(d.Entries) != 1 {
		t.Fatalf("a folder of one key: version %d, %d entries", d.Version, len(d.Entries))
	}

	// Keys that go, one that is written again and one that comes.
	for i := 100; i < 120; i++ {
		k := fmt.Sprintf("big/k%03d", i)
		r.must(r.do("DELETE", "/bkt/"+k, nil, nil, nil), 204)
		delete(want, k)
	}
	put(r, "big/k050", []byte("written again"))
	put(r, "big/k999", []byte("the last"))
	r.fold()
	same(r, "changed")
	// One key more: the fold stores the page it is in, the listings of
	// pages above it and the two listings above the folder, and finds
	// the other pages stored.
	before := r.g.Stats()
	put(r, "big/k150a", []byte("one more"))
	r.fold()
	after := r.g.Stats()
	if sent, kept := after.Listings-before.Listings, after.Kept-before.Kept; sent > 9 || kept < 30 {
		t.Fatalf("one key more: %d listings stored and %d found stored", sent, kept)
	}
	big = r.folderCap("bkt", "big")
	listings := r.storedAs(big)
	r.stop()

	// From the disk alone, and from the network alone.
	r2 := start(t, r.e, r.dir, paged)
	same(r2, "after a restart")
	if st := r2.g.Stats(); st.FromNetwork != 0 {
		t.Fatalf("a restart with the listings on the disk read %d from the network", st.FromNetwork)
	}
	r2.stop()
	r3 := start(t, r.e, t.TempDir(), paged)
	same(r3, "without the disk's copies")
	if st := r3.g.Stats(); st.FromNetwork < len(listings) {
		t.Fatalf("a start without the disk's copies read %d listings from the network of the %d the folder is stored as", st.FromNetwork, len(listings))
	}

	// The cleanup takes none of the listings the folder is stored as.
	sweep(t, r.e)
	for _, c := range listings {
		if rc, err := object.ParseReadCap(c); err != nil || r.e.Tombstoned(rc) {
			t.Fatalf("the cleanup took a listing the folder is stored as (%v)", err)
		}
	}
	// The restore there is gives every key back as a file.
	to := t.TempDir()
	rep, err := restore.Restore(ctx, r.e, r3.index().LatestOf("s3:bkt"), nil, to, restore.Options{})
	if err != nil || len(rep.Exceptions) != 0 || rep.Files != int64(len(want)) {
		t.Fatalf("restore: %d files of %d, %v, %v", rep.Files, len(want), rep.Exceptions, err)
	}
	for _, k := range []string{"big/k000", "big/k050", "big/k239", "big/k999", "top"} {
		if got, _ := os.ReadFile(filepath.Join(to, "bkt", filepath.FromSlash(k))); !bytes.Equal(got, want[k]) {
			t.Fatalf("the restored %s is not the object", k)
		}
	}
	r3.stop()

	// A gateway that writes no pages reads them, and stores the folder
	// as one listing again at its first change to it.
	r4 := start(t, r.e, t.TempDir(), whole)
	same(r4, "read by a gateway that writes no pages")
	put(r4, "big/k998", []byte("before the last"))
	r4.fold()
	if d := r4.raw(r4.folderCap("bkt", "big")); d.Version != snapshot.BucketEntryVersion || len(d.Entries) != 223 {
		t.Fatalf("stored without pages: version %d, %d entries", d.Version, len(d.Entries))
	}
	same(r4, "stored whole again")
}

// A page that the servers do not give is the folder that does not list:
// no key of it is answered as missing, and the other folders are served.
func TestAPageThatDoesNotRead(t *testing.T) {
	smallPages(t)
	r := start(t, nil, "", paged)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	for i := 0; i < 60; i++ {
		r.put("bkt", fmt.Sprintf("big/k%02d", i), []byte{byte(i)})
	}
	r.put("bkt", "other/a", []byte("a"))
	r.fold()
	if rep, err := r.g.ReadBack(context.Background(), 0, 1000); err != nil || rep.Objects != 61 || rep.OK != 61 || len(rep.Failed) != 0 {
		t.Fatalf("the read-back of a folder in pages: %+v %v", rep, err)
	}
	listings := r.storedAs(r.folderCap("bkt", "big"))
	if len(listings) < 10 {
		t.Fatalf("the folder is stored as %d listings", len(listings))
	}
	lost, err := object.ParseReadCap(listings[len(listings)-1]) // a page of entries
	if err != nil {
		t.Fatal(err)
	}
	r.stop()
	r.e.Purge(lost)

	r2 := start(t, r.e, t.TempDir(), paged)
	if got := fmt.Sprint(r2.keys("bkt", "other/", 10)); got != "[other/a]" {
		t.Fatalf("the other folder lists %s", got)
	}
	if rp := r2.do("GET", "/bkt/big/k00", nil, nil, nil); rp.Status < 500 {
		t.Fatalf("a key of the folder whose page is gone was answered with %d", rp.Status)
	}
	if rp := r2.do("GET", "/bkt", map[string][]string{"list-type": {"2"}, "prefix": {"big/"}}, nil, nil); rp.Status < 500 {
		t.Fatalf("the folder whose page is gone was listed with %d", rp.Status)
	}
	if rp := r2.do("PUT", "/bkt/big/new", nil, nil, []byte("x")); rp.Status < 500 {
		t.Fatalf("a key was written into the folder whose page is gone: %d", rp.Status)
	}
	// The read-back says the folder's listing did not read, by its path.
	rep, err := r2.g.ReadBack(context.Background(), 0, 1000)
	if err != nil || len(rep.Failed) != 1 || !strings.Contains(rep.Failed[0], "listing of /big") {
		t.Fatalf("the read-back with a page gone: %+v %v", rep, err)
	}
	// A cleanup that cannot read a page deletes nothing: what the page
	// names is not known to be garbage.
	m, _ := ids()
	if rep, err := cleanup.Run(context.Background(), cleanup.Config{Grid: r.e, Member: m, Force: true}); err == nil {
		t.Fatalf("a cleanup went on without a page: %+v", rep)
	}
	for _, c := range listings[:len(listings)-1] {
		if rc, err := object.ParseReadCap(c); err != nil || r.e.Tombstoned(rc) {
			t.Fatalf("a cleanup that could not read a page deleted another (%v)", err)
		}
	}
	// The restore writes the other folder out and names the one it could
	// not list.
	out, err := restore.Restore(context.Background(), r.e, r2.index().LatestOf("s3:bkt"), nil, t.TempDir(), restore.Options{})
	if err != nil || out.Files != 1 || len(out.Exceptions) != 1 || !strings.Contains(out.Exceptions[0], "big") {
		t.Fatalf("the restore with a page gone: %+v %v", out, err)
	}
}

// A bucket in pages is copied, set back and taken over like any other:
// what stands for a folder is one capability either way.
func TestPagesUnderACopyAndATakingOver(t *testing.T) {
	smallPages(t)
	ck := &clock{}
	r := start(t, nil, "", func(c *Config) { c.Pages, c.Now = true, ck.now })
	r.must(r.do("PUT", "/live", nil, nil, nil), 200)
	for i := 0; i < 90; i++ {
		r.put("live", fmt.Sprintf("d/k%02d", i), []byte{byte(i)})
	}
	r.fold()
	state := r.index().LatestOf("s3:live").ID
	ck.add(2 * time.Hour) // a state of an earlier hour is kept
	mustBe(t, r.point("copy", PointFrom{Bucket: "live"}), 200)
	for i := 0; i < 30; i++ {
		r.must(r.do("DELETE", fmt.Sprintf("/live/d/k%02d", i), nil, nil, nil), 204)
	}
	r.put("copy", "d/only-here", []byte("x"))
	r.fold()
	if a, b := len(r.keys("live", "", 1000)), len(r.keys("copy", "", 1000)); a != 60 || b != 91 {
		t.Fatalf("the bucket has %d keys and its copy %d", a, b)
	}
	// Set back to the state before the deletions.
	mustBe(t, r.point("live", PointFrom{Bucket: "live", At: state, Replace: true}), 200)
	if got := len(r.keys("live", "", 1000)); got != 90 {
		t.Fatalf("set back, the bucket has %d keys", got)
	}
	r.put("live", "d/late", []byte("late")) // in the root's tail only
	r.stop()

	// The device is lost; another of the member's takes the bucket over.
	var lost identity.Key
	lost[0] = 9
	r.e.HandOver(lost)
	r2 := start(t, r.e, t.TempDir(), func(c *Config) { c.Pages, c.Now = true, ck.now })
	mustBe(t, r2.point("live", PointFrom{Device: lost, Bucket: "live"}), 200)
	if got := len(r2.keys("live", "", 1000)); got != 91 {
		t.Fatalf("taken over, the bucket has %d keys", got)
	}
	if got := r2.get("live", "d/k89"); !bytes.Equal(got, []byte{89}) {
		t.Fatal("an object of the bucket taken over differs")
	}
	if got := r2.get("live", "d/late"); string(got) != "late" {
		t.Fatal("the change the lost device's root carried is not in the bucket taken over")
	}
	// The lost device's root goes: the pages are this device's now.
	r2.fold()
	listings := r2.storedAs(r2.folderCap("live", "d"))
	r.e.DropRoot(lost)
	sweep(t, r.e)
	for _, c := range listings {
		if rc, err := object.ParseReadCap(c); err != nil || r.e.Tombstoned(rc) {
			t.Fatalf("the cleanup took a page after the lost device's root went (%v)", err)
		}
	}
}

// TestPagesAreWhatAFoldStores is the reason for the pages: a folder that
// a tool fills in order costs, at each fold, the page that grew and not
// the whole folder.
func TestPagesAreWhatAFoldStores(t *testing.T) {
	run := func(change func(*Config)) int64 {
		r := start(t, nil, "", change)
		defer r.stop()
		r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
		for k := 0; k < 500; k++ {
			for f := 0; f < 2; f++ {
				r.put("bkt", fmt.Sprintf("d%d/k%04d.txt", f, k), []byte(fmt.Sprintf("d%d k%04d\n", f, k)))
			}
			if k%25 == 24 {
				r.fold()
			}
		}
		if got := len(r.keys("bkt", "", 2000)); got != 1000 {
			t.Fatalf("%d keys", got)
		}
		return r.g.Stats().ListingBytes
	}
	asOne, inPages := run(whole), run(paged)
	t.Logf("1000 keys in two folders, a fold every 50: %d bytes of listings stored with a folder as one listing, %d in pages", asOne, inPages)
	if inPages*5 > asOne {
		t.Fatalf("the folds stored %d bytes of listings in pages and %d without", inPages, asOne)
	}
}

// The agent tells the interface whether this device writes pages, each
// time it starts: a device that may not stores a folder as one listing
// and reads pages all the same.
func TestTheServiceWritesPagesWhereItMay(t *testing.T) {
	smallPages(t)
	ctx := context.Background()
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	may, asked := true, 0
	s := service(t, e, dir, func(c *ServiceConfig) {
		c.Pages = func() bool { asked++; return may }
	})
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if rp := ask(t, addr, k, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a bucket made: %d %s", rp.Status, rp.Body)
	}
	put := func(addr string, k Keys, from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			if rp := ask(t, addr, k, "PUT", fmt.Sprintf("/bkt/d/k%03d", i), []byte{byte(i)}); rp.Status != 200 {
				t.Fatalf("an object put: %d %s", rp.Status, rp.Body)
			}
		}
	}
	// version is the version of the listing that stands for the folder
	// in the bucket's newest snapshot, and how many names it lists.
	version := func(s *Service, e *engine.Fake) (int, int) {
		t.Helper()
		x, _, err := s.cfg.Head.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		en, whole, err := restore.Browse(ctx, e, x.LatestOf("s3:bkt"), []string{"bkt", "d"})
		if err != nil {
			t.Fatal(err)
		}
		rc, err := object.ParseReadCap(en.Cap)
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := e.Get(ctx, rc, &buf, nil); err != nil {
			t.Fatal(err)
		}
		top, err := snapshot.DecodeDirectory(buf.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		return top.Version, len(whole.Entries)
	}
	put(addr, k, 0, 70)
	if err := s.Off(); err != nil { // turned off, the interface folds what waits
		t.Fatal(err)
	}
	if v, n := version(s, e); v != snapshot.PageEntryVersion || n != 70 || asked != 1 {
		t.Fatalf("where the device may: version %d, %d names, asked %d times", v, n, asked)
	}
	// The same device after it was told it may not: the folder is read
	// from its pages and stored as one listing at the next change to it.
	may = false
	if addr, _, err = s.On("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	put(addr, k, 70, 71)
	if err := s.Off(); err != nil {
		t.Fatal(err)
	}
	if v, n := version(s, e); v != snapshot.BucketEntryVersion || n != 71 || asked != 2 {
		t.Fatalf("where the device may not: version %d, %d names, asked %d times", v, n, asked)
	}
	// And a service that is told nothing writes none.
	e2 := engine.NewFake(m, d, 2, 4)
	s2 := service(t, e2, t.TempDir(), nil)
	addr2, k2, err := s2.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if rp := ask(t, addr2, k2, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a bucket made: %d %s", rp.Status, rp.Body)
	}
	put(addr2, k2, 0, 70)
	if err := s2.Off(); err != nil {
		t.Fatal(err)
	}
	if v, n := version(s2, e2); v != snapshot.BucketEntryVersion || n != 70 {
		t.Fatalf("a service told nothing of pages: version %d, %d names", v, n)
	}
}

// A page that does not read stops a request, a fold and the restore
// test's pass, and what the log and the fold's error say of it names no
// bucket and no key: a page is called by its number.
func TestTheLogNamesNoKeyOfAFolderInPages(t *testing.T) {
	smallPages(t)
	ctx := context.Background()
	const bucket, folder, name = "zebra-vault", "giraffe-folder", "heron-object"
	out := &written{}
	lg := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	logged := func(c *Config) { c.Pages, c.Log = true, lg }
	r := start(t, nil, "", logged)
	r.must(r.do("PUT", "/"+bucket, nil, nil, nil), 200)
	for i := 0; i < 60; i++ {
		r.put(bucket, fmt.Sprintf("%s/%s-%02d", folder, name, i), []byte{byte(i)})
	}
	r.fold()
	listings := r.storedAs(r.folderCap(bucket, folder))
	r.put(bucket, folder+"/"+name+"-late", []byte("late")) // told OK, in the root's tail only
	r.stop()
	lost, err := object.ParseReadCap(listings[len(listings)-1])
	if err != nil {
		t.Fatal(err)
	}
	r.e.Purge(lost)

	r2 := start(t, r.e, t.TempDir(), logged)
	if rp := r2.do("GET", "/"+bucket+"/"+folder+"/"+name+"-00", nil, nil, nil); rp.Status != 503 {
		t.Fatalf("a key of the folder whose page is gone, with a change that waits for it: %d", rp.Status)
	}
	// The change that waits is for that folder, so the buckets are not
	// read: this is the error the gateway logs each time it tries again.
	rerr := r2.g.ready(ctx)
	if rerr == nil || !strings.Contains(rerr.Error(), "page") {
		t.Fatalf("the buckets were read with a change that waits for a folder whose page is gone: %v", rerr)
	}
	r2.stop()

	// Without a change that waits, the folder alone does not read, and
	// the restore test's pass says so in its own list.
	r3 := start(t, nil, "", logged)
	r3.must(r3.do("PUT", "/"+bucket, nil, nil, nil), 200)
	for i := 0; i < 60; i++ {
		r3.put(bucket, fmt.Sprintf("%s/%s-%02d", folder, name, i), []byte{byte(i)})
	}
	r3.fold()
	listings = r3.storedAs(r3.folderCap(bucket, folder))
	r3.stop()
	if lost, err = object.ParseReadCap(listings[len(listings)-1]); err != nil {
		t.Fatal(err)
	}
	r3.e.Purge(lost)
	r4 := start(t, r3.e, t.TempDir(), logged)
	if rp := r4.do("GET", "/"+bucket+"/"+folder+"/"+name+"-00", nil, nil, nil); rp.Status < 500 {
		t.Fatalf("a key of the folder whose page is gone: %d", rp.Status)
	}
	if rp := r4.do("GET", "/"+bucket, map[string][]string{"list-type": {"2"}, "prefix": {folder + "/"}}, nil, nil); rp.Status < 500 {
		t.Fatalf("the folder whose page is gone was listed: %d", rp.Status)
	}
	rep, err := r4.g.ReadBack(ctx, time.Minute, 1000)
	if err != nil || len(rep.Failed) == 0 || !strings.Contains(strings.Join(rep.Failed, "\n"), folder) {
		t.Fatalf("the pass over a folder whose page is gone: %+v %v", rep, err)
	}
	r4.stop()

	t.Logf("what the gateway logs when it tries again: %v", rerr)
	log := out.String() + "\nthe buckets were not read: " + rerr.Error()
	for _, line := range []string{"buckets folded", "buckets read back", "op=not-ready status=503", "status=5"} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	for _, secret := range []string{bucket, folder, name, "zebra", "giraffe", "heron"} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names %q:\n%s", secret, log[from:to])
		}
	}
}
