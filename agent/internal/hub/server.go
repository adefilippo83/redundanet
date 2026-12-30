// Package hub is the hub mode's rendezvous and relay: it reflects each
// device's public address, introduces pairs, and forwards end-to-end QUIC
// packets it cannot read. It admits only devices the membership policy
// allows, and it never holds a key or a share.
package hub

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Config wires a hub.
type Config struct {
	Identity *identity.TLSIdentity
	Device   identity.Key
	Allow    identity.Allow
	UDP      string // QUIC listener, for example ":4433"
	TCP      string // TLS listener for UDP-blocked devices, "" for none
	// Probe is a second UDP port for the NAT probe (wire/probe.go), ""
	// for none. A hub that cannot open it runs without the probe.
	Probe string
	// ProbeAnswers is how many asks the probe port answers one device at
	// once; zero is probeAnswers. One more is answered every probeRefill.
	ProbeAnswers int
	// WriteTimeout is how long one write to a device may take; zero is
	// writeTimeout.
	WriteTimeout time.Duration
	// OnCensus receives each device's heartbeat; the collector keeps them.
	OnCensus func(peer identity.Peer, carrier string, c wire.Census)
	// OnShares receives a storage node's share census chunks.
	OnShares func(peer identity.Peer, c *wire.ShareCensus)
	// OnTaskReport receives a repair worker's word on a task.
	OnTaskReport func(peer identity.Peer, r *wire.TaskReport)
	// OnRevocation receives a member's signed device revocation a device
	// delivered, verified; the hub's membership keeps it and answers
	// whether it was new, and only a new one is passed on to the other
	// devices. Revocations is what a device that connects is sent, so one
	// that was offline learns what it missed. A revocation that changed
	// the allow policy is followed by Recheck, which is the caller's to
	// call.
	OnRevocation func(peer identity.Peer, r *identity.SignedRevocation) bool
	Revocations  func() []*identity.SignedRevocation
	// OnSeatsEnded and SeatsEnded are the same two for a member's word
	// that every seat it made before a moment is ended (RFC 0007).
	OnSeatsEnded func(peer identity.Peer, r *identity.SignedSeatsEnded) bool
	SeatsEnded   func() []*identity.SignedSeatsEnded
	// Statements says which kinds of signed statements this hub takes
	// from a device, each with the highest number it holds of that kind
	// from it; the welcome carries it. OnStatement receives a statement a
	// device sent, as its bytes, and answers what to acknowledge, nil for
	// nothing. Without them the hub asks for no statement and is sent
	// none.
	Statements  func(peer identity.Peer) map[string]uint64
	OnStatement func(peer identity.Peer, payload []byte) *wire.StatementAck
	Log         *slog.Logger
}

var quicConfig = &quic.Config{
	MaxIdleTimeout:                 30 * time.Second,
	KeepAlivePeriod:                10 * time.Second,
	EnableDatagrams:                true,
	MaxIncomingStreams:             16,
	InitialStreamReceiveWindow:     4 << 20,
	MaxStreamReceiveWindow:         32 << 20,
	InitialConnectionReceiveWindow: 8 << 20,
	MaxConnectionReceiveWindow:     64 << 20,
}

// relayQueue bounds what waits for one device; a slow downlink drops
// packets instead of buffering them.
const relayQueue = 256

// controlQueue bounds the control frames that wait for one device. They
// are few (candidates, pongs, a repair task now and then), so a full queue
// means the device is not reading, and the hub closes its channel.
const controlQueue = 64

// writeTimeout is how long one write to a device may take. A device that
// does not take a frame in that time loses its channel and connects again.
// Config.WriteTimeout replaces it, so tests need not wait for it.
const writeTimeout = 10 * time.Second

// ErrNotReading is the answer for a device whose control queue is full.
var ErrNotReading = errors.New("hub: the device is not reading its channel")

// Server is a running hub.
type Server struct {
	cfg   Config
	log   *slog.Logger
	udp   net.PacketConn
	tr    *quic.Transport
	ln    *quic.Listener
	tcpLn net.Listener
	start time.Time
	// probe is the NAT probe's socket, nil without one; set before the
	// listeners accept and not changed after.
	probe     net.PacketConn
	probePort uint16

	mu      sync.Mutex
	clients map[identity.Key]*client
	roles   map[[2]identity.Key]identity.Key // pair -> dialer, fixed at the first request
	dropped uint64
}

// client is one connected device. Nothing but its own goroutines ever
// waits on its socket: every other part of the hub hands it a frame with
// enqueue, which never blocks, so a device that stops reading costs only
// itself.
type controlFrame struct {
	typ     byte
	payload []byte
}

type client struct {
	peer     identity.Peer
	carrier  string
	w        *wire.Writer
	deadline func(time.Time) error // the write deadline of what w writes to
	wait     time.Duration         // how long one write may take
	conn     *quic.Conn            // datagrams, nil over TCP
	out      chan []byte           // relayed packets
	ctl      chan controlFrame     // control frames, written before relayed packets
	remote   func() string
	locals   []string
	since    time.Time
	close    func()

	mu       sync.Mutex
	bytesIn  uint64
	bytesOut uint64
	drops    uint64
	probed   wire.Allowance // NAT probe asks answered on this channel
	seeks    wire.Allowance // port searches passed on for this device

	probeToken uint64 // what this device's probe packets carry; 0 for none
}

// Start listens and serves until ctx ends or Close is called.
func Start(ctx context.Context, cfg Config) (*Server, error) {
	if cfg.Identity == nil || cfg.Allow == nil {
		return nil, errors.New("hub: identity and allow policy are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.UDP == "" {
		cfg.UDP = ":4433"
	}
	udp, err := net.ListenPacket("udp", cfg.UDP)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, log: cfg.Log.With("component", "hub"), udp: udp, start: time.Now(), clients: map[identity.Key]*client{}, roles: map[[2]identity.Key]identity.Key{}}
	s.tr = &quic.Transport{Conn: udp}
	s.ln, err = s.tr.Listen(cfg.Identity.ServerConfig(cfg.Allow), quicConfig)
	if err != nil {
		_ = udp.Close()
		return nil, err
	}
	if cfg.Probe != "" {
		s.listenProbe(cfg.Probe)
	}
	go s.acceptQUIC(ctx)
	if cfg.TCP != "" {
		s.tcpLn, err = tls.Listen("tcp", cfg.TCP, cfg.Identity.ServerConfig(cfg.Allow))
		if err != nil {
			_ = s.ln.Close()
			_ = udp.Close()
			return nil, err
		}
		go s.acceptTCP(ctx)
	}
	s.log.Info("hub up", "udp", udp.LocalAddr(), "tcp", cfg.TCP, "device", cfg.Device.Short())
	return s, nil
}

// Close tells every device to reconnect now and stops the listeners. Closing
// the listeners alone would leave established connections to die at the
// idle timeout, half a minute a self-update's candidate cannot wait.
func (s *Server) Close() error {
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		c.close()
	}
	if s.tcpLn != nil {
		_ = s.tcpLn.Close()
	}
	_ = s.ln.Close()
	if s.probe != nil {
		_ = s.probe.Close()
	}
	err := s.tr.Close()
	// quic-go closes only sockets it opened itself; this one is ours, and a
	// self-update's candidate binds the same port right after.
	_ = s.udp.Close()
	return err
}

// Recheck runs the allow policy over every connected device again and
// closes the channel of each it no longer admits. Whoever runs the hub
// calls it when the policy changed: when a newly signed manifest is
// applied, and when a revocation it had not seen arrives. A device is held
// to the policy when it makes a channel, and without this a channel that
// was up would stay up, connected and relayed for, for as long as the
// device kept it. An endpoint does the same for its sessions
// (transport.Endpoint.Recheck).
func (s *Server) Recheck() {
	s.mu.Lock()
	clients := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	for _, c := range clients {
		if err := s.cfg.Allow(c.peer); err != nil {
			s.log.Info("device no longer admitted", "device", c.peer.Device.Short(), "err", err)
			c.close()
		}
	}
}

// UDPAddr is the QUIC listener's address.
func (s *Server) UDPAddr() *net.UDPAddr { return s.udp.LocalAddr().(*net.UDPAddr) }

// TCPAddr is the TLS listener's address, nil without one.
func (s *Server) TCPAddr() net.Addr {
	if s.tcpLn == nil {
		return nil
	}
	return s.tcpLn.Addr()
}

func (s *Server) acceptQUIC(ctx context.Context) {
	for {
		conn, err := s.ln.Accept(ctx)
		if err != nil {
			return
		}
		go func() {
			peer, err := identity.PeerFromConnectionState(conn.ConnectionState().TLS)
			if err != nil {
				_ = conn.CloseWithError(1, "bad identity")
				return
			}
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			st, err := conn.AcceptStream(sctx)
			cancel()
			if err != nil {
				_ = conn.CloseWithError(1, "no channel stream")
				return
			}
			var dg *quic.Conn
			if conn.ConnectionState().SupportsDatagrams.Remote {
				dg = conn
			}
			c := &client{peer: *peer, carrier: "udp", w: wire.NewWriter(st), deadline: st.SetWriteDeadline, wait: s.writeWait(), conn: dg, since: time.Now(),
				remote: func() string { return conn.RemoteAddr().String() },
				close:  func() { _ = conn.CloseWithError(0, "replaced") }}
			if dg != nil {
				go func() {
					for {
						b, err := conn.ReceiveDatagram(ctx)
						if err != nil {
							return
						}
						if dst, pkt, err := wire.SplitRelay(b); err == nil {
							s.relay(c, dst, pkt)
						}
					}
				}()
			}
			s.serve(ctx, c, st)
			_ = conn.CloseWithError(0, "bye")
		}()
	}
}

func (s *Server) acceptTCP(ctx context.Context) {
	for {
		raw, err := s.tcpLn.Accept()
		if err != nil {
			return
		}
		go func() {
			tc := raw.(*tls.Conn)
			_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
			if err := tc.HandshakeContext(ctx); err != nil {
				_ = tc.Close()
				return
			}
			_ = tc.SetDeadline(time.Time{})
			peer, err := identity.PeerFromConnectionState(tc.ConnectionState())
			if err != nil {
				_ = tc.Close()
				return
			}
			remote := tc.RemoteAddr().String()
			c := &client{peer: *peer, carrier: "tcp", w: wire.NewWriter(tc), deadline: tc.SetWriteDeadline, wait: s.writeWait(), since: time.Now(),
				remote: func() string { return remote }, close: func() { _ = tc.Close() }}
			s.serve(ctx, c, tc)
			_ = tc.Close()
		}()
	}
}

func (s *Server) serve(ctx context.Context, c *client, r io.Reader) {
	c.out = make(chan []byte, relayQueue)
	c.ctl = make(chan controlFrame, controlQueue)
	c.probed = wire.Allowance{Burst: s.probeAnswers(), Every: probeRefill}
	c.seeks = wire.Allowance{Burst: seekBurst, Every: seekRefill}
	done := make(chan struct{})
	defer close(done)
	go c.writeLoop(done)

	// Hello and Welcome come first, before the device is registered: once
	// it is, a peer's rendezvous may write to it at any moment, and the
	// first frame a device reads must be its Welcome.
	typ, payload, err := wire.ReadFrame(r)
	if err != nil || typ != wire.FrameHello {
		return
	}
	var hello wire.Hello
	if err := identity.UnmarshalLenient(payload, &hello); err != nil {
		return
	}
	c.mu.Lock()
	c.locals = wire.Addrs(hello.Locals, wire.MaxCandidates)
	c.mu.Unlock()
	welcome := wire.Welcome{Observed: c.remote(), Carrier: c.carrier, Time: time.Now()}
	if s.probe != nil && c.carrier == "udp" {
		c.probeToken = probeToken()
		welcome.Probe, welcome.ProbeToken = s.probePort, c.probeToken
	}
	seat, keyless := c.peer.Seat(), c.peer.Keyless()
	if s.cfg.Statements != nil && s.cfg.OnStatement != nil && !seat {
		welcome.Statements = s.cfg.Statements(c.peer)
	}
	if err := c.writeMessage(wire.FrameWelcome, welcome); err != nil {
		return
	}

	id := c.peer.Device
	s.mu.Lock()
	if old := s.clients[id]; old != nil {
		old.close()
	}
	s.clients[id] = c
	s.mu.Unlock()
	s.log.Info("device up", "device", id.Short(), "carrier", c.carrier, "from", c.remote())
	if c.probeToken != 0 {
		go s.knock(c)
	}
	if s.cfg.Revocations != nil {
		// Written here and not queued: the list can be longer than the
		// queue, and this goroutine waits on no socket but its own device's.
		for _, r := range s.cfg.Revocations() {
			if err := c.writeMessage(wire.FrameRevocation, r); err != nil {
				c.close()
				break
			}
		}
	}
	if s.cfg.SeatsEnded != nil {
		for _, r := range s.cfg.SeatsEnded() {
			if err := c.writeMessage(wire.FrameSeatsEnded, r); err != nil {
				c.close()
				break
			}
		}
	}
	defer func() {
		s.mu.Lock()
		if s.clients[id] == c {
			delete(s.clients, id)
			for k := range s.roles {
				if k[0] == id || k[1] == id {
					delete(s.roles, k)
				}
			}
		}
		s.mu.Unlock()
		s.log.Info("device down", "device", id.Short())
	}()

	for {
		typ, payload, err := wire.ReadFrame(r)
		if err != nil {
			return
		}
		// A seat that ends is connected and relayed for until its hour
		// and not after: the channel that outlived it ends here, at its
		// next frame, and at the next recheck when it sends none.
		if seat && c.peer.Certificate.Ended(time.Now()) {
			s.log.Info("a seat has ended", "device", c.peer.Device.Short())
			return
		}
		if seat && !seatFrame(typ) {
			continue
		}
		if keyless && !keylessFrame(typ) {
			continue
		}
		switch typ {
		case wire.FrameHello:
			// A second Hello refreshes the candidates.
			var hello wire.Hello
			if err := identity.UnmarshalLenient(payload, &hello); err != nil {
				return
			}
			c.mu.Lock()
			c.locals = wire.Addrs(hello.Locals, wire.MaxCandidates)
			c.mu.Unlock()
		case wire.FrameConnect:
			var req wire.Connect
			if err := identity.UnmarshalLenient(payload, &req); err != nil {
				return
			}
			s.rendezvous(c, req.Peer)
		case wire.FrameSeek:
			var sk wire.Seek
			if err := identity.UnmarshalLenient(payload, &sk); err != nil {
				return
			}
			s.seek(c, sk)
		case wire.FrameRelay:
			if dst, pkt, err := wire.SplitRelay(payload); err == nil {
				s.relay(c, dst, pkt)
			}
		case wire.FrameCensus:
			var cs wire.Census
			if err := identity.UnmarshalLenient(payload, &cs); err != nil {
				return
			}
			if s.cfg.OnCensus != nil {
				s.cfg.OnCensus(c.peer, c.carrier, cs)
			}
		case wire.FrameShares:
			var sc wire.ShareCensus
			if err := identity.UnmarshalLenient(payload, &sc); err != nil {
				return
			}
			if s.cfg.OnShares != nil {
				s.cfg.OnShares(c.peer, &sc)
			}
		case wire.FrameRevocation:
			rv, err := identity.DecodeRevocation(payload)
			if err != nil {
				return
			}
			if s.cfg.OnRevocation == nil || !s.cfg.OnRevocation(c.peer, rv) {
				continue
			}
			s.mu.Lock()
			others := make([]*client, 0, len(s.clients))
			for _, o := range s.clients {
				if o != c {
					others = append(others, o)
				}
			}
			s.mu.Unlock()
			for _, o := range others {
				_ = o.enqueueMessage(wire.FrameRevocation, rv)
			}
		case wire.FrameSeatsEnded:
			ended, err := identity.DecodeSeatsEnded(payload)
			if err != nil {
				return
			}
			if s.cfg.OnSeatsEnded == nil || !s.cfg.OnSeatsEnded(c.peer, ended) {
				continue
			}
			s.mu.Lock()
			others := make([]*client, 0, len(s.clients))
			for _, o := range s.clients {
				if o != c {
					others = append(others, o)
				}
			}
			s.mu.Unlock()
			for _, o := range others {
				_ = o.enqueueMessage(wire.FrameSeatsEnded, ended)
			}
		case wire.FrameTaskReport:
			var r wire.TaskReport
			if err := identity.UnmarshalLenient(payload, &r); err != nil {
				return
			}
			if s.cfg.OnTaskReport != nil {
				s.cfg.OnTaskReport(c.peer, &r)
			}
		case wire.FrameStatement:
			// A statement that is not taken costs the device nothing but
			// the sending: the channel stays up.
			if s.cfg.OnStatement == nil {
				continue
			}
			if ack := s.cfg.OnStatement(c.peer, payload); ack != nil {
				_ = c.enqueueMessage(wire.FrameStatementAck, ack)
			}
		case wire.FramePing:
			_ = c.enqueue(wire.FramePong, nil)
		case wire.FramePong:
		}
	}
}

// seatFrame says whether a hub takes a frame from a seat (RFC 0005). A
// seat is connected and relayed for, as any device is, and that is all: a
// hub takes from it no census, no share census, no task report, no
// statement, no revocation and no word that seats are ended, so that
// nothing a seat says is on a hub's page or in its report. Any other frame from a seat is dropped unread and
// its channel stays up. A frame added to the protocol is not a seat's
// until it is added here, and to the list TestTheFramesOfASeatArePinned
// keeps.
func seatFrame(typ byte) bool {
	switch typ {
	case wire.FrameHello, wire.FrameConnect, wire.FrameSeek, wire.FrameRelay, wire.FramePing, wire.FramePong:
		return true
	}
	return false
}

// keylessFrame says whether a hub takes a frame from a storage node that
// holds no key (RFC 0006). It takes what a storage node sends: its
// census, its share census, its reports of repair tasks and its
// statements, whose kinds the statement itself is held to. It is
// connected and relayed for. It takes no revocation from it and no word
// that seats are ended: a device that holds no key of its member hands
// over nothing in the member's name. Any other frame from it is dropped unread and its channel stays
// up. A frame added to the protocol is not such a device's until it is
// added here, and to the list TestTheFramesOfAKeylessDeviceArePinned
// keeps.
func keylessFrame(typ byte) bool {
	switch typ {
	case wire.FrameHello, wire.FrameConnect, wire.FrameSeek, wire.FrameRelay, wire.FramePing, wire.FramePong,
		wire.FrameCensus, wire.FrameShares, wire.FrameTaskReport, wire.FrameStatement:
		return true
	}
	return false
}

// ErrNoChannel is Send's answer for a device without a channel right now.
var ErrNoChannel = errors.New("hub: the device has no channel")

// Send queues a control frame for a device on its channel: how the
// collector hands a repair task or a release hint to a storage node. It
// never waits for the device, so it is safe under the caller's own locks;
// nil means queued, not received.
func (s *Server) Send(device identity.Key, typ byte, v any) error {
	s.mu.Lock()
	c := s.clients[device]
	s.mu.Unlock()
	if c == nil {
		return ErrNoChannel
	}
	return c.enqueueMessage(typ, v)
}

func (c *client) candidates() []string {
	out := []string{}
	if c.carrier == "udp" {
		out = append(out, c.remote())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(out, c.locals...)
}

// writeWait is how long one write to a device may take on this hub.
func (s *Server) writeWait() time.Duration {
	if s.cfg.WriteTimeout > 0 {
		return s.cfg.WriteTimeout
	}
	return writeTimeout
}

// write puts one frame on the device's socket within the hub's write wait. Only
// the device's own two goroutines call it: serve, before the device is
// registered and for the revocation list, and writeLoop.
func (c *client) write(typ byte, payload []byte) error {
	if c.deadline != nil {
		_ = c.deadline(time.Now().Add(c.wait))
	}
	return c.w.Frame(typ, payload)
}

func (c *client) writeMessage(typ byte, v any) error {
	b, err := identity.Marshal(v)
	if err != nil {
		return err
	}
	return c.write(typ, b)
}

// enqueue hands the device a control frame without waiting for it. A full
// queue closes the device's channel: it has not read for a long while.
func (c *client) enqueue(typ byte, payload []byte) error {
	select {
	case c.ctl <- controlFrame{typ, payload}:
		return nil
	default:
		c.close()
		return ErrNotReading
	}
}

func (c *client) enqueueMessage(typ byte, v any) error {
	b, err := identity.Marshal(v)
	if err != nil {
		return err
	}
	return c.enqueue(typ, b)
}

// writeLoop is the one writer of a registered device: control frames
// first, then relayed packets. A write that fails or runs out of time
// closes the whole connection, since a frame may be half written.
func (c *client) writeLoop(done <-chan struct{}) {
	control := func(f controlFrame) bool {
		if err := c.write(f.typ, f.payload); err != nil {
			c.close()
			return false
		}
		return true
	}
	for {
		select {
		case <-done:
			return
		case f := <-c.ctl:
			if !control(f) {
				return
			}
			continue
		default:
		}
		select {
		case <-done:
			return
		case f := <-c.ctl:
			if !control(f) {
				return
			}
		case b := <-c.out:
			if c.conn != nil && c.conn.SendDatagram(b) == nil {
				continue
			}
			if err := c.write(wire.FrameRelay, b); err != nil {
				c.close()
				return
			}
		}
	}
}

func pairKey(a, b identity.Key) [2]identity.Key {
	if b.Less(a) {
		a, b = b, a
	}
	return [2]identity.Key{a, b}
}

// rendezvous answers both parties. The first device to ask for a pair
// dials, and the role holds until one of the two drops its channel.
func (s *Server) rendezvous(c *client, peerID identity.Key) {
	s.mu.Lock()
	peer := s.clients[peerID]
	k := pairKey(c.peer.Device, peerID)
	dialer, ok := s.roles[k]
	if !ok && peer != nil {
		dialer = c.peer.Device
		s.roles[k] = dialer
	}
	cDials := !ok || dialer == c.peer.Device
	s.mu.Unlock()
	if peer == nil {
		_ = c.enqueueMessage(wire.FrameCandidates, wire.Candidates{Peer: peerID, Dialer: cDials})
		return
	}
	_ = c.enqueueMessage(wire.FrameCandidates, wire.Candidates{Peer: peerID, Addrs: peer.candidates(), Dialer: cDials, Online: true})
	_ = peer.enqueueMessage(wire.FrameCandidates, wire.Candidates{Peer: c.peer.Device, Addrs: c.candidates(), Dialer: !cDials, Online: true})
}

// seek passes one side's half of a port search (wire/seek.go) on to the
// peer it names. The address in it is the one this hub sees the sender's
// channel at, whatever the sender wrote: a device can point a peer's
// search at its own public address and at no other. Only a device on the
// UDP carrier has an address a search can reach.
func (s *Server) seek(c *client, sk wire.Seek) {
	from, err := netip.ParseAddrPort(c.remote())
	if err != nil || c.carrier != "udp" || sk.Peer == c.peer.Device {
		return
	}
	c.mu.Lock()
	ok := c.seeks.Take(time.Now())
	c.mu.Unlock()
	s.mu.Lock()
	peer := s.clients[sk.Peer]
	s.mu.Unlock()
	if !ok || peer == nil {
		return
	}
	sk.Peer, sk.Addr, sk.Spans = c.peer.Device, from.Addr().Unmap().String(), wire.Spans(sk.Spans)
	sk.Opened = wire.Openings(sk.Opened)
	_ = peer.enqueueMessage(wire.FrameSeek, sk)
}

func (s *Server) relay(src *client, dst identity.Key, pkt []byte) {
	s.mu.Lock()
	peer := s.clients[dst]
	if peer == nil {
		s.dropped++
	}
	s.mu.Unlock()
	if peer == nil {
		return
	}
	select {
	case peer.out <- wire.RelayPayload(src.peer.Device, pkt):
	default:
		peer.mu.Lock()
		peer.drops++
		peer.mu.Unlock()
		return
	}
	n := uint64(len(pkt))
	src.mu.Lock()
	src.bytesIn += n
	src.mu.Unlock()
	peer.mu.Lock()
	peer.bytesOut += n
	peer.mu.Unlock()
}

// ClientStatus is one connected device.
type ClientStatus struct {
	Device   string    `json:"device"`
	Member   string    `json:"member"`
	Carrier  string    `json:"carrier"`
	Observed string    `json:"observed"`
	Since    time.Time `json:"since"`
	BytesIn  uint64    `json:"relayed_bytes_in"`
	BytesOut uint64    `json:"relayed_bytes_out"`
	Drops    uint64    `json:"relay_drops"`
}

// Status is the hub's snapshot.
type Status struct {
	Device  string         `json:"device"`
	Uptime  time.Duration  `json:"uptime"`
	Clients []ClientStatus `json:"clients"`
	Dropped uint64         `json:"dropped_for_offline_peers"`
}

// Status snapshots the hub.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Status{Device: s.cfg.Device.String(), Uptime: time.Since(s.start), Dropped: s.dropped}
	for _, c := range s.clients {
		c.mu.Lock()
		st.Clients = append(st.Clients, ClientStatus{Device: c.peer.Device.String(), Member: c.peer.Member.String(), Carrier: c.carrier, Observed: c.remote(), Since: c.since, BytesIn: c.bytesIn, BytesOut: c.bytesOut, Drops: c.drops})
		c.mu.Unlock()
	}
	return st
}
