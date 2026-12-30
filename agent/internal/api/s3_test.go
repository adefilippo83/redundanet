package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// buckets is an interface that notes what it was asked.
type buckets struct {
	asked   []string
	on      bool
	keys    s3.Keys
	fail    error
	cleanup bool              // the device's last cleanup waits for --force
	more    []s3.State        // states of the bucket besides its one
	list    []s3.BucketStatus // the buckets, when they are not the one

	shared     []s3.SharedStatus   // the buckets it shares, as its status says
	attached   []s3.AttachedStatus // the buckets it is attached to
	sharingErr string              // why its list of the two does not read
	left       []identity.Key      // who a bucket is still shared with after an unshare
	answers    bool                // the device attached to answers: no warning
	which      error               // what an attach that names no device is refused with
	missing    string              // what is in the way of a program beside the agent
	notTold    error               // why the root does not say yet whom a bucket is lent to
}

func (b *buckets) Standby(_ context.Context, bucket string, on bool, after time.Duration) (*s3.Standing, error) {
	b.asked = append(b.asked, fmt.Sprintf("standby %s %v %s", bucket, on, after))
	if b.fail != nil {
		return nil, b.fail
	}
	return &s3.Standing{Bucket: bucket, On: on, After: int(after / time.Second), Number: 1, Device: "kept-by"}, nil
}

func (b *buckets) Take(_ context.Context, bucket string) (*s3.Taken, error) {
	b.asked = append(b.asked, "take "+bucket)
	if b.fail != nil {
		return nil, b.fail
	}
	return &s3.Taken{Bucket: bucket, Number: 2}, nil
}

func (b *buckets) Told(context.Context) error {
	b.asked = append(b.asked, "told")
	return b.notTold
}

func (b *buckets) Ready(context.Context) *s3.Ready {
	b.asked = append(b.asked, "ready")
	return &s3.Ready{Ready: b.missing == "", Missing: b.missing}
}

func (b *buckets) On(addr string) (string, s3.Keys, error) {
	b.asked = append(b.asked, "on "+addr)
	if b.fail != nil {
		return "", s3.Keys{}, b.fail
	}
	b.on = true
	if addr == "" {
		addr = s3.DefaultAddr
	}
	return addr, b.keys, nil
}

func (b *buckets) Off() error {
	b.asked = append(b.asked, "off")
	b.on = false
	return nil
}

func (b *buckets) Keys(renew bool) (s3.Keys, error) {
	if renew {
		b.asked = append(b.asked, "key new")
		b.keys = s3.Keys{Access: "RNNEW", Secret: "new secret"}
	} else {
		b.asked = append(b.asked, "key")
	}
	return b.keys, nil
}

func (b *buckets) Status(context.Context) *s3.Status {
	b.asked = append(b.asked, "status")
	list := []s3.BucketStatus{{Name: "restic", Keys: 3, Bytes: 4096, HistoryDays: 7}}
	if b.list != nil {
		list = b.list
	}
	return &s3.Status{On: b.on, Listening: b.on, Addr: s3.DefaultAddr, Buckets: list, Waiting: 2, CleanupWaits: b.cleanup,
		Shared: b.shared, Attached: b.attached, SharingError: b.sharingErr}
}

func (b *buckets) History(_ context.Context, bucket string, days int) (*s3.History, error) {
	b.asked = append(b.asked, "history "+bucket)
	if days > 0 {
		b.asked[len(b.asked)-1] += " days"
	}
	if bucket != "restic" {
		return nil, errors.New("the device has no bucket of that name")
	}
	return &s3.History{Bucket: bucket, Days: 7 + days, States: append([]s3.State{{ID: "2026-12-18T12:00:00.000Z", At: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC), Keys: 3}}, b.more...)}, nil
}

func (b *buckets) Make(_ context.Context, bucket string) (bool, error) {
	b.asked = append(b.asked, "make "+bucket)
	if !s3.IsBucketName(bucket) {
		return false, errors.New("a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens")
	}
	return bucket != "restic", nil
}

func (b *buckets) Copy(_ context.Context, bucket, name, at string, device identity.Key) error {
	b.asked = append(b.asked, "copy "+bucket+" "+name+" "+at+" "+device.Short())
	return nil
}

func (b *buckets) SetBack(_ context.Context, bucket, at string) error {
	b.asked = append(b.asked, "set-back "+bucket+" "+at)
	return nil
}

func shorts(devices []identity.Key) string {
	out := ""
	for _, d := range devices {
		out += " " + d.Short()
	}
	return out
}

func (b *buckets) Share(_ context.Context, bucket string, devices []identity.Key) ([]identity.Key, error) {
	b.asked = append(b.asked, "share "+bucket+shorts(devices))
	if bucket != "restic" {
		return nil, errors.New("this device has no bucket of that name")
	}
	return devices, nil
}

func (b *buckets) Unshare(bucket string, devices []identity.Key) ([]identity.Key, error) {
	b.asked = append(b.asked, "unshare "+bucket+shorts(devices))
	return b.left, nil
}

func (b *buckets) Attach(_ context.Context, bucket string, from identity.Key) (*s3.Attachment, error) {
	b.asked = append(b.asked, "attach "+bucket+" "+from.Short())
	if from.IsZero() {
		if b.which != nil {
			return nil, b.which
		}
		return nil, errors.New("2 of your devices have a bucket of that name; --from names the one")
	}
	if b.answers {
		return &s3.Attachment{Bucket: bucket, Device: from.String()}, nil
	}
	return &s3.Attachment{Bucket: bucket, Device: from.String(), Warning: "the device that keeps the bucket did not answer just now"}, nil
}

func (b *buckets) Detach(bucket string) error {
	b.asked = append(b.asked, "detach "+bucket)
	return nil
}

// The interface's commands take the same guards as every other of the
// local API, change nothing on a GET, and answer the key pair to a POST
// alone.
func TestTheS3CommandsThroughTheAPI(t *testing.T) {
	h := newHarness(t)
	auth := map[string]string{"Authorization": "Bearer " + h.token}
	// The device has no interface: the commands say so.
	r := h.req("GET", "/api/s3/status", auth, "")
	if b, _ := io.ReadAll(r.Body); r.StatusCode != http.StatusNotImplemented || !strings.Contains(string(b), "no S3 interface") {
		t.Fatalf("without an interface: %d %s", r.StatusCode, b)
	}
	// The question whether a program beside the agent may start is
	// answered all the same, with a no.
	if rd, err := NewClient(h.srv.Addr(), h.token).S3Ready(context.Background()); err != nil || rd.Ready || !strings.Contains(rd.Missing, "no S3 interface") {
		t.Fatalf("ready without an interface: %+v %v", rd, err)
	}
	fake := &buckets{keys: s3.Keys{Access: "RNOLD", Secret: "old secret"}}
	rt := *h.srv.rt()
	rt.S3 = fake
	h.srv.Attach(rt)

	// No token, no answer, on every one of them.
	for _, route := range []string{"GET /api/s3/status", "GET /api/s3/ready", "POST /api/s3/on", "POST /api/s3/off", "POST /api/s3/key", "GET /api/s3/history?bucket=restic", "POST /api/s3/history", "POST /api/s3/copy", "POST /api/s3/set-back",
		"POST /api/s3/share", "POST /api/s3/unshare", "POST /api/s3/attach", "POST /api/s3/detach"} {
		method, path, _ := strings.Cut(route, " ")
		if r := h.req(method, path, nil, ""); r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without a token: %d", route, r.StatusCode)
		}
	}
	// No GET changes anything, or answers the key pair.
	for _, path := range []string{"/api/s3/on", "/api/s3/off", "/api/s3/key", "/api/s3/copy", "/api/s3/set-back", "/api/s3/share", "/api/s3/unshare", "/api/s3/attach", "/api/s3/detach"} {
		if r := h.req("GET", path, auth, ""); r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s: %d", path, r.StatusCode)
		}
	}
	if len(fake.asked) != 0 {
		t.Fatalf("the refused requests reached the interface: %v", fake.asked)
	}
	r = h.req("GET", "/api/s3/status", auth, "")
	if b, _ := io.ReadAll(r.Body); r.StatusCode != http.StatusOK || strings.Contains(string(b), "secret") || strings.Contains(string(b), "RNOLD") {
		t.Fatalf("the status: %d %s", r.StatusCode, b)
	}

	ctx := context.Background()
	c := NewClient(h.srv.Addr(), h.token)
	st, err := c.S3Status(ctx)
	if err != nil || st.On || len(st.Buckets) != 1 || st.Buckets[0].Name != "restic" || st.Waiting != 2 {
		t.Fatalf("status: %+v %v", st, err)
	}
	if rd, err := c.S3Ready(ctx); err != nil || !rd.Ready || rd.Missing != "" {
		t.Fatalf("ready: %+v %v", rd, err)
	}
	fake.missing = "the S3 interface is off"
	if rd, err := c.S3Ready(ctx); err != nil || rd.Ready || rd.Missing != "the S3 interface is off" {
		t.Fatalf("not ready: %+v %v", rd, err)
	}
	fake.missing = ""
	on, err := c.S3On(ctx, "127.0.0.1:4472")
	if err != nil || on.Addr != "127.0.0.1:4472" || on.AccessKey != "RNOLD" || on.SecretKey != "old secret" {
		t.Fatalf("on: %+v %v", on, err)
	}
	// A refusal comes back in its own words: the guard's, the port's.
	fake.fail = errors.New("127.0.0.1:4471 is not free to listen on; another address is given with --addr")
	if _, err := c.S3On(ctx, ""); err == nil || !strings.Contains(err.Error(), "--addr") {
		t.Fatalf("an on that is refused: %v", err)
	}
	fake.fail = nil
	if k, err := c.S3Key(ctx, false); err != nil || k.AccessKey != "RNOLD" || k.Addr != "" {
		t.Fatalf("key: %+v %v", k, err)
	}
	if k, err := c.S3Key(ctx, true); err != nil || k.AccessKey != "RNNEW" || k.SecretKey != "new secret" {
		t.Fatalf("a new key: %+v %v", k, err)
	}
	hist, err := c.S3History(ctx, "restic", 0)
	if err != nil || hist.Days != 7 || len(hist.States) != 1 || hist.States[0].Keys != 3 {
		t.Fatalf("history: %+v %v", hist, err)
	}
	if hist, err = c.S3History(ctx, "restic", 30); err != nil || hist.Days != 37 {
		t.Fatalf("history days: %+v %v", hist, err)
	}
	if _, err := c.S3History(ctx, "nobody", 0); err == nil || !strings.Contains(err.Error(), "no bucket of that name") {
		t.Fatalf("history of a bucket that is not there: %v", err)
	}
	// A bucket made for a tool that makes none, one that was there, and
	// a name that is no bucket's.
	if made, err := c.S3Make(ctx, "velero"); err != nil || !made {
		t.Fatalf("a bucket made: %v %v", made, err)
	}
	if made, err := c.S3Make(ctx, "restic"); err != nil || made {
		t.Fatalf("a bucket that was there: %v %v", made, err)
	}
	if _, err := c.S3Make(ctx, "No"); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("a name that is no bucket's: %v", err)
	}
	var dev identity.Key
	dev[0], dev[1] = 7, 9
	if err := c.S3Copy(ctx, "restic", "copy", "2026-12-18T12:00:00.000Z", dev.String()); err != nil {
		t.Fatal(err)
	}
	if err := c.S3Copy(ctx, "restic", "copy", "", "not a key"); err == nil || !strings.Contains(err.Error(), "device") {
		t.Fatalf("a copy from a device that is no key: %v", err)
	}
	if err := c.S3SetBack(ctx, "restic", "2026-12-18T12:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	// A bucket shared by the member's devices: with all of them, with
	// the ones named, and a device named by something that is no key.
	if sh, err := c.S3Share(ctx, "restic", nil); err != nil || !sh.Every || len(sh.Devices) != 0 || sh.Bucket != "restic" {
		t.Fatalf("share with every device: %+v %v", sh, err)
	}
	if sh, err := c.S3Share(ctx, "restic", []string{dev.String()}); err != nil || sh.Every || len(sh.Devices) != 1 || sh.Devices[0] != dev.String() {
		t.Fatalf("share with one device: %+v %v", sh, err)
	}
	if _, err := c.S3Share(ctx, "nobody", nil); err == nil || !strings.Contains(err.Error(), "no bucket of that name") {
		t.Fatalf("a share of a bucket that is not there: %v", err)
	}
	if _, err := c.S3Share(ctx, "restic", []string{"falcon"}); err == nil || !strings.Contains(err.Error(), "by its key") {
		t.Fatalf("a share with a device that is no key: %v", err)
	}
	if sh, err := c.S3Unshare(ctx, "restic", nil); err != nil || sh.Every || len(sh.Devices) != 0 {
		t.Fatalf("unshare: %+v %v", sh, err)
	}
	if a, err := c.S3Attach(ctx, "restic", dev.String()); err != nil || a.Device != dev.String() || a.Warning == "" {
		t.Fatalf("attach: %+v %v", a, err)
	}
	if _, err := c.S3Attach(ctx, "restic", ""); err == nil || !strings.Contains(err.Error(), "--from") {
		t.Fatalf("an attach that found two: %v", err)
	}
	if err := c.S3Detach(ctx, "restic"); err != nil {
		t.Fatal(err)
	}
	if err := c.S3Off(ctx); err != nil {
		t.Fatal(err)
	}
	var none identity.Key
	want := []string{"status", "status", "ready", "ready", "on 127.0.0.1:4472", "on ", "key", "key new", "history restic", "history restic days", "history nobody", "make velero", "make restic", "make No",
		"copy restic copy 2026-12-18T12:00:00.000Z " + dev.Short(), "set-back restic 2026-12-18T12:00:00.000Z",
		"share restic", "share restic " + dev.Short(), "share nobody", "unshare restic", "attach restic " + dev.Short(), "attach restic " + none.Short(), "detach restic", "off"}
	if strings.Join(fake.asked, "|") != strings.Join(want, "|") {
		t.Fatalf("what the interface was asked:\n%v\nand not\n%v", fake.asked, want)
	}
	// A POST of history without days sets nothing.
	r = h.req("POST", "/api/s3/history", auth, `{"bucket":"restic"}`)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("history days of zero: %d", r.StatusCode)
	}
}
