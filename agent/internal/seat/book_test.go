package seat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// s3Fake is the S3 interface of the keeping device, as the book asks it.
type s3Fake struct {
	mu       sync.Mutex
	keeps    map[string]bool
	unseated []identity.Key
	// asked, when set, runs at each question about a bucket before it
	// is looked at, and answered once it was and before the answer is
	// given: each with how many questions there were before this one.
	asked    func(n int)
	answered func(n int)
	n        int
}

func (f *s3Fake) Keeps(_ context.Context, bucket string) error {
	f.mu.Lock()
	asked, answered, n := f.asked, f.answered, f.n
	f.n++
	f.mu.Unlock()
	if asked != nil {
		asked(n)
	}
	f.mu.Lock()
	kept := f.keeps[bucket]
	f.mu.Unlock()
	if answered != nil {
		answered(n)
	}
	if !kept {
		return errors.New("this device has no bucket of that name")
	}
	return nil
}

func (f *s3Fake) Unseat(seats []identity.Key) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unseated = append(f.unseated, seats...)
}

func (f *s3Fake) taken() []identity.Key {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.unseated
	f.unseated = nil
	return out
}

type bookTest struct {
	t    *testing.T
	dir  string
	seed identity.Seed
	self Self
	s3   *s3Fake
	log  *bytes.Buffer
	b    *Book
}

func newBookTest(t *testing.T) *bookTest {
	t.Helper()
	seed := testSeed(9)
	bt := &bookTest{t: t, dir: t.TempDir(), seed: seed, s3: &s3Fake{keeps: map[string]bool{"velero": true, "restic": true}}, log: &bytes.Buffer{}}
	bt.self = Self{Network: "testnet", Member: seed.MemberKey(), Device: deviceOf(t, 2).ID()}
	bt.open()
	return bt
}

// quiet is a log nobody reads.
func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func (bt *bookTest) open() {
	bt.b = Open(Config{Dir: bt.dir, Self: bt.self, Log: slog.New(slog.NewTextHandler(bt.log, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	bt.b.SetBuckets(bt.s3)
}

// make makes n seats as `seats make` does, and puts them in the book.
func (bt *bookTest) make(n int) []*Seat {
	bt.t.Helper()
	var out []*Seat
	for i := 0; i < n; i++ {
		s, err := Make(bt.seed, bt.self.Network, bt.self.Device, uint64(100+i), time.Now())
		if err != nil {
			bt.t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := bt.b.Add(out); err != nil {
		bt.t.Fatal(err)
	}
	return out
}

func (bt *bookTest) file() []byte {
	bt.t.Helper()
	b, err := os.ReadFile(BookFile(bt.dir))
	if err != nil {
		bt.t.Fatal(err)
	}
	return b
}

func (bt *bookTest) counts(free, lent, ended int) {
	bt.t.Helper()
	f, l, e := bt.b.Count()
	if f != free || l != lent || e != ended {
		bt.t.Fatalf("the book has %d free, %d lent and %d ended, and should have %d, %d and %d", f, l, e, free, lent, ended)
	}
}

// tail is the end of a seat's text, where its device key is: the start
// of a text is the same for every seat a device keeps.
// isLent is Lent's first answer: whether the seat is lent with the bucket.
func isLent(b *Book, k identity.Key, bucket string) bool {
	lent, _ := b.Lent(seatCert(k), bucket)
	return lent
}

func tail(text string) string { return text[len(text)-40:] }

func keysOf(seats []*Seat) []identity.Key {
	out := make([]identity.Key, len(seats))
	for i, s := range seats {
		out[i] = s.Device()
	}
	return out
}

func sameKeys(a, b []identity.Key) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A seat is lent with a bucket by its name in the book and in no other
// way; it is ended at once, for good; and the book is the same after the
// agent starts again.
func TestSeatsAreLentAndEnded(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(4)
	bt.counts(4, 0, 0)
	for _, s := range seats {
		if isLent(bt.b, s.Device(), "velero") {
			t.Fatal("a free seat is lent with a bucket")
		}
	}

	l, err := bt.b.Lend(ctx, "december", []string{"velero", "restic", "velero"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if l.Again || len(l.Texts) != 2 || !sameKeys(l.Seats, keysOf(seats[:2])) || strings.Join(l.Buckets, " ") != "restic velero" {
		t.Fatalf("lent: again=%v, %d seats, buckets %v", l.Again, len(l.Texts), l.Buckets)
	}
	for i, txt := range l.Texts {
		s, err := Parse(txt)
		if err != nil || s.Device() != seats[i].Device() || s.Keeper != bt.self.Device {
			t.Fatalf("the text of seat %d is not that seat's: %v", i+1, err)
		}
	}
	bt.counts(2, 2, 0)
	for i, s := range seats {
		lent := i < 2
		if isLent(bt.b, s.Device(), "velero") != lent || isLent(bt.b, s.Device(), "restic") != lent {
			t.Fatalf("seat %d: lent with its buckets is not %v", i+1, lent)
		}
		if isLent(bt.b, s.Device(), "other") || isLent(bt.b, s.Device(), "") {
			t.Fatalf("seat %d is lent with a bucket it was not lent with", i+1)
		}
	}
	if isLent(bt.b, bt.self.Device, "velero") || isLent(bt.b, deviceOf(t, 5).ID(), "velero") {
		t.Fatal("a device that is no seat of the book is lent with a bucket")
	}

	// The same name again writes the same seats, and changes nothing.
	before := bt.file()
	again, err := bt.b.Lend(ctx, "december", []string{"restic", "velero"}, 0)
	if err != nil || !again.Again || strings.Join(again.Texts, "\n") != strings.Join(l.Texts, "\n") {
		t.Fatalf("the same name again: %v", err)
	}
	if again, err = bt.b.Lend(ctx, "december", []string{"velero", "restic"}, 2); err != nil || !again.Again {
		t.Fatalf("the same name again, with its count: %v", err)
	}
	// A lending is not changed.
	for what, try := range map[string]func() (*Lending, error){
		"another count":  func() (*Lending, error) { return bt.b.Lend(ctx, "december", []string{"velero", "restic"}, 3) },
		"fewer buckets":  func() (*Lending, error) { return bt.b.Lend(ctx, "december", []string{"velero"}, 0) },
		"other buckets":  func() (*Lending, error) { return bt.b.Lend(ctx, "december", []string{"velero", "restic", "third"}, 0) },
		"too few free":   func() (*Lending, error) { return bt.b.Lend(ctx, "january", []string{"velero"}, 3) },
		"no bucket":      func() (*Lending, error) { return bt.b.Lend(ctx, "january", nil, 1) },
		"not its bucket": func() (*Lending, error) { return bt.b.Lend(ctx, "january", []string{"elsewhere"}, 1) },
		"a bad bucket":   func() (*Lending, error) { return bt.b.Lend(ctx, "january", []string{"Velero"}, 1) },
		"a bad name":     func() (*Lending, error) { return bt.b.Lend(ctx, "jan uary", []string{"velero"}, 1) },
		"no name":        func() (*Lending, error) { return bt.b.Lend(ctx, "", []string{"velero"}, 1) },
		"a count below":  func() (*Lending, error) { return bt.b.Lend(ctx, "january", []string{"velero"}, -1) },
	} {
		if l, err := try(); err == nil || l != nil {
			t.Errorf("%s: lent", what)
		}
	}
	if !bytes.Equal(before, bt.file()) {
		t.Fatal("the book changed by a lending that was refused, or by the same name again")
	}
	bt.counts(2, 2, 0)

	jan, err := bt.b.Lend(ctx, "january", []string{"velero"}, 0)
	if err != nil || len(jan.Seats) != 1 || jan.Seats[0] != seats[2].Device() {
		t.Fatalf("one seat under a name, when no count is given: %v", err)
	}
	if !isLent(bt.b, seats[2].Device(), "velero") || isLent(bt.b, seats[2].Device(), "restic") {
		t.Fatal("a seat is lent with the buckets of another lending")
	}
	lend := bt.b.Lendings()
	if len(lend) != 2 || len(lend["velero"]) != 2 || len(lend["velero"]["december"]) != 2 || len(lend["velero"]["january"]) != 1 || len(lend["restic"]) != 1 {
		t.Fatalf("the lendings: %v", lend)
	}

	// Ended: answered nothing from that moment, and never lent again.
	if got := bt.s3.taken(); len(got) != 0 {
		t.Fatalf("questions were ended before a seat was: %d", len(got))
	}
	ended, err := bt.b.End("december")
	if err != nil || !sameKeys(ended, keysOf(seats[:2])) {
		t.Fatalf("ended: %v", err)
	}
	if got := bt.s3.taken(); !sameKeys(got, keysOf(seats[:2])) {
		t.Fatalf("the questions of %d seats were ended, and two seats were", len(got))
	}
	for _, s := range seats[:2] {
		if isLent(bt.b, s.Device(), "velero") || isLent(bt.b, s.Device(), "restic") {
			t.Fatal("a seat that was ended is lent with a bucket")
		}
	}
	if !isLent(bt.b, seats[2].Device(), "velero") {
		t.Fatal("ending one name ended another")
	}
	bt.counts(1, 1, 2)
	if _, err := bt.b.End("december"); err == nil || !strings.Contains(err.Error(), "ended already") {
		t.Fatalf("ended twice: %v", err)
	}
	if _, err := bt.b.End("february"); err == nil {
		t.Fatal("a name nothing is lent to was ended")
	}
	if got := bt.s3.taken(); len(got) != 0 {
		t.Fatal("questions were ended by an ending that was refused")
	}
	// What made a device be an ended seat is in the book no longer.
	file := string(bt.file())
	for i, txt := range l.Texts {
		if strings.Contains(file, txt) || strings.Contains(file, tail(txt)) {
			t.Fatalf("the text of ended seat %d is still in the file", i+1)
		}
	}
	if !strings.Contains(file, jan.Texts[0]) {
		t.Fatal("the text of a seat that is lent is not in the file")
	}
	// The name is free for new seats, and the ended ones stay ended.
	dec, err := bt.b.Lend(ctx, "december", []string{"restic"}, 1)
	if err != nil || dec.Again || dec.Seats[0] != seats[3].Device() {
		t.Fatalf("the name of ended seats, lent anew: %v", err)
	}
	bt.counts(0, 2, 2)
	if !sameKeys(bt.b.EndedSeats(), keysOf(seats[:2])) {
		t.Fatal("the ended seats are not the two that were ended")
	}

	// The agent starts again: the book is the file.
	list := bt.b.List()
	bt.open()
	if err := bt.b.Err(); err != nil {
		t.Fatal(err)
	}
	back := bt.b.List()
	if len(back) != 4 || len(list) != 4 {
		t.Fatalf("%d seats after a start, of %d", len(back), len(list))
	}
	for i := range list {
		a, b := list[i], back[i]
		if a.Device != b.Device || a.State != b.State || a.Name != b.Name || strings.Join(a.Buckets, " ") != strings.Join(b.Buckets, " ") || !a.Made.Equal(b.Made) || !a.Lent.Equal(b.Lent) || !a.Ended.Equal(b.Ended) {
			t.Fatalf("seat %d after a start: %+v, and was %+v", i+1, b, a)
		}
	}
	want := []string{Ended, Ended, Lent, Lent}
	for i, s := range back {
		if s.State != want[i] || s.Device != seats[i].Device() {
			t.Fatalf("seat %d is %s", i+1, s.State)
		}
	}
	if isLent(bt.b, seats[0].Device(), "velero") || !isLent(bt.b, seats[2].Device(), "velero") || !isLent(bt.b, seats[3].Device(), "restic") {
		t.Fatal("after a start a seat is lent otherwise")
	}

	// Revoked: the ended ones leave the book, and a lent one that was
	// revoked leaves too, its questions ended.
	n, err := bt.b.Revoked(append(keysOf(seats[:2]), seats[3].Device(), deviceOf(t, 6).ID()))
	if err != nil || n != 3 {
		t.Fatalf("%d seats left the book: %v", n, err)
	}
	if got := bt.s3.taken(); len(got) != 1 || got[0] != seats[3].Device() {
		t.Fatalf("the questions of the lent seat that was revoked: %d", len(got))
	}
	bt.counts(0, 1, 0)
	if isLent(bt.b, seats[3].Device(), "restic") {
		t.Fatal("a revoked seat is lent with a bucket")
	}
	if n, err := bt.b.Revoked(keysOf(seats[:2])); err != nil || n != 0 {
		t.Fatalf("revoked twice: %d, %v", n, err)
	}
}

// A bucket that is deleted is lent with no longer, so one made again under
// the name is not answered to the seats of the first.
func TestADeletedBucketIsLentWithNoLonger(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(2)
	if _, err := bt.b.Lend(ctx, "both", []string{"velero", "restic"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Lend(ctx, "one", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	if with, err := bt.b.Forget("velero"); err != nil || len(with) != 2 {
		t.Fatalf("%d seats were lent with the bucket: %v", len(with), err)
	}
	if with, err := bt.b.Forget("velero"); err != nil || len(with) != 0 {
		t.Fatalf("forgotten twice: %v", err)
	}
	if isLent(bt.b, seats[0].Device(), "velero") || isLent(bt.b, seats[1].Device(), "velero") || !isLent(bt.b, seats[0].Device(), "restic") {
		t.Fatal("the deleted bucket is still lent with, or the other is not")
	}
	bt.open()
	if err := bt.b.Err(); err != nil {
		t.Fatalf("a book with a seat lent with no bucket does not read: %v", err)
	}
	if isLent(bt.b, seats[1].Device(), "velero") {
		t.Fatal("after a start the deleted bucket is lent with again")
	}
	// The lending is still one: its seats are ended as any.
	if _, err := bt.b.Lend(ctx, "one", []string{"velero"}, 0); err == nil || !strings.Contains(err.Error(), "deleted") {
		t.Fatalf("the name of a lending whose bucket was deleted: %v", err)
	}
	if ended, err := bt.b.End("one"); err != nil || len(ended) != 1 {
		t.Fatalf("ending it: %v", err)
	}
}

// A seat that is not this device's to keep is not added, and then none of
// those given with it is.
func TestOnlyItsOwnSeatsAreAdded(t *testing.T) {
	bt := newBookTest(t)
	good, err := Make(bt.seed, "testnet", bt.self.Device, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(seed identity.Seed, network string, keeper identity.Key) *Seat {
		t.Helper()
		s, err := Make(seed, network, keeper, 2, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	changed := *good
	changed.Keeper = deviceOf(t, 7).ID()
	for what, bad := range map[string]*Seat{
		"another network":        mk(bt.seed, "othernet", bt.self.Device),
		"another member":         mk(testSeed(50), "testnet", bt.self.Device),
		"another keeping device": mk(bt.seed, "testnet", deviceOf(t, 7).ID()),
		"a keeper changed":       &changed,
		"a client's certificate": fixedSeat(t, identity.RoleClient),
	} {
		if err := bt.b.Add([]*Seat{good, bad}); err == nil {
			t.Errorf("%s: added", what)
		}
		bt.counts(0, 0, 0)
	}
	if _, err := os.Stat(BookFile(bt.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a file was written for seats that were refused")
	}
	if err := bt.b.Add([]*Seat{good}); err != nil {
		t.Fatal(err)
	}
	if err := bt.b.Add([]*Seat{good}); err == nil {
		t.Fatal("a seat was added twice")
	}
	if err := bt.b.Add([]*Seat{mk(bt.seed, "testnet", bt.self.Device), good}); err == nil {
		t.Fatal("a seat was added twice, with a new one")
	}
	bt.counts(1, 0, 0)
	if err := bt.b.Add(nil); err != nil {
		t.Fatal(err)
	}
}

// The book has a bound.
func TestTheBookHasABound(t *testing.T) {
	bt := newBookTest(t)
	var seats []*Seat
	for i := 0; i < MaxSeats; i++ {
		s, err := Make(bt.seed, "testnet", bt.self.Device, uint64(i), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		seats = append(seats, s)
	}
	if err := bt.b.Add(seats); err != nil {
		t.Fatal(err)
	}
	one, err := Make(bt.seed, "testnet", bt.self.Device, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := bt.b.Add([]*Seat{one}); err == nil {
		t.Fatal("a seat was added to a full book")
	}
	bt.counts(MaxSeats, 0, 0)
	bt.open()
	if err := bt.b.Err(); err != nil {
		t.Fatal(err)
	}
	bt.counts(MaxSeats, 0, 0)
}

// The guard of `seats lend` (an earlier agent beside this one that does
// not read what a seat writes) refuses a new lending and nothing else.
func TestTheGuardRefusesANewLending(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	refuse := false
	bt.b = Open(Config{Dir: bt.dir, Self: bt.self, Log: quiet(), Guard: func() error {
		if refuse {
			return errors.New("the earlier agent does not read it")
		}
		return nil
	}})
	bt.b.SetBuckets(bt.s3)
	bt.make(2)
	first, err := bt.b.Lend(ctx, "first", []string{"velero"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	refuse = true
	if _, err := bt.b.Lend(ctx, "second", []string{"velero"}, 1); err == nil || !strings.Contains(err.Error(), "earlier agent") {
		t.Fatalf("a new lending under the guard: %v", err)
	}
	bt.counts(1, 1, 0)
	again, err := bt.b.Lend(ctx, "first", []string{"velero"}, 1)
	if err != nil || again.Texts[0] != first.Texts[0] {
		t.Fatalf("the same name again under the guard: %v", err)
	}
	if _, err := bt.b.End("first"); err != nil {
		t.Fatalf("ending under the guard: %v", err)
	}
	// Without an S3 interface there is no bucket to lend with.
	bt.b.SetBuckets(nil)
	refuse = false
	if _, err := bt.b.Lend(ctx, "second", []string{"velero"}, 1); err == nil {
		t.Fatal("lent on a device with no S3 interface")
	}
}

// The file is read strictly. One that does not read lends nothing, is said
// to every command, and is not written over.
func TestTheBookIsReadStrictly(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(3)
	lent, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Lend(ctx, "old", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.End("old"); err != nil {
		t.Fatal(err)
	}
	good := bt.file()
	var f map[string]any
	if err := json.Unmarshal(good, &f); err != nil {
		t.Fatal(err)
	}

	// change gives the file with one thing changed in its JSON.
	change := func(edit func(f map[string]any, seats []map[string]any)) []byte {
		t.Helper()
		var f map[string]any
		if err := json.Unmarshal(good, &f); err != nil {
			t.Fatal(err)
		}
		var list []map[string]any
		for _, s := range f["seats"].([]any) {
			list = append(list, s.(map[string]any))
		}
		edit(f, list)
		out, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	foreign, err := Make(bt.seed, "testnet", deviceOf(t, 7).ID(), 9, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreignText, err := foreign.Text()
	if err != nil {
		t.Fatal(err)
	}
	// Seat 1 is lent (december), seat 2 is ended (old), seat 3 is free.
	bad := map[string][]byte{
		"not JSON":                []byte("seats"),
		"an empty file":           nil,
		"more after it":           append(append([]byte{}, good...), []byte("{}")...),
		"a later version":         change(func(f map[string]any, _ []map[string]any) { f["version"] = 2 }),
		"no version":              change(func(f map[string]any, _ []map[string]any) { delete(f, "version") }),
		"a word at the top":       change(func(f map[string]any, _ []map[string]any) { f["shared"] = true }),
		"a word in a seat":        change(func(_ map[string]any, s []map[string]any) { s[0]["read_only"] = true }),
		"a seat that is null":     change(func(f map[string]any, _ []map[string]any) { f["seats"] = []any{nil} }),
		"a device that is no key": change(func(_ map[string]any, s []map[string]any) { s[2]["device"] = "abc" }),
		"a device in capitals":    change(func(_ map[string]any, s []map[string]any) { s[2]["device"] = strings.ToUpper(s[2]["device"].(string)) }),
		"a seat twice":            change(func(f map[string]any, s []map[string]any) { f["seats"] = []any{s[2], s[2]} }),
		"a seat under another's key": change(func(_ map[string]any, s []map[string]any) {
			s[2]["device"] = s[0]["device"]
			s[0]["device"] = seats[2].Device().String()
		}),
		"a seat another device keeps": change(func(_ map[string]any, s []map[string]any) {
			s[2]["device"] = foreign.Device().String()
			s[2]["seat"] = foreignText
		}),
		"a free seat without its text":     change(func(_ map[string]any, s []map[string]any) { delete(s[2], "seat") }),
		"a lent seat without its text":     change(func(_ map[string]any, s []map[string]any) { delete(s[0], "seat") }),
		"a text that is cut":               change(func(_ map[string]any, s []map[string]any) { s[2]["seat"] = s[2]["seat"].(string)[:200] }),
		"an ended seat with its text":      change(func(_ map[string]any, s []map[string]any) { s[1]["seat"] = lent.Texts[0] }),
		"an ended seat with no name":       change(func(_ map[string]any, s []map[string]any) { delete(s[1], "name") }),
		"an ended seat that was not lent":  change(func(_ map[string]any, s []map[string]any) { delete(s[1], "lent") }),
		"a lent seat with no date":         change(func(_ map[string]any, s []map[string]any) { delete(s[0], "lent") }),
		"a free seat with a bucket":        change(func(_ map[string]any, s []map[string]any) { s[2]["buckets"] = []any{"velero"} }),
		"a free seat with a date of loan":  change(func(_ map[string]any, s []map[string]any) { s[2]["lent"] = s[0]["lent"] }),
		"a seat with no date":              change(func(_ map[string]any, s []map[string]any) { delete(s[2], "made") }),
		"a name that is none":              change(func(_ map[string]any, s []map[string]any) { s[0]["name"] = "a b" }),
		"a bucket that is none":            change(func(_ map[string]any, s []map[string]any) { s[0]["buckets"] = []any{"Velero"} }),
		"a bucket twice":                   change(func(_ map[string]any, s []map[string]any) { s[0]["buckets"] = []any{"velero", "velero"} }),
		"buckets out of order":             change(func(_ map[string]any, s []map[string]any) { s[0]["buckets"] = []any{"velero", "restic"} }),
		"a bucket that is a number":        change(func(_ map[string]any, s []map[string]any) { s[0]["buckets"] = []any{7} }),
		"seats that are no list":           change(func(f map[string]any, _ []map[string]any) { f["seats"] = "none" }),
		"an ended word that is no date":    change(func(_ map[string]any, s []map[string]any) { s[1]["ended"] = true }),
		"another device's book, by member": nil, // made below
	}
	other := newBookTest(t)
	other.seed = testSeed(60)
	other.self.Member = other.seed.MemberKey()
	other.open()
	other.make(1)
	bad["another device's book, by member"] = other.file()

	for what, raw := range bad {
		dir := t.TempDir()
		if err := os.WriteFile(BookFile(dir), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		logged := &bytes.Buffer{}
		b := Open(Config{Dir: dir, Self: bt.self, Log: slog.New(slog.NewTextHandler(logged, nil))})
		b.SetBuckets(bt.s3)
		if b.Err() == nil {
			t.Errorf("%s: the book read", what)
			continue
		}
		for _, s := range seats {
			if isLent(b, s.Device(), "velero") {
				t.Errorf("%s: a seat of a book that does not read is lent with a bucket", what)
			}
		}
		if len(b.List()) != 0 || len(b.Lendings()) != 0 || len(b.EndedSeats()) != 0 {
			t.Errorf("%s: a book that does not read lists seats", what)
		}
		one, err := Make(bt.seed, "testnet", bt.self.Device, 1, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Add([]*Seat{one}); err == nil {
			t.Errorf("%s: a seat was added", what)
		}
		if _, err := b.Lend(ctx, "january", []string{"velero"}, 1); err == nil {
			t.Errorf("%s: a seat was lent", what)
		}
		if _, err := b.End("december"); err == nil {
			t.Errorf("%s: a name was ended", what)
		}
		if _, err := b.Revoked(keysOf(seats)); err == nil {
			t.Errorf("%s: seats were taken out", what)
		}
		// A book that does not read cannot say that it lends a bucket
		// no longer: the bucket is then not deleted (internal/s3).
		if with, err := b.Forget("velero"); err == nil || len(with) != 0 {
			t.Errorf("%s: a bucket was forgotten: %v", what, err)
		}
		after, err := os.ReadFile(BookFile(dir))
		if err != nil || !bytes.Equal(after, raw) {
			t.Errorf("%s: the file that does not read was written over", what)
		}
		// What is said of it names the file and holds nothing of a seat.
		if said := b.Err().Error(); !strings.Contains(said, "seats.json") || strings.Contains(said, tail(lent.Texts[0])) {
			t.Errorf("%s: what is said of the file: %s", what, said[:min(len(said), 80)])
		}
	}

	// The good file reads, as it is and with its words in another order.
	for what, raw := range map[string][]byte{"as it was written": good, "written again": change(func(map[string]any, []map[string]any) {})} {
		dir := t.TempDir()
		if err := os.WriteFile(BookFile(dir), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		b := Open(Config{Dir: dir, Self: bt.self, Log: quiet()})
		if err := b.Err(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if !isLent(b, seats[0].Device(), "velero") || isLent(b, seats[1].Device(), "velero") || isLent(b, seats[2].Device(), "velero") {
			t.Fatalf("%s: the seats are lent otherwise", what)
		}
	}
	// No file is an empty book, and none is made by reading it.
	dir := t.TempDir()
	b := Open(Config{Dir: dir, Self: bt.self, Log: quiet()})
	if b.Err() != nil || len(b.List()) != 0 {
		t.Fatal("a data directory with no book")
	}
	if _, err := os.Stat(BookFile(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reading a book that is not there made one")
	}
}

// The file is for its owner alone: it holds the seats.
func TestTheBookIsForItsOwnerAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file's mode says nothing of who reads it on Windows")
	}
	bt := newBookTest(t)
	bt.make(1)
	st, err := os.Stat(BookFile(bt.dir))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("the book has the mode %v", st.Mode().Perm())
	}
	if _, err := os.Stat(BookFile(bt.dir) + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the file it was written beside is left")
	}
}

// The log says that seats were made, lent, ended and revoked, with each
// seat's short device name. It names no bucket and no lending, and holds
// nothing of a seat: not its text and not its whole key.
func TestTheLogHoldsNothingOfASeat(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	bt.s3.keeps["bucket-of-the-test"] = true
	seats := bt.make(3)
	l, err := bt.b.Lend(ctx, "name-of-the-lending", []string{"bucket-of-the-test"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Lend(ctx, "name-of-the-lending", []string{"bucket-of-the-test"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Lend(ctx, "name-of-the-lending", []string{"velero"}, 0); err == nil {
		t.Fatal("lent with other buckets")
	}
	if with, err := bt.b.Forget("bucket-of-the-test"); err != nil || len(with) != 2 {
		t.Fatalf("the bucket was lent with two seats: %v", err)
	}
	if _, err := bt.b.End("name-of-the-lending"); err != nil {
		t.Fatal(err)
	}
	if _, err := bt.b.Revoked(keysOf(seats[:2])); err != nil {
		t.Fatal(err)
	}
	logged := bt.log.String()
	for _, want := range []string{"seats were made", "seats were lent", "seats were ended", "seats were revoked", seats[0].Device().Short(), seats[1].Device().Short()} {
		if !strings.Contains(logged, want) {
			t.Errorf("the log does not say %q", want)
		}
	}
	for what, no := range map[string]string{
		"a bucket":          "bucket-of-the-test",
		"a lending's name":  "name-of-the-lending",
		"a seat's prefix":   textPrefix,
		"a seat's text":     tail(l.Texts[0]),
		"a seat's key":      seats[0].Device().String(),
		"the keeping key":   bt.self.Device.String(),
		"the member's key":  bt.self.Member.String(),
		"another seat's id": seats[1].Device().String(),
	} {
		if strings.Contains(logged, no) {
			t.Errorf("the log holds %s", what)
		}
	}
}

// Asking while the book changes: for the race detector.
func TestTheBookIsAskedWhileItChanges(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(8)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				for _, s := range seats {
					isLent(bt.b, s.Device(), "velero")
				}
				bt.b.Lendings()
				bt.b.List()
				bt.b.Count()
			}
		}()
	}
	for i, name := range []string{"a", "b", "c", "d"} {
		if _, err := bt.b.Lend(ctx, name, []string{"velero"}, 2); err != nil {
			t.Error(err)
		}
		if i%2 == 0 {
			if _, err := bt.b.End(name); err != nil {
				t.Error(err)
			}
		}
	}
	close(stop)
	wg.Wait()
	bt.counts(0, 4, 4)
}

// A bucket that is deleted while it is being lent is lent with nothing:
// it was there when the lending was asked for, it was gone before the
// lending was written, so nothing forgot the lending, and the book finds
// that out and takes the lending back. The seats are free again, and
// their texts were handed to nobody.
func TestABucketDeletedWhileItIsLent(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(2)
	// Two buckets, so two questions before the lending is written and
	// two after: the bucket goes after the second.
	bt.s3.asked = func(n int) {
		if n != 2 {
			return
		}
		if with, err := bt.b.Forget("velero"); err != nil {
			t.Errorf("forgetting a bucket that is deleted: %v", err)
		} else if len(with) != 2 {
			// The lending is written by now, and the deletion finds it.
			t.Errorf("the deletion found %d seats lent with the bucket", len(with))
		}
		bt.s3.mu.Lock()
		delete(bt.s3.keeps, "velero")
		bt.s3.mu.Unlock()
	}
	l, err := bt.b.Lend(ctx, "january", []string{"restic", "velero"}, 2)
	if err == nil || l != nil || !strings.Contains(err.Error(), "None was lent") {
		t.Fatalf("a lending with a bucket that was deleted meanwhile: %v", err)
	}
	bt.s3.asked = nil
	bt.counts(2, 0, 0)
	for _, s := range seats {
		if isLent(bt.b, s.Device(), "velero") || isLent(bt.b, s.Device(), "restic") {
			t.Fatal("a seat of a lending that was taken back is lent with a bucket")
		}
	}
	// As a start reads it, too.
	bt.open()
	bt.counts(2, 0, 0)
	// The seats are lent again as any free seat is.
	if _, err := bt.b.Lend(ctx, "january", []string{"restic"}, 2); err != nil {
		t.Fatalf("the seats of a lending that was taken back: %v", err)
	}

	// The other order: the bucket goes between the question and the
	// writing, when there is no lending for the deletion to find.
	bt = newBookTest(t)
	seats = bt.make(1)
	bt.s3.answered = func(n int) {
		if n != 0 {
			return
		}
		if with, err := bt.b.Forget("velero"); err != nil || len(with) != 0 {
			t.Errorf("a deletion before the lending was written: %d seats, %v", len(with), err)
		}
		bt.s3.mu.Lock()
		delete(bt.s3.keeps, "velero")
		bt.s3.mu.Unlock()
	}
	if _, err := bt.b.Lend(ctx, "january", []string{"velero"}, 1); err == nil || !strings.Contains(err.Error(), "None was lent") {
		t.Fatalf("a lending whose bucket went before it was written: %v", err)
	}
	bt.counts(1, 0, 0)
	if isLent(bt.b, seats[0].Device(), "velero") {
		t.Fatal("a seat is lent with a bucket that went before the lending was written")
	}
	bt.open()
	bt.counts(1, 0, 0)
}

// A bucket is forgotten in the file or not at all: when the book cannot
// be written, the lending stays in force and the caller is told, which
// keeps the bucket from being deleted.
func TestABucketIsForgottenInTheFileOrNotAtAll(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(1)
	if _, err := bt.b.Lend(ctx, "january", []string{"velero"}, 1); err != nil {
		t.Fatal(err)
	}
	before := bt.file()
	// What the book writes beside its file is a folder: no write.
	block := BookFile(bt.dir) + ".tmp"
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	if with, err := bt.b.Forget("velero"); err == nil || len(with) != 0 {
		t.Fatalf("a bucket was forgotten in a book that was not written: %v", err)
	}
	if !isLent(bt.b, seats[0].Device(), "velero") {
		t.Fatal("the lending was forgotten in memory and not in the file")
	}
	if !bytes.Equal(before, bt.file()) {
		t.Fatal("the file changed")
	}
	// A bucket no seat is lent with needs no write.
	if with, err := bt.b.Forget("restic"); err != nil || len(with) != 0 {
		t.Fatalf("forgetting a bucket that is not lent: %v", err)
	}
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if with, err := bt.b.Forget("velero"); err != nil || len(with) != 1 {
		t.Fatalf("forgetting once the book writes: %v", err)
	}
	if isLent(bt.b, seats[0].Device(), "velero") {
		t.Fatal("still lent")
	}
}

// The same name lent by two commands at once, one that says how many
// seats and one that does not: the second is answered the seats of the
// first, as it is when it is asked afterwards.
func TestTheSameNameLentBesideItself(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	bt.make(3)
	var beside *Lending
	bt.s3.asked = func(n int) {
		if n != 0 {
			return
		}
		// While the one without a count asks about its bucket, the one
		// with a count lends.
		bt.s3.mu.Lock()
		bt.s3.asked = nil
		bt.s3.mu.Unlock()
		l, err := bt.b.Lend(ctx, "january", []string{"velero"}, 3)
		if err != nil {
			t.Errorf("the lending beside: %v", err)
		}
		beside = l
	}
	l, err := bt.b.Lend(ctx, "january", []string{"velero"}, 0)
	if err != nil || l == nil || !l.Again || beside == nil || len(l.Seats) != 3 {
		t.Fatalf("the same name lent beside itself with no count: %v", err)
	}
	for i := range l.Texts {
		if l.Texts[i] != beside.Texts[i] {
			t.Fatal("the two were answered other seats")
		}
	}
	bt.counts(0, 3, 0)
}

// A lending that only reads (RFC 0005, step 6): the seats are lent with
// the bucket, and Lent says in the same answer that they change nothing
// in it. Such a lending makes the book version 2, which an agent from
// before does not read; a book without one is version 1, as it was.
func TestALendingThatOnlyReads(t *testing.T) {
	ctx := context.Background()
	bt := newBookTest(t)
	seats := bt.make(4)

	// A book in which no lending only reads is version 1.
	both, err := bt.b.Lend(ctx, "december", []string{"velero"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if both.ReadOnly {
		t.Fatal("a lending that was not asked to read only says it does")
	}
	before := bt.file()
	if !bytes.Contains(before, []byte(`"version": 1`)) || bytes.Contains(before, []byte("read_only")) {
		t.Fatalf("a book in which no lending only reads is not version 1 as it was")
	}

	only, err := bt.b.LendReadOnly(ctx, "restore", []string{"velero", "restic"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !only.ReadOnly || only.Again || len(only.Seats) != 2 || len(only.Texts) != 2 {
		t.Fatalf("lent to read only: read only %v, again %v, %d seats and %d texts", only.ReadOnly, only.Again, len(only.Seats), len(only.Texts))
	}
	bt.counts(1, 3, 0)
	if raw := bt.file(); !bytes.Contains(raw, []byte(`"version": 2`)) || bytes.Count(raw, []byte(`"read_only": true`)) != 2 {
		t.Fatal("a book in which a lending only reads is not version 2, with the word on its two seats")
	}
	// The one answer says both.
	if lent, ro := bt.b.Lent(seatCert(seats[0].Device()), "velero"); !lent || ro {
		t.Fatalf("the seat lent to read, write and delete: lent %v, read only %v", lent, ro)
	}
	for _, k := range only.Seats {
		for _, bk := range []string{"velero", "restic"} {
			if lent, ro := bt.b.Lent(seatCert(k), bk); !lent || !ro {
				t.Fatalf("a seat lent to read only, with %s: lent %v, read only %v", bk, lent, ro)
			}
		}
		// A bucket it was not lent with: neither.
		if lent, ro := bt.b.Lent(seatCert(k), "other"); lent || ro {
			t.Fatalf("a seat lent to read only, with a bucket it was not lent with: lent %v, read only %v", lent, ro)
		}
	}
	if lent, ro := bt.b.Lent(seatCert(seats[3].Device()), "velero"); lent || ro {
		t.Fatal("a free seat is lent")
	}
	if ro := bt.b.ReadOnly(); len(ro) != 1 || !ro["restore"] {
		t.Fatalf("the names lent to read only: %v", ro)
	}
	for _, st := range bt.b.List() {
		if want := st.Name == "restore"; st.ReadOnly != want {
			t.Fatalf("the list says of a seat lent to %q: read only %v", st.Name, st.ReadOnly)
		}
	}

	// The same name again: the same seats, and nothing changes. Asked the
	// other way, it is refused, and so is the first name to read only.
	again, err := bt.b.LendReadOnly(ctx, "restore", []string{"restic", "velero"}, 0)
	if err != nil || !again.Again || !again.ReadOnly || !sameKeys(again.Seats, only.Seats) {
		t.Fatalf("the name again: %v", err)
	}
	if _, err := bt.b.Lend(ctx, "restore", []string{"restic", "velero"}, 0); err == nil || !strings.Contains(err.Error(), "to read only") {
		t.Fatalf("a name lent to read only was lent again to change: %v", err)
	}
	if _, err := bt.b.LendReadOnly(ctx, "december", []string{"velero"}, 0); err == nil || !strings.Contains(err.Error(), "A lending is not changed") {
		t.Fatalf("a name lent to change was lent again to read only: %v", err)
	}
	if lent, ro := bt.b.Lent(seatCert(seats[0].Device()), "velero"); !lent || ro {
		t.Fatal("a refused lending changed what the first seat may do")
	}
	// The log says how many and to read only, and names neither.
	if said := bt.log.String(); !strings.Contains(said, "read_only=true") || strings.Contains(said, "restore") || strings.Contains(said, "velero") {
		t.Fatal("the log of a lending that only reads")
	}

	// The book read again says the same.
	v2 := bt.file()
	bt.open()
	if err := bt.b.Err(); err != nil {
		t.Fatal(err)
	}
	for _, k := range only.Seats {
		if lent, ro := bt.b.Lent(seatCert(k), "restic"); !lent || !ro {
			t.Fatal("the book read again lends the seat otherwise")
		}
	}
	if lent, ro := bt.b.Lent(seatCert(seats[0].Device()), "velero"); !lent || ro {
		t.Fatal("the book read again lends the first seat otherwise")
	}

	// What version 2 is read as, strictly.
	change := func(edit func(f map[string]any, seats []map[string]any)) []byte {
		t.Helper()
		var f map[string]any
		if err := json.Unmarshal(v2, &f); err != nil {
			t.Fatal(err)
		}
		var list []map[string]any
		for _, s := range f["seats"].([]any) {
			list = append(list, s.(map[string]any))
		}
		edit(f, list)
		out, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	// Seat 1 is lent to change, seats 2 and 3 to read only, seat 4 is free.
	bad := map[string][]byte{
		"version 1 with the word":       change(func(f map[string]any, _ []map[string]any) { f["version"] = 1 }),
		"version 3":                     change(func(f map[string]any, _ []map[string]any) { f["version"] = 3 }),
		"version 2 without the word":    change(func(_ map[string]any, s []map[string]any) { delete(s[1], "read_only"); delete(s[2], "read_only") }),
		"version 2 with the word false": change(func(_ map[string]any, s []map[string]any) { s[1]["read_only"] = false; s[2]["read_only"] = false }),
		"a free seat that only reads":   change(func(_ map[string]any, s []map[string]any) { s[3]["read_only"] = true }),
		"the word that is no yes or no": change(func(_ map[string]any, s []map[string]any) { s[1]["read_only"] = "yes" }),
		"another word in a seat":        change(func(_ map[string]any, s []map[string]any) { s[1]["write_only"] = true }),
		"an ended seat that only reads": change(func(_ map[string]any, s []map[string]any) { delete(s[1], "seat"); s[1]["ended"] = s[1]["lent"] }),
		"a free seat with the word only": change(func(_ map[string]any, s []map[string]any) {
			delete(s[1], "read_only")
			delete(s[2], "read_only")
			s[3]["read_only"] = true
		}),
	}
	for what, raw := range bad {
		dir := t.TempDir()
		if err := os.WriteFile(BookFile(dir), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		b := Open(Config{Dir: dir, Self: bt.self, Log: quiet()})
		b.SetBuckets(bt.s3)
		if b.Err() == nil {
			t.Errorf("%s: the book read", what)
			continue
		}
		for _, s := range seats {
			if lent, ro := b.Lent(seatCert(s.Device()), "velero"); lent || ro {
				t.Errorf("%s: a seat of a book that does not read is lent", what)
			}
		}
		if len(b.ReadOnly()) != 0 {
			t.Errorf("%s: a book that does not read names a lending", what)
		}
		if _, err := b.LendReadOnly(ctx, "january", []string{"velero"}, 1); err == nil {
			t.Errorf("%s: a seat was lent", what)
		}
		if after, err := os.ReadFile(BookFile(dir)); err != nil || !bytes.Equal(after, raw) {
			t.Errorf("%s: the file that does not read was written over", what)
		}
	}
	// As it was written, and written again with its words in another
	// order, it reads.
	for what, raw := range map[string][]byte{"as it was written": v2, "written again": change(func(map[string]any, []map[string]any) {})} {
		dir := t.TempDir()
		if err := os.WriteFile(BookFile(dir), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Open(Config{Dir: dir, Self: bt.self, Log: quiet()}).Err(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	// A bucket that is deleted is lent with no longer, to read as to
	// change; the seats stay lent to read only, with the other.
	if _, err := bt.b.Forget("velero"); err != nil {
		t.Fatal(err)
	}
	if lent, ro := bt.b.Lent(seatCert(only.Seats[0]), "velero"); lent || ro {
		t.Fatal("a deleted bucket is still lent to read")
	}
	if lent, ro := bt.b.Lent(seatCert(only.Seats[0]), "restic"); !lent || !ro {
		t.Fatal("the other bucket of the lending is lent otherwise")
	}

	// Ended, the seats are lent with nothing, and nothing says any more
	// what they were lent for: the book is version 1 again, which an
	// agent from before reads, and in which those seats are ended.
	ended, err := bt.b.End("restore")
	if err != nil || !sameKeys(ended, only.Seats) {
		t.Fatalf("ending the lending that only reads: %v", err)
	}
	for _, k := range only.Seats {
		if lent, ro := bt.b.Lent(seatCert(k), "restic"); lent || ro {
			t.Fatal("an ended seat is lent")
		}
	}
	if raw := bt.file(); !bytes.Contains(raw, []byte(`"version": 1`)) || bytes.Contains(raw, []byte("read_only")) {
		t.Fatal("the book is not version 1 again once no lending only reads")
	}
	if len(bt.b.ReadOnly()) != 0 {
		t.Fatal("an ended lending is named as one that only reads")
	}
	// The name is free for other seats, to read only too: what is never
	// lent again is the seats that were ended.
	if _, err := bt.b.LendReadOnly(ctx, "restore", []string{"restic"}, 1); err != nil {
		t.Fatalf("the name again, for another seat: %v", err)
	}
	for _, k := range only.Seats {
		if lent, _ := bt.b.Lent(seatCert(k), "restic"); lent {
			t.Fatal("an ended seat was lent again")
		}
	}

	// A lending that was taken back, its bucket having gone in between,
	// leaves nothing of the word.
	bt2 := newBookTest(t)
	bt2.make(1)
	bt2.s3.answered = func(n int) {
		if n == 0 {
			bt2.s3.mu.Lock()
			delete(bt2.s3.keeps, "velero")
			bt2.s3.mu.Unlock()
		}
	}
	if _, err := bt2.b.LendReadOnly(ctx, "january", []string{"velero"}, 1); err == nil {
		t.Fatal("a seat was lent with a bucket that went while it was lent")
	}
	bt2.counts(1, 0, 0)
	if raw := bt2.file(); bytes.Contains(raw, []byte("read_only")) || !bytes.Contains(raw, []byte(`"version": 1`)) {
		t.Fatal("a lending taken back left its word in the book")
	}
}

// seatCert is the certificate of a seat the member signed, as the mesh
// hands it to the book once it verified it: the book goes by the key
// and the role, and verifies nothing again.
func seatCert(k identity.Key) *identity.SignedCertificate {
	return &identity.SignedCertificate{Certificate: identity.Certificate{Device: k, Roles: []string{identity.RoleSeat}}}
}
