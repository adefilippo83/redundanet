package transport

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// What a device may ask goes by the roles of its certificate, so every
// stream is handed over with the certificate of the connection it came
// on: a seat's is seen as a seat's by the device it asks, and the answer
// to a seat does not make the seat's own view of that device a seat's.
func TestAStreamCarriesTheCertificateOfItsConnection(t *testing.T) {
	n := newTestNet(t, false)
	var mu sync.Mutex
	seen := map[string][]identity.Peer{}
	record := func(who string) func(identity.Peer, string, wire.Stream) {
		return func(p identity.Peer, path string, s wire.Stream) {
			mu.Lock()
			seen[who] = append(seen[who], p)
			mu.Unlock()
			echo(p, path, s)
		}
	}
	whole, wholeKey := n.endpoint(seed(1), true, func(c *Config) { c.OnStream = record("whole") })
	sd, sid := device(t, seed(1), identity.RoleSeat)
	n.permit(sd.ID())
	seat, _ := n.endpoint(seed(9), false, func(c *Config) {
		c.Identity, c.Device, c.OnStream = sid, sd.ID(), record("seat")
	})
	seatKey := sd.ID()

	roundTrip(t, seat, wholeKey, "from a seat")
	roundTrip(t, whole, seatKey, "to a seat")
	// Over the direct path too, once the two have found each other: a
	// connection of its own, with its own handshake.
	eventually(t, 15*time.Second, "a direct path between the two", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, path, err := seat.OpenStream(ctx, wholeKey)
		if err != nil {
			return false
		}
		_, _ = st.Write([]byte("x"))
		_ = st.Close()
		_, _ = io.ReadAll(st)
		return path == PathDirect
	})

	mu.Lock()
	defer mu.Unlock()
	if len(seen["whole"]) < 2 || len(seen["seat"]) < 1 {
		t.Fatalf("streams seen: %d by the whole device, %d by the seat", len(seen["whole"]), len(seen["seat"]))
	}
	for _, p := range seen["whole"] {
		if p.Certificate == nil {
			t.Fatal("a stream was handed over without the certificate of its connection")
		}
		if p.Device != seatKey || p.Member != seed(1).MemberKey() || p.Certificate.Certificate.Device != seatKey {
			t.Fatal("a stream was handed over with another device's certificate")
		}
		if !p.Seat() {
			t.Fatal("a seat's stream was not handed over as a seat's")
		}
	}
	for _, p := range seen["seat"] {
		if p.Certificate == nil {
			t.Fatal("a stream was handed over without the certificate of its connection")
		}
		if p.Device != wholeKey || p.Seat() {
			t.Fatal("a whole device's stream was handed over as a seat's")
		}
	}
}

// Nothing but a test builds a peer by hand without its certificate: a
// peer with none is taken for a device that is no seat, so one built so
// outside a test would be a way around the list a seat is held to.
func TestNoPeerIsBuiltWithoutItsCertificate(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	lit := regexp.MustCompile(`identity\.Peer\{[^}]*\}|\bPeer\{[^}]*\}`)
	files := 0
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files++
		rel, _ := filepath.Rel(root, path)
		inIdentity := strings.HasPrefix(filepath.ToSlash(rel), "internal/identity/")
		for _, m := range lit.FindAllString(string(src), -1) {
			if !strings.HasPrefix(m, "identity.") && !inIdentity {
				continue // another package's own type named Peer
			}
			if m == "identity.Peer{}" || m == "Peer{}" {
				continue // the zero value: nobody
			}
			if !strings.Contains(m, "Certificate:") {
				t.Errorf("%s builds a peer without its certificate: %s", filepath.ToSlash(rel), m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("read %d source files, fewer than the agent has", files)
	}
}
