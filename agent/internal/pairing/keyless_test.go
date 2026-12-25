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
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// before is the message of the exchange as every version before the
// storage node without the key (RFC 0006) reads it: the same, without
// the word that says such a node is being made.
type before struct {
	Type    string       `cbor:"type"`
	Nonce   []byte       `cbor:"nonce,omitempty"`
	Network string       `cbor:"network,omitempty"`
	Device  identity.Key `cbor:"device,omitempty"`
	Name    string       `cbor:"name,omitempty"`
	Proof   []byte       `cbor:"proof,omitempty"`
	Offer   *Offer       `cbor:"offer,omitempty"`
}

// The open of an exchange says that a storage node without the key is
// being made, and says nothing where none is: a pairing for any other
// device is byte for byte what it was, and a device from before reads
// it. The open that says so is not read by a device from before, which
// reads a message strictly, so it is offered no identity that it would
// take for a whole device's or refuse after it said it was done.
func TestTheOpenSaysANodeWithoutTheKeyAndNothingElse(t *testing.T) {
	nonce := bytes.Repeat([]byte{7}, 32)
	plain, err := identity.Marshal(&message{Type: "open", Nonce: nonce})
	if err != nil {
		t.Fatal(err)
	}
	was, err := identity.Marshal(&before{Type: "open", Nonce: nonce})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(plain, was) {
		t.Fatalf("the open of a pairing changed:\n%x\n%x", plain, was)
	}
	var old before
	if err := identity.Unmarshal(plain, &old); err != nil || old.Type != "open" {
		t.Fatalf("a device from before does not read the open of a pairing: %v", err)
	}
	said, err := identity.Marshal(&message{Type: "open", Keyless: true, Nonce: nonce})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(said, plain) {
		t.Fatal("the open of a pairing for a storage node without the key does not say so")
	}
	if err := identity.Unmarshal(said, &old); err == nil {
		t.Fatal("a device from before reads the open of a pairing for a storage node without the key")
	}
	var now message
	if err := identity.Unmarshal(said, &now); err != nil || !now.Keyless || now.Type != "open" {
		t.Fatalf("this version does not read it: %v", err)
	}
	// The other messages of the exchange are what they were.
	for _, m := range []message{{Type: "hello", Network: "testnet", Name: "nas", Proof: []byte{1}}, {Type: "offer", Offer: &Offer{State: []byte("s"), Descriptor: "d"}}, {Type: "done"}} {
		a, err1 := identity.Marshal(&m)
		b, err2 := identity.Marshal(&before{Type: m.Type, Network: m.Network, Name: m.Name, Proof: m.Proof, Offer: m.Offer})
		if err1 != nil || err2 != nil || !bytes.Equal(a, b) {
			t.Fatalf("the %s of a pairing changed: %v %v", m.Type, err1, err2)
		}
	}
}

// A pairing for a storage node without the key hands the offer over to a
// device of this version as any pairing does.
func TestAPairingWithoutTheKeyHandsOverTheOffer(t *testing.T) {
	dev, _ := identity.NewDeviceKey()
	l, err := Listen("testnet", dev, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	got := make(chan *Offer, 1)
	go func() { o, _ := l.Wait(ctx); got <- o }()
	paired, _, err := PairWithoutKey(ctx, l.Code(), "testnet", func(d identity.Key, _ string) (*Offer, error) {
		return &Offer{State: []byte("an identity with no secret")}, nil
	})
	if err != nil || paired != dev.ID() {
		t.Fatalf("the pairing: %v", err)
	}
	if o := <-got; o == nil || string(o.State) != "an identity with no secret" {
		t.Fatalf("the new device got %+v", o)
	}
}

// A device from before, in the place of the new device: it agrees on the
// keys as every version does, opens the open under the code, and reads it
// as it reads every message, strictly. What it cannot read it does not
// answer. It says here whether it read the open.
func deviceFromBefore(t *testing.T, secret []byte) (addr string, read <-chan bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	said := make(chan bool, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				theirs, err := readShare(conn)
				if err != nil {
					return
				}
				mine, err := ecdh.X25519().GenerateKey(rand.Reader)
				if err != nil {
					return
				}
				if err := writeShare(conn, mine.PublicKey().Bytes()); err != nil {
					return
				}
				s, err := agreedSealer(secret, mine, theirs, theirs, mine.PublicKey().Bytes())
				if err != nil {
					return
				}
				var hdr [2]byte
				if _, err := io.ReadFull(conn, hdr[:]); err != nil {
					return
				}
				ct := make([]byte, binary.BigEndian.Uint16(hdr[:]))
				if _, err := io.ReadFull(conn, ct); err != nil {
					return
				}
				body, err := s.aead.Open(nil, s.nonce(dirToNew), ct, []byte{dirToNew})
				if err != nil {
					return
				}
				var open before
				said <- identity.Unmarshal(body, &open) == nil && open.Type == "open"
			}()
		}
	}()
	return fmt.Sprintf("127.0.0.1:%d", ln.Addr().(*net.TCPAddr).Port), said
}

// A device from before does not read the open of a pairing for a storage
// node without the key, and gives no answer: the member's device says
// which pairing got no answer, so that the command can say what to do,
// and it certifies nothing, so no identity was made or put on record.
// The open of any other pairing it reads, as it did.
func TestADeviceFromBeforeDoesNotAnswerAPairingWithoutTheKey(t *testing.T) {
	dev, _ := identity.NewDeviceKey()
	real, err := Listen("testnet", dev, "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer real.Close()
	c, err := Parse(real.Code())
	if err != nil {
		t.Fatal(err)
	}
	addr, read := deviceFromBefore(t, c.Secret)
	c.Addrs, c.Relays = []string{addr}, nil
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	certified := false
	certify := func(identity.Key, string) (*Offer, error) { certified = true; return &Offer{State: []byte("x")}, nil }
	if _, _, err := PairWithoutKey(ctx, c.String(), "testnet", certify); !errors.Is(err, ErrKeylessUnanswered) || certified {
		t.Fatalf("a pairing without the key with a device from before: %v, certified %v", err, certified)
	}
	if <-read {
		t.Fatal("a device from before read the open of a pairing for a storage node without the key")
	}
	// The same device, a pairing for a device with the key: it reads the
	// open. It answers nothing here, and that is said as it was.
	if _, _, err := Pair(ctx, c.String(), "testnet", certify); err == nil || errors.Is(err, ErrKeylessUnanswered) || certified {
		t.Fatalf("a pairing that got no answer: %v, certified %v", err, certified)
	}
	if !<-read {
		t.Fatal("a device from before did not read the open of a pairing")
	}
}
