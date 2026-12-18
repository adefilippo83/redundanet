package s3

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
)

// written is a log a test reads.
type written struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *written) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *written) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// The agent's log names no bucket and no key, at any level: its last
// lines go into the diagnostics bundle. What could not be read back is
// named in the test's own list, which stays on the device as the path of
// a file does.
func TestTheLogNamesNoBucketAndNoKey(t *testing.T) {
	ctx := context.Background()
	const bucket, other, folder, name, word = "zebra-vault", "okapi-vault", "giraffe-folder", "heron-object", "pelican-value"
	out := &written{}
	lg := slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	m, d := ids()
	ue := &unstorable{Fake: engine.NewFake(m, d, 2, 4)}
	r := start(t, ue.Fake, "", func(c *Config) { c.Engine, c.Log, c.ChunkSize = ue, lg, 1<<10 })
	key := folder + "/" + name
	r.must(r.do("PUT", "/"+bucket, nil, nil, nil), 200)
	r.must(r.do("PUT", "/"+bucket+"/"+key, nil, map[string]string{"X-Amz-Meta-Word": word, "Content-Type": "text/" + word}, random(70<<10, 1)), 200)
	r.must(r.do("PUT", "/"+bucket+"/"+key+"-small", nil, nil, []byte(word)), 200)
	r.must(r.do("GET", "/"+bucket+"/"+key, nil, map[string]string{"Range": "bytes=5-9"}, nil), 206)
	r.must(r.do("HEAD", "/"+bucket+"/"+key, nil, nil, nil), 200)
	r.must(r.do("GET", "/"+bucket, url.Values{"list-type": {"2"}, "prefix": {folder + "/"}}, nil, nil), 200)
	r.must(r.do("PUT", "/"+bucket+"/"+key+"-copy", nil, map[string]string{"X-Amz-Copy-Source": "/" + bucket + "/" + key}, nil), 200)
	// What is refused, and what is not there.
	r.must(r.do("GET", "/"+bucket+"/"+key+"-nothing", nil, nil, nil), 404)
	r.must(r.do("GET", "/"+other+"/"+key, nil, nil, nil), 404)
	r.must(r.do("PUT", "/"+bucket+"/"+key+"/below", nil, nil, []byte("v")), 409)
	r.must(r.do("PUT", "/"+bucket+"/"+key+"-long", nil, map[string]string{"X-Amz-Meta-Word": strings.Repeat(word, 300)}, []byte("v")), 400)
	r.must(r.do("PUT", "/"+bucket+"/"+key, url.Values{"acl": {""}}, nil, nil), 501)
	r.must(request(t, r.srv.URL, Keys{Access: "RNTEST", Secret: word}, r.now(), "GET", "/"+bucket+"/"+key, nil, nil, nil), 403)
	// An upload in parts, completed, and one given up.
	var init struct{ UploadId string }
	for _, give := range []bool{false, true} {
		rp := r.must(r.do("POST", "/"+bucket+"/"+key+"-parts", url.Values{"uploads": {""}}, nil, nil), 200)
		if err := xml.Unmarshal(rp.Body, &init); err != nil {
			t.Fatal(err)
		}
		q := url.Values{"uploadId": {init.UploadId}}
		rp = r.must(r.do("PUT", "/"+bucket+"/"+key+"-parts", url.Values{"uploadId": {init.UploadId}, "partNumber": {"1"}}, nil, random(9<<10, 2)), 200)
		if give {
			r.must(r.do("DELETE", "/"+bucket+"/"+key+"-parts", q, nil, nil), 204)
			continue
		}
		done := fmt.Sprintf("<CompleteMultipartUpload><Part><PartNumber>1</PartNumber><ETag>%s</ETag></Part></CompleteMultipartUpload>", rp.Header.Get("ETag"))
		r.must(r.do("POST", "/"+bucket+"/"+key+"-parts", q, nil, []byte(done)), 200)
	}
	// A fold that fails, and one that is made.
	ue.set(true)
	if err := r.g.Fold(ctx); err == nil {
		t.Fatal("a fold was made with no listing stored")
	}
	if rp := r.do("PUT", "/"+bucket+"/"+key+"-unstored", nil, nil, random(4<<10, 3)); rp.Status != 503 {
		t.Fatalf("an object was stored with no server to take it: %d", rp.Status)
	}
	ue.set(false)
	r.fold()
	// A copy of the bucket, a set-back, and a delete of each kind.
	if st := r.point(other, PointFrom{Bucket: bucket}); st != 200 {
		t.Fatalf("a copy: %d", st)
	}
	x := r.index()
	if st := r.point(bucket, PointFrom{Bucket: bucket, At: x.LatestOf("s3:" + bucket).ID, Replace: true}); st != 200 {
		t.Fatalf("a set-back: %d", st)
	}
	if st := r.point(other, PointFrom{Bucket: bucket}); st != 409 {
		t.Fatalf("a copy over a bucket: %d", st)
	}
	r.must(r.do("DELETE", "/"+bucket+"/"+key+"-copy", nil, nil, nil), 204)
	r.must(r.do("POST", "/"+bucket, url.Values{"delete": {""}}, nil, []byte("<Delete><Object><Key>"+key+"-small</Key></Object></Delete>")), 200)
	r.must(r.do("DELETE", "/"+other, nil, nil, nil), 409)
	r.fold()
	// The restore test's pass, with an object that does not come back:
	// its list names it, and the log does not.
	for _, rc := range r.capsAt(bucket, key) {
		r.e.Purge(rc)
	}
	rep, err := r.g.ReadBack(ctx, time.Minute, 100)
	if err != nil || len(rep.Failed) == 0 || !strings.Contains(strings.Join(rep.Failed, "\n"), bucket+"/"+key) {
		t.Fatalf("the pass over a bucket with an object gone: %+v %v", rep, err)
	}
	r.must(r.do("GET", "/"+bucket+"/"+key, nil, nil, nil), 503)
	r.stop()

	log := out.String()
	for _, line := range []string{"buckets folded", "buckets read back", "op=PutObject", "op=CompleteMultipartUpload", "status=503", "a bucket was pointed at a tree", "a request was refused"} {
		if !strings.Contains(log, line) {
			t.Fatalf("the log has no line %q, so this test does not read what it thinks", line)
		}
	}
	for _, secret := range []string{bucket, other, folder, name, word, "zebra", "giraffe", "heron"} {
		if i := strings.Index(log, secret); i >= 0 {
			from := strings.LastIndexByte(log[:i], '\n') + 1
			to := i + strings.IndexByte(log[i:]+"\n", '\n')
			t.Fatalf("the log names %q:\n%s", secret, log[from:to])
		}
	}
}
