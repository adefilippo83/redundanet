package s3

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// endingPeer is a device on a seat the issuer signed now, as the peer a
// connection of it is.
func endingPeer(t *testing.T, is *seat.Issuer) identity.Peer {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := is.Sign(dev.ID(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return identity.Peer{Device: dev.ID(), Member: sc.Certificate.Member, Certificate: sc}
}

// hearPeer is hear for a device with its certificate: what the keeping
// device goes by for a seat.
func hearPeer(t *testing.T, s *Service, from identity.Peer, q question) *heard {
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

// onEndingSeat is onSeat for a seat that ends: ended says whether the
// device's seat has ended and it has no other yet.
func (n *shareNet) onEndingSeat(p identity.Peer, keeper identity.Key, ended func() bool, buckets ...string) *sharer {
	n.t.Helper()
	n.mu.Lock()
	if n.certs == nil {
		n.certs = map[identity.Key]*identity.SignedCertificate{}
	}
	n.certs[p.Device] = p.Certificate
	n.mu.Unlock()
	var names []AutoAttach
	for _, b := range buckets {
		names = append(names, AutoAttach{Bucket: b})
	}
	return n.device(p.Device, func(c *ServiceConfig) {
		c.Engine, c.Keeper, c.AttachAtStart, c.times, c.SeatEnded = &rootless{Fake: n.e}, keeper, names, quick, ended
		c.SeatEnds, c.SeatAsks = func() time.Time { return p.Certificate.Certificate.EndsAt }, true
	})
}

// A bucket is lent to an issuer (RFC 0007): every device on a seat that
// issuer signed reads and writes it through the device that keeps it,
// which goes by the issuer of the certificate the question came with
// and by nothing in the question. No other bucket is there for it. Once
// the issuer's lending is ended, every seat it signed is refused, the
// ones it signs afterwards too.
func TestADeviceOnASeatOfAnIssuer(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	for _, b := range []string{"lent", "alone"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "kept", []byte("kept in "+b))
	}
	_, own := ids()
	is, err := seat.Appoint(k.seed, "testnet", own, 900, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "pods", []string{"lent"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	// The keeping device's status says the name is an issuer's, and
	// counts no seats: how many it signed is not known here.
	var lent *LentStatus
	for _, l := range k.s.Status(ctx).Lent {
		l := l
		if l.Name == "pods" {
			lent = &l
		}
	}
	if lent == nil || !lent.Issuer || lent.Seats != 0 || lent.Bucket != "lent" || lent.ReadOnly {
		t.Fatalf("the lending to an issuer in the status: %+v", lent)
	}

	one, two := endingPeer(t, is), endingPeer(t, is)
	d1 := n.onEndingSeat(one, k.key, nil, "lent")
	d2 := n.onEndingSeat(two, k.key, nil, "lent")
	d1.ready(ctx)
	d2.ready(ctx)
	if got := d1.get("lent", "kept"); string(got) != "kept in lent" {
		t.Fatalf("read through a seat of the issuer: %q", got)
	}
	big := bytes.Repeat([]byte("stored through a seat that ends. "), 200)
	d1.put("lent", "from-one", big)
	if got := d2.get("lent", "from-one"); !bytes.Equal(got, big) {
		t.Fatal("another seat of the issuer does not read what the first stored")
	}
	d2.must(d2.do("DELETE", "/lent/from-one", nil, nil, nil), 204)
	k.must(k.do("HEAD", "/lent/from-one", nil, nil, nil), 404)
	if r := d1.do("GET", "/alone/kept", nil, nil, nil); r.Status != 404 || !strings.Contains(string(r.Body), "NoSuchBucket") {
		t.Fatalf("a seat of the issuer asked for a bucket the issuer was not lent: %d %s", r.Status, r.Body)
	}
	// A seat of another issuer of the member, which the book does not
	// hold, is answered as for a bucket that is not there.
	stranger, err := seat.Appoint(k.seed, "testnet", own, 901, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	sp := endingPeer(t, stranger)
	gone := hearPeer(t, k.s, sp, question{Op: askList, Bucket: "nowhere", Max: 10})
	if h := hearPeer(t, k.s, sp, question{Op: askList, Bucket: "lent", Max: 10}); h.Status != gone.Status || h.Code != gone.Code || len(h.Items) != 0 {
		t.Fatalf("a seat of an issuer the book does not hold was answered: %+v", h)
	}
	if gone.Status == 0 {
		t.Fatalf("a bucket that is not there was answered: %+v", gone)
	}
	if h := hearPeer(t, k.s, one, question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 0 || len(h.Items) != 1 {
		t.Fatalf("a seat of the issuer asked for its bucket: %+v", h)
	}

	// The issuer's lending is ended.
	if _, err := k.book.End("pods"); err != nil {
		t.Fatal(err)
	}
	for who, d := range map[string]*sharer{"the first seat": d1, "the second seat": d2} {
		if r := d.do("PUT", "/lent/after", nil, nil, []byte("after")); r.Status/100 == 2 {
			t.Fatalf("%s stored through an ended issuer: %d", who, r.Status)
		}
		if r := d.do("GET", "/lent/kept", nil, nil, nil); r.Status/100 == 2 {
			t.Fatalf("%s read through an ended issuer: %d", who, r.Status)
		}
	}
	k.must(k.do("HEAD", "/lent/after", nil, nil, nil), 404)
	if h := hearPeer(t, k.s, endingPeer(t, is), question{Op: askList, Bucket: "lent", Max: 10}); h.Status != gone.Status || h.Code != gone.Code || len(h.Items) != 0 {
		t.Fatalf("a seat signed after its issuer was ended was answered: %+v", h)
	}
}

// At its seat's end the S3 interface of a device answers 503 to every
// request, and asks its program to ask again, until its issuer signed
// it another (RFC 0007). Nothing is stored or read in between.
func TestTheInterfaceAtItsSeatsEnd(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "kept", []byte("kept in lent"))
	_, own := ids()
	is, err := seat.Appoint(k.seed, "testnet", own, 900, time.Now().Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := k.book.Appoint(ctx, "pods", []string{"lent"}, false, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	var ended atomic.Bool
	d := n.onEndingSeat(endingPeer(t, is), k.key, ended.Load, "lent")
	d.ready(ctx)
	if got := d.get("lent", "kept"); string(got) != "kept in lent" {
		t.Fatalf("read through a seat that has not ended: %q", got)
	}
	if !d.s.Quiet() {
		t.Fatal("the interface says a request is being answered, and none is")
	}
	// Its status says when the seat ends, and a seat that does not end
	// says none.
	if st := d.s.Status(ctx); st.Seat != k.key.String() || st.SeatEnds == "" || !st.SeatAsks {
		t.Fatalf("the status of a device on a seat that ends, told its issuer: %+v", st)
	} else if at, err := time.Parse(time.RFC3339, st.SeatEnds); err != nil || time.Until(at) < 5*time.Hour || time.Until(at) > 6*time.Hour+time.Minute {
		t.Fatalf("the seat's end in the status: %q", st.SeatEnds)
	}

	ended.Store(true)
	for _, q := range []struct{ method, path string }{{"GET", "/lent/kept"}, {"PUT", "/lent/after"}, {"DELETE", "/lent/kept"}, {"GET", "/lent"}, {"GET", "/"}, {"PUT", "/new"}} {
		var body []byte
		if q.method == "PUT" {
			body = []byte("after")
		}
		r := d.do(q.method, q.path, nil, nil, body)
		if r.Status != 503 || !strings.Contains(string(r.Body), "SlowDown") || !strings.Contains(string(r.Body), "seat has ended") {
			t.Errorf("%s %s at the seat's end: %d %s", q.method, q.path, r.Status, r.Body)
		}
	}
	if r := d.do("HEAD", "/lent/kept", nil, nil, nil); r.Status != 503 {
		t.Errorf("HEAD at the seat's end: %d", r.Status)
	}
	k.must(k.do("HEAD", "/lent/after", nil, nil, nil), 404)
	k.must(k.do("HEAD", "/lent/kept", nil, nil, nil), 200)
	// A request that is not signed is refused as it always is, and is
	// not told that the seat has ended.
	resp, err := http.Get(d.srv.URL + "/lent/kept")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == 503 || resp.StatusCode/100 == 2 {
		t.Errorf("a request with no signature at the seat's end: %d", resp.StatusCode)
	}

	// With another seat the same program is answered again.
	ended.Store(false)
	if got := d.get("lent", "kept"); string(got) != "kept in lent" {
		t.Fatalf("read after the seat was signed again: %q", got)
	}
	d.put("lent", "after", []byte("after"))
	k.must(k.do("HEAD", "/lent/after", nil, nil, nil), 200)
	if !d.s.Quiet() {
		t.Fatal("the interface says a request is being answered, and none is")
	}
}
