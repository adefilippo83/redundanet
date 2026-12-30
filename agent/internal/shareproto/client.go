package shareproto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Opener opens a stream to a peer; the endpoint's OpenStream fits.
type Opener func(ctx context.Context, peer identity.Key) (wire.Stream, string, error)

// Client speaks the protocol to storage servers.
type Client struct {
	open Opener
	// Stall is how long a share being stored waits for a server that
	// takes none of its bytes, or says nothing of them once they are
	// sent, before the share is given up. It bounds a wait, not a share:
	// a slow link that still delivers is not cut. Zero waits without end.
	Stall time.Duration
}

// stall is what a new client waits: long, since all it is for is to end a
// wait that had no end, on a server whose connection lives while it does
// nothing.
const stall = 2 * time.Minute

// NewClient wraps an opener.
func NewClient(open Opener) *Client { return &Client{open: open, Stall: stall} }

// ErrSilent comes with the error of a request that a server took and did
// not answer in its time, or of a share whose bytes a server stopped
// taking: the server is connected and says nothing. A request that found
// no connection to its server does not end so.
var ErrSilent = errors.New("the server took the request and did not answer")

// PathLocal is the path to this device's own server: in process.
const PathLocal = "local"

// LocalOpener opens streams to this device's own server without the
// network: each is an in-process pair whose far end goes to handle, as the
// endpoint hands it a peer's stream. A storage node is a server of its own
// backups; dialled over the mesh it would be both ends of one connection,
// which a session cannot hold, so the engine routes its own key here.
func LocalOpener(self identity.Peer, handle func(identity.Peer, string, wire.Stream)) Opener {
	return func(ctx context.Context, _ identity.Key) (wire.Stream, string, error) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		near, far := wire.Loopback()
		go handle(self, PathLocal, far)
		return near, PathLocal, nil
	}
}

// done releases a stream whose last byte has been read: the read half is
// cancelled with code 0 and the write half closed, so quic-go frees the
// stream on both ends and the server's stream limit gets its credit back.
// Without it a client leaks one half-open stream per request.
func done(st wire.Stream) {
	st.CancelRead(0)
	_ = st.Close()
}

// exchange sends a request and reads its answer. The answer to every
// request is small and a server gives it at once, so the wait for it ends
// with the context: a stream's read does not end with a context by
// itself, and a server that took a request and never answered held
// whoever asked for as long as the connection lived. Up to 3.0.73 that
// was so for every request but a read's, the question of what a server
// holds among them, which every read and every store begins with.
func (c *Client) exchange(ctx context.Context, peer identity.Key, req *Request) (wire.Stream, *Response, error) {
	st, _, err := c.open(ctx, peer)
	if err != nil {
		return nil, nil, err
	}
	if err := writeMsg(st, req); err != nil {
		st.CancelRead(1)
		_ = st.Close()
		return nil, nil, err
	}
	var resp Response
	stop := context.AfterFunc(ctx, func() { st.CancelRead(1) })
	err = readMsg(st, &resp)
	if !stop() {
		// The context has cut the stream: nothing more is read from it,
		// whether the answer had arrived or not. When it is the
		// request's time that ran out, the server was silent.
		if err = ctx.Err(); errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", ErrSilent, err)
		}
	}
	if err != nil {
		st.CancelRead(1)
		_ = st.Close()
		return nil, nil, fmt.Errorf("shareproto: %s: %w", req.Type, err)
	}
	if resp.Status != StatusOK {
		st.CancelRead(1)
		_ = st.Close()
		return nil, nil, &StatusError{Status: resp.Status, Message: resp.Message}
	}
	return st, &resp, nil
}

// piece is how much of a block is written to a stream in one go when the
// wait for the server is bounded: the bound is on a piece, so that it is
// a bound on the server taking nothing, not on a block, which a slow link
// carries in its own time.
const piece = 16 << 10

// send writes b to a stream and gives up, with ErrSilent, when the far
// side takes no piece of it for stall. A stream's write waits for the far
// side to read once its window is full, with no end of its own: a server
// that took a share's request and then read nothing held the store for
// as long as the connection lived.
func send(st wire.Stream, b []byte, stall time.Duration) error {
	if stall <= 0 {
		_, err := st.Write(b)
		return err
	}
	var cut atomic.Bool
	t := time.AfterFunc(stall, func() {
		cut.Store(true)
		st.CancelWrite(1)
	})
	for len(b) > 0 {
		n := min(len(b), piece)
		if _, err := st.Write(b[:n]); err != nil {
			t.Stop()
			if cut.Load() {
				return fmt.Errorf("%w: it took none of a share's bytes for %s", ErrSilent, stall)
			}
			return err
		}
		b = b[n:]
		t.Reset(stall)
	}
	if !t.Stop() && cut.Load() {
		// The stream was given up as the last piece went: what the
		// server has of it is not the share.
		return fmt.Errorf("%w: it took none of a share's bytes for %s", ErrSilent, stall)
	}
	return nil
}

// await reads a server's answer on a stream that has no context to end
// with, a share's first answer after its block or its verdict, and gives
// up, with ErrSilent, when none comes for stall.
func await(st wire.Stream, resp *Response, stall time.Duration) error {
	if stall <= 0 {
		return readMsg(st, resp)
	}
	var cut atomic.Bool
	t := time.AfterFunc(stall, func() {
		cut.Store(true)
		st.CancelRead(1)
	})
	err := readMsg(st, resp)
	t.Stop()
	if err != nil && cut.Load() {
		return fmt.Errorf("%w: nothing about a share for %s", ErrSilent, stall)
	}
	return err
}

// Has asks what a server holds of an owner's object; nil when nothing. A
// server from before objects were keyed by owner does not read the owner
// and answers for whoever holds the storage index there: what it holds
// for another member is nothing of this object.
func (c *Client) Has(ctx context.Context, peer identity.Key, owner identity.Key, si object.StorageIndex) (*Presence, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeHas, StorageIndex: si, Owner: owner})
	if err != nil {
		return nil, err
	}
	done(st)
	if resp.Presence != nil && resp.Presence.Owner != owner {
		return nil, nil
	}
	return resp.Presence, nil
}

// PutShare stores share n of an object, resuming from the segment the
// server asks for. block supplies the block of a segment.
func (c *Client) PutShare(ctx context.Context, peer identity.Key, sd *object.SignedDescriptor, n uint8, block func(segment int) ([]byte, error)) error {
	geom := sd.Descriptor.Geometry()
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypePut, StorageIndex: sd.Descriptor.StorageIndex, Number: n, Descriptor: sd})
	if err != nil {
		return err
	}
	defer done(st)
	if resp.Complete {
		return nil
	}
	for seg := resp.Resume; seg < geom.Segments(); seg++ {
		b, err := block(seg)
		if err != nil {
			st.CancelRead(1)
			return err
		}
		if len(b) != geom.BlockSize(seg) {
			st.CancelRead(1)
			return fmt.Errorf("shareproto: block %d has %d bytes, the geometry says %d", seg, len(b), geom.BlockSize(seg))
		}
		if err := send(st, b, c.Stall); err != nil {
			return err
		}
	}
	var done Response
	if err := await(st, &done, c.Stall); err != nil {
		return fmt.Errorf("shareproto: put: %w", err)
	}
	if done.Status != StatusOK {
		return &StatusError{Status: done.Status, Message: done.Message}
	}
	return nil
}

// PutWhole stores share n of an object of one segment in one exchange: the
// request and the share's one block leave together, without waiting for
// the server to say where to begin, and its answers are read after. That
// is a round trip saved for every share of a small object. It rests on
// what a server does with a put: it answers, reads the blocks from the
// segment it named, and answers again. Under one segment the segment it
// names is the first, or none when it holds every block already, so a
// block sent ahead is the one it reads next or one it never reads; a
// server that refuses, or holds the share, drops it with the stream. An
// object of more segments is sent with BeginPut, since a server that
// resumes one would take a block sent ahead for another.
func (c *Client) PutWhole(ctx context.Context, peer identity.Key, sd *object.SignedDescriptor, n uint8, block []byte) error {
	geom := sd.Descriptor.Geometry()
	if geom.Segments() != 1 {
		return errors.New("shareproto: only an object of one segment is sent whole")
	}
	if len(block) != geom.BlockSize(0) {
		return fmt.Errorf("shareproto: the block has %d bytes, the geometry says %d", len(block), geom.BlockSize(0))
	}
	st, _, err := c.open(ctx, peer)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		st.CancelRead(1)
		_ = st.Close()
		return err
	}
	if err := writeMsg(st, &Request{Type: TypePut, StorageIndex: sd.Descriptor.StorageIndex, Number: n, Descriptor: sd}); err != nil {
		return fail(err)
	}
	// A server that will not read the block stops the stream, and the
	// write fails: its answer, read next, says why, so the write's own
	// error counts only where the server went on to read. One that took
	// none of the block for a long while has no answer to wait for.
	//
	// The context bounds the way to the server, not the share: its bytes
	// go as fast as the link carries them, and the waits for the server
	// are bounded each by itself.
	werr := send(st, block, c.Stall)
	if errors.Is(werr, ErrSilent) {
		return fail(fmt.Errorf("shareproto: put: %w", werr))
	}
	var first Response
	if err := await(st, &first, c.Stall); err != nil {
		return fail(fmt.Errorf("shareproto: put: %w", err))
	}
	if first.Status != StatusOK {
		return fail(&StatusError{Status: first.Status, Message: first.Message})
	}
	if first.Complete {
		done(st)
		return nil
	}
	if werr != nil && first.Resume == 0 {
		return fail(fmt.Errorf("shareproto: put: %w", werr))
	}
	var last Response
	if err := await(st, &last, c.Stall); err != nil {
		return fail(fmt.Errorf("shareproto: put: %w", err))
	}
	if last.Status != StatusOK {
		return fail(&StatusError{Status: last.Status, Message: last.Message})
	}
	done(st)
	return nil
}

// PutStream is a share being sent block by block: what one encoding pass
// over the spool feeds, one stream per share, all at once.
type PutStream struct {
	st       wire.Stream
	geom     object.Geometry
	resume   int
	complete bool
	next     int
	err      error
	stall    time.Duration // see Client.Stall
}

// Resume is the segment the server wants first; blocks before it are
// skipped by Write.
func (p *PutStream) Resume() int { return p.resume }

// Complete reports that the server already held the share: nothing to send.
func (p *PutStream) Complete() bool { return p.complete }

// Write sends the block of a segment; segments arrive in order.
func (p *PutStream) Write(segment int, b []byte) error {
	if p.err != nil {
		return p.err
	}
	if p.complete || segment < p.resume {
		return nil
	}
	if segment != p.next {
		p.err = fmt.Errorf("shareproto: segment %d out of order, expected %d", segment, p.next)
		return p.err
	}
	if len(b) != p.geom.BlockSize(segment) {
		p.err = fmt.Errorf("shareproto: block %d has %d bytes, the geometry says %d", segment, len(b), p.geom.BlockSize(segment))
		return p.err
	}
	if err := send(p.st, b, p.stall); err != nil {
		p.err = err
		return err
	}
	p.next++
	return nil
}

// Finish waits for the server's verdict and closes the stream.
func (p *PutStream) Finish() error {
	defer done(p.st)
	if p.err != nil {
		p.st.CancelRead(1)
		return p.err
	}
	if p.complete {
		return nil
	}
	if p.next != p.geom.Segments() {
		p.st.CancelRead(1)
		return fmt.Errorf("shareproto: only %d of %d segments were written", p.next, p.geom.Segments())
	}
	var done Response
	if err := await(p.st, &done, p.stall); err != nil {
		return fmt.Errorf("shareproto: put: %w", err)
	}
	if done.Status != StatusOK {
		return &StatusError{Status: done.Status, Message: done.Message}
	}
	return nil
}

// Abandon drops the stream; the server keeps the partial for a resume.
func (p *PutStream) Abandon() {
	p.st.CancelRead(1)
	_ = p.st.Close()
}

// BeginPut opens a put for share n and learns where to start.
func (c *Client) BeginPut(ctx context.Context, peer identity.Key, sd *object.SignedDescriptor, n uint8) (*PutStream, error) {
	return c.beginPut(ctx, peer, sd, n, nil)
}

// BeginRepairPut is BeginPut by a repair worker: the hub's signed task
// travels with the request, and the server checks it before it accepts a
// share from a device that is not the owner's.
func (c *Client) BeginRepairPut(ctx context.Context, peer identity.Key, sd *object.SignedDescriptor, n uint8, task *wire.RepairTask) (*PutStream, error) {
	return c.beginPut(ctx, peer, sd, n, task)
}

func (c *Client) beginPut(ctx context.Context, peer identity.Key, sd *object.SignedDescriptor, n uint8, task *wire.RepairTask) (*PutStream, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypePut, StorageIndex: sd.Descriptor.StorageIndex, Number: n, Descriptor: sd, Task: task})
	if err != nil {
		return nil, err
	}
	p := &PutStream{st: st, geom: sd.Descriptor.Geometry(), resume: resp.Resume, complete: resp.Complete, next: resp.Resume, stall: c.Stall}
	return p, nil
}

// GetShare fetches the block hashes of a share of an owner's object and
// the blocks of segments [from, to); to of 0 means all. sink receives each
// block in order. Nothing here says the blocks are that owner's: the
// reader checks every block against hashes it took from a descriptor it
// verified.
func (c *Client) GetShare(ctx context.Context, peer identity.Key, owner identity.Key, si object.StorageIndex, n uint8, from, to int, geom object.Geometry, sink func(segment int, block []byte) error) ([]object.Hash, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeGet, StorageIndex: si, Owner: owner, Number: n, From: from, To: to})
	if err != nil {
		return nil, err
	}
	defer done(st)
	if to == 0 {
		to = resp.Segments
	}
	for seg := from; seg < to; seg++ {
		b := make([]byte, geom.BlockSize(seg))
		if _, err := io.ReadFull(st, b); err != nil {
			st.CancelRead(1)
			return nil, fmt.Errorf("shareproto: get segment %d: %w", seg, err)
		}
		if err := sink(seg, b); err != nil {
			st.CancelRead(1)
			return nil, err
		}
	}
	return resp.Hashes, nil
}

// ShareStream is the blocks of a share arriving over one request, in
// segment order: what a reader of several segments opens once, in place
// of a request and its round trip for every block.
type ShareStream struct {
	// Hashes is the share's block hash list as its holder gives it.
	Hashes []object.Hash
	// Idle, when set, is how long Next waits for the server without a
	// byte arriving before it gives the read up. It bounds a wait, not a
	// block: a slow link that still delivers is not cut.
	Idle time.Duration

	st       wire.Stream
	next, to int
}

// OpenShare asks for the blocks of segments [from, to) of a share of an
// owner's object in one request; to of 0 means all. The blocks are read
// with Next and the stream is released with Close, whether it was read to
// its end or not. As with GetShare, nothing here says the blocks are that
// owner's: the reader checks each against a hash list it verified.
func (c *Client) OpenShare(ctx context.Context, peer identity.Key, owner identity.Key, si object.StorageIndex, n uint8, from, to int) (*ShareStream, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeGet, StorageIndex: si, Owner: owner, Number: n, From: from, To: to})
	if err != nil {
		return nil, err
	}
	if to == 0 {
		to = resp.Segments
	}
	return &ShareStream{Hashes: resp.Hashes, st: st, next: from, to: to}, nil
}

// Next reads the next block, of size bytes, which the caller knows from
// the object's geometry. After the last block of the range it returns
// io.EOF.
func (s *ShareStream) Next(size int) ([]byte, error) {
	if s.next >= s.to {
		return nil, io.EOF
	}
	var idle *time.Timer
	if s.Idle > 0 {
		idle = time.AfterFunc(s.Idle, s.Cancel)
		defer idle.Stop()
	}
	b := make([]byte, size)
	for got := 0; got < size; {
		n, err := s.st.Read(b[got:])
		got += n
		if got < size && err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, fmt.Errorf("shareproto: get segment %d: %w", s.next, err)
		}
		if n > 0 && idle != nil {
			idle.Reset(s.Idle)
		}
	}
	s.next++
	return b, nil
}

// Cancel makes a Next that waits for the server return with an error. It
// may be called while Next runs, from another goroutine.
func (s *ShareStream) Cancel() { s.st.CancelRead(1) }

// Close releases the stream on both ends.
func (s *ShareStream) Close() {
	if s.next >= s.to {
		done(s.st)
		return
	}
	s.st.CancelRead(1)
	_ = s.st.Close()
}

// GetInfo fetches the signed descriptor and block hash list of a share of
// an owner's object without its blocks: what a reader needs before it
// asks for blocks. The caller verifies the descriptor, its owner included.
func (c *Client) GetInfo(ctx context.Context, peer identity.Key, owner identity.Key, si object.StorageIndex, n uint8) (*object.SignedDescriptor, []object.Hash, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeGet, StorageIndex: si, Owner: owner, Number: n, HashesOnly: true})
	if err != nil {
		return nil, nil, err
	}
	done(st)
	return resp.Descriptor, resp.Hashes, nil
}

// PutRoot publishes this device's root to a server.
func (c *Client) PutRoot(ctx context.Context, peer identity.Key, e *RootEnvelope) error {
	st, _, err := c.exchange(ctx, peer, &Request{Type: TypePutRoot, Root: e})
	if err != nil {
		return err
	}
	done(st)
	return nil
}

// Usage asks a server how many share bytes it holds for the asking member.
func (c *Client) Usage(ctx context.Context, peer identity.Key) (int64, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeUsage})
	if err != nil {
		return 0, err
	}
	done(st)
	return resp.Usage, nil
}

// Revoke hands a server a member's signed device revocation: the direct
// path of the RFC's "Losing a device", seconds instead of the next signed
// manifest. The server verifies the record itself; who carries it does
// not matter.
func (c *Client) Revoke(ctx context.Context, peer identity.Key, r *identity.SignedRevocation) error {
	st, _, err := c.exchange(ctx, peer, &Request{Type: TypeRevoke, Revocation: r})
	if err != nil {
		return err
	}
	done(st)
	return nil
}

// EndSeats hands a server a member's signed word that every seat it made
// before a moment is ended. The server verifies the record itself; a
// server from before does not know the request and says so.
func (c *Client) EndSeats(ctx context.Context, peer identity.Key, r *identity.SignedSeatsEnded) error {
	st, _, err := c.exchange(ctx, peer, &Request{Type: TypeSeatsEnded, SeatsEnded: r})
	if err != nil {
		return err
	}
	done(st)
	return nil
}

// GetRoots lists the member's device roots a server holds, page by page.
// A server of a version before the pages answers with every root at once
// and says nothing of more, so its answer is the one page. The roots are
// all of them or an error: an answer that stopped part of the way is not
// a server's answer, since a root it left out would count as one the
// server does not hold.
func (c *Client) GetRoots(ctx context.Context, peer identity.Key, member identity.Key) ([]*RootEnvelope, error) {
	var out []*RootEnvelope
	var after identity.Key
	for page := 0; ; page++ {
		st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeGetRoots, Member: member, Paged: true, AfterDevice: after})
		if err != nil {
			return nil, err
		}
		done(st)
		out = append(out, resp.Roots...)
		if !resp.More {
			return out, nil
		}
		// The next page begins after the last device of this one. A page
		// that does not move on would be asked for without end.
		next := after
		for _, e := range resp.Roots {
			if e != nil && next.Less(e.Device) {
				next = e.Device
			}
		}
		if next == after || page >= maxRootPages {
			return nil, errors.New("shareproto: the server's pages of roots do not move on")
		}
		after = next
	}
}

// Delete delivers a delete token to a server; the presence answers what
// the server holds, nil for nothing. A refusal for a recent touch or a
// stale token comes back as a *StatusError with StatusRecent or
// StatusStale.
func (c *Client) Delete(ctx context.Context, peer identity.Key, t *DeleteToken) (*Presence, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeDelete, StorageIndex: t.StorageIndex, Token: t})
	if err != nil {
		return nil, err
	}
	done(st)
	return resp.Presence, nil
}

// Undelete clears this member's tombstone on a server within the window.
func (c *Client) Undelete(ctx context.Context, peer identity.Key, si object.StorageIndex) error {
	st, _, err := c.exchange(ctx, peer, &Request{Type: TypeUndelete, StorageIndex: si})
	if err != nil {
		return err
	}
	done(st)
	return nil
}

// List fetches every object a server holds for this member, page by page.
func (c *Client) List(ctx context.Context, peer identity.Key) ([]ListedObject, error) {
	var out []ListedObject
	var after object.StorageIndex
	for {
		st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeList, After: after})
		if err != nil {
			return nil, err
		}
		done(st)
		out = append(out, resp.Objects...)
		if !resp.More || len(resp.Objects) == 0 {
			return out, nil
		}
		after = resp.Objects[len(resp.Objects)-1].StorageIndex
	}
}
