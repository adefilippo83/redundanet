package engine

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// A server whose connection lives while it answers nothing cost every
// read the whole time a server is given: the question of who holds an
// object goes to every server and waits for each. It is remembered now.
// The first request that runs out waits that whole time; for the next
// minute the server gets a short wait. Its first answer ends that, the
// minute ends it, and a server the transport has no connection to is not
// held to be silent at all.
func TestASilentServerIsGivenAShortWaitForAWhile(t *testing.T) {
	const whole, short = 2 * time.Second, 100 * time.Millisecond
	was := silentWait
	silentWait = short
	t.Cleanup(func() { silentWait = was })

	g, alice, _ := newGrid(t)
	// The object is stored with the time the other tests give a server,
	// and the short one is set after it: see storedOnBoth.
	e, w := g.watchedEngineWithin(t, alice, 30*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data := pattern(3000, 71)
	// Each of the two servers holds two shares of the four, which is
	// what a read needs: it passes with either of them silent.
	rc := g.storedOnBoth(t, e, data)
	e.cfg.Timeout = whole
	var quiet identity.Key
	for dev := range g.servers {
		quiet = dev
		break
	}
	silence := func(on bool) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if !on {
			w.fault = nil
			return
		}
		w.fault = func(s *watched) error {
			if s.peer == quiet {
				return errSilent
			}
			return nil
		}
	}
	read := func(what string) time.Duration {
		t.Helper()
		var out bytes.Buffer
		start := time.Now()
		err := e.Get(ctx, rc, &out, nil)
		took := time.Since(start)
		if err != nil || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("%s: %v (%d bytes read)", what, err, out.Len())
		}
		return took
	}
	const slow, fast = whole - 100*time.Millisecond, whole - 600*time.Millisecond
	asked := func() int { return w.count(shareproto.TypeHas, quiet) }

	silence(true)
	if took := read("the first read with a silent server"); took < slow {
		t.Fatalf("the first read took %v: the silent server was not given its whole time of %v", took, whole)
	}
	before := asked()
	for i := 0; i < 3; i++ {
		if took := read("a read with a server known to be silent"); took > fast {
			t.Fatalf("read %d after the server went silent took %v: it was given its whole time again", i+1, took)
		}
	}
	if n := asked() - before; n < 3 {
		t.Fatalf("the silent server was asked %d times in three reads: it is to be asked, with a short wait, so that its answer is heard", n)
	}
	// A store offers it no share meanwhile, and does not wait for it.
	puts := w.count(shareproto.TypePut, quiet)
	start := time.Now()
	if _, err := e.Put(ctx, bytes.NewReader(pattern(4000, 72)), 4000); err != nil && !errors.Is(err, ErrNotEnoughServers) {
		t.Fatalf("a store with a silent server: %v", err)
	}
	if took := time.Since(start); took > fast {
		t.Fatalf("a store with a server known to be silent took %v", took)
	}
	if n := w.count(shareproto.TypePut, quiet) - puts; n != 0 {
		t.Fatalf("a server known to be silent was offered %d shares", n)
	}

	// A minute on it gets its whole time again, and is silent again.
	// The minute is from the request that had its whole time: a short
	// wait that ran out meanwhile does not begin it again, or a server
	// that is only slow would never be given the time to answer.
	g.advance(silenceHolds - 20*time.Second)
	if took := read("a read forty seconds on"); took > fast {
		t.Fatalf("forty seconds on, the read took %v: the server was given its whole time before the minute was over", took)
	}
	g.advance(21 * time.Second)
	if took := read("a read a minute on"); took < slow {
		t.Fatalf("a minute on, the read took %v: the server was not given its whole time of %v again", took, whole)
	}
	if took := read("the read after that"); took > fast {
		t.Fatalf("the server was silent again, and the next read took %v", took)
	}

	// Its first answer ends it: silent once more after it, the server
	// gets its whole time.
	silence(false)
	if took := read("a read the server answers"); took > fast {
		t.Fatalf("the server answers, and the read took %v", took)
	}
	silence(true)
	if took := read("a read after the server answered and went silent again"); took < slow {
		t.Fatalf("the server had answered; silent again, it was given %v, not its whole time of %v", took, whole)
	}

	// Without a connection it is the transport's to wait for.
	e.cfg.Connected = func(dev identity.Key) bool { return dev != quiet }
	if took := read("a read while the transport has no connection to the server"); took < slow {
		t.Fatalf("a server the transport is reaching again was given %v, not its whole time of %v", took, whole)
	}
	e.cfg.Connected = nil
	if took := read("a read with the connection back"); took > fast {
		t.Fatalf("connected and silent, the server cost the read %v", took)
	}
	silence(false)
	if n := w.unreleased(); n != 0 {
		t.Fatalf("%d streams were not let go of", n)
	}
}

// A read that fails while servers were left unasked, being out of reach
// for a while, says so: the object may be there, and whoever reads can
// try again when the network is back. It does not say a server was asked
// and did not answer, which is another thing.
func TestAReadThatLeftServersUnaskedSaysSo(t *testing.T) {
	g, alice, _ := newGrid(t)
	e, _ := g.watchedEngine(t, alice)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	data := pattern(3000, 73)
	rc := stored(t, e, data)

	var out bytes.Buffer
	e.cfg.NoPath = func(identity.Key) bool { return true }
	err := e.Get(ctx, rc, &out, nil)
	if !errors.Is(err, ErrNotReadable) || !errors.Is(err, ErrOutOfReach) || errors.Is(err, ErrUnreachable) {
		t.Fatalf("a read with every server out of reach: %v, want not readable and out of reach", err)
	}
	e.cfg.NoPath = nil
	out.Reset()
	if err := e.Get(ctx, rc, &out, nil); err != nil || !bytes.Equal(out.Bytes(), data) {
		t.Fatalf("the same read with the servers back: %v", err)
	}
}

// Over the mesh, a share's bytes that a server does not read wait in the
// stream's window with no end of their own. The client gives the write
// half of a real stream up after its wait, and the store returns.
func TestAShareNobodyReadsIsGivenUpOverTheMesh(t *testing.T) {
	g, alice, _ := newGrid(t)
	mute := newMember(t, 9, identity.RoleStorage)
	hold := make(chan struct{})
	took := make(chan struct{}, 4)
	g.endpoint(t, mute, func(_ identity.Peer, _ string, st wire.Stream) {
		// It takes the stream and reads nothing of it.
		took <- struct{}{}
		<-hold
		st.CancelRead(1)
		_ = st.Close()
	})
	t.Cleanup(func() { close(hold) })
	laptop := deviceOf(t, alice.seed, identity.RoleClient)
	ep := g.endpoint(t, laptop, nil)
	ep.Connect(mute.dev.ID())
	client := shareproto.NewClient(ep.OpenStream)
	client.Stall = time.Second

	// Far more than a stream's window lets through unread.
	sd := &object.SignedDescriptor{Descriptor: object.Descriptor{Size: 24 << 20, SegmentSize: 32 << 20, K: 1, N: 2}}
	block := make([]byte, sd.Descriptor.Geometry().BlockSize(0))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ended := make(chan error, 1)
	start := time.Now()
	go func() { ended <- client.PutWhole(ctx, mute.dev.ID(), sd, 0, block) }()
	select {
	case err := <-ended:
		if !errors.Is(err, shareproto.ErrSilent) {
			t.Fatalf("a share that nobody read, after %v: %v, want the server's silence", time.Since(start), err)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("a share that nobody reads is still being written 45 s on; the client waits one second for the server")
	}
	select {
	case <-took:
	default:
		t.Fatal("the server never had the stream: the test did not try what it is for")
	}
}
