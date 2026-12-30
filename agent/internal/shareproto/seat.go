package shareproto

import (
	"errors"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A seat (RFC 0005) is an identity of a member that holds no key of the
// member: a device that comes for an hour takes one. Whoever holds a seat
// is a device of the member to the mesh, so what a device of the member
// may ask is not what a seat may ask. A storage server and a device hold
// a seat to this list, by the role in the certificate of the connection a
// request came on:
//
//   - of a storage server: store a share of an object that it signed
//     itself, read a share of an object of its member, and ask whether
//     one is there;
//   - of a device of its member: a question about a bucket, which the S3
//     interface answers only for a bucket lent with that seat.
//
// Everything else is refused before it is looked at: deleting and
// bringing back, the list of the member's objects, a root written or
// read, usage, a revocation handed over, another device's status, and
// starting anything on it. A request that is added to the protocol is
// not a seat's until it is added here: TestTheRequestsOfASeatArePinned
// holds this list to the protocol's.
func seatMay(typ string) bool {
	switch typ {
	case TypePut, TypeGet, TypeHas, TypeBucket:
		return true
	}
	return false
}

// seatRefused is what a seat is told of a request that is not its own.
const seatRefused = "a seat may not ask this"

// seatEnded is what a seat is told when it is no longer admitted: it has
// ended, its issuer was revoked, or its member ended the seats it made.
const seatEnded = "the seat is no longer admitted"

// admitted holds a seat to the rule a connection is made by, at every
// request and not only when it connects (RFC 0007): a seat that ends is
// refused from its hour on, on a connection it made before. A device that
// is no seat is asked nothing here: it ends by a revocation, which closes
// its connections. Where the policy does not say, the seat's own end
// against this device's clock is what is left.
func admitted(pol any, peer identity.Peer) error {
	if !peer.Seat() {
		return nil
	}
	if a, ok := pol.(Admitter); ok {
		return a.Admit(peer)
	}
	if peer.Certificate.Ended(time.Now()) {
		return errors.New("the seat has ended")
	}
	return nil
}

// seatOwn holds a seat's question about an object to an object of its own
// member. Any device of a member may read a share of any member's object,
// which repair needs; a seat repairs nothing.
func seatOwn(peer identity.Peer, req *Request) error {
	if !peer.Seat() {
		return nil
	}
	if !req.Owner.IsZero() && req.Owner != peer.Member {
		return errors.New("a seat reads only objects of its own member")
	}
	req.Owner = peer.Member
	return nil
}
