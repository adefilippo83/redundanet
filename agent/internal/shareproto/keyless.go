package shareproto

import "github.com/adefilippo83/redundanet/agent/internal/identity"

// A keyless device (RFC 0006) is a storage node of a member that holds no
// key of the member: its certificate has no client role, and it is no
// seat. To the mesh it is a device of its member, so what a device of a
// member may ask is not what it may ask. A storage server treats it, for
// every object, as it treats a device of another member, and an object's
// being of its own member changes nothing (owns):
//
//   - it is told whether an object is there, and that does not count as
//     its owner looking at the object;
//   - it is given a share, as any member's device is, since repair needs
//     it, and not a share of a deleted object;
//   - it stores a share only as a repair worker, with a task a hub
//     signed, whoever owns the object.
//
// Everything else is refused before it is looked at: deleting and
// bringing back, the list of its member's objects, a root written or
// read, usage and a revocation handed over. A device of its member
// answers it nothing (Remote.serve). A request that is added to the
// protocol is not a keyless device's until it is added here:
// TestTheRequestsOfAKeylessDeviceArePinned holds this list to the
// protocol's.
func keylessMay(typ string) bool {
	switch typ {
	case TypePut, TypeGet, TypeHas:
		return true
	}
	return false
}

// keylessRefused is what a keyless device is told of a request that is
// not its own.
const keylessRefused = "a storage node that holds no key may not ask this"

// owns reports whether the peer asks about an object as a device of the
// object's own member with all that such a device is given. A keyless
// device never does: it is given what a device of another member is.
func owns(peer identity.Peer, owner identity.Key) bool {
	return peer.Member == owner && !peer.Keyless()
}

// keylessStores is what a keyless device is told of a share it brings
// with no repair task, an object of its own member included.
const keylessStores = "a storage node that holds no key stores a share only with a repair task"

// What a delete token and a root are refused with when a keyless device
// signed them, whoever brings them.
const (
	keylessDelete = "shareproto: a storage node that holds no key signs no delete token"
	keylessRoot   = "shareproto: a storage node that holds no key signs no root"
)
