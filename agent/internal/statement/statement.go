// Package statement is what a device signs about itself for a hub that
// asks for it: so far, the outcome of each restore test. A statement is a
// record under a domain of its own, signed with the device's key, and it
// travels with the device's certificate, as a delete token does. Whoever
// holds the network's manifest can check that a device of a listed member
// made it; nobody has to take a hub's word for what a device said.
//
// A statement carries counts, sizes and times. It carries no path, no file
// or folder name and no storage index.
package statement

import (
	"errors"
	"fmt"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Version is the version of the statements this program signs and reads.
const Version = 1

// KindRestoreTest names the statement of a restore test. A kind's name is
// also the domain its statements are signed under.
const KindRestoreTest = "restore-test"

// kinds is every kind this program reads.
var kinds = map[string]bool{KindRestoreTest: true}

// Head is what every statement begins with, whatever its kind.
type Head struct {
	V       int          `cbor:"v"`
	Network string       `cbor:"network"`
	Member  identity.Key `cbor:"member"`
	Device  identity.Key `cbor:"device"`
	// Seq is a number the device keeps for the kind, one higher with each
	// statement: a number missing between two is a statement the reader
	// never had.
	Seq uint64 `cbor:"seq"`
	// At is when the statement was signed, to the second.
	At time.Time `cbor:"at"`
}

// RestoreTest is what a device says of one restore test: how much it set
// out to read back from its newest snapshot, how much came back intact,
// and how much of that it could compare with a source that had not
// changed. The cycle fields say how far the tests have walked through the
// device's data; they are absent from a device whose test does not walk.
type RestoreTest struct {
	Head
	SnapshotAt time.Time `cbor:"snapshot_at"` // when the newest snapshot read from was made
	Sets       int       `cbor:"sets"`        // the device's backup sets
	SetsTested int       `cbor:"sets_tested"` // how many of them this test read from
	Files      int64     `cbor:"files"`       // what the snapshots read from hold
	Bytes      int64     `cbor:"bytes"`
	Sampled    int       `cbor:"sampled"`    // files the test set out to read
	Read       int       `cbor:"read"`       // files read back, every block checked against the file's capability
	ReadBytes  int64     `cbor:"read_bytes"` // their size
	Compared   int       `cbor:"compared"`   // files that also equal, byte for byte, an unchanged source
	Failed     int       `cbor:"failed"`     // files that did not read back, or differ from an unchanged source

	CycleSince time.Time `cbor:"cycle_since,omitzero"`  // when the present walk began
	CycleFiles int64     `cbor:"cycle_files,omitempty"` // files of the present snapshots read back since then
	CycleBytes int64     `cbor:"cycle_bytes,omitempty"`
	CycleDays  int       `cbor:"cycle_days,omitempty"` // the days within which a walk is meant to end
}

// Signed is a statement as it travels and is kept: the bytes that were
// signed, the device's signature over them under the kind's domain, and
// the certificate that ties the device to its member.
type Signed struct {
	Kind        string                     `cbor:"kind"`
	Body        []byte                     `cbor:"body"`
	Signature   []byte                     `cbor:"signature"`
	Certificate identity.SignedCertificate `cbor:"certificate"`
}

// SignRestoreTest signs a restore test's statement. The network, the two
// keys and the version are the certificate's and this program's; the
// number and the time are the caller's to set.
func SignRestoreTest(dev *identity.DeviceKey, cert *identity.SignedCertificate, st RestoreTest) (*Signed, error) {
	if cert == nil || cert.Certificate.Device != dev.ID() {
		return nil, errors.New("statement: the certificate is not this device's")
	}
	if st.Seq == 0 {
		return nil, errors.New("statement: a statement's number starts at one")
	}
	st.V, st.Network, st.Member, st.Device = Version, cert.Certificate.Network, cert.Certificate.Member, dev.ID()
	st.At, st.SnapshotAt = st.At.UTC().Truncate(time.Second), st.SnapshotAt.UTC().Truncate(time.Second)
	if !st.CycleSince.IsZero() {
		st.CycleSince = st.CycleSince.UTC().Truncate(time.Second)
	}
	body, err := identity.Marshal(st)
	if err != nil {
		return nil, err
	}
	return &Signed{Kind: KindRestoreTest, Body: body, Signature: dev.Sign(KindRestoreTest, body), Certificate: *cert}, nil
}

// Encode is the statement as it is sent and kept.
func (s *Signed) Encode() ([]byte, error) { return identity.Marshal(s) }

// Decode reads a statement as it was sent. It checks nothing: Verify does.
func Decode(b []byte) (*Signed, error) {
	var s Signed
	if err := identity.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("statement: %w", err)
	}
	return &s, nil
}

// Verify checks a statement for a network: the kind is one this program
// reads, the certificate is the member's own for this network, the
// statement names that network, member and device, and the signature is
// the device's over the bytes as they are. It answers the statement's
// head. Whether the member is in the manifest, and the device not
// revoked, is the caller's to check against the manifest it trusts.
func (s *Signed) Verify(network string) (*Head, error) {
	if !kinds[s.Kind] {
		return nil, fmt.Errorf("statement: a kind this program does not read: %q", s.Kind)
	}
	if err := s.Certificate.Verify(); err != nil {
		return nil, fmt.Errorf("statement: certificate: %w", err)
	}
	c := s.Certificate.Certificate
	if c.Network != network {
		return nil, fmt.Errorf("statement: for network %q", c.Network)
	}
	if err := identity.VerifyDevice(c.Device, s.Kind, s.Body, s.Signature); err != nil {
		return nil, fmt.Errorf("statement: signature: %w", err)
	}
	var h *Head
	switch s.Kind {
	case KindRestoreTest:
		st, err := s.RestoreTest()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	}
	if h.V != Version {
		return nil, fmt.Errorf("statement: version %d, and this program reads version %d", h.V, Version)
	}
	if h.Network != c.Network || h.Member != c.Member || h.Device != c.Device {
		return nil, errors.New("statement: it does not name the network, the member and the device of its certificate")
	}
	if h.Seq == 0 {
		return nil, errors.New("statement: a statement's number starts at one")
	}
	return h, nil
}

// RestoreTest reads the body of a restore test's statement, strictly: a
// field this version does not have is an error, not something passed over.
func (s *Signed) RestoreTest() (*RestoreTest, error) {
	if s.Kind != KindRestoreTest {
		return nil, fmt.Errorf("statement: %q is not a restore test", s.Kind)
	}
	var st RestoreTest
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: restore test: %w", err)
	}
	return &st, nil
}
