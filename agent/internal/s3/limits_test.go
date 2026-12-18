package s3

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// The words of a change are part of what a root carries, read by every
// later version: none is renamed.
func TestTheWordsOfAChange(t *testing.T) {
	got := fmt.Sprintf("%s %s %s %s %s %s %s %s %d %d %s", opPut, opDelete, opMake, opRemove, opPoint, opUpload, opPart, opAbort, flagReplace, flagWrapped, tail.Prefix)
	if want := "put del mkb rmb ptr mpu prt abt 1 2 s3t1:"; got != want {
		t.Fatalf("the words of a change are %q, and roots out there carry %q", got, want)
	}
	recs := []record{
		{Op: opMake, Bucket: "bkt", At: 1},
		{Op: opPut, Bucket: "bkt", Key: "a/b", At: 2, Entry: entryOf(nil, []byte("inline"), 6, &meta{ETag: "0123456789abcdef0123456789abcdef", Modified: 2}, 2)},
		{Op: opDelete, Bucket: "bkt", Key: "a/b", At: 3},
		{Op: opPoint, Bucket: "bkt", At: 4, Flags: flagReplace, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: "a listing"}},
		{Op: opUpload, Bucket: "bkt", Key: "big", Upload: "u1", At: 5},
		{Op: opPart, Bucket: "bkt", Key: "big", Upload: "u1", Part: 1, At: 6, Flags: flagWrapped, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: "a part's listing"}},
		{Op: opAbort, Bucket: "bkt", Key: "big", Upload: "u1", At: 7},
		{Op: opRemove, Bucket: "bkt", At: 8},
	}
	note, err := tail.Encode(recs)
	if err != nil {
		t.Fatal(err)
	}
	back, err := tail.Decode(note)
	if err != nil || len(back) != len(recs) {
		t.Fatalf("a tail of every kind of change read back as %d of %d: %v", len(back), len(recs), err)
	}
	for i := range recs {
		if back[i].Op != recs[i].Op || back[i].Flags != recs[i].Flags || back[i].Upload != recs[i].Upload || back[i].Part != recs[i].Part || (back[i].Entry == nil) != (recs[i].Entry == nil) {
			t.Fatalf("change %d read back as %+v", i, back[i])
		}
	}
	// What the cleanup of any device counts for it: the listings of the
	// pointer and of the wrapped part.
	objects, listings, err := tail.Names(note)
	if err != nil || len(objects) != 0 || fmt.Sprint(listings) != "[a listing a part's listing]" {
		t.Fatalf("what the tail names: %v %v %v", objects, listings, err)
	}
}

// An object of many chunks has an entry too long for the tail. It goes
// into a listing of its own, which the change names as a folder: the
// cleanup of any device counts the chunks through it, and the fold
// writes the entry itself where it belongs.
func TestALongEntryIsWrapped(t *testing.T) {
	ctx := context.Background()
	r := start(t, nil, "", func(c *Config) { c.ChunkSize = 1 << 10 })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	big := random(64<<10+7, 7) // 65 chunks
	r.put("bkt", "packs/big", big)
	recs, err := tail.Decode(r.note())
	if err != nil || len(recs) != 1 {
		t.Fatalf("the tail: %d changes, %v", len(recs), err)
	}
	if rec := recs[0]; rec.Flags&flagWrapped == 0 || rec.Entry == nil || rec.Entry.Kind != snapshot.KindDir || len(rec.Entry.Chunks) != 0 {
		t.Fatalf("the change of an object of 65 chunks: %+v", rec)
	}
	if n := len(r.note()); n > 1024 {
		t.Fatalf("the note is %d bytes for one object", n)
	}
	if !bytes.Equal(r.get("bkt", "packs/big"), big) {
		t.Fatal("the object differs at once")
	}
	caps := r.capsAt("bkt", "packs/big")
	if len(caps) != 65 {
		t.Fatalf("%d chunks", len(caps))
	}
	kept := func(when string) {
		t.Helper()
		sweep(t, r.e)
		for _, rc := range caps {
			if r.e.Tombstoned(rc) {
				t.Fatalf("%s: the cleanup took a chunk of the object", when)
			}
		}
	}
	kept("named by the tail alone, through its listing")
	// From the tail, with and without the listings the disk kept.
	r.stop()
	r2 := start(t, r.e, r.dir, func(c *Config) { c.ChunkSize = 1 << 10 })
	if !bytes.Equal(r2.get("bkt", "packs/big"), big) {
		t.Fatal("the object differs after a restart")
	}
	r2.stop()
	r3 := start(t, r.e, t.TempDir(), func(c *Config) { c.ChunkSize = 1 << 10 })
	if !bytes.Equal(r3.get("bkt", "packs/big"), big) {
		t.Fatal("the object differs on a device whose disk has no listing")
	}
	// The fold writes the object's own entry into its folder.
	r3.fold()
	if r3.note() != "" {
		t.Fatal("the fold left the change in the root")
	}
	kept("named by the tree")
	to := t.TempDir()
	rep, err := restore.Restore(ctx, r.e, r3.index().Latest(), nil, to, restore.Options{})
	if err != nil || len(rep.Exceptions) != 0 || rep.Files != 1 || rep.Bytes != int64(len(big)) {
		t.Fatalf("restore: %+v %v", rep, err)
	}
	// An upload in parts: a long part, and the object its parts make.
	var init struct{ UploadId string }
	rp := r3.must(r3.do("POST", "/bkt/packs/parts", url.Values{"uploads": {""}}, nil, nil), 200)
	if err := xml.Unmarshal(rp.Body, &init); err != nil || init.UploadId == "" {
		t.Fatalf("no upload id: %s", rp.Body)
	}
	one, two := random(40<<10, 8), random(30<<10+3, 9)
	var done strings.Builder
	done.WriteString("<CompleteMultipartUpload>")
	for i, p := range [][]byte{one, two} {
		rp := r3.must(r3.do("PUT", "/bkt/packs/parts", url.Values{"uploadId": {init.UploadId}, "partNumber": {fmt.Sprint(i + 1)}}, nil, p), 200)
		fmt.Fprintf(&done, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, rp.Header.Get("ETag"))
	}
	done.WriteString("</CompleteMultipartUpload>")
	recs, err = tail.Decode(r3.note())
	if err != nil || len(recs) != 3 || recs[1].Flags&flagWrapped == 0 || recs[2].Flags&flagWrapped == 0 {
		t.Fatalf("the tail of an upload of two long parts: %d changes, %v", len(recs), err)
	}
	r3.stop()
	r4 := start(t, r.e, r.dir, func(c *Config) { c.ChunkSize = 1 << 10 })
	r4.must(r4.do("POST", "/bkt/packs/parts", url.Values{"uploadId": {init.UploadId}}, nil, []byte(done.String())), 200)
	if !bytes.Equal(r4.get("bkt", "packs/parts"), append(append([]byte(nil), one...), two...)) {
		t.Fatal("the object is not its parts")
	}
	recs, err = tail.Decode(r4.note())
	if err != nil || len(recs) != 4 || recs[3].Op != opPut || recs[3].Flags&flagWrapped == 0 {
		t.Fatalf("the tail after the upload was completed: %d changes, %v", len(recs), err)
	}
	r4.fold()
	sweep(t, r.e)
	if !bytes.Equal(r4.get("bkt", "packs/parts"), append(append([]byte(nil), one...), two...)) {
		t.Fatal("the object is not its parts after a fold and a cleanup")
	}
}

// unstorable is the fake with storage servers that can go out of reach:
// no object is stored then, and a root still is.
type unstorable struct {
	*engine.Fake
	mu  sync.Mutex
	off bool
}

func (e *unstorable) set(off bool) {
	e.mu.Lock()
	e.off = off
	e.mu.Unlock()
}

func (e *unstorable) Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error) {
	e.mu.Lock()
	off := e.off
	e.mu.Unlock()
	if off {
		return object.ReadCap{}, errors.New("no object is stored right now")
	}
	return e.Fake.Put(ctx, r, size)
}

// The tail is never longer than its hard limit. A group of changes that
// would pass it is split; and when the fold that would shorten it fails,
// the write that waits is refused with a SlowDown, and is not made.
func TestTheTailNeverPassesItsHardLimit(t *testing.T) {
	const soft, hard = 1 << 10, 2 << 10
	m, d := ids()
	ue := &unstorable{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ue.Fake, "", func(c *Config) { c.Engine, c.SoftTail, c.HardTail = ue, soft, hard })
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	// A group of changes that came together and is longer than the limit.
	var group []record
	for i := 0; i < 120; i++ {
		body := random(40, uint64(i))
		group = append(group, record{Op: opPut, Bucket: "bkt", Key: fmt.Sprintf("group/%03d-%s", i, strings.Repeat("k", 40)), Entry: entryOf(nil, body, 40, &meta{ETag: strings.Repeat("0", 32)}, 0)})
	}
	if e := r.g.commitAll(context.Background(), group); e != nil {
		t.Fatal(e)
	}
	st := r.g.Stats()
	if st.NoteMax > hard || st.Folds < 2 || st.Commits < 3 {
		t.Fatalf("a group of 120 changes: longest note %d of %d, %d folds, %d roots", st.NoteMax, hard, st.Folds, st.Commits)
	}
	if got := r.keys("bkt", "group/", 1000); len(got) != 120 {
		t.Fatalf("%d keys of the group of 120", len(got))
	}
	// No listing can be stored: folds fail. Small objects are in their
	// entries and need none, so writes go on until the tail is full.
	r.fold()
	ue.set(true)
	var held []string
	refused := ""
	for i := 0; i < 200 && refused == ""; i++ {
		k := fmt.Sprintf("small/%03d", i)
		rp := r.do("PUT", "/bkt/"+k, nil, nil, random(60, uint64(1000+i)))
		switch {
		case rp.Status == 200:
			held = append(held, k)
		case rp.Status == 503 && strings.Contains(string(rp.Body), "<Code>SlowDown</Code>"):
			refused = k
		default:
			t.Fatalf("%s: %d %s", k, rp.Status, rp.Body)
		}
	}
	if refused == "" || len(held) < 5 {
		t.Fatalf("with folds failing, %d writes were taken and none refused", len(held))
	}
	if n := len(r.note()); n > hard || r.g.Stats().NoteMax > hard {
		t.Fatalf("the note is %d bytes, the longest was %d, of %d", n, r.g.Stats().NoteMax, hard)
	}
	r.must(r.do("HEAD", "/bkt/"+refused, nil, nil, nil), 404)
	// The servers are back: the write that waits is made after its fold.
	ue.set(false)
	r.put("bkt", refused, []byte("now"))
	held = append(held, refused)
	r.stop()
	r2 := start(t, ue.Fake, r.dir, nil)
	if got := r2.keys("bkt", "small/", 1000); len(got) != len(held) {
		t.Fatalf("%d keys after a restart, %d were answered OK", len(got), len(held))
	}
	if st := r2.g.Stats(); st.NoteMax > hard {
		t.Fatalf("after the restart the longest note is %d", st.NoteMax)
	}
}

// A bucket is in the index from the moment it is made, and one whose
// fold did not complete then is folded when it is asked for again.
func TestABucketIsFoldedWhenItIsMade(t *testing.T) {
	m, d := ids()
	ue := &unstorable{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ue.Fake, "", func(c *Config) { c.Engine = ue })
	ue.set(true)
	if rp := r.do("PUT", "/bkt", nil, nil, nil); rp.Status != 503 {
		t.Fatalf("a bucket was made with no listing stored: %d %s", rp.Status, rp.Body)
	}
	if n := len(r.index().Snapshots); n != 0 {
		t.Fatalf("%d snapshots", n)
	}
	ue.set(false)
	// The bucket is there, in the tail: asked for again, it is folded and
	// the client hears that it has it.
	if rp := r.do("PUT", "/bkt", nil, nil, nil); rp.Status != 409 || !strings.Contains(string(rp.Body), "BucketAlreadyOwnedByYou") {
		t.Fatalf("the bucket asked for again: %d %s", rp.Status, rp.Body)
	}
	if x := r.index(); len(x.Snapshots) != 1 || x.Snapshots[0].Set != "s3:bkt" || r.note() != "" {
		t.Fatalf("after it: %+v, note %q", x.Snapshots, r.note())
	}
	// A root that misses its majority: the client is not told OK.
	r.e.RootFails = 1
	if rp := r.do("PUT", "/bkt/key", nil, nil, []byte("v")); rp.Status != 503 {
		t.Fatalf("a change whose root missed its majority was answered %d", rp.Status)
	}
	// It asks again, as S3 clients do, and the change is made once.
	r.put("bkt", "key", []byte("v"))
	if got := fmt.Sprint(r.keys("bkt", "", 10)); got != "[key]" {
		t.Fatalf("keys: %s", got)
	}
}

// swept is the fake beside another device of the member whose cleanup
// runs after every root this one writes, with nothing immune: whatever no
// root names at that moment is taken.
type swept struct {
	*engine.Fake
	mu   sync.Mutex
	on   bool
	runs int
	errs []string
	// watch is looked at after every run: a later run brings back what an
	// earlier one took and a root names again, so the end shows nothing.
	watch []object.ReadCap
	taken int
}

func (e *swept) set(on bool) {
	e.mu.Lock()
	e.on = on
	e.mu.Unlock()
}

func (e *swept) PutRoot(ctx context.Context, root engine.Root) (uint64, error) {
	v, err := e.Fake.PutRoot(ctx, root)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil && e.on {
		m, _ := ids()
		e.runs++
		if rep, cerr := cleanup.Run(ctx, cleanup.Config{Grid: e.Fake, Member: m, Force: true}); cerr != nil || rep.Missing != 0 {
			e.errs = append(e.errs, fmt.Sprintf("%+v %v", rep, cerr))
		}
		for _, rc := range e.watch {
			if e.Fake.Tombstoned(rc) {
				e.taken++
			}
		}
	}
	return v, err
}

// A state that a pointer is being made to stays in the index until the
// change that names its tree is in a root. A bucket set back to its state
// of this hour is first folded, to keep what it was, and that fold would
// thin the state out as the older one of the hour: between that root and
// the next, nothing would name what only the state holds.
func TestAStateBeingPointedAtStaysInTheIndex(t *testing.T) {
	m, d := ids()
	se := &swept{Fake: engine.NewFake(m, d, 2, 4)}
	ck := &clock{}
	r := start(t, se.Fake, "", func(c *Config) { c.Engine, c.Now = se, ck.now })
	a, b := random(3000, 1), random(2000, 2)
	r.must(r.do("PUT", "/live", nil, nil, nil), 200)
	r.put("live", "a", a)
	r.put("live", "b", b)
	r.fold()
	state := r.index().LatestOf("s3:live").ID
	only := r.capsAt("live", "a")
	ck.add(time.Minute) // the same hour
	r.must(r.do("DELETE", "/live/a", nil, nil, nil), 204)
	r.put("live", "c", random(1500, 3))

	if len(only) != 1 {
		t.Fatalf("the object has %d capabilities", len(only))
	}
	se.mu.Lock()
	se.watch = only
	se.mu.Unlock()
	se.set(true)
	if st := r.point("live", PointFrom{Bucket: "live", At: state, Replace: true}); st != 200 {
		t.Fatalf("the set-back: %d", st)
	}
	// A copy of a state of this hour, with the bucket changed since.
	state = r.index().LatestOf("s3:live").ID
	r.must(r.do("DELETE", "/live/b", nil, nil, nil), 204)
	if st := r.point("copy", PointFrom{Bucket: "live", At: state}); st != 200 {
		t.Fatalf("the copy: %d", st)
	}
	r.fold()
	se.set(false)
	se.mu.Lock()
	runs, errs, taken := se.runs, se.errs, se.taken
	se.mu.Unlock()
	if runs < 4 || len(errs) != 0 {
		t.Fatalf("the other device's cleanup ran %d times: %v", runs, errs)
	}
	if taken != 0 {
		t.Fatalf("after %d of the %d roots nothing named the state the bucket was set back to, and a cleanup took an object of it", taken, runs)
	}
	if !bytes.Equal(r.get("live", "a"), a) || !bytes.Equal(r.get("copy", "b"), b) || !bytes.Equal(r.get("copy", "a"), a) {
		t.Fatal("an object of a state that was pointed at differs")
	}
	sweep(t, r.e)
	r.stop()
	r2 := start(t, se.Fake, t.TempDir(), nil)
	if !bytes.Equal(r2.get("live", "a"), a) || !bytes.Equal(r2.get("copy", "b"), b) {
		t.Fatal("an object of a state that was pointed at differs after a cleanup and a restart")
	}
	// Nothing stays pinned.
	r.g.mu.Lock()
	left := len(r.g.pins)
	r.g.mu.Unlock()
	if left != 0 {
		t.Fatalf("%d states are still pinned", left)
	}
}
