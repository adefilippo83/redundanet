// Package enrol is a device's side of joining a network by invite. The
// administrator of a network gives a person an invite: one line of text
// with the network's descriptor and a one-time code. The person's device
// joins the network with the descriptor, and sends the hub a request to
// be admitted: its member key, its own key, its certificate and the code,
// signed with the device's key. The request does not admit anybody: the
// administrator sees it, compares the member's display code with the
// person, and lists the member in a manifest revision an operator signs.
//
// Where the request goes is not in the invite. It goes to the join
// address the network's signed manifest gives for its hub, so an invite
// cannot send a request anywhere the manifest does not name.
package enrol

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

const (
	invitePrefix  = "rn3:inv:"
	inviteVersion = 1
	// CodeBytes is the length of an invite's one-time code: 160 bits, not
	// guessable within an invite's life.
	CodeBytes = 20
	// domainRequest is the name the device signs a join request under.
	domainRequest  = "join-request"
	requestVersion = 1
	// maxAnswer bounds what is read of a hub's answer.
	maxAnswer = 4 << 10
)

// Invite is what the administrator hands a person: the network to join
// and the code that makes the hub take one request.
type Invite struct {
	Version    int    `cbor:"v"`
	Descriptor string `cbor:"net"` // the network's descriptor, as `network descriptor` prints it
	Code       []byte `cbor:"code"`
}

var inviteText = base64.RawURLEncoding

// Encode is the invite as one line of text.
func (i *Invite) Encode() (string, error) {
	b, err := identity.Marshal(i)
	if err != nil {
		return "", err
	}
	return invitePrefix + inviteText.EncodeToString(b), nil
}

// IsInvite says whether a text is meant as an invite, by how it starts:
// what tells an invite from a network descriptor where either is taken.
func IsInvite(s string) bool { return strings.HasPrefix(s, invitePrefix) }

// ParseInvite reads an invite as it was handed over, and the network
// descriptor inside it.
func ParseInvite(s string) (*Invite, *membership.Descriptor, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, invitePrefix) {
		return nil, nil, errors.New("not an invite: it starts with " + invitePrefix)
	}
	b, err := inviteText.DecodeString(strings.TrimPrefix(s, invitePrefix))
	if err != nil {
		return nil, nil, fmt.Errorf("invite: %w", err)
	}
	var inv Invite
	if err := identity.Unmarshal(b, &inv); err != nil {
		return nil, nil, fmt.Errorf("invite: %w", err)
	}
	if inv.Version > inviteVersion {
		return nil, nil, errors.New("invite: it comes from a newer version than this device runs; update this device first")
	}
	if inv.Version < 1 || len(inv.Code) != CodeBytes {
		return nil, nil, errors.New("invite: not one this version reads")
	}
	desc, err := membership.ParseDescriptor(inv.Descriptor)
	if err != nil {
		return nil, nil, fmt.Errorf("invite: the network in it: %w", err)
	}
	return &inv, desc, nil
}

// Request is what a device sends a hub to be admitted. Deterministic CBOR,
// signed by the device's key under one name over everything but the
// signature.
type Request struct {
	Version int    `cbor:"v"`
	Network string `cbor:"network"`
	Code    []byte `cbor:"code"`
	// Member is the member key, and Name the member name the person asks
	// for; empty when the invite fixes it, which the hub knows.
	Member identity.Key `cbor:"member"`
	Name   string       `cbor:"name,omitempty"`
	// Device is this device's key, DeviceName what it calls itself, and
	// Certificate its certificate as the member signed it: the proof that
	// the holder of the member key made this device theirs.
	Device      identity.Key `cbor:"device"`
	DeviceName  string       `cbor:"device_name,omitempty"`
	Certificate []byte       `cbor:"certificate"`
	// ContributionGB is the storage the member offers, when they offer
	// any and the invite does not fix it.
	ContributionGB int    `cbor:"contribution_gb,omitempty"`
	Signature      []byte `cbor:"signature,omitempty"`
}

// NewRequest makes the request of a device with an identity, for a code.
func NewRequest(st *identity.State, code []byte, name, deviceName string, contributionGB int) (*Request, error) {
	dev, err := st.Device()
	if err != nil {
		return nil, err
	}
	cert, err := st.Certificate.Encode()
	if err != nil {
		return nil, err
	}
	r := &Request{Version: requestVersion, Network: st.Network, Code: code, Member: st.Member, Name: name,
		Device: dev.ID(), DeviceName: deviceName, Certificate: cert, ContributionGB: contributionGB}
	if err := r.Sign(dev); err != nil {
		return nil, err
	}
	return r, nil
}

// body is what the signature is over: the request without its signature.
func (r *Request) body() ([]byte, error) {
	unsigned := *r
	unsigned.Signature = nil
	return identity.Marshal(&unsigned)
}

// Sign signs the request with the device's key.
func (r *Request) Sign(dev *identity.DeviceKey) error {
	r.Device = dev.ID()
	body, err := r.body()
	if err != nil {
		return err
	}
	r.Signature = dev.Sign(domainRequest, body)
	return nil
}

// Encode is the request as it is sent.
func (r *Request) Encode() ([]byte, error) { return identity.Marshal(r) }

// Verify checks that a request holds together: it is for the network, its
// certificate is the member's and certifies this device for this network,
// and the device signed it. Whether the code is good is the hub's
// question.
func (r *Request) Verify(network string) error {
	if r.Version != requestVersion {
		return fmt.Errorf("join request of version %d", r.Version)
	}
	if r.Network != network {
		return fmt.Errorf("join request for network %q", r.Network)
	}
	if len(r.Code) != CodeBytes || r.Member.IsZero() || r.Device.IsZero() || r.ContributionGB < 0 {
		return errors.New("join request without a code, a member or a device")
	}
	sc, err := identity.DecodeCertificate(r.Certificate)
	if err != nil {
		return fmt.Errorf("join request: the certificate: %w", err)
	}
	if err := sc.Verify(); err != nil {
		return fmt.Errorf("join request: the certificate: %w", err)
	}
	c := sc.Certificate
	if c.Member != r.Member || c.Device != r.Device || c.Network != network {
		return errors.New("join request: the certificate is of another member, device or network")
	}
	body, err := r.body()
	if err != nil {
		return err
	}
	if err := identity.VerifyDevice(r.Device, domainRequest, body, r.Signature); err != nil {
		return fmt.Errorf("join request: %w", err)
	}
	return nil
}

// Answer is what a hub says of a request it took.
type Answer struct {
	Request uint64 `json:"request"` // the request's number at the hub
	State   string `json:"state"`   // "pending"
}

// The ways a hub turns a request down.
var (
	// ErrNoInvites: the hub answers nothing at its join address.
	ErrNoInvites = errors.New("the hub takes no invites")
	// ErrRefused: the code is unknown, used by another device, or past
	// its end.
	ErrRefused = errors.New("the hub does not take this invite: it is unknown, already used or past its end")
	// ErrBusy: too many attempts from this address.
	ErrBusy = errors.New("the hub has had too many requests from this address; try again in a few minutes")
)

// Unfit is a request the hub read and found in order, with a good invite,
// and could not take as it is: Why is the hub's line on what is missing,
// a member name most of the time. The invite stays good.
type Unfit struct{ Why string }

func (u *Unfit) Error() string { return "the hub could not take the request: " + u.Why }

// Send posts a request to a hub's join address and returns its answer.
// The same request sent again gets the same answer: a device that did not
// hear the first one asks again.
func Send(ctx context.Context, client *http.Client, join string, r *Request) (*Answer, error) {
	body, err := r.Encode()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(join, "/")+"/request", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/cbor")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the hub's join address did not answer: %w", err)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		var a Answer
		if err := json.Unmarshal(said, &a); err != nil {
			return nil, fmt.Errorf("the hub's answer does not read: %w", err)
		}
		return &a, nil
	case http.StatusForbidden:
		return nil, ErrRefused
	case http.StatusTooManyRequests:
		return nil, ErrBusy
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		return nil, ErrNoInvites
	case http.StatusUnprocessableEntity:
		return nil, &Unfit{Why: plain(string(said))}
	case http.StatusBadRequest:
		return nil, fmt.Errorf("the hub could not read the request: %s", plain(string(said)))
	default:
		return nil, fmt.Errorf("the hub answered %d", resp.StatusCode)
	}
}

// plain keeps the printable ASCII of a hub's words, up to a line's length:
// they are shown in a terminal.
func plain(s string) string {
	out := make([]byte, 0, min(len(s), 200))
	for i := 0; i < len(s) && len(out) < 200; i++ {
		if c := s[i]; c >= 0x20 && c < 0x7f {
			out = append(out, c)
		}
	}
	return strings.TrimSpace(string(out))
}
