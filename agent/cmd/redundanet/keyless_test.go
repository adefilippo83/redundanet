package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// keylessState is the identity of a storage node that holds no key
// (RFC 0006), as a device of the member with the phrase would hand it
// over: the device's key, a certificate with the roles given, and no
// secret of the member.
func keylessState(t *testing.T, seed identity.Seed, roles ...string) (*identity.State, *identity.DeviceKey) {
	t.Helper()
	dev, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(seed, identity.Certificate{Network: "testnet", Device: dev.ID(), Roles: roles, IssuedAt: time.Now(), Serial: 21})
	if err != nil {
		t.Fatal(err)
	}
	return &identity.State{Network: "testnet", Member: seed.MemberKey(), DeviceSeed: dev.Seed(), Certificate: *cert}, dev
}

// This version knows a storage node that holds no key and does not run
// one. An identity of that kind is not written by the command that takes
// a certificate, and no agent, hub or command starts on one that is
// there: it would be built as a whole device of the member, with a
// secret of zeros. With the word in the certificate or with the storage
// role alone. The identities there are today start as they did.
func TestNothingRunsOnAnIdentityWithoutTheKey(t *testing.T) {
	seed := testPhrase(9)
	const words = "holds no key, and this version of the agent does not run one"
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		st, dev := keylessState(t, seed, roles...)
		if err := noKeyless(st); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: an agent would start: %v", name, err)
		}
		// Handed over to a device that waits for its certificate: it is
		// refused, and the device stays without an identity.
		dir := t.TempDir()
		handed := *st
		if err := acceptState(dir, "testnet", dev, &handed); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: the identity was taken: %v", name, err)
		}
		if _, err := os.Stat(identityPath(dir)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: an identity file was written: %v", name, err)
		}
		// Written all the same, as a later version would have left it
		// before this one was put back: nothing starts.
		if err := identity.Save(identityPath(dir), st, nil); err != nil {
			t.Fatal(err)
		}
		if rc, err := loadRuntime(context.Background(), dir, "testnet", "", "", false, nil); err == nil || !strings.Contains(err.Error(), words) || rc != nil {
			t.Errorf("%s: an agent started on the identity: %v", name, err)
		}
		// The same with a secret of the member beside it.
		with := *st
		with.MemberSecret = seed.Secret()
		if err := noKeyless(&with); err == nil {
			t.Errorf("%s: an agent would start on such a certificate beside the member's secret", name)
		}
	}
	for _, roles := range [][]string{{identity.RoleClient}, {identity.RoleClient, identity.RoleStorage}, {identity.RoleHub}, {identity.RoleSeat}} {
		st, _ := keylessState(t, seed, roles...)
		if err := noKeyless(st); err != nil {
			t.Errorf("the roles %v are refused as those of a storage node that holds no key: %v", roles, err)
		}
	}
	// A device that takes the certificate of a storage node with the key
	// writes its identity as before.
	st, dev := keylessState(t, seed, identity.RoleClient, identity.RoleStorage)
	st.MemberSecret = seed.Secret()
	dir := t.TempDir()
	if err := acceptState(dir, "testnet", dev, st); err != nil {
		t.Fatalf("the identity of a storage node with the key: %v", err)
	}
	if _, err := os.Stat(identityPath(dir)); err != nil {
		t.Fatalf("its identity file: %v", err)
	}
}
