// Package engine is the client side of the native grid: the Engine
// interface of RFC 0001 that backup, restore and the tools are written
// against, its native implementation over the storage protocol, and a
// fake for tests. The native engine spools, deduplicates, encodes, places
// shares on the manifest's storage servers, reads with verification, and
// keeps the device's root record under quorum.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/localdb"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/shareproto"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// Errors a caller tells apart.
var (
	ErrNotEnoughServers = errors.New("engine: fewer than k servers accepted shares; the object is not readable")
	ErrNoServers        = errors.New("engine: the manifest lists no storage servers")
	ErrQuorum           = errors.New("engine: the root did not reach a majority of the storage servers")
	ErrNotReadable      = errors.New("engine: fewer than k shares are reachable")
	// ErrUnreachable comes with the error of a read that failed while a
	// server that was asked did not answer: the object may well be there,
	// and the same read may pass a moment later. A read is tried once
	// more before it ends so.
	ErrUnreachable = errors.New("a server that was asked did not answer")
	// ErrOutOfReach comes with the error of a read that failed while a
	// server was not asked, having been out of reach for a while: the
	// object may well be there, on that server, and the same read may
	// pass when the server, or this device's own network, is back.
	ErrOutOfReach      = errors.New("a server has been out of reach")
	ErrNotImplemented  = errors.New("engine: not in this phase")
	ErrSize            = errors.New("engine: the reader did not deliver the announced size")
	ErrRecentlyTouched = errors.New("engine: a server refused the delete token: the object was touched within the immunity")
	ErrIncomplete      = errors.New("engine: not every server answered")
)

// ErrSeatsObject is the owner's repair saying that it does not rebuild an
// object a seat wrote (RFC 0005): its key is the seat's own.
var ErrSeatsObject = errors.New("engine: the object was written by a seat, with a key of its own: the network's repair restores its shares, and this device does not")

// ErrSeat is a seat's engine saying that a seat keeps nothing (RFC
// 0005): it stores an object and reads one, and has no root, no listing
// of the member's objects, no delete and no repair. The storage servers
// refuse a seat each of these; the engine does not ask.
var ErrSeat = errors.New("engine: this device runs on a seat, which stores and reads objects and keeps nothing: no root, no list, no delete, no repair")

// Range is a byte range of an object.
type Range struct{ Offset, Length int64 }

// Root is a device's root record as the device sees it; servers hold it
// encrypted under the member's root key.
type Root struct {
	WrittenAt time.Time `cbor:"written_at"`
	IndexCap  string    `cbor:"index_cap"`      // read capability of the device's index object, "" before the first backup
	Note      string    `cbor:"note,omitempty"` // free text for tools and tests
}

// RootView is one device's highest root as the servers returned it; Root
// is set when the member's secret could open it.
type RootView struct {
	Device   identity.Key
	Version  uint64
	Root     *Root
	Envelope *shareproto.RootEnvelope
}

// Roots is what GetRoots learned and from how many servers.
type Roots struct {
	Views    []RootView
	Answered int
	Servers  int
	// Own is the highest version of this device's own root among the
	// answers, and Confirmed the version this device last published to a
	// majority, from its local database: 0 when it has no record (a new
	// device, a replaced database) or when the roots are another
	// member's. See Trusted.
	Own       uint64
	Confirmed uint64
}

// ErrRootsUnsure is why a reading of the roots is not built on.
var ErrRootsUnsure = errors.New("engine: the storage servers did not give a sure view of the member's roots")

// Trusted says whether the views are sure to hold every root that was
// confirmed, and why not. A root is confirmed on a majority W of the S
// servers, so S-W+1 answers include a holder of each; and whatever the
// servers say, this device's own root is not older than the one it
// confirmed itself. What is built on an older root (a backup's snapshot
// list, a cleanup's set of referenced objects) drops what came after it.
func (r *Roots) Trusted() error {
	if w := r.Servers/2 + 1; r.Servers == 0 || r.Answered < r.Servers-w+1 {
		return fmt.Errorf("%w: %d of %d answered. See redundanet status for which are unreachable; the next run tries again", ErrRootsUnsure, r.Answered, r.Servers)
	}
	if r.Own < r.Confirmed {
		return fmt.Errorf("%w: they returned version %d of this device's root, and it confirmed version %d. The servers that hold the newer one may be unreachable right now: see redundanet status, and the next run tries again", ErrRootsUnsure, r.Own, r.Confirmed)
	}
	return nil
}

// Health is where an object's shares are.
type Health struct {
	Cap      object.VerifyCap
	K, N     int
	Holders  map[identity.Key][]uint8 // complete share numbers per server
	Shares   []uint8                  // distinct complete share numbers
	Servers  int                      // distinct servers holding at least one
	Members  int                      // distinct members among them
	Readable bool                     // at least k distinct shares
	Placed   bool                     // all n distinct shares
	Asked    int
	Answered int
	// Tombstoned says a holder has the object under a delete token; its
	// shares are in Ghosts, which the owner may still read within the
	// window, and count toward nothing else.
	Tombstoned bool
	Ghosts     map[identity.Key][]uint8
}

// Engine is what everything above the engine is written against.
type Engine interface {
	Put(ctx context.Context, r io.Reader, size int64) (object.ReadCap, error)
	Get(ctx context.Context, rc object.ReadCap, w io.Writer, rng *Range) error
	Has(ctx context.Context, plaintextHash object.Hash, size int64) (object.ReadCap, bool, error)
	Check(ctx context.Context, rc object.ReadCap) (*Health, error)
	Repair(ctx context.Context, rc object.ReadCap) (*Health, error)
	Delete(ctx context.Context, rc object.ReadCap) error
	PutRoot(ctx context.Context, root Root) (uint64, error)
	GetRoots(ctx context.Context, member identity.Key) (*Roots, error)
	Census(ctx context.Context, since uint64) (*store.CensusDelta, error)
	// Usage is what the storage servers hold for the member, in share
	// bytes, summed over the servers that answered.
	Usage(ctx context.Context) (Usage, error)
}

// Undeleter takes an object's tombstones away on the servers given.
type Undeleter interface {
	UndeleteByIndex(ctx context.Context, si object.StorageIndex, holders []identity.Key) (*UndeleteResult, error)
}

var (
	_ Undeleter = (*Native)(nil)
	_ Undeleter = (*Fake)(nil)
)

// Usage is the member's share bytes across the storage servers.
type Usage struct {
	Bytes    int64 // share bytes on the servers that answered
	Servers  int   // storage servers in the manifest
	Answered int   // that answered; the sum is a lower bound when fewer
}

// Config wires the native engine.
type Config struct {
	Network string
	Member  identity.Key
	Secret  identity.MemberSecret
	Device  *identity.DeviceKey
	Cert    *identity.SignedCertificate
	// CertNow, when set, is the device's certificate at this moment: a
	// seat that ends (RFC 0007) is signed again by its issuer while the
	// agent runs, for the same key, and what the device signs from then
	// on carries the certificate it has. Cert is the one it started
	// with, and what the engine is held to when it is made.
	CertNow  func() *identity.SignedCertificate
	Manifest func() *manifest.Manifest
	Client   *shareproto.Client
	DB       *localdb.DB
	SpoolDir string
	Store    *store.Store  // this node's own store, for Census; optional
	Timeout  time.Duration // per server operation; default 30 s
	// NoPath says a server has been out of reach for some time, as the
	// transport knows it. Such a server is not asked what it holds and is
	// not offered a share: each would wait for it and get nothing. It is
	// asked again as soon as it has a connection. Optional.
	NoPath func(identity.Key) bool
	// Connected says the transport has a connection to a server now.
	// Only a connected server is held to be silent (see silent).
	// Optional: without it every server counts as connected.
	Connected func(identity.Key) bool
	Log       *slog.Logger
	Now       func() time.Time
}

// Native is the engine over the storage protocol.
type Native struct {
	cfg Config
	// conv is the secret an object's key is made from: the member's
	// convergence secret, or on a seat a secret of the seat's own.
	conv [32]byte
	// seat says the device's certificate is a seat's: it holds no secret
	// of the member, so it has no root key, and its objects have a
	// descriptor of version 2.
	seat    bool
	rootKey [32]byte
	log     *slog.Logger

	mu       sync.Mutex
	refusals map[identity.Key]refusal       // see refused
	answers  map[object.StorageIndex]answer // see answer
	silences map[identity.Key]time.Time     // see silent
}

const labelRootKey = "redundanet/3/root/key"

// New wires a native engine.
func New(cfg Config) (*Native, error) {
	switch {
	case cfg.Manifest == nil || cfg.Client == nil || cfg.DB == nil || cfg.Device == nil || cfg.Cert == nil:
		return nil, errors.New("engine: manifest, client, db, device and certificate are required")
	case cfg.Network == "":
		return nil, errors.New("engine: a network name is required")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	// A storage node that holds no key (RFC 0006) has no engine: it
	// encrypts nothing and reads nothing, and an engine built on its
	// identity would make keys from a secret of zeros.
	if cfg.Cert.Keyless() {
		return nil, errors.New("engine: a storage node that holds no key has no engine")
	}
	e := &Native{cfg: cfg, log: cfg.Log.With("component", "engine")}
	if cfg.Cert.Seat() {
		// A seat holds no key of the member: not the member secret, and
		// nothing made from it. Its certificate says what it is, and a
		// seat that was handed a secret all the same does not start.
		if cfg.Secret != (identity.MemberSecret{}) {
			return nil, errors.New("engine: a seat holds no secret of the member")
		}
		e.seat, e.conv = true, object.OwnSecret(cfg.Device)
		return e, nil
	}
	e.conv = memberConv(cfg.Secret)
	copy(e.rootKey[:], memberRootKey(cfg.Secret))
	return e, nil
}

// memberConv and memberRootKey are the two keys the engine makes from
// the member's secret, and the only places in this package that touch
// it: TestTheMemberSecretIsUsedWhereTheListSays holds the list.
func memberConv(s identity.MemberSecret) [32]byte { return object.ConvergenceSecret(s) }

func memberRootKey(s identity.MemberSecret) []byte { return s.Subkey(labelRootKey, 32) }

// check is the key a read holds an object's plaintext to, as its last
// check: the member's convergence secret. A seat has none, and makes no
// such check; an object a seat wrote is held to none by anybody
// (object.Decode).
func (e *Native) check() *[32]byte {
	if e.seat {
		return nil
	}
	return &e.conv
}

// encode makes an object of bytes: under the member's secret, or on a
// seat under the seat's own, which the descriptor's version says.
func (e *Native) encode(spool io.ReaderAt, size int64, ph object.Hash, p object.Params) (*object.Encoded, error) {
	if e.seat {
		return object.EncodeOwnKey(spool, size, ph, p, e.conv, e.cfg.Member)
	}
	return object.Encode(spool, size, ph, p, e.conv, e.cfg.Member)
}

// Census is what this node's own server holds; only a storage node has one.
func (e *Native) Census(_ context.Context, since uint64) (*store.CensusDelta, error) {
	if e.cfg.Store == nil {
		return nil, errors.New("engine: this device has no store")
	}
	return e.cfg.Store.Census(since)
}

// cert is the certificate that what the device signs carries: the one
// it has now, for a seat that is signed again while the agent runs, and
// otherwise the one it was made with.
func (e *Native) cert() *identity.SignedCertificate {
	if e.cfg.CertNow != nil {
		if c := e.cfg.CertNow(); c != nil {
			return c
		}
	}
	return e.cfg.Cert
}
