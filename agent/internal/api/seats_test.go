package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// lends is the S3 interface of the keeping device, as the book asks it.
type lends struct{}

func (lends) Keeps(_ context.Context, bucket string) error {
	if bucket != "velero" {
		return errors.New("this device has no bucket of that name")
	}
	return nil
}
func (lends) Unseat([]identity.Key) {}

// The requests about seats are the command line's alone: whoever signs
// with the token of the data directory is answered, and a browser's
// session, with its cookie, its key and its CSRF token, is not. A seat's
// text is in the answer to `lend` and in no other answer, and in no page.
func TestTheSeatsAreTheCommandLines(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var seed identity.Seed
	seed[0] = 77
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	logged := &bytes.Buffer{}
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: slog.New(slog.NewTextHandler(logged, nil))})
	book.SetBuckets(lends{})
	snap := h.srv.rt().Snapshot
	h.srv.Attach(Runtime{Snapshot: snap, Seats: book, Logs: h.srv.rt().Logs})

	c := NewClient(h.srv.Addr(), h.token)
	var texts []string
	for i := 0; i < 3; i++ {
		s, err := seat.Make(seed, "testnet", dev.ID(), uint64(i+1), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		txt, err := s.Text()
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, txt)
	}
	if err := c.SeatsAdd(ctx, texts); err != nil {
		t.Fatal(err)
	}
	lent, err := c.SeatsLend(ctx, "january", []string{"velero"}, 2)
	if err != nil || len(lent.Texts) != 2 || lent.Texts[0] != texts[0] || lent.Again {
		t.Fatalf("lend through the API: %v", err)
	}
	list, err := c.Seats(ctx)
	if err != nil || len(list.Seats) != 3 || list.Seats[0].State != seat.Lent || list.Seats[0].Name != "january" || list.Seats[2].State != seat.Free {
		t.Fatalf("the list through the API: %+v, %v", list, err)
	}

	// What is refused says nothing of what was sent.
	foreign, err := seat.Make(seed, "testnet", identity.Key{9}, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foreignText, _ := foreign.Text()
	for what, err := range map[string]error{
		"a seat another device keeps": c.SeatsAdd(ctx, []string{foreignText}),
		"a text that is no seat":      c.SeatsAdd(ctx, []string{texts[0][:200]}),
		"a seat it has":               c.SeatsAdd(ctx, []string{texts[2]}),
		"revoked, by no key":          c.SeatsRevoked(ctx, []string{texts[2]}),
	} {
		if err == nil {
			t.Errorf("%s: no error", what)
			continue
		}
		if strings.Contains(err.Error(), "rn3:seat:") || strings.Contains(err.Error(), texts[0][100:140]) || strings.Contains(err.Error(), texts[2][len(texts[2])-40:]) {
			t.Errorf("%s: the error repeats a seat's text", what)
		}
	}
	if r := h.req("POST", "/api/seats/add", map[string]string{"Authorization": "Bearer " + h.token}, `{"texts":["`+texts[2]+`"`); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("a body that is cut: %d", r.StatusCode)
	} else if b, _ := io.ReadAll(r.Body); strings.Contains(string(b), "rn3:seat:") {
		t.Fatal("the answer to a body that is cut repeats it")
	}

	// A browser's session: the page opens, and the seats do not.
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
	// The session is one: the same requests about anything else are
	// answered.
	if code, _ := ask("GET", "/api/status", ""); code != http.StatusOK {
		t.Fatalf("the session asked for the status: %d", code)
	}
	// What a session would send to appoint an issuer and to end every
	// seat: both signed by the member, as the command line's are.
	ap, err := identity.Appoint(seed, identity.Appointment{Network: "testnet", Issuer: identity.Key{7}, Serial: 50, IssuedAt: time.Now().Add(-time.Minute), SeatHours: 24})
	if err != nil {
		t.Fatal(err)
	}
	apEnc, err := ap.Encode()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := identity.EndSeats(seed, identity.SeatsEnded{Network: "testnet", Before: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	recEnc, err := rec.Encode()
	if err != nil {
		t.Fatal(err)
	}
	asked := map[string]bool{}
	for _, q := range []struct{ method, path, body string }{
		{"GET", "/api/seats", ""},
		{"POST", "/api/seats/add", `{"texts":["` + texts[2] + `"]}`},
		{"POST", "/api/seats/lend", `{"name":"january","buckets":["velero"]}`},
		{"POST", "/api/seats/lend", `{"name":"february","buckets":["velero"],"count":1}`},
		{"POST", "/api/seats/lend-read-only", `{"name":"february","buckets":["velero"],"count":1}`},
		{"POST", "/api/seats/end", `{"name":"january"}`},
		{"POST", "/api/seats/revoked", `{"seats":["` + list.Seats[0].Device + `"]}`},
		{"POST", "/api/seats/appoint", `{"name":"february","buckets":["velero"],"appointment":"` + base64.StdEncoding.EncodeToString(apEnc) + `"}`},
		{"POST", "/api/seats/ended-before", `{"record":"` + base64.StdEncoding.EncodeToString(recEnc) + `"}`},
	} {
		asked[q.method+" "+q.path] = true
		code, body := ask(q.method, q.path, q.body)
		if code != http.StatusForbidden {
			t.Errorf("a session asked %s %s: %d", q.method, q.path, code)
		}
		if strings.Contains(body, "rn3:seat:") || strings.Contains(body, "january") || strings.Contains(body, list.Seats[0].Device) {
			t.Errorf("the answer to a session's %s %s says something of the seats", q.method, q.path)
		}
	}
	// Every request about seats that the server answers was asked: a
	// new one is not a session's until this test asks it as one.
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`mux\.HandleFunc\("([A-Z]+ /api/seats[^"]*)"`).FindAllSubmatch(src, -1)
	if len(routes) != len(asked) {
		t.Errorf("the server answers %d requests about seats, and a session was refused %d", len(routes), len(asked))
	}
	for _, m := range routes {
		if !asked[string(m[1])] {
			t.Errorf("%s is a request about seats that no session was refused in this test", m[1])
		}
	}
	// Nobody at all is refused the same way, and learns as little.
	for _, path := range []string{"/api/seats", "/api/seats/lend", "/api/seats/lend-read-only", "/api/seats/appoint", "/api/seats/ended-before"} {
		method := "POST"
		if path == "/api/seats" {
			method = "GET"
		}
		if r := h.req(method, path, nil, ""); r.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s with no token: %d", method, path, r.StatusCode)
		}
	}
	// Nothing changed by what was refused.
	if f, l, e := book.Count(); f != 1 || l != 2 || e != 0 {
		t.Fatalf("after the requests that were refused: %d free, %d lent, %d ended", f, l, e)
	}
	// No page holds a seat, or the name it was lent under. (The S3 view
	// is not there without an interface, which this device has none of.)
	for _, view := range []string{"/", "/backups", "/restore", "/network", "/settings", "/advanced"} {
		r, err := browser.Get(home + view)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("the view %q: %d", view, r.StatusCode)
		}
		if strings.Contains(string(b), "rn3:seat:") || strings.Contains(string(b), "january") {
			t.Errorf("the view %q says something of the seats", view)
		}
	}

	// A device that keeps no seats: one with no book.
	h.srv.Attach(Runtime{Snapshot: snap})
	if _, err := c.Seats(ctx); err == nil || !strings.Contains(err.Error(), "keeps no seats") {
		t.Fatalf("a device with no book: %v", err)
	}
	if strings.Contains(logged.String(), "rn3:seat:") || strings.Contains(logged.String(), "january") || strings.Contains(logged.String(), "velero") {
		t.Fatal("the log holds a seat's text, a lending's name or a bucket's")
	}
}

// An agent that starts with its identity gives the server its runtime in
// the server's configuration, and one that had none attaches it later.
// Both carry the same things: a field the runtime gains is one the
// configuration has too, and the server is started with it.
func TestTheServerStartsWithAllOfItsRuntime(t *testing.T) {
	rt, cfg := reflect.TypeOf(Runtime{}), reflect.TypeOf(Config{})
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		c, ok := cfg.FieldByName(f.Name)
		if !ok || c.Type != f.Type {
			t.Errorf("the runtime's %s is not in the server's configuration: an agent that starts with its identity would run without it", f.Name)
		}
	}
	var seed identity.Seed
	seed[0] = 78
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	srv, err := Start(ctx, Config{Addr: "127.0.0.1:0", DataDir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Snapshot: func() Snapshot { return Snapshot{} }, Seats: book})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := ReadClientConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := NewClient(srv.Addr(), token).Seats(ctx); err != nil || len(list.Seats) != 0 {
		t.Fatalf("the seats of a server started with its runtime: %v", err)
	}
}

// Seats lent to read only (RFC 0005, step 6) are asked for with a request
// of their own, which an agent from before does not have: such an agent
// lends nothing, where a word in the body of the other request would
// have had it lend the seats to read, write and delete.
func TestSeatsAreLentToReadOnlyByARequestOfItsOwn(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var seed identity.Seed
	seed[0] = 78
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	logged := &bytes.Buffer{}
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: slog.New(slog.NewTextHandler(logged, nil))})
	book.SetBuckets(lends{})
	h.srv.Attach(Runtime{Snapshot: h.srv.rt().Snapshot, Seats: book, Logs: h.srv.rt().Logs})
	c := NewClient(h.srv.Addr(), h.token)
	var texts []string
	for i := 0; i < 3; i++ {
		s, err := seat.Make(seed, "testnet", dev.ID(), uint64(i+1), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		txt, err := s.Text()
		if err != nil {
			t.Fatal(err)
		}
		texts = append(texts, txt)
	}
	if err := c.SeatsAdd(ctx, texts); err != nil {
		t.Fatal(err)
	}

	only, err := c.SeatsLendReadOnly(ctx, "restore", []string{"velero"}, 1)
	if err != nil || !only.ReadOnly || only.Again || len(only.Texts) != 1 || only.Texts[0] != texts[0] {
		t.Fatalf("lent to read only through the API: %v", err)
	}
	first, _ := identity.ParseKey(only.Seats[0])
	if lent, ro := book.Lent(seatCert(first), "velero"); !lent || !ro {
		t.Fatalf("the book after a lending to read only: lent %v, read only %v", lent, ro)
	}
	both, err := c.SeatsLend(ctx, "backup", []string{"velero"}, 1)
	if err != nil || both.ReadOnly {
		t.Fatalf("lent to change through the API: %v", err)
	}
	list, err := c.Seats(ctx)
	if err != nil || len(list.Seats) != 3 || !list.Seats[0].ReadOnly || list.Seats[1].ReadOnly || list.Seats[2].ReadOnly {
		t.Fatalf("the list through the API: %+v, %v", list, err)
	}
	// The same name again, each its own way, and neither the other way.
	if again, err := c.SeatsLendReadOnly(ctx, "restore", []string{"velero"}, 0); err != nil || !again.Again || !again.ReadOnly {
		t.Fatalf("the name again: %v", err)
	}
	if _, err := c.SeatsLend(ctx, "restore", []string{"velero"}, 0); err == nil || !strings.Contains(err.Error(), "to read only") {
		t.Fatalf("a name lent to read only, asked for to change: %v", err)
	}
	if _, err := c.SeatsLendReadOnly(ctx, "backup", []string{"velero"}, 0); err == nil || !strings.Contains(err.Error(), "A lending is not changed") {
		t.Fatalf("a name lent to change, asked for to read only: %v", err)
	}
	if f, l, e := book.Count(); f != 1 || l != 2 || e != 0 {
		t.Fatalf("the book: %d free, %d lent, %d ended", f, l, e)
	}

	// An agent from before has no such request. What this one answers
	// to a request it does not have is what that one answers to this:
	// not OK, and known for what it is.
	err = c.doJSON(ctx, http.MethodPost, "/api/seats/lend-as-no-agent-does", map[string]any{"name": "march", "buckets": []string{"velero"}}, nil)
	if err == nil || !unknown(err) {
		t.Fatalf("a request the agent does not have: %v", err)
	}
	// What is refused for another reason is not taken for that.
	if _, err := c.SeatsLendReadOnly(ctx, "march", []string{"elsewhere"}, 1); err == nil || unknown(err) || strings.Contains(err.Error(), "older") {
		t.Fatalf("a lending refused for its bucket: %v", err)
	}
	if _, err := c.SeatsLendReadOnly(ctx, "march", []string{"velero"}, 2); err == nil || unknown(err) || strings.Contains(err.Error(), "older") {
		t.Fatalf("a lending refused for its count: %v", err)
	}
	for _, e := range []error{&refused{status: http.StatusBadRequest}, &refused{status: http.StatusForbidden}, &refused{status: http.StatusNotImplemented}, errors.New("404")} {
		if unknown(e) {
			t.Errorf("%v is taken for a request the agent does not have", e)
		}
	}
	for _, e := range []error{&refused{status: http.StatusNotFound}, &refused{status: http.StatusMethodNotAllowed}} {
		if !unknown(e) {
			t.Errorf("status %d is not taken for a request the agent does not have", e.(*refused).status)
		}
	}
	if f, l, e := book.Count(); f != 1 || l != 2 || e != 0 {
		t.Fatalf("after what was refused: %d free, %d lent, %d ended", f, l, e)
	}
	if strings.Contains(logged.String(), "rn3:seat:") || strings.Contains(logged.String(), "restore") || strings.Contains(logged.String(), "velero") {
		t.Fatal("the log holds a seat's text, a lending's name or a bucket's")
	}
}

// seatCert is the certificate of a seat the member signed, as the mesh
// hands it to the book once it verified it: the book goes by the key
// and the role, and verifies nothing again.
func seatCert(k identity.Key) *identity.SignedCertificate {
	return &identity.SignedCertificate{Certificate: identity.Certificate{Device: k, Roles: []string{identity.RoleSeat}}}
}

// An issuer is appointed and every seat made before a moment is ended
// by requests of their own, which the command line asks: an agent from
// before does not know them, and so lends nothing to an issuer and ends
// nothing. The agent is sent the appointment and the record, which the
// member signed and which are no secret, and never a key.
func TestAnIssuerThroughTheAPI(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var seed identity.Seed
	seed[0] = 77
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	book := seat.Open(seat.Config{Dir: t.TempDir(), Self: seat.Self{Network: "testnet", Member: seed.MemberKey(), Device: dev.ID()}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	book.SetBuckets(lends{})
	snap, logs := h.srv.rt().Snapshot, h.srv.rt().Logs
	var handed []*identity.SignedSeatsEnded
	kept := 7
	h.srv.Attach(Runtime{Snapshot: snap, Seats: book, Logs: logs, Actions: Actions{
		EndSeats: func(_ context.Context, r *identity.SignedSeatsEnded) (RevokeReport, error) {
			handed = append(handed, r)
			return RevokeReport{Servers: 3, ServersTotal: 4, Hubs: 1, HubsTotal: 1}, nil
		},
		Revocations: func() (int, int) { return kept, 256 },
	}})
	c := NewClient(h.srv.Addr(), h.token)

	is, err := seat.Appoint(seed, "testnet", dev.ID(), 60, time.Now().Add(-time.Minute), 12, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	appoint := func(name string, buckets []string, readOnly bool, ap *identity.SignedAppointment) error {
		_, err := c.SeatsAppoint(ctx, name, buckets, readOnly, ap)
		return err
	}
	if err := appoint("pods", []string{"velero"}, true, &is.Appointment); err != nil {
		t.Fatal(err)
	}
	list, err := c.Seats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Seats) != 1 || list.Revocations != 7 || list.RevocationsMost != 256 {
		t.Fatalf("the list: %+v", list)
	}
	if st := list.Seats[0]; !st.Issuer || st.Device != is.Key().String() || st.Name != "pods" || st.State != seat.Lent || st.Serial != 60 || st.Hours != 12 || !st.ReadOnly || len(st.Buckets) != 1 {
		t.Fatalf("the issuer in the list: %+v", st)
	}
	// What is refused: a bucket this device does not keep, the same
	// name, an appointment of another member, and what is none.
	other, err := seat.Appoint(seed, "testnet", dev.ID(), 61, time.Now().Add(-time.Minute), 12, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var stranger identity.Seed
	stranger[0] = 78
	foreign, err := seat.Appoint(stranger, "testnet", dev.ID(), 62, time.Now().Add(-time.Minute), 12, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{
		"a bucket it does not keep":  appoint("more", []string{"nothere"}, false, &other.Appointment),
		"a name that is lent":        appoint("pods", []string{"velero"}, false, &other.Appointment),
		"another member's issuer":    appoint("more", []string{"velero"}, false, &foreign.Appointment),
		"an appointment with no end": h.post(t, "/api/seats/appoint", `{"name":"more","buckets":["velero"],"appointment":"AAAA"}`),
		"a body with a word more":    h.post(t, "/api/seats/appoint", `{"name":"more","buckets":["velero"],"appointment":"AAAA","seed":"x"}`),
	} {
		if err == nil {
			t.Errorf("%s: no error", what)
		}
	}
	if got := book.Issuers(); len(got) != 1 {
		t.Fatalf("a refused appointment is in the book: %v", got)
	}

	// The record: the network is told first, and what it ends leaves
	// the book.
	rec, err := identity.EndSeats(seed, identity.SeatsEnded{Network: "testnet", Before: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.SeatsEndedBefore(ctx, rec)
	if err != nil {
		t.Fatal(err)
	}
	if out.Left != 1 || out.Servers != 3 || out.ServersTotal != 4 || out.Hubs != 1 || len(handed) != 1 || !handed[0].SeatsEnded.Before.Equal(rec.SeatsEnded.Before) {
		t.Fatalf("the record through the API: %+v, %d handed over", out, len(handed))
	}
	if len(book.List()) != 0 {
		t.Fatal("what the record ends is still in the book")
	}
	changed := *rec
	changed.SeatsEnded.Before = changed.SeatsEnded.Before.Add(time.Hour)
	if _, err := c.SeatsEndedBefore(ctx, &changed); err == nil || len(handed) != 1 {
		t.Fatalf("a record that was changed was handed over: %v", err)
	}
	// An agent with nothing that hands a record over says so, and one
	// from before knows neither request: the command says which it is.
	h.srv.Attach(Runtime{Snapshot: snap, Seats: book, Logs: logs})
	if _, err := c.SeatsEndedBefore(ctx, rec); err == nil {
		t.Fatal("a record was taken by an agent that hands none over")
	}
}

// post asks a request of the command line's with a body as it is, and
// gives the error of a status that is no success.
func (h *harness) post(t *testing.T, path, body string) error {
	t.Helper()
	r := h.req("POST", path, map[string]string{"Authorization": "Bearer " + h.token, "Content-Type": "application/json"}, body)
	defer r.Body.Close()
	if r.StatusCode/100 != 2 {
		b, _ := io.ReadAll(r.Body)
		return errors.New(strings.TrimSpace(string(b)))
	}
	return nil
}
