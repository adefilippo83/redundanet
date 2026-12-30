package transport

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// HubAddr is how an agent reaches one hub.
type HubAddr struct {
	Key identity.Key
	UDP string // host:port of the QUIC relay
	TCP string // host:port of the TLS carrier, "" if none
}

// hubClient keeps one device's channel to one hub, reconnecting as needed,
// until the endpoint closes or the manifest no longer lists the hub.
type hubClient struct {
	ep  *Endpoint
	hub HubAddr
	// ctx ends with the endpoint, or before it when the hub is left.
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	w        *wire.Writer
	conn     *quic.Conn // the QUIC carrier, nil over TCP
	stop     func()     // closes the current carrier, telling the hub goodbye
	out      chan []byte
	up       bool
	carrier  string
	observed string
	since    time.Time
	lastErr  string
	reconns  int
	// statements is the kinds of signed statements the hub's welcome said
	// it takes, while the channel is up.
	statements map[string]uint64
	dropped    uint64
	relay      *relayConn
	relayTr    *quic.Transport
	relayLn    *quic.Listener
	// move is what comes of a try over UDP that is under way while the
	// channel is on TCP: the channel the hub welcomed the device on, or
	// nil. run waits for it when the channel ends meanwhile.
	move chan *channel
	// againIn is how long the next channel on TCP waits before it tries
	// UDP the first time, and wasTCP says the channel before this one was
	// on TCP.
	againIn time.Duration
	wasTCP  bool
}

// A channel that came up over TCP is not left there. A hub sees no public
// address of a device it has over TCP: it gives the device's peers none,
// and passes none of the device's port searches on. Behind a router that
// only a search gets through, such a device has the relay and no direct
// path for as long as that channel lasts, which was until it broke or
// the agent started again. And TCP is where a channel lands whenever the
// network comes back in the seconds a dial spends on it, UDP having been
// tried first and found down.
//
// So while the channel is on TCP the hub is tried over UDP again: after
// udpAgain, then at twice the wait each time, up to udpAgainMost. When
// the hub welcomes the device there, that is the channel. A channel the
// device moved to that did not hold for udpLasted doubles the first wait
// of the next time on TCP, up to udpAgainSlowest, so a network whose UDP
// comes and goes settles on TCP; one over UDP that held puts it back.
const (
	udpAgain        = 15 * time.Second
	udpAgainMost    = 5 * time.Minute
	udpLasted       = 5 * time.Minute
	udpAgainSlowest = time.Hour
	// greetWait is how long the hub has to welcome the device on a
	// carrier dialled for a move.
	greetWait = 10 * time.Second
)

// udpAgain is the first wait of a channel on TCP before it tries UDP.
func (e *Endpoint) udpAgain() time.Duration {
	if e.cfg.udpAgain > 0 {
		return e.cfg.udpAgain
	}
	return udpAgain
}

// greetWait is how long a hub has to welcome the device on a carrier
// dialled for a move.
func (e *Endpoint) greetWait() time.Duration {
	if e.cfg.greetWait > 0 {
		return e.cfg.greetWait
	}
	return greetWait
}

// relayQueue bounds packets waiting for the hub.
const relayQueue = 256

// hubQUICConfig keeps the channel alive through NATs; relayed peer traffic
// rides on this connection as datagrams.
var hubQUICConfig = &quic.Config{
	MaxIdleTimeout:                 30 * time.Second,
	KeepAlivePeriod:                10 * time.Second,
	EnableDatagrams:                true,
	InitialStreamReceiveWindow:     4 << 20,
	MaxStreamReceiveWindow:         32 << 20,
	InitialConnectionReceiveWindow: 8 << 20,
	MaxConnectionReceiveWindow:     64 << 20,
}

// HubStatus is one hub channel's state.
type HubStatus struct {
	Hub        string    `json:"hub"`
	Up         bool      `json:"up"`
	Carrier    string    `json:"carrier,omitempty"`
	Observed   string    `json:"observed,omitempty"`
	Since      time.Time `json:"since,omitempty"`
	Reconnects int       `json:"reconnects"`
	LastError  string    `json:"last_error,omitempty"`
	RelayDrops uint64    `json:"relay_drops"`
}

func (c *hubClient) status() HubStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return HubStatus{Hub: c.hub.Key.Short(), Up: c.up, Carrier: c.carrier, Observed: c.observed, Since: c.since, Reconnects: c.reconns, LastError: c.lastErr, RelayDrops: c.dropped}
}

// goodbye closes the carrier now, so the hub sees the device go instead
// of waiting out the idle timeout: closing the transport alone destroys
// the connection without a word to the other side.
func (c *hubClient) goodbye() {
	c.mu.Lock()
	stop := c.stop
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// leave ends the channel for good: the hub is told goodbye, nothing dials
// it again, and what rode through it as a relay closes with it.
func (c *hubClient) leave() {
	c.cancel()
	c.goodbye()
}

func (c *hubClient) sendMessage(typ byte, v any) error {
	c.mu.Lock()
	w := c.w
	c.mu.Unlock()
	if w == nil {
		return errors.New("hub channel is down")
	}
	return w.Message(typ, v)
}

// sendFrame sends a frame whose payload is already encoded.
func (c *hubClient) sendFrame(typ byte, payload []byte) error {
	c.mu.Lock()
	w := c.w
	c.mu.Unlock()
	if w == nil {
		return errors.New("hub channel is down")
	}
	return w.Frame(typ, payload)
}

// takes says whether the hub, on the channel that is up, asked for signed
// statements of a kind.
func (c *hubClient) takes(kind string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.statements[kind]
	return ok && c.w != nil
}

// sendRelay queues one packet for the hub and never blocks.
func (c *hubClient) sendRelay(peer identity.Key, pkt []byte) error {
	c.mu.Lock()
	out := c.out
	c.mu.Unlock()
	if out == nil {
		return errors.New("hub channel is down")
	}
	select {
	case out <- wire.RelayPayload(peer, pkt):
		return nil
	default:
		c.mu.Lock()
		c.dropped++
		c.mu.Unlock()
		return nil
	}
}

func (c *hubClient) run() {
	ctx := c.ctx
	// The relay transport lives as long as the client: relayed connections
	// survive a channel reconnect as long as QUIC's idle timeout allows.
	c.relay = newRelayConn(c.ep.udp.LocalAddr(), c.sendRelay)
	c.relayTr = &quic.Transport{Conn: c.relay}
	ln, err := c.relayTr.Listen(c.ep.cfg.Identity.ServerConfig(c.ep.cfg.Allow), relayedQUICConfig)
	if err != nil {
		c.ep.log.Error("relay listener", "hub", c.hub.Key.Short(), "err", err)
		return
	}
	c.relayLn = ln
	go c.ep.acceptLoop(ctx, ln, PathRelay)
	// However the client ends, between two dials as well: a hub that was
	// left keeps no listener and no relayed connection behind.
	defer func() {
		_ = ln.Close()
		_ = c.relayTr.Close()
	}()

	backoff := time.Second
	var ch *channel // the one a move handed over; nil, and the hub is dialled
	for {
		var err error
		if ch == nil {
			ch, err = c.open(ctx)
		}
		if err == nil {
			began := time.Now()
			err = c.serve(ctx, ch)
			c.lasted(ch, time.Since(began))
		}
		// A try over UDP that was under way when the channel ended is
		// waited for. When the hub welcomed the device there, that is the
		// channel now, and none was down in between.
		ch = c.moved(ctx)
		if ctx.Err() != nil {
			if ch != nil {
				ch.car.stop()
			}
			return
		}
		if ch != nil {
			continue
		}
		c.mu.Lock()
		c.up = false
		c.reconns++
		if err != nil {
			c.lastErr = err.Error()
		}
		c.mu.Unlock()
		c.ep.log.Warn("hub channel down", "hub", c.hub.Key.Short(), "err", err, "retry", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

type carrier struct {
	name string
	rw   io.ReadWriter
	conn *quic.Conn
	stop func()
}

// channel is a carrier the hub has welcomed this device on.
type channel struct {
	car     *carrier
	w       *wire.Writer
	welcome wire.Welcome
	// early is the frames that came before the welcome, kept for after
	// the channel is up.
	early [][2][]byte
	// moved says the device came to this channel from one on TCP that
	// was up.
	moved bool
}

// ErrHubRefused is why a hub channel failed when the hub said that it
// does not take this device and ended the channel before any welcome. The
// hub's own words follow it.
var ErrHubRefused = errors.New("the hub does not take this device")

// maxHubWords bounds what a hub says of a refusal as it is kept and shown.
const maxHubWords = 300

// hubWords is what a hub said, made fit to log and to show: on one line,
// with nothing in it but what prints, and no longer than a reason is.
func hubWords(msg string) string {
	out := make([]rune, 0, len(msg))
	space := false
	for _, r := range strings.TrimSpace(msg) {
		if unicode.IsSpace(r) || unicode.IsControl(r) || !unicode.IsPrint(r) {
			space = true
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false
		out = append(out, r)
		if len(out) == maxHubWords {
			break
		}
	}
	return string(out)
}

// open dials the hub and greets it.
func (c *hubClient) open(ctx context.Context) (*channel, error) {
	car, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	// The carrier closes when the client ends, wherever the greeting is: a
	// read does not look at the context, and a hub that was left while its
	// welcome was awaited would be kept for as long as it kept the carrier.
	defer context.AfterFunc(ctx, car.stop)()
	ch, err := c.greet(car)
	if err != nil {
		car.stop()
		return nil, err
	}
	return ch, nil
}

// greet says hello on a carrier and reads up to the hub's welcome.
func (c *hubClient) greet(car *carrier) (*channel, error) {
	w := wire.NewWriter(car.rw)
	if err := w.Message(wire.FrameHello, wire.Hello{Locals: c.ep.localCandidates()}); err != nil {
		return nil, fmt.Errorf("hello: %w", err)
	}
	// The Welcome is the first frame from a hub of this version; anything
	// else before it is kept for after the channel is up.
	//
	// A hub that does not take this device may say why, in an Error, and
	// end the channel with no welcome: its words are then why the channel
	// failed, and are shown where a hub that is down is shown, in the log
	// and on the page. A hub that said an Error and welcomed the device
	// all the same is joined as before, with the Error kept like any
	// other early frame.
	var welcome wire.Welcome
	var early [][2][]byte
	var refused string
	for {
		typ, payload, err := wire.ReadFrame(car.rw)
		if err != nil {
			if refused != "" {
				return nil, fmt.Errorf("%w: %s", ErrHubRefused, refused)
			}
			return nil, fmt.Errorf("welcome: %w", err)
		}
		if typ == wire.FrameWelcome {
			if err := identity.UnmarshalLenient(payload, &welcome); err != nil {
				return nil, err
			}
			break
		}
		if typ == wire.FrameError && refused == "" {
			var e wire.Error
			if identity.UnmarshalLenient(payload, &e) == nil {
				refused = hubWords(e.Msg)
			}
		}
		if len(early) > 64 {
			return nil, errors.New("welcome: too many frames before it")
		}
		early = append(early, [2][]byte{{typ}, payload})
	}
	return &channel{car: car, w: w, welcome: welcome, early: early}, nil
}

// serve is the channel from the hub's welcome to its end.
func (c *hubClient) serve(ctx context.Context, ch *channel) error {
	car, w, welcome, early := ch.car, ch.w, ch.welcome, ch.early
	defer car.stop()
	// The carrier closes when the client ends: a read does not look at
	// the context.
	defer context.AfterFunc(ctx, car.stop)()
	out := make(chan []byte, relayQueue)
	done := make(chan struct{})
	defer close(done)
	c.mu.Lock()
	c.w, c.conn, c.out, c.stop = w, car.conn, out, car.stop
	c.up, c.carrier, c.observed, c.since = true, car.name, welcome.Observed, time.Now()
	c.statements = welcome.Statements
	wasTCP := c.wasTCP
	c.wasTCP = car.name == "tcp"
	c.mu.Unlock()
	if car.conn != nil && welcome.Probe != 0 {
		c.ep.startProbe(ctx, car.conn.RemoteAddr(), welcome)
	}
	defer func() {
		c.mu.Lock()
		c.w, c.conn, c.out, c.stop = nil, nil, nil, nil
		c.statements = nil
		c.mu.Unlock()
	}()
	go c.writeRelay(car, w, out, done)
	if car.conn != nil {
		go func() {
			for {
				b, err := car.conn.ReceiveDatagram(ctx)
				if err != nil {
					return
				}
				if from, pkt, err := wire.SplitRelay(b); err == nil {
					c.relay.deliver(from, pkt)
				}
			}
		}()
	}
	c.ep.log.Info("hub channel up", "hub", c.hub.Key.Short(), "carrier", car.name, "observed", welcome.Observed)
	c.ep.onHubUp(c)
	if car.name == "udp" && wasTCP {
		c.ep.searchAfresh()
	}
	if car.name == "tcp" && c.hub.UDP != "" && !c.ep.cfg.TCPOnly {
		go c.again(ctx, ch, done)
	}
	for _, f := range early {
		c.handleFrame(w, f[0][0], f[1])
	}
	// A hub that asked for signed statements is sent what it has not
	// acknowledged yet.
	if c.ep.cfg.Statements != nil && len(welcome.Statements) > 0 {
		for _, signed := range c.ep.cfg.Statements(welcome.Statements) {
			if err := w.Frame(wire.FrameStatement, signed); err != nil {
				return fmt.Errorf("statements: %w", err)
			}
		}
	}

	pingCtx, cancelPing := context.WithCancel(ctx)
	defer cancelPing()
	go c.censusLoop(pingCtx, w)
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-t.C:
				if err := w.Frame(wire.FramePing, nil); err != nil {
					return
				}
			}
		}
	}()

	for {
		typ, payload, err := wire.ReadFrame(car.rw)
		if err != nil {
			return err
		}
		c.handleFrame(w, typ, payload)
	}
}

// again tries the hub over UDP while the channel on is up over TCP, and
// has the device move to the channel the hub welcomes it on there. A hub
// closes the channel it had to a device when it welcomes the device on
// another, so a try is announced before it is made: run, which sees the
// channel on TCP end, waits for what comes of the try.
func (c *hubClient) again(ctx context.Context, on *channel, done <-chan struct{}) {
	c.mu.Lock()
	wait := c.againIn
	c.mu.Unlock()
	most := max(wait, udpAgainMost)
	for {
		t := time.NewTimer(wait + rand.N(wait/4+1))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-done:
			t.Stop()
			return
		case <-t.C:
		}
		mv := make(chan *channel, 1)
		c.mu.Lock()
		if c.w != on.w {
			c.mu.Unlock()
			return // the channel on TCP is over, and run is past it
		}
		c.move = mv
		c.mu.Unlock()
		ch := c.overUDP(ctx)
		if ch == nil {
			c.mu.Lock()
			if c.move == mv {
				c.move = nil
			}
			c.mu.Unlock()
			mv <- nil
			wait = min(2*wait, most)
			continue
		}
		c.ep.log.Info("the hub answers over udp again; the channel moves to it", "hub", c.hub.Key.Short())
		mv <- ch
		on.car.stop()
		return
	}
}

// overUDP dials the hub over UDP and greets it, in the time a dial and a
// welcome get: the channel, or nil.
func (c *hubClient) overUDP(ctx context.Context) *channel {
	car, err := c.dialQUIC(ctx)
	if err != nil {
		return nil
	}
	late := time.AfterFunc(c.ep.greetWait(), car.stop)
	left := context.AfterFunc(ctx, car.stop)
	ch, err := c.greet(car)
	left()
	if !late.Stop() || err != nil || ctx.Err() != nil {
		car.stop()
		return nil
	}
	ch.moved = true
	return ch
}

// moved waits for the try over UDP that was under way when the channel
// ended, when one was, and gives the channel it came to, or nil.
func (c *hubClient) moved(ctx context.Context) *channel {
	c.mu.Lock()
	mv := c.move
	c.move = nil
	c.mu.Unlock()
	if mv == nil {
		return nil
	}
	select {
	case ch := <-mv:
		return ch
	case <-ctx.Done():
		// The try ends with the client, and what it came to is closed.
		go func() {
			if ch := <-mv; ch != nil {
				ch.car.stop()
			}
		}()
		return nil
	}
}

// lasted notes how long a channel was up, for the next time on TCP.
func (c *hubClient) lasted(ch *channel, d time.Duration) {
	if ch.car.name != "udp" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case d >= udpLasted:
		c.againIn = c.ep.udpAgain()
	case ch.moved:
		c.againIn = min(2*c.againIn, udpAgainSlowest)
	}
}

func (c *hubClient) handleFrame(w *wire.Writer, typ byte, payload []byte) {
	switch typ {
	case wire.FrameCandidates:
		var cand wire.Candidates
		if err := identity.UnmarshalLenient(payload, &cand); err != nil {
			c.ep.log.Warn("hub sent bad candidates", "err", err)
			return
		}
		c.ep.onCandidates(c, cand)
	case wire.FrameSeek:
		var sk wire.Seek
		if err := identity.UnmarshalLenient(payload, &sk); err != nil {
			c.ep.log.Warn("hub sent a bad port search", "err", err)
			return
		}
		c.ep.onSeek(c, sk)
	case wire.FrameRelay:
		if from, pkt, err := wire.SplitRelay(payload); err == nil {
			c.relay.deliver(from, pkt)
		}
	case wire.FrameError:
		var e wire.Error
		_ = identity.UnmarshalLenient(payload, &e)
		c.ep.log.Warn("hub error", "hub", c.hub.Key.Short(), "msg", e.Msg)
	case wire.FrameTask:
		if c.ep.cfg.OnTask == nil {
			return
		}
		var t wire.RepairTask
		if err := identity.UnmarshalLenient(payload, &t); err != nil {
			c.ep.log.Warn("hub sent a bad repair task", "err", err)
			return
		}
		c.ep.cfg.OnTask(&t, func(r *wire.TaskReport) error { return c.sendMessage(wire.FrameTaskReport, r) })
	case wire.FrameRevocation:
		if c.ep.cfg.OnRevocation == nil {
			return
		}
		r, err := identity.DecodeRevocation(payload)
		if err != nil {
			c.ep.log.Warn("hub sent a bad revocation", "err", err)
			return
		}
		c.ep.cfg.OnRevocation(r)
	case wire.FrameSeatsEnded:
		if c.ep.cfg.OnSeatsEnded == nil {
			return
		}
		r, err := identity.DecodeSeatsEnded(payload)
		if err != nil {
			c.ep.log.Warn("hub sent a bad record of ended seats", "err", err)
			return
		}
		c.ep.cfg.OnSeatsEnded(r)
	case wire.FrameRelease:
		if c.ep.cfg.OnRelease == nil {
			return
		}
		var h wire.ReleaseHint
		if err := identity.UnmarshalLenient(payload, &h); err != nil {
			c.ep.log.Warn("hub sent a bad release hint", "err", err)
			return
		}
		c.ep.cfg.OnRelease(&h)
	case wire.FrameStatementAck:
		if c.ep.cfg.OnStatementAck == nil {
			return
		}
		var a wire.StatementAck
		if err := identity.UnmarshalLenient(payload, &a); err != nil {
			c.ep.log.Warn("hub sent a bad acknowledgement of a statement", "err", err)
			return
		}
		c.ep.cfg.OnStatementAck(a)
	case wire.FramePing:
		_ = w.Frame(wire.FramePong, nil)
	case wire.FramePong:
	}
}

// writeRelay drains the queue: datagrams on a QUIC carrier, frames otherwise
// or when a packet does not fit a datagram.
func (c *hubClient) writeRelay(car *carrier, w *wire.Writer, out chan []byte, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case b := <-out:
			if car.conn != nil && car.conn.SendDatagram(b) == nil {
				continue
			}
			if err := w.Frame(wire.FrameRelay, b); err != nil {
				return
			}
		}
	}
}

func (c *hubClient) dial(ctx context.Context) (*carrier, error) {
	var firstErr error
	if c.hub.UDP != "" && !c.ep.cfg.TCPOnly {
		car, err := c.dialQUIC(ctx)
		if err == nil {
			return car, nil
		}
		firstErr = err
	}
	if c.hub.TCP != "" {
		car, err := c.dialTCP(ctx)
		if err == nil {
			return car, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("no hub address configured")
	}
	return nil, firstErr
}

func (c *hubClient) dialQUIC(ctx context.Context) (*carrier, error) {
	addr, err := net.ResolveUDPAddr("udp", c.hub.UDP)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := c.ep.tr.Dial(dctx, addr, c.ep.cfg.Identity.ClientConfig(c.hub.Key, c.ep.cfg.Allow), hubQUICConfig)
	if err != nil {
		return nil, err
	}
	st, err := conn.OpenStreamSync(dctx)
	if err != nil {
		_ = conn.CloseWithError(0, "no stream")
		return nil, err
	}
	var dg *quic.Conn
	if conn.ConnectionState().SupportsDatagrams.Remote {
		dg = conn
	}
	return &carrier{name: "udp", rw: st, conn: dg, stop: func() { _ = conn.CloseWithError(0, "bye") }}, nil
}

func (c *hubClient) dialTCP(ctx context.Context) (*carrier, error) {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: c.ep.cfg.Identity.ClientConfig(c.hub.Key, c.ep.cfg.Allow)}
	conn, err := d.DialContext(ctx, "tcp", c.hub.TCP)
	if err != nil {
		return nil, err
	}
	return &carrier{name: "tcp", rw: conn, stop: func() { _ = conn.Close() }}, nil
}

var _ = slog.Logger{}
