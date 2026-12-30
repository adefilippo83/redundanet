package transport

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

const (
	punchRounds   = 5
	punchInterval = 300 * time.Millisecond
	// punchNonceLife is how long an answer to a punch run still counts, and
	// maxConfirmed bounds the addresses one session remembers.
	punchNonceLife  = 30 * time.Second
	maxConfirmed    = 32
	rendezvousEvery = 15 * time.Second
	// A session that has its relayed connection and has had no direct one
	// for rendezvousSlowAfter asks and punches every rendezvousSlow: the
	// pair has been through its searches, and what changes from here on
	// is a network, which makes the device that moved ask at once, and
	// the hub answers both.
	rendezvousSlow      = time.Minute
	rendezvousSlowAfter = 5 * time.Minute
	// punchBacks is how many addresses a session punches back at between
	// two rendezvous: the peer has a handful, a stranger gets no more.
	punchBacks  = 8
	dialTimeout = 10 * time.Second
	idleSession = 60 * time.Second // a session nobody here asked for is dropped after this long without a connection
	maxEvents   = 50

	// A peer that has had no connection for noPathAfter, three rounds of
	// rendezvous, is taken to have no path for now: a request to it waits
	// noPathWait for one and then fails, instead of spending its whole
	// deadline on a server that is switched off. A session that is new, or
	// lost its connections a moment ago (a laptop waking up), still gets
	// the full wait.
	noPathAfter = 3 * rendezvousEvery
	noPathWait  = 2 * time.Second
)

// A peer that closed a connection over a seat's certificate closes the
// next one too, until one of the two changes: a storage device that runs
// a version from before the certificate's form, or any device once the
// seat has ended, its issuer is revoked or its member ended it. A device
// on a seat (Config.Seat) dials it again after refusedFirst, then after
// twice as long each time, up to refusedMost, and neither asks for it
// nor sends it a punch meanwhile. A connection that lasted refusedForgot
// was not refused, and the count begins again. From the refusal until a
// connection to the peer is filed again, a request to it is answered at
// once that there is no path (ErrNoPath), and is not made to wait for a
// connection that nobody is making. They are variables for the tests,
// and an endpoint takes them as they are when it is made.
var (
	refusedFirst  = 30 * time.Second
	refusedMost   = 10 * time.Minute
	refusedForgot = 10 * time.Second
)

// notAdmitted is the application error a device closes a connection
// with when it looked at the peer again and no longer admits it.
const notAdmitted = 4

// refusedCertificate reports that the peer ended a connection, or a
// handshake, over the certificate this device presented: at the
// handshake, with one of the alerts TLS has for that, or later, when it
// looked again and no longer admitted the device. Only what the other
// end sent counts.
func refusedCertificate(err error) bool {
	var ae *quic.ApplicationError
	if errors.As(err, &ae) {
		return ae.Remote && ae.ErrorCode == notAdmitted
	}
	var te *quic.TransportError
	if !errors.As(err, &te) || !te.Remote || !te.ErrorCode.IsCryptoError() {
		return false
	}
	switch uint8(te.ErrorCode - 0x100) {
	case 42, 43, 44, 45, 46, 48, 49: // bad, unsupported, revoked, expired and unknown certificate; unknown authority; access denied
		return true
	}
	return false
}

// Event is one line of a session's history.
type Event struct {
	Time time.Time `json:"time"`
	What string    `json:"what"`
}

// SessionStatus is a session snapshot.
type SessionStatus struct {
	Peer       string    `json:"peer"`
	Member     string    `json:"member,omitempty"`
	Dialer     bool      `json:"dialer"`
	Relay      bool      `json:"relay"`
	Direct     string    `json:"direct,omitempty"`
	Candidates []string  `json:"candidates,omitempty"`
	Events     []Event   `json:"events"`
	Since      time.Time `json:"since"`
}

// Session is the public handle on a session.
type Session struct{ *session }

// Best reports the path new streams would take: "relay", "direct" or "".
func (s *Session) Best() string {
	_, path := s.best()
	return path
}

type session struct {
	ep   *Endpoint
	peer identity.Key
	ctx  context.Context
	stop context.CancelFunc

	mu         sync.Mutex
	member     identity.Key
	peerInfo   identity.Peer // the verified peer, once a handshake has completed
	wanted     bool
	roleKnown  bool
	dialer     bool
	online     bool
	hub        *hubClient
	cands      []string
	seen       map[string]bool
	nonces     [2]punchNonce // the last two punch runs' nonces, newest first
	backs      int           // addresses punched back at since backsFrom
	backsFrom  time.Time
	direct     *net.UDPAddr // best confirmed direct address
	relayConn  *quic.Conn
	directConn *quic.Conn
	dialing    map[string]bool
	events     []Event
	created    time.Time
	lastConn   time.Time
	down       time.Time // since when no connection is up; zero while one is
	undirect   time.Time // since when no direct connection is up; zero while one is
	// The peer refused this device's certificate refused times in a row,
	// and is not dialled before refusedTill. shut says that its last word
	// was a refusal: no connection was filed since.
	refused     int
	refusedTill time.Time
	shut        bool
	// up is closed, and made again, whenever a connection is filed: what
	// a request that waits for one listens to.
	up chan struct{}

	// had is the hubs that had their turn in this round of asking: each
	// said the peer is not with it, or said it is and nothing connected
	// for a whole period. The next asking goes to the next hub; when
	// every hub had its turn the round is over. gave is since when the
	// present hub says the peer is with it.
	had  map[identity.Key]bool
	gave time.Time

	// The port search (seek.go).
	marks     []uint16       // where the router's port counter stood each time this session began writing to the peer, newest last
	markedFor string         // the peer's first candidate at the last mark
	punched   time.Time      // the last punch run
	seekNext  time.Time      // no search before; zero for none due
	seekTries int            // searches that failed since the last one that did not
	bandNow   int            // how many packets this device writes toward the ports it last named where its router picks now (spans)
	theirMap  string         // the peer's label for its router in the last search
	noWay     string         // the pair of routers the last search had no way between, as it was said
	seekBusy  bool           // a search this session started is under way
	seekRound uint64         // the search under way, started here or by the peer
	seekReply chan wire.Seek // where the peer's messages of that search go
	soughtAt  time.Time      // the last search the peer started
}

// punchNonce is the random number one punch run puts in its packets. Only
// an answer that echoes it confirms an address: a packet from somebody who
// never saw a packet of ours confirms nothing.
type punchNonce struct {
	value uint64
	at    time.Time
}

func newSession(e *Endpoint, peer identity.Key) *session {
	ctx, cancel := context.WithCancel(e.ctx)
	s := &session{ep: e, peer: peer, ctx: ctx, stop: cancel, seen: map[string]bool{}, dialing: map[string]bool{}, created: time.Now(), up: make(chan struct{})}
	s.down, s.undirect = s.created, s.created
	go s.loop()
	return s
}

func (s *session) event(format string, args ...any) {
	ev := Event{Time: time.Now(), What: fmt.Sprintf(format, args...)}
	s.ep.log.Info("peer "+s.peer.Short(), "event", ev.What)
	s.mu.Lock()
	s.events = append(s.events, ev)
	if len(s.events) > maxEvents {
		s.events = s.events[len(s.events)-maxEvents:]
	}
	s.mu.Unlock()
}

func (s *session) status() SessionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := SessionStatus{Peer: s.peer.String(), Dialer: s.dialer, Relay: s.relayConn != nil, Candidates: s.cands, Events: append([]Event(nil), s.events...), Since: s.created}
	if !s.member.IsZero() {
		st.Member = s.member.String()
	}
	if s.directConn != nil {
		st.Direct = s.directConn.RemoteAddr().String()
	}
	return st
}

func (s *session) setPeer(p identity.Peer) {
	s.mu.Lock()
	s.member = p.Member
	s.peerInfo = p
	s.mu.Unlock()
}

// best is the connection new streams use: direct when it is alive.
func (s *session) best() (*quic.Conn, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.directConn != nil && s.directConn.Context().Err() == nil {
		return s.directConn, PathDirect
	}
	if s.relayConn != nil && s.relayConn.Context().Err() == nil {
		return s.relayConn, PathRelay
	}
	return nil, ""
}

// noPath reports whether the peer has been without any connection for
// long enough that a request should not wait its whole deadline for one.
// A peer whose last word was a refusal of this device's certificate has
// none to wait for, however short a time ago it had one: each try brings
// a connection up for the moment the peer takes to refuse it.
func (s *session) noPath() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shut && s.directConn == nil && s.relayConn == nil {
		return true
	}
	return !s.down.IsZero() && time.Since(s.down) > noPathAfter
}

// refusedNow reports that the peer's last word was a refusal of this
// device's certificate, and that no connection to it is up.
func (s *session) refusedNow() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shut && s.directConn == nil && s.relayConn == nil
}

func (s *session) wantsRendezvous() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.directConn == nil || s.relayConn == nil
}

// rendezvousIn is how long after a rendezvous the next one is due.
func (s *session) rendezvousIn() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayConn != nil && s.directConn == nil && !s.undirect.IsZero() && time.Since(s.undirect) > rendezvousSlowAfter {
		return rendezvousSlow
	}
	return rendezvousEvery
}

// held reports that the peer refused this device's certificate and is
// not to be dialled yet.
func (s *session) held() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.refusedTill)
}

// wasRefused notes that the peer closed a connection, or a handshake,
// over this device's certificate, and says for how long it is left alone.
func (s *session) wasRefused() {
	if !s.ep.cfg.Seat {
		return
	}
	s.mu.Lock()
	s.shut = true
	if time.Now().Before(s.refusedTill) {
		// The direct and the relayed connection of one try are refused
		// together, and count once.
		s.mu.Unlock()
		return
	}
	wait := s.ep.refusedFirst
	for i := 0; i < s.refused && wait < s.ep.refusedMost; i++ {
		wait *= 2
	}
	wait = min(wait, s.ep.refusedMost)
	s.refused++
	s.refusedTill = time.Now().Add(wait)
	s.mu.Unlock()
	s.event("the peer refused this device's certificate: not dialled again for %s", wait)
}

// connUp is closed when the next connection is filed.
func (s *session) connUp() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.up
}

// sleep waits d, and reports false when the session ended meanwhile.
func (s *session) sleep(d time.Duration) bool {
	select {
	case <-s.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// random64 is a random number nobody else can tell in advance.
func random64() (uint64, bool) {
	var raw [8]byte
	if _, err := crand.Read(raw[:]); err != nil {
		return 0, false
	}
	return binary.BigEndian.Uint64(raw[:]), true
}

// setConn files a connection, direct or relayed, replacing one of the same
// kind, and serves its streams until it ends. The handshake checked the
// policy when it began; the manifest may have changed since, and a Recheck
// that ran meanwhile closed only the connections that existed then, so
// the policy is asked once more here before the connection counts.
func (s *session) setConn(conn *quic.Conn, path string) {
	if p, err := identity.PeerFromConnectionState(conn.ConnectionState().TLS); err == nil {
		s.setPeer(*p)
		if err := s.ep.cfg.Allow(*p); err != nil {
			s.event("%s connection refused after the handshake: %v", path, err)
			_ = conn.CloseWithError(notAdmitted, "no longer admitted")
			return
		}
	}
	s.mu.Lock()
	var old *quic.Conn
	if path == PathDirect {
		old, s.directConn = s.directConn, conn
		s.undirect = time.Time{}
	} else {
		old, s.relayConn = s.relayConn, conn
	}
	s.lastConn = time.Now()
	s.down = time.Time{}
	s.shut = false
	if s.up != nil {
		close(s.up)
		s.up = make(chan struct{})
	}
	s.mu.Unlock()
	if old != nil && old != conn {
		_ = old.CloseWithError(0, "replaced")
	}
	s.event("%s connection up (%s)", path, conn.RemoteAddr())
	go s.serve(conn, path)
}

func (s *session) serve(conn *quic.Conn, path string) {
	// A stream's peer is the peer of the connection it came on, with the
	// certificate that connection presented: what a device may ask goes by
	// the roles of its certificate (a seat is held to a short list), and a
	// session outlives its connections. A connection whose certificate
	// does not read is given no stream.
	peer, perr := identity.PeerFromConnectionState(conn.ConnectionState().TLS)
	if perr == nil && peer.Device != s.peer {
		perr = errors.New("the connection is another device's")
	}
	go func() {
		for {
			st, err := conn.AcceptStream(s.ctx)
			if err != nil {
				return
			}
			if s.ep.cfg.OnStream != nil && perr == nil {
				go s.ep.cfg.OnStream(*peer, path, st)
			} else {
				st.CancelRead(0)
				st.CancelWrite(0)
			}
		}
	}()
	began := time.Now()
	<-conn.Context().Done()
	cause := context.Cause(conn.Context())
	if refusedCertificate(cause) {
		s.wasRefused()
	}
	s.mu.Lock()
	if time.Since(began) >= s.ep.refusedForgot {
		s.refused = 0
	}
	mine := false
	if path == PathDirect && s.directConn == conn {
		s.directConn, mine = nil, true
		s.undirect = time.Now()
		s.direct = nil
		s.seen = map[string]bool{}
		s.seekNext = time.Now().Add(s.ep.seekAfter())
	}
	if path == PathRelay && s.relayConn == conn {
		s.relayConn, mine = nil, true
	}
	if mine && s.relayConn == nil && s.directConn == nil {
		s.down = time.Now()
	}
	s.mu.Unlock()
	if mine {
		s.event("%s connection closed: %v", path, cause)
	}
}

// loop keeps the rendezvous going while something is missing and drops a
// session nobody asked for once it has been idle.
func (s *session) loop() {
	next := time.Now() // when the next rendezvous is due
	for {
		s.mu.Lock()
		wanted, hasAny := s.wanted, s.relayConn != nil || s.directConn != nil
		idle := !wanted && !hasAny && time.Since(s.lastConn) > idleSession && time.Since(s.created) > idleSession
		s.mu.Unlock()
		if idle {
			s.ep.dropSession(s)
			s.stop()
			return
		}
		if !time.Now().Before(next) {
			wait := s.rendezvousIn()
			// A peer that refused this device's certificate is not
			// asked for either, while it is left alone.
			if s.wantsRendezvous() && !s.held() {
				wait = s.ask(wait)
			}
			next = time.Now().Add(wait)
		}
		// A port search has its own clock, and wakes the loop for it.
		sleep := time.Until(next)
		if due, in := s.seekDue(); due {
			go s.seek()
			sleep = min(sleep, time.Second)
		} else if in > 0 && in < sleep {
			sleep = in
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(max(sleep, 50*time.Millisecond)):
		}
	}
}

// ask asks a hub for the peer, once, and answers how long until the next
// asking: every, or two seconds when no hub could be asked or the last
// answer was that the peer is not there.
//
// The hubs are asked in the manifest's order, one at a time. A hub that
// says the peer is not with it has had its turn, and the next is asked at
// once (candidates does that). So has a hub that says the peer is with
// it, when nothing connected through it for a whole period: the peer's
// channel to it may be gone without the hub knowing yet, or the way
// through it may be shut, and another hub may have the peer. When every
// hub had its turn the round is over, and the next begins with the first
// hub. With one hub that is one asking each time, as before there were
// rounds.
func (s *session) ask(every time.Duration) time.Duration {
	s.mu.Lock()
	online := s.online
	// The period counts from when the hub first said the peer is with it,
	// or from when the last connection went, whichever is later.
	since := s.gave
	if s.down.After(since) {
		since = s.down
	}
	// A hub that said the peer is away had its turn when it said so, and
	// has it still.
	if s.hub != nil && s.relayConn == nil && s.directConn == nil && !since.IsZero() && time.Since(since) >= rendezvousEvery {
		s.turn(s.hub.hub.Key)
	}
	had := s.hadTurn()
	s.mu.Unlock()
	err := s.ep.rendezvous(s.peer, had)
	if errors.Is(err, errEveryHubAsked) {
		// The round's pause was the wait that just ended.
		s.mu.Lock()
		s.had = nil
		s.mu.Unlock()
		err = s.ep.rendezvous(s.peer, nil)
	}
	if err != nil || !online {
		return 2 * time.Second
	}
	return every
}

// turn notes that a hub had its turn in this round of asking. The caller
// holds the session's lock.
func (s *session) turn(hub identity.Key) {
	if s.had == nil {
		s.had = map[identity.Key]bool{}
	}
	s.had[hub] = true
}

// hadTurn is the hubs that had their turn, for a caller that asks the
// next without the session's lock. The caller holds the lock here.
func (s *session) hadTurn() map[identity.Key]bool {
	had := make(map[identity.Key]bool, len(s.had))
	for k := range s.had {
		had[k] = true
	}
	return had
}

// candidates is the hub's answer to a rendezvous.
func (s *session) candidates(c *hubClient, cand wire.Candidates) {
	// The list is the peer's own claim, passed on by the hub: only literal
	// addresses, and a bounded number of them, are ever sent a packet.
	cand.Addrs = wire.Addrs(cand.Addrs, wire.MaxCandidates+1)
	s.mu.Lock()
	if !cand.Online {
		// This hub has no channel to the peer, and had its turn. What
		// another hub said, that the peer is with it, stands: a device
		// may be on one hub and not on another.
		s.turn(c.hub.Key)
		elsewhere := s.online && s.hub != nil && s.hub != c
		if !elsewhere {
			s.hub, s.cands, s.online, s.gave = c, cand.Addrs, false, time.Time{}
			s.roleKnown, s.dialer = true, cand.Dialer
		}
		connected := s.relayConn != nil || s.directConn != nil
		had := s.hadTurn()
		s.mu.Unlock()
		// The next hub is asked at once, while the session has no
		// connection: the peer may be with it, and the hub that has the
		// peer is the one to ask for where it is now. When every hub had
		// its turn, the session's own clock begins the next round after
		// its pause.
		if !connected {
			_ = s.ep.rendezvous(s.peer, had)
		}
		return
	}
	if s.hub != c || !s.online {
		s.gave = time.Now()
	}
	delete(s.had, c.hub.Key)
	s.hub = c
	s.cands = cand.Addrs
	s.online = cand.Online
	changed := !s.roleKnown || s.dialer != cand.Dialer
	s.roleKnown, s.dialer = true, cand.Dialer
	dialer, relayUp := s.dialer, s.relayConn != nil
	direct, directUp, dialing := s.direct, s.directConn != nil, s.dialing[PathDirect]
	// The first packet to an address the peer was not at before, or after
	// a silence long enough for a router to forget, opens a new mapping:
	// where the router's port counter stands now is where that mapping is.
	first := ""
	if len(cand.Addrs) > 0 {
		first = cand.Addrs[0]
	}
	opens := first != s.markedFor || time.Since(s.punched) > mappingLife
	s.markedFor, s.punched = first, time.Now()
	if s.seekNext.IsZero() && s.directConn == nil {
		after := s.ep.seekAfter()
		s.seekNext = time.Now().Add(after + rand.N(after/2+1))
	}
	s.mu.Unlock()
	if opens {
		go s.mark()
	}
	if changed {
		role := "listener"
		if dialer {
			role = "dialer"
		}
		s.event("hub says I am the %s", role)
	}
	if dialer && !relayUp {
		go s.dialRelay(c)
	}
	// A punch from the peer may have confirmed an address before the hub
	// said who dials; now that it is known, act on it.
	if dialer && direct != nil && !directUp && !dialing {
		go s.dialDirect(direct)
	}
	go s.punch(cand.Addrs)
}

func (s *session) punch(addrs []string) {
	if s.held() {
		return
	}
	var targets []*net.UDPAddr
	for _, a := range addrs {
		ap, err := netip.ParseAddrPort(a)
		if err != nil {
			continue
		}
		targets = append(targets, net.UDPAddrFromAddrPort(ap))
	}
	if len(targets) == 0 {
		return
	}
	nonce, ok := s.newNonce()
	if !ok {
		return
	}
	for i := 0; i < punchRounds; i++ {
		for _, t := range targets {
			s.ep.sendPunch(t, punchOpen, nonce)
		}
		if !s.sleep(punchInterval) {
			return
		}
	}
}

// newNonce starts a punch run: a new random number, and the run before
// it still counts.
func (s *session) newNonce() (uint64, bool) {
	nonce, ok := random64()
	if !ok {
		return 0, false
	}
	s.mu.Lock()
	s.nonces[1] = s.nonces[0]
	s.nonces[0] = punchNonce{value: nonce, at: time.Now()}
	s.mu.Unlock()
	return nonce, true
}

// opened is a punch that arrived from addr under the peer's name. The
// endpoint has answered it; when the address is one this session has not
// confirmed, the session also punches back at it. A router that gives the
// peer another port for every destination makes its punch arrive from a
// port the hub never saw: the peer's own answer tells the peer about this
// device's address, and only a punch of this device, answered from there,
// tells this device about the peer's. Without it the side that dials
// would never learn the one address that works.
//
// The punch names a device and proves nothing, so this is bounded: a
// session with a direct connection sends none, and one without sends
// punchBacks in one rendezvousEvery, each as long as the packet it got.
func (s *session) opened(addr *net.UDPAddr) {
	s.mu.Lock()
	if time.Since(s.backsFrom) >= rendezvousEvery {
		s.backs, s.backsFrom = 0, time.Now()
	}
	if s.directConn != nil || s.seen[addr.String()] || s.backs >= punchBacks {
		s.mu.Unlock()
		return
	}
	s.backs++
	n := s.nonces[0]
	if n.at.IsZero() || time.Since(n.at) >= punchNonceLife/2 {
		value, ok := random64()
		if !ok {
			s.mu.Unlock()
			return
		}
		n = punchNonce{value: value, at: time.Now()}
		s.nonces[1], s.nonces[0] = s.nonces[0], n
	}
	s.mu.Unlock()
	s.ep.sendPunch(addr, punchOpen, n.value)
}

// acked is the peer's answer to a punch from addr. It confirms the address
// only when it echoes the nonce of a recent punch run of this session.
func (s *session) acked(addr *net.UDPAddr, nonce uint64) {
	s.mu.Lock()
	ours := false
	for _, n := range s.nonces {
		if !n.at.IsZero() && n.value == nonce && time.Since(n.at) < punchNonceLife {
			ours = true
		}
	}
	s.mu.Unlock()
	if ours {
		s.confirmed(addr)
	}
}

// confirmed records a direct address the answer to a punch came from. The
// dialer dials the best confirmed address whenever it has no direct
// connection, so a dial that failed is retried at the next punch round.
func (s *session) confirmed(addr *net.UDPAddr) {
	s.mu.Lock()
	key := addr.String()
	fresh := !s.seen[key]
	if fresh && len(s.seen) >= maxConfirmed {
		s.mu.Unlock()
		return
	}
	s.seen[key] = true
	if s.direct == nil || rank(addr) < rank(s.direct) {
		s.direct = addr
	}
	best := s.direct
	dialer, hasDirect, dialing := s.dialer, s.directConn != nil, s.dialing[PathDirect]
	s.mu.Unlock()
	if fresh {
		s.event("direct candidate confirmed: %s (%s)", addr, rankName(addr))
	}
	if dialer && !hasDirect && !dialing {
		go s.dialDirect(best)
	}
}

func (s *session) dialRelay(c *hubClient) {
	s.mu.Lock()
	if s.dialing[PathRelay] || s.relayConn != nil || time.Now().Before(s.refusedTill) {
		s.mu.Unlock()
		return
	}
	s.dialing[PathRelay] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.dialing[PathRelay] = false; s.mu.Unlock() }()

	c.relay.register(s.peer)
	ctx, cancel := context.WithTimeout(s.ctx, dialTimeout)
	defer cancel()
	started := time.Now()
	conn, err := c.relayTr.Dial(ctx, wire.RelayAddr(s.peer), s.ep.cfg.Identity.ClientConfig(s.peer, s.ep.cfg.Allow), relayedQUICConfig)
	if err != nil {
		s.event("relay dial failed after %s: %v", time.Since(started).Round(time.Millisecond), err)
		if refusedCertificate(err) {
			s.wasRefused()
		}
		return
	}
	s.event("relay handshake took %s", time.Since(started).Round(time.Millisecond))
	s.setConn(conn, PathRelay)
}

func (s *session) dialDirect(addr *net.UDPAddr) {
	s.mu.Lock()
	if s.dialing[PathDirect] || s.directConn != nil || time.Now().Before(s.refusedTill) {
		s.mu.Unlock()
		return
	}
	s.dialing[PathDirect] = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.dialing[PathDirect] = false; s.mu.Unlock() }()

	ctx, cancel := context.WithTimeout(s.ctx, dialTimeout)
	defer cancel()
	started := time.Now()
	conn, err := s.ep.tr.Dial(ctx, addr, s.ep.cfg.Identity.ClientConfig(s.peer, s.ep.cfg.Allow), peerQUICConfig)
	if err != nil {
		s.event("direct dial of %s failed after %s: %v", addr, time.Since(started).Round(time.Millisecond), err)
		if refusedCertificate(err) {
			s.wasRefused()
		}
		// Not the peer's address after all, or not now: forget it, so the
		// next address confirmed is the one dialled.
		s.mu.Lock()
		if s.direct != nil && s.direct.String() == addr.String() {
			s.direct = nil
		}
		delete(s.seen, addr.String())
		s.mu.Unlock()
		return
	}
	s.event("direct handshake with %s took %s", addr, time.Since(started).Round(time.Millisecond))
	s.setConn(conn, PathDirect)
}

// rank orders confirmed addresses, lower is better: a LAN neighbour, then
// global IPv6, then the public IPv4 mapping; overlays never get here.
func rank(a *net.UDPAddr) int {
	ip := a.IP
	switch {
	case ip.IsLoopback():
		return 0
	case ip.To4() != nil && ip.IsPrivate():
		return 1
	case ip.To4() == nil && ip.IsGlobalUnicast() && !ip.IsPrivate():
		return 2
	case ip.To4() != nil:
		return 3
	default:
		return 4
	}
}

func rankName(a *net.UDPAddr) string {
	return [...]string{"loopback", "lan", "ipv6", "ipv4", "ula"}[rank(a)]
}
