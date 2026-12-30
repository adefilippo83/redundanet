package issuer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Seat is what an issuer answered: the certificate for the asking
// device's key, and the devices that keep the buckets it is lent with.
type Seat struct {
	Certificate *identity.SignedCertificate
	Keepers     []identity.Key
}

// ErrRefused is in the error of a question the issuer answered with a
// refusal, which asking again in a moment does not change.
var ErrRefused = errors.New("the issuer refused")

// Ask asks the issuer at addr for a seat for dev's key. The issuer is
// held to the key it was appointed with, before anything is sent: a
// device talks to the issuer it was told of and to no other. token is
// what says who asks, where the issuer wants one. What is answered is
// held to the one rule of a seat that ends, to the asking key, to that
// issuer and to the moment: an issuer cannot answer anything else.
func Ask(ctx context.Context, addr string, issuerKey identity.Key, dev *identity.DeviceKey, token []byte, now time.Time) (*Seat, error) {
	if issuerKey.IsZero() || dev == nil {
		return nil, errors.New("issuer: no issuer key or no device key")
	}
	if dev.ID() == issuerKey {
		return nil, errors.New("issuer: a device does not ask with the issuer's own key")
	}
	mine, err := leaf(dev)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, exchangeTime)
	defer cancel()
	conf := &tls.Config{
		Certificates:       []tls.Certificate{mine},
		NextProtos:         []string{ALPN},
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // chain validation is replaced by the pin below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			k, err := keyOf(raw)
			if err != nil {
				return err
			}
			if k != issuerKey {
				return fmt.Errorf("the address answered with the key %s, and the issuer is %s", k.Short(), issuerKey.Short())
			}
			return nil
		},
		SessionTicketsDisabled: true,
	}
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: handshakeTime}, Config: conf}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("issuer: %w", err)
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	if err := writeMsg(c, &question{V: protoVersion, Token: token}); err != nil {
		return nil, fmt.Errorf("issuer: %w", err)
	}
	var a answer
	if err := readMsg(c, &a); err != nil {
		return nil, fmt.Errorf("issuer: no answer: %w", err)
	}
	if a.Refused != "" {
		return nil, fmt.Errorf("%w: %s", ErrRefused, clean(a.Refused))
	}
	return held(&a, issuerKey, dev.ID(), now)
}

// held holds an answer to what an issuer may answer.
func held(a *answer, issuerKey, device identity.Key, now time.Time) (*Seat, error) {
	sc := a.Certificate
	if sc == nil {
		return nil, errors.New("issuer: the answer has no certificate")
	}
	if err := sc.Verify(); err != nil {
		return nil, errors.New("issuer: the certificate it answered does not verify")
	}
	switch c := sc.Certificate; {
	case !sc.Ends() || !sc.Seat():
		return nil, errors.New("issuer: it answered a certificate that is no seat that ends")
	case c.Device != device:
		return nil, errors.New("issuer: it answered a certificate for another key")
	case c.Issuer != issuerKey:
		return nil, errors.New("issuer: it answered a certificate another issuer signed")
	case sc.Ended(now):
		return nil, errors.New("issuer: it answered a seat that has ended already: its clock or this device's is wrong")
	}
	if len(a.Keepers) == 0 || len(a.Keepers) > maxKeepers {
		return nil, errors.New("issuer: the answer names no device that keeps the buckets")
	}
	seen := map[identity.Key]bool{}
	for _, k := range a.Keepers {
		if k.IsZero() || k == device || k == issuerKey || seen[k] {
			return nil, errors.New("issuer: the answer names a device that keeps no bucket")
		}
		seen[k] = true
	}
	return &Seat{Certificate: sc, Keepers: a.Keepers}, nil
}

// maxKeepers bounds the devices an answer names.
const maxKeepers = 16

// clean is a refusal as it is shown: what an issuer says is text from
// another program, so it is cut short and held to plain letters.
func clean(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if len(out) == 200 {
			break
		}
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		out = append(out, r)
	}
	return string(out)
}
