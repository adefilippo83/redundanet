package engine

import (
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// A storage node that holds no key (RFC 0006) has no engine: one built
// on its certificate would make an object's key from a secret of zeros.
// It starts with no secret as little as with the member's, with the word
// in its certificate or with the storage role alone.
func TestNoEngineOnADeviceWithoutTheKey(t *testing.T) {
	g, alice, _ := newGrid(t)
	for name, roles := range map[string][]string{
		"with the word":    {identity.RoleStorage, identity.RoleKeyless},
		"the storage role": {identity.RoleStorage},
	} {
		node := deviceOf(t, alice.seed, roles...)
		for what, secret := range map[string]identity.MemberSecret{"no secret": {}, "the member's secret": alice.seed.Secret()} {
			db, err := localdb.Open(t.TempDir(), g.clock)
			if err != nil {
				t.Fatal(err)
			}
			_, err = New(Config{Network: "testnet", Member: alice.key, Secret: secret, Device: node.dev, Cert: node.cert,
				Manifest: func() *manifest.Manifest { return g.m }, Client: shareproto.NewClient(nil), DB: db, SpoolDir: t.TempDir(), Log: g.log})
			_ = db.Close()
			if err == nil || !strings.Contains(err.Error(), "holds no key has no engine") {
				t.Errorf("%s, %s: an engine started: %v", name, what, err)
			}
		}
	}
}
