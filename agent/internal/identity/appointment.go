package identity

import (
	"errors"
	"fmt"
	"time"
)

// The two domains of a seat that ends (RFC 0007). The member signs an
// appointment under the first and the issuer signs a seat under the
// second, and neither is the domain of a certificate the member signs:
// an issuer's signature can never be read as the member's, on a
// certificate or on an appointment.
const (
	domainAppointment = "issuer-appointment"
	domainSeatCert    = "seat-certificate"
)

// MaxSeatHours is the longest a seat that ends may last, whatever its
// appointment says.
const MaxSeatHours = 7 * 24

// Appointment is the member's word that a key may sign seats: each for at
// most SeatHours, and none that ends after EndsAt when that is set. It
// has a serial of the member's, as a certificate has, so that a
// revocation names it.
type Appointment struct {
	Network   string    `cbor:"network"`
	Member    Key       `cbor:"member"`
	Issuer    Key       `cbor:"issuer"`
	Serial    uint64    `cbor:"serial"`
	IssuedAt  time.Time `cbor:"issued_at"`
	SeatHours uint32    `cbor:"seat_hours"`
	EndsAt    time.Time `cbor:"ends_at,omitzero"`
}

// SignedAppointment is an appointment with the member's signature.
type SignedAppointment struct {
	Appointment Appointment `cbor:"appointment"`
	Signature   []byte      `cbor:"signature"`
}

func (a Appointment) check() error {
	if a.Network == "" || a.Member.IsZero() || a.Issuer.IsZero() {
		return errors.New("appointment: network, member and issuer are required")
	}
	if a.Issuer == a.Member {
		return errors.New("appointment: the issuer is the member's own key")
	}
	if a.Serial == 0 {
		return errors.New("appointment: it has no serial, and a revocation could not name it")
	}
	if a.IssuedAt.IsZero() {
		return errors.New("appointment: issued_at is unset")
	}
	if a.SeatHours == 0 || a.SeatHours > MaxSeatHours {
		return fmt.Errorf("appointment: a seat lasts 1 to %d hours", MaxSeatHours)
	}
	if !a.EndsAt.IsZero() && !a.EndsAt.After(a.IssuedAt) {
		return errors.New("appointment: it ends before it begins")
	}
	return nil
}

// Appoint signs an appointment with the member's seed. The seed is used
// once and not retained.
func Appoint(seed Seed, a Appointment) (*SignedAppointment, error) {
	a.Member = seed.MemberKey()
	a.IssuedAt = a.IssuedAt.UTC().Truncate(time.Second)
	if !a.EndsAt.IsZero() {
		a.EndsAt = a.EndsAt.UTC().Truncate(time.Second)
	}
	if err := a.check(); err != nil {
		return nil, err
	}
	body, err := Marshal(a)
	if err != nil {
		return nil, err
	}
	return &SignedAppointment{Appointment: a, Signature: signMessage(seed.SigningKey(), domainAppointment, body)}, nil
}

// Verify checks the member's signature and the appointment's shape.
func (s *SignedAppointment) Verify() error {
	if err := s.Appointment.check(); err != nil {
		return err
	}
	body, err := Marshal(s.Appointment)
	if err != nil {
		return err
	}
	return verifyMessage(s.Appointment.Member, domainAppointment, body, s.Signature)
}

// Encode is the wire and at-rest form.
func (s *SignedAppointment) Encode() ([]byte, error) { return Marshal(s) }

// DecodeAppointment parses and verifies an appointment.
func DecodeAppointment(b []byte) (*SignedAppointment, error) {
	var s SignedAppointment
	if err := Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("appointment: %w", err)
	}
	if err := s.Verify(); err != nil {
		return nil, err
	}
	return &s, nil
}

// IssueSeat is what an issuer does: it signs a seat for a device key,
// from now and for life, which is cut to what the appointment allows. It
// signs nothing that Verify would not take.
func IssueSeat(issuer *DeviceKey, ap *SignedAppointment, device Key, now time.Time, life time.Duration) (*SignedCertificate, error) {
	if ap == nil {
		return nil, errors.New("seat: no appointment")
	}
	if err := ap.Verify(); err != nil {
		return nil, err
	}
	a := ap.Appointment
	if issuer.ID() != a.Issuer {
		return nil, errors.New("seat: the appointment names another issuer")
	}
	now = now.UTC().Truncate(time.Second)
	if most := time.Duration(a.SeatHours) * time.Hour; life <= 0 || life > most {
		life = most
	}
	ends := now.Add(life)
	if !a.EndsAt.IsZero() && ends.After(a.EndsAt) {
		ends = a.EndsAt
	}
	if !ends.After(now) {
		return nil, errors.New("seat: the appointment has ended")
	}
	c := Certificate{Network: a.Network, Device: device, Member: a.Member, Roles: []string{RoleSeat}, IssuedAt: now, Issuer: a.Issuer, EndsAt: ends}
	body, err := Marshal(c)
	if err != nil {
		return nil, err
	}
	sc := &SignedCertificate{Certificate: c, Signature: signMessage(issuer.priv, domainSeatCert, body), Appointment: ap}
	if err := sc.Verify(); err != nil {
		return nil, err
	}
	return sc, nil
}

// verifySeat is the rule for a certificate that carries an appointment.
// From here the signature is an issuer's, and an issuer's signature is
// good for a seat and for nothing else: one role, an end no later than
// the appointment allows, no serial of the member's, and a device key
// that is neither the issuer's nor the member's. The caller has checked
// the certificate's shape.
func (s *SignedCertificate) verifySeat() error {
	if err := s.Appointment.Verify(); err != nil {
		return err
	}
	c, a := s.Certificate, s.Appointment.Appointment
	if len(c.Roles) != 1 || c.Roles[0] != RoleSeat {
		return errors.New("certificate: an issuer signs a seat and nothing else")
	}
	if c.Issuer != a.Issuer {
		return errors.New("certificate: it is not signed by the issuer of its appointment")
	}
	if c.Network != a.Network || c.Member != a.Member {
		return errors.New("certificate: its appointment is another member's or another network's")
	}
	if c.Device == a.Issuer || c.Device == a.Member {
		return errors.New("certificate: the device key is the issuer's or the member's")
	}
	if c.Serial != 0 {
		return errors.New("certificate: a seat that ends has no serial of the member's")
	}
	if c.EndsAt.IsZero() || !c.EndsAt.After(c.IssuedAt) {
		return errors.New("certificate: a seat an issuer signed has an end after its beginning")
	}
	if c.EndsAt.Sub(c.IssuedAt) > time.Duration(a.SeatHours)*time.Hour {
		return fmt.Errorf("certificate: it lasts longer than the %d hours its appointment allows", a.SeatHours)
	}
	if c.IssuedAt.Before(a.IssuedAt) {
		return errors.New("certificate: it is older than its appointment")
	}
	if !a.EndsAt.IsZero() && c.EndsAt.After(a.EndsAt) {
		return errors.New("certificate: it ends after its appointment")
	}
	body, err := Marshal(c)
	if err != nil {
		return err
	}
	return verifyMessage(a.Issuer, domainSeatCert, body, s.Signature)
}

const domainSeatsEnded = "seats-ended"

// SeatsEnded is the member's word that every seat it made before a moment
// is ended (RFC 0007): a seat the member signed itself by its own date,
// and a seat an issuer signed by the date of its appointment, so that one
// record ends every issuer appointed before and every seat under them. It
// touches no other device: a laptop, a storage node and a hub end by a
// revocation and by nothing else. A device keeps one for a member, the
// one that names the latest moment.
type SeatsEnded struct {
	Network string    `cbor:"network"`
	Member  Key       `cbor:"member"`
	Before  time.Time `cbor:"before"`
}

// SignedSeatsEnded is that record with the member's signature.
type SignedSeatsEnded struct {
	SeatsEnded SeatsEnded `cbor:"seats_ended"`
	Signature  []byte     `cbor:"signature"`
}

// EndSeats signs the record with the member's seed.
func EndSeats(seed Seed, e SeatsEnded) (*SignedSeatsEnded, error) {
	if e.Network == "" || e.Before.IsZero() {
		return nil, errors.New("seats ended: network and moment are required")
	}
	e.Member = seed.MemberKey()
	e.Before = e.Before.UTC().Truncate(time.Second)
	body, err := Marshal(e)
	if err != nil {
		return nil, err
	}
	return &SignedSeatsEnded{SeatsEnded: e, Signature: signMessage(seed.SigningKey(), domainSeatsEnded, body)}, nil
}

// Verify checks the member's signature.
func (s *SignedSeatsEnded) Verify() error {
	e := s.SeatsEnded
	if e.Network == "" || e.Member.IsZero() || e.Before.IsZero() {
		return errors.New("seats ended: network, member and moment are required")
	}
	body, err := Marshal(e)
	if err != nil {
		return err
	}
	return verifyMessage(e.Member, domainSeatsEnded, body, s.Signature)
}

// Covers reports whether the record ends the certificate: a seat of the
// member on the network that was made before the moment, by its own date
// or by its appointment's.
func (s *SignedSeatsEnded) Covers(c *SignedCertificate) bool {
	e, cc := s.SeatsEnded, c.Certificate
	if !c.Seat() || e.Network != cc.Network || e.Member != cc.Member {
		return false
	}
	return MadeAt(c).Before(e.Before)
}

// MadeAt is the moment a seat counts as made for SeatsEnded: its own
// date, or its appointment's when an issuer signed it.
func MadeAt(c *SignedCertificate) time.Time {
	if c.Appointment != nil {
		return c.Appointment.Appointment.IssuedAt
	}
	return c.Certificate.IssuedAt
}

// Encode is the wire and at-rest form.
func (s *SignedSeatsEnded) Encode() ([]byte, error) { return Marshal(s) }

// DecodeSeatsEnded parses and verifies the record.
func DecodeSeatsEnded(b []byte) (*SignedSeatsEnded, error) {
	var s SignedSeatsEnded
	if err := Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("seats ended: %w", err)
	}
	if err := s.Verify(); err != nil {
		return nil, err
	}
	return &s, nil
}
