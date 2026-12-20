package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// gate is a device's socket with a firewall before one address: a packet
// to it goes through, is refused as a firewall on the device refuses it,
// or is kept until the gate is set again.
type gate struct {
	conn *net.UDPConn
	to   string

	mu      sync.Mutex
	mode    int
	held    [][]byte
	refused []time.Time
	passed  int
}

const (
	gateOpen = iota
	gateShut
	gateHold
)

var errShut = errors.New("the way is shut")

func newGate(t *testing.T, to net.Addr) *gate {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &gate{conn: conn, to: to.String(), mode: gateShut}
}

func (g *gate) WriteTo(b []byte, addr net.Addr) (int, error) {
	if addr.String() == g.to {
		g.mu.Lock()
		switch g.mode {
		case gateShut:
			g.refused = append(g.refused, time.Now())
			g.mu.Unlock()
			return 0, errShut
		case gateHold:
			g.held = append(g.held, append([]byte(nil), b...))
			g.mu.Unlock()
			return len(b), nil
		}
		g.passed++
		g.mu.Unlock()
	}
	return g.conn.WriteTo(b, addr)
}

// through is how many packets to the address the open gate let through.
func (g *gate) through() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.passed
}

// set changes what the gate does. What it kept goes out when it opens,
// and nowhere otherwise.
func (g *gate) set(mode int) {
	g.mu.Lock()
	held := g.held
	g.held, g.mode = nil, mode
	g.mu.Unlock()
	if mode != gateOpen {
		return
	}
	to, err := net.ResolveUDPAddr("udp", g.to)
	if err != nil {
		return
	}
	for _, b := range held {
		_, _ = g.conn.WriteTo(b, to)
	}
}

// tries is how many times the address was tried while the gate was shut:
// packets refused within 50 ms of each other are one try.
func (g *gate) tries() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	var last time.Time
	for _, at := range g.refused {
		if n == 0 || at.Sub(last) > 50*time.Millisecond {
			n++
		}
		last = at
	}
	return n
}

// holding is how many packets the gate keeps.
func (g *gate) holding() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.held)
}

func (g *gate) ReadFrom(b []byte) (int, net.Addr, error) { return g.conn.ReadFrom(b) }
func (g *gate) Close() error                             { return g.conn.Close() }
func (g *gate) LocalAddr() net.Addr                      { return g.conn.LocalAddr() }
func (g *gate) SetDeadline(t time.Time) error            { return g.conn.SetDeadline(t) }
func (g *gate) SetReadDeadline(t time.Time) error        { return g.conn.SetReadDeadline(t) }
func (g *gate) SetWriteDeadline(t time.Time) error       { return g.conn.SetWriteDeadline(t) }
func (g *gate) SetReadBuffer(n int) error                { return g.conn.SetReadBuffer(n) }
func (g *gate) SetWriteBuffer(n int) error               { return g.conn.SetWriteBuffer(n) }

// hubSees is how the test network's hub has a device: its carrier, or
// "" when it has no channel of it, and how many channels of it.
func hubSees(n *testNet, dev identity.Key) (carrier string, channels int) {
	for _, c := range n.hub.Status().Clients {
		if c.Device == dev.String() {
			carrier = c.Carrier
			channels++
		}
	}
	return carrier, channels
}

// ghost is a peer no hub has: a session with it has no connection, and
// the hub says it is not there.
func ghost(b byte) identity.Key {
	var k identity.Key
	k[0], k[1] = 0xee, b
	return k
}

// A channel that came up over TCP, because UDP was down when the hub was
// dialled, goes back to UDP once the hub answers there: it tries again
// while it is on TCP, at waits that double, and moves without the
// channel being down in between. Until this, the channel stayed on TCP
// for as long as it lasted, and the hub had no public address of the
// device to give its peers or to pass a port search on with.
func TestAChannelOnTCPMovesToUDPWhenTheHubAnswersThere(t *testing.T) {
	n := newTestNet(t, true)
	g := newGate(t, n.hub.UDPAddr())
	a, ka := n.endpoint(seed(1), true, func(c *Config) { c.socket, c.udpAgain = g, 150*time.Millisecond })
	_, kb := n.endpoint(seed(2), true, nil)
	hub := func() HubStatus { return a.Status().Hubs[0] }
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool { return hub().Up && hub().Carrier == "tcp" })
	if got := roundTrip(t, a, kb, "while the channel is on TCP"); got == "" {
		t.Fatal("no path to the peer while the channel is on TCP")
	}
	// A session that searched in vain while the hub had the device over
	// TCP: the fourth search of it is a quarter of an hour off.
	s := a.Connect(ghost(1)).session
	s.mu.Lock()
	s.seekTries, s.seekNext = 3, time.Now().Add(15*time.Minute)
	s.mu.Unlock()

	// UDP is tried again while it stays shut, further apart each time:
	// after 150 ms, then 300, 600 and 1200, a quarter more at most. That
	// is three or four tries in two and a half seconds, and fourteen at
	// one wait.
	before := g.tries()
	time.Sleep(2500 * time.Millisecond)
	if tries := g.tries() - before; tries < 2 || tries > 6 {
		t.Fatalf("UDP was tried %d times in 2.5 s on TCP; with waits that double from 150 ms it is 3 or 4", tries)
	}
	if st := hub(); !st.Up || st.Carrier != "tcp" || st.Reconnects != 0 {
		t.Fatalf("the channel while UDP stays shut: %+v", st)
	}
	if carrier, channels := hubSees(n, ka); carrier != "tcp" || channels != 1 {
		t.Fatalf("the hub has the device over %q, %d times; want tcp, once", carrier, channels)
	}

	g.set(gateOpen)
	eventually(t, 10*time.Second, "the channel over UDP once the hub answers there", func() bool { return hub().Up && hub().Carrier == "udp" })
	st := hub()
	if st.Reconnects != 0 || st.LastError != "" {
		t.Fatalf("a move was counted as a channel that went down: %d reconnects, last error %q", st.Reconnects, st.LastError)
	}
	eventually(t, 5*time.Second, "the hub has the device over UDP, once", func() bool {
		carrier, channels := hubSees(n, ka)
		return carrier == "udp" && channels == 1
	})
	roundTrip(t, a, kb, "after the move")
	// The search that was a quarter of an hour off starts over.
	s.mu.Lock()
	tries, in := s.seekTries, time.Until(s.seekNext)
	s.mu.Unlock()
	if tries != 0 || in > 2*seekAfter {
		t.Fatalf("after the move the session has %d failed searches and the next in %s; want none, and within %s", tries, in.Round(time.Second), 2*seekAfter)
	}
	// And it stays there: nothing tries again from a channel over UDP.
	since := hub().Since
	time.Sleep(time.Second)
	if st := hub(); !st.Up || st.Carrier != "udp" || !st.Since.Equal(since) || st.Reconnects != 0 {
		t.Fatalf("a second on, the channel over UDP is %+v; it came up at %s", st, since)
	}
	// The channel it moved to ends early: the next time on TCP waits
	// twice as long before its first try.
	c := a.hubList()[0]
	c.goodbye()
	eventually(t, 15*time.Second, "the channel dialled anew", func() bool { return hub().Up && hub().Reconnects == 1 })
	c.mu.Lock()
	first := c.againIn
	c.mu.Unlock()
	if first != 300*time.Millisecond {
		t.Fatalf("after a move that held for a moment the first wait is %s, want twice 150 ms", first)
	}
}

// The first wait is the client's own: after moves that did not hold it
// is long, and a channel on TCP whose first try is an hour off stays on
// TCP with UDP open. When a channel ends and the hub is dialled anew, UDP
// comes first as it always did, and the searches start over for a
// channel over UDP that follows one over TCP, as for one moved to; they
// do not for one that follows a channel over UDP.
func TestTheFirstWaitIsTheClientsOwnAndAChannelDialledAnewStartsTheSearchesOver(t *testing.T) {
	n := newTestNet(t, true)
	g := newGate(t, n.hub.UDPAddr())
	a, _ := n.endpoint(seed(1), true, func(c *Config) { c.socket, c.udpAgain = g, 150*time.Millisecond })
	hub := func() HubStatus { return a.Status().Hubs[0] }
	c := a.hubList()[0]
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool { return hub().Up && hub().Carrier == "tcp" })
	c.mu.Lock()
	c.againIn = time.Hour
	c.mu.Unlock()
	c.goodbye()
	eventually(t, 15*time.Second, "the channel dialled anew, over TCP", func() bool {
		st := hub()
		return st.Up && st.Carrier == "tcp" && st.Reconnects == 1
	})
	g.set(gateOpen)
	time.Sleep(1500 * time.Millisecond)
	if st := hub(); !st.Up || st.Carrier != "tcp" || st.Reconnects != 1 || g.through() != 0 {
		t.Fatalf("with its first try an hour off, the channel is %+v and %d packets went to the hub over UDP", st, g.through())
	}
	s := a.Connect(ghost(1)).session
	ranUp := func() {
		s.mu.Lock()
		s.seekTries, s.seekNext = 4, time.Now().Add(time.Hour)
		s.mu.Unlock()
	}
	searches := func() (int, time.Duration) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.seekTries, time.Until(s.seekNext)
	}
	ranUp()
	c.goodbye()
	eventually(t, 15*time.Second, "the channel dialled anew, over UDP", func() bool {
		st := hub()
		return st.Up && st.Carrier == "udp" && st.Reconnects == 2
	})
	if tries, in := searches(); tries != 0 || in > 2*seekAfter {
		t.Fatalf("on a channel over UDP after one over TCP the session has %d failed searches and the next in %s; want none, and within %s", tries, in.Round(time.Second), 2*seekAfter)
	}
	ranUp()
	c.goodbye()
	eventually(t, 15*time.Second, "the channel dialled anew, over UDP again", func() bool {
		st := hub()
		return st.Up && st.Carrier == "udp" && st.Reconnects == 3
	})
	if tries, in := searches(); tries != 4 || in < 50*time.Minute {
		t.Fatalf("on a channel over UDP after one over UDP the session has %d failed searches and the next in %s; want them as they were", tries, in.Round(time.Second))
	}
}

// A device told to use TCP alone is left there: nothing tries UDP.
func TestADeviceToldTCPOnlyDoesNotTryUDP(t *testing.T) {
	n := newTestNet(t, true)
	g := newGate(t, n.hub.UDPAddr())
	g.set(gateOpen)
	a, _ := n.endpoint(seed(1), true, func(c *Config) { c.socket, c.udpAgain, c.TCPOnly = g, 150*time.Millisecond, true })
	hub := func() HubStatus { return a.Status().Hubs[0] }
	eventually(t, 15*time.Second, "the channel over TCP", func() bool { return hub().Up && hub().Carrier == "tcp" })
	time.Sleep(1500 * time.Millisecond)
	if st := hub(); !st.Up || st.Carrier != "tcp" || st.Reconnects != 0 || g.through() != 0 {
		t.Fatalf("a device told TCP only: %+v, and %d packets went to the hub over UDP", st, g.through())
	}
}

// standIn is something at a UDP address of its own that takes a device
// as the test network's hub does, with the hub's identity, and after
// the device's hello either says nothing or welcomes it. It tells of
// each hello, and of the end of each connection that said one.
func standIn(t *testing.T, n *testNet, welcomes bool) (udp *net.UDPConn, hellos, gone chan struct{}) {
	t.Helper()
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	hellos, gone = make(chan struct{}, 64), make(chan struct{}, 64)
	tr := &quic.Transport{Conn: udp}
	ln, err := tr.Listen(n.hubID.ServerConfig(n.allow), hubQUICConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = ln.Close()
		_ = tr.Close()
		_ = udp.Close()
	})
	go func() {
		for {
			conn, err := ln.Accept(n.ctx)
			if err != nil {
				return
			}
			go func() {
				st, err := conn.AcceptStream(n.ctx)
				if err != nil {
					return
				}
				if typ, _, err := wire.ReadFrame(st); err != nil || typ != wire.FrameHello {
					return
				}
				hellos <- struct{}{}
				if welcomes {
					_ = wire.NewWriter(st).Message(wire.FrameWelcome, wire.Welcome{Observed: conn.RemoteAddr().String(), Carrier: "udp", Time: time.Now()})
				}
				<-conn.Context().Done()
				gone <- struct{}{}
			}()
		}
	}()
	return udp, hellos, gone
}

// A hub that takes the device over UDP and gives it no welcome there
// holds a try for the time a welcome gets and no longer: the channel
// stays on TCP, UDP is tried again, and a channel that ends meanwhile is
// dialled anew. Without that bound the one try never ended, and the
// client waited for it for good when its channel went.
func TestAHubThatGivesNoWelcomeOverUDPHoldsATryNoLongerThanItsTime(t *testing.T) {
	n := newTestNet(t, true)
	udp, hellos, _ := standIn(t, n, false)
	g := newGate(t, udp.LocalAddr())
	addr := HubAddr{Key: n.hubKey, UDP: udp.LocalAddr().String(), TCP: n.hub.TCPAddr().String()}
	a, _ := n.endpoint(seed(1), true, func(c *Config) {
		c.Hubs = []HubAddr{addr}
		c.socket, c.udpAgain, c.greetWait = g, 150*time.Millisecond, 400*time.Millisecond
	})
	hub := func() HubStatus { return a.Status().Hubs[0] }
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool { return hub().Up && hub().Carrier == "tcp" })
	g.set(gateOpen)
	for i := 1; i <= 3; i++ {
		select {
		case <-hellos:
		case <-time.After(15 * time.Second):
			t.Fatalf("try %d over UDP was not made: the one before it has not ended", i)
		}
	}
	if st := hub(); !st.Up || st.Carrier != "tcp" || st.Reconnects != 0 {
		t.Fatalf("the channel beside a hub that gives no welcome over UDP: %+v", st)
	}
	// The channel ends with UDP shut again: it is dialled anew.
	g.set(gateShut)
	a.hubList()[0].goodbye()
	eventually(t, 20*time.Second, "the channel dialled anew, over TCP", func() bool {
		st := hub()
		return st.Up && st.Carrier == "tcp" && st.Reconnects == 1
	})
}

// The device ends its channel on TCP itself when it moves, and does not
// count on the hub to. Here what welcomes it over UDP is not the hub
// that has it over TCP, which therefore closes nothing: that hub is left
// with no channel of the device once the device has moved. A device
// that left the old channel open would stay on it for good, and the one
// it was welcomed on would never be served.
func TestTheDeviceEndsItsChannelOnTCPWhenItMoves(t *testing.T) {
	n := newTestNet(t, true)
	udp, hellos, _ := standIn(t, n, true)
	g := newGate(t, udp.LocalAddr())
	addr := HubAddr{Key: n.hubKey, UDP: udp.LocalAddr().String(), TCP: n.hub.TCPAddr().String()}
	a, ka := n.endpoint(seed(1), true, func(c *Config) {
		c.Hubs = []HubAddr{addr}
		c.socket, c.udpAgain = g, 150*time.Millisecond
	})
	hub := func() HubStatus { return a.Status().Hubs[0] }
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool { return hub().Up && hub().Carrier == "tcp" })
	if carrier, channels := hubSees(n, ka); carrier != "tcp" || channels != 1 {
		t.Fatalf("the hub has the device over %q, %d times; want tcp, once", carrier, channels)
	}
	g.set(gateOpen)
	select {
	case <-hellos:
	case <-time.After(15 * time.Second):
		t.Fatal("UDP was not tried again")
	}
	eventually(t, 10*time.Second, "the channel the device was welcomed on over UDP", func() bool { return hub().Up && hub().Carrier == "udp" })
	if st := hub(); st.Reconnects != 0 {
		t.Fatalf("a move was counted as a channel that went down: %+v", st)
	}
	eventually(t, 5*time.Second, "the hub that had the device over TCP has no channel of it", func() bool {
		_, channels := hubSees(n, ka)
		return channels == 0
	})
}

// The channel on TCP ends while a try over UDP is under way, as it does
// by the hub's own hand when the hub welcomes the device on the other:
// the try is waited for. When the hub answers there, that is the channel
// and nothing counts as down; when it does not, the channel went down
// and is dialled anew.
func TestAChannelThatEndsDuringATryOverUDP(t *testing.T) {
	for _, answers := range []bool{true, false} {
		n := newTestNet(t, true)
		g := newGate(t, n.hub.UDPAddr())
		a, ka := n.endpoint(seed(1), true, func(c *Config) { c.socket, c.udpAgain = g, 150*time.Millisecond })
		hub := func() HubStatus { return a.Status().Hubs[0] }
		eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool { return hub().Up && hub().Carrier == "tcp" })
		// The next try's packets are kept: the try is under way, and
		// neither answered nor refused.
		g.set(gateHold)
		eventually(t, 10*time.Second, "a try over UDP under way", func() bool { return g.holding() > 0 })
		a.hubList()[0].goodbye()
		time.Sleep(300 * time.Millisecond)
		if st := hub(); st.Reconnects != 0 {
			t.Fatalf("answers=%v: the channel was counted down while the try was under way: %+v", answers, st)
		}
		if answers {
			g.set(gateOpen)
			eventually(t, 10*time.Second, "the channel over UDP that the try came to", func() bool { return hub().Up && hub().Carrier == "udp" })
			if st := hub(); st.Reconnects != 0 || st.LastError != "" {
				t.Fatalf("the try came to a channel, and %d reconnects were counted, last error %q", st.Reconnects, st.LastError)
			}
			eventually(t, 5*time.Second, "the hub has the device over UDP, once", func() bool {
				carrier, channels := hubSees(n, ka)
				return carrier == "udp" && channels == 1
			})
			continue
		}
		g.set(gateShut)
		eventually(t, 20*time.Second, "the channel dialled anew, over TCP, after a try that came to nothing", func() bool {
			st := hub()
			return st.Up && st.Carrier == "tcp" && st.Reconnects == 1
		})
	}
}

// A hub that is left while a try over UDP is under way gets no channel
// from that try: what the try comes to is closed.
func TestAHubLeftDuringATryOverUDP(t *testing.T) {
	n := newTestNet(t, true)
	g := newGate(t, n.hub.UDPAddr())
	a, ka := n.endpoint(seed(1), true, func(c *Config) { c.socket, c.udpAgain = g, 150*time.Millisecond })
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool {
		st := a.Status().Hubs[0]
		return st.Up && st.Carrier == "tcp"
	})
	g.set(gateHold)
	eventually(t, 10*time.Second, "a try over UDP under way", func() bool { return g.holding() > 0 })
	a.SetHubs(nil)
	g.set(gateOpen)
	eventually(t, 10*time.Second, "the hub has no channel of the device", func() bool {
		_, channels := hubSees(n, ka)
		return channels == 0
	})
	time.Sleep(1500 * time.Millisecond)
	if carrier, channels := hubSees(n, ka); channels != 0 {
		t.Fatalf("a hub that was left has the device over %q, %d times", carrier, channels)
	}
	if hubs := a.Status().Hubs; len(hubs) != 0 {
		t.Fatalf("the device keeps %d hubs after leaving its one", len(hubs))
	}
}

// A hub that is left while a try awaits its welcome is let go of at
// once, and not when the welcome's time is up: what took the device's
// hello sees the connection end.
func TestAHubLeftWhileATryAwaitsItsWelcomeIsLetGoOfAtOnce(t *testing.T) {
	n := newTestNet(t, true)
	udp, hellos, gone := standIn(t, n, false)
	g := newGate(t, udp.LocalAddr())
	addr := HubAddr{Key: n.hubKey, UDP: udp.LocalAddr().String(), TCP: n.hub.TCPAddr().String()}
	a, _ := n.endpoint(seed(1), true, func(c *Config) {
		c.Hubs = []HubAddr{addr}
		c.socket, c.udpAgain = g, 150*time.Millisecond
	})
	eventually(t, 15*time.Second, "the channel over TCP while UDP is shut", func() bool {
		st := a.Status().Hubs[0]
		return st.Up && st.Carrier == "tcp"
	})
	g.set(gateOpen)
	select {
	case <-hellos:
	case <-time.After(15 * time.Second):
		t.Fatal("UDP was not tried again")
	}
	a.SetHubs(nil)
	select {
	case <-gone:
	case <-time.After(greetWait / 2):
		t.Fatalf("%s after the hub was left, the try that awaited its welcome is still there", greetWait/2)
	}
}

// A try is not begun for a channel that is over. The wait of a try and
// the end of its channel can come at the same moment, and a try begun
// then would be announced to nobody: the client is past the place where
// it asks. What it came to would close the channel the client has
// by then, at the hub, which keeps one channel of a device.
func TestATryIsNotBegunForAChannelThatIsOver(t *testing.T) {
	n := newTestNet(t, true)
	a, _ := n.endpoint(seed(1), true, nil)
	hub := func() HubStatus { return a.Status().Hubs[0] }
	eventually(t, 15*time.Second, "the hub channel", func() bool { return hub().Up })
	since := hub().Since
	// A client of its own for the same hub, with no channel: the one it
	// is told to try from is over.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &hubClient{ep: a, hub: a.hubList()[0].hub, ctx: ctx, cancel: cancel, againIn: time.Millisecond}
	on := &channel{car: &carrier{name: "tcp", stop: func() {}}, w: wire.NewWriter(io.Discard)}
	ended := make(chan struct{})
	go func() {
		c.again(ctx, on, make(chan struct{}))
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("a try went on for a channel that was over")
	}
	c.mu.Lock()
	mv := c.move
	c.mu.Unlock()
	if mv != nil {
		if ch := <-mv; ch != nil {
			ch.car.stop()
		}
		t.Fatal("a try over UDP was made for a channel that was over")
	}
	time.Sleep(300 * time.Millisecond)
	if st := hub(); !st.Up || st.Reconnects != 0 || !st.Since.Equal(since) {
		t.Fatalf("the channel the endpoint has was disturbed: %+v", st)
	}
}

// How long a channel over UDP held says how soon the next channel on TCP
// tries UDP: one the device moved to that ended early doubles the first
// wait, up to an hour, so a network whose UDP comes and goes settles on
// TCP; one that held puts it back. A channel that was dialled over UDP,
// and one over TCP, change nothing.
func TestAMoveThatDidNotHoldIsTriedLaterNextTime(t *testing.T) {
	c := &hubClient{ep: &Endpoint{}, againIn: udpAgain}
	in := func() time.Duration {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.againIn
	}
	moved := &channel{car: &carrier{name: "udp"}, moved: true}
	dialled := &channel{car: &carrier{name: "udp"}}
	tcp := &channel{car: &carrier{name: "tcp"}}
	c.lasted(tcp, time.Hour)
	c.lasted(dialled, time.Second)
	if in() != udpAgain {
		t.Fatalf("a channel over TCP and one dialled over UDP that ended early made the first wait %s", in())
	}
	c.lasted(moved, udpLasted-time.Second)
	if in() != 2*udpAgain {
		t.Fatalf("after a move that did not hold the first wait is %s, want %s", in(), 2*udpAgain)
	}
	c.lasted(tcp, time.Hour)
	if in() != 2*udpAgain {
		t.Fatalf("a channel over TCP changed the first wait to %s", in())
	}
	for i := 0; i < 20; i++ {
		c.lasted(moved, time.Second)
	}
	if in() != udpAgainSlowest {
		t.Fatalf("after many moves that did not hold the first wait is %s, want %s", in(), udpAgainSlowest)
	}
	c.lasted(dialled, udpLasted)
	if in() != udpAgain {
		t.Fatalf("after a channel over UDP that held the first wait is %s, want %s", in(), udpAgain)
	}
	c.lasted(moved, time.Second)
	c.lasted(moved, udpLasted)
	if in() != udpAgain {
		t.Fatalf("after a move that held the first wait is %s, want %s", in(), udpAgain)
	}
}

// Searches start over only where they ran up: a session with a direct
// connection, one that never failed a search, and a search due sooner
// than a new one would be are left as they are.
func TestSearchesStartOverOnlyWhereTheyRanUp(t *testing.T) {
	n := newTestNet(t, false)
	a, _ := n.endpoint(seed(1), true, nil)
	set := func(b byte, tries int, in time.Duration) *session {
		s := a.Connect(ghost(b)).session
		s.mu.Lock()
		s.seekTries, s.seekNext = tries, time.Now().Add(in)
		s.mu.Unlock()
		return s
	}
	ranUp, soon, never := set(1, 3, 15*time.Minute), set(2, 2, 2*time.Second), set(3, 0, 10*time.Minute)
	a.searchAfresh()
	state := func(s *session) (int, time.Duration) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.seekTries, time.Until(s.seekNext)
	}
	if tries, in := state(ranUp); tries != 0 || in > 2*seekAfter || in < seekAfter/2 {
		t.Fatalf("a search that ran up: %d failed, the next in %s; want none, and in about %s", tries, in, seekAfter)
	}
	if tries, in := state(soon); tries != 0 || in > 2*time.Second {
		t.Fatalf("a search due in two seconds: %d failed, the next in %s; want none, and no later than it was", tries, in)
	}
	if tries, in := state(never); tries != 0 || in < 9*time.Minute {
		t.Fatalf("a session that never failed a search: %d failed, the next in %s; want it as it was", tries, in)
	}
}
