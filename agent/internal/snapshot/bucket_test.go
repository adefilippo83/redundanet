package snapshot

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What agent 3.0.65, the last before the object record, encodes this
// listing of a backup to.
const listingV1 = "a267656e747269657382a7646b696e646466696c65646d6f64651901a4646e616d65496e6f7465732e7478746473697a65056475746638f5656d74696d651b18f039faa560800066696e6c696e654568656c6c6fa66363617067726e3a72313a79646b696e6463646972646e616d654670686f746f736475746638f56562797465730967656e7472696573026776657273696f6e01"

// A listing of a bucket, as this version reads it and encodes it again.
const listingV2 = "a267656e747269657382a7646b696e646466696c65646e616d6546636f6e6669676473697a65056475746638f5656d74696d651b18f039faa560800066696e6c696e654568656c6c6f666f626a656374a56261741b18f039faa560800063686472a16d63616368652d636f6e74726f6c686e6f2d6361636865646574616778203564343134303261626334623261373662393731396439313130313763353932647479706578186170706c69636174696f6e2f6f637465742d73747265616d6475736572a1656f776e6572636d6165a5636361706a726e3a72313a74726565646b696e6463646972646e616d6544646174616475746638f567656e7472696573016776657273696f6e02"

func bucketListing() *Directory {
	return NewBucketDirectory([]Entry{
		{Name: []byte("config"), UTF8: true, Kind: KindFile, Size: 5, Mtime: 1797000000000000000, Inline: []byte("hello"),
			Object: &ObjectMeta{ETag: "5d41402abc4b2a76b9719d911017c592", Modified: 1797000000000000000, Type: "application/octet-stream",
				Headers: map[string]string{"cache-control": "no-cache"}, User: map[string]string{"owner": "mae"}}},
		{Name: []byte("data"), UTF8: true, Kind: KindDir, Cap: "rn:r1:tree", Entries: 1},
	})
}

// A listing of a backup is what it was before a file could carry an
// object's record: an unchanged folder still costs a run nothing, and an
// agent before this one reads what this one writes.
func TestABackupsListingEncodesAsItDid(t *testing.T) {
	d := NewDirectory([]Entry{
		{Name: []byte("notes.txt"), UTF8: true, Kind: KindFile, Size: 5, Mtime: 1797000000000000000, Mode: 0o644, Inline: []byte("hello")},
		{Name: []byte("photos"), UTF8: true, Kind: KindDir, Cap: "rn:r1:y", Entries: 2, Bytes: 9},
	})
	b, err := d.Encode()
	if err != nil || hex.EncodeToString(b) != listingV1 {
		t.Fatalf("a listing of a backup: %v\n%x", err, b)
	}
}

func TestABucketsListing(t *testing.T) {
	b, err := bucketListing().Encode()
	if err != nil || hex.EncodeToString(b) != listingV2 {
		t.Fatalf("a listing of a bucket: %v\n%x", err, b)
	}
	d, err := DecodeDirectory(b)
	if err != nil || d.Version != BucketEntryVersion || len(d.Entries) != 2 {
		t.Fatalf("read back: %+v %v", d, err)
	}
	o := d.Find("config").Object
	if o == nil || o.ETag != "5d41402abc4b2a76b9719d911017c592" || o.Modified != 1797000000000000000 || o.Type != "application/octet-stream" ||
		o.Headers["cache-control"] != "no-cache" || o.User["owner"] != "mae" || d.Find("data").Object != nil {
		t.Fatalf("the object's record: %+v", o)
	}
	// Encoded again it is the same listing, under the same version: a
	// conversion reads a listing, changes capabilities and stores it.
	d.Find("data").Cap = "rn:r1:tree"
	again, err := d.Encode()
	if err != nil || !bytes.Equal(again, b) {
		t.Fatalf("encoded again: %v\n%x", err, again)
	}
	// An empty bucket has a listing of version 2 too.
	e, err := NewBucketDirectory(nil).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if d, err := DecodeDirectory(e); err != nil || d.Version != BucketEntryVersion || len(d.Entries) != 0 {
		t.Fatalf("an empty bucket's listing: %+v %v", d, err)
	}
}

func TestAListingCarriesOnlyWhatItsVersionHas(t *testing.T) {
	meta := &ObjectMeta{ETag: "x", Modified: 1}
	file := Entry{Name: []byte("a"), UTF8: true, Kind: KindFile, Object: meta}
	// Version 1 with an object's record: not encoded, and not read when
	// something else encoded it.
	v1 := &Directory{Version: EntryVersion, Entries: []Entry{file}}
	if _, err := v1.Encode(); err == nil || !strings.Contains(err.Error(), "no object record") {
		t.Fatalf("version 1 with an object's record was encoded: %v", err)
	}
	raw, err := identity.Marshal(v1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeDirectory(raw); err == nil || !strings.Contains(err.Error(), "no object record") {
		t.Fatalf("version 1 with an object's record was read: %v", err)
	}
	// An object's record on a folder.
	v2 := &Directory{Version: BucketEntryVersion, Entries: []Entry{{Name: []byte("a"), UTF8: true, Kind: KindDir, Cap: "rn:r1:x", Object: meta}}}
	if _, err := v2.Encode(); err == nil {
		t.Fatal("an object's record on a folder was encoded")
	}
	raw, _ = identity.Marshal(v2)
	if _, err := DecodeDirectory(raw); err == nil {
		t.Fatal("an object's record on a folder was read")
	}
	// A version after these says so.
	raw, _ = identity.Marshal(&Directory{Version: 3, Entries: []Entry{}})
	if _, err := DecodeDirectory(raw); err == nil || !strings.Contains(err.Error(), "version 3") || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("a listing of version 3: %v", err)
	}
	// A field of the record that this version does not know stops the
	// reading: nothing is carried that was not understood.
	type meta2 struct {
		ETag     string `cbor:"etag"`
		Modified int64  `cbor:"at"`
		Later    string `cbor:"later"`
	}
	type entry2 struct {
		Name   []byte `cbor:"name"`
		UTF8   bool   `cbor:"utf8"`
		Kind   string `cbor:"kind"`
		Object *meta2 `cbor:"object,omitempty"`
	}
	raw, _ = identity.Marshal(struct {
		Version int      `cbor:"version"`
		Entries []entry2 `cbor:"entries"`
	}{BucketEntryVersion, []entry2{{Name: []byte("a"), UTF8: true, Kind: KindFile, Object: &meta2{ETag: "x", Modified: 1, Later: "y"}}}})
	if _, err := DecodeDirectory(raw); err == nil {
		t.Fatal("an object's record with a field of a later version was read")
	}
}

func TestBucketSets(t *testing.T) {
	for set, want := range map[string][2]bool{"home": {false, false}, "s3": {false, false}, "s3:laptop": {true, false}, "s3:.uploads": {true, true}, "S3:laptop": {false, false}} {
		if IsBucketSet(set) != want[0] || IsHiddenSet(set) != want[1] {
			t.Errorf("%q: a bucket's %v, hidden %v", set, IsBucketSet(set), IsHiddenSet(set))
		}
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	x := &Index{Version: IndexVersion, Snapshots: []Snapshot{
		{ID: "b-old", Set: "s3:laptop", Started: now.Add(-900 * day)},
		{ID: "h-old", Set: "home", Started: now.Add(-900 * day)},
		{ID: "u", Set: "s3:.uploads", Started: now.Add(-800 * day)},
		{ID: "h-new", Set: "home", Started: now.Add(-2 * time.Hour)},
		{ID: "b-1", Set: "s3:laptop", Started: now.Add(-90 * time.Minute)},
		{ID: "b-2", Set: "s3:laptop", Started: now.Add(-80 * time.Minute)},
	}}
	// The newest snapshot is a bucket's; the newest a backup run made is
	// the one before.
	if x.Latest().ID != "b-2" || x.LatestBackup().ID != "h-new" {
		t.Fatalf("latest %s, latest of a backup %s", x.Latest().ID, x.LatestBackup().ID)
	}
	if (&Index{Snapshots: []Snapshot{{ID: "b", Set: "s3:laptop"}}}).LatestBackup() != nil {
		t.Fatal("a bucket's snapshot was taken for a backup's")
	}
	// A backup's retention drops the backup of 900 days ago and none of
	// a bucket's, however old and however many in one day.
	var kept []string
	for _, s := range Prune(x.Snapshots, DefaultRetention, now) {
		kept = append(kept, s.ID)
	}
	if got := strings.Join(kept, " "); got != "b-old u h-new b-1 b-2" {
		t.Fatalf("kept: %s", got)
	}
}
