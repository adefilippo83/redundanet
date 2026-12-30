// Package issuer is the issuer of RFC 0007 as a process answers for it,
// and as a device asks it: one question, a seat for the key the asking
// device proved, and its answer.
//
// An issuer holds a key the member appointed to sign seats that end
// (internal/seat). It holds no secret of the member, has no identity on
// the network and no data directory, and connects to no storage server
// and no hub. It is the one thing of this program that may listen
// anywhere but on loopback and on the transport, so what reaches its
// port is held to little: a handshake that proves a key, a question
// bounded in size and in time, a bound on the questions of an address,
// and an answer in which nothing is a secret.
package issuer

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// ALPN is the protocol a connection to an issuer negotiates. It is not
// the transport's: an issuer is no device of the network, and a device
// that dialled one by mistake is told so by the handshake.
const ALPN = "redundanet-issuer/1"

// The question and its answer have a version and are decoded strictly:
// a new field is a new version.
const protoVersion = 1

// MaxMessage bounds a question and an answer on both ends. A question
// is a few bytes and a token; an answer is about 600 bytes.
const MaxMessage = 16 << 10

// The times an exchange is held to, on both ends: the handshake, and
// the whole of it. They are variables for the tests alone.
var (
	handshakeTime = 5 * time.Second
	exchangeTime  = 15 * time.Second
)

// question is what a device asks. It has no field for a key: the key to
// sign is the one of the leaf the device proved in the handshake. Token
// is what says who asks, where the issuer wants to be told (a cluster's
// token of the pod); empty where whoever reaches the port may ask.
type question struct {
	V     int    `cbor:"v"`
	Token []byte `cbor:"token,omitempty"`
}

// answer is what the issuer says: the certificate it signed, with its
// appointment, and the devices that keep the buckets its seats are lent
// with, the first of which appointed it; or why not. Nothing in it is a
// secret.
type answer struct {
	V           int                         `cbor:"v"`
	Refused     string                      `cbor:"refused,omitempty"`
	Certificate *identity.SignedCertificate `cbor:"certificate,omitempty"`
	Keepers     []identity.Key              `cbor:"keepers,omitempty"`
}

// writeMsg writes one record behind its length.
func writeMsg(w io.Writer, v any) error {
	b, err := identity.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxMessage {
		return errors.New("issuer: the record is too long")
	}
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], uint32(len(b)))
	_, err = w.Write(append(n[:], b...))
	return err
}

// readMsg reads one record, of at most MaxMessage bytes, strictly, and
// says so when it is of another version than this program's.
func readMsg(r io.Reader, v any) error {
	var n [4]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(n[:])
	if size == 0 || size > MaxMessage {
		return errors.New("issuer: the record is too long")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r, b); err != nil {
		return err
	}
	var ver struct {
		V int `cbor:"v"`
	}
	if err := identity.UnmarshalLenient(b, &ver); err != nil {
		return errors.New("issuer: the record does not read")
	}
	if ver.V != protoVersion {
		return fmt.Errorf("issuer: a record of version %d, and this program reads version %d", ver.V, protoVersion)
	}
	if err := identity.Unmarshal(b, v); err != nil {
		return errors.New("issuer: the record is not one this program writes")
	}
	return nil
}

// leaf is the X.509 leaf an end presents: self-signed by its own key,
// as the transport's is, and with nothing else in it. What it says is
// the key, and the handshake is the proof that the end holds it.
func leaf(key *identity.DeviceKey) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: key.ID().String()},
		// No validity window matters: verification never looks at it.
		NotBefore:             time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Private().Public(), key.Private())
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key.Private()}, nil
}

// keyOf is the key an end presented: one leaf, self-signed by an
// Ed25519 key. That the end holds the key is the handshake's word.
func keyOf(raw [][]byte) (identity.Key, error) {
	if len(raw) != 1 {
		return identity.Key{}, fmt.Errorf("the other end presented %d certificates, want 1", len(raw))
	}
	c, err := x509.ParseCertificate(raw[0])
	if err != nil {
		return identity.Key{}, err
	}
	pub, ok := c.PublicKey.(ed25519.PublicKey)
	if !ok {
		return identity.Key{}, errors.New("the other end's key is not Ed25519")
	}
	if err := c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature); err != nil {
		return identity.Key{}, fmt.Errorf("the leaf is not self-signed: %w", err)
	}
	return identity.KeyOf(pub), nil
}

// keyOfState is keyOf for a finished handshake.
func keyOfState(cs tls.ConnectionState) (identity.Key, error) {
	raw := make([][]byte, 0, len(cs.PeerCertificates))
	for _, c := range cs.PeerCertificates {
		raw = append(raw, c.Raw)
	}
	return keyOf(raw)
}
