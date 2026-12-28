package wire

import (
	"bytes"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// The storage part of a heartbeat as it was before a node said how much
// of what it holds it read back.
type censusStorageBefore struct {
	FreeBytes  uint64    `cbor:"free"`
	TotalBytes uint64    `cbor:"total"`
	State      string    `cbor:"state"`
	Shares     uint64    `cbor:"shares,omitempty"`
	Bytes      uint64    `cbor:"bytes,omitempty"`
	Verified   time.Time `cbor:"verified"`
	Floor      uint64    `cbor:"floor,omitempty"`
}

type censusBefore struct {
	Version  string               `cbor:"version"`
	Uptime   uint64               `cbor:"uptime"`
	OS       string               `cbor:"os"`
	Roles    []string             `cbor:"roles"`
	Manifest uint64               `cbor:"manifest"`
	Storage  *censusStorageBefore `cbor:"storage,omitempty"`
	Peers    []CensusPeer         `cbor:"peers"`
}

// A hub from before reads a heartbeat that says what was read back, and
// leaves that out: the hubs and the nodes of a network are updated in no
// order. A node that does not say it sends the heartbeat it always sent,
// byte for byte.
func TestAHubFromBeforeReadsWhatANodeReadBack(t *testing.T) {
	at := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	now := Census{Version: "3.0.94", Uptime: 60, OS: "linux/arm64", Roles: []string{"storage"}, Manifest: 20,
		Storage: &CensusStorage{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok", Shares: 1200, Bytes: 9e9, Verified: at, Floor: 2e9,
			Checked: &CensusChecked{Shares: 1100, Days: 30}}}
	b, err := identity.Marshal(now)
	if err != nil {
		t.Fatal(err)
	}
	var old censusBefore
	if err := identity.UnmarshalLenient(b, &old); err != nil {
		t.Fatalf("a hub from before does not read the heartbeat: %v", err)
	}
	if old.Storage == nil || old.Storage.Shares != 1200 || old.Storage.FreeBytes != 40e9 || !old.Storage.Verified.Equal(at) || old.Version != "3.0.94" {
		t.Fatalf("read by a hub from before: %+v %+v", old, old.Storage)
	}
	// And back: this hub reads it whole.
	var back Census
	if err := identity.UnmarshalLenient(b, &back); err != nil || back.Storage.Checked == nil || *back.Storage.Checked != (CensusChecked{Shares: 1100, Days: 30}) {
		t.Fatalf("read back: %+v %v", back.Storage, err)
	}
	// Without the count the storage part is what it was.
	now.Storage.Checked = nil
	with, err := identity.Marshal(now.Storage)
	if err != nil {
		t.Fatal(err)
	}
	was, err := identity.Marshal(censusStorageBefore{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok", Shares: 1200, Bytes: 9e9, Verified: at, Floor: 2e9})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(with, was) {
		t.Fatalf("a heartbeat that says nothing of it changed:\n%x\n%x", with, was)
	}
	// A heartbeat from a node from before has none, which is not a zero.
	var none Census
	if err := identity.UnmarshalLenient(mustMarshal(t, censusBefore{Version: "3.0.93", Storage: &censusStorageBefore{State: "ok", Shares: 5}}), &none); err != nil || none.Storage == nil || none.Storage.Checked != nil {
		t.Fatalf("a heartbeat from before: %+v %v", none.Storage, err)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := identity.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
