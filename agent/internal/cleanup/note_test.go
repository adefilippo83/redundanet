package cleanup

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// bucketTree stores a listing of a bucket, version 2, with objects that
// carry their records.
func (w *world) bucketTree(objects map[string][]byte, subs map[string]string) string {
	w.t.Helper()
	var entries []snapshot.Entry
	for name, b := range objects {
		entries = append(entries, snapshot.Entry{Name: []byte(name), UTF8: true, Kind: snapshot.KindFile, Size: int64(len(b)), Cap: w.put(b).String(),
			Object: &snapshot.ObjectMeta{ETag: "etag-of-" + name, Modified: w.now.UnixNano()}})
	}
	for name, capStr := range subs {
		entries = append(entries, snapshot.Entry{Name: []byte(name), UTF8: true, Kind: snapshot.KindDir, Cap: capStr})
	}
	b, err := snapshot.NewBucketDirectory(entries).Encode()
	if err != nil {
		w.t.Fatal(err)
	}
	return w.put(b).String()
}

func (w *world) note(recs ...tail.Record) string {
	w.t.Helper()
	note, err := tail.Encode(recs)
	if err != nil {
		w.t.Fatal(err)
	}
	return note
}

func file(caps ...object.ReadCap) *snapshot.Entry {
	e := &snapshot.Entry{Kind: snapshot.KindFile, Object: &snapshot.ObjectMeta{ETag: "e", Modified: 1}}
	if len(caps) == 1 {
		e.Cap = caps[0].String()
		return e
	}
	for _, c := range caps {
		e.Chunks = append(e.Chunks, c.String())
	}
	return e
}

// What a root's note names is referenced as what its index names is,
// whichever device of the member wrote the root: until a fold writes the
// changes into a snapshot, the note is the only thing that names them.
func TestCleanupCountsWhatTheNotesName(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	// This device: a bucket's snapshot, and in the note an object in one
	// piece, one in chunks, and a bucket pointed at a tree that no
	// snapshot names.
	inTree := w.bucketTree(map[string][]byte{"pack-1": []byte("in the tree")}, nil)
	top := w.bucketTree(nil, map[string]string{"laptop": inTree})
	one := w.put([]byte("an object only the note names"))
	c1, c2 := w.put(bytes.Repeat([]byte("x"), 400)), w.put(bytes.Repeat([]byte("y"), 400))
	pointedLeaf := []byte("an object under the tree the note points at")
	pointed := w.bucketTree(nil, map[string]string{"sub": w.bucketTree(map[string][]byte{"deep": pointedLeaf}, nil)})
	note := w.note(
		tail.Record{Op: "put", Bucket: "laptop", Key: "a", At: 1, Entry: file(one)},
		tail.Record{Op: "put", Bucket: "laptop", Key: "b", At: 2, Entry: file(c1, c2)},
		tail.Record{Op: "del", Bucket: "laptop", Key: "c", At: 3},
		tail.Record{Op: "ptr", Bucket: "copy", At: 4, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: pointed}},
	)
	if _, err := w.f.PutRoot(ctx, engine.Root{IndexCap: w.index(w.device, top), Note: note}); err != nil {
		t.Fatal(err)
	}
	// Another device of the member: a root with a note and no index yet.
	var other identity.Key
	other[0] = 3
	theirs := w.put([]byte("what the other device's bucket waits with"))
	w.f.AddRoot(other, engine.Root{Note: w.note(tail.Record{Op: "put", Bucket: "nas", Key: "k", At: 5, Entry: file(theirs)})})
	garbage := w.put([]byte("what nothing names"))

	rep, err := w.run(true)
	if err != nil {
		t.Fatal(err)
	}
	// Reachable: the index, the top, the bucket's listing and its object
	// (4); from this device's note the object, the two chunks, the tree
	// pointed at, the listing below it and its object (6); from the other
	// device's note one object.
	if rep.Roots != 2 || rep.Reachable != 11 || rep.Listed != 12 || rep.Garbage != 1 {
		t.Fatalf("dry run: %+v", rep)
	}
	rep, err = w.run(false)
	if err != nil || rep.Tombstoned != 1 || !w.f.Tombstoned(garbage) {
		t.Fatalf("run: %+v %v", rep, err)
	}
	for name, rc := range map[string]object.ReadCap{"the object": one, "a chunk": c1, "the other chunk": c2, "the other device's object": theirs} {
		if w.f.Tombstoned(rc) {
			t.Errorf("%s, which only a note names, was deleted", name)
		}
	}
	prc, err := object.ParseReadCap(pointed)
	if err != nil || w.f.Tombstoned(prc) {
		t.Errorf("the tree a note points at was deleted: %v", err)
	}
	// One of them under a delete token, as after a cleanup of a version
	// that did not read notes: it is brought back, as a snapshot's is.
	if err := w.f.Delete(ctx, one); err != nil {
		t.Fatal(err)
	}
	rep, err = w.run(false)
	if err != nil || rep.UnderToken != 1 || rep.BroughtBack != 1 || w.f.Tombstoned(one) {
		t.Fatalf("an object a note names, under a token: %+v %v", rep, err)
	}
	// The changes folded: the note is empty and nothing names the object
	// in one piece any more.
	if _, err := w.f.PutRoot(ctx, engine.Root{IndexCap: w.index(w.device, top)}); err != nil {
		t.Fatal(err)
	}
	rep, err = w.run(false)
	if err != nil || rep.Garbage != 6 || !w.f.Tombstoned(one) || w.f.Tombstoned(theirs) {
		t.Fatalf("after the note was emptied: %+v %v", rep, err)
	}
}

// A note that is not read is a root that is not read: what it names is
// not known, and nothing is deleted.
func TestCleanupDeletesNothingBesideANoteItCannotRead(t *testing.T) {
	var other identity.Key
	other[0] = 3
	var bogus object.ReadCap
	bogus.Size = 10
	cases := map[string]func(w *world) (own, theirs string){
		"this device's note is another tool's text": func(w *world) (string, string) { return "what another build keeps here", "" },
		"another device's note is of a later version": func(w *world) (string, string) {
			return "", "s3t2:" + strings.TrimPrefix(w.note(tail.Record{Op: "put", At: 1}), tail.Prefix)
		},
		"a note names what is not a capability": func(w *world) (string, string) {
			return w.note(tail.Record{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Cap: "not a capability"}}), ""
		},
		"a note names a chunk that is not a capability": func(w *world) (string, string) {
			return "", w.note(tail.Record{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Chunks: []string{w.put([]byte("a")).String(), "nope"}}})
		},
		"a note points at a listing no server holds": func(w *world) (string, string) {
			return w.note(tail.Record{Op: "ptr", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: bogus.String()}}), ""
		},
		"a note points at an object that is not a listing": func(w *world) (string, string) {
			return "", w.note(tail.Record{Op: "ptr", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: w.put([]byte("bytes of a file")).String()}})
		},
	}
	for name, notes := range cases {
		w := newWorld(t)
		w.put([]byte("what nothing names"))
		top := w.tree(map[string][]byte{"a.txt": []byte("alpha")}, nil)
		own, theirs := notes(w)
		if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top), Note: own}); err != nil {
			t.Fatal(err)
		}
		w.f.AddRoot(other, engine.Root{Note: theirs})
		for _, dry := range []bool{true, false} {
			rep, err := w.run(dry)
			if !errors.Is(err, ErrUnreadable) || w.f.Deletes != 0 {
				t.Errorf("%s (dry run %v): %+v %v, %d deletes", name, dry, rep, err, w.f.Deletes)
			}
		}
	}
}

// An object reached as a file's bytes is still read when a listing names
// it as a folder: what is below it is referenced too.
func TestAnObjectReachedAsBytesIsStillWalkedAsAFolder(t *testing.T) {
	w := newWorld(t)
	leaf := w.put([]byte("below the folder"))
	d := snapshot.NewDirectory([]snapshot.Entry{{Name: []byte("f"), UTF8: true, Kind: snapshot.KindFile, Size: 16, Cap: leaf.String()}})
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	folder := w.put(raw)
	// The note names the folder's object as bytes, and is read before the
	// index; the snapshot names it as a folder.
	note := w.note(tail.Record{Op: "put", At: 1, Entry: file(folder)})
	top := w.tree(nil, map[string]string{"folder": folder.String()})
	if _, err := w.f.PutRoot(context.Background(), engine.Root{IndexCap: w.index(w.device, top), Note: note}); err != nil {
		t.Fatal(err)
	}
	rep, err := w.run(false)
	if err != nil || rep.Garbage != 0 || rep.Reachable != 4 || w.f.Tombstoned(leaf) {
		t.Fatalf("%+v %v", rep, err)
	}
}
