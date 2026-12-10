package collector

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A member's row says what it stores in data, the measure its allocation
// is in: each encoding's share bytes times k over n. The shares stay
// beside it, and status.json carries both. During a transition the old
// encoding counts for nothing, as in the share bytes.
func TestTheMemberRowSaysTheDataStored(t *testing.T) {
	m := demoManifest()
	m.Network.Encoding = manifest.Encoding{K: 2, N: 4}
	m.Network.EncodingTransition = &manifest.Transition{From: manifest.Encoding{K: 2, N: 3}, To: manifest.Encoding{K: 2, N: 4}, Deadline: "2099-01-01"}
	w := newWorldWith(t, m, "", "")
	entry := func(si byte, n uint8, k, nn uint8, size int64) wire.ShareEntry {
		var e wire.ShareEntry
		e.StorageIndex[0], e.Number, e.Owner, e.Size, e.K, e.N = si, n, alice, size, k, nn
		e.DescriptorHash[0] = si
		return e
	}
	// One object of 4,000 bytes of data as 2-of-4: four shares of 2,000.
	// One under the old 2-of-3, which counts for nothing yet.
	w.c.RecordShares(identity.Peer{Device: falcon, Member: alice}, &wire.ShareCensus{Since: 0, Generation: 1, Added: []wire.ShareEntry{
		entry(1, 0, 2, 4, 2000), entry(1, 1, 2, 4, 2000), entry(2, 0, 2, 3, 3000), entry(2, 1, 2, 3, 3000)}})
	w.c.RecordShares(identity.Peer{Device: spare, Member: alice}, &wire.ShareCensus{Since: 0, Generation: 1, Added: []wire.ShareEntry{
		entry(1, 2, 2, 4, 2000), entry(1, 3, 2, 4, 2000), entry(2, 2, 2, 3, 3000)}})
	st := w.c.Status()
	var alices Member
	for _, mm := range st.Members {
		if mm.Name == "alice" {
			alices = mm
		}
	}
	if alices.StoredBytes != 8000 || alices.StoredData != 4000 {
		t.Fatalf("alice: %d bytes of shares, %d of data; want 8000 and 4000", alices.StoredBytes, alices.StoredData)
	}
	page, err := w.c.render(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "4 kB of data") || !strings.Contains(string(page), "(8 kB of shares)") {
		t.Fatal("the page does not say the data and the shares")
	}
	if b, _ := json.Marshal(st); !strings.Contains(string(b), `"stored_data_bytes":4000`) {
		t.Fatal("status.json lacks the data stored")
	}
}
