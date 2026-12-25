package object

import (
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// newKeyless is a storage node of a member that holds no key (RFC 0006),
// with the roles given.
func newKeyless(t *testing.T, seedByte, deviceByte byte, roles ...string) *owner {
	t.Helper()
	var s identity.Seed
	s[0] = seedByte
	devSeed := make([]byte, 32)
	devSeed[0] = deviceByte
	dev, err := identity.DeviceKeyFromSeed(devSeed)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(s, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles,
		IssuedAt: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	return &owner{seed: s, member: s.MemberKey(), dev: dev, cert: cert}
}

// A storage node that holds no key writes no object: it signs a
// descriptor of neither version, where one is signed and wherever one is
// read. With the word in its certificate or with the storage role alone.
func TestAKeylessDeviceSignsNoDescriptor(t *testing.T) {
	member := newOwner(t, 1, 11)
	seat, own := newSeat(t, 1, 31)
	data := pattern(5000, 9)
	p := DefaultParams(2, 4)
	v1 := encodeAll(t, member, data, p)
	v2 := encodeOwnKey(t, seat, own, data, p)
	const words = "holds no key signs no descriptor"
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		node := newKeyless(t, 1, 51, roles...)
		for version, d := range map[int]Descriptor{1: v1.Descriptor, 2: v2.Descriptor} {
			if _, err := Sign(d, node.dev, node.cert); err == nil || !strings.Contains(err.Error(), words) {
				t.Errorf("%s: it signed a descriptor of version %d: %v", name, version, err)
			}
			if err := forge(t, d, node).Verify("testnet"); err == nil || !strings.Contains(err.Error(), words) {
				t.Errorf("%s: a descriptor of version %d that it signed verified: %v", name, version, err)
			}
		}
	}
	// The same descriptors, forged the same way by the devices that may
	// sign them, verify: the rule is what refused the ones above.
	for _, sd := range []*SignedDescriptor{forge(t, v1.Descriptor, member), forge(t, v2.Descriptor, seat)} {
		if err := sd.Verify("testnet"); err != nil {
			t.Fatal(err)
		}
	}
}
