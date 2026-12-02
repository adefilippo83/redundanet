package enrol

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

const network = "testnet"

// device is a device with an identity: its member's seed is 1, 2, 3...
func device(t *testing.T, member byte, net string) *identity.State {
	t.Helper()
	var seed identity.Seed
	seed[0] = member
	dev, err := identity.DeviceKeyFromSeed(bytes.Repeat([]byte{member + 100}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sc, err := identity.Issue(seed, identity.Certificate{Network: net, Device: dev.ID(), Roles: []string{identity.RoleClient}, IssuedAt: time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC), Serial: 1})
	if err != nil {
		t.Fatal(err)
	}
	return &identity.State{Network: net, Member: sc.Certificate.Member, MemberSecret: seed.Secret(), DeviceSeed: dev.Seed(), Certificate: *sc}
}

func descriptor(t *testing.T) string {
	t.Helper()
	var operator identity.Key
	operator[0] = 9
	d := &membership.Descriptor{Network: network, Repository: "https://hub.example.net/n/testnet", Operators: []identity.Key{operator}}
	text, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func code(b byte) []byte { return bytes.Repeat([]byte{b}, CodeBytes) }

func TestInvite(t *testing.T) {
	inv := &Invite{Version: 1, Descriptor: descriptor(t), Code: code(7)}
	text, err := inv.Encode()
	if err != nil || !strings.HasPrefix(text, "rn3:inv:") || strings.ContainsAny(text, " \n+/=") {
		t.Fatalf("an invite as text: %q, %v", text, err)
	}
	got, desc, err := ParseInvite("  " + text + "\n")
	if err != nil || !bytes.Equal(got.Code, inv.Code) || got.Descriptor != inv.Descriptor || desc.Network != network {
		t.Fatalf("the invite read back: %+v, %+v, %v", got, desc, err)
	}
	spoil := func(change func(*Invite)) string {
		i := *inv
		change(&i)
		s, err := i.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for name, bad := range map[string]string{
		"a descriptor":          inv.Descriptor,
		"nothing after":         "rn3:inv:",
		"not base64":            "rn3:inv:!!!",
		"something else in it":  "rn3:inv:" + inviteText.EncodeToString([]byte("hello")),
		"a short code":          spoil(func(i *Invite) { i.Code = i.Code[:19] }),
		"no code":               spoil(func(i *Invite) { i.Code = nil }),
		"version 0":             spoil(func(i *Invite) { i.Version = 0 }),
		"a newer version":       spoil(func(i *Invite) { i.Version = 2 }),
		"no network in it":      spoil(func(i *Invite) { i.Descriptor = "" }),
		"a network that is not": spoil(func(i *Invite) { i.Descriptor = "rn3:net:AAAA" }),
	} {
		if _, _, err := ParseInvite(bad); err == nil {
			t.Errorf("%s: read as an invite", name)
		}
	}
	if _, _, err := ParseInvite(spoil(func(i *Invite) { i.Version = 2 })); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("an invite of a newer version: %v", err)
	}
}

func TestRequest(t *testing.T) {
	st := device(t, 1, network)
	r, err := NewRequest(st, code(7), "alice", "alice-laptop", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Verify(network); err != nil {
		t.Fatalf("a request as a device makes it: %v", err)
	}
	dev, _ := st.Device()
	if r.Member != st.Member || r.Device != dev.ID() || r.Network != network || r.Name != "alice" || r.DeviceName != "alice-laptop" || len(r.Signature) != 64 {
		t.Errorf("the request: %+v", r)
	}
	// Sent and read back, it still holds.
	sent, err := r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var back Request
	if err := identity.Unmarshal(sent, &back); err != nil {
		t.Fatal(err)
	}
	if err := back.Verify(network); err != nil {
		t.Errorf("the request read back: %v", err)
	}
	again, _ := back.Encode()
	if !bytes.Equal(again, sent) {
		t.Error("the request written again is other bytes")
	}

	other := device(t, 2, network)
	otherDev, _ := other.Device()
	elsewhere := device(t, 1, "othernet")
	elsewhereCert, _ := elsewhere.Certificate.Encode()
	otherCert, _ := other.Certificate.Encode()
	for name, change := range map[string]func(*Request){
		"another name after signing":         func(r *Request) { r.Name = "mallory" },
		"another code after signing":         func(r *Request) { r.Code = code(8) },
		"a contribution added after signing": func(r *Request) { r.ContributionGB = 500 },
		"another member's key":               func(r *Request) { r.Member = other.Member },
		"another device's key":               func(r *Request) { r.Device = otherDev.ID() },
		"another member's certificate":       func(r *Request) { r.Certificate = otherCert },
		"a certificate for another network":  func(r *Request) { r.Certificate = elsewhereCert },
		"a certificate that does not read":   func(r *Request) { r.Certificate = []byte{1, 2, 3} },
		"no signature":                       func(r *Request) { r.Signature = nil },
		"a short code":                       func(r *Request) { r.Code = r.Code[:5] },
		"a newer version":                    func(r *Request) { r.Version = 2 },
		"a negative contribution":            func(r *Request) { r.ContributionGB = -1 },
	} {
		bad := *r
		change(&bad)
		if err := bad.Verify(network); err == nil {
			t.Errorf("%s: the request still holds", name)
		}
	}
	if err := r.Verify("othernet"); err == nil {
		t.Error("a request holds for another network")
	}
	// Signed by another device with the first one's certificate: the
	// signature is not the certified device's.
	stolen := *r
	stolen.Signature = nil
	body, _ := stolen.body()
	stolen.Signature = otherDev.Sign(domainRequest, body)
	if err := stolen.Verify(network); err == nil {
		t.Error("a request signed by a device the certificate does not name holds")
	}
}

func TestSend(t *testing.T) {
	st := device(t, 1, network)
	r, err := NewRequest(st, code(7), "alice", "laptop", 0)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := r.Encode()
	var status int
	var answer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got, _ := io.ReadAll(req.Body)
		if req.Method != http.MethodPost || req.URL.Path != "/n/testnet/join/request" || req.Header.Get("Content-Type") != "application/cbor" || !bytes.Equal(got, want) {
			t.Errorf("the hub was sent %s %s (%s), %d bytes", req.Method, req.URL.Path, req.Header.Get("Content-Type"), len(got))
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	// The join address with or without a slash at its end.
	for _, join := range []string{srv.URL + "/n/testnet/join", srv.URL + "/n/testnet/join/"} {
		status, answer = http.StatusCreated, `{"request": 12, "state": "pending"}`
		a, err := Send(context.Background(), srv.Client(), join, r)
		if err != nil || a.Request != 12 || a.State != "pending" {
			t.Errorf("a request the hub takes: %+v, %v", a, err)
		}
	}
	join := srv.URL + "/n/testnet/join"
	status = http.StatusOK
	if a, err := Send(context.Background(), srv.Client(), join, r); err != nil || a.Request != 12 {
		t.Errorf("the same request again: %+v, %v", a, err)
	}
	for code, want := range map[int]error{http.StatusForbidden: ErrRefused, http.StatusTooManyRequests: ErrBusy, http.StatusNotFound: ErrNoInvites, http.StatusMethodNotAllowed: ErrNoInvites} {
		status, answer = code, "no"
		if _, err := Send(context.Background(), srv.Client(), join, r); !errors.Is(err, want) {
			t.Errorf("the hub answers %d: %v", code, err)
		}
	}
	// What the hub says of a request it cannot take as it is, is kept
	// apart, for the person to act on, and shown cleaned.
	status, answer = http.StatusUnprocessableEntity, "a member name is needed\n\x1b[31m"+strings.Repeat("x", 500)
	_, err = Send(context.Background(), srv.Client(), join, r)
	var unfit *Unfit
	if !errors.As(err, &unfit) || !strings.HasPrefix(unfit.Why, "a member name is needed") || strings.ContainsAny(err.Error(), "\n\x1b") || len(err.Error()) > 260 {
		t.Errorf("a request the hub cannot take as it is: %v", err)
	}
	// And of one it cannot read: no question for the person in that.
	status, answer = http.StatusBadRequest, "the request does not read\n\x1b[31m"+strings.Repeat("x", 500)
	_, err = Send(context.Background(), srv.Client(), join, r)
	if err == nil || errors.As(err, &unfit) || !strings.Contains(err.Error(), "the request does not read") || strings.ContainsAny(err.Error(), "\n\x1b") || len(err.Error()) > 260 {
		t.Errorf("the hub's refusal: %v", err)
	}
	status, answer = http.StatusInternalServerError, ""
	if _, err := Send(context.Background(), srv.Client(), join, r); err == nil || !strings.Contains(err.Error(), "500") {
		t.Errorf("a hub that fails: %v", err)
	}
	status, answer = http.StatusCreated, "not json"
	if _, err := Send(context.Background(), srv.Client(), join, r); err == nil {
		t.Error("an answer that does not read was taken")
	}
	srv.Close()
	if _, err := Send(context.Background(), srv.Client(), join, r); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("no hub at the address: %v", err)
	}
}
