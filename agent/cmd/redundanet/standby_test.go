package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// An issuer is told the devices that stand by for the one that keeps
// the buckets (RFC 0007), each by its whole key, and names them to a
// device with its seat: the device writes them down beside the file
// that names the keeping device, which is what it was, and is told them
// again each time its seat is signed.
func TestAnIssuerNamesTheDevicesThatStandBy(t *testing.T) {
	r := newSeatsRig(t)
	is, file := appointed(t, r, "clusterseven", "--hours", "6")
	k1, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	k2, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	one, two := k1.ID().String(), k2.ID().String()
	base := []string{"--file", file, "--listen", "127.0.0.1:0", "--local"}
	for name, more := range map[string][]string{
		"a key cut short":         {"--standby", one[:20]},
		"a name":                  {"--standby", "falcon"},
		"the keeping device":      {"--standby", r.device.String()},
		"the issuer's own key":    {"--standby", is.Key().String()},
		"a device twice":          {"--standby", one, "--standby", one},
		"a flag with no key":      {"--standby", ""},
		"more than an answer has": tooManyStandbys(t),
	} {
		if err := runIssuer(append(append([]string{}, base...), more...)); err == nil || !strings.Contains(err.Error(), "issuer:") {
			t.Errorf("the issuer started with %s: %v", name, err)
		}
	}

	addr := startIssuer(t, file, "127.0.0.1:0", "--local", "--standby", one, "--standby", two)
	from, err := parseSeatFrom(addr, is.Key().String(), "")
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(t.TempDir(), "data")
	var heard lockedLog
	lg := slog.New(slog.NewTextHandler(&heard, nil))
	if err := podSeatFrom(d, "testnet", from, lg); err != nil {
		t.Fatal(err)
	}
	st, err := identity.Load(identityPath(d), "testnet", nil)
	if err != nil {
		t.Fatal(err)
	}
	if keeper, err := seat.Keeper(d, st); err != nil || keeper != r.device {
		t.Fatalf("the device that keeps its buckets: %v %v", keeper, err)
	}
	if raw, err := os.ReadFile(seat.KeeperFile(d)); err != nil || string(raw) != `{"version":1,"keeper":"`+r.device.String()+`"}`+"\n" {
		t.Fatalf("the file that names the keeping device: %s %v", raw, err)
	}
	got, err := seat.Standbys(d, st)
	if err != nil || len(got) != 2 || got[0] != k1.ID() || got[1] != k2.ID() {
		t.Fatalf("the devices that stand by, as the device wrote them down: %v %v", got, err)
	}
	if said := heard.String(); strings.Contains(said, one) || strings.Contains(said, two) {
		t.Fatal("the log of the device holds the whole key of a device that stands by")
	}

	// Its seat is signed again: it is told who stands by each time.
	dev, err := st.Device()
	if err != nil {
		t.Fatal(err)
	}
	l, err := newSeatLife(from, dev, st, r.device, lg)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var told [][]identity.Key
	l.stood = func(keys []identity.Key) { mu.Lock(); told = append(told, keys); mu.Unlock() }
	clock := st.Certificate.Certificate.IssuedAt
	l.now = func() time.Time { return clock }
	clock = clock.Add(4 * time.Hour)
	if err := l.ask(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(told) != 1 || len(told[0]) != 2 || told[0][0] != k1.ID() || told[0][1] != k2.ID() {
		t.Fatalf("what the device was told when its seat was signed again: %v", told)
	}
	if n := l.named.Load(); n == nil || len(*n) != 2 {
		t.Fatal("what the issuer said is not kept for an agent that connects afterwards")
	}
	// The keeping device and the device itself are no standbys.
	if got := standbysOf([]identity.Key{r.device, k1.ID(), dev.ID(), k1.ID(), {}, k2.ID()}, r.device, dev.ID()); len(got) != 2 || got[0] != k1.ID() || got[1] != k2.ID() {
		t.Fatalf("the standbys of an answer: %v", got)
	}
}

func tooManyStandbys(t *testing.T) []string {
	t.Helper()
	var out []string
	for i := 0; i < 16; i++ {
		k, err := identity.NewDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, "--standby", k.ID().String())
	}
	return out
}
