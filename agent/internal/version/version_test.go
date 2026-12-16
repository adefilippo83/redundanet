package version_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// The release keys written in this package, with their quorum, are the
// ones that verify the release index in this repository: for one key,
// directly or through the index's own rotation chain. A build made from
// this source can therefore follow the maintainer's index and no other; a
// change to the keys or the quorum that the index's signatures do not
// meet fails here.
func TestReleaseKeysVerifyTheIndex(t *testing.T) {
	trust := release.Trust{Quorum: version.ReleaseQuorum}
	for _, text := range version.ReleaseKeys {
		key, err := identity.ParseKey(text)
		if err != nil {
			t.Fatalf("a release key in source: %v", err)
		}
		trust.Keys = append(trust.Keys, key)
	}
	if trust.None() {
		t.Fatal("no release key in source")
	}
	if err := trust.Check(); err != nil {
		t.Fatalf("the release keys and the quorum in source: %v", err)
	}
	dir := filepath.Join("..", "..", "..", "releases")
	data, err := os.ReadFile(filepath.Join(dir, "index.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "index.sig"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := release.ParseSignature(raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, signed, err := sig.VerifyTrust(data, trust, time.Now()); err != nil || len(signed) < trust.Need() {
		t.Fatalf("releases/index.yaml does not verify under the release keys in source: %d signed, %v", len(signed), err)
	}
	var other identity.Key
	other[0] = 1
	if _, _, err := sig.VerifyTrust(data, release.Trust{Keys: []identity.Key{other}, Quorum: 1}, time.Now()); err == nil {
		t.Fatal("the index verified under a key that did not sign it")
	}
	// The file in the repository is written as this code writes it: one
	// signature has no key for more.
	if again, err := sig.Encode(); err != nil || string(again) != string(raw) {
		t.Fatalf("releases/index.sig is not what this code writes for it (%v):\n%s", err, again)
	}
}
