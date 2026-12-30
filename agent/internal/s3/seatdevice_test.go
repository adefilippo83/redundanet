package s3

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// rootless is the engine of a device on a seat, in these tests: the
// fake's objects, and a count of every time a root or anything else a
// seat keeps none of was asked for. A seat's own engine refuses each
// (engine.ErrSeat); the interface on a seat must not ask.
type rootless struct {
	*engine.Fake
	asked atomic.Int64
}

func (r *rootless) PutRoot(context.Context, engine.Root) (uint64, error) {
	r.asked.Add(1)
	return 0, engine.ErrSeat
}

func (r *rootless) GetRoots(context.Context, identity.Key) (*engine.Roots, error) {
	r.asked.Add(1)
	return nil, engine.ErrSeat
}

func (r *rootless) Usage(context.Context) (engine.Usage, error) {
	r.asked.Add(1)
	return engine.Usage{}, engine.ErrSeat
}

func (r *rootless) Delete(context.Context, object.ReadCap) error {
	r.asked.Add(1)
	return engine.ErrSeat
}

// onSeat starts a device that runs on a seat of the lender's book: its
// interface has no head, is told who made the seat, and is given the
// names of the buckets at start as an agent started with --s3-attach is.
func (n *shareNet) onSeat(seat identity.Peer, keeper identity.Key, buckets ...string) (*sharer, *rootless) {
	n.t.Helper()
	n.mu.Lock()
	if n.certs == nil {
		n.certs = map[identity.Key]*identity.SignedCertificate{}
	}
	n.certs[seat.Device] = seat.Certificate
	n.mu.Unlock()
	eng := &rootless{Fake: n.e}
	var names []AutoAttach
	for _, b := range buckets {
		names = append(names, AutoAttach{Bucket: b})
	}
	d := n.device(seat.Device, func(c *ServiceConfig) {
		c.Engine, c.Keeper, c.AttachAtStart, c.times = eng, keeper, names, quick
	})
	return d, eng
}

// A device that runs on a seat (RFC 0005): its interface keeps no bucket
// and has no root. A program beside it reads, writes, lists and deletes
// in the bucket the seat was lent with, through the device that made the
// seat, which answers OK only when the network holds the change. No
// other bucket is there for it, it makes none, and every command of a
// bucket of its own says that a seat keeps none. Once the seat is ended
// its program is refused.
func TestADeviceOnASeat(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	for _, b := range []string{"lent", "forall", "alone"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "kept", []byte("kept in "+b))
	}
	if _, err := k.s.Share(ctx, "forall", nil); err != nil {
		t.Fatal(err)
	}
	seats := k.seats(2)
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	d, eng := n.onSeat(seats[0], k.key, "lent")
	d.ready(ctx)
	if st := d.s.Status(ctx); st.Seat != k.key.String() || len(st.Buckets) != 0 || len(st.Attached) != 1 || st.Attached[0].Bucket != "lent" || st.Error != "" {
		t.Fatalf("the status of a device on a seat: %+v", st)
	}

	// Its program reads what the keeping device holds, and stores.
	if got := d.get("lent", "kept"); string(got) != "kept in lent" {
		t.Fatalf("read through a seat: %q", got)
	}
	big := bytes.Repeat([]byte("a seat's object, larger than one chunk. "), 200)
	d.put("lent", "from-seat", big)
	d.put("lent", "dir/small", []byte("small"))
	if got := k.get("lent", "from-seat"); !bytes.Equal(got, big) {
		t.Fatal("the keeping device does not hold what was stored through a seat")
	}
	if got := d.get("lent", "from-seat"); !bytes.Equal(got, big) {
		t.Fatal("a seat does not read what it stored")
	}
	// The listing through the seat is the keeping device's own.
	if got, want := d.walk("lent", url.Values{}), k.walk("lent", url.Values{}); got != want || !strings.Contains(got, "dir/small 5 ") || !strings.Contains(got, "from-seat 8000 ") || !strings.Contains(got, "kept 12 ") {
		t.Fatalf("the listing through a seat: %q, and the keeping device's: %q", got, want)
	}
	d.must(d.do("HEAD", "/lent/dir/small", nil, nil, nil), 200)
	d.must(d.do("DELETE", "/lent/dir/small", nil, nil, nil), 204)
	k.must(k.do("HEAD", "/lent/dir/small", nil, nil, nil), 404)
	// An upload in parts, begun, sent and completed through the seat.
	up := d.must(d.do("POST", "/lent/parts", url.Values{"uploads": {""}}, nil, nil), 200)
	id := between(string(up.Body), "<UploadId>", "</UploadId>")
	if id == "" {
		t.Fatalf("no upload id: %s", up.Body)
	}
	part := bytes.Repeat([]byte("p"), 5<<20)
	p1 := d.must(d.do("PUT", "/lent/parts", url.Values{"uploadId": {id}, "partNumber": {"1"}}, nil, part), 200)
	p2 := d.must(d.do("PUT", "/lent/parts", url.Values{"uploadId": {id}, "partNumber": {"2"}}, nil, []byte("the end")), 200)
	done := `<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>` + p1.Header.Get("ETag") + `</ETag></Part><Part><PartNumber>2</PartNumber><ETag>` + p2.Header.Get("ETag") + `</ETag></Part></CompleteMultipartUpload>`
	d.must(d.do("POST", "/lent/parts", url.Values{"uploadId": {id}}, nil, []byte(done)), 200)
	if got := k.get("lent", "parts"); len(got) != len(part)+7 || !bytes.HasSuffix(got, []byte("the end")) {
		t.Fatalf("the upload in parts through a seat: %d bytes", len(got))
	}

	// No other bucket is there for it: one shared with every device, one
	// shared with nobody, one that is nowhere.
	for _, b := range []string{"forall", "alone", "nowhere"} {
		if r := d.do("GET", "/"+b+"/kept", nil, nil, nil); r.Status != 404 || !strings.Contains(string(r.Body), "NoSuchBucket") {
			t.Errorf("a seat's program asked for %s: %d %s", b, r.Status, r.Body)
		}
		if r := d.do("PUT", "/"+b+"/new", nil, nil, []byte("x")); r.Status != 404 {
			t.Errorf("a seat's program stored into %s: %d", b, r.Status)
		}
	}
	// It makes no bucket: the one it is attached to is there, and any
	// other is refused, on the interface and by the command.
	d.must(d.do("PUT", "/lent", nil, nil, nil), 409)
	if r := d.do("PUT", "/mine", nil, nil, nil); r.Status != 403 || !strings.Contains(string(r.Body), "seat") {
		t.Fatalf("a seat's program made a bucket: %d %s", r.Status, r.Body)
	}
	if r := d.do("DELETE", "/lent", nil, nil, nil); r.Status/100 == 2 {
		t.Fatalf("a seat's program deleted the bucket: %d", r.Status)
	}
	k.must(k.do("HEAD", "/lent/kept", nil, nil, nil), 200)
	if _, err := d.s.Make(ctx, "mine"); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 make on a seat: %v", err)
	}
	if err := d.s.Copy(ctx, "lent", "copy", "", identity.Key{}); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 copy on a seat: %v", err)
	}
	if err := d.s.SetBack(ctx, "lent", "x"); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 set-back on a seat: %v", err)
	}
	if _, err := d.s.History(ctx, "lent", 0); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 history on a seat: %v", err)
	}
	if _, err := d.s.ReadBack(ctx, time.Second); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("a restore test of the buckets on a seat: %v", err)
	}
	if _, err := d.s.Share(ctx, "lent", nil); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 share on a seat: %v", err)
	}
	if _, err := d.s.Unshare("lent", nil); !errors.Is(err, ErrSeatKeeps) {
		t.Errorf("s3 unshare on a seat: %v", err)
	}
	// It attaches to the device that made it, and to no other.
	if _, err := d.s.Attach(ctx, "forall", deviceKey(9)); err == nil || !strings.Contains(err.Error(), "seat") {
		t.Errorf("a seat attached to another device: %v", err)
	}
	if _, err := d.s.Attach(ctx, "forall", identity.Key{}); err == nil {
		t.Error("a seat attached to a bucket it was not lent with")
	}
	// A seat answers no device of the member: not even for the bucket
	// it is attached to.
	if h := hear(t, d.s, k.key, question{Op: askList, Bucket: "lent", Max: 10}); h.Status != 403 {
		t.Errorf("a device on a seat answered another device: %+v", h)
	}

	// The seat is ended: its program is refused, and nothing it then
	// asks is made.
	if _, err := k.book.End("one"); err != nil {
		t.Fatal(err)
	}
	if r := d.do("PUT", "/lent/after", nil, nil, []byte("after")); r.Status/100 == 2 {
		t.Fatalf("a program stored through an ended seat: %d", r.Status)
	}
	if r := d.do("GET", "/lent/kept", nil, nil, nil); r.Status/100 == 2 {
		t.Fatalf("a program read through an ended seat: %d", r.Status)
	}
	k.must(k.do("HEAD", "/lent/after", nil, nil, nil), 404)
	k.must(k.do("HEAD", "/lent/from-seat", nil, nil, nil), 200)

	// In all of this the interface on the seat asked for no root, no
	// usage and no delete.
	if got := eng.asked.Load(); got != 0 {
		t.Fatalf("the interface on a seat asked %d times for what a seat keeps none of", got)
	}
}

// A device on a seat that is given a bucket its seat was not lent with
// never attaches: every request for the name is answered 503, the one
// to make it too, and `s3 ready` says it is not ready.
func TestADeviceOnASeatWaitsForALending(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	seats := k.seats(1)
	d, eng := n.onSeat(seats[0], k.key, "lent")
	time.Sleep(300 * time.Millisecond) // several rounds of asking, at these times
	if r := d.s.Ready(ctx); r.Ready {
		t.Fatal("a device on a seat that is not lent says it is ready")
	}
	for _, q := range []struct{ method, path string }{{"PUT", "/lent"}, {"PUT", "/lent/x"}, {"GET", "/lent/x"}, {"GET", "/lent"}} {
		if r := d.do(q.method, q.path, nil, nil, nil); r.Status != 503 {
			t.Errorf("%s %s before the seat is lent: %d", q.method, q.path, r.Status)
		}
	}
	// Lent, it attaches by itself.
	if _, err := k.book.Lend(ctx, "one", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	d.ready(ctx)
	d.put("lent", "now", []byte("now"))
	if got := k.get("lent", "now"); string(got) != "now" {
		t.Fatalf("stored after the lending: %q", got)
	}
	if got := eng.asked.Load(); got != 0 {
		t.Fatalf("the interface on a seat asked %d times for what a seat keeps none of", got)
	}
}

// A seat's interface is given the device that made the seat, and takes
// no other: a name with another device at start is a mistake of the
// command line, and a seat is not kept by itself.
func TestAServiceOnASeatIsHeldToItsKeeper(t *testing.T) {
	m, own := ids()
	e := engine.NewFake(m, own, 2, 4)
	base := ServiceConfig{DataDir: t.TempDir(), Engine: e, Member: m, Device: deviceKey(5), Keeper: own}
	with := func(change func(*ServiceConfig)) error {
		c := base
		change(&c)
		_, err := NewService(c)
		return err
	}
	if err := with(func(c *ServiceConfig) {}); err != nil {
		t.Fatalf("a service on a seat: %v", err)
	}
	if err := with(func(c *ServiceConfig) { c.AttachAtStart = []AutoAttach{{Bucket: "lent", Device: deviceKey(9)}} }); err == nil {
		t.Error("a seat was started with a bucket of another device")
	}
	if err := with(func(c *ServiceConfig) {
		c.AttachAtStart = []AutoAttach{{Bucket: "lent", Device: own}, {Bucket: "more"}}
	}); err != nil {
		t.Errorf("a seat started with its keeper named: %v", err)
	}
	if err := with(func(c *ServiceConfig) { c.Keeper = c.Device }); err == nil {
		t.Error("a seat kept by its own device")
	}
	// It has no book of seats and answers no device of the member,
	// whatever it was started with: a seat lends nothing and keeps
	// nothing to answer for.
	c := base
	c.Seats, c.NoRemote = lendsAll{}, false
	svc, err := NewService(c)
	if err != nil {
		t.Fatal(err)
	}
	if svc.cfg.Seats != nil || !svc.cfg.NoRemote {
		t.Error("a service on a seat kept the book of seats it was given, or answers other devices")
	}
}

// lendsAll is a book that says every seat is lent with every bucket.
type lendsAll struct{}

func (lendsAll) Lent(*identity.SignedCertificate, string) (bool, bool) { return true, false }
func (lendsAll) ReadOnly() map[string]bool                             { return nil }
func (lendsAll) Issuers() map[string]bool                              { return nil }
func (lendsAll) Lendings() map[string]map[string][]identity.Key        { return nil }
func (lendsAll) Forget(string) ([]identity.Key, error)                 { return nil, nil }
func (lendsAll) Issued(string) []Carried                               { return nil }
func (lendsAll) Adopt(string, []Carried) error                         { return nil }

// `redundanet s3 attach BUCKET` on a seat, with no device named,
// attaches to the device that made the seat: no root is read to find
// who keeps the name.
func TestADeviceOnASeatAttachesByTheNameAlone(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	for _, b := range []string{"lent", "more"} {
		k.must(k.do("PUT", "/"+b, nil, nil, nil), 200)
		k.put(b, "kept", []byte("kept in "+b))
	}
	seats := k.seats(1)
	if _, err := k.book.Lend(ctx, "one", []string{"lent", "more"}, 1); err != nil {
		t.Fatal(err)
	}
	d, eng := n.onSeat(seats[0], k.key, "lent")
	d.ready(ctx)
	if got := d.keptBy("more"); !got.IsZero() {
		t.Fatalf("a bucket that was not named at start is attached: %s", got.Short())
	}
	if _, err := d.s.Attach(ctx, "more", identity.Key{}); err != nil {
		t.Fatalf("a seat attaches by the name alone to a bucket it was lent with: %v", err)
	}
	if got := d.keptBy("more"); got != k.key {
		t.Fatalf("attached by the name alone to %s, and the keeping device is %s", got.Short(), k.key.Short())
	}
	if got := d.get("more", "kept"); string(got) != "kept in more" {
		t.Fatalf("read after attaching by the name alone: %q", got)
	}
	if got := eng.asked.Load(); got != 0 {
		t.Fatalf("the interface on a seat asked %d times for what a seat keeps none of", got)
	}
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	j := strings.Index(s, b)
	if j < 0 {
		return ""
	}
	return s[:j]
}

// A device on a seat that was lent to read only (RFC 0005, step 6): its
// program reads and lists what the keeping device holds, and every
// request that would change the bucket is answered AccessDenied, by the
// keeping device, and changes nothing. A device on a seat lent to change
// the same bucket stores beside it.
func TestADeviceOnASeatThatOnlyReads(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	k := newLender(t, n, nil)
	k.must(k.do("PUT", "/lent", nil, nil, nil), 200)
	k.put("lent", "kept", []byte("kept in lent"))
	k.put("lent", "dir/small", []byte("small"))
	up := k.must(k.do("POST", "/lent/parts", url.Values{"uploads": {""}}, nil, nil), 200)
	id := between(string(up.Body), "<UploadId>", "</UploadId>")
	if id == "" {
		t.Fatalf("no upload id: %s", up.Body)
	}
	seats := k.seats(2)
	if _, err := k.book.LendReadOnly(ctx, "restore", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := k.book.Lend(ctx, "backup", []string{"lent"}, 1); err != nil {
		t.Fatal(err)
	}
	d, eng := n.onSeat(seats[0], k.key, "lent")
	d.ready(ctx)
	w, _ := n.onSeat(seats[1], k.key, "lent")
	w.ready(ctx)

	// It reads.
	if got := d.get("lent", "kept"); string(got) != "kept in lent" {
		t.Fatalf("read through a seat that only reads: %q", got)
	}
	d.must(d.do("HEAD", "/lent/dir/small", nil, nil, nil), 200)
	d.must(d.do("HEAD", "/lent", nil, nil, nil), 200)
	before := k.walk("lent", url.Values{})
	if got := d.walk("lent", url.Values{}); got != before || !strings.Contains(got, "kept 12 ") {
		t.Fatalf("the listing through a seat that only reads: %q, and the keeping device's: %q", got, before)
	}
	d.must(d.do("GET", "/lent", url.Values{"uploads": {""}}, nil, nil), 200)
	d.must(d.do("GET", "/lent/parts", url.Values{"uploadId": {id}}, nil, nil), 200)

	// It changes nothing: each request is answered AccessDenied.
	denied := func(what string, rp reply) {
		t.Helper()
		if rp.Status != 403 || !strings.Contains(string(rp.Body), "AccessDenied") || !strings.Contains(string(rp.Body), "lent to read") {
			t.Errorf("%s through a seat that only reads: %d %s", what, rp.Status, rp.Body)
		}
	}
	big := bytes.Repeat([]byte("an object a seat that only reads sends. "), 200)
	denied("an object", d.do("PUT", "/lent/new", nil, nil, big))
	denied("an object over one that is there", d.do("PUT", "/lent/kept", nil, nil, []byte("other")))
	denied("a folder", d.do("PUT", "/lent/folder/", nil, nil, nil))
	denied("a deletion", d.do("DELETE", "/lent/kept", nil, nil, nil))
	denied("a copy", d.do("PUT", "/lent/copy", nil, map[string]string{"X-Amz-Copy-Source": "/lent/kept"}, nil))
	denied("an upload begun", d.do("POST", "/lent/more", url.Values{"uploads": {""}}, nil, nil))
	denied("a part of the keeping device's upload", d.do("PUT", "/lent/parts", url.Values{"uploadId": {id}, "partNumber": {"1"}}, nil, []byte("a part")))
	denied("the keeping device's upload given up", d.do("DELETE", "/lent/parts", url.Values{"uploadId": {id}}, nil, nil))
	// Several deletions in one request: each is answered for itself.
	rp := d.do("POST", "/lent", url.Values{"delete": {""}}, nil, []byte("<Delete><Object><Key>kept</Key></Object><Object><Key>dir/small</Key></Object></Delete>"))
	if rp.Status == 200 && (!strings.Contains(string(rp.Body), "AccessDenied") || strings.Contains(string(rp.Body), "<Deleted>")) {
		t.Errorf("several deletions through a seat that only reads: %d %s", rp.Status, rp.Body)
	} else if rp.Status != 200 && rp.Status != 403 {
		t.Errorf("several deletions through a seat that only reads: %d %s", rp.Status, rp.Body)
	}
	// It makes no bucket, as no seat does.
	if rp := d.do("PUT", "/other", nil, nil, nil); rp.Status != 403 {
		t.Errorf("a bucket made through a seat that only reads: %d", rp.Status)
	}
	if got := k.walk("lent", url.Values{}); got != before {
		t.Fatalf("the bucket after what a seat that only reads asked: %q, and before: %q", got, before)
	}
	// The keeping device's upload is as it was.
	k.must(k.do("GET", "/lent/parts", url.Values{"uploadId": {id}}, nil, nil), 200)
	if eng.asked.Load() != 0 {
		t.Fatalf("a device on a seat asked %d times for a root or for what a seat keeps none of", eng.asked.Load())
	}

	// The seat lent to change stores beside it, and the other reads it.
	w.put("lent", "from-seat", big)
	if got := d.get("lent", "from-seat"); !bytes.Equal(got, big) {
		t.Fatal("a seat that only reads does not read what another seat stored")
	}

	// Ended: its program is refused what it read.
	if _, err := k.book.End("restore"); err != nil {
		t.Fatal(err)
	}
	if rp := d.do("GET", "/lent/kept", nil, nil, nil); rp.Status == 200 {
		t.Fatal("a seat that only read still reads after it was ended")
	}
	w.must(w.do("HEAD", "/lent/kept", nil, nil, nil), 200)
}
