package engine

import (
	"context"
	"errors"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
)

// A server whose connection lives while it answers nothing costs every
// request its whole time, and a read or a store begins with a question to
// every server: with one such server a restore waited the request's time
// for each file. The transport knows a server that is off, which has no
// connection (see Config.NoPath); this one it cannot tell from a healthy
// one. So the engine remembers it: a server that took a request and let
// its time run out is given only a short wait for the next minute, and
// is offered no share. Its first answer ends that, and so does the
// minute, after which it gets a request's whole time again: a server that
// was only slow is asked as before within the minute.

// silenceHolds is how long a server that let a request run out is given
// the short wait.
const silenceHolds = time.Minute

// silentWait is that wait: what the transport gives a server that has
// been out of reach. A variable for the tests.
var silentWait = 2 * time.Second

// within gives a request to one server its time, and takes back what came
// of it: end is called with the request's error, once, and releases the
// context. A stream the request opened lives on after it.
func (e *Native) within(ctx context.Context, dev identity.Key) (context.Context, func(error)) {
	return e.withinFor(ctx, dev, e.cfg.Timeout)
}

// withinFor is within for a request with a time of its own.
func (e *Native) withinFor(ctx context.Context, dev identity.Key, wait time.Duration) (context.Context, func(error)) {
	short := e.silent(dev)
	if short {
		wait = min(wait, silentWait)
	}
	cctx, cancel := context.WithTimeout(ctx, wait)
	return cctx, func(err error) {
		cancel()
		e.heard(dev, err, short)
	}
}

// heard notes what a request to a server came to. An answer, a refusal
// included, ends the server's silence. A request that had its whole time
// and was not answered begins it; one that had the short wait does not
// begin it again, or a server that is slow, and not silent, would never
// be given the time to answer.
func (e *Native) heard(dev identity.Key, err error, short bool) {
	var se *shareproto.StatusError
	switch {
	case err == nil || errors.As(err, &se):
		e.mu.Lock()
		delete(e.silences, dev)
		e.mu.Unlock()
	case errors.Is(err, shareproto.ErrSilent) && !short && dev != e.cfg.Device.ID():
		e.mu.Lock()
		if e.silences == nil {
			e.silences = map[identity.Key]time.Time{}
		}
		e.silences[dev] = e.cfg.Now()
		e.mu.Unlock()
		e.log.Info("a server took a request and did not answer; it gets a short wait for a while", "server", dev.Short(), "for", silenceHolds.String())
	}
}

// silent says a server let a request run out within silenceHolds and has
// not answered since, while the transport still has a connection to it.
// Without a connection it is the transport's to wait for: a laptop that
// wakes up finds every request it left run out, and its servers are not
// silent, they are being connected to again.
func (e *Native) silent(dev identity.Key) bool {
	e.mu.Lock()
	at, ok := e.silences[dev]
	if ok && e.cfg.Now().Sub(at) >= silenceHolds {
		delete(e.silences, dev)
		ok = false
	}
	e.mu.Unlock()
	return ok && (e.cfg.Connected == nil || e.cfg.Connected(dev))
}
