package seat

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// An issuer (RFC 0007) is a key that the member appointed to sign seats
// that end. It is three things: the key, the appointment that the
// member's signing key signed for it, and the key of the device that
// keeps the buckets its seats are lent with. The member secret is not
// among them, and nothing made from it.
//
// An issuer is appointed with the phrase and with nothing else (Appoint
// takes the seed), and it signs seats that end and nothing else: what
// its signature is good for is said in one place, the rule of
// identity.SignedCertificate.Verify.
type Issuer struct {
	// Seed is the issuer's key, as an identity file has a device's.
	Seed []byte
	// Appointment is the member's word that the key may sign seats.
	Appointment identity.SignedAppointment
	// Keeper is the device that appointed it and keeps the buckets.
	Keeper identity.Key
}

// The text of an issuer is what `seats appoint` writes and what the
// issuer reads from its file: a prefix and base64url of the record
// below, with four bytes after it that say the record is whole, as a
// seat's text has. It has a version and is decoded strictly: a new field
// is a new version. Whoever holds the text is the issuer.
const (
	issuerPrefix  = "rn3:issuer:"
	issuerVersion = 1
	// issuerMax bounds what is read as an issuer's text. One is about
	// 600 bytes.
	issuerMax    = 4096
	issuerDomain = "redundanet/3/issuer/text"
)

// DefaultSeatHours is how long a seat lasts under an appointment that
// was asked for no other length: a day.
const DefaultSeatHours = 24

type issuerText struct {
	V           int                        `cbor:"v"`
	Seed        []byte                     `cbor:"seed"`
	Appointment identity.SignedAppointment `cbor:"appointment"`
	Keeper      identity.Key               `cbor:"keeper"`
}

func issuerSum(record []byte) []byte {
	h := sha256.New()
	h.Write([]byte(issuerDomain))
	h.Write(record)
	return h.Sum(nil)[:textSum]
}

// Appoint makes an issuer of the member whose seed this is: a new key,
// and the member's appointment of it, for seats of at most hours. ends
// is the moment after which it signs nothing, or zero for none. The seed
// is used once and not retained.
func Appoint(seed identity.Seed, network string, keeper identity.Key, serial uint64, now time.Time, hours int, ends time.Time) (*Issuer, error) {
	if keeper.IsZero() {
		return nil, errors.New("issuer: the device that keeps the buckets is not named")
	}
	if hours < 1 || hours > identity.MaxSeatHours {
		return nil, fmt.Errorf("issuer: a seat lasts 1 to %d hours", identity.MaxSeatHours)
	}
	key, err := identity.NewDeviceKey()
	if err != nil {
		return nil, err
	}
	ap, err := identity.Appoint(seed, identity.Appointment{Network: network, Issuer: key.ID(), Serial: serial, IssuedAt: now, SeatHours: uint32(hours), EndsAt: ends})
	if err != nil {
		return nil, err
	}
	i := &Issuer{Seed: key.Seed(), Appointment: *ap, Keeper: keeper}
	if err := i.check(); err != nil {
		return nil, err
	}
	return i, nil
}

// Key is the issuer's public key, which a lending and a revocation name.
func (i *Issuer) Key() identity.Key { return i.Appointment.Appointment.Issuer }

// Member is the member that appointed it.
func (i *Issuer) Member() identity.Key { return i.Appointment.Appointment.Member }

// Network is the network its seats are of.
func (i *Issuer) Network() string { return i.Appointment.Appointment.Network }

// check holds an issuer to what it is. Nothing of it is in an error.
func (i *Issuer) check() error {
	if err := i.Appointment.Verify(); err != nil {
		return errors.New("its appointment does not verify")
	}
	key, err := identity.DeviceKeyFromSeed(i.Seed)
	if err != nil {
		return errors.New("its key does not read")
	}
	if key.ID() != i.Key() {
		return errors.New("its appointment is for another key")
	}
	if i.Keeper.IsZero() {
		return errors.New("it names no device that keeps the buckets")
	}
	if i.Keeper == i.Key() {
		return errors.New("it names itself as the device that keeps the buckets")
	}
	return nil
}

// Sign signs a seat for a device key: a certificate that ends, at most
// the appointment's hours from now. The key is one the device proved to
// whoever calls: the issuer signs no key it was only told of.
func (i *Issuer) Sign(device identity.Key, now time.Time) (*identity.SignedCertificate, error) {
	key, err := identity.DeviceKeyFromSeed(i.Seed)
	if err != nil {
		return nil, errors.New("issuer: its key does not read")
	}
	if device == i.Keeper {
		return nil, errors.New("issuer: the device that keeps the buckets takes no seat")
	}
	return identity.IssueSeat(key, &i.Appointment, device, now, 0)
}

// Text is the issuer as one line of text. Whoever holds the line signs
// seats: it goes to an output or a file, never to a command line or a
// log.
func (i *Issuer) Text() (string, error) {
	if err := i.check(); err != nil {
		return "", fmt.Errorf("issuer: %w", err)
	}
	b, err := identity.Marshal(&issuerText{V: issuerVersion, Seed: i.Seed, Appointment: i.Appointment, Keeper: i.Keeper})
	if err != nil {
		return "", err
	}
	return issuerPrefix + textEnc.EncodeToString(append(b, issuerSum(b)...)), nil
}

// IsIssuerText reports whether a line begins as an issuer's text does.
func IsIssuerText(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), issuerPrefix)
}

// ParseIssuer reads an issuer's text. An error says what is wrong and
// repeats nothing of the text.
func ParseIssuer(line string) (*Issuer, error) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, issuerPrefix) {
		return nil, errors.New("not an issuer: the text does not begin as an issuer's does")
	}
	if len(line) > issuerMax {
		return nil, errors.New("not an issuer: the text is too long")
	}
	const cut = "not an issuer: the text is cut or changed"
	b, err := textEnc.DecodeString(strings.TrimPrefix(line, issuerPrefix))
	if err != nil || len(b) <= textSum {
		return nil, errors.New(cut)
	}
	b, said := b[:len(b)-textSum], b[len(b)-textSum:]
	if !bytes.Equal(issuerSum(b), said) {
		return nil, errors.New(cut)
	}
	var v struct {
		V int `cbor:"v"`
	}
	if err := identity.UnmarshalLenient(b, &v); err != nil {
		return nil, errors.New(cut)
	}
	if v.V != issuerVersion {
		return nil, fmt.Errorf("an issuer's text of version %d, and this program reads version %d: the issuer was appointed by a later agent", v.V, issuerVersion)
	}
	var t issuerText
	if err := identity.Unmarshal(b, &t); err != nil {
		return nil, errors.New("not an issuer: the text is not one this program writes")
	}
	i := &Issuer{Seed: t.Seed, Appointment: t.Appointment, Keeper: t.Keeper}
	if err := i.check(); err != nil {
		return nil, fmt.Errorf("not an issuer: %w", err)
	}
	return i, nil
}

// ParseOneIssuer reads the issuer of a file: one line that is an
// issuer's text, and nothing else but empty lines.
func ParseOneIssuer(b []byte) (*Issuer, error) {
	var out *Issuer
	for n, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		i, err := ParseIssuer(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		if out != nil {
			return nil, errors.New("more than one issuer was given, and a process is one issuer")
		}
		out = i
	}
	if out == nil {
		return nil, errors.New("no issuer was given: an issuer is one line, as redundanet seats appoint writes it")
	}
	return out, nil
}
