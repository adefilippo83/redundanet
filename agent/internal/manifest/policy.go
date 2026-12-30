package manifest

import (
	"fmt"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Policy answers "may this device connect?" from the signed manifest and the
// revocation records: the RFC's Who may connect rule. It is the Allow the
// identity package's TLS configs take, and it is swapped whole when a newer
// manifest or a revocation arrives.
type Policy struct {
	mu      sync.RWMutex
	m       *Manifest
	revoked map[revocationKey]bool
	// ended is, for a member, the moment before which every seat it made
	// is ended (identity.SeatsEnded).
	ended map[identity.Key]time.Time
	// signedAt is when the manifest in force was signed. A clock that
	// says an earlier time is wrong, and a seat's end is not judged by
	// it.
	signedAt time.Time
	// Now is the clock a seat's end is judged by; nil is time.Now.
	Now func() time.Time
}

type revocationKey struct {
	member identity.Key
	device identity.Key
	serial uint64
}

// NewPolicy builds the policy for a manifest and the revocations known so
// far. Revocations that do not verify are ignored, not trusted.
func NewPolicy(m *Manifest, revocations []*identity.SignedRevocation) *Policy {
	p := &Policy{m: m, revoked: map[revocationKey]bool{}, ended: map[identity.Key]time.Time{}}
	for _, r := range revocations {
		p.addRevocation(r)
	}
	for _, r := range m.SignedRevocations() {
		p.addRevocation(r)
	}
	return p
}

func (p *Policy) addRevocation(r *identity.SignedRevocation) {
	if r.Verify() != nil || r.Revocation.Network != p.m.Network.Name {
		return
	}
	p.revoked[revocationKey{r.Revocation.Member, r.Revocation.Device, r.Revocation.Serial}] = true
}

// AddRevocation records a revocation that arrived after the policy was built.
func (p *Policy) AddRevocation(r *identity.SignedRevocation) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.addRevocation(r)
}

// EndSeats records a member's word that every seat it made before a
// moment is ended. A record that does not verify, or of another network,
// is ignored; of two of one member the later moment stands.
func (p *Policy) EndSeats(r *identity.SignedSeatsEnded) {
	if r.Verify() != nil || r.SeatsEnded.Network != p.m.Network.Name {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if have, ok := p.ended[r.SeatsEnded.Member]; !ok || r.SeatsEnded.Before.After(have) {
		p.ended[r.SeatsEnded.Member] = r.SeatsEnded.Before
	}
}

// SignedAt tells the policy when the manifest it enforces was signed.
func (p *Policy) SignedAt(t time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.signedAt = t
}

// Manifest is the manifest the policy enforces.
func (p *Policy) Manifest() *Manifest {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.m
}

// Allow is the connection rule: the certificate is for this network and is
// not revoked (by its serial, or by a revocation with serial 0 that covers
// every certificate of the device), and either the device is a listed hub or the member is
// active or leaving. A seat is held to two things more (RFC 0007): one
// that ends has not ended and its issuer is not revoked, and no seat was
// made before the moment its member ended its seats at.
func (p *Policy) Allow(peer identity.Peer) error {
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	return p.AllowAt(peer, now())
}

// AllowAt is Allow at a time of the caller's. The time is not believed
// where it is earlier than the signature of the manifest in force.
func (p *Policy) AllowAt(peer identity.Peer, now time.Time) error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	c := peer.Certificate.Certificate
	if c.Network != p.m.Network.Name {
		return fmt.Errorf("device %s belongs to network %q", peer.Device.Short(), c.Network)
	}
	if p.revoked[revocationKey{c.Member, c.Device, c.Serial}] || p.revoked[revocationKey{c.Member, c.Device, 0}] {
		return fmt.Errorf("device %s is revoked", peer.Device.Short())
	}
	if sc := peer.Certificate; sc.Seat() {
		if sc.Ends() {
			a := sc.Appointment.Appointment
			if p.revoked[revocationKey{c.Member, a.Issuer, a.Serial}] || p.revoked[revocationKey{c.Member, a.Issuer, 0}] {
				return fmt.Errorf("the issuer of seat %s is revoked", peer.Device.Short())
			}
			if now.Before(p.signedAt) {
				now = p.signedAt
			}
			if sc.Ended(now) {
				return fmt.Errorf("seat %s has ended", peer.Device.Short())
			}
		}
		if before, ok := p.ended[c.Member]; ok && identity.MadeAt(sc).Before(before) {
			return fmt.Errorf("seat %s was ended with every seat its member made before %s", peer.Device.Short(), before.UTC().Format(time.RFC3339))
		}
	}
	if p.m.HubByKey(peer.Device) != nil {
		return nil
	}
	mem := p.m.MemberByKey(peer.Member)
	if mem == nil {
		return fmt.Errorf("member %s is not in the manifest", peer.Member.Short())
	}
	if mem.Status != StatusActive && mem.Status != StatusLeaving {
		return fmt.Errorf("member %s is %s", mem.Name, mem.Status)
	}
	return nil
}

// MayWrite is the storage rule: writes need an active member; a leaving
// member may still read and be repaired for.
func (p *Policy) MayWrite(peer identity.Peer) error {
	if err := p.Allow(peer); err != nil {
		return err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	mem := p.m.MemberByKey(peer.Member)
	if mem == nil || mem.Status != StatusActive {
		return fmt.Errorf("member %s may not write", peer.Member.Short())
	}
	return nil
}
