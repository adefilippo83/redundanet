package tail

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// The changes of the known answers: an object stored, a large one in
// chunks, a small one kept in its entry, a key deleted, a bucket pointed
// at a tree, and a part of an upload.
func changes() []Record {
	meta := &snapshot.ObjectMeta{ETag: "5d41402abc4b2a76b9719d911017c592", Modified: 1797000000000000000}
	return []Record{
		{Op: "put", Bucket: "laptop", Key: "data/3f/3f9a", At: 1797000000000000001,
			Entry: &snapshot.Entry{Kind: snapshot.KindFile, Size: 5000, Mtime: 1797000000000000000, Cap: "rn:r1:one", Object: meta}},
		{Op: "put", Bucket: "laptop", Key: "data/big", At: 1797000000000000002,
			Entry: &snapshot.Entry{Kind: snapshot.KindFile, Size: 9000000, Chunks: []string{"rn:r1:c1", "rn:r1:c2", "rn:r1:c3"}, Object: meta}},
		{Op: "put", Bucket: "laptop", Key: "config", At: 1797000000000000003,
			Entry: &snapshot.Entry{Kind: snapshot.KindFile, Size: 5, Inline: []byte("hello"), Object: meta}},
		{Op: "del", Bucket: "laptop", Key: "locks/1", At: 1797000000000000004},
		{Op: "ptr", Bucket: "copy", At: 1797000000000000005, Flags: 1,
			Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: "rn:r1:tree", Entries: 12, Bytes: 9005005}},
		{Op: "prt", Bucket: "laptop", Upload: "u1", Part: 3, At: 1797000000000000006,
			Entry: &snapshot.Entry{Kind: snapshot.KindFile, Size: 5 << 20, Chunks: []string{"rn:r1:p1", "rn:r1:p2"}, Object: &snapshot.ObjectMeta{ETag: "aa", Modified: 1}}},
	}
}

// The records of the changes above, as deterministic CBOR: what is
// deflated into a note.
const recordsHex = "86a56162666c6170746f706165a76363617069726e3a72313a6f6e65646b696e646466696c65646e616d65f66473697a651913886475746638f4656d" +
	"74696d651b18f039faa5608000666f626a656374a26261741b18f039faa5608000646574616778203564343134303261626334623261373662393731" +
	"396439313130313763353932616b6c646174612f33662f3366396161741b18f039faa5608001626f7063707574a56162666c6170746f706165a6646b" +
	"696e646466696c65646e616d65f66473697a651a008954406475746638f4666368756e6b738368726e3a72313a633168726e3a72313a633268726e3a" +
	"72313a6333666f626a656374a26261741b18f039faa56080006465746167782035643431343032616263346232613736623937313964393131303137" +
	"63353932616b68646174612f62696761741b18f039faa5608002626f7063707574a56162666c6170746f706165a6646b696e646466696c65646e616d" +
	"65f66473697a65056475746638f466696e6c696e654568656c6c6f666f626a656374a26261741b18f039faa560800064657461677820356434313430" +
	"3261626334623261373662393731396439313130313763353932616b66636f6e66696761741b18f039faa5608003626f7063707574a46162666c6170" +
	"746f70616b676c6f636b732f3161741b18f039faa5608004626f706364656ca5616264636f70796165a6636361706a726e3a72313a74726565646b69" +
	"6e6463646972646e616d65f66475746638f46562797465731a008967cd67656e74726965730c61660161741b18f039faa5608005626f7063707472a6" +
	"6162666c6170746f706165a6646b696e646466696c65646e616d65f66473697a651a005000006475746638f4666368756e6b738268726e3a72313a70" +
	"3168726e3a72313a7032666f626a656374a2626174016465746167626161616e0361741b18f039faa56080066175627531626f7063707274"

// A note of those changes as this version wrote it. Deflate's output may
// differ between versions of the compressor, so what is pinned is that
// this note is read, not that the same bytes are written again.
const noteV1 = "s3t1:pNGxTvMwEAfw9OtXJjYWKAtv0DptKenEws7AA3C2z4kb17aSi0SZEEiIvgai5Wl4FwbEwITapKRISCB1O0WXyy////0cuDLgyXnAZyHA68yOMjZyFmW" +
	"qrZRKG5QWJvguc32NB3sPsiB18oYT0hM83H+NPuaXN4FyfIyCHjnQ1zOJBPHV0UD2Wb8bAhd9HsLwmEdDFsmIsS4bikEUQmokEHR6qtNTEdQHGtx54QvaNC5" +
	"+VLWD2cVp6VIiKWya3yXlfwi2HsL10NvKmqysXMf1y//+7GxVRm2NtniWoDFuK40SzqpNS7OyPNWWNDZOpHmH1Vv/l1sSzRy4FM5PARfL7sdlQpRhWb6QOqv" +
	"0KzfyKWHeDmbxS4yWMo35LqhGfbe1vOspW/yaRDs4D4Jvjd1W/fh1Yz7ciKaxioQDgG3W39uBgheMOy98Rp8DAA"

func TestATailReadsBack(t *testing.T) {
	note, err := Encode(changes())
	if err != nil || !strings.HasPrefix(note, Prefix) {
		t.Fatalf("encode: %q %v", note, err)
	}
	back, err := Decode(note)
	if err != nil || !reflect.DeepEqual(back, changes()) {
		t.Fatalf("decode: %v\n%+v", err, back)
	}
	// No changes make no note, and no note holds no changes.
	if note, err := Encode(nil); err != nil || note != "" {
		t.Fatalf("no changes: %q %v", note, err)
	}
	if recs, err := Decode(""); err != nil || recs != nil {
		t.Fatalf("an empty note: %+v %v", recs, err)
	}
	if o, l, err := Names(""); err != nil || o != nil || l != nil {
		t.Fatalf("an empty note names %v %v %v", o, l, err)
	}
}

func TestKnownAnswers(t *testing.T) {
	b, err := identity.Marshal(changes())
	if err != nil || hex.EncodeToString(b) != recordsHex {
		t.Fatalf("the records: %v\n%x", err, b)
	}
	recs, err := Decode(noteV1)
	if err != nil || !reflect.DeepEqual(recs, changes()) {
		t.Fatalf("the note of version 1: %v\n%+v", err, recs)
	}
}

func TestWhatATailNames(t *testing.T) {
	note, err := Encode(changes())
	if err != nil {
		t.Fatal(err)
	}
	objects, listings, err := Names(note)
	if err != nil {
		t.Fatal(err)
	}
	// Every capability of every file, none of the key that was deleted or
	// of the object kept in its entry, and the tree as a listing.
	if got := strings.Join(objects, " "); got != "rn:r1:one rn:r1:c1 rn:r1:c2 rn:r1:c3 rn:r1:p1 rn:r1:p2" {
		t.Errorf("objects: %s", got)
	}
	if got := strings.Join(listings, " "); got != "rn:r1:tree" {
		t.Errorf("listings: %s", got)
	}
}

// pack is a note of this version around any bytes.
func pack(t *testing.T, raw []byte) string {
	t.Helper()
	var z bytes.Buffer
	fw, _ := flate.NewWriter(&z, flate.BestSpeed)
	if _, err := fw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := fw.Close(); err != nil {
		t.Fatal(err)
	}
	return Prefix + base64.RawStdEncoding.EncodeToString(z.Bytes())
}

// A note that is not a tail of this version is not read in part: what it
// names is not known, so the caller is told and does not go on.
func TestANoteThisVersionDoesNotRead(t *testing.T) {
	mustMarshal := func(v any) []byte {
		t.Helper()
		b, err := identity.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// A record with a field a later version added.
	type later struct {
		Op    string `cbor:"op"`
		At    int64  `cbor:"t"`
		Extra string `cbor:"x"`
	}
	// An entry with a field a later version added.
	type laterEntry struct {
		Name  []byte `cbor:"name"`
		UTF8  bool   `cbor:"utf8"`
		Kind  string `cbor:"kind"`
		Cap   string `cbor:"cap"`
		Other string `cbor:"other"`
	}
	type withEntry struct {
		Op    string      `cbor:"op"`
		At    int64       `cbor:"t"`
		Entry *laterEntry `cbor:"e"`
	}
	notes := map[string]string{
		"another tool's text":           "what another build keeps here",
		"a tail of a later version":     "s3t2:" + strings.TrimPrefix(pack(t, mustMarshal(changes())), Prefix),
		"the form of the first trials":  "s3j2:" + strings.TrimPrefix(pack(t, mustMarshal(changes())), Prefix),
		"not base64":                    Prefix + "***",
		"not deflated":                  Prefix + base64.RawStdEncoding.EncodeToString([]byte("plain bytes, never deflated")),
		"not records":                   pack(t, []byte("deflated, and not CBOR")),
		"no records":                    pack(t, mustMarshal([]Record{})),
		"a field of a later version":    pack(t, mustMarshal([]later{{Op: "put", At: 1, Extra: "rn:r1:unseen"}})),
		"an entry of a later version":   pack(t, mustMarshal([]withEntry{{Op: "put", At: 1, Entry: &laterEntry{Kind: snapshot.KindFile, Cap: "rn:r1:a", Other: "rn:r1:unseen"}}})),
		"an entry of a kind not known":  pack(t, mustMarshal([]Record{{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: "blob", Cap: "rn:r1:a"}}})),
		"an entry that is a symlink":    pack(t, mustMarshal([]Record{{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindSymlink, Target: "x"}}})),
		"a prefix with nothing behind":  Prefix,
		"more than a note may inflate":  pack(t, bytes.Repeat([]byte{0}, maxInflated+1)),
		"the prefix in another case":    strings.ToUpper(Prefix) + strings.TrimPrefix(pack(t, mustMarshal(changes())), Prefix),
		"a space before the prefix":     " " + pack(t, mustMarshal(changes())),
		"records, then bytes after":     pack(t, append(mustMarshal(changes()), 0x00)),
		"a map in the place of records": pack(t, mustMarshal(map[string]string{"op": "put"})),
		"a folder with chunks":          pack(t, mustMarshal([]Record{{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: "rn:r1:a", Chunks: []string{"rn:r1:unseen"}}}})),
		"a tail, then bytes after":      after(t, pack(t, mustMarshal(changes())), []byte{0x01, 0x02}),
	}
	for name, note := range notes {
		recs, err := Decode(note)
		if !errors.Is(err, ErrForm) || recs != nil {
			t.Errorf("%s: read as %d changes, %v", name, len(recs), err)
		}
		if o, l, err := Names(note); !errors.Is(err, ErrForm) || o != nil || l != nil {
			t.Errorf("%s: names %v %v, %v", name, o, l, err)
		}
	}
	// And the one a later agent wrote says so.
	if _, err := Decode(notes["a tail of a later version"]); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("a tail of a later version: %v", err)
	}
	// What would not read back is not given out.
	if note, err := Encode([]Record{{Op: "put", At: 1, Entry: &snapshot.Entry{Kind: snapshot.KindSymlink, Target: "x"}}}); err == nil || note != "" {
		t.Errorf("a tail that would not read back was encoded: %q %v", note, err)
	}
}

// after is a note with bytes behind its deflated stream.
func after(t *testing.T, note string, more []byte) string {
	t.Helper()
	z, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(note, Prefix))
	if err != nil {
		t.Fatal(err)
	}
	return Prefix + base64.RawStdEncoding.EncodeToString(append(z, more...))
}
