package shareproto

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/store"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// Policy is what the server asks the manifest.
type Policy interface {
	Network() string
	// MemberStatus reports whether a member key is listed and active or
	// leaving; an unlisted key is neither.
	MemberStatus(member identity.Key) (active, leaving bool)
	// OwnerCap is the bytes this server allows an owner: budget times this
	// server's share of the contribution times the headroom. Zero or less
	// refuses every write.
	OwnerCap(owner identity.Key) int64
	// IsHub reports whether a device key is one of the manifest's hubs,
	// whose signed repair tasks this server honours.
	IsHub(device identity.Key) bool
	// Device is this server's own device key, which a repair task names.
	Device() identity.Key
	// Converting is the encoding a transition retires, while its deadline
	// has not passed: shares under it are accounted at zero.
	Converting() (k, n int, ok bool)
}

// Encoder is a policy that knows the network's encoding; the agent's
// does, the tests' may not. With it a server holds what it stores to the
// network (put): an owner's device stores under an encoding the network
// stores under, a repair under one the network repairs, no object has
// segments larger than every writer makes them, and a repair leaves one
// server with no more share numbers of an object than placement gives
// it. The three are the manifest's own (Stores, Repairs, PerServer), so
// the hub that plans and the server that stores go by one rule.
type Encoder interface {
	Stores(k, n int) bool
	Repairs(k, n int) bool
	PerServer(k, n int) int
}

// Revoker is a policy that applies and keeps device revocations; the
// agent's does, the tests' may not.
type Revoker interface {
	Revoke(r *identity.SignedRevocation) error
}

// SeatEnder is a policy that applies and keeps a member's word that
// every seat it made before a moment is ended; the agent's does.
type SeatEnder interface {
	EndSeats(r *identity.SignedSeatsEnded) error
}

// Admitter is a policy that says whether a device that is connected is
// still admitted: the agent's asks the rule a connection is made by. A
// seat is asked it at every request (admitted).
type Admitter interface {
	Admit(peer identity.Peer) error
}

// Server serves the storage protocol over streams of the mesh.
type Server struct {
	st  *store.Store
	pol Policy
	log *slog.Logger
}

// NewServer wires a store and a policy.
func NewServer(st *store.Store, pol Policy, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{st: st, pol: pol, log: log.With("component", "shareproto")}
}

// Handle is the endpoint's OnStream: one request per stream.
//
// A stream is released only when both of its halves are done: the write
// half by Close, the read half by reading to EOF or cancelling it. Every
// request's bytes have been read when a handler returns, so the read half
// is cancelled with code 0 (nothing is lost). A stream left half-open
// counts against the peer's stream limit until the connection ends; the
// first long backup hit that limit after about a thousand requests and
// every further request waited for a stream that never came.
func (s *Server) Handle(peer identity.Peer, _ string, st wire.Stream) {
	defer st.Close()
	defer st.CancelRead(0)
	var req Request
	if err := readMsg(st, &req); err != nil {
		st.CancelRead(1)
		return
	}
	s.serve(peer, st, &req)
}

// serve answers a request already read from its stream.
func (s *Server) serve(peer identity.Peer, st wire.Stream, req *Request) {
	var err error
	if aerr := admitted(s.pol, peer); aerr != nil {
		if err = refuse(st, StatusRefused, seatEnded); err != nil {
			st.CancelRead(1)
		}
		s.log.Debug("refused to a seat that is no longer admitted", "type", req.Type, "peer", peer.Device.Short(), "err", aerr)
		return
	}
	if peer.Seat() && !seatMay(req.Type) {
		if err = refuse(st, StatusRefused, seatRefused); err != nil {
			st.CancelRead(1)
		}
		s.log.Debug("refused to a seat", "type", req.Type, "peer", peer.Device.Short())
		return
	}
	if peer.Keyless() && !keylessMay(req.Type) {
		if err = refuse(st, StatusRefused, keylessRefused); err != nil {
			st.CancelRead(1)
		}
		s.log.Debug("refused to a storage node that holds no key", "type", req.Type, "peer", peer.Device.Short())
		return
	}
	switch req.Type {
	case TypePut:
		err = s.put(peer, st, req)
	case TypeGet:
		err = s.get(peer, st, req)
	case TypeHas:
		err = s.has(peer, st, req)
	case TypePutRoot:
		err = s.putRoot(peer, st, req)
	case TypeGetRoots:
		err = s.getRoots(peer, st, req)
	case TypeDelete:
		err = s.delete(peer, st, req)
	case TypeUndelete:
		err = s.undelete(peer, st, req)
	case TypeList:
		err = s.list(peer, st, req)
	case TypeRevoke:
		err = s.revoke(st, req)
	case TypeSeatsEnded:
		err = s.seatsEnded(st, req)
	case TypeUsage:
		err = s.usage(peer, st)
	default:
		err = writeMsg(st, Response{Status: StatusBad, Message: "unknown request " + req.Type})
	}
	if err != nil {
		s.log.Debug("request ended", "type", req.Type, "peer", peer.Device.Short(), "err", err)
		st.CancelRead(1)
	}
}

// usage tells a member's device what this server holds for the member:
// the budget the device keeps against the allocation. Shares under an
// encoding a transition retires count for nothing, as for the cap.
func (s *Server) usage(peer identity.Peer, st wire.Stream) error {
	if active, leaving := s.pol.MemberStatus(peer.Member); !active && !leaving {
		return refuse(st, StatusRefused, "the member is not listed")
	}
	var used int64
	var err error
	if k, n, ok := s.pol.Converting(); ok {
		used, err = s.st.UsageExcluding(peer.Member, k, n)
	} else {
		used, err = s.st.Usage(peer.Member)
	}
	if err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	return writeMsg(st, Response{Status: StatusOK, Usage: used})
}

// revoke applies a member's signed device revocation: the record carries
// its own proof, so any admitted peer may deliver it; the member must be
// listed, so a stranger's key cannot fill the list.
func (s *Server) revoke(st wire.Stream, req *Request) error {
	r := req.Revocation
	if r == nil {
		return refuse(st, StatusBad, "revoke without a record")
	}
	if err := r.Verify(); err != nil {
		return refuse(st, StatusBad, err.Error())
	}
	if r.Revocation.Network != s.pol.Network() {
		return refuse(st, StatusBad, "a revocation for another network")
	}
	if active, leaving := s.pol.MemberStatus(r.Revocation.Member); !active && !leaving {
		return refuse(st, StatusRefused, "the member is not listed")
	}
	rv, ok := s.pol.(Revoker)
	if !ok {
		return refuse(st, StatusUnavailable, "this server keeps no revocations")
	}
	if err := rv.Revoke(r); err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	s.log.Info("device revoked", "member", r.Revocation.Member.Short(), "device", r.Revocation.Device.Short(), "serial", r.Revocation.Serial)
	return writeMsg(st, Response{Status: StatusOK})
}

// seatsEnded applies a member's signed word that every seat it made
// before a moment is ended. As with a revocation the record carries its
// own proof, so any admitted peer that may ask at all may deliver it, and
// the member must be listed.
func (s *Server) seatsEnded(st wire.Stream, req *Request) error {
	r := req.SeatsEnded
	if r == nil {
		return refuse(st, StatusBad, "seats-ended without a record")
	}
	if err := r.Verify(); err != nil {
		return refuse(st, StatusBad, err.Error())
	}
	if r.SeatsEnded.Network != s.pol.Network() {
		return refuse(st, StatusBad, "a record for another network")
	}
	if active, leaving := s.pol.MemberStatus(r.SeatsEnded.Member); !active && !leaving {
		return refuse(st, StatusRefused, "the member is not listed")
	}
	e, ok := s.pol.(SeatEnder)
	if !ok {
		return refuse(st, StatusUnavailable, "this server keeps no such record")
	}
	if err := e.EndSeats(r); err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	s.log.Info("seats ended", "member", r.SeatsEnded.Member.Short(), "made_before", r.SeatsEnded.Before.UTC().Format(time.RFC3339))
	return writeMsg(st, Response{Status: StatusOK})
}

func refuse(st io.Writer, status, msg string) error {
	return writeMsg(st, Response{Status: status, Message: msg})
}

func statusOf(err error) (string, string) {
	switch {
	case errors.Is(err, store.ErrUnavailable):
		return StatusUnavailable, err.Error()
	case errors.Is(err, store.ErrNoSpace):
		return StatusNoSpace, err.Error()
	case errors.Is(err, store.ErrTombstoned):
		return StatusTombstoned, err.Error()
	case errors.Is(err, store.ErrDescriptor):
		return StatusDescriptor, err.Error()
	case errors.Is(err, store.ErrNotFound):
		return StatusNotFound, err.Error()
	case errors.Is(err, store.ErrPartial):
		return StatusPartial, err.Error()
	case errors.Is(err, store.ErrLowerVersion):
		return StatusLowerVersion, err.Error()
	case errors.Is(err, store.ErrRecent):
		return StatusRecent, err.Error()
	case errors.Is(err, store.ErrStale):
		return StatusStale, err.Error()
	case errors.Is(err, store.ErrPerServer):
		return StatusRefused, err.Error()
	case errors.Is(err, store.ErrRoot), errors.Is(err, object.ErrCorrupt):
		return StatusBad, err.Error()
	}
	return StatusFailed, err.Error()
}

func presenceOf(p *store.Presence) *Presence {
	if p == nil {
		return nil
	}
	return &Presence{DescriptorHash: p.DescriptorHash, Owner: p.Owner, Complete: p.Complete, Partial: p.Partial, Tombstoned: p.Tombstoned, Purged: p.Purged}
}

// delete applies a delete token: the first phase of deletion, from any
// device of the member whose token it is, so a late token queued on one
// device may be delivered by another.
func (s *Server) delete(peer identity.Peer, st wire.Stream, req *Request) error {
	t := req.Token
	if t == nil {
		return refuse(st, StatusBad, "delete without a token")
	}
	if err := t.Verify(s.pol.Network()); err != nil {
		return refuse(st, StatusBad, err.Error())
	}
	if t.Member != peer.Member {
		return refuse(st, StatusRefused, "a delete token is accepted from the member's own devices only")
	}
	if t.StorageIndex != req.StorageIndex {
		return refuse(st, StatusBad, "the storage index does not match the token")
	}
	if err := s.st.Available(); err != nil {
		return refuse(st, StatusUnavailable, err.Error())
	}
	p, err := s.st.ApplyDelete(t.StorageIndex, t.Member, t.DescriptorHash, t.IssuedAt)
	if err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	return writeMsg(st, Response{Status: StatusOK, Presence: presenceOf(p)})
}

// undelete clears a tombstone the member's own token placed, within the
// window.
func (s *Server) undelete(peer identity.Peer, st wire.Stream, req *Request) error {
	if err := s.st.Available(); err != nil {
		return refuse(st, StatusUnavailable, err.Error())
	}
	if err := s.st.Undelete(req.StorageIndex, peer.Member); err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	return writeMsg(st, Response{Status: StatusOK})
}

// list pages through the objects held for the asking member: the grid's
// side of the owner's cleanup, never a local cache.
func (s *Server) list(peer identity.Peer, st wire.Stream, req *Request) error {
	if err := s.st.Available(); err != nil {
		return refuse(st, StatusUnavailable, err.Error())
	}
	page, more, err := s.st.ListOwner(peer.Member, req.After, ListPage)
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	resp := Response{Status: StatusOK, More: more, Objects: make([]ListedObject, 0, len(page))}
	for _, l := range page {
		resp.Objects = append(resp.Objects, ListedObject{StorageIndex: l.StorageIndex, DescriptorHash: l.DescriptorHash, LastTouched: l.LastTouched, Tombstoned: l.Tombstoned})
	}
	return writeMsg(st, resp)
}

// put receives one share: the checks of "Who may store what", in order.
func (s *Server) put(peer identity.Peer, st wire.Stream, req *Request) error {
	sd := req.Descriptor
	if sd == nil {
		return refuse(st, StatusBad, "put without a descriptor")
	}
	if err := sd.Verify(s.pol.Network()); err != nil {
		return refuse(st, StatusBad, err.Error())
	}
	owner := sd.Descriptor.Owner
	if sd.Descriptor.StorageIndex != req.StorageIndex {
		return refuse(st, StatusBad, "the storage index does not match the descriptor")
	}
	// A seat stores what it wrote itself: an object of its member, under
	// a descriptor it signed, which is one of version 2 (Verify). It is
	// no repair worker, and it tops up no object of another device.
	if peer.Seat() {
		if owner != peer.Member {
			return refuse(st, StatusRefused, "a seat stores only objects of its own member")
		}
		if sd.Certificate.Certificate.Device != peer.Device {
			return refuse(st, StatusRefused, "a seat stores only an object that it signed itself")
		}
	}
	// A device that is not the owner's stores a share only as a repair
	// worker carrying a task signed by a hub of this network that names
	// it, this object under this descriptor, and this server for this
	// share number. A storage node that holds no key stores no other way,
	// an object of its own member included (owns).
	repair := !owns(peer, owner)
	if repair {
		t := req.Task
		if t == nil {
			if peer.Keyless() {
				return refuse(st, StatusRefused, keylessStores)
			}
			return refuse(st, StatusRefused, "only a device of the owner may store this object without a repair task")
		}
		if err := t.Verify(s.pol.Network(), time.Now()); err != nil {
			return refuse(st, StatusRefused, err.Error())
		}
		if !s.pol.IsHub(t.Hub) {
			return refuse(st, StatusRefused, "the repair task is not signed by a hub of this network")
		}
		if t.Worker != peer.Device {
			return refuse(st, StatusRefused, "the repair task names another worker")
		}
		dhash, err := sd.Descriptor.Hash()
		if err != nil {
			return refuse(st, StatusFailed, err.Error())
		}
		if object.StorageIndex(t.StorageIndex) != req.StorageIndex || object.Hash(t.DescriptorHash) != dhash || t.Owner != owner {
			return refuse(st, StatusRefused, "the repair task is for another object")
		}
		if !t.Places(s.pol.Device(), req.Number) {
			return refuse(st, StatusRefused, fmt.Sprintf("the repair task does not place share %d on this server", req.Number))
		}
	}
	// Writes need an active owner; repair on a leaving member's behalf
	// continues, so their data is still there if they return.
	if active, leaving := s.pol.MemberStatus(owner); !active && !(repair && leaving) {
		return refuse(st, StatusRefused, "the owner is not an active member")
	}
	// What an object costs is its k, its n and its segment size, and
	// they are the network's, not whatever its descriptor says: an
	// owner's device stores under an encoding the network stores under,
	// and repair, which is outside the owner's cap, is for an object
	// that asks no more of the network than its own encoding does, and
	// gives this server no more share numbers of it than placement
	// would. What is held already is read and answered as before.
	most := 0
	if enc, ok := s.pol.(Encoder); ok {
		k, n := int(sd.Descriptor.K), int(sd.Descriptor.N)
		switch {
		case sd.Descriptor.SegmentSize > object.DefaultSegmentSize:
			return refuse(st, StatusRefused, fmt.Sprintf("the object has segments of %d bytes, and this network stores none above %d", sd.Descriptor.SegmentSize, object.DefaultSegmentSize))
		case repair && !enc.Repairs(k, n):
			return refuse(st, StatusRefused, fmt.Sprintf("the object is encoded %d-of-%d, which this network does not repair", k, n))
		case !repair && !enc.Stores(k, n):
			return refuse(st, StatusRefused, fmt.Sprintf("the object is encoded %d-of-%d, and this network does not store under that: a device stores under the encoding of the manifest in force", k, n))
		}
		most = enc.PerServer(k, n)
	}
	geom := sd.Descriptor.Geometry()
	var p *store.Put
	var err error
	if repair {
		// Repair writes may exceed the owner's cap, using the reserve, but
		// never the free-space floor, which the store applies.
		p, err = s.st.BeginRepair(sd, req.Number, most)
	} else {
		var usage int64
		var uerr error
		// During a transition the shares under the retiring encoding count
		// for nothing, so that a member near budget can store under the new
		// one before the old is gone. That holds for a share under the new
		// encoding only: a share that itself comes under the retiring one
		// is measured against everything the owner holds, or signing
		// descriptors with the old k and n would be storage without a
		// limit until the deadline.
		if k, n, ok := s.pol.Converting(); ok && !(int(sd.Descriptor.K) == k && int(sd.Descriptor.N) == n) {
			usage, uerr = s.st.UsageExcluding(owner, k, n)
		} else {
			usage, uerr = s.st.Usage(owner)
		}
		if uerr != nil {
			return refuse(st, StatusFailed, uerr.Error())
		}
		if capBytes := s.pol.OwnerCap(owner); usage+object.ShareSize(geom, 0) > capBytes {
			return refuse(st, StatusQuota, fmt.Sprintf("the owner holds %d bytes here of %d allowed", usage, capBytes))
		}
		p, err = s.st.BeginPut(sd, req.Number)
	}
	if errors.Is(err, store.ErrAlreadyComplete) {
		return writeMsg(st, Response{Status: StatusOK, Complete: true, Resume: geom.Segments()})
	}
	if err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	if err := writeMsg(st, Response{Status: StatusOK, Resume: p.Resume()}); err != nil {
		p.Abort()
		return err
	}
	for seg := p.Resume(); seg < p.Segments(); seg++ {
		b := make([]byte, geom.BlockSize(seg))
		if _, err := io.ReadFull(st, b); err != nil {
			p.Abort() // kept for a resume
			return err
		}
		if err := p.WriteBlock(seg, b); err != nil {
			p.Abort()
			code, msg := statusOf(err)
			return refuse(st, code, msg)
		}
	}
	if err := p.Complete(); err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	s.log.Info("share stored", "si", req.StorageIndex.String()[:8], "n", req.Number, "owner", owner.Short(), "from", peer.Device.Short(), "repair", repair)
	return writeMsg(st, Response{Status: StatusOK, Complete: true, Resume: geom.Segments()})
}

// subject is the owner whose object a has or a get is about. A request
// that names one is about that owner's object. One that does not comes
// from a version before objects were keyed by owner, and is answered for
// the asking member's own object when there is one, otherwise for the
// only object under the storage index; with two owners under it and
// neither the asker, there is no telling which is meant.
func (s *Server) subject(peer identity.Peer, req *Request) (owner identity.Key, held, ambiguous bool, err error) {
	if !req.Owner.IsZero() {
		return req.Owner, true, false, nil
	}
	owners, err := s.st.Owners(req.StorageIndex)
	if err != nil {
		return owner, false, false, err
	}
	for _, o := range owners {
		if owns(peer, o) {
			return o, true, false, nil
		}
	}
	switch len(owners) {
	case 0:
		return owner, false, false, nil
	case 1:
		return owners[0], true, false, nil
	}
	return owner, false, true, nil
}

const whoseObject = "two members hold an object under this storage index and the request does not say whose"

// get serves a complete share's hashes and a range of its blocks.
func (s *Server) get(peer identity.Peer, st wire.Stream, req *Request) error {
	if err := seatOwn(peer, req); err != nil {
		return refuse(st, StatusRefused, err.Error())
	}
	if err := s.st.Available(); err != nil {
		return refuse(st, StatusUnavailable, err.Error())
	}
	owner, held, ambiguous, err := s.subject(peer, req)
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	if ambiguous {
		return refuse(st, StatusNotFound, whoseObject)
	}
	if !held {
		code, msg := statusOf(store.ErrNotFound)
		return refuse(st, code, msg)
	}
	pres, err := s.st.Has(owner, req.StorageIndex)
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	if pres != nil && pres.Tombstoned && !owns(peer, owner) {
		return refuse(st, StatusTombstoned, "deleted by its owner")
	}
	sh, err := s.st.OpenShare(owner, req.StorageIndex, req.Number)
	if err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	defer sh.Close()
	segments := len(sh.Hashes)
	from, to := req.From, req.To
	if to == 0 {
		to = segments
	}
	if from < 0 || to > segments || from > to {
		return refuse(st, StatusBad, fmt.Sprintf("segments %d to %d of %d", from, to, segments))
	}
	resp := Response{Status: StatusOK, Hashes: sh.Hashes, Segments: segments}
	if req.HashesOnly {
		resp.Descriptor = sh.Header.Descriptor
		return writeMsg(st, resp)
	}
	if err := writeMsg(st, resp); err != nil {
		return err
	}
	for seg := from; seg < to; seg++ {
		b, err := sh.Block(seg)
		if err != nil {
			return err
		}
		if _, err := st.Write(b); err != nil {
			return err
		}
	}
	return nil
}

// has answers what the server holds of one owner's object; a hit by the
// owner's device touches the object's clock.
func (s *Server) has(peer identity.Peer, st wire.Stream, req *Request) error {
	if err := seatOwn(peer, req); err != nil {
		return refuse(st, StatusRefused, err.Error())
	}
	if err := s.st.Available(); err != nil {
		return refuse(st, StatusUnavailable, err.Error())
	}
	owner, held, ambiguous, err := s.subject(peer, req)
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	if ambiguous {
		return refuse(st, StatusNotFound, whoseObject)
	}
	if !held {
		return writeMsg(st, Response{Status: StatusOK})
	}
	// What another device is told leaves out a share this server is
	// about to give up as surplus (store.Going): a server that gives up
	// the same number is not told that it is here.
	pres, err := s.st.Answer(owner, req.StorageIndex)
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	if pres == nil {
		return writeMsg(st, Response{Status: StatusOK})
	}
	if owns(peer, owner) {
		_ = s.st.Touch(owner, req.StorageIndex)
	}
	return writeMsg(st, Response{Status: StatusOK, Presence: presenceOf(pres)})
}

// putRoot stores a device's root, from that device only.
func (s *Server) putRoot(peer identity.Peer, st wire.Stream, req *Request) error {
	e := req.Root
	if e == nil {
		return refuse(st, StatusBad, "put-root without a root")
	}
	if err := e.Verify(s.pol.Network()); err != nil {
		return refuse(st, StatusBad, err.Error())
	}
	if e.Device != peer.Device || e.Member != peer.Member {
		return refuse(st, StatusRefused, "a root is accepted from its own device only")
	}
	if active, _ := s.pol.MemberStatus(e.Member); !active {
		return refuse(st, StatusRefused, "the member is not active")
	}
	enc, err := e.Encode()
	if err != nil {
		return refuse(st, StatusFailed, err.Error())
	}
	if err := s.st.PutRoot(store.RootRecord{Member: e.Member, Device: e.Device, Version: e.Version, Envelope: enc}); err != nil {
		code, msg := statusOf(err)
		return refuse(st, code, msg)
	}
	return writeMsg(st, Response{Status: StatusOK})
}

// getRoots lists a member's roots to that member's devices.
func (s *Server) getRoots(peer identity.Peer, st wire.Stream, req *Request) error {
	if req.Member != peer.Member {
		return refuse(st, StatusRefused, "roots are listed to the member's own devices")
	}
	if !req.Paged {
		// An asker of a version before the pages: every root in one
		// message, which fails as it always did when they do not fit.
		recs, err := s.st.Roots(req.Member)
		if err != nil {
			return refuse(st, StatusFailed, err.Error())
		}
		resp := Response{Status: StatusOK}
		for _, r := range recs {
			e, err := DecodeRoot(r.Envelope)
			if err != nil {
				continue
			}
			resp.Roots = append(resp.Roots, e)
		}
		return writeMsg(st, resp)
	}
	// A page: the devices after the one the asker names, in the order of
	// their keys. One that holds no root the asker could read is not
	// answered while more follow: the asker goes on from the last device
	// of a page, and a page without one would leave it where it was.
	resp := Response{Status: StatusOK}
	after := req.AfterDevice
	for {
		recs, more, err := s.st.RootsPage(req.Member, after, RootsPageBytes)
		if err != nil {
			return refuse(st, StatusFailed, err.Error())
		}
		for _, r := range recs {
			e, err := DecodeRoot(r.Envelope)
			if err != nil {
				continue
			}
			resp.Roots = append(resp.Roots, e)
		}
		resp.More = more
		if len(resp.Roots) > 0 || !more {
			return writeMsg(st, resp)
		}
		after = recs[len(recs)-1].Device
	}
}

// RefuseAll is the stream handler of a device that stores nothing: every
// request gets a refusal, so a caller learns why instead of hanging.
func RefuseAll(_ identity.Peer, _ string, st wire.Stream) {
	defer st.Close()
	var req Request
	if err := readMsg(st, &req); err != nil {
		st.CancelRead(1)
		return
	}
	_ = writeMsg(st, Response{Status: StatusRefused, Message: "this device is not a storage node"})
}
