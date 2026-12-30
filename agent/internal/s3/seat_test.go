package s3

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// hearAs is hear, for a peer with its certificate.
func hearAs(t *testing.T, s *Service, from identity.Peer, q question) *heard {
	t.Helper()
	q.V = askVersion
	raw, err := identity.Marshal(&q)
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Kept(context.Background(), from, raw)
	if err != nil {
		t.Fatal(err)
	}
	var h heard
	if err := identity.Unmarshal(out, &h); err != nil {
		t.Fatalf("an answer that does not read: %v", err)
	}
	return &h
}

// A seat (RFC 0005) is answered for the buckets it was lent with and for
// no other. On a device with no book of seats none is lent: a bucket
// shared with every device of the member is not shared with a seat, nor
// is one shared with the seat's own device by name. Each is answered as a
// bucket that is not there, and nothing a seat asked for is made. The
// same device without the seat's certificate is answered.
func TestASeatIsAnsweredForNoBucketWithoutABook(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k := n.device(own, nil)
	k.must(k.do("PUT", "/forall", nil, nil, nil), 200)
	k.must(k.do("PUT", "/byname", nil, nil, nil), 200)
	k.put("forall", "kept", []byte("kept"))
	k.put("byname", "kept", []byte("kept"))

	var seed identity.Seed
	seed[0] = 41
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: time.Now(), Serial: 4})
	if err != nil {
		t.Fatal(err)
	}
	seat := identity.Peer{Device: dev.ID(), Member: seed.MemberKey(), Certificate: cert}
	plain := identity.Peer{Device: dev.ID(), Member: seed.MemberKey()}

	if _, err := k.s.Share(ctx, "forall", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "byname", []identity.Key{dev.ID()}); err != nil {
		t.Fatal(err)
	}
	gone := hearAs(t, k.s, seat, question{Op: askList, Bucket: "nothing"})
	if gone.Status != 403 || gone.Code != "AccessDenied" {
		t.Fatalf("a bucket that is not there: %+v", gone)
	}
	for _, bucket := range []string{"forall", "byname"} {
		for what, h := range map[string]*heard{
			"its listing": hearAs(t, k.s, seat, question{Op: askList, Bucket: bucket, Max: 10}),
			"an entry":    hearAs(t, k.s, seat, question{Op: askEntry, Bucket: bucket, Key: "kept"}),
			"its uploads": hearAs(t, k.s, seat, question{Op: askUpload, Bucket: bucket}),
			"a change":    hearAs(t, k.s, seat, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opDelete, Bucket: bucket, Key: "kept"}}}),
		} {
			if h.Status != gone.Status || h.Code != gone.Code || h.Message != gone.Message || len(h.Items) != 0 || h.Entry != nil || h.Upload != nil || len(h.Uploads) != 0 {
				t.Errorf("a seat asked the bucket %q for %s and was not answered as for a bucket that is not there: %+v", bucket, what, h)
			}
		}
		// The same device, were it no seat, is answered: the bucket is
		// shared with it, and the object the seat asked to delete is there.
		h := hearAs(t, k.s, plain, question{Op: askList, Bucket: bucket, Max: 10})
		if h.Status != 0 || len(h.Items) != 1 || h.Items[0].Key != "kept" {
			t.Errorf("a device that is no seat asked the bucket %q for its listing: %+v", bucket, h)
		}
	}
}

// lender is a keeping device with its book of seats, and the phrase its
// seats are made with.
type lender struct {
	*sharer
	t    *testing.T
	seed identity.Seed
	book *seat.Book
	dir  string // the book's
}

// newLender starts the fake's own device with a book of seats.
// isLent is Lent's first answer: whether the seat is lent with the bucket.
func isLent(b *seat.Book, k identity.Key, bucket string) bool {
	lent, _ := b.Lent(seatCert(k), bucket)
	return lent
}

func newLender(t *testing.T, n *shareNet, change func(*ServiceConfig)) *lender {
	t.Helper()
	_, own := ids()
	l := &lender{t: t}
	l.seed[0] = 41
	dir := t.TempDir()
	l.dir = dir
	l.book = seat.Open(seat.Config{Dir: dir, Self: seat.Self{Network: "testnet", Member: l.seed.MemberKey(), Device: own}, Log: n.log})
	if err := l.book.Err(); err != nil {
		t.Fatal(err)
	}
	l.sharer = n.device(own, func(c *ServiceConfig) {
		c.Seats = l.book
		if change != nil {
			change(c)
		}
	})
	l.book.SetBuckets(l.s)
	return l
}

// seats makes n seats with the phrase and puts them in the book, as
// `seats make` does. Each comes back as the peer a connection of it is.
func (l *lender) seats(n int) []identity.Peer {
	l.t.Helper()
	_, own := ids()
	var made []*seat.Seat
	var out []identity.Peer
	for i := 0; i < n; i++ {
		s, err := seat.Make(l.seed, "testnet", own, uint64(10+i), time.Now())
		if err != nil {
			l.t.Fatal(err)
		}
		made = append(made, s)
		cert := s.Certificate
		out = append(out, identity.Peer{Device: s.Device(), Member: s.Member(), Certificate: &cert})
	}
	if err := l.book.Add(made); err != nil {
		l.t.Fatal(err)
	}
	return out
}

// answeredAlike fails unless every answer is the one given for a bucket
// that is not there.
func answeredAlike(t *testing.T, who string, gone *heard, answers map[string]*heard) {
	t.Helper()
	for what, h := range answers {
		if h.Status != gone.Status || h.Code != gone.Code || h.Message != gone.Message || len(h.Items) != 0 || h.Entry != nil || h.Upload != nil || len(h.Uploads) != 0 {
			t.Errorf("%s asked for %s and was not answered as for a bucket that is not there: %+v", who, what, h)
		}
	}
}

// everything is what a device may ask about a bucket, each asked once.
func everything(t *testing.T, s *Service, from identity.Peer, bucket string) map[string]*heard {
	t.Helper()
	return map[string]*heard{
		bucket + ": its listing": hearAs(t, s, from, question{Op: askList, Bucket: bucket, Max: 10}),
		bucket + ": an entry":    hearAs(t, s, from, question{Op: askEntry, Bucket: bucket, Key: "kept"}),
		bucket + ": its uploads": hearAs(t, s, from, question{Op: askUpload, Bucket: bucket}),
		bucket + ": a change":    hearAs(t, s, from, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opDelete, Bucket: bucket, Key: "kept"}}}),
	}
}

// A bucket is shared with a seat by lending, and in no other way. A seat
// that is lent is answered for the buckets it was lent with: what it
// asks is answered and what it changes is made. It is answered for no
// other bucket, shared with every device or with its own key or with
// nobody, and each of those is answered as a bucket that is not there. A
// seat that is free, one of another device's book and one that was ended
// are answered for none.
func TestASeatIsAnsweredForTheBucketsItWasLentWith(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	for _, b := range []string{"lent", "second", "forall", "byname", "alone"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "kept", []byte("kept"))
		k.put(b, "stays", []byte("stays"))
	}
	seats := k.seats(3)
	a, b, free := seats[0], seats[1], seats[2]
	if _, err := k.s.Share(ctx, "forall", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "byname", []identity.Key{a.Device, b.Device, free.Device}); err != nil {
		t.Fatal(err)
	}
	gone := hearAs(t, k.s, a, question{Op: askList, Bucket: "nothing"})
	if gone.Status != 403 || gone.Code != "AccessDenied" {
		t.Fatalf("a bucket that is not there: %+v", gone)
	}

	// Nothing is lent yet: every seat of the book is answered for none.
	for _, bucket := range []string{"lent", "second", "forall", "byname", "alone"} {
		for _, s := range seats {
			answeredAlike(t, "a seat that is not lent", gone, everything(t, k.s, s, bucket))
		}
	}
	for _, bucket := range []string{"lent", "second", "forall", "byname", "alone"} {
		k.must(k.do("HEAD", "/"+bucket+"/kept", nil, nil, nil), 200)
	}

	if _, err := k.book.Lend(ctx, "one", []string{"lent", "second"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := k.book.Lend(ctx, "two", []string{"second"}, 1); err != nil {
		t.Fatal(err)
	}
	// Seat a: lent and second. Seat b: second. The free one: none.
	for _, c := range []struct {
		who     string
		seat    identity.Peer
		buckets map[string]bool
	}{
		{"the seat lent with two buckets", a, map[string]bool{"lent": true, "second": true}},
		{"the seat lent with one bucket", b, map[string]bool{"second": true}},
		{"the free seat", free, nil},
	} {
		for _, bucket := range []string{"lent", "second", "forall", "byname", "alone", "nothing"} {
			if !c.buckets[bucket] {
				answeredAlike(t, c.who, gone, everything(t, k.s, c.seat, bucket))
				continue
			}
			h := hearAs(t, k.s, c.seat, question{Op: askList, Bucket: bucket, Max: 10})
			if h.Status != 0 || len(h.Items) == 0 {
				t.Errorf("%s asked for the listing of %s: %+v", c.who, bucket, h)
			}
			if h := hearAs(t, k.s, c.seat, question{Op: askEntry, Bucket: bucket, Key: "stays"}); h.Status != 0 || h.Entry == nil {
				t.Errorf("%s asked for an entry of %s: %+v", c.who, bucket, h)
			}
			if h := hearAs(t, k.s, c.seat, question{Op: askUpload, Bucket: bucket}); h.Status != 0 {
				t.Errorf("%s asked for the uploads of %s: %+v", c.who, bucket, h)
			}
		}
	}
	// Nothing was made of what was refused, and what a lent seat changes
	// is made.
	for _, bucket := range []string{"lent", "second", "forall", "byname", "alone"} {
		k.must(k.do("HEAD", "/"+bucket+"/kept", nil, nil, nil), 200)
	}
	if h := hearAs(t, k.s, a, question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "kept"}}}); h.Status != 0 {
		t.Fatalf("a lent seat's change: %+v", h)
	}
	k.must(k.do("HEAD", "/lent/kept", nil, nil, nil), 404)
	k.must(k.do("HEAD", "/lent/stays", nil, nil, nil), 200)
	// A change of one bucket asked under the name of another is none.
	if h := hearAs(t, k.s, b, question{Op: askChange, Bucket: "second", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "stays"}}}); h.Status == 0 {
		t.Fatal("a seat changed a bucket it was not lent with, under the name of one it was")
	}
	k.must(k.do("HEAD", "/lent/stays", nil, nil, nil), 200)
	// What cannot be asked by any device cannot be asked by a seat.
	for _, op := range []string{opMake, opRemove, opPoint} {
		if h := hearAs(t, k.s, a, question{Op: askChange, Bucket: "lent", Recs: []record{{Op: op, Bucket: "lent"}}}); h.Status == 0 {
			t.Fatalf("a seat made, deleted or pointed a bucket (%s)", op)
		}
	}

	// A seat of another device's book, of the same member: its key is in
	// no book here.
	other, err := seat.Make(k.seed, "testnet", deviceKey(9), 99, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cert := other.Certificate
	stranger := identity.Peer{Device: other.Device(), Member: other.Member(), Certificate: &cert}
	for _, bucket := range []string{"lent", "second", "forall"} {
		answeredAlike(t, "a seat of another device's book", gone, everything(t, k.s, stranger, bucket))
	}
	// The key of a lent seat without a seat's certificate is a device as
	// any other: the book says nothing of it.
	plain := identity.Peer{Device: a.Device, Member: a.Member}
	answeredAlike(t, "a device with a lent seat's key and no seat's certificate", gone, everything(t, k.s, plain, "lent"))
	if h := hearAs(t, k.s, plain, question{Op: askList, Bucket: "byname", Max: 10}); h.Status != 0 {
		t.Fatalf("the same device, were it no seat, asked for a bucket shared with it: %+v", h)
	}

	// The status says what is lent, by bucket and name, and what the
	// seats changed.
	st := k.s.Status(ctx)
	if len(st.Lent) != 3 {
		t.Fatalf("the status lists %d lendings: %+v", len(st.Lent), st.Lent)
	}
	for i, want := range []LentStatus{{Bucket: "lent", Name: "one", Seats: 1, Changes: 1}, {Bucket: "second", Name: "one", Seats: 1}, {Bucket: "second", Name: "two", Seats: 1}} {
		got := st.Lent[i]
		if got.Bucket != want.Bucket || got.Name != want.Name || got.Seats != want.Seats || got.Changes != want.Changes || got.Questions == 0 {
			t.Errorf("lending %d in the status: %+v", i+1, got)
		}
	}

	// Ended: answered nothing from that moment, for every bucket.
	if _, err := k.book.End("one"); err != nil {
		t.Fatal(err)
	}
	for _, bucket := range []string{"lent", "second", "forall", "byname"} {
		answeredAlike(t, "a seat that was ended", gone, everything(t, k.s, a, bucket))
	}
	k.must(k.do("HEAD", "/second/kept", nil, nil, nil), 200)
	if h := hearAs(t, k.s, b, question{Op: askList, Bucket: "second", Max: 10}); h.Status != 0 {
		t.Fatalf("ending one name ended another: %+v", h)
	}
	if st := k.s.Status(ctx); len(st.Lent) != 1 || st.Lent[0].Name != "two" {
		t.Fatalf("the status after an ending: %+v", st.Lent)
	}

	// The agent starts again: what is lent is the book, and so is what
	// was ended.
	k.end()
	k.up()
	k.book.SetBuckets(k.s)
	answeredAlike(t, "a seat that was ended, after a start", gone, everything(t, k.s, a, "second"))
	if h := hearAs(t, k.s, b, question{Op: askList, Bucket: "second", Max: 10}); h.Status != 0 {
		t.Fatalf("a lent seat after a start: %+v", h)
	}
	// With the interface off a lent seat is told so, as any device is.
	if err := k.s.Off(); err != nil {
		t.Fatal(err)
	}
	if h := hearAs(t, k.s, b, question{Op: askList, Bucket: "second", Max: 10}); h.Status != 503 {
		t.Fatalf("a lent seat while the interface is off: %+v", h)
	}
	answeredAlike(t, "a seat that was ended, while the interface is off", gone, everything(t, k.s, a, "second"))
}

// A device started with --no-remote keeps no bucket for a seat: none is
// lent with one of its buckets.
func TestNoSeatIsLentWithoutAnswers(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, func(c *ServiceConfig) { c.NoRemote = true })
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err == nil || !strings.Contains(err.Error(), "--no-remote") {
		t.Fatalf("lent on a device that answers nobody: %v", err)
	}
	if f, l, e := k.book.Count(); f != 1 || l != 0 || e != 0 {
		t.Fatal("the book changed")
	}
}

// What a seat is lent with is a bucket this device keeps.
func TestASeatIsLentWithABucketOfThisDevice(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	far := n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	far.must(far.do("PUT", "/far", nil, nil, nil), 200)
	if _, err := far.s.Share(ctx, "far", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Attach(ctx, "far", far.key); err != nil {
		t.Fatal(err)
	}
	k.seats(2)
	for what, buckets := range map[string][]string{
		"a bucket that is not there":          {"nothing"},
		"a bucket another device keeps":       {"far"},
		"one of its own and one that is not":  {"lent", "nothing"},
		"a name that is no bucket's":          {"UPPER"},
		"one of its own and another device's": {"lent", "far"},
	} {
		if _, err := k.book.Lend(ctx, "one", buckets, 1); err == nil {
			t.Errorf("lent with %s", what)
		}
	}
	if f, l, _ := k.book.Count(); f != 2 || l != 0 {
		t.Fatal("a lending that was refused took a seat")
	}
	if err := k.s.Off(); err != nil {
		t.Fatal(err)
	}
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err == nil {
		t.Fatal("lent while the interface is off, with a bucket that could not be looked at")
	}
}

// Ending a seat ends the question of it that is being answered, and the
// next is refused.
func TestEndingASeatEndsItsQuestion(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	door := &doored{Fake: n.e}
	k := newLender(t, n, func(c *ServiceConfig) { c.Engine = door })
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "asked", []byte("asked"))
	k.put("lent", "other", []byte("other"))
	seats := k.seats(2)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := k.book.Lend(ctx, "two", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	arrived, opened := door.arm()
	// A failure below must not leave the service at the door until the
	// test's time is up: the door opens once, whatever ends the test.
	var once sync.Once
	open := func() { once.Do(opened) }
	defer open()
	answered := make(chan *heard, 1)
	go func() {
		answered <- hearAs(t, k.s, seats[0], question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "asked"}}})
	}()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the change did not reach the keeping device's root")
	}
	if _, err := k.book.End("one"); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-answered:
		// Whether the change was made is not known to the seat's program,
		// which is what 503 says.
		if h.Status != 503 {
			t.Fatalf("the question that was being answered: %+v", h)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the question went on after the seat was ended")
	}
	open()
	if h := hearAs(t, k.s, seats[0], question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "other"}}}); h.Status != 403 {
		t.Fatalf("the next question of an ended seat: %+v", h)
	}
	k.must(k.do("HEAD", "/lent/other", nil, nil, nil), 200)
	// The other name's seat goes on.
	if h := hearAs(t, k.s, seats[1], question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 {
		t.Fatalf("the seat of the other name: %+v", h)
	}
}

// A bucket that is deleted is lent with no longer: one made again under
// its name is another bucket, and the seats of the first are not answered
// for it.
func TestABucketMadeAgainIsNotTheSeats(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.must(k.do("PUT", "/stays", nil, nil, nil), 200)
	seats := k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent", "stays"}, 1); err != nil {
		t.Fatal(err)
	}
	if h := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 {
		t.Fatalf("the lent seat: %+v", h)
	}
	k.must(k.do("DELETE", "/lent", nil, nil, nil), 204)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "new", []byte("new"))
	gone := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "nothing"})
	answeredAlike(t, "the seat of a bucket that was deleted and made again", gone, everything(t, k.s, seats[0], "lent"))
	if h := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "stays", Max: 10}); h.Status != 0 {
		t.Fatalf("the other bucket of the lending: %+v", h)
	}
	if isLent(k.book, seats[0].Device, "lent") {
		t.Fatal("the book still lends the deleted bucket")
	}
}

// A bucket is gone once its removal is made, also when the root that
// carries the removal misses its majority and the program that asked
// hears 503. Its lending and its sharing are gone with it then: the
// bucket made again under the name is neither the seat's nor the other
// device's.
func TestABucketWhoseRemovalWasNotConfirmedIsNotLentWhenMadeAgain(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	other, _ := ids()
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	seats := k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, "lent", nil); err != nil {
		t.Fatal(err)
	}
	device := identity.Peer{Member: k.seed.MemberKey(), Device: other}
	for who, peer := range map[string]identity.Peer{"the seat": seats[0], "the member's other device": device} {
		if h := hearAs(t, k.s, peer, question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 {
			t.Fatalf("%s, before: %+v", who, h)
		}
	}
	n.e.RootFails = 1
	if rp := k.do("DELETE", "/lent", nil, nil, nil); rp.Status != 503 {
		t.Fatalf("a removal whose root missed its majority was answered %d", rp.Status)
	}
	k.must(k.do("HEAD", "/lent", nil, nil, nil), 404)
	if isLent(k.book, seats[0].Device, "lent") {
		t.Fatal("the book lends a bucket that is gone")
	}
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "new", []byte("new"))
	gone := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "nothing"})
	answeredAlike(t, "the seat of a bucket whose removal was not confirmed, made again", gone, everything(t, k.s, seats[0], "lent"))
	if h := hearAs(t, k.s, device, question{Op: askList, Bucket: "lent", Max: 10}); h.Status == 0 {
		t.Fatal("the bucket made again is shared with the devices the first was shared with")
	}
	// After a start too: the file was written before the bucket went.
	again := seat.Open(seat.Config{Dir: k.dir, Self: seat.Self{Network: "testnet", Member: k.seed.MemberKey(), Device: k.s.cfg.Device}, Log: n.log})
	if err := again.Err(); err != nil || isLent(again, seats[0].Device, "lent") {
		t.Fatalf("the book as a start reads it lends the bucket: %v", err)
	}
}

// A bucket is not removed while the book of seats cannot be written:
// the lending would outlive it, in the file, and a bucket made again
// under the name would be the seat's after a start. The program is told
// to ask again, the bucket stays and stays lent, and the removal is
// made once the book writes.
func TestABucketIsNotRemovedWhileItsLendingCannotBeForgotten(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.must(k.do("PUT", "/free", nil, nil, nil), 200)
	seats := k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	// What the book writes beside its file is a folder: no write.
	block := seat.BookFile(k.dir) + ".tmp"
	if err := os.Mkdir(block, 0o700); err != nil {
		t.Fatal(err)
	}
	rp := k.do("DELETE", "/lent", nil, nil, nil)
	if rp.Status != 503 || !strings.Contains(string(rp.Body), "was not deleted") {
		t.Fatalf("the removal of a bucket whose lending cannot be forgotten: %d %s", rp.Status, rp.Body)
	}
	k.must(k.do("HEAD", "/lent", nil, nil, nil), 200)
	if !isLent(k.book, seats[0].Device, "lent") {
		t.Fatal("the lending was forgotten in memory and not in the file")
	}
	if h := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 {
		t.Fatalf("the seat of a bucket that was not removed: %+v", h)
	}
	// A bucket no seat is lent with needs no write, and goes.
	k.must(k.do("DELETE", "/free", nil, nil, nil), 204)
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	k.must(k.do("DELETE", "/lent", nil, nil, nil), 204)
	if isLent(k.book, seats[0].Device, "lent") {
		t.Fatal("the book lends a bucket that was removed")
	}
}

// A change that a seat asked for and that was waiting, not begun, when
// the seat was ended is not made. The seat is answered as for a bucket
// that is not there.
func TestAChangeOfAnEndedSeatThatWaitedIsNotMade(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	door := &doored{Fake: n.e}
	k := newLender(t, n, func(c *ServiceConfig) { c.Engine = door })
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "asked", []byte("asked"))
	seats := k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	gone := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "nothing"})
	arrived, opened := door.arm()
	var once sync.Once
	open := func() { once.Do(opened) }
	defer open()
	// A change of the device's own holds the committer at the root.
	own := make(chan int, 1)
	go func() { own <- k.do("PUT", "/lent/own", nil, nil, []byte("own")).Status }()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the device's own change did not reach the root")
	}
	// The seat's change waits behind it.
	g := k.s.live.Load()
	answered := make(chan *heard, 1)
	go func() {
		answered <- hearAs(t, k.s, seats[0], question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "asked"}}})
	}()
	for start := time.Now(); len(g.queue) == 0; time.Sleep(2 * time.Millisecond) {
		if time.Since(start) > 30*time.Second {
			t.Fatal("the seat's change did not come to wait")
		}
	}
	if _, err := k.book.End("one"); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-answered:
		// Not confirmed, which is what 503 says: asked again, it is
		// refused as everything is.
		if h.Status != 503 {
			t.Fatalf("the question whose change waited: %+v", h)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the seat's question went on after the seat was ended")
	}
	open()
	if st := <-own; st != 200 {
		t.Fatalf("the device's own change: %d", st)
	}
	// The committer takes changes in their order: once a later one of
	// the device's own is made, it has been past the seat's.
	k.put("lent", "later", []byte("later"))
	k.must(k.do("HEAD", "/lent/asked", nil, nil, nil), 200)
	answeredAlike(t, "a seat that was ended, asking again", gone, everything(t, k.s, seats[0], "lent"))
}

// What was read for a seat that is ended before it is given the answer
// is not given: the seat is answered as for a bucket that is not there.
func TestWhatWasReadForASeatThatIsEndedIsNotGiven(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "kept", []byte("kept"))
	seats := k.seats(2)
	for _, name := range []string{"one", "two"} {
		if _, err := k.book.Lend(ctx, name, []string{"lent"}, 1); err != nil {
			t.Fatal(err)
		}
	}
	gone := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "nothing"})
	// The other seat's question, read the same way, is given.
	if h := hearAs(t, k.s, seats[1], question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 || len(h.Items) != 1 {
		t.Fatalf("the listing as it is read: %+v", h)
	}
	var once sync.Once
	k.s.afterKept = func() {
		once.Do(func() {
			if _, err := k.book.End("one"); err != nil {
				t.Error(err)
			}
		})
	}
	h := hearAs(t, k.s, seats[0], question{Op: askList, Bucket: "lent", Max: 10})
	k.s.afterKept = nil
	answeredAlike(t, "a seat that was ended while a listing was read for it", gone, map[string]*heard{"the listing": h})
	if h := hearAs(t, k.s, seats[1], question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 || len(h.Items) != 1 {
		t.Fatalf("the seat of the other name: %+v", h)
	}
}

// The log of the keeping device names no bucket, no key of an object and
// no lending, and holds nothing of a seat, whatever a seat asks.
func TestTheLogOfAKeepingDeviceSaysNothingOfASeatsBuckets(t *testing.T) {
	ctx := context.Background()
	const bucket, other, name, lending = "zebra-vault", "okapi-vault", "heron-object", "pelican-lending"
	out := &written{}
	n := newShareNet(t, out)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/"+bucket, nil, nil, nil), 200)
	k.must(k.do("PUT", "/"+other, nil, nil, nil), 200)
	k.put(bucket, name, []byte("v"))
	seats := k.seats(2)
	l, err := k.book.Lend(ctx, lending, []string{bucket}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = k.book.Lend(ctx, lending, []string{other}, 1)
	_, _ = k.book.Lend(ctx, "lemur-lending", []string{"giraffe-vault"}, 1)
	everything(t, k.s, seats[0], bucket)
	everything(t, k.s, seats[0], other)
	everything(t, k.s, seats[1], bucket)
	k.s.Status(ctx)
	if _, err := k.book.End(lending); err != nil {
		t.Fatal(err)
	}
	everything(t, k.s, seats[0], bucket)
	if _, err := k.book.Lend(ctx, "lemur-lending", []string{other}, 1); err != nil {
		t.Fatal(err)
	}
	k.must(k.do("DELETE", "/"+other, nil, nil, nil), 204)
	k.end()

	log := out.String()
	for _, line := range []string{"question of another device of the member", "seats were made", "seats were lent", "seats were ended", "are answered nothing",
		"is lent with no longer", "status=403", "code=AccessDenied", seats[0].Device.Short()} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	text := l.Texts[0]
	for _, secret := range []string{bucket, other, name, lending, "zebra", "okapi", "heron", "pelican", "lemur", "giraffe", "rn3:seat:", text[len(text)-40:], seats[0].Device.String()} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names what it must not, in the line:\n%s", strings.ReplaceAll(log[from:to], secret, "[IT]"))
		}
	}
}

// A seat that was lent to read only (RFC 0005, step 6) is answered what
// reads, and no change: each is refused before anything of it is looked
// at, in one way, and nothing is made. A seat lent with the same bucket
// to read, write and delete changes it beside the other. Of a bucket it
// was not lent with, and once it was ended, a seat that only reads is
// told what any seat is.
func TestASeatLentToReadOnlyChangesNothing(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	for _, b := range []string{"lent", "alone"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "kept", []byte("kept"))
		k.put(b, "stays", []byte("stays"))
	}
	seats := k.seats(2)
	ro, rw := seats[0], seats[1]
	if _, err := k.book.LendReadOnly(ctx, "restore", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := k.book.Lend(ctx, "backup", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	gone := hearAs(t, k.s, ro, question{Op: askList, Bucket: "nothing"})
	if gone.Status != 403 || gone.Code != "AccessDenied" || gone.Message != errNotShared.Message {
		t.Fatalf("a bucket that is not there: %+v", gone)
	}

	// What reads is answered.
	if h := hearAs(t, k.s, ro, question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 || len(h.Items) != 2 {
		t.Fatalf("a seat that only reads asked for the listing: %+v", h)
	}
	if h := hearAs(t, k.s, ro, question{Op: askEntry, Bucket: "lent", Key: "kept"}); h.Status != 0 || h.Entry == nil {
		t.Fatalf("a seat that only reads asked for an entry: %+v", h)
	}
	if h := hearAs(t, k.s, ro, question{Op: askUpload, Bucket: "lent"}); h.Status != 0 {
		t.Fatalf("a seat that only reads asked for the uploads: %+v", h)
	}

	// No change is, whatever it is and whatever its form: one that reads
	// and one that does not are refused alike.
	id := strings.Repeat("ab", 16)
	changes := map[string]question{
		"a deletion":          {Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "kept"}}},
		"several deletions":   {Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "kept"}, {Op: opDelete, Bucket: "lent", Key: "stays"}}},
		"an object":           {Op: askChange, Bucket: "lent", Recs: []record{{Op: opPut, Bucket: "lent", Key: "new"}}},
		"an upload":           {Op: askChange, Bucket: "lent", Recs: []record{{Op: opUpload, Bucket: "lent", Key: "new", Upload: id}}},
		"a part":              {Op: askChange, Bucket: "lent", Recs: []record{{Op: opPart, Upload: id, Part: 1}}},
		"an upload given up":  {Op: askChange, Bucket: "lent", Recs: []record{{Op: opAbort, Upload: id}}},
		"a bucket made":       {Op: askChange, Bucket: "lent", Recs: []record{{Op: opMake, Bucket: "lent"}}},
		"a bucket deleted":    {Op: askChange, Bucket: "lent", Recs: []record{{Op: opRemove, Bucket: "lent"}}},
		"a bucket pointed":    {Op: askChange, Bucket: "lent", Recs: []record{{Op: opPoint, Bucket: "lent"}}},
		"no change at all":    {Op: askChange, Bucket: "lent"},
		"a change of another": {Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "alone", Key: "kept"}}},
		"a question unknown":  {Op: "new", Bucket: "lent"},
	}
	for what, q := range changes {
		h := hearAs(t, k.s, ro, q)
		if h.Status != 403 || h.Code != "AccessDenied" || h.Message != errReadsOnly.Message || h.Entry != nil || len(h.Items) != 0 {
			t.Errorf("a seat that only reads asked for %s: %+v", what, h)
		}
	}
	for _, key := range []string{"kept", "stays"} {
		k.must(k.do("HEAD", "/lent/"+key, nil, nil, nil), 200)
		k.must(k.do("HEAD", "/alone/"+key, nil, nil, nil), 200)
	}
	k.must(k.do("HEAD", "/lent/new", nil, nil, nil), 404)

	// A bucket it was not lent with: what any seat is told, of a change
	// too. That it only reads is said of its own buckets and of no other.
	answeredAlike(t, "a seat that only reads", gone, everything(t, k.s, ro, "alone"))
	answeredAlike(t, "a seat that only reads", gone, everything(t, k.s, ro, "nothing"))

	// The status says which lending only reads, and counts no change of it.
	st := k.s.Status(ctx)
	if len(st.Lent) != 2 || st.Lent[0].Name != "backup" || st.Lent[0].ReadOnly || st.Lent[1].Name != "restore" || !st.Lent[1].ReadOnly || st.Lent[1].Changes != 0 || st.Lent[1].Questions == 0 {
		t.Fatalf("the status of two lendings, one that only reads: %+v", st.Lent)
	}

	// The seat lent to change the same bucket changes it.
	if h := hearAs(t, k.s, rw, question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "kept"}}}); h.Status != 0 {
		t.Fatalf("the change of a seat lent to change: %+v", h)
	}
	k.must(k.do("HEAD", "/lent/kept", nil, nil, nil), 404)
	if h := hearAs(t, k.s, ro, question{Op: askEntry, Bucket: "lent", Key: "kept"}); h.Status != 0 || h.Entry != nil {
		t.Fatalf("a seat that only reads asked for what the other deleted: %+v", h)
	}

	// The agent starts again: the book says the same.
	k.end()
	k.up()
	k.book.SetBuckets(k.s)
	if h := hearAs(t, k.s, ro, question{Op: askChange, Bucket: "lent", Recs: []record{{Op: opDelete, Bucket: "lent", Key: "stays"}}}); h.Status != 403 || h.Message != errReadsOnly.Message {
		t.Fatalf("a seat that only reads, after a start: %+v", h)
	}
	if h := hearAs(t, k.s, ro, question{Op: askEntry, Bucket: "lent", Key: "stays"}); h.Status != 0 || h.Entry == nil {
		t.Fatalf("a seat that only reads asked for an entry after a start: %+v", h)
	}
	k.must(k.do("HEAD", "/lent/stays", nil, nil, nil), 200)

	// Ended: answered nothing, and told nothing of what it was lent for.
	if _, err := k.book.End("restore"); err != nil {
		t.Fatal(err)
	}
	answeredAlike(t, "a seat that only read and was ended", gone, everything(t, k.s, ro, "lent"))
	for what, q := range changes {
		if h := hearAs(t, k.s, ro, q); h.Message != gone.Message {
			t.Errorf("a seat that was ended asked for %s: %+v", what, h)
		}
	}
	k.must(k.do("HEAD", "/lent/stays", nil, nil, nil), 200)
}

// seatCert is the certificate of a seat the member signed, as the mesh
// hands it to the book once it verified it: the book goes by the key
// and the role, and verifies nothing again.
func seatCert(k identity.Key) *identity.SignedCertificate {
	return &identity.SignedCertificate{Certificate: identity.Certificate{Device: k, Roles: []string{identity.RoleSeat}}}
}
