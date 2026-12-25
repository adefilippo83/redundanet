package statement

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// keylessSigner is a storage node of the test member that holds no key
// (RFC 0006), with the roles given.
func keylessSigner(t *testing.T, network string, roles ...string) (*identity.DeviceKey, *identity.SignedCertificate) {
	t.Helper()
	var s identity.Seed
	for i := range s {
		s[i] = byte(i + 1)
	}
	seed := make([]byte, 32)
	for i := range seed {
		seed[i] = byte(0x50 + i)
	}
	dev, err := identity.DeviceKeyFromSeed(seed)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := identity.Issue(s, identity.Certificate{Network: network, Device: dev.ID(), Roles: roles,
		IssuedAt: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), Serial: 5})
	if err != nil {
		t.Fatal(err)
	}
	return dev, cert
}

// forged is a statement signed past the rule that seal keeps, as a
// program other than this agent could sign one.
func forged(t *testing.T, dev *identity.DeviceKey, cert *identity.SignedCertificate, kind string, st any) *Signed {
	t.Helper()
	body, err := identity.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	return &Signed{Kind: kind, Body: body, Signature: dev.Sign(kind, body), Certificate: *cert}
}

// A storage node that holds no key states what a storage device states:
// its scrub, what it holds and the retention lock it enforces. It backs
// up nothing and tests no restore, so it signs no statement of either,
// and one that it signed is refused by whoever reads it.
func TestAKeylessDeviceStatesWhatAStorageDeviceStates(t *testing.T) {
	const words = "holds no key signs no statement"
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		dev, cert := keylessSigner(t, "kat", roles...)
		scrub, err := SignScrub(dev, cert, scrubbed())
		if err != nil {
			t.Fatalf("%s: its scrub: %v", name, err)
		}
		inventory, err := SignInventory(dev, cert, held(t))
		if err != nil {
			t.Fatalf("%s: its inventory: %v", name, err)
		}
		retention, err := SignRetention(dev, cert, kept())
		if err != nil {
			t.Fatalf("%s: its retention: %v", name, err)
		}
		for _, s := range []*Signed{scrub, inventory, retention} {
			if h, err := s.Verify("kat"); err != nil || h.Device != dev.ID() {
				t.Errorf("%s: its statement of kind %q is not read: %v", name, s.Kind, err)
			}
		}
		if _, err := SignBackup(dev, cert, ran()); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: it signed a backup run: %v", name, err)
		}
		if _, err := SignRestoreTest(dev, cert, test()); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: it signed a restore test: %v", name, err)
		}
		// Signed all the same.
		run, tested := ran(), test()
		if run.Head, err = head(dev, cert, run.Head); err != nil {
			t.Fatal(err)
		}
		if tested.Head, err = head(dev, cert, tested.Head); err != nil {
			t.Fatal(err)
		}
		if _, err := forged(t, dev, cert, KindBackup, run).Verify("kat"); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: a backup run that it signed was read: %v", name, err)
		}
		if _, err := forged(t, dev, cert, KindRestoreTest, tested).Verify("kat"); err == nil || !strings.Contains(err.Error(), words) {
			t.Errorf("%s: a restore test that it signed was read: %v", name, err)
		}
	}
	// The same two, forged the same way by a device with the client
	// role, are read: the rule is what refused the ones above.
	dev, cert := signer(t, "kat")
	run, tested := ran(), test()
	var err error
	if run.Head, err = head(dev, cert, run.Head); err != nil {
		t.Fatal(err)
	}
	if tested.Head, err = head(dev, cert, tested.Head); err != nil {
		t.Fatal(err)
	}
	if _, err := forged(t, dev, cert, KindBackup, run).Verify("kat"); err != nil {
		t.Fatal(err)
	}
	if _, err := forged(t, dev, cert, KindRestoreTest, tested).Verify("kat"); err != nil {
		t.Fatal(err)
	}
}

// The kinds a storage node that holds no key signs are this list and
// nothing else. A kind that is added has to be written here, with the
// answer, before this test passes: it is not such a node's by being new.
func TestTheKindsOfAKeylessDeviceArePinned(t *testing.T) {
	signs := map[string]bool{
		"KindScrub": true, "KindInventory": true, "KindRetention": true,
		"KindBackup": false, "KindRestoreTest": false,
	}
	src, err := os.ReadFile("statement.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(`(?m)^\s*(Kind[A-Za-z]+)\s*=\s*"([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(found) < 5 {
		t.Fatalf("read %d kinds from the source, fewer than there are", len(found))
	}
	for _, m := range found {
		name, kind := m[1], m[2]
		yes, known := signs[name]
		if !known {
			t.Errorf("%s is a kind of statement and this test does not say whether a storage node that holds no key signs it", name)
			continue
		}
		if !Known(kind) {
			t.Errorf("%s (%q) is in the source and is no kind this program reads", name, kind)
		}
		if keylessKinds[kind] != yes {
			t.Errorf("%s (%q): such a node signs it: %v, and the list says %v", name, kind, keylessKinds[kind], yes)
		}
		delete(signs, name)
	}
	for name := range signs {
		t.Errorf("%s is in this test and is no kind of statement", name)
	}
	for kind := range keylessKinds {
		if !Known(kind) {
			t.Errorf("such a node signs %q, which is no kind of statement", kind)
		}
	}
}
