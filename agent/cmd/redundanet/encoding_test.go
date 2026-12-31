package main

import (
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// The agent's storage server asks the manifest in force what it stores
// under, and with no manifest in hand it stores under nothing.
func TestTheAgentsPolicyAsksTheManifestInForce(t *testing.T) {
	var m *manifest.Manifest
	rc := &runtimeConfig{state: &identity.State{Network: "testnet"}, current: func() *manifest.Manifest { return m }}
	p := &manifestPolicy{rc: rc}
	if p.Stores(2, 4) || p.Repairs(2, 4) || p.PerServer(2, 4) != 1 {
		t.Fatalf("with no manifest: stores %v, repairs %v, %d on a server", p.Stores(2, 4), p.Repairs(2, 4), p.PerServer(2, 4))
	}
	m = &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4}}, Storage: make([]manifest.StorageDevice, 4)}
	if !p.Stores(2, 4) || p.Stores(2, 3) || !p.Repairs(2, 3) || p.Repairs(1, 3) || p.PerServer(2, 4) != 2 {
		t.Fatalf("with 2-of-4 on four servers: stores %v and %v, repairs %v and %v, %d on a server",
			p.Stores(2, 4), p.Stores(2, 3), p.Repairs(2, 3), p.Repairs(1, 3), p.PerServer(2, 4))
	}
	m = &manifest.Manifest{Network: manifest.Network{Name: "testnet", Encoding: manifest.Encoding{K: 2, N: 4},
		EncodingTransition: &manifest.Transition{From: manifest.Encoding{K: 3, N: 10}, To: manifest.Encoding{K: 2, N: 4}, Deadline: "2020-01-01"}}, Storage: make([]manifest.StorageDevice, 7)}
	if !p.Stores(3, 10) || !p.Repairs(3, 10) || p.PerServer(2, 4) != 1 {
		t.Fatalf("with a transition in the manifest: stores %v, repairs %v, %d on a server", p.Stores(3, 10), p.Repairs(3, 10), p.PerServer(2, 4))
	}
}

// A device is revoked for the S3 interface's reading of who keeps a
// bucket when its own member revoked every certificate of it: a
// revocation that names a serial ends a certificate, and the device
// goes on with another; another member's revocation says nothing of
// this member's devices.
func TestWhichDevicesAreRevokedForABucket(t *testing.T) {
	var mine, theirs identity.Seed
	mine[0], theirs[0] = 1, 2
	dev := func(b byte) identity.Key {
		var k identity.Key
		k[0] = b
		return k
	}
	sign := func(seed identity.Seed, device identity.Key, serial uint64) *identity.SignedRevocation {
		r, err := identity.Revoke(seed, identity.Revocation{Network: "testnet", Device: device, Serial: serial, RevokedAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	list := []*identity.SignedRevocation{sign(mine, dev(3), 0), sign(mine, dev(4), 7), sign(theirs, dev(5), 0)}
	revoked := revokedDevice(mine.MemberKey(), func() []*identity.SignedRevocation { return list })
	for b, want := range map[byte]bool{3: true, 4: false, 5: false, 6: false} {
		if got := revoked(dev(b)); got != want {
			t.Errorf("device %d is revoked: %v, want %v", b, got, want)
		}
	}
	if revokedDevice(mine.MemberKey(), nil)(dev(3)) {
		t.Error("a device is revoked on a device that keeps no revocations")
	}
}
