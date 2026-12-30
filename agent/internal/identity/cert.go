package identity

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Roles a device certificate can carry.
const (
	RoleClient  = "client"
	RoleStorage = "storage"
	RoleHub     = "hub"
	// RoleSeat is the one role of a seat (RFC 0005): an identity of the
	// member made ahead for a device that will come later, which holds no
	// key of the member. A storage server, a hub and a device of the
	// member each hold a seat to a short list of what it may ask, by this
	// role: what is not on the list is refused to it. An agent from before
	// the role refuses the certificate whole, as it does any role it does
	// not know.
	RoleSeat = "seat"
	// RoleKeyless is the second role of a storage node that holds no key
	// of its member (RFC 0006): its identity has no member secret, and it
	// stores and repairs for the network and does nothing else. It goes
	// with RoleStorage and with no other role. What decides for an agent
	// that knows the role is not this word but RoleClient (Keyless): a
	// device is a device of its member's backups only when its
	// certificate has RoleClient. The word is for an agent from before,
	// which takes a certificate with RoleStorage alone for a whole device
	// of its member and refuses one with a role it does not know.
	RoleKeyless = "keyless"
)

const domainDeviceCert = "device-certificate"

// Certificate binds a device key to a member key for one network. The
// member signing key signs it; it has no validity window, so a node without
// a real-time clock cannot fail it, and it ends by revocation.
//
// The one certificate that ends is a seat's that an issuer signed (RFC
// 0007): it names its issuer and its end, and is signed by the issuer's
// key and not by the member's. Both fields are left out of every other
// certificate, which is then byte for byte what it was before there were
// such seats.
type Certificate struct {
	Network  string    `cbor:"network"`
	Device   Key       `cbor:"device"`
	Member   Key       `cbor:"member"`
	Roles    []string  `cbor:"roles"`
	IssuedAt time.Time `cbor:"issued_at"`
	Serial   uint64    `cbor:"serial"` // increases per device certified by this member, so a revocation names one certificate
	Issuer   Key       `cbor:"issuer,omitzero"`
	EndsAt   time.Time `cbor:"ends_at,omitzero"`
}

// SignedCertificate is a certificate with the member's signature, or,
// where it carries an appointment, with the signature of the issuer the
// appointment names. An agent from before the appointment reads neither
// such a certificate nor anything that carries one: a signed record is
// decoded strictly.
type SignedCertificate struct {
	Certificate Certificate        `cbor:"certificate"`
	Signature   []byte             `cbor:"signature"`
	Appointment *SignedAppointment `cbor:"appointment,omitempty"`
}

// Issue certifies a device with the member's seed. The seed is used once and
// not retained.
func Issue(seed Seed, c Certificate) (*SignedCertificate, error) {
	if err := c.check(); err != nil {
		return nil, err
	}
	if !c.Issuer.IsZero() || !c.EndsAt.IsZero() {
		return nil, errors.New("certificate: the member signs no certificate that ends")
	}
	c.Member = seed.MemberKey()
	c.IssuedAt = c.IssuedAt.UTC().Truncate(time.Second)
	body, err := Marshal(c)
	if err != nil {
		return nil, err
	}
	priv := seed.SigningKey()
	return &SignedCertificate{Certificate: c, Signature: signMessage(priv, domainDeviceCert, body)}, nil
}

func (c Certificate) check() error {
	if c.Network == "" {
		return errors.New("certificate: network is empty")
	}
	if c.Device.IsZero() {
		return errors.New("certificate: device key is empty")
	}
	if len(c.Roles) == 0 {
		return errors.New("certificate: no roles")
	}
	for _, r := range c.Roles {
		if r != RoleClient && r != RoleStorage && r != RoleHub && r != RoleSeat && r != RoleKeyless {
			return fmt.Errorf("certificate: unknown role %q", r)
		}
	}
	// A seat is a seat and nothing more: a second role beside it would be
	// a way around the list a seat is held to.
	if slices.Contains(c.Roles, RoleSeat) && len(c.Roles) != 1 {
		return errors.New("certificate: a seat has no other role")
	}
	// A storage node that holds no key is that and nothing more: the word
	// beside the client role would say two things at once, and without
	// the storage role it would say nothing.
	if slices.Contains(c.Roles, RoleKeyless) && (len(c.Roles) != 2 || !slices.Contains(c.Roles, RoleStorage)) {
		return errors.New("certificate: the keyless role goes with the storage role and with no other")
	}
	if c.IssuedAt.IsZero() {
		return errors.New("certificate: issued_at is unset")
	}
	return nil
}

// Verify checks the signature and the certificate's shape: the member's
// signature, or for a seat that ends the member's on its appointment and
// the issuer's on the certificate (verifySeat). It is the one place that
// says whose a certificate is. It says nothing about whether the member is
// in the manifest, the device is revoked or the seat has ended; those are
// the membership package's questions. It looks at no clock, so that what a
// seat stored while it was good is read for as long as it is kept.
func (s *SignedCertificate) Verify() error {
	if err := s.Certificate.check(); err != nil {
		return err
	}
	if s.Certificate.Member.IsZero() {
		return errors.New("certificate: member key is empty")
	}
	if s.Appointment != nil {
		return s.verifySeat()
	}
	if !s.Certificate.Issuer.IsZero() || !s.Certificate.EndsAt.IsZero() {
		return errors.New("certificate: it names an issuer or an end, and carries no appointment")
	}
	body, err := Marshal(s.Certificate)
	if err != nil {
		return err
	}
	return verifyMessage(s.Certificate.Member, domainDeviceCert, body, s.Signature)
}

// HasRole reports whether the certificate grants a role.
func (s *SignedCertificate) HasRole(role string) bool {
	return slices.Contains(s.Certificate.Roles, role)
}

// Seat reports whether the certificate is a seat's.
func (s *SignedCertificate) Seat() bool { return s != nil && s.HasRole(RoleSeat) }

// Ends reports whether the certificate is one of a seat that ends: an
// issuer signed it, and it carries the appointment that says so.
func (s *SignedCertificate) Ends() bool { return s != nil && s.Appointment != nil }

// Ended reports whether a seat that ends has ended at t. Every other
// certificate has no end, and ends by revocation.
func (s *SignedCertificate) Ended(t time.Time) bool {
	return s.Ends() && !t.Before(s.Certificate.EndsAt)
}

// Keyless reports whether the certificate is one of a device that holds
// no key of its member and is no seat (RFC 0006): it has no client role.
// Such a device is a storage node and nothing else, and a storage
// server, a hub and a device of its member each hold it to a list by
// this. The rule is the client role and not the keyless one, so that a
// certificate cannot leave a word out and be given more.
func (s *SignedCertificate) Keyless() bool {
	return s != nil && !s.HasRole(RoleClient) && !s.HasRole(RoleSeat)
}

// Encode is the wire and at-rest form.
func (s *SignedCertificate) Encode() ([]byte, error) { return Marshal(s) }

// DecodeCertificate parses and verifies a certificate.
func DecodeCertificate(b []byte) (*SignedCertificate, error) {
	var s SignedCertificate
	if err := Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("certificate: %w", err)
	}
	if err := s.Verify(); err != nil {
		return nil, err
	}
	return &s, nil
}
