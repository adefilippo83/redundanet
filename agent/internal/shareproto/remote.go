package shareproto

import (
	"context"
	"log/slog"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Remote is what a device answers when another device of the same member
// looks at it: its status, the few actions a member may start from afar,
// and what is asked about a bucket it keeps for them (RFC 0004). The
// protocol has a message for nothing else, so what cannot be asked cannot
// be done: no restore, no setting, no pairing, no phrase.
type Remote struct {
	// Member is this device's member. Only a device certified for the
	// same member is answered; the mesh has verified the certificate.
	Member identity.Key
	// View is the device's status, encoded as the agents agreed.
	View func() ([]byte, error)
	// Act starts the named action. An unknown name is an error.
	Act func(action string) error
	// Bucket answers a question about a bucket this device keeps for its
	// member's other devices: the S3 interface decides who of them is
	// answered and what may be asked. The answer carries an S3 error
	// when there is one; an error here is for a question that could not
	// be answered at all. ctx ends when the asking device stopped
	// waiting, and after BucketTime. Nil refuses every question.
	Bucket func(ctx context.Context, peer identity.Peer, ask []byte) ([]byte, error)
	// Admit says whether a seat that is connected is still admitted:
	// the rule a connection is made by, asked again at every question
	// (admitted). Nil leaves the seat's own end against this device's
	// clock.
	Admit func(peer identity.Peer) error
}

// BucketTime bounds the answering of one question about a bucket. A
// change waits for a root that a majority of the storage servers
// confirm, and a device that asked and went away must not hold the
// keeping device longer than this.
const BucketTime = 2 * time.Minute

// bucketTime is BucketTime, for a test to shorten.
var bucketTime = BucketTime

// bucketGrace is how much longer than BucketTime the asking device waits
// for an answer, so that the answering device's own word that its time
// ran out arrives first. A device that took a question and then says
// nothing at all, for longer than that, is not waited for.
var bucketGrace = 15 * time.Second

// maxView bounds a view's body under the limit of one message.
const maxView = maxMessage - 4096

// Serve is the stream handler of a device: the storage protocol when it
// has a store, a refusal of it when it has none, and the member's remote
// view either way when remote is not nil.
func Serve(storage *Server, remote *Remote, log *slog.Logger) func(identity.Peer, string, wire.Stream) {
	if log == nil {
		log = slog.Default()
	}
	log = log.With("component", "shareproto")
	return func(peer identity.Peer, _ string, st wire.Stream) {
		defer st.Close()
		defer st.CancelRead(0)
		var req Request
		if err := readMsg(st, &req); err != nil {
			st.CancelRead(1)
			return
		}
		switch {
		case req.Type == TypeView || req.Type == TypeAct || req.Type == TypeBucket:
			if err := remote.serve(peer, st, &req, log); err != nil {
				st.CancelRead(1)
			}
		case storage != nil:
			storage.serve(peer, st, &req)
		default:
			_ = writeMsg(st, Response{Status: StatusRefused, Message: "this device is not a storage node"})
		}
	}
}

func (r *Remote) serve(peer identity.Peer, st wire.Stream, req *Request, log *slog.Logger) error {
	if r == nil {
		return writeMsg(st, Response{Status: StatusRefused, Message: "this device does not answer its member's other devices"})
	}
	if r.Member.IsZero() || peer.Member != r.Member {
		log.Info("remote view refused: the device is another member's", "peer", peer.Device.Short())
		return writeMsg(st, Response{Status: StatusRefused, Message: "this device answers only its own member's devices"})
	}
	// A storage node that holds no key is answered nothing by a device of
	// its member (RFC 0006): no status, nothing started and no question
	// about a bucket, shared with every device of the member or not.
	if peer.Keyless() {
		log.Info("refused to a storage node that holds no key", "type", req.Type, "peer", peer.Device.Short())
		return writeMsg(st, Response{Status: StatusRefused, Message: keylessRefused})
	}
	// A seat that ended, or that is ended, is answered nothing more on
	// the connection it made while it was good (RFC 0007).
	var pol any
	if r.Admit != nil {
		pol = remoteAdmits(r.Admit)
	}
	if err := admitted(pol, peer); err != nil {
		log.Info("refused to a seat that is no longer admitted", "type", req.Type, "peer", peer.Device.Short(), "err", err)
		return writeMsg(st, Response{Status: StatusRefused, Message: seatEnded})
	}
	// A seat is given no status and starts nothing: of a device of its
	// member it asks about a bucket, and nothing else (seatMay).
	if peer.Seat() && !seatMay(req.Type) {
		log.Info("refused to a seat", "type", req.Type, "peer", peer.Device.Short())
		return writeMsg(st, Response{Status: StatusRefused, Message: seatRefused})
	}
	if req.Type == TypeBucket {
		return r.bucket(peer, st, req)
	}
	if req.Type == TypeView {
		body, err := r.View()
		if err != nil {
			return writeMsg(st, Response{Status: StatusFailed, Message: err.Error()})
		}
		if len(body) > maxView {
			return writeMsg(st, Response{Status: StatusFailed, Message: "the status is too large to send"})
		}
		return writeMsg(st, Response{Status: StatusOK, Body: body})
	}
	if err := r.Act(req.Action); err != nil {
		return writeMsg(st, Response{Status: StatusBad, Message: err.Error()})
	}
	log.Info("started from another device of the member", "action", req.Action, "peer", peer.Device.Short())
	return writeMsg(st, Response{Status: StatusOK})
}

// bucket answers a question about a bucket. The question has a time of
// its own, and ends before it when the asking device closes its side of
// the stream, which it does when its program's request ended.
func (r *Remote) bucket(peer identity.Peer, st wire.Stream, req *Request) error {
	if r.Bucket == nil {
		return writeMsg(st, Response{Status: StatusRefused, Message: "this device keeps no bucket for its member's other devices"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), bucketTime)
	defer cancel()
	go func() {
		// Nothing follows a question on its stream: a read ends when the
		// asking device is done with it, or gave up.
		var one [1]byte
		_, _ = st.Read(one[:])
		cancel()
	}()
	body, err := r.Bucket(ctx, peer, req.Ask)
	if err != nil {
		return writeMsg(st, Response{Status: StatusFailed, Message: err.Error()})
	}
	if len(body) > maxView {
		return writeMsg(st, Response{Status: StatusFailed, Message: "the answer is too large to send"})
	}
	return writeMsg(st, Response{Status: StatusOK, Body: body})
}

// Bucket asks the device of the member that keeps a bucket a question
// about it, and gives its answer as that device encoded it. The wait has
// an end of its own, whatever the caller's: a question is bounded on both
// sides.
func (c *Client) Bucket(ctx context.Context, peer identity.Key, ask []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, bucketTime+bucketGrace)
	defer cancel()
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeBucket, Ask: ask})
	if err != nil {
		return nil, err
	}
	done(st)
	return resp.Body, nil
}

// View asks another device of the member for its status.
func (c *Client) View(ctx context.Context, peer identity.Key) ([]byte, error) {
	st, resp, err := c.exchange(ctx, peer, &Request{Type: TypeView})
	if err != nil {
		return nil, err
	}
	done(st)
	return resp.Body, nil
}

// Act asks another device of the member to start the named action.
func (c *Client) Act(ctx context.Context, peer identity.Key, action string) error {
	st, _, err := c.exchange(ctx, peer, &Request{Type: TypeAct, Action: action})
	if err != nil {
		return err
	}
	done(st)
	return nil
}

// remoteAdmits makes a Remote's Admit the policy that admitted asks, and
// nothing of it when there is none.
type remoteAdmits func(peer identity.Peer) error

func (f remoteAdmits) Admit(peer identity.Peer) error { return f(peer) }
