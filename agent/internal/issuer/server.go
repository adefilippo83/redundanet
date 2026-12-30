package issuer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// Asker is who asks, as the issuer knows it: the key the device proved,
// and the address the connection came from.
type Asker struct {
	Key  identity.Key
	Addr net.Addr
}

// Config makes a server.
type Config struct {
	// Issuer is the key that signs, its appointment and the device that
	// keeps the buckets.
	Issuer *seat.Issuer
	// Standbys are the other devices that keep the buckets, which an
	// answer names after the one that appointed the issuer.
	Standbys []identity.Key
	// May says whether a device that proved a key is given a seat, from
	// the token of its question. It is the one place that decides, and
	// there is no default: a server without it answers nobody. who, when
	// it is not empty, names what asks as the place it runs in knows it
	// (a pod, by its name and uid): the first key that asks under a name
	// is the only one the server signs for it (oneKey). An error is said
	// to the asking device as it is, so it holds nothing that is a
	// secret.
	May func(ctx context.Context, a Asker, token []byte) (who string, err error)
	// PerMinute bounds the questions of one address in a minute; 0 is
	// DefaultPerMinute.
	PerMinute int
	Log       *slog.Logger
	Now       func() time.Time
}

// DefaultPerMinute is how many questions an address asks in a minute. A
// device asks once at its start and once at half of its seat's life.
const DefaultPerMinute = 60

// maxAtOnce bounds the connections that are being answered at once, and
// maxNames the names the server remembers a key for.
const (
	maxAtOnce = 64
	maxNames  = 1 << 16
)

// named is the key a name asked with first, and the end of the last
// seat this server signed for it.
type named struct {
	key  identity.Key
	ends time.Time
}

// Server answers devices that ask for a seat.
type Server struct {
	cfg  Config
	log  *slog.Logger
	tls  *tls.Config
	slot chan struct{}
	// The times it holds an exchange to, as they were when it was made.
	handshake, exchange time.Duration

	// How many names it remembers a key for, as it was when it was made.
	maxNames int

	mu    sync.Mutex
	asked map[string]*rate  // by the address's host
	names map[string]*named // the key each name asked with first
	// Signed counts the seats that were signed, and Refused the
	// questions that were not answered with one.
	signed, refused int64
}

type rate struct {
	since time.Time
	n     int
}

// New makes a server for an issuer.
func New(cfg Config) (*Server, error) {
	if cfg.Issuer == nil || cfg.May == nil {
		return nil, errors.New("issuer: no issuer, or nothing that says who may ask")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.PerMinute <= 0 {
		cfg.PerMinute = DefaultPerMinute
	}
	if len(cfg.Standbys) >= maxKeepers {
		return nil, fmt.Errorf("issuer: at most %d devices stand by", maxKeepers-1)
	}
	key, err := identity.DeviceKeyFromSeed(cfg.Issuer.Seed)
	if err != nil {
		return nil, errors.New("issuer: its key does not read")
	}
	// It signs one seat before it listens: an issuer whose appointment
	// has ended, or whose clock is before its appointment, says so at
	// its start and not to the first device that asks.
	probe, err := identity.NewDeviceKey()
	if err != nil {
		return nil, err
	}
	if _, err := cfg.Issuer.Sign(probe.ID(), cfg.Now()); err != nil {
		return nil, fmt.Errorf("issuer: it signs no seat now (%w): the appointment has ended, or this machine's clock is before the moment it was made", err)
	}
	mine, err := leaf(key)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, log: cfg.Log.With("component", "issuer"), slot: make(chan struct{}, maxAtOnce), handshake: handshakeTime, exchange: exchangeTime,
		maxNames: maxNames, asked: map[string]*rate{}, names: map[string]*named{}}
	s.tls = &tls.Config{
		Certificates: []tls.Certificate{mine},
		NextProtos:   []string{ALPN},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			_, err := keyOf(raw)
			return err
		},
		SessionTicketsDisabled: true,
	}
	return s, nil
}

// ErrNotLoopback says an address is not of this machine alone.
var ErrNotLoopback = errors.New("issuer: with --local the issuer listens on a loopback address only, such as 127.0.0.1")

// Listen opens the issuer's port, and is the one place its listener is
// made. local says whoever reaches the port is given a seat, and then
// an address that is not a loopback IP is refused here.
func Listen(addr string, local bool) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("issuer: %q is not an address with a port: %w", addr, err)
	}
	if ip := net.ParseIP(host); local && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("%w: %s is not one", ErrNotLoopback, addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("issuer: %s is not free to listen on: %w", addr, err)
	}
	return ln, nil
}

// ErrNotThisMachine is what Local says to a device that is not of this
// machine.
var ErrNotThisMachine = errors.New("this issuer answers the machine it runs on and no other")

// Local is May for one machine: whoever reaches the port is given a
// seat. It is for a listener that Listen made with local set, and holds
// that by itself too: a device whose address is not a loopback one is
// given nothing, whatever the listener is.
func Local(_ context.Context, a Asker, _ []byte) (string, error) {
	if a.Addr == nil {
		return "", ErrNotThisMachine
	}
	host, _, err := net.SplitHostPort(a.Addr.String())
	if err != nil {
		host = a.Addr.String()
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return "", ErrNotThisMachine
	}
	return "", nil
}

// Serve answers on ln until ctx ends, and closes it.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return err
		}
		select {
		case s.slot <- struct{}{}:
		default:
			// Too many at once: this one is not answered, and asks again.
			_ = c.Close()
			continue
		}
		go func() {
			defer func() { <-s.slot }()
			s.serve(ctx, c)
		}()
	}
}

// Counts is how many seats were signed and how many questions were not
// answered with one, since the server started.
func (s *Server) Counts() (signed, refused int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signed, s.refused
}

func (s *Server) count(ok bool) {
	s.mu.Lock()
	if ok {
		s.signed++
	} else {
		s.refused++
	}
	s.mu.Unlock()
}

// allowed counts a question of an address, and says whether it is
// within what an address asks in a minute.
func (s *Server) allowed(addr net.Addr, now time.Time) bool {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		host = addr.String()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.asked) > 4096 {
		for h, r := range s.asked {
			if now.Sub(r.since) >= time.Minute {
				delete(s.asked, h)
			}
		}
	}
	r := s.asked[host]
	if r == nil || now.Sub(r.since) >= time.Minute {
		r = &rate{since: now}
		s.asked[host] = r
	}
	r.n++
	return r.n <= s.cfg.PerMinute
}

// oneKey holds a name to the first key it asked with. A name is
// remembered for as long as the server runs, and while there is room
// for it: when the server holds as many names as it remembers, it
// forgets those whose last seat has ended, which is what a pod that is
// gone leaves, since one that lives asks at half of its seat's life. A
// name that then cannot be remembered is given no seat: the rule is
// not left out for a count.
func (s *Server) oneKey(who string, key identity.Key, now time.Time) bool {
	if who == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if have, ok := s.names[who]; ok {
		return have.key == key
	}
	if len(s.names) >= s.maxNames {
		for w, n := range s.names {
			if !now.Before(n.ends) {
				delete(s.names, w)
			}
		}
		if len(s.names) >= s.maxNames {
			return false
		}
	}
	s.names[who] = &named{key: key}
	return true
}

// signedFor notes the end of the seat that was signed for a name.
func (s *Server) signedFor(who string, ends time.Time) {
	if who == "" {
		return
	}
	s.mu.Lock()
	if n := s.names[who]; n != nil {
		n.ends = ends
	}
	s.mu.Unlock()
}

func (s *Server) serve(ctx context.Context, raw net.Conn) {
	defer raw.Close()
	now := s.cfg.Now()
	_ = raw.SetDeadline(time.Now().Add(s.handshake))
	if !s.allowed(raw.RemoteAddr(), now) {
		s.count(false)
		return
	}
	c := tls.Server(raw, s.tls)
	hctx, cancel := context.WithTimeout(ctx, s.handshake)
	err := c.HandshakeContext(hctx)
	cancel()
	if err != nil {
		s.count(false)
		return
	}
	_ = raw.SetDeadline(time.Now().Add(s.exchange))
	key, err := keyOfState(c.ConnectionState())
	if err != nil {
		s.count(false)
		return
	}
	var q question
	if err := readMsg(c, &q); err != nil {
		s.count(false)
		_ = writeMsg(c, &answer{V: protoVersion, Refused: err.Error()})
		return
	}
	refuse := func(why string) {
		s.count(false)
		s.log.Info("no seat was signed", "device", key.Short(), "why", why)
		_ = writeMsg(c, &answer{V: protoVersion, Refused: why})
	}
	qctx, cancel := context.WithTimeout(ctx, s.exchange)
	who, err := s.cfg.May(qctx, Asker{Key: key, Addr: raw.RemoteAddr()}, q.Token)
	cancel()
	if err != nil {
		refuse(err.Error())
		return
	}
	if !s.oneKey(who, key, now) {
		refuse("this issuer gave a seat to another key for the same pod, and a pod is one device")
		return
	}
	sc, err := s.cfg.Issuer.Sign(key, now)
	if err != nil {
		refuse("the issuer signs no seat for this key now")
		s.log.Warn("a seat could not be signed", "err", err)
		return
	}
	s.signedFor(who, sc.Certificate.EndsAt)
	keepers := append([]identity.Key{s.cfg.Issuer.Keeper}, s.cfg.Standbys...)
	if err := writeMsg(c, &answer{V: protoVersion, Certificate: sc, Keepers: keepers}); err != nil {
		s.count(false)
		return
	}
	s.count(true)
	attrs := []any{"device", key.Short(), "ends", sc.Certificate.EndsAt.UTC().Format(time.RFC3339)}
	if who != "" {
		attrs = append(attrs, "asked_as", who)
	}
	s.log.Info("a seat was signed", attrs...)
}
