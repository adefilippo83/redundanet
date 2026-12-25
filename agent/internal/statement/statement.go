// Package statement is what a device signs about itself for a hub that
// asks for it: the outcome of each backup run and of each restore test,
// and from a storage device what its scrub did on each day, what it
// holds for each member and the retention lock it enforces. A statement
// is a
// record under a domain of its own, signed with the device's key, and it
// travels with the device's certificate, as a delete token does. Whoever
// holds the network's manifest can check that a device of a listed member
// made it; nobody has to take a hub's word for what a device said.
//
// A statement carries counts, sizes and times. It carries no path, no file
// or folder name and no storage index.
package statement

import (
	"errors"
	"fmt"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// Version is the version of the statements this program signs and reads.
const Version = 1

// The kinds of statement. A kind's name is also the domain its statements
// are signed under.
const (
	KindBackup      = "backup"          // a device's run of one of its backup sets
	KindRestoreTest = "restore-test"    // a device's restore test
	KindScrub       = "scrub"           // a storage device's scrub on one day
	KindInventory   = "share-inventory" // what a storage device holds for each member
	KindRetention   = "retention"       // the retention lock a storage device enforces
)

// kinds is every kind this program reads.
var kinds = map[string]bool{KindBackup: true, KindRestoreTest: true, KindScrub: true, KindInventory: true, KindRetention: true}

// Known says whether this program signs and reads a kind.
func Known(kind string) bool { return kinds[kind] }

// Head is what every statement begins with, whatever its kind.
type Head struct {
	V       int          `cbor:"v"`
	Network string       `cbor:"network"`
	Member  identity.Key `cbor:"member"`
	Device  identity.Key `cbor:"device"`
	// Seq is a number the device keeps for the kind, one higher with each
	// statement: a number missing between two is a statement the reader
	// never had.
	Seq uint64 `cbor:"seq"`
	// At is when the statement was signed, to the second.
	At time.Time `cbor:"at"`
}

// RestoreTest is what a device says of one restore test: how much it set
// out to read back from its newest snapshot, how much came back intact,
// and how much of that it could compare with a source that had not
// changed. The cycle fields say how far the tests have walked through the
// device's data; they are absent from a device whose test does not walk.
type RestoreTest struct {
	Head
	SnapshotAt time.Time `cbor:"snapshot_at"` // when the newest snapshot read from was made
	Sets       int       `cbor:"sets"`        // the device's backup sets
	SetsTested int       `cbor:"sets_tested"` // how many of them this test read from
	Files      int64     `cbor:"files"`       // what the snapshots read from hold
	Bytes      int64     `cbor:"bytes"`
	Sampled    int       `cbor:"sampled"`    // files the test set out to read
	Read       int       `cbor:"read"`       // files read back, every block checked against the file's capability
	ReadBytes  int64     `cbor:"read_bytes"` // their size
	Compared   int       `cbor:"compared"`   // files that also equal, byte for byte, an unchanged source
	Failed     int       `cbor:"failed"`     // files that did not read back, or differ from an unchanged source

	CycleSince time.Time `cbor:"cycle_since,omitzero"`  // when the present walk began
	CycleFiles int64     `cbor:"cycle_files,omitempty"` // files of the present snapshots read back since then
	CycleBytes int64     `cbor:"cycle_bytes,omitempty"`
	CycleDays  int       `cbor:"cycle_days,omitempty"` // the days within which a walk is meant to end
}

// Backup is what a device says of one run of one of its backup sets: when
// it began, which is the moment its snapshot is known by, what the
// snapshot it published holds, how much of that it had to send, and how
// the run ended. It does not say which set, since a
// set's name is the member's own text. What it says of the sets together
// is how many there are and since when every one of them has a backup
// that ended well.
type Backup struct {
	Head
	Started time.Time `cbor:"started"` // when the run began
	// Sets is the device's backup sets. Oldest is the oldest of their
	// last backups that ended well: every set was backed up since then.
	// It is absent while a set has none.
	Sets   int       `cbor:"sets"`
	Oldest time.Time `cbor:"oldest,omitzero"`
	// What the snapshot of this run holds, zero when it published none.
	Files    int64 `cbor:"files"`
	Bytes    int64 `cbor:"bytes"`    // of the files, before encoding
	Uploaded int64 `cbor:"uploaded"` // bytes of objects this run had to send
	Skipped  int64 `cbor:"skipped"`  // files listed with a reason and not stored
	// Partial says the run did not finish: what its snapshot lists is
	// stored, and the rest is not. Failed says the run ended in an error,
	// and the statement then says nothing of a snapshot. A run that ended
	// well is neither.
	Partial bool `cbor:"partial,omitempty"`
	Failed  bool `cbor:"failed,omitempty"`
}

// Done says whether the run ended well: a snapshot of everything it set
// out to store.
func (b *Backup) Done() bool { return !b.Partial && !b.Failed }

// Scrub is what a storage device says of one day, UTC: what it held when
// the day was closed, how many shares its scrub read again that day, every
// block against the hashes the owner signed, and how many of them it
// removed because they did not match or could not be read.
type Scrub struct {
	Head
	Day        string `cbor:"day"` // as 2026-12-06
	Shares     int64  `cbor:"shares"`
	Bytes      int64  `cbor:"bytes"`
	Checked    int64  `cbor:"checked"`
	Failed     int64  `cbor:"failed"`
	Unreadable int64  `cbor:"unreadable"`
	// AllSince is since when every share the device holds was checked at
	// least once; absent while one never was.
	AllSince time.Time `cbor:"all_since,omitzero"`
}

// Inventory is what a storage device holds, member by member in the order
// of their keys, at a generation of its list of shares: the one its share
// census counts, so that whoever follows that census knows which list is
// meant.
type Inventory struct {
	Head
	Day        string           `cbor:"day"`
	Generation uint64           `cbor:"generation"`
	Owners     []InventoryOwner `cbor:"owners"`
}

// InventoryOwner is one member's part of an inventory: how many shares,
// their bytes, and the SHA-256 over the list of them in the order of
// storage index and share number, each as the index, the number and the
// descriptor hash. The storage indexes are in the hash and nowhere else.
type InventoryOwner struct {
	Member identity.Key `cbor:"member"`
	Shares int64        `cbor:"shares"`
	Bytes  int64        `cbor:"bytes"`
	List   []byte       `cbor:"list"`
}

// Retention is what a storage device says, at the moment it signs, of the
// retention lock it enforces: the days in less than which it drops
// nothing, since when, and a weaker lock it was asked for with the moment
// that one comes into force. It is the store's own word (store.Lock), on
// the store's own clock: what a manifest asks for is in the manifest, and
// this says what a device does.
//
// It says how long the device takes a day to be, always. That is 86400
// seconds, except on a device started for a trial, whose days are
// shorter: its statement says so, and nobody reads its days as days.
type Retention struct {
	Head
	// Days is what the device enforces; 0 is no lock. Since is since
	// when, absent on a device that never had a lock.
	Days  int       `cbor:"days"`
	Since time.Time `cbor:"since,omitzero"`
	// NextAt is there while a weaker lock waits: when it comes into
	// force. NextDays is that lock's days, absent when it is none at
	// all.
	NextDays int       `cbor:"next_days,omitempty"`
	NextAt   time.Time `cbor:"next_at,omitzero"`
	// DaySeconds is how long the device takes a day to be.
	DaySeconds int64 `cbor:"day_seconds"`
}

// A day as every device counts it that was not started for a trial.
const fullDay = 24 * 60 * 60

// Waiting says whether a weaker lock waits to come into force.
func (r *Retention) Waiting() bool { return !r.NextAt.IsZero() }

// FullDays says whether the device counts a day as 24 hours: only then
// are its days the days of a calendar.
func (r *Retention) FullDays() bool { return r.DaySeconds == fullDay }

// Signed is a statement as it travels and is kept: the bytes that were
// signed, the device's signature over them under the kind's domain, and
// the certificate that ties the device to its member.
type Signed struct {
	Kind        string                     `cbor:"kind"`
	Body        []byte                     `cbor:"body"`
	Signature   []byte                     `cbor:"signature"`
	Certificate identity.SignedCertificate `cbor:"certificate"`
}

// head fills in what every statement begins with: the network, the two
// keys and the version are the certificate's and this program's; the
// number and the time are the caller's to set.
func head(dev *identity.DeviceKey, cert *identity.SignedCertificate, h Head) (Head, error) {
	if cert == nil || cert.Certificate.Device != dev.ID() {
		return h, errors.New("statement: the certificate is not this device's")
	}
	if h.Seq == 0 {
		return h, errors.New("statement: a statement's number starts at one")
	}
	h.V, h.Network, h.Member, h.Device = Version, cert.Certificate.Network, cert.Certificate.Member, dev.ID()
	h.At = h.At.UTC().Truncate(time.Second)
	return h, nil
}

// keylessKinds are the kinds a storage node that holds no key signs
// (RFC 0006): what a storage device says of what it holds. It backs up
// nothing and tests no restore, so a statement of either that it signed
// is refused, whoever brings it. A new kind is not such a device's until
// it is added here (TestTheKindsOfAKeylessDeviceArePinned).
var keylessKinds = map[string]bool{KindScrub: true, KindInventory: true, KindRetention: true}

// signerFits holds a statement's kind to the device that signs it.
func signerFits(kind string, cert *identity.SignedCertificate) error {
	if cert.Keyless() && !keylessKinds[kind] {
		return fmt.Errorf("statement: a storage node that holds no key signs no statement of kind %q", kind)
	}
	return nil
}

// seal signs a statement's body under its kind.
func seal(dev *identity.DeviceKey, cert *identity.SignedCertificate, kind string, st any) (*Signed, error) {
	if err := signerFits(kind, cert); err != nil {
		return nil, err
	}
	body, err := identity.Marshal(st)
	if err != nil {
		return nil, err
	}
	return &Signed{Kind: kind, Body: body, Signature: dev.Sign(kind, body), Certificate: *cert}, nil
}

// SignRestoreTest signs a restore test's statement.
func SignRestoreTest(dev *identity.DeviceKey, cert *identity.SignedCertificate, st RestoreTest) (*Signed, error) {
	h, err := head(dev, cert, st.Head)
	if err != nil {
		return nil, err
	}
	st.Head, st.SnapshotAt = h, st.SnapshotAt.UTC().Truncate(time.Second)
	if !st.CycleSince.IsZero() {
		st.CycleSince = st.CycleSince.UTC().Truncate(time.Second)
	}
	return seal(dev, cert, KindRestoreTest, st)
}

// SignBackup signs the statement of a backup run.
func SignBackup(dev *identity.DeviceKey, cert *identity.SignedCertificate, st Backup) (*Signed, error) {
	h, err := head(dev, cert, st.Head)
	if err != nil {
		return nil, err
	}
	st.Head, st.Started = h, st.Started.UTC().Truncate(time.Second)
	if !st.Oldest.IsZero() {
		st.Oldest = st.Oldest.UTC().Truncate(time.Second)
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return seal(dev, cert, KindBackup, st)
}

// check is what makes a backup's statement one that says something: a
// run that failed says nothing of a snapshot and is not also partial, no
// count is below zero, and no run ends before it began.
func (st *Backup) check() error {
	if st.Sets < 0 || st.Files < 0 || st.Bytes < 0 || st.Uploaded < 0 || st.Skipped < 0 {
		return errors.New("statement: a count of a backup is below zero")
	}
	if st.Failed && (st.Partial || st.Files != 0 || st.Bytes != 0 || st.Uploaded != 0 || st.Skipped != 0) {
		return errors.New("statement: a backup that failed says nothing of a snapshot")
	}
	if st.Started.IsZero() || st.Started.After(st.At) {
		return errors.New("statement: a backup began before it ended")
	}
	if !st.Oldest.IsZero() && st.Oldest.After(st.At) {
		return errors.New("statement: no set was backed up after the statement was signed")
	}
	return nil
}

// SignScrub signs a storage device's statement of one day's scrub.
func SignScrub(dev *identity.DeviceKey, cert *identity.SignedCertificate, st Scrub) (*Signed, error) {
	h, err := head(dev, cert, st.Head)
	if err != nil {
		return nil, err
	}
	if err := day(st.Day); err != nil {
		return nil, err
	}
	st.Head = h
	if !st.AllSince.IsZero() {
		st.AllSince = st.AllSince.UTC().Truncate(time.Second)
	}
	return seal(dev, cert, KindScrub, st)
}

// SignInventory signs a storage device's statement of what it holds.
func SignInventory(dev *identity.DeviceKey, cert *identity.SignedCertificate, st Inventory) (*Signed, error) {
	h, err := head(dev, cert, st.Head)
	if err != nil {
		return nil, err
	}
	st.Head = h
	if st.Owners == nil {
		st.Owners = []InventoryOwner{}
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return seal(dev, cert, KindInventory, st)
}

// SignRetention signs a storage device's statement of the retention lock
// it enforces.
func SignRetention(dev *identity.DeviceKey, cert *identity.SignedCertificate, st Retention) (*Signed, error) {
	h, err := head(dev, cert, st.Head)
	if err != nil {
		return nil, err
	}
	st.Head = h
	if !st.Since.IsZero() {
		st.Since = st.Since.UTC().Truncate(time.Second)
	}
	if !st.NextAt.IsZero() {
		st.NextAt = st.NextAt.UTC().Truncate(time.Second)
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return seal(dev, cert, KindRetention, st)
}

// check is what makes a retention's statement one that says something:
// no days below zero, a day that is a day or shorter, and a lock that
// waits only when it is weaker than the one in force. It compares no
// time with another: they are the device's clock at different moments,
// and a clock that was set back is not a reason to say nothing.
func (st *Retention) check() error {
	if st.Days < 0 || st.NextDays < 0 {
		return errors.New("statement: a retention lock has no days below zero")
	}
	if st.DaySeconds < 1 || st.DaySeconds > fullDay {
		return errors.New("statement: a retention says how long its day is, from a second to 24 hours")
	}
	if st.NextAt.IsZero() && st.NextDays != 0 {
		return errors.New("statement: a retention lock that waits says from when")
	}
	if !st.NextAt.IsZero() && st.NextDays >= st.Days {
		return errors.New("statement: only a weaker retention lock waits")
	}
	return nil
}

// day says whether a text is a day as a statement writes it.
func day(s string) error {
	if t, err := time.Parse("2006-01-02", s); err != nil || t.Format("2006-01-02") != s {
		return fmt.Errorf("statement: %q is not a day", s)
	}
	return nil
}

// check is what makes an inventory one a reader can compare: a day, the
// members in the order of their keys and each once, and a hash of the
// size a hash has.
func (st *Inventory) check() error {
	if err := day(st.Day); err != nil {
		return err
	}
	for i, o := range st.Owners {
		if len(o.List) != 32 {
			return errors.New("statement: an inventory's list is a SHA-256")
		}
		if i > 0 && !st.Owners[i-1].Member.Less(o.Member) {
			return errors.New("statement: an inventory's members are in the order of their keys, each once")
		}
	}
	return nil
}

// Encode is the statement as it is sent and kept.
func (s *Signed) Encode() ([]byte, error) { return identity.Marshal(s) }

// Decode reads a statement as it was sent. It checks nothing: Verify does.
func Decode(b []byte) (*Signed, error) {
	var s Signed
	if err := identity.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("statement: %w", err)
	}
	return &s, nil
}

// Verify checks a statement for a network: the kind is one this program
// reads, the certificate is the member's own for this network, the
// statement names that network, member and device, and the signature is
// the device's over the bytes as they are. It answers the statement's
// head. Whether the member is in the manifest, and the device not
// revoked, is the caller's to check against the manifest it trusts.
func (s *Signed) Verify(network string) (*Head, error) {
	if !kinds[s.Kind] {
		return nil, fmt.Errorf("statement: a kind this program does not read: %q", s.Kind)
	}
	if err := s.Certificate.Verify(); err != nil {
		return nil, fmt.Errorf("statement: certificate: %w", err)
	}
	if err := signerFits(s.Kind, &s.Certificate); err != nil {
		return nil, err
	}
	c := s.Certificate.Certificate
	if c.Network != network {
		return nil, fmt.Errorf("statement: for network %q", c.Network)
	}
	if err := identity.VerifyDevice(c.Device, s.Kind, s.Body, s.Signature); err != nil {
		return nil, fmt.Errorf("statement: signature: %w", err)
	}
	var h *Head
	switch s.Kind {
	case KindBackup:
		st, err := s.Backup()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	case KindRestoreTest:
		st, err := s.RestoreTest()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	case KindScrub:
		st, err := s.Scrub()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	case KindInventory:
		st, err := s.Inventory()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	case KindRetention:
		st, err := s.Retention()
		if err != nil {
			return nil, err
		}
		h = &st.Head
	}
	if h.V != Version {
		return nil, fmt.Errorf("statement: version %d, and this program reads version %d", h.V, Version)
	}
	if h.Network != c.Network || h.Member != c.Member || h.Device != c.Device {
		return nil, errors.New("statement: it does not name the network, the member and the device of its certificate")
	}
	if h.Seq == 0 {
		return nil, errors.New("statement: a statement's number starts at one")
	}
	return h, nil
}

// Backup reads the body of a backup run's statement, strictly.
func (s *Signed) Backup() (*Backup, error) {
	if s.Kind != KindBackup {
		return nil, fmt.Errorf("statement: %q is not a backup", s.Kind)
	}
	var st Backup
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: backup: %w", err)
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return &st, nil
}

// RestoreTest reads the body of a restore test's statement, strictly: a
// field this version does not have is an error, not something passed over.
func (s *Signed) RestoreTest() (*RestoreTest, error) {
	if s.Kind != KindRestoreTest {
		return nil, fmt.Errorf("statement: %q is not a restore test", s.Kind)
	}
	var st RestoreTest
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: restore test: %w", err)
	}
	return &st, nil
}

// Scrub reads the body of a scrub's statement, strictly.
func (s *Signed) Scrub() (*Scrub, error) {
	if s.Kind != KindScrub {
		return nil, fmt.Errorf("statement: %q is not a scrub", s.Kind)
	}
	var st Scrub
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: scrub: %w", err)
	}
	if err := day(st.Day); err != nil {
		return nil, err
	}
	return &st, nil
}

// Inventory reads the body of an inventory's statement, strictly.
func (s *Signed) Inventory() (*Inventory, error) {
	if s.Kind != KindInventory {
		return nil, fmt.Errorf("statement: %q is not an inventory", s.Kind)
	}
	var st Inventory
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: inventory: %w", err)
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return &st, nil
}

// Retention reads the body of a retention's statement, strictly.
func (s *Signed) Retention() (*Retention, error) {
	if s.Kind != KindRetention {
		return nil, fmt.Errorf("statement: %q is not a retention", s.Kind)
	}
	var st Retention
	if err := identity.Unmarshal(s.Body, &st); err != nil {
		return nil, fmt.Errorf("statement: retention: %w", err)
	}
	if err := st.check(); err != nil {
		return nil, err
	}
	return &st, nil
}
