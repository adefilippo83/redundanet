package shareproto

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// stuck is a stream to a server whose connection lives while it does not
// do its part: it says what answers holds and then nothing, and takes
// take bytes after the request and then none. Each write it takes costs
// every.
type stuck struct {
	answers bytes.Buffer
	take    int // bytes taken after the request; under zero, all
	every   time.Duration

	mu                    sync.Mutex
	requested             bool
	taken                 int
	writeGone, readGone   chan struct{}
	writeOnce, readOnce   sync.Once
	cancelWrite, closings int
}

func newStuck(take int, answers ...*Response) *stuck {
	s := &stuck{take: take, writeGone: make(chan struct{}), readGone: make(chan struct{})}
	for _, a := range answers {
		if err := writeMsg(&s.answers, a); err != nil {
			panic(err)
		}
	}
	return s
}

func (s *stuck) Write(p []byte) (int, error) {
	s.mu.Lock()
	first := !s.requested
	s.requested = true
	wait := !first && s.take >= 0 && s.taken+len(p) > s.take
	if !first && !wait {
		s.taken += len(p)
	}
	s.mu.Unlock()
	if wait {
		<-s.writeGone
		return 0, errors.New("the write half was given up")
	}
	if !first && s.every > 0 {
		select {
		case <-s.writeGone:
			return 0, errors.New("the write half was given up")
		case <-time.After(s.every):
		}
	}
	return len(p), nil
}

func (s *stuck) Read(p []byte) (int, error) {
	s.mu.Lock()
	n, _ := s.answers.Read(p)
	s.mu.Unlock()
	if n > 0 {
		return n, nil
	}
	<-s.readGone
	return 0, errors.New("the read half was given up")
}

func (s *stuck) Close() error {
	s.mu.Lock()
	s.closings++
	s.mu.Unlock()
	return nil
}

func (s *stuck) CancelRead(quic.StreamErrorCode) { s.readOnce.Do(func() { close(s.readGone) }) }

func (s *stuck) CancelWrite(quic.StreamErrorCode) {
	s.mu.Lock()
	s.cancelWrite++
	s.mu.Unlock()
	s.writeOnce.Do(func() { close(s.writeGone) })
}

func (s *stuck) gaveUpWriting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelWrite > 0
}

// oneBlock is a descriptor of an object of one segment and that
// segment's one block of a share.
func oneBlock(size int) (*object.SignedDescriptor, []byte) {
	sd := &object.SignedDescriptor{Descriptor: object.Descriptor{Size: uint64(size), SegmentSize: 8 << 20, K: 1, N: 2}}
	return sd, make([]byte, sd.Descriptor.Geometry().BlockSize(0))
}

// ended runs fn and fails the test when it has not returned in time: a
// wait without end is what these tests are about.
func ended(t *testing.T, what string, fn func() error) (error, time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err, time.Since(start)
	case <-time.After(30 * time.Second):
		t.Fatalf("%s is still waited for after 30 s", what)
		return nil, 0
	}
}

// A server that took a share's request and then reads none of its bytes
// held the store for as long as the connection lived: a stream's write
// waits for the far side with no end of its own. The share is given up
// after the client's wait, and its write half let go of.
func TestAShareWhoseBytesAreNotTakenIsGivenUp(t *testing.T) {
	sd, block := oneBlock(300 << 10)
	for _, c := range []struct {
		what string
		put  func(c *Client, st *stuck) error
	}{
		{"a share sent block by block", func(c *Client, st *stuck) error {
			p, err := c.BeginPut(context.Background(), identity.Key{1}, sd, 0)
			if err != nil {
				return err
			}
			if err := p.Write(0, block); err != nil {
				_ = p.Finish()
				return err
			}
			return p.Finish()
		}},
		{"a share sent whole", func(c *Client, st *stuck) error {
			return c.PutWhole(context.Background(), identity.Key{1}, sd, 0, block)
		}},
		{"a share sent by the older call", func(c *Client, st *stuck) error {
			return c.PutShare(context.Background(), identity.Key{1}, sd, 0, func(int) ([]byte, error) { return block, nil })
		}},
	} {
		// It takes two pieces and then none.
		st := newStuck(2*piece, &Response{Status: StatusOK})
		client := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
		client.Stall = 150 * time.Millisecond
		err, waited := ended(t, c.what, func() error { return c.put(client, st) })
		if !errors.Is(err, ErrSilent) {
			t.Fatalf("%s to a server that stopped taking it: %v, want ErrSilent", c.what, err)
		}
		if waited < 140*time.Millisecond {
			t.Fatalf("%s was given up after %v, before the wait of 150 ms", c.what, waited)
		}
		if !st.gaveUpWriting() {
			t.Fatalf("%s: the write half was not given up, so the write would still wait", c.what)
		}
	}
}

// The wait is for the server taking nothing, not for a block: a link that
// carries a block slower than the wait, and still carries it, is not cut.
func TestASlowLinkThatStillDeliversIsNotCut(t *testing.T) {
	sd, block := oneBlock(120 * piece)
	// Each piece takes 10 ms or more, so the block takes 1.2 s at least:
	// three times the wait.
	st := newStuck(-1, &Response{Status: StatusOK}, &Response{Status: StatusOK})
	st.every = 10 * time.Millisecond
	client := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
	client.Stall = 400 * time.Millisecond
	err, took := ended(t, "a share on a slow link", func() error {
		p, err := client.BeginPut(context.Background(), identity.Key{1}, sd, 0)
		if err != nil {
			return err
		}
		if err := p.Write(0, block); err != nil {
			return err
		}
		return p.Finish()
	})
	if err != nil {
		t.Fatalf("a share that went slowly, after %v: %v", took, err)
	}
	if took < client.Stall {
		t.Fatalf("the share took %v, less than the wait of %v: the test did not try what it is for", took, client.Stall)
	}
	if st.gaveUpWriting() {
		t.Fatal("the write half of a share that arrived was given up")
	}
	if st.taken != len(block) {
		t.Fatalf("the server took %d of the block's %d bytes", st.taken, len(block))
	}
}

// A server that took every byte of a share and then says nothing of it
// held the store in the same way. So did one that took the request of a
// share sent whole and never answered it.
func TestAShareWithNoVerdictIsGivenUp(t *testing.T) {
	sd, block := oneBlock(40 << 10)
	for _, c := range []struct {
		what    string
		answers []*Response
		put     func(c *Client) error
	}{
		{"a share sent block by block, no verdict", []*Response{{Status: StatusOK}}, func(c *Client) error {
			p, err := c.BeginPut(context.Background(), identity.Key{1}, sd, 0)
			if err != nil {
				return err
			}
			if err := p.Write(0, block); err != nil {
				return err
			}
			return p.Finish()
		}},
		{"a share sent whole, no verdict", []*Response{{Status: StatusOK}}, func(c *Client) error {
			return c.PutWhole(context.Background(), identity.Key{1}, sd, 0, block)
		}},
		{"a share sent whole, no answer at all", nil, func(c *Client) error {
			return c.PutWhole(context.Background(), identity.Key{1}, sd, 0, block)
		}},
	} {
		st := newStuck(-1, c.answers...)
		client := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
		client.Stall = 150 * time.Millisecond
		err, waited := ended(t, c.what, func() error { return c.put(client) })
		if !errors.Is(err, ErrSilent) {
			t.Fatalf("%s: %v, want ErrSilent", c.what, err)
		}
		if waited < 140*time.Millisecond {
			t.Fatalf("%s was given up after %v, before the wait of 150 ms", c.what, waited)
		}
		select {
		case <-st.readGone:
		default:
			t.Fatalf("%s: the read half was not let go of", c.what)
		}
	}
}

// A share that a server refuses is still said to be refused, and one it
// holds already to be held: the bounds change nothing of an answer that
// comes.
func TestAnAnswerThatComesIsStillTheAnswer(t *testing.T) {
	sd, block := oneBlock(40 << 10)
	put := func(answers ...*Response) error {
		st := newStuck(-1, answers...)
		client := NewClient(func(context.Context, identity.Key) (wire.Stream, string, error) { return st, "test", nil })
		client.Stall = 5 * time.Second
		err, _ := ended(t, "a share", func() error { return client.PutWhole(context.Background(), identity.Key{1}, sd, 0, block) })
		return err
	}
	if err := put(&Response{Status: StatusOK}, &Response{Status: StatusOK}); err != nil {
		t.Fatalf("a share the server took: %v", err)
	}
	if err := put(&Response{Status: StatusOK, Complete: true}); err != nil {
		t.Fatalf("a share the server holds: %v", err)
	}
	var se *StatusError
	if err := put(&Response{Status: StatusQuota, Message: "no room"}); !errors.As(err, &se) || se.Status != StatusQuota || errors.Is(err, ErrSilent) {
		t.Fatalf("a share the server refused: %v", err)
	}
	if err := put(&Response{Status: StatusOK}, &Response{Status: StatusNoSpace}); !errors.As(err, &se) || se.Status != StatusNoSpace {
		t.Fatalf("a share the server could not keep: %v", err)
	}
}
