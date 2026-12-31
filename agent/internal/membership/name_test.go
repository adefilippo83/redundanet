package membership

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A descriptor comes from a link, an invite or a pairing, and none of
// them is signed. Its network name goes into a path, a command line and
// the file of a service, so it is held to what a manifest can carry,
// wherever a descriptor is read: as a link, from a file, and when one is
// written.
func TestADescriptorsNameIsOneAManifestCanCarry(t *testing.T) {
	var op identity.Key
	op[0] = 1
	of := func(name string) *Descriptor {
		return &Descriptor{Network: name, Repository: "https://example.org/net", Operators: []identity.Key{op}}
	}
	for _, name := range []string{"redundanet", "lab", "a", "net-2", "0net", strings.Repeat("a", 63)} {
		text, err := of(name).Encode()
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if d, err := ParseDescriptor(text); err != nil || d.Network != name {
			t.Fatalf("%q read back: %+v %v", name, d, err)
		}
	}
	bad := []string{
		"", "Lab", "my net", "net_1", "-net", "net.example", "net/x", "..", "x\ny", "x\ty", "x\x00y", "x y", "x\"y", "x$y",
		"x\\y", "n\u00e9t", strings.Repeat("a", 64),
	}
	for _, name := range bad {
		d := of(name)
		if _, err := d.Encode(); err == nil {
			t.Errorf("a descriptor named %q was written as a link", name)
		}
		// The link as another program would write it: the same record,
		// with no check on the way out.
		b, err := identity.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ParseDescriptor(descriptorPrefix + base64.RawURLEncoding.EncodeToString(b)); err == nil {
			t.Errorf("a link whose network is named %q was read: %+v", name, got)
		}
		if err := SaveDescriptor(filepath.Join(t.TempDir(), DescriptorFile), d); err == nil {
			t.Errorf("a descriptor named %q was written to a file", name)
		}
	}
	// A file, as it would be found in a data directory.
	path := filepath.Join(t.TempDir(), DescriptorFile)
	if err := SaveDescriptor(path, of("lab")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "lab") {
		t.Fatalf("the file does not name the network: %s", b)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(b), "lab", "La b", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if d, err := LoadDescriptor(path); err == nil {
		t.Fatalf("a file whose network is named %q was read", d.Network)
	}
}
