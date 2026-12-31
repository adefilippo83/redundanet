package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

// The descriptor a pairing offer brings is for the network paired for,
// or the device joins nothing: the identity it just took is for that
// network, and a device follows no other.
func TestAnOfferedDescriptorIsForTheNetworkPairedFor(t *testing.T) {
	var op identity.Key
	op[0] = 1
	other, err := (&membership.Descriptor{Network: "othernet", Repository: "https://example.invalid/net", Operators: []identity.Key{op}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	msg, err := joinFromOffer(d, "testnet", other)
	if err == nil || !strings.Contains(err.Error(), "othernet") || !strings.Contains(err.Error(), "testnet") {
		t.Fatalf("a descriptor of another network was taken: %q %v", msg, err)
	}
	if _, err := os.Stat(filepath.Join(d, membership.DescriptorFile)); err == nil {
		t.Fatal("the descriptor of another network was written to the data directory")
	}
	left, err := os.ReadDir(d)
	if err != nil || len(left) != 0 {
		t.Fatalf("the refusal left %d files behind (%v)", len(left), err)
	}
}
