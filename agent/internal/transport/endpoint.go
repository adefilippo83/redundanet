// Package transport is the userspace mesh of RFC 0001: one UDP socket, QUIC
// with the device key as the TLS identity, the hub as rendezvous and relay,
// a direct path when the NATs allow one.
//
// A session with a peer holds up to two QUIC connections, one through the
// relay and one direct. New streams open on the best live connection;
// streams already open stay on theirs until they end, so a path that dies
// takes its streams with it and the request layer retries on the other.
// That is the resume-within-seconds property the RFC asks for, without QUIC
// path migration, which quic-go cannot do off a dead path (see the G0
// decision record).
//
// quic-go owns the raw socket, so it keeps its batching and buffer sizing;
// punch packets, the only non-QUIC traffic, come back through its
// ReadNonQUICPacket. Relayed connections live on a second, virtual packet
// conn fed by the hub channel.
package transport

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/portmap"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Path kinds.
const (
	PathRelay  = "relay"
	PathDirect = "direct"
)

// Config wires an endpoint.
type Config struct {
	Identity *identity.TLSIdentity
	Device   identity.Key
	Allow    identity.Allow // the membership policy; every connection passes it
	Hubs     []HubAddr
	Listen   string // UDP address to bind, default ":0"
	// UDPPort is a port the member forwards on their router to this device;
	// advertised with the hub-observed address as a candidate.
	UDPPort int
	// PortMap asks the router for a mapping with PCP, NAT-PMP or UPnP.
	PortMap bool
	// RouterAddress asks the home router which address it holds outside
	// and opens nothing on it; false when the router does not say. The
	// NAT probe uses it to tell a home router's address from a
	// carrier's. nil: the router is not asked.
	RouterAddress func(context.Context) (netip.Addr, bool)
	// CarrierPCP asks whether anything upstream answers the port control
	// protocol at its well-known address, and opens nothing. It is asked
	// together with RouterAddress.
	CarrierPCP func(context.Context) bool
	// TCPOnly never tries UDP to a hub (a network that blocks it).
	TCPOnly bool
	// LoopbackCandidates advertises 127.0.0.1 too, for tests on one machine.
	LoopbackCandidates bool
	// Seat says this device runs on a seat. A peer that closes a
	// connection over a seat's certificate is left alone for a while,
	// and for longer each time (session.go): a seat is refused as a
	// matter of course, at its end and by a storage device from before
	// seats that end, and by then every try is a handshake for nothing.
	// Every other device dials as it always did: one that was admitted
	// a moment ago is refused only until its peers have the manifest.
	Seat bool
	// OnStream handles a stream a peer opened.
	OnStream func(peer identity.Peer, path string, s wire.Stream)
	// Census, when set, supplies the device-level fields of the heartbeat
	// sent to each hub; the endpoint adds the peers itself.
	Census func() wire.Census
	// ShareCensus, when set, tells a storage node's share census since a
	// generation: it hands frame one part after another and returns the
	// generation the census is of, or since itself, with no part, when
	// nothing moved. The endpoint sends each part on to the hub as it
	// comes, cut to what a frame takes, so a store of any size is told
	// without being held in memory; it marks the last. It asks whenever
	// the generation may have moved, and from zero on every new channel.
	ShareCensus func(since uint64, frame func(*wire.ShareCensus) error) (generation uint64, err error)
	// OnRevocation receives a member's signed device revocation a hub
	// sent, verified; the membership applies and keeps it.
	OnRevocation func(r *identity.SignedRevocation)
	// OnSeatsEnded receives a member's signed word that every seat it
	// made before a moment is ended, which a hub sent, verified; the
	// membership applies and keeps it.
	OnSeatsEnded func(r *identity.SignedSeatsEnded)
	// OnTask receives a repair task a hub sent; report answers that hub on
	// the same channel. It must not block: the worker queues the task.
	OnTask func(t *wire.RepairTask, report func(*wire.TaskReport) error)
	// OnRelease receives a hub's hint that this node holds a surplus share.
	OnRelease func(h *wire.ReleaseHint)
	// Statements is asked when the channel to a hub that takes signed
	// statements comes up: held is what the hub's welcome said, the kinds
	// it takes and the highest number it holds of each from this device,
	// and the answer is what to send it, each a statement as it travels.
	// OnStatementAck is told what a hub says it has kept. Without
	// Statements nothing is sent.
	Statements     func(held map[string]uint64) [][]byte
	OnStatementAck func(ack wire.StatementAck)
	Log            *slog.Logger

	// socket and fresh stand in for the mesh socket and for the sockets
	// the NAT probe opens, in tests that put a router of their own in
	// between.
	socket net.PacketConn
	fresh  func() (net.PacketConn, error)
	// seekAfter replaces how long ordinary punching gets before a port
	// search (seek.go), in tests.
	seekAfter time.Duration
	// udpAgain replaces how long a hub channel on TCP waits before it
	// tries UDP again, and greetWait how long a hub has to welcome the
	// device on a carrier dialled for that (hubclient.go), in tests.
	udpAgain  time.Duration
	greetWait time.Duration
}

// Endpoint is one device's presence on the mesh.
type Endpoint struct {
	cfg Config
	log *slog.Logger
	// How long a device on a seat leaves a peer that refused it alone,
	// as the endpoint found them when it was made.
	refusedFirst, refusedMost, refusedForgot time.Duration
	udp                                      net.PacketConn // a *net.UDPConn outside tests
	tr                                       *quic.Transport
	ln                                       *quic.Listener

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	hubs     []*hubClient
	sessions map[identity.Key]*session
	mapped   []string

	nat natState // what the hub's probe said about this device's router
	// seeking is held by the one port search under way: two at once would
	// move the router's port counter under each other.
	seeking sync.Mutex
}

// peerQUICConfig: notice a dead peer in 20 s and keep NAT mappings warm.
var peerQUICConfig = &quic.Config{
	MaxIdleTimeout:                 20 * time.Second,
	KeepAlivePeriod:                5 * time.Second,
	MaxIncomingStreams:             1024,
	InitialStreamReceiveWindow:     4 << 20,
	MaxStreamReceiveWindow:         32 << 20,
	InitialConnectionReceiveWindow: 8 << 20,
	MaxConnectionReceiveWindow:     64 << 20,
}

// relayedQUICConfig keeps packets small enough for one hub datagram.
var relayedQUICConfig = func() *quic.Config {
	c := *peerQUICConfig
	c.InitialPacketSize = 1200
	c.DisablePathMTUDiscovery = true
	return &c
}()

// Start binds the socket, connects to the hubs and listens for peers.
func Start(ctx context.Context, cfg Config) (*Endpoint, error) {
	if cfg.Identity == nil || cfg.Allow == nil {
		return nil, errors.New("transport: identity and allow policy are required")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Listen == "" {
		cfg.Listen = ":0"
	}
	udp := cfg.socket
	if udp == nil {
		addr, err := net.ResolveUDPAddr("udp", cfg.Listen)
		if err != nil {
			return nil, err
		}
		if udp, err = net.ListenUDP("udp", addr); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	ep := &Endpoint{cfg: cfg, log: cfg.Log.With("component", "transport"), udp: udp, ctx: ctx, cancel: cancel, sessions: map[identity.Key]*session{},
		refusedFirst: refusedFirst, refusedMost: refusedMost, refusedForgot: refusedForgot}
	ep.tr = &quic.Transport{Conn: udp}
	ln, err := ep.tr.Listen(cfg.Identity.ServerConfig(cfg.Allow), peerQUICConfig)
	if err != nil {
		cancel()
		_ = udp.Close()
		return nil, err
	}
	ep.ln = ln
	go ep.acceptLoop(ctx, ln, PathDirect)
	go ep.punchLoop(ctx)
	if cfg.PortMap {
		go ep.portMap(ctx)
	}
	for _, h := range cfg.Hubs {
		c := ep.newHub(h)
		ep.hubs = append(ep.hubs, c)
		go c.run()
	}
	ep.log.Info("endpoint up", "udp", udp.LocalAddr(), "device", cfg.Device.Short())
	return ep, nil
}

// Close stops everything, telling each hub goodbye first so its view of
// this device is current at once.
func (e *Endpoint) Close() error {
	e.cancel()
	for _, h := range e.hubList() {
		h.goodbye()
	}
	_ = e.ln.Close()
	err := e.tr.Close()
	// quic-go closes only sockets it opened itself; this one is ours, and a
	// device with a fixed forwarded port must free it for the update's
	// candidate.
	_ = e.udp.Close()
	return err
}

func (e *Endpoint) newHub(h HubAddr) *hubClient {
	ctx, cancel := context.WithCancel(e.ctx)
	return &hubClient{ep: e, hub: h, ctx: ctx, cancel: cancel, againIn: e.udpAgain()}
}

// SetHubs makes the hub channels those of a newly signed manifest, in its
// order: a channel is opened to a hub it adds, the one to a hub it no
// longer lists is closed with a goodbye, and a hub whose addresses changed
// is left and dialled at the new ones. A hub listed as before keeps the
// channel it has.
func (e *Endpoint) SetHubs(hubs []HubAddr) {
	e.mu.Lock()
	if e.ctx.Err() != nil {
		e.mu.Unlock()
		return
	}
	kept := map[*hubClient]bool{}
	var next, added []*hubClient
	for _, h := range hubs {
		var c *hubClient
		for _, have := range e.hubs {
			if have.hub == h && !kept[have] {
				c = have
				break
			}
		}
		if c == nil {
			c = e.newHub(h)
			added = append(added, c)
		}
		kept[c] = true
		next = append(next, c)
	}
	var left []*hubClient
	for _, have := range e.hubs {
		if !kept[have] {
			left = append(left, have)
		}
	}
	e.hubs = next
	e.mu.Unlock()
	for _, c := range left {
		e.log.Info("hub left: the manifest no longer lists it as it was", "hub", c.hub.Key.Short())
		c.leave()
	}
	for _, c := range added {
		e.log.Info("hub added by the manifest", "hub", c.hub.Key.Short())
		go c.run()
	}
}

// LocalAddr is the UDP socket's address.
func (e *Endpoint) LocalAddr() *net.UDPAddr { return e.udp.LocalAddr().(*net.UDPAddr) }

// Connect starts, or returns, the session with a peer and marks it wanted.
// ErrSelf answers OpenStream for this device's own key. A device does not
// dial itself: a session to oneself files both ends of the same connection
// and replaces one with the other for ever. Its own server is reached in
// process by the caller (the share protocol's LocalOpener).
var ErrSelf = errors.New("transport: this device does not open streams to itself")

func (e *Endpoint) Connect(peer identity.Key) *Session {
	if peer == e.cfg.Device {
		// No session and no rendezvous with oneself; a handle that reports
		// no path, for callers that connect to every server in a manifest.
		return &Session{&session{ep: e, peer: peer, ctx: e.ctx, stop: func() {}, seen: map[string]bool{}, dialing: map[string]bool{}, created: time.Now()}}
	}
	s := e.session(peer, true)
	s.mu.Lock()
	s.wanted = true
	s.mu.Unlock()
	return &Session{s}
}

// ErrNoPath answers OpenStream for a peer that has had no connection for
// some time and gained none in the short wait a request gives it.
var ErrNoPath = errors.New("transport: the peer has not been reachable for some time")

// NoPath reports whether a request to the peer would end in ErrNoPath: it
// has no connection now and has had none for noPathAfter. A caller that
// asks every server the same question, and can do without one, leaves
// such a peer out in place of giving it noPathWait at each question. A
// peer that refused the certificate of a device on a seat is such a peer
// until a connection to it is filed again. A peer this endpoint keeps no
// session with is not known to be out of reach, and neither is this
// device.
func (e *Endpoint) NoPath(peer identity.Key) bool {
	if peer == e.cfg.Device {
		return false
	}
	s := e.session(peer, false)
	if s == nil {
		return false
	}
	if conn, _ := s.best(); conn != nil {
		return false
	}
	return s.noPath()
}

// Connected reports whether this endpoint has a connection to the peer
// now. A caller that found a server silent holds it so only while it is
// connected: without a connection the server is being reached again, and
// OpenStream's wait for that is the one to have.
func (e *Endpoint) Connected(peer identity.Key) bool {
	if peer == e.cfg.Device {
		return true
	}
	s := e.session(peer, false)
	if s == nil {
		return false
	}
	conn, _ := s.best()
	return conn != nil
}

// OpenStream opens a stream to peer on the best live path, waiting for a
// connection first: up to the context's deadline for a peer that was
// connected until a moment ago or was only just asked for, and a short
// moment for one that has been out of reach for a while, so that one
// server that is off does not cost every request its whole deadline.
func (e *Endpoint) OpenStream(ctx context.Context, peer identity.Key) (wire.Stream, string, error) {
	if peer == e.cfg.Device {
		return nil, "", ErrSelf
	}
	s := e.Connect(peer).session
	start := time.Now()
	for {
		// Taken before the look, so that a connection filed in between
		// is not waited for.
		up := s.connUp()
		if conn, path := s.best(); conn != nil {
			st, err := conn.OpenStreamSync(ctx)
			if err == nil {
				return st, path, nil
			}
			if ctx.Err() != nil {
				return nil, "", err
			}
			// That connection just died; the loop picks the other one.
		} else if s.refusedNow() {
			return nil, "", fmt.Errorf("%s refused this device's certificate: %w", peer.Short(), ErrNoPath)
		} else if time.Since(start) > noPathWait && s.noPath() {
			return nil, "", fmt.Errorf("no connection to %s: %w", peer.Short(), ErrNoPath)
		}
		select {
		case <-ctx.Done():
			return nil, "", fmt.Errorf("no connection to %s: %w", peer.Short(), ctx.Err())
		case <-up:
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// SendSeatsEnded hands a member's signed word that every seat it made
// before a moment is ended to every hub whose channel is up, which keeps
// it and spreads it; the count is how many took it.
func (e *Endpoint) SendSeatsEnded(r *identity.SignedSeatsEnded) int {
	n := 0
	for _, h := range e.hubList() {
		if h.sendMessage(wire.FrameSeatsEnded, r) == nil {
			n++
		}
	}
	return n
}

// SendRevocation hands a signed device revocation to every hub whose
// channel is up, which keeps it and spreads it; the count is how many
// took it.
func (e *Endpoint) SendRevocation(r *identity.SignedRevocation) int {
	n := 0
	for _, h := range e.hubList() {
		if h.sendMessage(wire.FrameRevocation, r) == nil {
			n++
		}
	}
	return n
}

// SendStatement hands a signed statement to every hub whose channel is up
// and whose welcome said it takes the kind; the count is how many were
// sent it. A hub that was down gets it when its channel comes up, from
// what Config.Statements answers then.
func (e *Endpoint) SendStatement(kind string, signed []byte) int {
	n := 0
	for _, h := range e.hubList() {
		if h.takes(kind) && h.sendFrame(wire.FrameStatement, signed) == nil {
			n++
		}
	}
	return n
}

// Recheck runs the allow policy over every session's peer again and closes
// the connections of those it no longer admits: what happens when a newly
// signed manifest or a revocation arrives.
func (e *Endpoint) Recheck() {
	for _, s := range e.sessionList() {
		s.mu.Lock()
		peer := s.peerInfo
		conns := []*quic.Conn{s.relayConn, s.directConn}
		s.mu.Unlock()
		if peer.Certificate == nil {
			continue
		}
		if err := e.cfg.Allow(peer); err != nil {
			s.event("no longer admitted: %v", err)
			for _, c := range conns {
				if c != nil {
					_ = c.CloseWithError(notAdmitted, "no longer admitted")
				}
			}
		}
	}
}

// Status is a snapshot for the local page.
type Status struct {
	Device   string          `json:"device"`
	UDP      string          `json:"udp"`
	Hubs     []HubStatus     `json:"hubs"`
	Sessions []SessionStatus `json:"sessions"`
	Mapped   []string        `json:"mapped,omitempty"`
	NAT      *NATStatus      `json:"nat,omitempty"` // what the device knows about its router
}

// Status snapshots the endpoint.
func (e *Endpoint) Status() Status {
	hubs, sessions := e.hubList(), e.sessionList()
	e.mu.Lock()
	mapped := append([]string(nil), e.mapped...)
	e.mu.Unlock()
	nat := e.NAT()
	st := Status{Device: e.cfg.Device.String(), UDP: e.udp.LocalAddr().String(), Mapped: mapped, NAT: &nat}
	for _, h := range hubs {
		st.Hubs = append(st.Hubs, h.status())
	}
	for _, s := range sessions {
		st.Sessions = append(st.Sessions, s.status())
	}
	return st
}

// acceptLoop takes connections from a listener, direct or relayed, and
// files them under the peer's session.
func (e *Endpoint) acceptLoop(ctx context.Context, ln *quic.Listener, path string) {
	for {
		conn, err := ln.Accept(ctx)
		if err != nil {
			return
		}
		peer, err := identity.PeerFromConnectionState(conn.ConnectionState().TLS)
		if err != nil {
			_ = conn.CloseWithError(1, "bad identity")
			continue
		}
		e.session(peer.Device, true).setConn(conn, path)
	}
}

// punch packets: magic, kind, sender, nonce. Unauthenticated; they only
// open NAT mappings, the QUIC handshake proves who is at an address. An
// open is answered with an ack that echoes its nonce, and only an ack that
// echoes a nonce this device sent confirms the address it came from.
const punchMagic = "\x00RN3PNCH"

const (
	punchOpen byte = 0
	punchAck  byte = 1
)

const punchLen = len(punchMagic) + 1 + 32 + 8

func (e *Endpoint) sendPunch(to *net.UDPAddr, kind byte, nonce uint64) {
	b := make([]byte, punchLen)
	copy(b, punchMagic)
	b[len(punchMagic)] = kind
	copy(b[len(punchMagic)+1:], e.cfg.Device[:])
	binary.BigEndian.PutUint64(b[len(punchMagic)+33:], nonce)
	_, _ = e.tr.WriteTo(b, to)
}

func (e *Endpoint) punchLoop(ctx context.Context) {
	buf := make([]byte, 2048)
	for {
		n, addr, err := e.tr.ReadNonQUICPacket(ctx, buf)
		if err != nil {
			return
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		if p, ok := wire.ParseProbe(buf[:n]); ok {
			e.onProbe(p, udp)
			continue
		}
		if n != punchLen || string(buf[:len(punchMagic)]) != punchMagic {
			continue
		}
		kind := buf[len(punchMagic)]
		var from identity.Key
		copy(from[:], buf[len(punchMagic)+1:])
		nonce := binary.BigEndian.Uint64(buf[len(punchMagic)+33:])
		switch kind {
		case punchOpen:
			e.sendPunch(udp, punchAck, nonce)
			if s := e.session(from, false); s != nil {
				s.opened(udp)
			}
		case punchAck:
			if s := e.session(from, false); s != nil {
				s.acked(udp, nonce)
			}
		}
	}
}

// localCandidates lists this device's own addresses with the socket's port,
// plus any router mapping. Overlay networks (Tailscale, carrier-grade
// ranges) are left out: their relay must not pass for a direct path.
func (e *Endpoint) localCandidates() []string {
	port := e.LocalAddr().Port
	var out []string
	e.mu.Lock()
	out = append(out, e.mapped...)
	e.mu.Unlock()
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || insideOnly(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP
			if ip.IsLoopback() && !e.cfg.LoopbackCandidates {
				continue
			}
			if ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() || isOverlay(ip) {
				continue
			}
			out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		}
	}
	return out
}

var overlayNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

// insideOnly reports an interface that leads to containers or virtual
// machines on this host and nowhere a peer is: a container runtime's
// bridge and its ends, a hypervisor's host-only network. Its address is
// the same on every host that runs the same software, so a peer that was
// told of it would punch at its own bridge. A bridge an administrator
// made (br0, br-lan, vmbr0) carries the LAN and is kept.
func insideOnly(name string) bool {
	for _, p := range []string{"docker", "veth", "virbr", "cni", "flannel", "cali", "podman", "lxcbr", "lxdbr", "vboxnet", "vmnet"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	// Docker names a user-defined network's bridge br- and twelve hex digits.
	if rest, ok := strings.CutPrefix(name, "br-"); ok && len(rest) == 12 {
		for _, c := range rest {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
		return true
	}
	return false
}

func isOverlay(ip net.IP) bool {
	for _, n := range overlayNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// portMap asks the router for a mapping and keeps it alive.
func (e *Endpoint) portMap(ctx context.Context) {
	port := e.LocalAddr().Port
	var m *portmap.Mapping
	for {
		mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		if m == nil {
			var notes []string
			m, notes = portmap.Map(mctx, port, time.Hour)
			for _, n := range notes {
				e.log.Info("portmap", "note", n)
			}
		} else if r, err := portmap.MapWith(mctx, m.Proto, port, time.Hour); err != nil {
			e.log.Warn("portmap refresh failed", "err", err)
		} else {
			m = r
		}
		cancel()
		if m != nil {
			e.mu.Lock()
			e.mapped = []string{m.External.String()}
			e.mu.Unlock()
			e.log.Info("portmap", "mapping", m.String())
		}
		wait := 10 * time.Minute
		if m != nil && m.Lifetime > 0 {
			wait = m.Lifetime / 2
		}
		select {
		case <-ctx.Done():
			if m != nil {
				_ = m.Release()
			}
			return
		case <-time.After(wait):
		}
	}
}

// onHubUp repeats pending rendezvous requests on a fresh channel and adds
// the forwarded-port candidate now that the public address is known.
func (e *Endpoint) onHubUp(c *hubClient) {
	if e.cfg.UDPPort != 0 {
		if host, _, err := net.SplitHostPort(c.status().Observed); err == nil {
			cand := net.JoinHostPort(host, strconv.Itoa(e.cfg.UDPPort))
			e.mu.Lock()
			found := false
			for _, m := range e.mapped {
				found = found || m == cand
			}
			if !found {
				e.mapped = append(e.mapped, cand)
			}
			e.mu.Unlock()
		}
	}
	for _, s := range e.sessionList() {
		if s.wantsRendezvous() {
			_ = c.sendMessage(wire.FrameConnect, wire.Connect{Peer: s.peer})
		}
	}
}

func (e *Endpoint) onSeek(c *hubClient, sk wire.Seek) {
	// Only a peer this device already has a session with is answered:
	// the session is where the search is bounded.
	if s := e.session(sk.Peer, false); s != nil {
		s.onSeek(c, sk)
	}
}

func (e *Endpoint) onCandidates(c *hubClient, cand wire.Candidates) {
	s := e.session(cand.Peer, true)
	s.candidates(c, cand)
}

// errEveryHubAsked is what rendezvous answers when every hub whose channel
// is up has had its turn for a peer: the round is over.
var errEveryHubAsked = errors.New("every hub was asked")

// rendezvous asks a hub for a peer's candidates: the first in the
// manifest's order whose channel is up and that had no turn yet. had
// names the hubs that had theirs in this round, by saying the peer is not
// with them or by nothing coming of what they gave; nil for none.
func (e *Endpoint) rendezvous(peer identity.Key, had map[identity.Key]bool) error {
	var lastErr error
	up := 0
	for _, h := range e.hubList() {
		if !h.status().Up {
			continue
		}
		if up++; had[h.hub.Key] {
			continue
		}
		err := h.sendMessage(wire.FrameConnect, wire.Connect{Peer: peer})
		if err == nil {
			return nil
		}
		lastErr = err
	}
	switch {
	case lastErr != nil:
		return lastErr
	case up > 0:
		return errEveryHubAsked
	}
	return errors.New("no hub channel is up")
}

func (e *Endpoint) session(peer identity.Key, create bool) *session {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sessions[peer]
	if s == nil && create {
		s = newSession(e, peer)
		e.sessions[peer] = s
	}
	return s
}

// sessionList and hubList are the sessions and the hub channels as they
// are now, for a caller that goes through them without the endpoint's lock.
func (e *Endpoint) sessionList() []*session {
	e.mu.Lock()
	defer e.mu.Unlock()
	list := make([]*session, 0, len(e.sessions))
	for _, s := range e.sessions {
		list = append(list, s)
	}
	return list
}

func (e *Endpoint) hubList() []*hubClient {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]*hubClient(nil), e.hubs...)
}

func (e *Endpoint) dropSession(s *session) {
	e.mu.Lock()
	if e.sessions[s.peer] == s {
		delete(e.sessions, s.peer)
	}
	e.mu.Unlock()
}
