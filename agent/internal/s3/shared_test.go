package s3

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

// A bucket shared by a member's devices (RFC 0004): one device keeps it
// and the others are attached to it.

// second is the fake's network as another device of the same member sees
// it: the same objects and the same roots, and a root of its own.
type second struct {
	*engine.Fake
	device identity.Key
}

func (s *second) own(ctx context.Context) uint64 {
	rs, err := s.Fake.GetRoots(ctx, s.Fake.Member)
	if err != nil {
		return 0
	}
	for _, v := range rs.Views {
		if v.Device == s.device {
			return v.Version
		}
	}
	return 0
}

func (s *second) PutRoot(ctx context.Context, root engine.Root) (uint64, error) {
	if root.WrittenAt.IsZero() {
		root.WrittenAt = time.Now()
	}
	s.Fake.AddRoot(s.device, root)
	return s.own(ctx), nil
}

func (s *second) GetRoots(ctx context.Context, member identity.Key) (*engine.Roots, error) {
	rs, err := s.Fake.GetRoots(ctx, member)
	if err != nil {
		return nil, err
	}
	rs.Own, rs.Confirmed = 0, 0
	for _, v := range rs.Views {
		if v.Device == s.device {
			rs.Own, rs.Confirmed = v.Version, v.Version
		}
	}
	return rs, nil
}

// doored is the fake with a door on its roots: once armed, the next root
// waits at the door until it is opened.
type doored struct {
	*engine.Fake
	mu      sync.Mutex
	shut    chan struct{}
	arrived chan struct{}
}

func (e *doored) PutRoot(ctx context.Context, root engine.Root) (uint64, error) {
	e.mu.Lock()
	shut, arrived := e.shut, e.arrived
	e.shut = nil
	e.mu.Unlock()
	if shut != nil {
		close(arrived)
		<-shut
	}
	return e.Fake.PutRoot(ctx, root)
}

func (e *doored) arm() (arrived <-chan struct{}, open func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.shut, e.arrived = make(chan struct{}), make(chan struct{})
	shut := e.shut
	return e.arrived, func() { close(shut) }
}

// shareNet is one member's devices on the fake's network, each with its
// interface on, asking each other as the protocol between devices lets
// them.
type shareNet struct {
	t   *testing.T
	e   *engine.Fake
	log *slog.Logger

	mu      sync.Mutex
	svc     map[identity.Key]*Service
	away    map[identity.Key]bool
	old     map[identity.Key]bool
	refuses map[identity.Key]bool
	silent  map[identity.Key]bool                        // takes a question and never answers it
	asked   map[identity.Key]int                         // the questions each device was asked
	certs   map[identity.Key]*identity.SignedCertificate // a device that asks with its certificate: a seat
}

// sharer is one of the devices: its service, and a client that signs for
// its interface.
type sharer struct {
	*rig
	n      *shareNet
	s      *Service
	key    identity.Key
	change func(*ServiceConfig)
	end    func()
}

func deviceKey(b byte) identity.Key {
	var k identity.Key
	k[0], k[1] = b, 0x5a
	return k
}

func newShareNet(t *testing.T, log io.Writer) *shareNet {
	t.Helper()
	m, d := ids()
	n := &shareNet{t: t, e: engine.NewFake(m, d, 2, 4), svc: map[identity.Key]*Service{}, away: map[identity.Key]bool{}, old: map[identity.Key]bool{}}
	switch {
	case log != nil:
		n.log = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	case testing.Verbose():
		n.log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	default:
		n.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	// As in start: with REDUNDANET_TEST_PAGES every folder is in pages a
	// few names long.
	if os.Getenv("REDUNDANET_TEST_PAGES") != "" {
		t.Cleanup(snapshot.SetPageSize(2, 8))
	}
	return n
}

// ask is the request between two devices as the agent wires it, over
// the protocol the devices speak and a stream of this process: the
// device asked answers through its service, or is away, or runs a
// version from before.
func (n *shareNet) ask(from identity.Key) func(context.Context, identity.Key, []byte) ([]byte, error) {
	m, _ := ids()
	return func(ctx context.Context, to identity.Key, raw []byte) ([]byte, error) {
		n.mu.Lock()
		s, away, old, refuses, silent := n.svc[to], n.away[to], n.old[to], n.refuses[to], n.silent[to]
		cert := n.certs[from]
		if n.asked == nil {
			n.asked = map[identity.Key]int{}
		}
		n.asked[to]++
		n.mu.Unlock()
		switch {
		case silent:
			<-ctx.Done()
			return nil, ctx.Err()
		case old:
			return nil, ErrNotOffered
		case refuses:
			return nil, ErrRefuses
		case s == nil || away:
			return nil, errors.New("no path to the device")
		}
		remote := &shareproto.Remote{Member: m, Bucket: func(ctx context.Context, peer identity.Peer, ask []byte) ([]byte, error) {
			return s.Kept(ctx, peer, ask)
		}}
		c := shareproto.NewClient(shareproto.LocalOpener(identity.Peer{Device: from, Member: m, Certificate: cert}, shareproto.Serve(nil, remote, n.log)))
		return c.Bucket(ctx, to, raw)
	}
}

// askedOf is how many questions a device was asked.
func (n *shareNet) askedOf(key identity.Key) int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.asked[key]
}

func (n *shareNet) set(key identity.Key, away, old bool) {
	n.mu.Lock()
	n.away[key], n.old[key] = away, old
	n.mu.Unlock()
}

// device starts a device of the member with its interface on. The first
// of the fake's two keys is the fake's own device; any other sees the
// same network through second.
func (n *shareNet) device(key identity.Key, change func(*ServiceConfig)) *sharer {
	n.t.Helper()
	dir := n.t.TempDir()
	if err := os.WriteFile(SettingsFile(dir), []byte(`{"on":true,"addr":"127.0.0.1:0","access_key":"RNTEST","secret_key":"secret"}`), 0o600); err != nil {
		n.t.Fatal(err)
	}
	d := &sharer{n: n, key: key, change: change, rig: &rig{t: n.t, e: n.e, dir: dir, now: time.Now}}
	d.up()
	return d
}

func (d *sharer) up() {
	t, n := d.t, d.n
	t.Helper()
	m, own := ids()
	var eng engine.Engine = n.e
	if d.key != own {
		eng = &second{Fake: n.e, device: d.key}
	}
	cfg := ServiceConfig{DataDir: d.dir, Engine: eng, Member: m, Device: d.key, Log: n.log, Ask: n.ask(d.key),
		Tune: func(c *Config) {
			c.ChunkSize, c.Quiet, c.MaxAge = 1<<10, time.Hour, 100*time.Hour
			c.Pages = os.Getenv("REDUNDANET_TEST_PAGES") != ""
		}}
	if d.change != nil {
		d.change(&cfg)
	}
	if cfg.Keeper.IsZero() {
		cfg.Head = head.New(head.Config{Engine: cfg.Engine, Member: m, Device: d.key, Log: n.log})
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	g, st := s.running()
	if g == nil {
		cancel()
		t.Fatalf("the interface did not start: %s", st.Error)
	}
	var once sync.Once
	d.s, d.g, d.srv = s, g, &httptest.Server{URL: "http://" + st.Addr}
	d.end = func() {
		once.Do(func() {
			s.Stop()
			cancel()
		})
	}
	n.mu.Lock()
	n.svc[d.key] = s
	n.mu.Unlock()
	t.Cleanup(d.end)
}

// on turns the device's interface on again, where it listens now.
func (d *sharer) on() {
	d.t.Helper()
	addr, _, err := d.s.On("")
	if err != nil {
		d.t.Fatal(err)
	}
	d.srv.URL = "http://" + addr
	d.g, _ = d.s.running()
}

// walk lists a bucket to its end in pages, as a tool does: the keys and
// the folders rolled up.
func (d *sharer) walk(bucket string, q url.Values) string {
	d.t.Helper()
	var out []string
	q = url.Values{"list-type": {"2"}, "prefix": q["prefix"], "delimiter": q["delimiter"], "max-keys": q["max-keys"]}
	for k, v := range q {
		if len(v) == 0 {
			delete(q, k)
		}
	}
	for pages := 0; ; pages++ {
		l := d.list(bucket, q)
		for _, c := range l.Contents {
			out = append(out, fmt.Sprintf("%s %d %s", c.Key, c.Size, c.ETag))
		}
		for _, p := range l.CommonPrefixes {
			out = append(out, p.Prefix)
		}
		if !l.IsTruncated {
			return strings.Join(out, "\n")
		}
		if pages > 1000 || l.NextContinuationToken == "" {
			d.t.Fatalf("a listing that does not end: %+v", l)
		}
		q.Set("continuation-token", l.NextContinuationToken)
	}
}

// restart stops the device's agent and starts it again on its data
// directory.
func (d *sharer) restart() {
	d.t.Helper()
	d.end()
	d.up()
}

// root is a device's root as the servers hold it.
func (n *shareNet) root(key identity.Key) *engine.Root {
	n.t.Helper()
	rs, err := n.e.GetRoots(context.Background(), n.e.Member)
	if err != nil {
		n.t.Fatal(err)
	}
	for _, v := range rs.Views {
		if v.Device == key {
			return v.Root
		}
	}
	return nil
}

// waits is the changes a device's root carries.
func (n *shareNet) waits(key identity.Key) []tail.Record {
	n.t.Helper()
	r := n.root(key)
	if r == nil {
		return nil
	}
	recs, err := tail.Decode(r.Note)
	if err != nil {
		n.t.Fatal(err)
	}
	return recs
}

func (d *sharer) names() string {
	d.t.Helper()
	return string(d.must(d.do("GET", "/", nil, nil, nil), 200).Body)
}

// shown is a listing as a tool sees it: the keys with size and ETag, and
// the folders rolled up.
func shown(l listing) string {
	var b strings.Builder
	for _, c := range l.Contents {
		fmt.Fprintf(&b, "%s %d %s\n", c.Key, c.Size, c.ETag)
	}
	for _, p := range l.CommonPrefixes {
		fmt.Fprintf(&b, "%s\n", p.Prefix)
	}
	fmt.Fprintf(&b, "more=%v", l.IsTruncated)
	return b.String()
}

// One device keeps a bucket and another is attached to it: the attached
// device stores its bytes itself, the keeping device's root carries the
// change before the program is told OK, and both read the same bucket.
func TestABucketSharedByTwoDevices(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, a := n.device(own, nil), n.device(deviceKey(7), nil)

	fromK, big, small := random(3000, 1), random(12<<10, 2), []byte("small")
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.put("shared", "from-k", fromK)

	// Not shared: the other device is told so, and answers no such bucket.
	if _, err := a.s.Attach(ctx, "shared", identity.Key{}); err == nil || !strings.Contains(err.Error(), "not shared") {
		t.Fatalf("an attach to a bucket that is not shared: %v", err)
	}
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 404)
	if with, err := k.s.Share(ctx, "shared", nil); err != nil || with != nil {
		t.Fatalf("share: %v %v", with, err)
	}
	// The keeping device is found in the roots of the member's devices.
	at, err := a.s.Attach(ctx, "shared", identity.Key{})
	if err != nil || at.Device != own.String() || at.Warning != "" {
		t.Fatalf("attach: %+v %v", at, err)
	}
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 200)
	if !strings.Contains(a.names(), "<Name>shared</Name>") {
		t.Fatalf("the attached device does not list the bucket: %s", a.names())
	}
	// A tool that makes its bucket before it uses it is told it is there.
	a.must(a.do("PUT", "/shared", nil, nil, nil), 409)
	// The command that makes a bucket says the same, and makes none of
	// this device's own under the name.
	own0 := len(a.s.Status(ctx).Buckets)
	if made, err := a.s.Make(ctx, "shared"); err != nil || made {
		t.Fatalf("a bucket made under an attached name: %v %v", made, err)
	}
	if n := len(a.s.Status(ctx).Buckets); n != own0 {
		t.Fatalf("the device's own buckets after that: %d, and %d before", n, own0)
	}

	puts := n.e.Puts
	a.put("shared", "dir/from-a", big) // twelve chunks: an entry too long for a tail, put in a listing by the device that holds the bytes
	a.put("shared", "dir/small", small)
	a.must(a.do("PUT", "/shared/empty/", nil, nil, nil), 200)
	if n.e.Puts == puts {
		t.Fatal("the attached device stored nothing")
	}
	// Told OK, so the keeping device's root carries it; the attached
	// device's root carries nothing of the bucket.
	var keys []string
	wrapped := false
	for _, r := range n.waits(own) {
		keys = append(keys, r.Op+" "+r.Key)
		wrapped = wrapped || r.Key == "dir/from-a" && r.Flags&flagWrapped != 0
	}
	if got := strings.Join(keys, "|"); got != "put from-k|put dir/from-a|put dir/small|put empty/" || !wrapped {
		t.Fatalf("the keeping device's root carries: %s (wrapped %v)", got, wrapped)
	}
	if r := n.root(a.key); r != nil && (r.Note != "" || r.IndexCap != "") {
		t.Fatalf("the attached device's root carries something: %+v", r)
	}
	// Both read the same bucket, the bytes from the storage servers.
	for _, d := range []*sharer{k, a} {
		if !bytes.Equal(d.get("shared", "from-k"), fromK) || !bytes.Equal(d.get("shared", "dir/from-a"), big) || !bytes.Equal(d.get("shared", "dir/small"), small) {
			t.Fatal("an object differs between the two devices")
		}
		d.must(d.do("HEAD", "/shared/dir/from-a", nil, nil, nil), 200)
		d.must(d.do("GET", "/shared/nothing", nil, nil, nil), 404)
		if rp := d.must(d.do("GET", "/shared/dir/from-a", nil, map[string]string{"Range": "bytes=1000-2999"}, nil), 206); !bytes.Equal(rp.Body, big[1000:3000]) {
			t.Fatal("a range differs")
		}
	}
	same := func(when string) {
		t.Helper()
		for _, q := range []url.Values{
			{"list-type": {"2"}},
			{"list-type": {"2"}, "delimiter": {"/"}},
			{"list-type": {"2"}, "delimiter": {"/"}, "prefix": {"dir/"}},
			{"list-type": {"2"}, "prefix": {"dir/s"}},
			{"list-type": {"2"}, "start-after": {"dir/from-a"}},
			{"delimiter": {"/"}, "max-keys": {"1"}},
		} {
			kl, al := shown(k.list("shared", q)), shown(a.list("shared", q))
			if kl != al || len(q) == 1 && !strings.Contains(kl, "from-k") {
				t.Fatalf("%s: the listing %v differs:\n%s\nand\n%s", when, q, kl, al)
			}
		}
		if kk, ak := fmt.Sprint(k.keys("shared", "", 1)), fmt.Sprint(a.keys("shared", "", 1)); kk != ak {
			t.Fatalf("%s: in pages of one: %s and %s", when, kk, ak)
		}
	}
	same("from the tail")
	if got := fmt.Sprint(a.keys("shared", "", 2)); got != "[dir/from-a dir/small empty/ from-k]" {
		t.Fatalf("the keys through the attached device: %s", got)
	}

	// A copy: inside the bucket, out of it into a bucket of the attached
	// device's own, and into it from there.
	a.must(a.do("PUT", "/mine", nil, nil, nil), 200)
	a.must(a.do("PUT", "/shared/copy", nil, map[string]string{"X-Amz-Copy-Source": "/shared/dir/from-a"}, nil), 200)
	a.must(a.do("PUT", "/mine/taken", nil, map[string]string{"X-Amz-Copy-Source": "/shared/dir/from-a"}, nil), 200)
	a.put("mine", "given", fromK)
	a.must(a.do("PUT", "/shared/given", nil, map[string]string{"X-Amz-Copy-Source": "/mine/given"}, nil), 200)
	if !bytes.Equal(k.get("shared", "copy"), big) || !bytes.Equal(a.get("mine", "taken"), big) || !bytes.Equal(k.get("shared", "given"), fromK) {
		t.Fatal("a copy differs")
	}
	// The keeping device has no bucket of the attached device's own.
	k.must(k.do("HEAD", "/mine", nil, nil, nil), 404)

	// Deletions: one, and several in one request, one of them a key
	// that is not there, which S3 answers as deleted.
	a.must(a.do("DELETE", "/shared/copy", nil, nil, nil), 204)
	rp := a.must(a.do("POST", "/shared", url.Values{"delete": {""}}, nil, []byte("<Delete><Object><Key>given</Key></Object><Object><Key>dir/small</Key></Object><Object><Key>never</Key></Object></Delete>")), 200)
	if strings.Contains(string(rp.Body), "<Error>") || strings.Count(string(rp.Body), "<Deleted>") != 3 {
		t.Fatalf("several deletions: %s", rp.Body)
	}
	for _, key := range []string{"copy", "given", "dir/small"} {
		k.must(k.do("HEAD", "/shared/"+key, nil, nil, nil), 404)
	}

	// What only the keeping device does: the bucket is not deleted from
	// an attached device.
	a.must(a.do("DELETE", "/shared", nil, nil, nil), 403)
	k.must(k.do("HEAD", "/shared", nil, nil, nil), 200)

	// The status of each names the other, with what it asked for.
	st := k.s.Status(ctx)
	if len(st.Shared) != 1 || st.Shared[0].Bucket != "shared" || !st.Shared[0].Every || len(st.Shared[0].Devices) != 1 ||
		st.Shared[0].Devices[0].Device != a.key.String() || st.Shared[0].Devices[0].Changes != 9 || len(st.Attached) != 0 {
		t.Fatalf("the keeping device's status: %+v", st.Shared)
	}
	st = a.s.Status(ctx)
	if len(st.Attached) != 1 || st.Attached[0].Bucket != "shared" || st.Attached[0].Device != own.String() || !st.Attached[0].Answers || len(st.Shared) != 0 ||
		len(st.Buckets) != 1 || st.Buckets[0].Name != "mine" {
		t.Fatalf("the attached device's status: %+v, buckets %+v", st.Attached, st.Buckets)
	}

	// A fold on the keeping device, and a restart of each: the bucket is
	// the same from both, and stays shared and attached.
	k.fold()
	same("from the tree")
	k.restart()
	a.restart()
	same("after a restart of both")
	a.put("shared", "after", small)
	if !bytes.Equal(k.get("shared", "after"), small) {
		t.Fatal("a change after the restart is not on the keeping device")
	}
	// Detached, the interface answers the bucket no longer, and the
	// bucket is as it was.
	if err := a.s.Detach("shared"); err != nil {
		t.Fatal(err)
	}
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 404)
	if strings.Contains(a.names(), "<Name>shared</Name>") || a.s.Detach("shared") == nil {
		t.Fatal("a detached bucket is still listed, or detached twice")
	}
	if got := fmt.Sprint(k.keys("shared", "", 100)); got != "[after dir/from-a empty/ from-k]" {
		t.Fatalf("the bucket after the detaching: %s", got)
	}
}

// hear asks a device a question as another device's agent would, and
// gives its answer.
func hear(t *testing.T, s *Service, from identity.Key, q question) *heard {
	t.Helper()
	q.V = askVersion
	raw, err := identity.Marshal(&q)
	if err != nil {
		t.Fatal(err)
	}
	return hearRaw(t, s, from, raw)
}

func hearRaw(t *testing.T, s *Service, from identity.Key, raw []byte) *heard {
	t.Helper()
	out, err := s.Kept(context.Background(), identity.Peer{Device: from}, raw)
	if err != nil {
		t.Fatal(err)
	}
	var h heard
	if err := identity.Unmarshal(out, &h); err != nil {
		t.Fatalf("an answer that does not read: %v", err)
	}
	return &h
}

// A device answers a question about a bucket only for a bucket of its
// own that it shared with the asking device, and makes for it only the
// changes of an object and of an upload in parts, in that bucket and in
// the form its own requests make.
func TestWhoIsAnsweredAndWhatIsMade(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, a, b := n.device(own, nil), n.device(deviceKey(7), nil), n.device(deviceKey(8), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.must(k.do("PUT", "/private", nil, nil, nil), 200)
	k.put("shared", "kept", []byte("kept"))
	k.put("private", "kept", []byte("private"))
	var init struct{ UploadId string }
	if err := xml.Unmarshal(k.must(k.do("POST", "/private/parts", url.Values{"uploads": {""}}, nil, nil), 200).Body, &init); err != nil {
		t.Fatal(err)
	}

	// What cannot be shared.
	if _, err := k.s.Share(ctx, "nothing", nil); err == nil || !strings.Contains(err.Error(), "no bucket of that name") {
		t.Fatalf("a share of no bucket: %v", err)
	}
	if _, err := k.s.Share(ctx, "shared", []identity.Key{own}); err == nil || !strings.Contains(err.Error(), "this device") {
		t.Fatalf("a share with the device itself: %v", err)
	}
	if _, err := k.s.Share(ctx, "Not A Name", nil); err == nil {
		t.Fatal("a share of what is no bucket's name")
	}
	// Shared with one device: that one is answered, and no other.
	if with, err := k.s.Share(ctx, "shared", []identity.Key{a.key}); err != nil || len(with) != 1 || with[0] != a.key {
		t.Fatalf("share with one device: %v %v", with, err)
	}
	list := question{Op: askList, Bucket: "shared", Max: 10}
	if h := hear(t, k.s, a.key, list); h.Status != 0 || len(h.Items) != 1 || h.Items[0].Key != "kept" || h.Items[0].Size != 4 {
		t.Fatalf("the device it is shared with: %+v", h)
	}
	for what, h := range map[string]*heard{
		"another device of the member":   hear(t, k.s, b.key, list),
		"a bucket that is not shared":    hear(t, k.s, a.key, question{Op: askList, Bucket: "private"}),
		"its entry":                      hear(t, k.s, a.key, question{Op: askEntry, Bucket: "private", Key: "kept"}),
		"its uploads":                    hear(t, k.s, a.key, question{Op: askUpload, Bucket: "private"}),
		"its upload":                     hear(t, k.s, a.key, question{Op: askUpload, Bucket: "private", Key: "parts", Upload: init.UploadId}),
		"a change in it":                 hear(t, k.s, a.key, question{Op: askChange, Bucket: "private", Recs: []record{{Op: opDelete, Bucket: "private", Key: "kept"}}}),
		"a bucket that is not there":     hear(t, k.s, a.key, question{Op: askList, Bucket: "nothing"}),
		"the bucket of the uploads":      hear(t, k.s, a.key, question{Op: askList, Bucket: "uploads"}),
		"a device that is no device":     hear(t, k.s, identity.Key{}, list),
		"the keeping device, to itself":  hear(t, k.s, own, list),
		"a change by a device not named": hear(t, k.s, b.key, question{Op: askChange, Bucket: "shared", Recs: []record{{Op: opDelete, Bucket: "shared", Key: "kept"}}}),
	} {
		if h.Status != 403 || h.Code != "AccessDenied" || len(h.Items) != 0 || h.Entry != nil || h.Upload != nil || len(h.Uploads) != 0 {
			t.Errorf("%s was answered: %+v", what, h)
		}
	}

	// The changes that cannot be asked, and the forms that are not an
	// object's. file is an object as a request makes it.
	file := func() *snapshot.Entry {
		return &snapshot.Entry{Kind: snapshot.KindFile, Size: 2, Inline: []byte("ok"), Mtime: 1, Object: &meta{ETag: "e", Modified: 1}}
	}
	change := func(recs ...record) *heard {
		t.Helper()
		return hear(t, k.s, a.key, question{Op: askChange, Bucket: "shared", Recs: recs})
	}
	put := func(alter func(r *record)) *heard {
		t.Helper()
		r := record{Op: opPut, Bucket: "shared", Key: "made", Entry: file()}
		alter(&r)
		return change(r)
	}
	two, err := k.g.putListing(ctx, []snapshot.Entry{named(file(), "one"), named(file(), "two")})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := k.g.putListing(ctx, []snapshot.Entry{named(&snapshot.Entry{Kind: snapshot.KindDir, Cap: two}, wrappedName)})
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(capStr string) func(r *record) {
		return func(r *record) {
			r.Entry, r.Flags = &snapshot.Entry{Kind: snapshot.KindDir, Cap: capStr}, flagWrapped
		}
	}
	for what, c := range map[string]struct {
		h      *heard
		status int
	}{
		"making a bucket":                  {change(record{Op: opMake, Bucket: "shared"}), 403},
		"making another bucket":            {change(record{Op: opMake, Bucket: "made-by-a"}), 403},
		"deleting the bucket":              {change(record{Op: opRemove, Bucket: "shared"}), 403},
		"pointing the bucket at a tree":    {change(record{Op: opPoint, Bucket: "shared", Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: two}, Flags: flagReplace}), 400},
		"pointing it without the flag":     {change(record{Op: opPoint, Bucket: "shared", Entry: &snapshot.Entry{Kind: snapshot.KindDir, Cap: two}}), 403},
		"an operation nobody knows":        {change(record{Op: "xyz", Bucket: "shared"}), 403},
		"no change":                        {change(), 400},
		"a put into another bucket":        {put(func(r *record) { r.Bucket = "private" }), 400},
		"a put into no bucket":             {put(func(r *record) { r.Bucket = "" }), 400},
		"a deletion in another bucket":     {change(record{Op: opDelete, Bucket: "private", Key: "kept"}), 400},
		"a deletion with an entry":         {change(record{Op: opDelete, Bucket: "shared", Key: "kept", Entry: file()}), 400},
		"two puts in one question":         {change(record{Op: opPut, Bucket: "shared", Key: "one", Entry: file()}, record{Op: opPut, Bucket: "shared", Key: "two", Entry: file()}), 400},
		"a deletion and a put":             {change(record{Op: opDelete, Bucket: "shared", Key: "kept"}, record{Op: opPut, Bucket: "shared", Key: "two", Entry: file()}), 400},
		"a flag that replaces":             {put(func(r *record) { r.Flags = flagReplace }), 400},
		"a put without an entry":           {put(func(r *record) { r.Entry = nil }), 400},
		"a folder as an object":            {put(func(r *record) { r.Entry = &snapshot.Entry{Kind: snapshot.KindDir, Cap: two} }), 400},
		"a link as an object":              {put(func(r *record) { r.Entry.Kind, r.Entry.Target = snapshot.KindSymlink, "/etc" }), 400},
		"an object with a name of its own": {put(func(r *record) { r.Entry.Name = []byte("other") }), 400},
		"an object with a target":          {put(func(r *record) { r.Entry.Target = "/etc" }), 400},
		"an object with a mode":            {put(func(r *record) { r.Entry.Mode = 0o777 }), 400},
		"an object without what it has":    {put(func(r *record) { r.Entry.Object = nil }), 400},
		"an object that names no bytes":    {put(func(r *record) { r.Entry.Inline, r.Entry.Size = nil, 9 }), 400},
		"an object that names bytes badly": {put(func(r *record) { r.Entry.Inline, r.Entry.Cap = nil, "not a capability" }), 400},
		"an object named twice":            {put(func(r *record) { r.Entry.Inline, r.Entry.Cap, r.Entry.Chunks = nil, two, []string{two} }), 400},
		"a key that is none":               {put(func(r *record) { r.Key = "a//b" }), 400},
		"a folder with bytes":              {put(func(r *record) { r.Key = "folder/" }), 400},
		"a put with a part's number":       {put(func(r *record) { r.Part = 3 }), 400},
		"metadata over its bound":          {put(func(r *record) { r.Entry.Object.User = map[string]string{"word": strings.Repeat("w", 3<<10)} }), 400},
		"headers over their bound": {put(func(r *record) {
			r.Entry.Object.Headers = map[string]string{"cache-control": strings.Repeat("w", 9<<10)}
		}), 400},
		"a type over the headers' bound": {put(func(r *record) { r.Entry.Object.Type = strings.Repeat("w", 9<<10) }), 400},
		"a change over its bound":        {put(func(r *record) { r.Entry.Object.ETag = strings.Repeat("w", 17<<10) }), 400},
		"a listing of two as an object":  {put(wrap(two)), 400},
		"a listing of a folder":          {put(wrap(folder)), 400},
		"a wrapped change with bytes":    {put(func(r *record) { wrap(two)(r); r.Entry.Inline = []byte("x") }), 400},
		"a wrapped change with a name":   {put(func(r *record) { wrap(two)(r); r.Entry.Name = []byte("other") }), 400},
		"a wrapped change, no listing":   {put(func(r *record) { r.Flags = flagWrapped }), 400},
		"a put for an upload of another": {put(func(r *record) { r.Upload = init.UploadId }), 404},
		"a part of another bucket's":     {change(record{Op: opPart, Upload: init.UploadId, Part: 1, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Object: &meta{ETag: "e"}}}), 404},
		"giving up another bucket's":     {change(record{Op: opAbort, Upload: init.UploadId}), 404},
		"an upload under a name in use":  {change(record{Op: opUpload, Bucket: "shared", Key: "parts", Upload: init.UploadId, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Object: &meta{}}}), 400},
		"an upload under no name":        {change(record{Op: opUpload, Bucket: "shared", Key: "parts", Upload: "short", Entry: &snapshot.Entry{Kind: snapshot.KindFile, Object: &meta{}}}), 400},
		"an upload with bytes":           {change(record{Op: opUpload, Bucket: "shared", Key: "parts", Upload: strings.Repeat("ab", 16), Entry: file()}), 400},
		"an upload in another bucket":    {change(record{Op: opUpload, Bucket: "private", Key: "parts", Upload: strings.Repeat("ab", 16), Entry: &snapshot.Entry{Kind: snapshot.KindFile, Object: &meta{}}}), 400},
		"a part numbered zero":           {change(record{Op: opPart, Upload: init.UploadId, Entry: file()}), 400},
		"a part that names a bucket":     {change(record{Op: opPart, Bucket: "private", Upload: init.UploadId, Part: 1, Entry: file()}), 400},
	} {
		if c.h.Status != c.status {
			t.Errorf("%s: answered %d %s %q, and not %d", what, c.h.Status, c.h.Code, c.h.Message, c.status)
		}
	}
	// A question in a form this version does not read.
	for what, c := range map[string]struct {
		raw    []byte
		status int
	}{
		"bytes that are no question":    {[]byte("not a question"), 400},
		"nothing":                       {nil, 400},
		"a version from later":          {mustMarshal(t, map[string]any{"v": 2, "o": askList, "b": "shared"}), 501},
		"a field nobody knows":          {mustMarshal(t, map[string]any{"v": 1, "o": askList, "b": "shared", "zz": 1}), 400},
		"an unknown question":           {mustMarshal(t, &question{V: 1, Op: "zzz", Bucket: "shared"}), 400},
		"more names than a page has":    {mustMarshal(t, &question{V: 1, Op: askList, Bucket: "shared", Max: 5000}), 400},
		"a key too long":                {mustMarshal(t, &question{V: 1, Op: askEntry, Bucket: "shared", Key: strings.Repeat("k", 2000)}), 400},
		"an upload's name that is none": {mustMarshal(t, &question{V: 1, Op: askUpload, Bucket: "shared", Key: "parts", Upload: "../x"}), 404},
		"a bucket's name that is none":  {mustMarshal(t, &question{V: 1, Op: askList, Bucket: "../private"}), 400},
		"too many changes":              {mustMarshal(t, &question{V: 1, Op: askChange, Bucket: "shared", Recs: make([]record, changesMax+1)}), 400},
	} {
		if h := hearRaw(t, k.s, a.key, c.raw); h.Status != c.status {
			t.Errorf("%s: answered %d %s %q, and not %d", what, h.Status, h.Code, h.Message, c.status)
		}
	}
	// Nothing of all that was made: the two buckets are as they were,
	// the upload of the other bucket is there, and no bucket was made.
	if got := fmt.Sprint(k.keys("shared", "", 100), k.keys("private", "", 100)); got != "[kept] [kept]" {
		t.Fatalf("after what was refused: %s", got)
	}
	k.must(k.do("GET", "/private/parts", url.Values{"uploadId": {init.UploadId}}, nil, nil), 200)
	k.must(k.do("HEAD", "/made-by-a", nil, nil, nil), 404)
	if got := string(k.get("private", "kept")); got != "private" {
		t.Fatalf("the other bucket's object: %q", got)
	}
	// And what an attached device does ask is made.
	if h := put(func(*record) {}); h.Status != 0 {
		t.Fatalf("a put as a request makes it: %+v", h)
	}
	if h := change(record{Op: opDelete, Bucket: "shared", Key: "kept"}, record{Op: opDelete, Bucket: "shared", Key: "never"}); h.Status != 0 {
		t.Fatalf("two deletions: %+v", h)
	}
	if got := fmt.Sprint(k.keys("shared", "", 100)); got != "[made]" || string(k.get("shared", "made")) != "ok" {
		t.Fatalf("after what was asked: %s", got)
	}

	// Taken back from one device, from all, and what cannot be.
	if _, err := k.s.Share(ctx, "shared", []identity.Key{b.key}); err != nil {
		t.Fatal(err)
	}
	if h := hear(t, k.s, b.key, list); h.Status != 0 {
		t.Fatalf("the second device it is shared with: %+v", h)
	}
	if _, err := k.s.Unshare("shared", []identity.Key{deviceKey(9)}); err == nil {
		t.Fatal("taken back from a device it was not shared with")
	}
	if left, err := k.s.Unshare("shared", []identity.Key{a.key}); err != nil || len(left) != 1 || left[0] != b.key {
		t.Fatalf("unshare from one: %v %v", left, err)
	}
	if h := hear(t, k.s, a.key, list); h.Status != 403 {
		t.Fatalf("the device it was taken back from: %+v", h)
	}
	if h := hear(t, k.s, b.key, list); h.Status != 0 {
		t.Fatalf("the device it is still shared with: %+v", h)
	}
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Unshare("shared", []identity.Key{a.key}); err == nil || !strings.Contains(err.Error(), "every device") {
		t.Fatalf("one device taken out of all: %v", err)
	}
	if left, err := k.s.Unshare("shared", nil); err != nil || left != nil {
		t.Fatalf("unshare: %v %v", left, err)
	}
	if h := hear(t, k.s, b.key, list); h.Status != 403 {
		t.Fatalf("after the unsharing: %+v", h)
	}
	if _, err := k.s.Unshare("shared", nil); err == nil {
		t.Fatal("a bucket that is not shared was taken back")
	}
	// A device that answers none of the member's devices shares nothing.
	lone := n.device(deviceKey(9), func(c *ServiceConfig) { c.NoRemote = true })
	lone.must(lone.do("PUT", "/alone", nil, nil, nil), 200)
	if _, err := lone.s.Share(ctx, "alone", nil); err == nil || !strings.Contains(err.Error(), "--no-remote") {
		t.Fatalf("a share on a device that answers nobody: %v", err)
	}
}

func named(e *snapshot.Entry, name string) snapshot.Entry {
	c := *e
	c.Name, c.UTF8 = snapshot.MakeName(name)
	return c
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := identity.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// While the keeping device is away, or has its interface off, an
// attached device answers 503 and keeps nothing to send later.
func TestTheKeepingDeviceIsAway(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	full := false
	k := n.device(own, nil)
	a := n.device(deviceKey(7), func(c *ServiceConfig) {
		c.Budget = func(context.Context) error {
			if full {
				return errQuota
			}
			return nil
		}
	})
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.put("shared", "there", []byte("there"))
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	answers := func(want bool, why string) {
		t.Helper()
		st := a.s.Status(ctx)
		if len(st.Attached) != 1 || st.Attached[0].Answers != want || !strings.Contains(st.Attached[0].Error, why) {
			t.Fatalf("the attached device's status: %+v, and not answers=%v %q", st.Attached, want, why)
		}
	}
	answers(true, "")

	n.set(own, true, false)
	for _, rp := range []reply{
		a.do("PUT", "/shared/lost", nil, nil, []byte("lost")),
		a.do("PUT", "/shared/lost-big", nil, nil, random(5000, 1)),
		a.do("GET", "/shared/there", nil, nil, nil),
		a.do("HEAD", "/shared/there", nil, nil, nil),
		a.do("DELETE", "/shared/there", nil, nil, nil),
		a.do("GET", "/shared", url.Values{"list-type": {"2"}}, nil, nil),
		a.do("POST", "/shared/parts", url.Values{"uploads": {""}}, nil, nil),
		a.do("GET", "/shared", url.Values{"uploads": {""}}, nil, nil),
		a.do("POST", "/shared", url.Values{"delete": {""}}, nil, []byte("<Delete><Object><Key>there</Key></Object></Delete>")),
	} {
		if rp.Status != 503 {
			t.Fatalf("with the keeping device away: %d %s", rp.Status, rp.Body)
		}
	}
	// The bucket is there all the while, and listed.
	a.must(a.do("HEAD", "/shared", nil, nil, nil), 200)
	if !strings.Contains(a.names(), "<Name>shared</Name>") {
		t.Fatal("the bucket is not listed while its keeping device is away")
	}
	answers(false, "no path to the device")
	// Back: nothing that was answered 503 is made later.
	n.set(own, false, false)
	if got := fmt.Sprint(a.keys("shared", "", 100)); got != "[there]" {
		t.Fatalf("after the keeping device came back: %s", got)
	}
	answers(true, "")

	// Its interface off: the same, and on again it answers.
	if err := k.s.Off(); err != nil {
		t.Fatal(err)
	}
	if rp := a.do("PUT", "/shared/off", nil, nil, []byte("off")); rp.Status != 503 || !strings.Contains(string(rp.Body), "interface off") {
		t.Fatalf("with the keeping device's interface off: %d %s", rp.Status, rp.Body)
	}
	answers(false, "interface off")
	k.on()
	a.put("shared", "on", []byte("on"))
	answers(true, "")

	// A used-up allocation refuses the attached device's write as it
	// does a write to a bucket of its own, before a byte is stored.
	full = true
	puts := n.e.Puts
	if rp := a.do("PUT", "/shared/over", nil, nil, random(5000, 2)); rp.Status != 403 || !strings.Contains(string(rp.Body), "QuotaExceeded") || n.e.Puts != puts {
		t.Fatalf("a write over the allocation: %d %s", rp.Status, rp.Body)
	}
	full = false

	// An attach to a device that is away is made, with a warning, and
	// answers when the device does; one that runs a version from before
	// is not attached to.
	k.must(k.do("PUT", "/later", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "later", nil); err != nil {
		t.Fatal(err)
	}
	n.set(own, false, true)
	if _, err := a.s.Attach(ctx, "later", own); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("an attach to a device of a version from before: %v", err)
	}
	a.must(a.do("HEAD", "/later", nil, nil, nil), 404)
	// Neither is one that answers none of the member's devices.
	n.set(own, false, false)
	n.mu.Lock()
	n.refuses = map[identity.Key]bool{own: true}
	n.mu.Unlock()
	if _, err := a.s.Attach(ctx, "later", own); !errors.Is(err, ErrRefuses) {
		t.Fatalf("an attach to a device that answers none of the member's devices: %v", err)
	}
	a.must(a.do("HEAD", "/later", nil, nil, nil), 404)
	n.mu.Lock()
	n.refuses = nil
	n.mu.Unlock()
	n.set(own, true, false)
	at, err := a.s.Attach(ctx, "later", identity.Key{}) // found in the roots, which are on the network
	if err != nil || at.Device != own.String() || !strings.Contains(at.Warning, "did not answer") {
		t.Fatalf("an attach while the keeping device is away: %+v %v", at, err)
	}
	a.must(a.do("PUT", "/later/x", nil, nil, []byte("x")), 503)
	n.set(own, false, false)
	a.put("later", "x", []byte("x"))

	// Taken back while attached: refused, and the status says so.
	if _, err := k.s.Unshare("later", nil); err != nil {
		t.Fatal(err)
	}
	if rp := a.do("PUT", "/later/y", nil, nil, []byte("y")); rp.Status != 403 {
		t.Fatalf("after the bucket was taken back: %d %s", rp.Status, rp.Body)
	}
	if st := a.s.Status(ctx); len(st.Attached) != 2 || st.Attached[0].Bucket != "later" || st.Attached[0].Answers || !strings.Contains(st.Attached[0].Error, "not shared") {
		t.Fatalf("the status after the bucket was taken back: %+v", st.Attached)
	}
}

// Taking a bucket back ends a question that is being answered, and the
// next is refused.
func TestUnshareEndsAQuestion(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	door := &doored{Fake: n.e}
	k := n.device(own, func(c *ServiceConfig) { c.Engine = door })
	a := n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	arrived, open := door.arm()
	answered := make(chan reply, 1)
	go func() { answered <- a.do("PUT", "/shared/asked", nil, nil, []byte("asked")) }()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the change did not reach the keeping device's root")
	}
	if _, err := k.s.Unshare("shared", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case rp := <-answered:
		// Whether the change was made is not known to the program,
		// which is what 503 says.
		if rp.Status != 503 {
			t.Fatalf("the question that was being answered: %d %s", rp.Status, rp.Body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the question went on after the bucket was taken back")
	}
	open()
	if rp := a.do("PUT", "/shared/next", nil, nil, []byte("next")); rp.Status != 403 {
		t.Fatalf("the next question: %d %s", rp.Status, rp.Body)
	}
	k.must(k.do("HEAD", "/shared/next", nil, nil, nil), 404)
}

// Turning the keeping device's interface off ends a question that is
// being answered, as it ends a request of its own programs.
func TestOffEndsAQuestion(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	door := &doored{Fake: n.e}
	k := n.device(own, func(c *ServiceConfig) { c.Engine = door })
	a := n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	arrived, open := door.arm()
	answered := make(chan reply, 1)
	go func() { answered <- a.do("PUT", "/shared/asked", nil, nil, []byte("asked")) }()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the change did not reach the keeping device's root")
	}
	stopped := make(chan struct{})
	go func() {
		k.s.Stop() // the agent's stop: it waits for the root at the door
		close(stopped)
	}()
	select {
	case rp := <-answered:
		if rp.Status != 503 {
			t.Fatalf("the question that was being answered: %d %s", rp.Status, rp.Body)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the question went on after the keeping device's interface was stopped")
	}
	open()
	select {
	case <-stopped:
	case <-time.After(30 * time.Second):
		t.Fatal("the interface did not stop")
	}
	if rp := a.do("PUT", "/shared/next", nil, nil, []byte("next")); rp.Status != 503 {
		t.Fatalf("a question to a device whose interface is stopped: %d %s", rp.Status, rp.Body)
	}
}

// A question is bounded on both sides: when the program's request ends,
// the attached device stops waiting and the keeping device stops
// answering.
func TestAQuestionEndsWithTheProgramsRequest(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	door := &doored{Fake: n.e}
	k := n.device(own, func(c *ServiceConfig) { c.Engine = door })
	a := n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	answering := func() int {
		k.s.smu.Lock()
		defer k.s.smu.Unlock()
		return len(k.s.asking)
	}
	arrived, open := door.arm()
	defer open()
	rctx, end := context.WithCancel(ctx)
	answered := make(chan *apiError, 1)
	go func() {
		// What a request of a program does with its own context.
		answered <- a.g.commitIn(rctx, a.g.bucketFor("shared"), record{Op: opPut, Bucket: "shared", Key: "asked",
			Entry: entryOf(nil, []byte("v"), 1, &meta{ETag: "e", Modified: 1}, 1)})
	}()
	select {
	case <-arrived:
	case <-time.After(30 * time.Second):
		t.Fatal("the change did not reach the keeping device's root")
	}
	if n := answering(); n != 1 {
		t.Fatalf("%d questions are being answered, and not the one", n)
	}
	end()
	select {
	case e := <-answered:
		if e == nil || e.Status != 503 {
			t.Fatalf("the attached device, its program's request over: %+v", e)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the attached device went on waiting after its program's request ended")
	}
	// The root still waits at the door, and the keeping device has let
	// go of the question all the same.
	for wait := time.Now().Add(30 * time.Second); answering() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(wait) {
			t.Fatal("the keeping device went on answering a question nobody waits for")
		}
	}
	// That request's ending is not the keeping device's failure.
	if st := a.s.Status(ctx); len(st.Attached) != 1 || !st.Attached[0].Answers {
		t.Fatalf("the status after a request that ended: %+v", st.Attached)
	}
}

// An entry too long for one message is answered as the name of a listing
// that holds it, which the attached device reads from the network. The
// listing is made once for an entry.
func TestAnEntryTooLongForAMessage(t *testing.T) {
	ctx := context.Background()
	was := entryMax
	entryMax = 300
	t.Cleanup(func() { entryMax = was })
	n := newShareNet(t, nil)
	_, own := ids()
	k, a := n.device(own, nil), n.device(deviceKey(7), nil)
	big, short := random(12<<10, 4), []byte("short")
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.put("shared", "big", big)
	k.put("shared", "short", short)
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	first := hear(t, k.s, a.key, question{Op: askEntry, Bucket: "shared", Key: "big"})
	if first.Status != 0 || first.Entry != nil || first.In == "" {
		t.Fatalf("the entry of a long object: %+v", first)
	}
	if h := hear(t, k.s, a.key, question{Op: askEntry, Bucket: "shared", Key: "short"}); h.Status != 0 || h.Entry == nil || h.In != "" || len(h.Entry.Name) != 0 {
		t.Fatalf("the entry of a short object: %+v", h)
	}
	if h := hear(t, k.s, a.key, question{Op: askEntry, Bucket: "shared", Key: "nothing"}); h.Status != 0 || h.Entry != nil || h.In != "" {
		t.Fatalf("the entry of no object: %+v", h)
	}
	for i := 0; i < 3; i++ {
		if !bytes.Equal(a.get("shared", "big"), big) {
			t.Fatal("the long object differs through the attached device")
		}
	}
	a.must(a.do("HEAD", "/shared/big", nil, nil, nil), 200)
	if rp := a.must(a.do("GET", "/shared/big", nil, map[string]string{"Range": "bytes=5000-5999"}, nil), 206); !bytes.Equal(rp.Body, big[5000:6000]) {
		t.Fatal("a range of the long object differs")
	}
	if again := hear(t, k.s, a.key, question{Op: askEntry, Bucket: "shared", Key: "big"}); again.In != first.In {
		t.Fatal("a second listing was made for the same entry")
	}
	k.g.mu.Lock()
	made := len(k.g.long)
	k.g.mu.Unlock()
	if made != 1 {
		t.Fatalf("%d listings were made for one long entry", made)
	}
	// The object replaced, its entry is another, and so is the listing.
	k.put("shared", "big", random(12<<10, 5))
	if other := hear(t, k.s, a.key, question{Op: askEntry, Bucket: "shared", Key: "big"}); other.In == "" || other.In == first.In {
		t.Fatalf("the entry of the object that replaced it: %+v", other)
	}
}

// An upload in parts is the keeping device's state: a part comes from
// one device and the next from another, it goes on after a restart of
// either, and the device that completes it asks for the parts. With
// answers a few names long, a listing, the parts and the uploads come in
// several answers.
func TestAnUploadInPartsFromTwoDevices(t *testing.T) {
	ctx := context.Background()
	was := answerMax
	answerMax = 300
	t.Cleanup(func() { answerMax = was })
	n := newShareNet(t, nil)
	_, own := ids()
	k, a := n.device(own, nil), n.device(deviceKey(7), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	if _, err := k.s.Share(ctx, "shared", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "shared", own); err != nil {
		t.Fatal(err)
	}
	var init struct{ UploadId string }
	rp := a.must(a.do("POST", "/shared/dir/whole", url.Values{"uploads": {""}}, map[string]string{"Content-Type": "application/x-test", "X-Amz-Meta-Word": "kept"}, nil), 200)
	if err := xml.Unmarshal(rp.Body, &init); err != nil || !isUploadID(init.UploadId) {
		t.Fatalf("no upload: %s", rp.Body)
	}
	id := url.Values{"uploadId": {init.UploadId}}
	parts := [][]byte{random(3<<10, 1), random(2<<10+7, 2), random(4<<10, 3), random(900, 4), random(1<<10, 5), random(77, 6)}
	var done strings.Builder
	var all []byte
	done.WriteString("<CompleteMultipartUpload>")
	send := func(d *sharer, i int) {
		t.Helper()
		rp := d.must(d.do("PUT", "/shared/dir/whole", url.Values{"uploadId": {init.UploadId}, "partNumber": {fmt.Sprint(i + 1)}}, nil, parts[i]), 200)
		fmt.Fprintf(&done, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag></Part>", i+1, rp.Header.Get("ETag"))
		all = append(all, parts[i]...)
	}
	listed := func(want int, when string) {
		t.Helper()
		kp, ap := k.must(k.do("GET", "/shared/dir/whole", id, nil, nil), 200), a.must(a.do("GET", "/shared/dir/whole", id, nil, nil), 200)
		strip := func(b []byte) string { return string(b) }
		if strings.Count(strip(ap.Body), "<Part>") != want || strip(kp.Body) != strip(ap.Body) {
			t.Fatalf("%s: the parts listed differ, or are not %d:\n%s\nand\n%s", when, want, kp.Body, ap.Body)
		}
	}
	send(a, 0)
	send(k, 1) // the next part from the keeping device's own interface
	listed(2, "two parts")
	k.restart()
	send(a, 2)
	a.restart()
	send(a, 3)
	k.fold() // the upload goes out of the tail and into a tree
	send(k, 4)
	send(a, 5)
	listed(6, "six parts")
	// A second upload, given up from the attached device, and the
	// uploads in progress as each device lists them.
	var other struct{ UploadId string }
	if err := xml.Unmarshal(k.must(k.do("POST", "/shared/other", url.Values{"uploads": {""}}, nil, nil), 200).Body, &other); err != nil {
		t.Fatal(err)
	}
	ups := func(d *sharer) string {
		t.Helper()
		var l struct {
			Upload []struct{ Key, UploadId string }
		}
		if err := xml.Unmarshal(d.must(d.do("GET", "/shared", url.Values{"uploads": {""}}, nil, nil), 200).Body, &l); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, u := range l.Upload {
			out = append(out, u.Key+" "+u.UploadId)
		}
		return strings.Join(out, "|")
	}
	want := "dir/whole " + init.UploadId + "|other " + other.UploadId
	if ku, au := ups(k), ups(a); ku != want || au != want {
		t.Fatalf("the uploads in progress: %q and %q, and not %q", ku, au, want)
	}
	a.must(a.do("DELETE", "/shared/other", url.Values{"uploadId": {other.UploadId}}, nil, nil), 204)
	a.must(a.do("DELETE", "/shared/other", url.Values{"uploadId": {other.UploadId}}, nil, nil), 404)
	a.must(a.do("PUT", "/shared/other", url.Values{"uploadId": {other.UploadId}, "partNumber": {"1"}}, nil, []byte("late")), 404)
	a.must(a.do("PUT", "/shared/dir/whole", url.Values{"uploadId": {"not an upload"}, "partNumber": {"1"}}, nil, []byte("late")), 404)

	// Completed from the attached device: a list that names a part the
	// upload has not is refused, the right one makes the object.
	a.must(a.do("POST", "/shared/dir/whole", id, nil, []byte(`<CompleteMultipartUpload><Part><PartNumber>9</PartNumber><ETag>"none"</ETag></Part></CompleteMultipartUpload>`)), 400)
	done.WriteString("</CompleteMultipartUpload>")
	a.must(a.do("POST", "/shared/dir/whole", id, nil, []byte(done.String())), 200)
	for _, d := range []*sharer{k, a} {
		rp := d.must(d.do("GET", "/shared/dir/whole", nil, nil, nil), 200)
		if !bytes.Equal(rp.Body, all) || rp.Header.Get("Content-Type") != "application/x-test" || rp.Header.Get("X-Amz-Meta-Word") != "kept" {
			t.Fatalf("the completed object differs, or lost its headers: %v", rp.Header)
		}
		if got := ups(d); got != "" {
			t.Fatalf("uploads in progress after the completing: %q", got)
		}
	}
	a.must(a.do("POST", "/shared/dir/whole", id, nil, []byte(done.String())), 404)

	// A listing longer than one answer, through the attached device.
	for i := 0; i < 40; i++ {
		k.put("shared", fmt.Sprintf("many/key-%02d", i), []byte{byte(i)})
	}
	// A page through the attached device may be shorter than the one
	// asked for, as S3 lets a page be: a tool goes on from it.
	for _, q := range []url.Values{{}, {"prefix": {"many/"}, "max-keys": {"7"}}, {"delimiter": {"/"}}, {"delimiter": {"/"}, "prefix": {"many/"}, "max-keys": {"3"}}} {
		if kl, al := k.walk("shared", q), a.walk("shared", q); kl != al || kl == "" {
			t.Fatalf("the listing %v differs:\n%s\nand\n%s", q, kl, al)
		}
	}
	if kk, ak := k.keys("shared", "", 1000), a.keys("shared", "", 1000); fmt.Sprint(kk) != fmt.Sprint(ak) || len(ak) != 41 {
		t.Fatalf("the whole listing: %d and %d keys", len(kk), len(ak))
	}
	// One answer holds fewer names than were asked for, and says more
	// follow.
	if h := hear(t, k.s, a.key, question{Op: askList, Bucket: "shared", Prefix: "many/", Max: 1000}); h.Status != 0 || !h.More || len(h.Items) == 0 || len(h.Items) >= 40 {
		t.Fatalf("an answer longer than a message may be: %d names, more %v", len(h.Items), h.More)
	}
}

// What a device shares and is attached to is a file of its data
// directory: it is there after a restart, a bucket that is deleted is
// shared no longer, and a list this version does not read stops the
// sharing and not the device's own buckets.
func TestTheSharingIsAFileOfTheDevice(t *testing.T) {
	ctx := context.Background()
	n := newShareNet(t, nil)
	_, own := ids()
	k, a, c := n.device(own, nil), n.device(deviceKey(7), nil), n.device(deviceKey(8), nil)
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	k.must(k.do("PUT", "/twin", nil, nil, nil), 200)
	c.must(c.do("PUT", "/twin", nil, nil, nil), 200)
	a.must(a.do("PUT", "/mine", nil, nil, nil), 200)
	k.must(k.do("PUT", "/mine", nil, nil, nil), 200)
	for _, b := range []string{"shared", "twin", "mine"} {
		if _, err := k.s.Share(ctx, b, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.s.Share(ctx, "twin", nil); err != nil {
		t.Fatal(err)
	}
	// What is not attached to.
	for what, c := range map[string]struct {
		bucket string
		from   identity.Key
		why    string
	}{
		"a bucket no device has":              {"nothing", identity.Key{}, "no other device of yours"},
		"a bucket the device named has not":   {"nothing", own, "not shared"},
		"a name of a bucket of its own":       {"mine", own, "a bucket of that name"},
		"a name two devices have":             {"twin", identity.Key{}, "--from names the one"},
		"this device":                         {"shared", a.key, "this device"},
		"what is no bucket's name":            {"No", own, "3 to 63"},
		"a device that is not of the network": {"shared", deviceKey(99), "did not answer"},
	} {
		at, err := a.s.Attach(ctx, c.bucket, c.from)
		if what == "a device that is not of the network" {
			// Attached with a warning: the device may be away.
			if err != nil || !strings.Contains(at.Warning, c.why) {
				t.Errorf("%s: %+v %v", what, at, err)
			}
			if err := a.s.Detach(c.bucket); err != nil {
				t.Error(err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %+v %v, and not %q", what, at, err, c.why)
		}
		// Not told the device and unable to tell: the refusal says so to
		// whoever reads it as a value, with the devices that have the
		// bucket, and no other refusal does.
		var which *WhichDevice
		switch what {
		case "a bucket no device has":
			if !errors.Is(err, ErrWhichDevice) || !errors.As(err, &which) || len(which.Devices) != 0 {
				t.Errorf("%s: %v is not the refusal that asks which device, with none", what, err)
			}
		case "a name two devices have":
			if !errors.Is(err, ErrWhichDevice) || !errors.As(err, &which) || len(which.Devices) != 2 || which.Devices[0] == which.Devices[1] {
				t.Errorf("%s: %v is not the refusal that asks which device, with the two", what, err)
			} else {
				for _, d := range which.Devices {
					if !strings.Contains(err.Error(), d.String()) {
						t.Errorf("%s: %v does not name %s", what, err, d)
					}
				}
			}
		default:
			if errors.Is(err, ErrWhichDevice) {
				t.Errorf("%s: %v asks which device", what, err)
			}
		}
	}
	if at, err := a.s.Attach(ctx, "twin", c.key); err != nil || at.Device != c.key.String() {
		t.Fatalf("an attach to the one of two that was named: %+v %v", at, err)
	}
	if _, err := a.s.Attach(ctx, "shared", identity.Key{}); err != nil {
		t.Fatal(err)
	}
	// Attached again: nothing changes. To another device: it is that one.
	if at, err := a.s.Attach(ctx, "twin", identity.Key{}); err != nil || at.Device != c.key.String() {
		t.Fatalf("attached a second time: %+v %v", at, err)
	}
	a.put("twin", "on-c", []byte("c"))
	if at, err := a.s.Attach(ctx, "twin", own); err != nil || at.Device != own.String() {
		t.Fatalf("attached to the other of the two: %+v %v", at, err)
	}
	a.must(a.do("HEAD", "/twin/on-c", nil, nil, nil), 404)
	c.must(c.do("HEAD", "/twin/on-c", nil, nil, nil), 200)
	// No bucket of the device's own takes the name of one it is
	// attached to.
	a.must(a.do("PUT", "/shared", nil, nil, nil), 409)
	if err := a.s.Copy(ctx, "mine", "shared", "", identity.Key{}); err == nil || !strings.Contains(err.Error(), "attached") {
		t.Fatalf("a copy under the name of an attached bucket: %v", err)
	}

	// The two lists are there after a restart of each.
	k.restart()
	a.restart()
	a.put("shared", "x", []byte("x"))
	if st := a.s.Status(ctx); len(st.Attached) != 2 || st.Attached[0].Bucket != "shared" || st.Attached[1].Bucket != "twin" || st.Attached[1].Device != own.String() {
		t.Fatalf("attached after a restart: %+v", st.Attached)
	}
	if st := k.s.Status(ctx); len(st.Shared) != 3 {
		t.Fatalf("shared after a restart: %+v", st.Shared)
	}
	// The interface off, the commands that need the buckets say so, and
	// the lists are shown all the same.
	if err := a.s.Off(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, "mine", own); !errors.Is(err, ErrOff) {
		t.Fatalf("an attach with the interface off: %v", err)
	}
	if st := a.s.Status(ctx); len(st.Attached) != 2 {
		t.Fatalf("the status with the interface off: %+v", st.Attached)
	}
	a.on()

	// A bucket that is deleted is shared no longer, and one made again
	// under its name is another bucket.
	k.must(k.do("DELETE", "/shared/x", nil, nil, nil), 204)
	k.must(k.do("DELETE", "/shared", nil, nil, nil), 204)
	if st := k.s.Status(ctx); len(st.Shared) != 2 {
		t.Fatalf("shared after the bucket was deleted: %+v", st.Shared)
	}
	k.must(k.do("PUT", "/shared", nil, nil, nil), 200)
	if rp := a.do("PUT", "/shared/y", nil, nil, []byte("y")); rp.Status != 403 {
		t.Fatalf("a bucket made again under the name of a shared one: %d %s", rp.Status, rp.Body)
	}

	// A list this version does not read: the device's own buckets are
	// answered, nothing is shared or attached, and the file stays.
	raw, err := os.ReadFile(SharingFile(a.dir))
	if err != nil {
		t.Fatal(err)
	}
	later := bytes.Replace(raw, []byte(`"attached"`), []byte(`"read_only": ["twin"], "attached"`), 1)
	if bytes.Equal(later, raw) {
		t.Fatalf("the file is not what this test thinks: %s", raw)
	}
	if err := os.WriteFile(SharingFile(a.dir), later, 0o600); err != nil {
		t.Fatal(err)
	}
	a.restart()
	a.must(a.do("HEAD", "/mine", nil, nil, nil), 200)
	a.must(a.do("HEAD", "/twin", nil, nil, nil), 404)
	if st := a.s.Status(ctx); !strings.Contains(st.SharingError, "does not read") || len(st.Attached) != 0 {
		t.Fatalf("the status with a list that does not read: %+v", st)
	}
	if _, err := a.s.Share(ctx, "mine", nil); err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Fatalf("a share over a list that does not read: %v", err)
	}
	if _, err := a.s.Attach(ctx, "twin", own); err == nil || !strings.Contains(err.Error(), "does not read") {
		t.Fatalf("an attach over a list that does not read: %v", err)
	}
	if now, _ := os.ReadFile(SharingFile(a.dir)); !bytes.Equal(now, later) {
		t.Fatal("a list that does not read was written over")
	}
}

// The log of neither device names a bucket or a key, at any level.
func TestTheLogOfNeitherDeviceNamesABucketOrAKey(t *testing.T) {
	ctx := context.Background()
	const bucket, other, folder, name, word = "zebra-vault", "okapi-vault", "giraffe-folder", "heron-object", "pelican-value"
	out := &written{}
	n := newShareNet(t, out)
	_, own := ids()
	k, a := n.device(own, nil), n.device(deviceKey(7), nil)
	key := folder + "/" + name
	k.must(k.do("PUT", "/"+bucket, nil, nil, nil), 200)
	k.must(k.do("PUT", "/"+other, nil, nil, nil), 200)
	_, _ = a.s.Attach(ctx, bucket, own) // refused: not shared
	if _, err := k.s.Share(ctx, bucket, []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.Attach(ctx, bucket, identity.Key{}); err != nil {
		t.Fatal(err)
	}
	_, _ = a.s.Attach(ctx, other, own)
	_, _ = a.s.Attach(ctx, "lemur-vault", identity.Key{})
	a.must(a.do("PUT", "/"+bucket+"/"+key, nil, map[string]string{"X-Amz-Meta-Word": word, "Content-Type": "text/" + word}, random(12<<10, 1)), 200)
	a.must(a.do("PUT", "/"+bucket+"/"+key+"-small", nil, nil, []byte(word)), 200)
	a.must(a.do("GET", "/"+bucket+"/"+key, nil, map[string]string{"Range": "bytes=5-9"}, nil), 206)
	a.must(a.do("HEAD", "/"+bucket+"/"+key, nil, nil, nil), 200)
	a.must(a.do("GET", "/"+bucket, url.Values{"list-type": {"2"}, "prefix": {folder + "/"}}, nil, nil), 200)
	a.must(a.do("PUT", "/"+bucket+"/"+key+"-copy", nil, map[string]string{"X-Amz-Copy-Source": "/" + bucket + "/" + key}, nil), 200)
	a.must(a.do("GET", "/"+bucket+"/"+key+"-nothing", nil, nil, nil), 404)
	a.must(a.do("PUT", "/"+bucket+"/"+key+"/below", nil, nil, []byte("v")), 409)
	a.must(a.do("DELETE", "/"+bucket, nil, nil, nil), 403)
	var init struct{ UploadId string }
	for _, give := range []bool{false, true} {
		rp := a.must(a.do("POST", "/"+bucket+"/"+key+"-parts", url.Values{"uploads": {""}}, nil, nil), 200)
		if err := xml.Unmarshal(rp.Body, &init); err != nil {
			t.Fatal(err)
		}
		q := url.Values{"uploadId": {init.UploadId}}
		rp = a.must(a.do("PUT", "/"+bucket+"/"+key+"-parts", url.Values{"uploadId": {init.UploadId}, "partNumber": {"1"}}, nil, random(9<<10, 2)), 200)
		a.must(a.do("GET", "/"+bucket, url.Values{"uploads": {""}}, nil, nil), 200)
		if give {
			a.must(a.do("DELETE", "/"+bucket+"/"+key+"-parts", q, nil, nil), 204)
			continue
		}
		done := fmt.Sprintf("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>%s</ETag></Part></CompleteMultipartUpload>", rp.Header.Get("ETag"))
		a.must(a.do("POST", "/"+bucket+"/"+key+"-parts", q, nil, []byte(done)), 200)
	}
	a.must(a.do("POST", "/"+bucket, url.Values{"delete": {""}}, nil, []byte("<Delete><Object><Key>"+key+"-small</Key></Object><Object><Key>"+key+"/</Key></Object></Delete>")), 200)
	// Questions that are refused, with names in them.
	hear(t, k.s, a.key, question{Op: askList, Bucket: other, Prefix: folder})
	hear(t, k.s, a.key, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opMake, Bucket: "lemur-vault"}}})
	hear(t, k.s, a.key, question{Op: askChange, Bucket: bucket, Recs: []record{{Op: opPut, Bucket: other, Key: key}}})
	hearRaw(t, k.s, a.key, []byte(bucket+"/"+key))
	// Away, the statuses, a fold, and everything taken back.
	n.set(own, true, false)
	a.must(a.do("PUT", "/"+bucket+"/"+key+"-away", nil, nil, []byte("v")), 503)
	n.set(own, false, false)
	k.s.Status(ctx)
	a.s.Status(ctx)
	k.fold()
	if _, err := k.s.Unshare(bucket, []identity.Key{a.key}); err != nil {
		t.Fatal(err)
	}
	a.must(a.do("GET", "/"+bucket+"/"+key, nil, nil, nil), 403)
	if err := a.s.Detach(bucket); err != nil {
		t.Fatal(err)
	}
	if _, err := k.s.Share(ctx, other, nil); err != nil {
		t.Fatal(err)
	}
	k.must(k.do("DELETE", "/"+other, nil, nil, nil), 204)
	k.end()
	a.end()

	log := out.String()
	for _, line := range []string{"question of another device of the member", "a bucket is shared with other devices of the member", "attached to a bucket another device of the member keeps",
		"a bucket was taken back from other devices of the member", "detached from a bucket another device of the member keeps", "a bucket that was shared was deleted",
		"op=PutObject", "op=CompleteMultipartUpload", "status=503", "status=403", "code=AccessDenied", "buckets folded"} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	for _, secret := range []string{bucket, other, folder, name, word, "zebra", "giraffe", "heron", "lemur", "okapi"} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names %q:\n%s", secret, log[from:to])
		}
	}
}

// The question and its answer are version 1 in these bytes: two devices
// of different versions read each other's, so a change of either is a
// new version.
func TestTheQuestionAndItsAnswerArePinned(t *testing.T) {
	q := question{V: askVersion, Op: askChange, Bucket: "shared", Key: "k", Prefix: "p", After: "a", Slash: true, Max: 7, Upload: "u", With: partsNamed, From: 3,
		Recs: []record{{Op: opPut, Bucket: "shared", Key: "dir/key", At: 5, Upload: "u", Part: 2, Flags: flagWrapped,
			Entry: &snapshot.Entry{Kind: snapshot.KindFile, Size: 2, Mtime: 9, Inline: []byte("ok"), Object: &meta{ETag: "e", Modified: 9, Type: "t"}}}}}
	h := heard{V: askVersion, Status: 404, Code: "NoSuchKey", Message: "m", In: "in", More: true,
		Entry:   &snapshot.Entry{Kind: snapshot.KindFile, Size: 2, Cap: "c", Object: &meta{ETag: "e", Modified: 9}},
		Items:   []heardItem{{Key: "a", Size: 1, ETag: "e", Modified: 2}, {Key: "d/", Folder: true}, {Key: "m/", Marker: true}},
		Upload:  &heardUpload{ID: "u", Key: "k", Created: 4, Meta: &meta{Type: "t"}, Parts: []heardPart{{N: 1, Size: 2, ETag: "e", At: 3, Caps: []string{"c"}}}},
		Uploads: []heardUpload{{ID: "u2", Key: "k2", Created: 6}}}
	const wantQ = "ac61616161616266736861726564616b616b616d07616e03616f6363686761706170617281a86162667368617265646165a7646b696e646466696c65646e616d65f66473697a65026475746638f4656d74696d650966696e6c696e65426f6b666f626a656374a3626174096465746167616564747970656174616602616b676469722f6b6579616e0261740561756175626f70637075746173f561756175617601617702"
	const wantH = "aa6163694e6f537563684b65796165a6636361706163646b696e646466696c65646e616d65f66473697a65026475746638f4666f626a656374a26261740964657461676165616983a461656165616b6161617301617402a26164f5616b62642fa26166f5616b626d2f6175a5616b616b616da36261740064657461676064747970656174617081a5616381616361656165616e01617302617403617404626964617561760162696e62696e62737419019462757381a3616b626b32617406626964627532636d7367616d646d6f7265f5"
	gotQ, gotH := hex.EncodeToString(mustMarshal(t, &q)), hex.EncodeToString(mustMarshal(t, &h))
	if os.Getenv("REDUNDANET_PRINT_PINNED") != "" {
		t.Logf("question:\n%s\nanswer:\n%s", gotQ, gotH)
	}
	if gotQ != wantQ {
		t.Errorf("the question encodes as\n%s\nand not\n%s", gotQ, wantQ)
	}
	if gotH != wantH {
		t.Errorf("the answer encodes as\n%s\nand not\n%s", gotH, wantH)
	}
	var q2 question
	var h2 heard
	if err := identity.Unmarshal(mustMarshal(t, &q), &q2); err != nil || hex.EncodeToString(mustMarshal(t, &q2)) != gotQ {
		t.Fatalf("the question does not come back: %+v %v", q2, err)
	}
	if err := identity.Unmarshal(mustMarshal(t, &h), &h2); err != nil || hex.EncodeToString(mustMarshal(t, &h2)) != gotH {
		t.Fatalf("the answer does not come back: %+v %v", h2, err)
	}
}
