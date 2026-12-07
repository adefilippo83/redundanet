package statement

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

func numbered(seq uint64) ([]byte, error) { return []byte(fmt.Sprint("statement ", seq)), nil }

func texts(sent [][]byte) (out []string) {
	for _, s := range sent {
		out = append(out, string(s))
	}
	return out
}

// A device nobody asked keeps no file and signs nothing; once a hub asks,
// its statements are numbered, kept until one is acknowledged, and survive
// a restart.
func TestOutbox(t *testing.T) {
	dir := t.TempDir()
	var device identity.Key
	device[0] = 1
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	file := filepath.Join(dir, "statements.json")

	o := Open(dir, device)
	if o.Wanted(KindRestoreTest) {
		t.Fatal("wanted before any hub asked")
	}
	signed := false
	if _, err := o.Add(KindRestoreTest, now, func(uint64) ([]byte, error) { signed = true; return nil, nil }); err == nil || signed {
		t.Fatalf("a statement was signed that no hub asked for: %v", err)
	}
	if got := o.Pending(map[string]uint64{KindRestoreTest: 0}, now); len(got) != 0 {
		t.Fatalf("pending: %v", got)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("a file was written on a device nobody asked")
	}

	// A hub asks. A kind this program does not know is passed over.
	if err := o.Held(map[string]uint64{KindRestoreTest: 0, "something-later": 5}); err != nil {
		t.Fatal(err)
	}
	if !o.Wanted(KindRestoreTest) || o.Wanted("something-later") {
		t.Fatal("what the hub asked for was not noted, or something this program cannot sign was")
	}
	// For this user alone, where the system has such a thing: Windows
	// reports no such bits.
	if info, err := os.Stat(file); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		t.Fatalf("the file: %v", err)
	}
	for want := uint64(1); want <= 3; want++ {
		var got uint64
		sent, err := o.Add(KindRestoreTest, now.Add(time.Duration(want)*time.Hour), func(seq uint64) ([]byte, error) { got = seq; return numbered(seq) })
		if err != nil || got != want || string(sent) != fmt.Sprint("statement ", want) {
			t.Fatalf("statement %d: number %d, %q, %v", want, got, sent, err)
		}
	}
	// A statement that could not be signed takes no number.
	if _, err := o.Add(KindRestoreTest, now, func(uint64) ([]byte, error) { return nil, errors.New("no") }); err == nil {
		t.Fatal("a failed signing was kept")
	}
	if got := texts(o.Pending(map[string]uint64{KindRestoreTest: 0}, now)); fmt.Sprint(got) != "[statement 1 statement 2 statement 3]" {
		t.Fatalf("pending, oldest first: %v", got)
	}
	// A hub that takes another kind only is sent none of these.
	if got := o.Pending(map[string]uint64{"scrub": 0}, now); len(got) != 0 {
		t.Fatalf("sent to a hub that did not ask for the kind: %v", texts(got))
	}
	if err := o.Ack(KindRestoreTest, 2); err != nil {
		t.Fatal(err)
	}
	if err := o.Ack(KindRestoreTest, 99); err != nil { // one it does not have: nothing to do
		t.Fatal(err)
	}

	// After a restart: what was not acknowledged, and the next number.
	o = Open(dir, device)
	if got := texts(o.Pending(map[string]uint64{KindRestoreTest: 0}, now)); fmt.Sprint(got) != "[statement 1 statement 3]" || o.Waiting() != 2 {
		t.Fatalf("after a restart: %v", got)
	}
	var got uint64
	if _, err := o.Add(KindRestoreTest, now.Add(5*time.Hour), func(seq uint64) ([]byte, error) { got = seq; return numbered(seq) }); err != nil || got != 4 {
		t.Fatalf("the number after a restart: %d, %v", got, err)
	}
	// The hub holds more than this device remembers signing: the next
	// number is above what the hub holds. A hub that holds less changes
	// nothing.
	if err := o.Held(map[string]uint64{KindRestoreTest: 10}); err != nil {
		t.Fatal(err)
	}
	if err := o.Held(map[string]uint64{KindRestoreTest: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Add(KindRestoreTest, now.Add(6*time.Hour), func(seq uint64) ([]byte, error) { got = seq; return numbered(seq) }); err != nil || got != 11 {
		t.Fatalf("the number above what the hub holds: %d, %v", got, err)
	}

	// A device that lost the file starts again, and is told by the hub
	// how far its statements went.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	o = Open(dir, device)
	if o.Wanted(KindRestoreTest) || o.Waiting() != 0 {
		t.Fatal("something was remembered without the file")
	}
	if err := o.Held(map[string]uint64{KindRestoreTest: 11}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Add(KindRestoreTest, now, func(seq uint64) ([]byte, error) { got = seq; return numbered(seq) }); err != nil || got != 12 {
		t.Fatalf("the number after the file was lost: %d, %v", got, err)
	}

	// Another device key's file, and a file that does not read, are not
	// this device's.
	var other identity.Key
	other[0] = 2
	if o := Open(dir, other); o.Wanted(KindRestoreTest) || o.Waiting() != 0 {
		t.Fatal("another device's statements were taken for this one's")
	}
	if err := os.WriteFile(file, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if o := Open(dir, device); o.Wanted(KindRestoreTest) || o.Waiting() != 0 {
		t.Fatal("a file that does not read gave something")
	}
}

// What no hub acknowledged is kept a hundred days, and the newest 512.
func TestOutboxForgets(t *testing.T) {
	dir := t.TempDir()
	var device identity.Key
	device[0] = 1
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	o := Open(dir, device)
	if err := o.Held(map[string]uint64{KindRestoreTest: 0}); err != nil {
		t.Fatal(err)
	}
	asked := map[string]uint64{KindRestoreTest: 0}
	for i, age := range []time.Duration{101 * 24 * time.Hour, 100*24*time.Hour + time.Second, 100 * 24 * time.Hour, 24 * time.Hour} {
		if _, err := o.Add(KindRestoreTest, now.Add(-age), numbered); err != nil {
			t.Fatalf("statement %d: %v", i+1, err)
		}
	}
	if got := texts(o.Pending(asked, now)); fmt.Sprint(got) != "[statement 3 statement 4]" {
		t.Fatalf("after a hundred days: %v", got)
	}
	for i := 0; i < 600; i++ {
		if _, err := o.Add(KindRestoreTest, now, numbered); err != nil {
			t.Fatal(err)
		}
	}
	got := texts(o.Pending(asked, now))
	if len(got) != 512 || got[len(got)-1] != "statement 604" || got[0] != "statement 93" {
		t.Fatalf("%d kept, from %q to %q", len(got), got[0], got[len(got)-1])
	}
	if o := Open(dir, device); o.Waiting() != 512 {
		t.Fatalf("%d on disk", o.Waiting())
	}
	// The most is of each kind: a kind the device signs often, later than
	// all of those, pushes none of them out, and loses its own oldest.
	if err := o.Held(map[string]uint64{KindRestoreTest: 0, KindBackup: 0}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		if _, err := o.Add(KindBackup, now.Add(time.Minute), numbered); err != nil {
			t.Fatal(err)
		}
	}
	later := now.Add(time.Minute)
	if got := texts(o.Pending(asked, later)); len(got) != 512 || got[0] != "statement 93" || got[len(got)-1] != "statement 604" {
		t.Fatalf("after many of another kind: %d kept, from %q to %q", len(got), got[0], got[len(got)-1])
	}
	if got := texts(o.Pending(map[string]uint64{KindBackup: 0}, later)); len(got) != 512 || got[0] != "statement 89" || got[len(got)-1] != "statement 600" {
		t.Fatalf("of the other kind: %d kept, from %q to %q", len(got), got[0], got[len(got)-1])
	}
	if o := Open(dir, device); o.Waiting() != 1024 {
		t.Fatalf("%d on disk", o.Waiting())
	}
}
