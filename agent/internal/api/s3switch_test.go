package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// Standing by for a bucket and taking one are the command line's (RFC
// 0007): the requests are answered to whoever signs with the token of
// the data directory, and to no session of the page. A change to whom
// a bucket is lent to has the device's root say it, and what could not
// be said yet is in the answer.
func TestStandingByAndTakingAreTheCommandLines(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var seed identity.Seed
	seed[0] = 78
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	book.SetBuckets(lends{})
	fake := &buckets{on: true, keys: s3.Keys{Access: "RNOLD", Secret: "-old_secret"}}
	rt := *h.srv.rt()
	rt.S3, rt.Seats = fake, book
	h.srv.Attach(rt)
	asked := func() string {
		out := strings.Join(fake.asked, "|")
		fake.asked = nil
		return out
	}

	c := NewClient(h.srv.Addr(), h.token)
	st, err := c.S3Standby(ctx, "restic", false, 3*time.Minute)
	if err != nil || !st.On || st.After != 180 || st.Number != 1 {
		t.Fatalf("standby through the API: %+v %v", st, err)
	}
	if st, err = c.S3Standby(ctx, "restic", true, 0); err != nil || st.On {
		t.Fatalf("standby off through the API: %+v %v", st, err)
	}
	tk, err := c.S3Take(ctx, "restic")
	if err != nil || tk.Number != 2 {
		t.Fatalf("take through the API: %+v %v", tk, err)
	}
	if got := asked(); got != "standby restic true 3m0s|standby restic false 0s|take restic" {
		t.Fatalf("the interface was asked: %s", got)
	}
	fake.fail = errors.New("the bucket has no number")
	if _, err := c.S3Take(ctx, "restic"); err == nil || !strings.Contains(err.Error(), "no number") {
		t.Fatalf("a taking that is refused: %v", err)
	}
	fake.fail = nil
	asked()

	// A session of the page: it is one, and neither request is its.
	link, err := c.LoginLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	page, home := openPage(t, browser, link)
	csrf := extract(page, `name="csrf" value="`, `"`)
	if csrf == "" {
		t.Fatal("the page has no CSRF token, so this test does not ask as a session does")
	}
	ask := func(method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, home+path, strings.NewReader(body))
		req.Header.Set(headerCSRF, csrf)
		req.Header.Set("Origin", "http://"+h.srv.Addr())
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		r, err := browser.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if code, _ := ask("GET", "/api/s3/status", ""); code != http.StatusOK {
		t.Fatalf("the session asked for the interface's status: %d", code)
	}
	asked()
	for _, path := range []string{"/api/s3/standby", "/api/s3/take"} {
		if code, body := ask("POST", path, `{"bucket":"restic"}`); code != http.StatusForbidden || !strings.Contains(body, "command line") {
			t.Errorf("a session asked %s: %d %s", path, code, body)
		}
		if code, _ := ask("GET", path, ""); code == http.StatusOK {
			t.Errorf("%s answered a GET", path)
		}
	}
	if got := asked(); got != "" {
		t.Fatalf("a session's requests reached the interface: %s", got)
	}

	// An issuer is appointed and ended: the root is asked to say so
	// each time, and what it could not say yet comes back as a warning.
	is, err := seat.Appoint(seed, "testnet", dev.ID(), 60, time.Now().Add(-time.Minute), 24, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if warning, err := c.SeatsAppoint(ctx, "pods", []string{"velero"}, false, &is.Appointment); err != nil || warning != "" {
		t.Fatalf("appoint through the API: %q %v", warning, err)
	}
	if got := asked(); got != "told" {
		t.Fatalf("after an appointment the interface was asked: %s", got)
	}
	fake.notTold = errors.New("the root did not reach a majority")
	ended, err := c.SeatsEnd(ctx, "pods")
	if err != nil || ended.Warning != "the root did not reach a majority" {
		t.Fatalf("end through the API: %+v %v", ended, err)
	}
	if got := asked(); got != "told" {
		t.Fatalf("after a lending was ended the interface was asked: %s", got)
	}
}
