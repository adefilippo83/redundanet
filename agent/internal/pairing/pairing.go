// Package pairing adds a device without moving the phrase (RFC 0001,
// "Adding a device", later): the new device shows a one-time code and
// listens; an existing device of the member, where the phrase is typed,
// connects, learns the new device's key, certifies it and hands over the
// identity and the network descriptor. The code carries a secret and the
// new device's key. Each exchange begins with a one-time key agreement, and
// every message after it is sealed under a key made from that agreement
// and the secret, so no two exchanges share a key. The new device signs
// the agreement with its device key, which the existing device checks
// against the code: the offer, with the member secret in it, opens only
// on the device the code was made on, also for someone else who has read
// the code. Nothing in between learns anything. The code carries the new device's
// addresses, for the two on the same network, and the hubs that relay the
// same sealed frames when they are not (relay.go).
package pairing

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/hkdf"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// connTimeout bounds one exchange, from its first frame on.
var connTimeout = 30 * time.Second

const (
	prefix      = "rn3:pair:"
	version     = 3  // 2 added the relays, 3 the device key and the key agreement; older codes still parse
	versionKey  = 3  // the first version whose code names the new device's key
	secretBytes = 20 // 160 bits: not guessable within the code's life
	// maxAttempts is how many connections may fail the code before the
	// listener gives up; a wrong code reveals nothing either way.
	maxAttempts = 3
	maxMessage  = 1 << 16
	infoLabel   = "redundanet/3/pair/1" // the key of a code before version 3: the secret alone
	infoAgreed  = "redundanet/3/pair/2" // the key of one exchange: the agreement and the secret
	// domainExchange is what the new device signs: the two one-time keys
	// of this exchange, so its signature fits no other.
	domainExchange = "pair-exchange"
	keyShareBytes  = 32
)

var enc = base32.StdEncoding.WithPadding(base32.NoPadding)

// Code is what the new device shows and the existing device types or
// pastes: where to connect and the secret both sides prove they hold.
type Code struct {
	Version int      `cbor:"v"`
	Addrs   []string `cbor:"addrs"`
	Secret  []byte   `cbor:"secret"`
	Relays  []string `cbor:"relays,omitempty"` // hubs that relay the exchange, by their status page URL
	// Device is the new device's key, from version 3: the existing device
	// hands the identity over only to the holder of this key.
	Device identity.Key `cbor:"device,omitempty"`
}

// Bound reports whether the code names the new device's key. A code that
// does not comes from a version before 3.0.15: its exchange is sealed
// under the code's secret alone, so whoever else holds the code could
// take the new device's place.
func (c *Code) Bound() bool { return c.Version >= versionKey }

// String is the code as shown: a prefix and base32.
func (c *Code) String() string {
	b, _ := identity.Marshal(c)
	return prefix + strings.ToLower(enc.EncodeToString(b))
}

// Parse reads a code as shown.
func Parse(s string) (*Code, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, prefix) {
		return nil, errors.New("not a pairing code: it starts with " + prefix)
	}
	b, err := enc.DecodeString(strings.ToUpper(strings.TrimPrefix(s, prefix)))
	if err != nil {
		return nil, fmt.Errorf("pairing code: %w", err)
	}
	var c Code
	if err := identity.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("pairing code: %w", err)
	}
	if c.Version > version {
		return nil, errors.New("pairing code: it comes from a newer version than this device runs; update this device first")
	}
	if c.Version < 1 || len(c.Secret) != secretBytes || len(c.Addrs) == 0 || c.Bound() == c.Device.IsZero() {
		return nil, errors.New("pairing code: not one this version makes")
	}
	return &c, nil
}

// Offer is what the existing device hands over: the new device's identity
// (certificate and member secret, as `identity certify` makes it) and the
// network descriptor, so the new device can join at once.
type Offer struct {
	State      []byte `cbor:"state"`
	Descriptor string `cbor:"descriptor,omitempty"`
}

// message is every sealed frame of the exchange. Name is the new device's
// host name, in the hello, so the existing device can record which machine
// it certified and name it in the join request. Proof, in the hello, is
// the new device's signature over the exchange's two one-time keys.
// Keyless, in the open, says that the offer to come is the identity of a
// storage node that holds no key of its member (RFC 0006). It is set for
// that and for nothing else, and a message is read strictly: a device
// from before the field does not read such an open and gives no answer,
// so it is offered no identity that it would not take.
// Again, in the hello, is the certificate the device has: a storage node
// that holds its member's key and asks for a certificate without it, for
// the key it has (RFC 0006, step 4). It is set for that and for nothing
// else. A device from before the field does not read such a hello and
// hangs up, which is what should happen: it would certify the node and
// leave the certificate with the key in force.
type message struct {
	Type    string                      `cbor:"type"`
	Keyless bool                        `cbor:"keyless,omitempty"`
	Nonce   []byte                      `cbor:"nonce,omitempty"`
	Network string                      `cbor:"network,omitempty"`
	Device  identity.Key                `cbor:"device,omitempty"`
	Name    string                      `cbor:"name,omitempty"`
	Proof   []byte                      `cbor:"proof,omitempty"`
	Again   *identity.SignedCertificate `cbor:"again,omitempty"`
	Offer   *Offer                      `cbor:"offer,omitempty"`
}

// Hello is what the device that shows the code says of itself: its key,
// its host name, and with Again the certificate it has, when it asks for
// a new one for the same key.
type Hello struct {
	Device identity.Key
	Name   string
	Again  *identity.SignedCertificate
}

// Listener is the new device's side: one code, one exchange.
type Listener struct {
	ln      net.Listener
	code    *Code
	network string
	dev     *identity.DeviceKey
	name    string
	again   *identity.SignedCertificate
	take    func(*Offer) error
}

// Again makes the listener that of a device which has an identity and
// asks for a new certificate for the key it has (RFC 0006, step 4): its
// hello says the certificate it has, and take is given the offer before
// the exchange is confirmed. The other side acts on that confirmation,
// so it is sent only when take has put the offer in force; an offer that
// take refuses is not confirmed, and the wait ends with take's error.
// It is called before Wait.
func (l *Listener) Again(has *identity.SignedCertificate, take func(*Offer) error) {
	l.again, l.take = has, take
}

// NotTaken is an offer that the device which asked for it refused.
type NotTaken struct{ Err error }

func (e *NotTaken) Error() string { return e.Err.Error() }
func (e *NotTaken) Unwrap() error { return e.Err }

// Listen binds a TCP port and makes the code. bind is ":0" for every
// interface, whose addresses then go into the code; a specific address,
// for tests, goes in alone. relays are the hubs' status page URLs, through
// which the exchange also runs, for an existing device that cannot reach
// this one; none means direct only.
func Listen(network string, dev *identity.DeviceKey, bind string, relays []string) (*Listener, error) {
	return listen(network, dev, bind, relays, nil)
}

// Resume listens again with the secret of a code made earlier, on the port
// that code carried (bind as ":port"), so the same code stays valid across
// restarts: for a device that shows its code in a file rather than on a
// screen, such as the Raspberry Pi image's boot partition, read on another
// computer while the device is off. The addresses in the code are this
// device's current ones; the relays carry the exchange if they changed.
func Resume(network string, dev *identity.DeviceKey, bind string, relays []string, secret []byte) (*Listener, error) {
	if len(secret) != secretBytes {
		return nil, fmt.Errorf("pairing: the secret must be %d bytes, not %d", secretBytes, len(secret))
	}
	return listen(network, dev, bind, relays, secret)
}

func listen(network string, dev *identity.DeviceKey, bind string, relays []string, secret []byte) (*Listener, error) {
	if dev == nil {
		return nil, errors.New("pairing: the device key is needed")
	}
	if bind == "" {
		bind = ":0"
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return nil, err
	}
	if secret == nil {
		secret = make([]byte, secretBytes)
		if _, err := rand.Read(secret); err != nil {
			_ = ln.Close()
			return nil, err
		}
	}
	port := ln.Addr().(*net.TCPAddr).Port
	var addrs []string
	if host, _, _ := net.SplitHostPort(bind); host != "" && host != "0.0.0.0" && host != "::" {
		addrs = []string{net.JoinHostPort(host, fmt.Sprint(port))}
	} else {
		addrs = localAddrs(port)
	}
	if len(addrs) == 0 {
		_ = ln.Close()
		return nil, errors.New("this device has no address another device could reach")
	}
	name, _ := os.Hostname()
	return &Listener{ln: ln, code: &Code{Version: version, Addrs: addrs, Secret: secret, Relays: relays, Device: dev.ID()}, network: network, dev: dev, name: name}, nil
}

// Code is what to show.
func (l *Listener) Code() string { return l.code.String() }

// Secret and Port are what Resume needs to show the same code again.
func (l *Listener) Secret() []byte { return l.code.Secret }
func (l *Listener) Port() int      { return l.ln.Addr().(*net.TCPAddr).Port }

// Close stops listening.
func (l *Listener) Close() error { return l.ln.Close() }

// Wait serves the exchange, over direct connections and through each
// relay at once, until one completes and returns its offer, or every path
// has given up (maxAttempts failures of the code each), or the context
// ends.
func (l *Listener) Wait(ctx context.Context) (*Offer, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		_ = l.ln.Close()
	}()
	type result struct {
		offer *Offer
		err   error
	}
	paths := 1 + len(l.code.Relays)
	results := make(chan result, paths)
	go func() {
		attempts := 0
		for {
			conn, err := l.ln.Accept()
			if err != nil {
				if ctx.Err() != nil {
					results <- result{nil, ctx.Err()}
				} else {
					results <- result{nil, err}
				}
				return
			}
			offer, err := l.serve(conn)
			if err == nil {
				results <- result{offer, nil}
				return
			}
			var refused *NotTaken
			if errors.As(err, &refused) {
				results <- result{nil, err}
				return
			}
			attempts++
			if attempts >= maxAttempts {
				results <- result{nil, fmt.Errorf("%d connections failed the code (last: %v); make a new code", attempts, err)}
				return
			}
		}
	}()
	for _, relay := range l.code.Relays {
		go func(relay string) {
			attempts := 0
			for {
				offer, err := l.serve(newRelayConn(ctx, relay, roomID(l.code.Secret), sideNew))
				if err == nil {
					results <- result{offer, nil}
					return
				}
				if ctx.Err() != nil {
					results <- result{nil, ctx.Err()}
					return
				}
				var refused *NotTaken
				if errors.As(err, &refused) {
					results <- result{nil, err}
					return
				}
				if errors.Is(err, errRelayUnavailable) || errors.Is(err, errUnreachable) {
					results <- result{nil, fmt.Errorf("through %s: %w", relay, err)}
					return
				}
				attempts++
				if attempts >= maxAttempts {
					results <- result{nil, fmt.Errorf("through %s: %d exchanges failed the code (last: %v); make a new code", relay, attempts, err)}
					return
				}
			}
		}(relay)
	}
	var last error
	for failed := 0; failed < paths; failed++ {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-results:
			if r.err == nil {
				return r.offer, nil
			}
			var refused *NotTaken
			if errors.As(r.err, &refused) {
				return nil, r.err
			}
			last = r.err
		}
	}
	return nil, last
}

func (l *Listener) serve(conn net.Conn) (*Offer, error) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(connTimeout))
	// The agreement, in the clear: the opener's one-time key, then this
	// device's. A device before 3.0.15 opens with a sealed frame instead,
	// which is not answered: its exchange could be replayed.
	theirs, err := readShare(conn)
	if err != nil {
		return nil, err
	}
	// The exchange has its time from here. Through a hub this device has
	// been waiting for the opener since it showed its code, minutes maybe,
	// and the time set above ran out long ago: counted from there, its own
	// answer would be given up before it left.
	_ = conn.SetDeadline(time.Now().Add(connTimeout))
	mine, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := writeShare(conn, mine.PublicKey().Bytes()); err != nil {
		return nil, err
	}
	s, err := agreedSealer(l.code.Secret, mine, theirs, theirs, mine.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	open, err := s.read(conn, dirToNew)
	if err != nil {
		return nil, err
	}
	if open.Type != "open" || len(open.Nonce) < 16 {
		return nil, errors.New("the exchange did not start with an open")
	}
	proof := l.dev.Sign(domainExchange, append(append([]byte{}, theirs...), mine.PublicKey().Bytes()...))
	if err := s.write(conn, dirToExisting, &message{Type: "hello", Nonce: open.Nonce, Network: l.network, Device: l.dev.ID(), Name: l.name, Proof: proof, Again: l.again}); err != nil {
		return nil, err
	}
	m, err := s.read(conn, dirToNew)
	if err != nil {
		return nil, err
	}
	if m.Type != "offer" || m.Offer == nil || len(m.Offer.State) == 0 {
		return nil, errors.New("no offer came back")
	}
	if l.take != nil {
		if err := l.take(m.Offer); err != nil {
			return nil, &NotTaken{err}
		}
	}
	_ = s.write(conn, dirToExisting, &message{Type: "done"})
	return m.Offer, nil
}

// Pair is the existing device's side: reach the new device through the
// code, directly at its addresses or, failing that, through the hubs the
// code names, learn its key and name, have certify make the offer, hand it
// over. It returns the device key that was paired and the name the new
// device gave (its host name, possibly empty).
func Pair(ctx context.Context, code string, network string, certify func(device identity.Key, name string) (*Offer, error)) (identity.Key, string, error) {
	return pair(ctx, code, network, false, newOnly(certify))
}

// ErrAgain is a device that shows a code, has an identity and asks for a
// new certificate for the key it has, met by a pairing that makes a new
// device: nothing was offered.
var ErrAgain = errors.New("the device that shows this code has an identity and asks for a certificate without its member's key")

// newOnly is certify for a pairing that makes a new device and no other.
func newOnly(certify func(identity.Key, string) (*Offer, error)) func(Hello) (*Offer, error) {
	return func(h Hello) (*Offer, error) {
		if h.Again != nil {
			return nil, ErrAgain
		}
		return certify(h.Device, h.Name)
	}
}

// PairWithoutKey is Pair for a storage node that is to hold no key of
// its member (RFC 0006). The exchange opens by saying so, and a device
// that runs a version from before such a node does not answer that open:
// the error is then ErrKeylessUnanswered, and nothing was offered.
func PairWithoutKey(ctx context.Context, code string, network string, certify func(device identity.Key, name string) (*Offer, error)) (identity.Key, string, error) {
	return pair(ctx, code, network, true, newOnly(certify))
}

// PairNode is PairWithoutKey for a caller that also answers a storage
// node which has an identity and asks to go on without its member's key
// (RFC 0006, step 4): certify is given the whole hello, with the
// certificate such a node has. The confirmation that comes back says
// that the node put the offer in force.
func PairNode(ctx context.Context, code string, network string, certify func(Hello) (*Offer, error)) (identity.Key, string, error) {
	return pair(ctx, code, network, true, certify)
}

// ErrKeylessUnanswered is a pairing for a storage node without the key
// whose open got no answer: the code is wrong or used up, or the new
// device runs a version that does not know such a node.
var ErrKeylessUnanswered = errors.New("no answer to a pairing for a storage node that holds no key")

func pair(ctx context.Context, code string, network string, keyless bool, certify func(Hello) (*Offer, error)) (identity.Key, string, error) {
	c, err := Parse(code)
	if err != nil {
		return identity.Key{}, "", err
	}
	var last error
	for _, addr := range c.Addrs {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		conn, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
		cancel()
		if err != nil {
			last = err
			continue
		}
		dev, name, err := pairOver(conn, c, network, keyless, certify)
		_ = conn.Close()
		if err == nil {
			return dev, name, nil
		}
		last = err
		if !errors.Is(err, errUnreachable) {
			return identity.Key{}, "", err
		}
	}
	for _, relay := range c.Relays {
		conn := newRelayConn(ctx, relay, roomID(c.Secret), sideExisting)
		dev, name, err := pairOver(conn, c, network, keyless, certify)
		_ = conn.Close()
		if err == nil {
			return dev, name, nil
		}
		last = err
		if !errors.Is(err, errUnreachable) && !errors.Is(err, errRelayUnavailable) {
			return identity.Key{}, "", err
		}
	}
	if last == nil {
		last = errors.New("the code names no address")
	}
	where := strings.Join(c.Addrs, ", ")
	if len(c.Relays) > 0 {
		where += ", nor through " + strings.Join(c.Relays, ", ")
	}
	return identity.Key{}, "", fmt.Errorf("the new device could not be reached at %s: %w", where, last)
}

var errUnreachable = errors.New("unreachable")

// ErrUnconfirmed is an offer that was handed over and not confirmed: the
// device may have it or not.
var ErrUnconfirmed = errors.New("the new device did not confirm the offer")

func pairOver(conn net.Conn, c *Code, network string, keyless bool, certify func(Hello) (*Offer, error)) (identity.Key, string, error) {
	_ = conn.SetDeadline(time.Now().Add(connTimeout))
	var s *sealer
	var shares []byte // the two one-time keys, what the new device signs
	if c.Bound() {
		mine, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return identity.Key{}, "", err
		}
		if err := writeShare(conn, mine.PublicKey().Bytes()); err != nil {
			return identity.Key{}, "", fmt.Errorf("%w: %v", errUnreachable, err)
		}
		theirs, err := readShare(conn)
		if err != nil {
			if errors.Is(err, errRelayUnavailable) || errors.Is(err, errUnreachable) {
				return identity.Key{}, "", err
			}
			return identity.Key{}, "", fmt.Errorf("%w: the device at %s did not answer: %v", errUnreachable, conn.RemoteAddr(), err)
		}
		shares = append(append([]byte{}, mine.PublicKey().Bytes()...), theirs...)
		if s, err = agreedSealer(c.Secret, mine, theirs, mine.PublicKey().Bytes(), theirs); err != nil {
			return identity.Key{}, "", err
		}
	} else {
		s = newSealer(c.Secret)
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return identity.Key{}, "", err
	}
	if err := s.write(conn, dirToNew, &message{Type: "open", Keyless: keyless, Nonce: nonce}); err != nil {
		return identity.Key{}, "", fmt.Errorf("%w: %v", errUnreachable, err)
	}
	hello, err := s.read(conn, dirToExisting)
	if err != nil {
		if keyless {
			return identity.Key{}, "", fmt.Errorf("%w: the device at %s did not answer the code: %v", ErrKeylessUnanswered, conn.RemoteAddr(), err)
		}
		return identity.Key{}, "", fmt.Errorf("the device at %s did not answer the code: %w", conn.RemoteAddr(), err)
	}
	if hello.Type != "hello" || string(hello.Nonce) != string(nonce) {
		return identity.Key{}, "", errors.New("the answer did not match the open")
	}
	if c.Bound() {
		// Only the device the code was made on gets the offer: its key is
		// in the code, and it signed this exchange's own keys.
		if hello.Device != c.Device {
			return identity.Key{}, "", errors.New("the device that answered is not the one the code was made on")
		}
		if err := identity.VerifyDevice(c.Device, domainExchange, shares, hello.Proof); err != nil {
			return identity.Key{}, "", errors.New("the device that answered did not prove it is the one the code was made on")
		}
	}
	if hello.Network != network {
		return identity.Key{}, "", fmt.Errorf("the new device waits for network %q, this one is %q", hello.Network, network)
	}
	if hello.Device.IsZero() {
		return identity.Key{}, "", errors.New("the new device sent no key")
	}
	if hello.Again != nil && !c.Bound() {
		// The certificate it has is held to the key the code names.
		return identity.Key{}, "", errors.New("the code does not name the device's key, and the device asks for a certificate for the key it has")
	}
	offer, err := certify(Hello{Device: hello.Device, Name: hello.Name, Again: hello.Again})
	if err != nil {
		return identity.Key{}, "", err
	}
	if err := s.write(conn, dirToNew, &message{Type: "offer", Offer: offer}); err != nil {
		return identity.Key{}, "", err
	}
	if done, err := s.read(conn, dirToExisting); err != nil || done.Type != "done" {
		return identity.Key{}, "", ErrUnconfirmed
	}
	return hello.Device, hello.Name, nil
}

// Directions, part of every nonce and of the associated data, so a frame
// never passes for one of the other direction.
const (
	dirToNew      byte = 1
	dirToExisting byte = 2
)

// sealer frames and seals messages: a two-byte length, then AES-GCM under
// the key the code derives, a nonce of direction and counter.
type sealer struct {
	aead  cipher.AEAD
	mu    sync.Mutex
	count map[byte]uint64
}

func newSealer(secret []byte) *sealer {
	key := make([]byte, 32)
	_, _ = io.ReadFull(hkdf.New(sha256.New, secret, nil, []byte(infoLabel)), key)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return &sealer{aead: aead, count: map[byte]uint64{}}
}

// agreedSealer makes the sealer of one exchange: the key comes from the
// X25519 agreement of the two one-time keys and from the code's secret,
// salted with both public halves, opener's first. A new exchange has new
// one-time keys, so a counter never repeats under one key.
func agreedSealer(secret []byte, mine *ecdh.PrivateKey, theirs, opener, listener []byte) (*sealer, error) {
	pub, err := ecdh.X25519().NewPublicKey(theirs)
	if err != nil {
		return nil, errors.New("the other side's key share is not one")
	}
	shared, err := mine.ECDH(pub)
	if err != nil {
		return nil, errors.New("the other side's key share is not one")
	}
	key := make([]byte, 32)
	salt := append(append([]byte{}, opener...), listener...)
	_, _ = io.ReadFull(hkdf.New(sha256.New, append(shared, secret...), salt, []byte(infoAgreed)), key)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	return &sealer{aead: aead, count: map[byte]uint64{}}, nil
}

// A key share travels in the clear, framed like every message: the length,
// then the 32 bytes.
func writeShare(w io.Writer, share []byte) error {
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(share)))
	_, err := w.Write(append(hdr[:], share...))
	return err
}

func readShare(r io.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if binary.BigEndian.Uint16(hdr[:]) != keyShareBytes {
		return nil, errors.New("the exchange did not start with a key share; the other device runs a version before 3.0.15")
	}
	share := make([]byte, keyShareBytes)
	if _, err := io.ReadFull(r, share); err != nil {
		return nil, err
	}
	return share, nil
}

func (s *sealer) nonce(dir byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := make([]byte, 12)
	n[0] = dir
	binary.BigEndian.PutUint64(n[4:], s.count[dir])
	s.count[dir]++
	return n
}

func (s *sealer) write(w io.Writer, dir byte, m *message) error {
	body, err := identity.Marshal(m)
	if err != nil {
		return err
	}
	ct := s.aead.Seal(nil, s.nonce(dir), body, []byte{dir})
	if len(ct) > maxMessage {
		return errors.New("pairing message too large")
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(ct)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(ct)
	return err
}

func (s *sealer) read(r io.Reader, dir byte) (*message, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	ct := make([]byte, binary.BigEndian.Uint16(hdr[:]))
	if _, err := io.ReadFull(r, ct); err != nil {
		return nil, err
	}
	body, err := s.aead.Open(nil, s.nonce(dir), ct, []byte{dir})
	if err != nil {
		return nil, errors.New("a message did not open under the code")
	}
	var m message
	if err := identity.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// localAddrs lists the addresses another device might reach this one at:
// every unicast address of an interface that is up, except loopback and
// link-local ones.
func localAddrs(port int) []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.IsLoopback() || ipn.IP.IsLinkLocalUnicast() || ipn.IP.IsMulticast() {
				continue
			}
			out = append(out, net.JoinHostPort(ipn.IP.String(), fmt.Sprint(port)))
		}
	}
	return out
}
