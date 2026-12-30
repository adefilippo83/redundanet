package issuer

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

func testSeed(b byte) identity.Seed {
	var s identity.Seed
	for i := range s {
		s[i] = b + byte(i)
	}
	return s
}

func newKey(t *testing.T) *identity.DeviceKey {
	t.Helper()
	k, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// rig is an issuer that answers on a loopback port.
type rig struct {
	t      *testing.T
	is     *seat.Issuer
	keeper identity.Key
	srv    *Server
	addr   string
	log    *lockedBuf

	mu     sync.Mutex
	now    time.Time
	tokens [][]byte
	askers []identity.Key
	may    func(Asker, []byte) (string, error)
}

func (r *rig) clock() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.now
}

func (r *rig) forward(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

// lockedBuf is the log: the server writes it while the test reads it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// logged waits for a line of the log: the server writes it after it
// answered.
func (r *rig) logged(what string) string {
	r.t.Helper()
	for i := 0; i < 200; i++ {
		if log := r.log.String(); strings.Contains(log, what) {
			return log
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("the log does not say %q:\n%s", what, r.log.String())
	return ""
}

func newRig(t *testing.T, hours int, mod func(*Config)) *rig {
	t.Helper()
	r := &rig{t: t, keeper: newKey(t).ID(), log: &lockedBuf{}, now: time.Now().UTC().Truncate(time.Second)}
	is, err := seat.Appoint(testSeed(9), "testnet", r.keeper, 700, r.now.Add(-time.Minute), hours, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	r.is = is
	cfg := Config{Issuer: is, Now: r.clock, Log: slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		May: func(_ context.Context, a Asker, token []byte) (string, error) {
			r.mu.Lock()
			r.tokens = append(r.tokens, append([]byte(nil), token...))
			r.askers = append(r.askers, a.Key)
			may := r.may
			r.mu.Unlock()
			if may != nil {
				return may(a, token)
			}
			return "", nil
		}}
	if mod != nil {
		mod(&cfg)
	}
	r.srv, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := Listen("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	r.addr = ln.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.srv.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

func (r *rig) asked() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.askers)
}

func (r *rig) ask(dev *identity.DeviceKey, token []byte) (*Seat, error) {
	r.t.Helper()
	return Ask(context.Background(), r.addr, r.is.Key(), dev, token, r.clock())
}

// counts waits for the server's counts: a connection the client gave up
// is counted when the server sees it.
func (r *rig) counts(signed, refused int64) {
	r.t.Helper()
	var s, f int64
	for i := 0; i < 200; i++ {
		if s, f = r.srv.Counts(); s == signed && f == refused {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	r.t.Fatalf("the issuer signed %d seats and refused %d questions, and should have %d and %d", s, f, signed, refused)
}

// The question and its answer have a version and are decoded strictly:
// a new field is a new version. A question has no field for a key: the
// key is the one the asking end proved.
func TestTheQuestionAndItsAnswerArePinned(t *testing.T) {
	q, err := identity.Marshal(&question{V: 1, Token: []byte("tok")})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(q), "a2617601657"+"46f6b656e43746f6b"; got != want {
		t.Fatalf("the question is %s, and was %s", got, want)
	}
	bare, _ := identity.Marshal(&question{V: 1})
	if got, want := hex.EncodeToString(bare), "a1617601"; got != want {
		t.Fatalf("a question with no token is %s, and was %s", got, want)
	}
	refusal, _ := identity.Marshal(&answer{V: 1, Refused: "no"})
	if got, want := hex.EncodeToString(refusal), "a2617601677265667573656462"+"6e6f"; got != want {
		t.Fatalf("a refusal is %s, and was %s", got, want)
	}
	// The answer with a seat: its fields, by their names.
	var buf bytes.Buffer
	sc := &identity.SignedCertificate{}
	if err := writeMsg(&buf, &answer{V: 1, Certificate: sc, Keepers: []identity.Key{{1}}}); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"certificate", "keepers"} {
		if !bytes.Contains(buf.Bytes(), []byte(field)) {
			t.Errorf("the answer has no field %s", field)
		}
	}
	if n := binary.BigEndian.Uint32(buf.Bytes()[:4]); int(n) != buf.Len()-4 {
		t.Fatal("a record is not written behind its length")
	}

	frame := func(b []byte) io.Reader {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(b)))
		return bytes.NewReader(append(n[:], b...))
	}
	more, _ := identity.Marshal(&struct {
		V   int    `cbor:"v"`
		Key []byte `cbor:"key"`
	}{1, []byte{1, 2, 3}})
	later, _ := identity.Marshal(&struct {
		V int `cbor:"v"`
	}{2})
	var got question
	if err := readMsg(frame(more), &got); err == nil {
		t.Error("a question with a field for a key was read")
	}
	if err := readMsg(frame(later), &got); err == nil || !strings.Contains(err.Error(), "version 2") {
		t.Errorf("a question of a later version is not said to be one: %v", err)
	}
	if err := readMsg(frame([]byte{0xff, 0x00}), &got); err == nil {
		t.Error("what is no record was read")
	}
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], MaxMessage+1)
	if err := readMsg(bytes.NewReader(n[:]), &got); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a record over the bound was read: %v", err)
	}
	if err := readMsg(bytes.NewReader(make([]byte, 4)), &got); err == nil {
		t.Error("an empty record was read")
	}
	if err := writeMsg(io.Discard, &question{V: 1, Token: make([]byte, MaxMessage)}); err == nil {
		t.Error("a record over the bound was written")
	}
	if ALPN != "redundanet-issuer/1" || protoVersion != 1 || MaxMessage != 16<<10 {
		t.Error("the protocol's name, version or bound changed")
	}
}

// A device asks for its seat: it proves a key, and is answered a seat
// that ends for that key, signed by the issuer under its appointment,
// with the device that keeps the buckets.
func TestADeviceAsksForItsSeat(t *testing.T) {
	standby := newKey(t).ID()
	r := newRig(t, 6, func(c *Config) { c.Standbys = []identity.Key{standby} })
	dev := newKey(t)
	got, err := r.ask(dev, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc := got.Certificate
	if err := sc.Verify(); err != nil {
		t.Fatal(err)
	}
	if c := sc.Certificate; !sc.Seat() || !sc.Ends() || c.Device != dev.ID() || c.Issuer != r.is.Key() || c.Member != testSeed(9).MemberKey() ||
		c.Network != "testnet" || !c.IssuedAt.Equal(r.clock()) || !c.EndsAt.Equal(r.clock().Add(6*time.Hour)) {
		t.Fatalf("the seat that was answered: %+v", c)
	}
	if len(got.Keepers) != 2 || got.Keepers[0] != r.keeper || got.Keepers[1] != standby {
		t.Fatalf("the devices that keep the buckets: %v", got.Keepers)
	}
	// As a device takes it.
	if _, err := seat.Asked(dev, sc, got.Keepers[0]); err != nil {
		t.Fatal(err)
	}
	// The same key again, later: another seat, for the same key.
	r.forward(3 * time.Hour)
	again, err := r.ask(dev, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again.Certificate.Certificate.Device != dev.ID() || !again.Certificate.Certificate.EndsAt.Equal(r.clock().Add(6*time.Hour)) {
		t.Fatal("the seat asked again is not one for the same key that ends later")
	}
	r.counts(2, 0)
	if r.asked() != 2 {
		t.Fatalf("who may ask was asked %d times", r.asked())
	}
	// A device does not ask with the issuer's own key, or with none.
	key, _ := identity.DeviceKeyFromSeed(r.is.Seed)
	if _, err := r.ask(key, nil); err == nil {
		t.Error("a device asked with the issuer's own key")
	}
	if _, err := Ask(context.Background(), r.addr, identity.Key{}, dev, nil, r.clock()); err == nil {
		t.Error("a device asked an issuer it has no key of")
	}
	// The log says which device and until when, by a short name.
	log := r.logged("a seat was signed")
	if !strings.Contains(log, dev.ID().Short()) {
		t.Fatalf("the log does not say for which device a seat was signed:\n%s", log)
	}
	text, _ := r.is.Text()
	for what, s := range map[string]string{"the issuer's text": text[len(text)-40:], "the device's whole key": dev.ID().String(), "the issuer's whole key": r.is.Key().String()} {
		if strings.Contains(log, s) {
			t.Errorf("the log holds %s", what)
		}
	}
}

// A device talks to the issuer it was told of and to no other: an
// address that answers with another key is refused before anything is
// sent, so it is told no token.
func TestAnIssuerOfAnotherKeyIsToldNothing(t *testing.T) {
	r := newRig(t, 6, nil)
	other := newKey(t).ID()
	_, err := Ask(context.Background(), r.addr, other, newKey(t), []byte("a token that is a secret"), r.clock())
	if err == nil || errors.Is(err, ErrRefused) {
		t.Fatalf("an address that answered with another key: %v", err)
	}
	if !strings.Contains(err.Error(), r.is.Key().Short()) || !strings.Contains(err.Error(), other.Short()) {
		t.Errorf("the error does not say which key answered and which was meant: %v", err)
	}
	r.counts(0, 1)
	if r.asked() != 0 {
		t.Fatal("the issuer was asked a question by a device that refused its key")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.tokens) != 0 {
		t.Fatal("the token reached an address that is not the issuer")
	}
}

// Who may ask is one function. Its no is said to the device, and its
// name holds a pod to one key: the first key that asks under a name is
// the only one this issuer signs for it.
func TestWhoMayAskIsOneFunction(t *testing.T) {
	r := newRig(t, 6, nil)
	r.may = func(a Asker, token []byte) (string, error) {
		switch string(token) {
		case "":
			return "", errors.New("no token was shown")
		case "wrong":
			return "", errors.New("the token is not one of this cluster\x07\n" + strings.Repeat("x", 400))
		}
		if a.Addr == nil || a.Key.IsZero() {
			return "", errors.New("nobody")
		}
		return string(token), nil
	}
	one, two := newKey(t), newKey(t)
	if _, err := r.ask(one, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "no token was shown") {
		t.Fatalf("a question with no token: %v", err)
	}
	// What a refusal says is another program's text: cut short and
	// without control characters.
	if _, err := r.ask(one, []byte("wrong")); !errors.Is(err, ErrRefused) || strings.ContainsAny(err.Error(), "\x07\n") || len(err.Error()) > 260 {
		t.Fatalf("a refusal as it is shown: %q", err)
	}
	r.counts(0, 2)
	if _, err := r.ask(one, []byte("pod-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ask(one, []byte("pod-a")); err != nil {
		t.Fatalf("the same key under the same name, again: %v", err)
	}
	if _, err := r.ask(two, []byte("pod-a")); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "another key") {
		t.Fatalf("another key under the same name: %v", err)
	}
	if _, err := r.ask(two, []byte("pod-b")); err != nil {
		t.Fatalf("another pod with its own key: %v", err)
	}
	r.counts(3, 3)
	r.mu.Lock()
	defer r.mu.Unlock()
	if string(r.tokens[len(r.tokens)-1]) != "pod-b" || r.askers[len(r.askers)-1] != two.ID() {
		t.Fatal("who may ask was not told the token and the key that was proved")
	}
}

// A server with nothing that says who may ask answers nobody, and an
// issuer that signs no seat now says so at its start.
func TestAnIssuerThatDoesNotStart(t *testing.T) {
	keeper := newKey(t).ID()
	now := time.Now().UTC().Truncate(time.Second)
	is, err := seat.Appoint(testSeed(9), "testnet", keeper, 700, now, 6, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Issuer: is}); err == nil {
		t.Error("a server started with nothing that says who may ask")
	}
	if _, err := New(Config{May: Local}); err == nil {
		t.Error("a server started with no issuer")
	}
	if _, err := New(Config{Issuer: is, May: Local, Now: func() time.Time { return now.Add(2 * time.Hour) }}); err == nil || !strings.Contains(err.Error(), "signs no seat now") {
		t.Errorf("an issuer whose appointment ended started: %v", err)
	}
	if _, err := New(Config{Issuer: is, May: Local, Now: func() time.Time { return now.Add(-time.Hour) }}); err == nil {
		t.Error("an issuer started on a clock before its appointment")
	}
	if _, err := New(Config{Issuer: is, May: Local, Standbys: make([]identity.Key, maxKeepers)}); err == nil {
		t.Error("an issuer started with more standbys than an answer names")
	}
	if _, err := New(Config{Issuer: is, May: Local, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
}

// The listener is made in one place. On one machine, where whoever
// reaches the port is given a seat, an address that is not a loopback
// IP is refused there.
func TestTheLocalIssuerListensOnLoopbackOnly(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:0", ":0", "localhost:0", "[::]:0", "example.com:443"} {
		ln, err := Listen(addr, true)
		if err == nil {
			_ = ln.Close()
			t.Errorf("%s was listened on by an issuer of one machine", addr)
		} else if !errors.Is(err, ErrNotLoopback) {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if _, err := Listen("127.0.0.1", true); err == nil || errors.Is(err, ErrNotLoopback) {
		t.Errorf("an address with no port: %v", err)
	}
	ln, err := Listen("127.0.0.1:0", true)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	// ::1 is a loopback address too: where this machine has none, that
	// is said by the system and not by the rule.
	if ln, err := Listen("[::1]:0", true); err == nil {
		_ = ln.Close()
	} else if errors.Is(err, ErrNotLoopback) {
		t.Errorf("::1 is refused as no loopback address: %v", err)
	}
}

// What reaches the port is bounded: the questions of an address in a
// minute, the size of a question, and the time of a handshake that is
// not finished.
func TestWhatReachesThePortIsBounded(t *testing.T) {
	r := newRig(t, 6, func(c *Config) { c.PerMinute = 3 })
	dev := newKey(t)
	for i := 0; i < 3; i++ {
		if _, err := r.ask(dev, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.ask(dev, nil); err == nil {
		t.Fatal("a fourth question in a minute was answered, and the bound is three")
	}
	r.counts(3, 1)
	if r.asked() != 3 {
		t.Fatal("a question over the bound reached the one that says who may ask")
	}
	r.forward(61 * time.Second)
	if _, err := r.ask(dev, nil); err != nil {
		t.Fatalf("a question in the next minute: %v", err)
	}
	r.counts(4, 1)

	// A connection that says nothing is closed after the handshake's
	// time. That is tried on an issuer of its own, which is the only
	// one whose time is short: a server takes its times when it is
	// made, so the questions above and below have the time they have
	// outside a test, on a machine that is busy too.
	oldH := handshakeTime
	handshakeTime = 500 * time.Millisecond
	quick := newRig(t, 6, nil)
	handshakeTime = oldH
	c, err := net.Dial("tcp", quick.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	began := time.Now()
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("a silent connection was answered")
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Fatalf("a silent connection was held for %v", took)
	}
	quick.counts(0, 1)
	if quick.asked() != 0 {
		t.Fatal("a silent connection reached the one that says who may ask")
	}

	// A question over the bound is refused and not read.
	r.forward(61 * time.Second)
	mine, err := leaf(dev)
	if err != nil {
		t.Fatal(err)
	}
	tc, err := tls.Dial("tcp", r.addr, &tls.Config{Certificates: []tls.Certificate{mine}, NextProtos: []string{ALPN}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tc.Close()
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], MaxMessage+1)
	if _, err := tc.Write(n[:]); err != nil {
		t.Fatal(err)
	}
	var a answer
	_ = tc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := readMsg(tc, &a); err != nil || !strings.Contains(a.Refused, "too long") || a.Certificate != nil {
		t.Fatalf("a question over the bound: %v %+v", err, a)
	}
	r.counts(4, 2)

	// An end that presents no key, or speaks another protocol, is given
	// nothing.
	if nc, err := tls.Dial("tcp", r.addr, &tls.Config{NextProtos: []string{ALPN}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}); err == nil {
		_ = nc.SetReadDeadline(time.Now().Add(5 * time.Second))
		_ = writeMsg(nc, &question{V: 1})
		if err := readMsg(nc, &a); err == nil {
			t.Error("an end that proved no key was answered")
		}
		_ = nc.Close()
	}
	if oc, err := tls.Dial("tcp", r.addr, &tls.Config{Certificates: []tls.Certificate{mine}, NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}); err == nil {
		_ = oc.Close()
		t.Error("an end that speaks another protocol finished the handshake")
	}
	if r.asked() != 4 {
		t.Fatalf("who may ask was asked %d times, and four questions were whole", r.asked())
	}
}

// What an issuer answers is held to what an issuer may answer: a seat
// that ends, for the asking key, by that issuer, that has not ended,
// with the devices that keep the buckets.
func TestAnAnswerIsHeldToWhatAnIssuerMayAnswer(t *testing.T) {
	seed := testSeed(9)
	keeper, dev := newKey(t).ID(), newKey(t)
	now := time.Now().UTC().Truncate(time.Second)
	is, err := seat.Appoint(seed, "testnet", keeper, 700, now.Add(-time.Minute), 6, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	good, err := is.Sign(dev.ID(), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := held(&answer{V: 1, Certificate: good, Keepers: []identity.Key{keeper}}, is.Key(), dev.ID(), now); err != nil {
		t.Fatal(err)
	}
	otherDev := newKey(t)
	forOther, _ := is.Sign(otherDev.ID(), now)
	otherIs, _ := seat.Appoint(seed, "testnet", keeper, 701, now.Add(-time.Minute), 6, time.Time{})
	byOther, _ := otherIs.Sign(dev.ID(), now)
	plain, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: now, Serial: 5})
	if err != nil {
		t.Fatal(err)
	}
	laptop, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleClient}, IssuedAt: now, Serial: 6})
	if err != nil {
		t.Fatal(err)
	}
	changed := *good
	changed.Certificate.EndsAt = changed.Certificate.EndsAt.Add(24 * time.Hour)
	many := make([]identity.Key, maxKeepers+1)
	for i := range many {
		many[i] = newKey(t).ID()
	}
	for name, a := range map[string]*answer{
		"no certificate":                  {V: 1, Keepers: []identity.Key{keeper}},
		"a seat for another key":          {V: 1, Certificate: forOther, Keepers: []identity.Key{keeper}},
		"a seat by another issuer":        {V: 1, Certificate: byOther, Keepers: []identity.Key{keeper}},
		"a seat the member signed":        {V: 1, Certificate: plain, Keepers: []identity.Key{keeper}},
		"a certificate with the key":      {V: 1, Certificate: laptop, Keepers: []identity.Key{keeper}},
		"a seat that was made longer":     {V: 1, Certificate: &changed, Keepers: []identity.Key{keeper}},
		"no device that keeps":            {V: 1, Certificate: good},
		"the asking device as keeper":     {V: 1, Certificate: good, Keepers: []identity.Key{dev.ID()}},
		"the issuer as keeper":            {V: 1, Certificate: good, Keepers: []identity.Key{is.Key()}},
		"no key as keeper":                {V: 1, Certificate: good, Keepers: []identity.Key{{}}},
		"the same keeper twice":           {V: 1, Certificate: good, Keepers: []identity.Key{keeper, keeper}},
		"more keepers than an answer has": {V: 1, Certificate: good, Keepers: many},
	} {
		if _, err := held(a, is.Key(), dev.ID(), now); err == nil {
			t.Errorf("%s was taken from an issuer", name)
		}
	}
	if _, err := held(&answer{V: 1, Certificate: good, Keepers: []identity.Key{keeper}}, is.Key(), dev.ID(), now.Add(7*time.Hour)); err == nil || !strings.Contains(err.Error(), "ended") {
		t.Errorf("a seat that has ended was taken: %v", err)
	}
}
