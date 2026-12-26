package pairing

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// beforeAgain is the message of the exchange as the version reads it
// that made storage nodes without the key and changed none in place:
// the same, without the certificate a node that asks again says it has.
type beforeAgain struct {
	Type    string       `cbor:"type"`
	Keyless bool         `cbor:"keyless,omitempty"`
	Nonce   []byte       `cbor:"nonce,omitempty"`
	Network string       `cbor:"network,omitempty"`
	Device  identity.Key `cbor:"device,omitempty"`
	Name    string       `cbor:"name,omitempty"`
	Proof   []byte       `cbor:"proof,omitempty"`
	Offer   *Offer       `cbor:"offer,omitempty"`
}

// has is a certificate a storage node that holds the key has.
func has(t *testing.T, dev *identity.DeviceKey) *identity.SignedCertificate {
	t.Helper()
	var seed identity.Seed
	seed[0] = 9
	sc, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage},
		IssuedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Serial: 5})
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// The hello of an exchange carries the certificate the device has when
// the device is a storage node that asks for one without its member's
// key, and carries nothing where it is a new device: every message of
// every other pairing is byte for byte what it was, and a device from
// before reads it. The hello that carries it is not read by a device from
// before, which reads a message strictly and hangs up.
func TestTheHelloSaysANodeThatAsksAgainAndNothingElse(t *testing.T) {
	dev, _ := identity.NewDeviceKey()
	nonce := bytes.Repeat([]byte{7}, 16)
	for _, m := range []message{
		{Type: "open", Nonce: nonce},
		{Type: "open", Keyless: true, Nonce: nonce},
		{Type: "hello", Nonce: nonce, Network: "testnet", Device: dev.ID(), Name: "nas", Proof: []byte{1, 2}},
		{Type: "offer", Offer: &Offer{State: []byte("s"), Descriptor: "d"}},
		{Type: "done"},
	} {
		now, err1 := identity.Marshal(&m)
		was, err2 := identity.Marshal(&beforeAgain{Type: m.Type, Keyless: m.Keyless, Nonce: m.Nonce, Network: m.Network, Device: m.Device, Name: m.Name, Proof: m.Proof, Offer: m.Offer})
		if err1 != nil || err2 != nil || !bytes.Equal(now, was) {
			t.Fatalf("the %s of a pairing changed: %v %v\n%x\n%x", m.Type, err1, err2, now, was)
		}
		var old beforeAgain
		if err := identity.Unmarshal(now, &old); err != nil || old.Type != m.Type {
			t.Fatalf("a device from before does not read the %s of a pairing: %v", m.Type, err)
		}
	}
	hello := message{Type: "hello", Nonce: nonce, Network: "testnet", Device: dev.ID(), Name: "nas", Proof: []byte{1, 2}}
	plain, err := identity.Marshal(&hello)
	if err != nil {
		t.Fatal(err)
	}
	hello.Again = has(t, dev)
	said, err := identity.Marshal(&hello)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(said, plain) {
		t.Fatal("the hello of a storage node that asks again does not say so")
	}
	var old beforeAgain
	if err := identity.Unmarshal(said, &old); err == nil {
		t.Fatal("a device from before reads the hello of a storage node that asks again")
	}
	var now message
	if err := identity.Unmarshal(said, &now); err != nil || now.Again == nil || now.Again.Certificate.Serial != 5 || now.Again.Verify() != nil {
		t.Fatalf("this version does not read it: %v", err)
	}
}

// taken is what a node was handed, read from the test while the node
// waits.
type taken struct {
	mu    sync.Mutex
	state []string
	err   error
}

func (k *taken) take(o *Offer) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.state = append(k.state, string(o.State))
	return k.err
}

func (k *taken) all() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string{}, k.state...)
}

// asks is a storage node that shows a code and asks again, over loopback.
// It says what it was offered and what its wait ended with.
func asks(t *testing.T, ctx context.Context, take func(*Offer) error) (l *Listener, dev *identity.DeviceKey, cert *identity.SignedCertificate, ended chan error) {
	t.Helper()
	dev, _ = identity.NewDeviceKey()
	l, err := Listen("testnet", dev, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	cert = has(t, dev)
	l.Again(cert, take)
	ended = make(chan error, 1)
	go func() { _, err := l.Wait(ctx); ended <- err }()
	return l, dev, cert, ended
}

// A storage node that asks again is answered by the pairing that makes a
// storage node without the key from the whole hello, and by no other:
// the pairing of a new device, with the key or without it, says what it
// met, certifies nothing, and leaves the node waiting. The pairing that
// answers is given the certificate the node has, and the node is handed
// the offer before it confirms.
func TestANodeThatAsksAgainIsAnsweredByOnePairing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var took taken
	l, dev, cert, ended := asks(t, ctx, took.take)
	certified := 0
	newDevice := func(identity.Key, string) (*Offer, error) {
		certified++
		return &Offer{State: []byte("a new device's")}, nil
	}
	if _, _, err := Pair(ctx, l.Code(), "testnet", newDevice); !errors.Is(err, ErrAgain) {
		t.Fatalf("a pairing with the key: %v", err)
	}
	if _, _, err := PairWithoutKey(ctx, l.Code(), "testnet", newDevice); !errors.Is(err, ErrAgain) {
		t.Fatalf("a pairing of a new node without the key: %v", err)
	}
	if certified != 0 || len(took.all()) != 0 {
		t.Fatalf("certified %d times, the node took %v", certified, took.all())
	}
	select {
	case err := <-ended:
		t.Fatalf("the node stopped waiting: %v", err)
	default:
	}
	var said Hello
	paired, _, err := PairNode(ctx, l.Code(), "testnet", func(h Hello) (*Offer, error) {
		said = h
		return &Offer{State: []byte("without the key")}, nil
	})
	if err != nil || paired != dev.ID() {
		t.Fatalf("the pairing that answers: %v", err)
	}
	if said.Device != dev.ID() || said.Again == nil || said.Again.Certificate.Serial != cert.Certificate.Serial || said.Again.Verify() != nil {
		t.Fatalf("the hello the pairing was given: %+v", said)
	}
	if err := <-ended; err != nil {
		t.Fatalf("the node's wait: %v", err)
	}
	if got := took.all(); len(got) != 1 || got[0] != "without the key" {
		t.Fatalf("the node took %v", got)
	}
}

// A new device says nothing of a certificate, and the pairing that makes
// a storage node without the key is told so: its hello has none.
func TestANewDeviceAsksNothingAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dev, _ := identity.NewDeviceKey()
	l, err := Listen("testnet", dev, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() { _, _ = l.Wait(ctx) }()
	var said *Hello
	if _, _, err := PairNode(ctx, l.Code(), "testnet", func(h Hello) (*Offer, error) { said = &h; return &Offer{State: []byte("x")}, nil }); err != nil {
		t.Fatal(err)
	}
	if said == nil || said.Again != nil || said.Device != dev.ID() {
		t.Fatalf("the hello of a new device: %+v", said)
	}
}

// The node confirms only what it took. An offer it refuses is not
// confirmed: the other side is told that, and the node's wait ends at
// once with the reason, not after more attempts.
func TestANodeConfirmsOnlyWhatItTook(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	refuses := taken{err: errors.New("not the one change")}
	l, _, _, ended := asks(t, ctx, refuses.take)
	_, _, err := PairNode(ctx, l.Code(), "testnet", func(Hello) (*Offer, error) { return &Offer{State: []byte("x")}, nil })
	if !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("the other side: %v", err)
	}
	var refused *NotTaken
	select {
	case err := <-ended:
		if !errors.As(err, &refused) || !strings.Contains(err.Error(), "not the one change") {
			t.Fatalf("the node's wait: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the node went on waiting after it refused an offer")
	}
}

// A computer from before, in the place of the member's device: it opens
// a pairing for a storage node without the key as that version does, and
// reads the hello as it reads every message, strictly. It says here
// whether it read it, and hangs up either way.
func computerFromBefore(t *testing.T, addr string, c *Code) bool {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	mine, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeShare(conn, mine.PublicKey().Bytes()); err != nil {
		t.Fatal(err)
	}
	theirs, err := readShare(conn)
	if err != nil {
		t.Fatal(err)
	}
	s, err := agreedSealer(c.Secret, mine, theirs, mine.PublicKey().Bytes(), theirs)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.write(conn, dirToNew, &message{Type: "open", Keyless: true, Nonce: bytes.Repeat([]byte{3}, 16)}); err != nil {
		t.Fatal(err)
	}
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(conn, ct); err != nil {
		t.Fatal(err)
	}
	body, err := s.aead.Open(nil, s.nonce(dirToExisting), ct, []byte{dirToExisting})
	if err != nil {
		t.Fatal(err)
	}
	var hello beforeAgain
	return identity.Unmarshal(body, &hello) == nil && hello.Type == "hello"
}

// A computer from before does not read the hello of a storage node that
// asks again, and hangs up: it would certify the node as a new one and
// leave the certificate with the key in force. The node is offered
// nothing and goes on waiting with its code, which a computer of this
// version then answers. The hello of a new device it reads, as it did.
func TestAComputerFromBeforeHangsUpOnANodeThatAsksAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var took taken
	l, dev, _, ended := asks(t, ctx, took.take)
	c, err := Parse(l.Code())
	if err != nil {
		t.Fatal(err)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", l.Port())
	if computerFromBefore(t, addr, c) {
		t.Fatal("a computer from before read the hello of a storage node that asks again")
	}
	if len(took.all()) != 0 {
		t.Fatal("the node took an offer from a computer that hung up")
	}
	select {
	case err := <-ended:
		t.Fatalf("the node stopped waiting: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	c.Addrs, c.Relays = []string{addr}, nil
	if paired, _, err := PairNode(ctx, c.String(), "testnet", func(Hello) (*Offer, error) { return &Offer{State: []byte("x")}, nil }); err != nil || paired != dev.ID() {
		t.Fatalf("a computer of this version, after: %v", err)
	}
	if err := <-ended; err != nil || len(took.all()) != 1 {
		t.Fatalf("the node's wait: %v, took %v", err, took.all())
	}
	// A new device, the same computer from before: it reads the hello.
	fresh, _ := identity.NewDeviceKey()
	nl, err := Listen("testnet", fresh, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer nl.Close()
	go func() { _, _ = nl.Wait(ctx) }()
	nc, err := Parse(nl.Code())
	if err != nil {
		t.Fatal(err)
	}
	if !computerFromBefore(t, fmt.Sprintf("127.0.0.1:%d", nl.Port()), nc) {
		t.Fatal("a computer from before did not read the hello of a new device")
	}
}
