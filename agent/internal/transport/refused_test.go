package transport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A peer that refuses a seat's certificate refuses it at the next
// handshake too: a storage device from before the certificate's form, or
// any device once the seat has ended. The session of a device on a seat
// leaves it alone for a while, and for longer each time, where it used
// to dial it again at every answer to a punch, several times a second.
func TestAPeerThatRefusesTheCertificateIsLeftAlone(t *testing.T) {
	first, most := refusedFirst, refusedMost
	refusedFirst, refusedMost = 700*time.Millisecond, 1400*time.Millisecond
	t.Cleanup(func() { refusedFirst, refusedMost = first, most })

	n := newTestNet(t, false)
	d, id := device(t, seed(1), identity.RoleClient)
	asking := d.ID()
	n.permit(asking)
	// The device that is asked admits everybody the network does, but for
	// the one that asks: as a storage device does that cannot read its
	// certificate.
	_, askedKey := n.endpoint(seed(2), true, func(c *Config) {
		c.Allow = func(p identity.Peer) error {
			if p.Device == asking {
				return errNotAllowed
			}
			return n.allow(p)
		}
	})
	ep, _ := n.endpoint(seed(9), false, func(c *Config) { c.Identity, c.Device, c.Seat = id, d.ID(), true })

	events := func() []Event {
		for _, s := range ep.Status().Sessions {
			if s.Peer == askedKey.String() {
				return s.Events
			}
		}
		return nil
	}
	const refusal = "refused this device's certificate: not dialled again for "
	refusals := func() (at []time.Time, waits []time.Duration) {
		for _, e := range events() {
			if _, rest, ok := strings.Cut(e.What, refusal); ok {
				w, err := time.ParseDuration(rest)
				if err != nil {
					t.Fatalf("the session's line does not say for how long: %q", e.What)
				}
				at, waits = append(at, e.Time), append(waits, w)
			}
		}
		return at, waits
	}
	ep.Connect(askedKey)
	// The second try comes with an answer to a punch once the first wait
	// is over, or with the next rendezvous.
	eventually(t, 40*time.Second, "the session to say twice that it was refused", func() bool {
		at, _ := refusals()
		return len(at) >= 2
	})
	at, waits := refusals()
	if waits[0] != refusedFirst || waits[1] != refusedMost {
		t.Fatalf("the peer was left alone for %v and then %v, want %v and then %v", waits[0], waits[1], refusedFirst, refusedMost)
	}
	// The line is written before the connection is given up, and nothing
	// is dialled while the peer is left alone. So after a refusal at most
	// one connection comes up before the wait is over: the other path of
	// the same try, which was dialled before the refusal was known. This
	// goes by the times the session wrote down, not by how fast the test
	// ran.
	all := events()
	for i, r := range at {
		till := r.Add(waits[i])
		up := 0
		for _, e := range all {
			if strings.Contains(e.What, "connection up") && e.Time.After(r) && e.Time.Before(till) {
				up++
			}
		}
		if up > 1 {
			t.Fatalf("%d connections came up while the peer was left alone after refusal %d, want at most the other path of the same try", up, i+1)
		}
	}
	ups := 0
	for _, e := range all {
		if strings.Contains(e.What, "connection up") {
			ups++
		}
	}
	if ups > 2*len(at)+2 {
		t.Fatalf("%d connections to a peer that refused %d tries, want two a try at most", ups, len(at))
	}
}

// A request to a peer that refused the certificate is not made to wait
// for a connection that nobody is making. Each try brings a connection
// up for the moment the peer takes to refuse it, so by the time since
// the last one such a peer never counts as out of reach, and a read that
// asks every storage device waited its whole deadline on the one that
// refuses: thirty seconds a read, on a test network with one storage
// device of the last release.
func TestARequestToAPeerThatRefusedDoesNotWait(t *testing.T) {
	first := refusedFirst
	refusedFirst = time.Minute
	t.Cleanup(func() { refusedFirst = first })

	n := newTestNet(t, false)
	d, id := device(t, seed(1), identity.RoleClient)
	asking := d.ID()
	n.permit(asking)
	_, askedKey := n.endpoint(seed(2), true, func(c *Config) {
		c.Allow = func(p identity.Peer) error {
			if p.Device == asking {
				return errNotAllowed
			}
			return n.allow(p)
		}
	})
	ep, _ := n.endpoint(seed(9), false, func(c *Config) { c.Identity, c.Device, c.Seat = id, d.ID(), true })
	// A peer nobody asked for yet is not known to be out of reach.
	if ep.NoPath(askedKey) {
		t.Fatal("a peer that was never asked for has no path")
	}
	ep.Connect(askedKey)
	eventually(t, 40*time.Second, "the session to say that it was refused", func() bool {
		for _, s := range ep.Status().Sessions {
			if s.Peer != askedKey.String() {
				continue
			}
			for _, e := range s.Events {
				if strings.Contains(e.What, "refused this device's certificate") {
					return true
				}
			}
		}
		return false
	})
	// The other path of the same try may still be coming up: it is
	// refused as the first was, and then nothing is.
	eventually(t, 20*time.Second, "the peer to count as out of reach", func() bool { return ep.NoPath(askedKey) })
	for i := 0; i < 3; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		began := time.Now()
		st, _, err := ep.OpenStream(ctx, askedKey)
		took := time.Since(began)
		cancel()
		if err == nil {
			st.Close()
			t.Fatal("a stream was opened to a peer that refuses this device")
		}
		if !errors.Is(err, ErrNoPath) || !strings.Contains(err.Error(), "refused this device's certificate") {
			t.Fatalf("a request to a peer that refused: %v, want the answer that there is no path", err)
		}
		// noPathWait is what a peer long out of reach costs a request,
		// and this one is to cost less than that.
		if took >= noPathWait {
			t.Fatalf("a request to a peer that refused waited %v", took)
		}
	}
	if !ep.NoPath(askedKey) {
		t.Fatal("the peer stopped counting as out of reach while it is left alone")
	}
}

// Only a device on a seat leaves such a peer alone. Any other device
// dials as it always did: one that was admitted a moment ago is refused
// only until its peers have the manifest, and is not to wait longer
// than that.
func TestADeviceThatIsNoSeatDialsAsBefore(t *testing.T) {
	n := newTestNet(t, false)
	d, id := device(t, seed(1), identity.RoleClient)
	asking := d.ID()
	n.permit(asking)
	var mu sync.Mutex
	refuse := true
	_, askedKey := n.endpoint(seed(2), true, func(c *Config) {
		c.Allow = func(p identity.Peer) error {
			mu.Lock()
			defer mu.Unlock()
			if refuse && p.Device == asking {
				return errNotAllowed
			}
			return n.allow(p)
		}
	})
	ep, _ := n.endpoint(seed(9), false, func(c *Config) { c.Identity, c.Device = id, d.ID() })
	said := func(what string) int {
		c := 0
		for _, s := range ep.Status().Sessions {
			if s.Peer != askedKey.String() {
				continue
			}
			for _, e := range s.Events {
				if strings.Contains(e.What, what) {
					c++
				}
			}
		}
		return c
	}
	ep.Connect(askedKey)
	eventually(t, 15*time.Second, "the peer to refuse two connections", func() bool { return said("bad certificate") >= 2 })
	if said("refused this device's certificate") != 0 {
		t.Fatal("a device that is no seat left a peer alone")
	}
	if ep.NoPath(askedKey) {
		t.Fatal("a device that is no seat counts a peer that refused it as out of reach")
	}
	// The peer has the manifest now, and the device is with it at the
	// next try, not after a wait.
	mu.Lock()
	refuse = false
	mu.Unlock()
	roundTrip(t, ep, askedKey, "admitted")
}

// What tells a refusal of the certificate from any other end of a
// connection: only the alerts TLS has for a certificate, and only when
// the other end sent them.
func TestWhatCountsAsARefusalOfTheCertificate(t *testing.T) {
	if refusedCertificate(nil) || refusedCertificate(errNotAllowed) {
		t.Fatal("an error that is no transport error counts as a refusal")
	}
	alert := func(code uint8, remote bool) error {
		return fmt.Errorf("closed: %w", &quic.TransportError{Remote: remote, ErrorCode: quic.TransportErrorCode(0x100 + uint64(code))})
	}
	for _, code := range []uint8{42, 43, 44, 45, 46, 48, 49} {
		if !refusedCertificate(alert(code, true)) {
			t.Errorf("alert %d from the other end is no refusal", code)
		}
		if refusedCertificate(alert(code, false)) {
			t.Errorf("alert %d of this end counts as a refusal by the other", code)
		}
	}
	for _, code := range []uint8{0, 10, 40, 47, 50, 80, 120} {
		if refusedCertificate(alert(code, true)) {
			t.Errorf("alert %d, which is about no certificate, counts as a refusal", code)
		}
	}
	if refusedCertificate(&quic.TransportError{Remote: true, ErrorCode: quic.TransportErrorCode(0x0a)}) {
		t.Error("a transport error that is no alert counts as a refusal")
	}
	// The close by which the other end says that it looked again and no
	// longer admits this device is one; any other close is none, and
	// neither is this end's own.
	if !refusedCertificate(fmt.Errorf("closed: %w", &quic.ApplicationError{Remote: true, ErrorCode: notAdmitted})) {
		t.Error("the other end's word that it no longer admits this device is no refusal")
	}
	if refusedCertificate(&quic.ApplicationError{Remote: false, ErrorCode: notAdmitted}) {
		t.Error("this end's own close counts as a refusal by the other")
	}
	for _, code := range []quic.ApplicationErrorCode{0, 1, 2, 3, 5} {
		if refusedCertificate(&quic.ApplicationError{Remote: true, ErrorCode: code}) {
			t.Errorf("a close with the code %d counts as a refusal", code)
		}
	}
}

// A peer that looks again and no longer admits a seat, because the seat
// ended, its issuer was revoked or its member ended it, closes the
// connections it has and says why. The device on the seat takes that as
// it takes a refusal at the handshake: a request to that peer is
// answered at once, where it waited its whole deadline for a connection
// that the peer would not take (42 seconds for the first request of a
// program on a test network).
func TestAPeerThatNoLongerAdmitsASeat(t *testing.T) {
	first := refusedFirst
	refusedFirst = time.Second
	t.Cleanup(func() { refusedFirst = first })

	n := newTestNet(t, false)
	d, id := device(t, seed(1), identity.RoleClient)
	asking := d.ID()
	n.permit(asking)
	var mu sync.Mutex
	refuse := false
	asked, askedKey := n.endpoint(seed(2), true, func(c *Config) {
		c.Allow = func(p identity.Peer) error {
			mu.Lock()
			defer mu.Unlock()
			if refuse && p.Device == asking {
				return errNotAllowed
			}
			return n.allow(p)
		}
	})
	ep, _ := n.endpoint(seed(9), false, func(c *Config) { c.Identity, c.Device, c.Seat = id, d.ID(), true })
	roundTrip(t, ep, askedKey, "admitted")
	if ep.NoPath(askedKey) {
		t.Fatal("a peer with a connection has no path")
	}
	mu.Lock()
	refuse = true
	mu.Unlock()
	asked.Recheck()
	eventually(t, 20*time.Second, "the peer to count as out of reach", func() bool { return ep.NoPath(askedKey) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	began := time.Now()
	st, _, err := ep.OpenStream(ctx, askedKey)
	took := time.Since(began)
	cancel()
	if err == nil {
		st.Close()
		t.Fatal("a stream was opened to a peer that no longer admits this device")
	}
	if !errors.Is(err, ErrNoPath) || !strings.Contains(err.Error(), "refused this device's certificate") || took >= noPathWait {
		t.Fatalf("a request to a peer that no longer admits this device: %v after %v, want the answer that there is no path, at once", err, took)
	}
	// The peer takes the device back, and the device is with it again
	// once it dials: at the next rendezvous after its wait.
	mu.Lock()
	refuse = false
	mu.Unlock()
	eventually(t, 90*time.Second, "the device to be with the peer again", func() bool { return ep.Connected(askedKey) })
	if ep.NoPath(askedKey) {
		t.Fatal("a peer that took the device back still counts as out of reach")
	}
	roundTrip(t, ep, askedKey, "admitted again")
}
