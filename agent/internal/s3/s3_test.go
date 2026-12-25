package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
	"github.com/adefilippo83/redundanet/agent/internal/tail"
)

func ids() (m, d identity.Key) { m[0], d[0] = 1, 2; return }

// rig is a gateway on the engine fake with a client that signs.
type rig struct {
	t      *testing.T
	e      *engine.Fake
	g      *Gateway
	h      *head.Head
	srv    *httptest.Server
	cancel context.CancelFunc
	done   chan struct{}
	dir    string
	now    func() time.Time
}

// clock is a clock a test moves.
type clock struct {
	mu  sync.Mutex
	off time.Duration
	// still is a clock that shows noon and what the test added, and does
	// not go by itself: for a test that counts by the minute.
	still bool
}

// began is when the tests began, and noon the time their clocks show for
// it: a test that counts a bucket's snapshots by the hour does not run
// across the turn of one.
var (
	began = time.Now()
	noon  = time.Date(began.Year(), began.Month(), began.Day(), 12, 0, 0, 0, time.UTC)
)

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.still {
		return noon.Add(c.off)
	}
	return noon.Add(time.Since(began)).Add(c.off)
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.off += d
	c.mu.Unlock()
}

// start runs a gateway that folds only when a test says so, or when its
// tail fills.
func start(t *testing.T, e *engine.Fake, dir string, change func(*Config)) *rig {
	t.Helper()
	m, d := ids()
	if e == nil {
		e = engine.NewFake(m, d, 2, 4)
	}
	if dir == "" {
		dir = t.TempDir()
	}
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		lg = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	cfg := Config{Engine: e, Member: m, Device: d, Access: "RNTEST", Secret: "secret", DataDir: dir, ChunkSize: 1 << 20, Quiet: time.Hour, MaxAge: 100 * time.Hour, Log: lg}
	// With REDUNDANET_TEST_PAGES set, every gateway of these tests stores
	// its folders in pages a few names long, so that the whole package is
	// a test of what reads and writes them:
	//
	//	REDUNDANET_TEST_PAGES=1 go test ./internal/s3/
	//
	// A test that is about a folder as one listing says so itself.
	if os.Getenv("REDUNDANET_TEST_PAGES") != "" {
		cfg.Pages = true
		t.Cleanup(snapshot.SetPageSize(2, 8))
	}
	if change != nil {
		change(&cfg)
	}
	if cfg.Now == nil {
		cfg.Now = (&clock{}).now
	}
	if cfg.Head == nil {
		cfg.Head = head.New(head.Config{Engine: cfg.Engine, Member: m, Device: d, Log: lg, Now: cfg.Now})
	}
	g, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &rig{t: t, e: e, g: g, h: cfg.Head, srv: httptest.NewServer(g), cancel: cancel, done: make(chan struct{}), dir: dir, now: cfg.Now}
	go func() { g.Run(ctx); close(r.done) }()
	t.Cleanup(r.stop)
	return r
}

// stop ends a gateway as the agent's stop does: nothing is folded, and
// the root is let go of. A fold at work is waited for, so that the next
// gateway of a test is the only writer.
func (r *rig) stop() {
	r.cancel()
	<-r.done
	r.g.mu.Lock()
	folding, wait := r.g.folding, r.g.done
	r.g.mu.Unlock()
	if folding {
		<-wait
	}
	r.srv.Close()
	r.g.Close()
}

// point is a copy, a set-back or a taking over, and the status S3 would
// answer it with.
func (r *rig) point(name string, from PointFrom) int {
	r.t.Helper()
	if e := r.g.Point(context.Background(), name, from); e != nil {
		return e.Status
	}
	return 200
}

// index is the device's index as the servers hold it.
func (r *rig) index() *snapshot.Index {
	r.t.Helper()
	m, d := ids()
	l, err := restore.List(context.Background(), r.e, m)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, dv := range l.Devices {
		if dv.Device == d && dv.Index != nil {
			return dv.Index
		}
	}
	return &snapshot.Index{}
}

// sets counts the index's snapshots by set.
func (r *rig) sets() map[string]int {
	r.t.Helper()
	out := map[string]int{}
	for _, s := range r.index().Snapshots {
		out[s.Set]++
	}
	return out
}

// note is the note of the device's root as the servers hold it.
func (r *rig) note() string {
	r.t.Helper()
	m, d := ids()
	roots, err := r.e.GetRoots(context.Background(), m)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, v := range roots.Views {
		if v.Device == d && v.Root != nil {
			return v.Root.Note
		}
	}
	return ""
}

// waiting is how many changes the root's note carries.
func (r *rig) waiting() int {
	r.t.Helper()
	recs, err := tail.Decode(r.note())
	if err != nil {
		r.t.Fatal(err)
	}
	return len(recs)
}

func (r *rig) fold() {
	r.t.Helper()
	if err := r.g.Fold(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

// capsAt is the capabilities of the object a key names.
func (r *rig) capsAt(bucket, key string) []object.ReadCap {
	r.t.Helper()
	n, err := r.g.find(context.Background(), r.g.bucket(bucket), strings.Split(key, "/"))
	if err != nil || n == nil {
		r.t.Fatalf("%s/%s: %v", bucket, key, err)
	}
	var out []object.ReadCap
	for _, c := range capsOf(&n.e) {
		rc, err := object.ParseReadCap(c)
		if err != nil {
			r.t.Fatal(err)
		}
		out = append(out, rc)
	}
	return out
}

// gated is the fake with a door on its uploads: once armed, the next
// upload waits at the door until it is opened.
type gated struct {
	*engine.Fake
	mu      sync.Mutex
	shut    chan struct{}
	arrived chan struct{}
}

func (e *gated) Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error) {
	e.mu.Lock()
	shut, arrived := e.shut, e.arrived
	e.shut = nil
	e.mu.Unlock()
	if shut != nil {
		close(arrived)
		<-shut
	}
	return e.Fake.Put(ctx, r, size)
}

func (e *gated) arm() (arrived <-chan struct{}, open func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.shut, e.arrived = make(chan struct{}), make(chan struct{})
	shut := e.shut
	return e.arrived, func() { close(shut) }
}

type reply struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r *rig) do(method, path string, q url.Values, hdr map[string]string, body []byte) reply {
	r.t.Helper()
	return request(r.t, r.srv.URL, Keys{Access: "RNTEST", Secret: "secret"}, r.now(), method, path, q, hdr, body)
}

// request is a request signed with a key pair, as an S3 client sends it.
func request(t *testing.T, base string, keys Keys, at time.Time, method, path string, q url.Values, hdr map[string]string, body []byte) reply {
	t.Helper()
	u := base + (&url.URL{Path: path}).EscapedPath()
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequest(method, u, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	now := at.UTC()
	req.Header.Set("X-Amz-Date", now.Format(amzTime))
	if hdr["X-Amz-Content-Sha256"] == "" {
		req.Header.Set("X-Amz-Content-Sha256", hexSHA256(body))
	}
	signedHeaders := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	for k, v := range hdr {
		req.Header.Set(k, v)
		if l := strings.ToLower(k); strings.HasPrefix(l, "x-amz-") && l != "x-amz-content-sha256" {
			signedHeaders = append(signedHeaders, l)
		}
	}
	sort.Strings(signedHeaders)
	sg, ok := signature(req, keys.Secret, now.Format("20060102"), "us-east-1", "s3", now.Format(amzTime), signedHeaders)
	if !ok {
		t.Fatal("request not signed")
	}
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s", algorithm, keys.Access, sg.scope, strings.Join(signedHeaders, ";"), sg.seed))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header, b}
}

func (r *rig) must(rp reply, status int) reply {
	r.t.Helper()
	if rp.Status != status {
		r.t.Fatalf("status %d, want %d: %s", rp.Status, status, rp.Body)
	}
	return rp
}

func (r *rig) put(bucket, key string, body []byte) reply {
	r.t.Helper()
	return r.must(r.do("PUT", "/"+bucket+"/"+key, nil, nil, body), 200)
}

func (r *rig) get(bucket, key string) []byte {
	r.t.Helper()
	return r.must(r.do("GET", "/"+bucket+"/"+key, nil, nil, nil), 200).Body
}

type listing struct {
	IsTruncated           bool
	NextContinuationToken string
	NextMarker            string
	KeyCount              int
	Contents              []struct {
		Key  string
		Size int64
		ETag string
	}
	CommonPrefixes []struct{ Prefix string }
}

func (r *rig) list(bucket string, q url.Values) listing {
	r.t.Helper()
	var l listing
	if err := xml.Unmarshal(r.must(r.do("GET", "/"+bucket, q, nil, nil), 200).Body, &l); err != nil {
		r.t.Fatal(err)
	}
	return l
}

// keys lists a whole bucket in pages of max.
func (r *rig) keys(bucket, prefix string, max int) []string {
	r.t.Helper()
	var out []string
	q := url.Values{"list-type": {"2"}, "max-keys": {fmt.Sprint(max)}}
	if prefix != "" {
		q.Set("prefix", prefix)
	}
	for {
		l := r.list(bucket, q)
		for _, c := range l.Contents {
			out = append(out, c.Key)
		}
		if !l.IsTruncated {
			return out
		}
		q.Set("continuation-token", l.NextContinuationToken)
	}
}

func random(n int, seed uint64) []byte {
	b := make([]byte, n)
	rnd := rand.New(rand.NewPCG(seed, 7))
	for i := range b {
		b[i] = byte(rnd.Uint32())
	}
	return b
}

// The examples of the S3 documentation ("Signature Calculations for the
// Authorization Header"), which fix the signature of a request and of
// each chunk of a streamed body.
func TestSignatureKnownAnswers(t *testing.T) {
	const secret = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	req, _ := http.NewRequest("GET", "http://examplebucket.s3.amazonaws.com/test.txt", nil)
	req.Header.Set("Range", "bytes=0-9")
	req.Header.Set("X-Amz-Content-Sha256", emptySHA256)
	req.Header.Set("X-Amz-Date", "20130524T000000Z")
	sg, ok := signature(req, secret, "20130524", "us-east-1", "s3", "20130524T000000Z", []string{"host", "range", "x-amz-content-sha256", "x-amz-date"})
	if !ok || sg.seed != "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41" {
		t.Fatalf("GET: signature %s", sg.seed)
	}
	req, _ = http.NewRequest("GET", "http://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil)
	req.Header.Set("X-Amz-Content-Sha256", emptySHA256)
	req.Header.Set("X-Amz-Date", "20130524T000000Z")
	sg, _ = signature(req, secret, "20130524", "us-east-1", "s3", "20130524T000000Z", []string{"host", "x-amz-content-sha256", "x-amz-date"})
	if sg.seed != "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7" {
		t.Fatalf("list: signature %s", sg.seed)
	}

	// The streamed upload: 66,560 bytes of "a" in chunks of 64 KiB.
	req, _ = http.NewRequest("PUT", "http://s3.amazonaws.com/examplebucket/chunkObject.txt", nil)
	req.Header.Set("X-Amz-Date", "20130524T000000Z")
	req.Header.Set("X-Amz-Storage-Class", "REDUCED_REDUNDANCY")
	req.Header.Set("X-Amz-Content-Sha256", streamSigned)
	req.Header.Set("Content-Encoding", "aws-chunked")
	req.Header.Set("X-Amz-Decoded-Content-Length", "66560")
	req.Header.Set("Content-Length", "66824")
	sg, _ = signature(req, secret, "20130524", "us-east-1", "s3", "20130524T000000Z",
		[]string{"content-encoding", "content-length", "host", "x-amz-content-sha256", "x-amz-date", "x-amz-decoded-content-length", "x-amz-storage-class"})
	if sg.seed != "4f232c4386841ef735655705268965c44a0e4690baa4adea153f7db9fa80a0a9" {
		t.Fatalf("streamed PUT: seed signature %s", sg.seed)
	}
	var wire bytes.Buffer
	chunk := func(n int, sig string) {
		fmt.Fprintf(&wire, "%x;chunk-signature=%s\r\n%s\r\n", n, sig, strings.Repeat("a", n))
	}
	chunk(65536, "ad80c730a21e5b8d04586a2213dd63b9a0e99e0e2307b0ade35a65485a288648")
	chunk(1024, "0055627c9e194cb4542bae2aa5492e3c1575bbb81b612b7d234b86a503ef5497")
	chunk(0, "b6c6ea8a5354eaf15b3cb7646744f4275b71ea724fed81ceb9323e279d449df9")
	req.Body = io.NopCloser(&wire)
	u, e := newUpload(req, sg)
	if e != nil {
		t.Fatal(e)
	}
	got, err := io.ReadAll(u.r)
	if err != nil || len(got) != 66560 {
		t.Fatalf("streamed PUT: %d bytes, %v", len(got), err)
	}
	if e := u.finish(); e != nil {
		t.Fatal(e)
	}
	// A chunk with one byte changed is refused.
	wire.Reset()
	fmt.Fprintf(&wire, "%x;chunk-signature=%s\r\n%s\r\n", 65536, "ad80c730a21e5b8d04586a2213dd63b9a0e99e0e2307b0ade35a65485a288648", "b"+strings.Repeat("a", 65535))
	req.Body = io.NopCloser(&wire)
	u, _ = newUpload(req, sg)
	if _, err := io.ReadAll(u.r); err == nil {
		t.Fatal("a changed chunk was taken")
	}
}

func TestRequestsAreSigned(t *testing.T) {
	r := start(t, nil, "", nil)
	resp, err := http.Get(r.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("an unsigned request: %d", resp.StatusCode)
	}
	r.g.SetKeys(Keys{Access: "RNTEST", Secret: "another"})
	if rp := r.do("GET", "/", nil, nil, nil); rp.Status != 403 || !bytes.Contains(rp.Body, []byte("SignatureDoesNotMatch")) {
		t.Fatalf("a request signed with another secret: %d %s", rp.Status, rp.Body)
	}
}

func TestObjects(t *testing.T) {
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/photos", nil, nil, nil), 200)
	r.must(r.do("PUT", "/photos", nil, nil, nil), 409)
	r.must(r.do("PUT", "/No", nil, nil, nil), 400)
	r.must(r.do("HEAD", "/photos", nil, nil, nil), 200)
	r.must(r.do("HEAD", "/other", nil, nil, nil), 404)

	small, medium, large := []byte("hello"), random(300<<10, 1), random(3<<20+12345, 2)
	rp := r.put("photos", "a/small.txt", small)
	if want := `"` + hex.EncodeToString(md5sum(small)) + `"`; rp.Header.Get("ETag") != want {
		t.Fatalf("ETag %s, want %s", rp.Header.Get("ETag"), want)
	}
	r.put("photos", "a/b/medium.bin", medium)
	r.must(r.do("PUT", "/photos/large.bin", nil, map[string]string{"Content-Type": "application/x-test", "X-Amz-Meta-Mtime": "1700000000.5", "Cache-Control": "no-cache"}, large), 200)
	for key, want := range map[string][]byte{"a/small.txt": small, "a/b/medium.bin": medium, "large.bin": large} {
		if got := r.get("photos", key); !bytes.Equal(got, want) {
			t.Fatalf("%s: %d bytes back, want %d", key, len(got), len(want))
		}
	}
	// Ranges, within a chunk and across chunks.
	for _, rg := range [][2]int{{0, 0}, {5, 99}, {1<<20 - 3, 1<<20 + 3}, {2<<20 + 7, len(large) - 1}, {100, 3<<20 + 100}} {
		rp := r.must(r.do("GET", "/photos/large.bin", nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-%d", rg[0], rg[1])}, nil), 206)
		if !bytes.Equal(rp.Body, large[rg[0]:rg[1]+1]) {
			t.Fatalf("range %v: %d bytes", rg, len(rp.Body))
		}
	}
	rp = r.must(r.do("GET", "/photos/large.bin", nil, map[string]string{"Range": "bytes=-10"}, nil), 206)
	if !bytes.Equal(rp.Body, large[len(large)-10:]) {
		t.Fatal("suffix range")
	}
	r.must(r.do("GET", "/photos/large.bin", nil, map[string]string{"Range": fmt.Sprintf("bytes=%d-", len(large))}, nil), 416)
	rp = r.must(r.do("HEAD", "/photos/large.bin", nil, nil, nil), 200)
	if rp.Header.Get("Content-Length") != fmt.Sprint(len(large)) || rp.Header.Get("Content-Type") != "application/x-test" || rp.Header.Get("X-Amz-Meta-Mtime") != "1700000000.5" || rp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("head: %v", rp.Header)
	}
	r.must(r.do("GET", "/photos/large.bin", nil, map[string]string{"If-None-Match": rp.Header.Get("ETag")}, nil), 304)
	r.must(r.do("GET", "/photos/missing", nil, nil, nil), 404)
	r.must(r.do("GET", "/photos/a", nil, nil, nil), 404)

	// Listings.
	l := r.list("photos", url.Values{"list-type": {"2"}, "delimiter": {"/"}})
	if len(l.Contents) != 1 || l.Contents[0].Key != "large.bin" || len(l.CommonPrefixes) != 1 || l.CommonPrefixes[0].Prefix != "a/" {
		t.Fatalf("top listing: %+v", l)
	}
	l = r.list("photos", url.Values{"list-type": {"2"}, "delimiter": {"/"}, "prefix": {"a/"}})
	if len(l.Contents) != 1 || l.Contents[0].Key != "a/small.txt" || len(l.CommonPrefixes) != 1 || l.CommonPrefixes[0].Prefix != "a/b/" {
		t.Fatalf("listing of a/: %+v", l)
	}
	if got := r.keys("photos", "", 2); fmt.Sprint(got) != "[a/b/medium.bin a/small.txt large.bin]" {
		t.Fatalf("keys: %v", got)
	}

	// A copy shares the bytes; with REPLACE it takes the new metadata.
	puts := r.e.Puts
	r.must(r.do("PUT", "/photos/copy.bin", nil, map[string]string{"X-Amz-Copy-Source": "/photos/large.bin", "X-Amz-Metadata-Directive": "REPLACE", "X-Amz-Meta-Mtime": "1600000000"}, nil), 200)
	if r.e.Puts != puts {
		t.Fatalf("a copy stored %d objects", r.e.Puts-puts)
	}
	if !bytes.Equal(r.get("photos", "copy.bin"), large) {
		t.Fatal("copy differs")
	}
	if rp := r.do("HEAD", "/photos/copy.bin", nil, nil, nil); rp.Header.Get("X-Amz-Meta-Mtime") != "1600000000" || rp.Header.Get("Content-Type") == "application/x-test" {
		t.Fatalf("copy's metadata: %v", rp.Header)
	}

	// A name is an object or a folder.
	r.must(r.do("PUT", "/photos/a/small.txt/below", nil, nil, small), 409)
	r.must(r.do("PUT", "/photos/a", nil, nil, small), 409)
	r.must(r.do("PUT", "/photos/a//x", nil, nil, small), 400)

	// Deleting, and the folders it leaves empty.
	r.must(r.do("DELETE", "/photos/a/b/medium.bin", nil, nil, nil), 204)
	r.must(r.do("DELETE", "/photos/a/b/medium.bin", nil, nil, nil), 204)
	r.must(r.do("GET", "/photos/a/b/medium.bin", nil, nil, nil), 404)
	if got := r.keys("photos", "", 100); fmt.Sprint(got) != "[a/small.txt copy.bin large.bin]" {
		t.Fatalf("keys after delete: %v", got)
	}
	r.must(r.do("DELETE", "/photos", nil, nil, nil), 409)
	del := `<Delete><Object><Key>a/small.txt</Key></Object><Object><Key>copy.bin</Key></Object><Object><Key>large.bin</Key></Object><Object><Key>never</Key></Object></Delete>`
	rp = r.must(r.do("POST", "/photos", url.Values{"delete": {""}}, map[string]string{"Content-MD5": base64.StdEncoding.EncodeToString(md5sum([]byte(del)))}, []byte(del)), 200)
	if strings.Count(string(rp.Body), "<Deleted>") != 4 {
		t.Fatalf("delete result: %s", rp.Body)
	}
	if got := r.keys("photos", "", 100); len(got) != 0 {
		t.Fatalf("keys after deleting all: %v", got)
	}
	r.must(r.do("DELETE", "/photos", nil, nil, nil), 204)
	r.must(r.do("HEAD", "/photos", nil, nil, nil), 404)
}

func md5sum(b []byte) []byte { s := md5.Sum(b); return s[:] }

// Keys come back in the order S3 gives them, the bytes of the whole key,
// whatever the page size, although they are kept as folders.
func TestListingOrder(t *testing.T) {
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	keys := []string{"a", "a.b", "a0", "ab/c", "ab/d/e", "ab-", "b/", "c/x y", "c/x+y", "data/00/1", "data/00/2", "data/0a/1", "data-x", "z", "é/ü", "A"}
	want := map[string]bool{}
	for _, k := range keys {
		r.put("bkt", k, nil)
		want[k] = true
	}
	sorted := append([]string(nil), keys...)
	sort.Strings(sorted)
	for _, page := range []int{1, 2, 3, 1000} {
		if got := r.keys("bkt", "", page); fmt.Sprint(got) != fmt.Sprint(sorted) {
			t.Fatalf("pages of %d:\n got %q\nwant %q", page, got, sorted)
		}
	}
	for _, prefix := range []string{"a", "ab", "ab/", "ab/d", "data/0", "c/x", "zz"} {
		var w []string
		for _, k := range sorted {
			if strings.HasPrefix(k, prefix) {
				w = append(w, k)
			}
		}
		if got := r.keys("bkt", prefix, 2); fmt.Sprint(got) != fmt.Sprint(w) {
			t.Fatalf("prefix %q:\n got %q\nwant %q", prefix, got, w)
		}
	}
	// With the delimiter, in pages of one: every key or prefix once.
	var got []string
	q := url.Values{"list-type": {"2"}, "delimiter": {"/"}, "max-keys": {"1"}, "encoding-type": {"url"}}
	for {
		l := r.list("bkt", q)
		for _, c := range l.Contents {
			got = append(got, c.Key)
		}
		for _, c := range l.CommonPrefixes {
			got = append(got, c.Prefix)
		}
		if !l.IsTruncated {
			break
		}
		q.Set("continuation-token", l.NextContinuationToken)
	}
	if fmt.Sprint(got) != "[A a a.b a0 ab-  ab/ b/ c/ data-x data/ z %C3%A9/]" && fmt.Sprint(got) != "[A a a.b a0 ab- ab/ b/ c/ data-x data/ z %C3%A9/]" {
		t.Fatalf("delimited: %q", got)
	}
}

// The bodies S3 clients send: in signed chunks with a checksum after the
// last, in chunks that are not signed, and whole with a checksum.
func TestStreamedBodies(t *testing.T) {
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	data := random(200<<10, 9)
	crc := crc32.NewIEEE()
	crc.Write(data)
	sum := base64.StdEncoding.EncodeToString(crc.Sum(nil))

	var wire bytes.Buffer
	for off := 0; off < len(data); off += 64 << 10 {
		part := data[off:min(off+64<<10, len(data))]
		fmt.Fprintf(&wire, "%x\r\n", len(part))
		wire.Write(part)
		wire.WriteString("\r\n")
	}
	fmt.Fprintf(&wire, "0\r\nx-amz-checksum-crc32:%s\r\n\r\n", sum)
	hdr := map[string]string{"X-Amz-Content-Sha256": streamPlainTrailer, "Content-Encoding": "aws-chunked", "X-Amz-Decoded-Content-Length": fmt.Sprint(len(data)), "X-Amz-Trailer": "x-amz-checksum-crc32"}
	rp := r.must(r.do("PUT", "/bkt/unsigned-chunks", nil, hdr, wire.Bytes()), 200)
	if rp.Header.Get("X-Amz-Checksum-Crc32") != sum {
		t.Fatalf("checksum echoed: %v", rp.Header)
	}
	if !bytes.Equal(r.get("bkt", "unsigned-chunks"), data) {
		t.Fatal("unsigned chunks: body differs")
	}
	if rp := r.do("HEAD", "/bkt/unsigned-chunks", nil, nil, nil); rp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("aws-chunked kept as the object's encoding: %v", rp.Header)
	}
	// A wrong checksum in the trailer is refused, and no key is made.
	bad := bytes.Replace(wire.Bytes(), []byte(sum), []byte("AAAAAA=="), 1)
	r.must(r.do("PUT", "/bkt/bad", nil, hdr, bad), 400)
	r.must(r.do("HEAD", "/bkt/bad", nil, nil, nil), 404)
	// Whole, with a checksum in a header and the body's hash not given.
	r.must(r.do("PUT", "/bkt/whole", nil, map[string]string{"X-Amz-Content-Sha256": unsignedPayload, "X-Amz-Checksum-Crc32": sum}, data), 200)
	r.must(r.do("PUT", "/bkt/whole2", nil, map[string]string{"X-Amz-Content-Sha256": unsignedPayload, "X-Amz-Checksum-Crc32": "AAAAAA=="}, data), 400)
	// A body that is not the one signed for.
	other := sha256.Sum256([]byte("other"))
	r.must(r.do("PUT", "/bkt/wrong", nil, map[string]string{"X-Amz-Content-Sha256": hex.EncodeToString(other[:])}, data), 400)
	r.must(r.do("PUT", "/bkt/md5", nil, map[string]string{"Content-MD5": base64.StdEncoding.EncodeToString(md5sum([]byte("x")))}, data), 400)
}

// Every state of before a removal is kept for the day after the removal:
// it is a time and no count. One who empties a bucket and goes on storing
// and deleting in it has an entry made each time, and no number of those
// pushes out the entry of before it began. After that day the first of
// each day stays, which is the one made before, and not the last.
func TestEveryStateBeforeARemovalForADay(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 30, 0, 0, time.UTC)
	set := beforeSetOf("abc")
	var snaps []snapshot.Snapshot
	add := func(ago time.Duration) {
		s := now.Add(-ago)
		snaps = append(snaps, snapshot.Snapshot{ID: s.Format(time.RFC3339Nano), Started: s, Set: set, Folders: []string{"abc"}})
	}
	// Three days ago and two days ago, a hundred a day.
	for d := 3; d >= 2; d-- {
		for i := 0; i < 100; i++ {
			add(time.Duration(d)*24*time.Hour - time.Duration(i)*time.Minute)
		}
	}
	// The entry of before the bucket was emptied, a day ago, and then
	// five thousand more, one every seventeen seconds until now.
	before := 24*time.Hour + 30*time.Minute
	add(before)
	const flood = 5000
	for i := 1; i <= flood; i++ {
		add(before - time.Duration(i)*17*time.Second)
	}
	days := func(string) int { return 7 }
	kept := pruneBuckets(snaps, days, nil, now)
	var old, last []snapshot.Snapshot
	for _, s := range kept {
		if now.Sub(s.Started) > beforeAll {
			old = append(old, s)
		} else {
			last = append(last, s)
		}
	}
	if len(last) != 1+flood || now.Sub(last[0].Started) != before {
		t.Fatalf("%d of the %d entries of the last day are kept, the oldest of %s ago", len(last), 1+flood, now.Sub(last[0].Started))
	}
	// Of the days before, the first of each.
	if len(old) != 2 || now.Sub(old[0].Started) != 3*24*time.Hour || now.Sub(old[1].Started) != 2*24*time.Hour {
		t.Fatalf("%d entries of the days before are kept, want the first of each", len(old))
	}
	// A minute after the day is over the entry of before is one of its
	// day, and the first of that day stays: it is that entry when nothing
	// was taken away earlier that day, as here.
	later := now.Add(31 * time.Minute)
	first := 0
	for _, s := range pruneBuckets(snaps, days, nil, later) {
		if later.Sub(s.Started) > beforeAll && s.Started.Equal(now.Add(-before)) {
			first++
		}
	}
	if first != 1 {
		t.Fatal("the entry of before the bucket was emptied, the first of its day, is gone a day and an hour later")
	}
}

func TestHistory(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 30, 0, 0, time.UTC)
	at := func(d time.Duration, set string, folders ...string) snapshot.Snapshot {
		s := now.Add(-d)
		return snapshot.Snapshot{ID: s.Format(time.RFC3339) + set, Started: s, Set: set, Folders: folders}
	}
	h, day := time.Hour, 24*time.Hour
	snaps := []snapshot.Snapshot{
		at(40*day, "home", "/home"),
		at(9*day, "s3:abc", "abc"), at(6*day+2*h, "s3:abc", "abc"), at(6*day, "s3:abc", "abc"), at(26*h, "s3:abc", "abc"),
		at(5*h+10*time.Minute, "s3:abc", "abc"), at(5*h, "s3:abc", "abc"), at(20*time.Minute, "s3:abc", "abc"), at(5*time.Minute, "s3:abc", "abc"),
		at(10*day, "s3:gone", "gone"), at(8*day, "s3:gone"),
		at(3*day, "s3:late", "late"), at(2*day, "s3:late"),
		// What a set-back replaced: for the bucket's days, whatever hour
		// it is of, and beside one another.
		at(8*day, "s3:.kept.abc", "abc"), at(6*day+h, "s3:.kept.abc", "abc"), at(5*h+5*time.Minute, "s3:.kept.abc", "abc"), at(5*h+4*time.Minute, "s3:.kept.abc", "abc"),
		// A bucket with days of its own.
		at(20*day, "s3:long", "long"), at(12*day, "s3:long", "long"), at(40*day, "s3:.kept.long", "long"), at(25*day, "s3:.kept.long", "long"), at(time.Minute, "s3:long", "long"),
		// A set under the prefix that is no bucket of this version's.
		at(300*day, "s3:.later", "x"), at(299*day, "s3:.later", "x"),
		// What a bucket held before a removal: every one for a day and
		// the hour before it, then the first of each day for the bucket's
		// days. The first, where a state is the last.
		at(10*day, "s3:.before.abc", "abc"), at(6*day+3*h, "s3:.before.abc", "abc"), at(6*day+2*h+30*time.Minute, "s3:.before.abc", "abc"),
		at(30*h, "s3:.before.abc", "abc"), at(29*h, "s3:.before.abc", "abc"),
		at(25*h+time.Minute, "s3:.before.abc", "abc"), at(25*h, "s3:.before.abc", "abc"), at(25*h-time.Minute, "s3:.before.abc", "abc"),
		at(23*h, "s3:.before.abc", "abc"), at(22*h+50*time.Minute, "s3:.before.abc", "abc"), at(22*h, "s3:.before.abc", "abc"),
		at(122*time.Minute, "s3:.before.abc", "abc"), at(121*time.Minute, "s3:.before.abc", "abc"),
		at(119*time.Minute, "s3:.before.abc", "abc"), at(59*time.Minute, "s3:.before.abc", "abc"), at(58*time.Minute, "s3:.before.abc", "abc"), at(10*time.Minute, "s3:.before.abc", "abc"), at(time.Minute, "s3:.before.abc", "abc"),
		at(40*day, "s3:.before.long", "long"), at(20*day, "s3:.before.long", "long"),
	}
	days := func(bucket string) int {
		if bucket == "long" {
			return 30
		}
		return 7
	}
	var got []string
	for _, s := range pruneBuckets(snaps, days, nil, now) {
		got = append(got, fmt.Sprintf("%s@%s", s.Set, now.Sub(s.Started)))
	}
	want := "[home@960h0m0s s3:abc@144h0m0s s3:abc@26h0m0s s3:abc@5h0m0s s3:abc@5m0s s3:late@72h0m0s s3:late@48h0m0s" +
		" s3:.kept.abc@145h0m0s s3:.kept.abc@5h5m0s s3:.kept.abc@5h4m0s" +
		" s3:long@480h0m0s s3:long@288h0m0s s3:.kept.long@600h0m0s s3:long@1m0s" +
		" s3:.later@7200h0m0s s3:.later@7176h0m0s" +
		" s3:.before.abc@147h0m0s s3:.before.abc@30h0m0s s3:.before.abc@25h0m0s s3:.before.abc@24h59m0s" +
		" s3:.before.abc@23h0m0s s3:.before.abc@22h50m0s s3:.before.abc@22h0m0s s3:.before.abc@2h2m0s s3:.before.abc@2h1m0s" +
		" s3:.before.abc@1h59m0s s3:.before.abc@59m0s s3:.before.abc@58m0s s3:.before.abc@10m0s s3:.before.abc@1m0s s3:.before.long@480h0m0s]"
	if fmt.Sprint(got) != want {
		t.Fatalf("kept:\n got %v\nwant %v", got, want)
	}
}
