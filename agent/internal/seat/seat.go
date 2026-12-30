// Package seat is the seats of RFC 0005: an identity of the member made
// ahead for a device that will come later, and the book in which the
// device that made the seats keeps them.
//
// A seat is three things: a device key, a certificate that the member's
// signing key signed and whose one role is `seat`, and the key of the
// device that made it, which keeps its buckets. The member secret is not
// among them, and nothing made from it.
//
// A seat is made with the phrase and with nothing else (Make takes the
// seed), and it is ended for good with the phrase and with nothing else
// (a revocation is the member's signature). In between it is lent and
// ended without the phrase, by the book.
package seat

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Seat is what makes a device be a seat.
type Seat struct {
	// DeviceSeed is the seat's device key, as an identity file has one.
	DeviceSeed []byte
	// Certificate is the member's signature on that key, with the one
	// role identity.RoleSeat.
	Certificate identity.SignedCertificate
	// Keeper is the device that made the seat. It keeps the seat's
	// buckets, and is the one device a seat asks.
	Keeper identity.Key
}

// The text of a seat is what is written by `seats lend` and read by
// `identity take`: a prefix and base64url of the record below, with four
// bytes after it that say the record is whole. It has a version and is
// decoded strictly: a new field is a new version.
//
// The four bytes are no signature. The key of the keeping device is
// signed by nobody, and need not be: whoever can change a seat's text
// holds the seat. They are there for a text that was cut or mistyped on
// its way, which would otherwise be a seat that asks a device that is not
// there.
const (
	textPrefix  = "rn3:seat:"
	textVersion = 1
	// textMax bounds what is read as a seat's text. One is about 450
	// bytes.
	textMax = 2048
	// textSum is the bytes of the sum, and textDomain what it is taken
	// under.
	textSum    = 4
	textDomain = "redundanet/3/seat/text"
)

// sum is the four bytes after a seat's record.
func sum(record []byte) []byte {
	h := sha256.New()
	h.Write([]byte(textDomain))
	h.Write(record)
	return h.Sum(nil)[:textSum]
}

type text struct {
	V           int                        `cbor:"v"`
	DeviceSeed  []byte                     `cbor:"device_seed"`
	Certificate identity.SignedCertificate `cbor:"certificate"`
	Keeper      identity.Key               `cbor:"keeper"`
}

var textEnc = base64.RawURLEncoding

// Make makes a seat of the member whose seed this is, kept by keeper. The
// seed is used once and not retained.
func Make(seed identity.Seed, network string, keeper identity.Key, serial uint64, now time.Time) (*Seat, error) {
	if keeper.IsZero() {
		return nil, errors.New("seat: the device that keeps it is not named")
	}
	dev, err := identity.NewDeviceKey()
	if err != nil {
		return nil, err
	}
	sc, err := identity.Issue(seed, identity.Certificate{Network: network, Device: dev.ID(), Roles: []string{identity.RoleSeat}, IssuedAt: now, Serial: serial})
	if err != nil {
		return nil, err
	}
	s := &Seat{DeviceSeed: dev.Seed(), Certificate: *sc, Keeper: keeper}
	if err := s.check(); err != nil {
		return nil, err
	}
	return s, nil
}

// Device is the seat's device key, by which it is named.
func (s *Seat) Device() identity.Key { return s.Certificate.Certificate.Device }

// Member is the member whose seat it is.
func (s *Seat) Member() identity.Key { return s.Certificate.Certificate.Member }

// Network is the network it is a seat of.
func (s *Seat) Network() string { return s.Certificate.Certificate.Network }

// check holds a seat to what it is. Nothing of the seat is in an error.
func (s *Seat) check() error {
	if err := s.Certificate.Verify(); err != nil {
		return errors.New("its certificate does not verify")
	}
	if !s.Certificate.Seat() {
		return errors.New("its certificate is not a seat's")
	}
	dev, err := identity.DeviceKeyFromSeed(s.DeviceSeed)
	if err != nil {
		return errors.New("its device key does not read")
	}
	if dev.ID() != s.Device() {
		return errors.New("its certificate is for another device key")
	}
	if s.Keeper.IsZero() {
		return errors.New("it names no device that keeps it")
	}
	if s.Keeper == s.Device() {
		return errors.New("it names itself as the device that keeps it")
	}
	return nil
}

// Text is the seat as one line of text. Whoever holds the line is the
// seat: it goes to an output or a file, never to a command line or a log.
func (s *Seat) Text() (string, error) {
	if err := s.check(); err != nil {
		return "", fmt.Errorf("seat: %w", err)
	}
	if s.Certificate.Ends() {
		return "", errors.New("seat: " + endsNoText)
	}
	b, err := identity.Marshal(&text{V: textVersion, DeviceSeed: s.DeviceSeed, Certificate: s.Certificate, Keeper: s.Keeper})
	if err != nil {
		return "", err
	}
	return textPrefix + textEnc.EncodeToString(append(b, sum(b)...)), nil
}

// IsText reports whether a line begins as a seat's text does, for a file
// that holds seats among other lines.
func IsText(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), textPrefix) }

// Parse reads a seat's text. An error says what is wrong and repeats
// nothing of the text.
func Parse(line string) (*Seat, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, textPrefix) {
		// The prefix is not said: a line that holds it anywhere, in a log
		// or an error, is then a seat's text and nothing else.
		return nil, errors.New("not a seat: the text does not begin as a seat's does")
	}
	if len(line) > textMax {
		return nil, errors.New("not a seat: the text is too long")
	}
	const cut = "not a seat: the text is cut or changed"
	b, err := textEnc.DecodeString(strings.TrimPrefix(line, textPrefix))
	if err != nil || len(b) <= textSum {
		return nil, errors.New(cut)
	}
	b, said := b[:len(b)-textSum], b[len(b)-textSum:]
	if !bytes.Equal(sum(b), said) {
		return nil, errors.New(cut)
	}
	// The version first, by itself: a text of a later version says so,
	// and not that a field is unknown.
	var v struct {
		V int `cbor:"v"`
	}
	if err := identity.UnmarshalLenient(b, &v); err != nil {
		return nil, errors.New(cut)
	}
	if v.V != textVersion {
		return nil, fmt.Errorf("a seat's text of version %d, and this agent reads version %d: the seat was made by a later agent", v.V, textVersion)
	}
	var t text
	if err := identity.Unmarshal(b, &t); err != nil {
		return nil, errors.New("not a seat: the text is not one this agent writes")
	}
	s := &Seat{DeviceSeed: t.DeviceSeed, Certificate: t.Certificate, Keeper: t.Keeper}
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("not a seat: %w", err)
	}
	if s.Certificate.Ends() {
		return nil, errors.New("not a seat: " + endsNoText)
	}
	return s, nil
}

// endsNoText is why a seat that ends (RFC 0007) is no text: version 1 of
// the text is a seat the member signed, and an agent from before reads
// it as that. A seat that ends is asked of its issuer by the device that
// runs on it, with a key that never leaves the device.
const endsNoText = "a seat that ends is asked of its issuer, and is not a text to hand over"

// Asked is the seat a device was given by an issuer (RFC 0007): the key
// the device made and proved, the certificate the issuer signed for it,
// and the device that keeps its buckets, as the issuer named it. It is
// held to what a seat is, and to being one that ends.
func Asked(dev *identity.DeviceKey, sc *identity.SignedCertificate, keeper identity.Key) (*Seat, error) {
	if dev == nil || sc == nil {
		return nil, errors.New("seat: no key or no certificate")
	}
	s := &Seat{DeviceSeed: dev.Seed(), Certificate: *sc, Keeper: keeper}
	if err := s.check(); err != nil {
		return nil, fmt.Errorf("seat: %w", err)
	}
	if !sc.Ends() {
		return nil, errors.New("seat: an issuer gives a seat that ends, and this one does not")
	}
	return s, nil
}

// ParseAll reads the seats of a file: a seat's text on a line each. Empty
// lines are passed over, and any other line is an error that names the
// line by its number.
func ParseAll(b []byte) ([]*Seat, error) {
	var out []*Seat
	seen := map[identity.Key]bool{}
	for i, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		s, err := Parse(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if seen[s.Device()] {
			continue
		}
		seen[s.Device()] = true
		out = append(out, s)
	}
	return out, nil
}
