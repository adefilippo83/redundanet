// Package report reads a hub's evidence report and checks it with nothing
// but the file and the operator keys the reader trusts.
//
// A report is what a hub says of one month of a network: which statements
// its devices signed and when the hub had them, how each member's objects
// were placed, the repairs it ordered, the deletions it saw and the
// manifest revisions that were in force. The hub signs that record with
// its own key. The statements themselves are signed by the devices, and
// the manifests by the operators, so the file carries all three and a
// reader checks each against the next: the operator keys they trust make
// the manifests good, the manifests name the hub and the members, and the
// members' certificates make the devices' statements good. Nobody has to
// take the hub's word for what a device said.
//
// A report is a whole network's or one member's. A member's report is
// for a member that shows its own proof to somebody else: every row of it
// is that member's, and it has nothing of another member's. It has the
// member's backup runs and restore tests, and no scrub, inventory or
// retention, which a storage device says of what it holds for every
// member. Its record has a
// version of its own and names the member, so that the hub's signature
// covers whose it is and nobody takes a part for the whole.
//
// No hub of this program writes a report: the community's hub keeps no
// statements. The record and the file are here so that anyone can check a
// report with a program whose source and builds are public.
//
// A report carries counts, sizes, times and keys. It carries no address,
// no path, no file's or set's name and no storage index.
package report

import (
	"errors"
	"fmt"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

// The versions of the record this program reads. Version is a whole
// network's record. VersionMember is one member's: it names the member,
// and every row of it is that member's. A new meaning of a record is a
// new version, never a field.
const (
	Version       = 1
	VersionMember = 2
)

// Domain is the domain a report is signed under.
const Domain = "evidence-report"

// What became of comparing an inventory with the hub's own table of the
// device's shares, as a report says it.
const (
	ComparedAgrees  = "agrees"       // the hub's table held the same for every member
	ComparedDiffers = "differs"      // it held something else for at least one
	ComparedNot     = "not compared" // the table was never at the list the inventory names
	ComparedWaiting = "waiting"      // not settled when the report was made
)

// Record is what a hub signs for one month, UTC. Every list is in a fixed
// order, so that the same month makes the same bytes.
type Record struct {
	V       int          `cbor:"v"`
	Network string       `cbor:"network"`
	Hub     identity.Key `cbor:"hub"`
	// Member is whose the record is, in version 2 and in no other. A
	// record of version 1 is the whole network's and names none.
	Member identity.Key `cbor:"member,omitzero"`
	// From is the month's first moment and To the first moment of the
	// next, both UTC.
	From time.Time `cbor:"from"`
	To   time.Time `cbor:"to"`
	// Made is when the hub signed. A report made before To says what the
	// hub had until then.
	Made time.Time `cbor:"made"`
	// Recorded is since when the hub kept the daily records the counts
	// of days and deletions come from; absent when that is before the
	// month began.
	Recorded time.Time `cbor:"recorded,omitzero"`

	Revisions  []Revision  `cbor:"revisions"`  // by number
	Statements []Statement `cbor:"statements"` // by kind, device and number
	Missing    []Missing   `cbor:"missing"`    // by kind, device and first number
	Placement  []Placement `cbor:"placement"`  // by member
	Repairs    Repairs     `cbor:"repairs"`
	Deletions  []Deletion  `cbor:"deletions"` // by member
	Devices    []Device    `cbor:"devices"`   // by device
}

// Revision is a manifest revision that was in force in the month: the
// one the month began under, and each published during it.
type Revision struct {
	Revision uint64 `cbor:"revision"`
	SHA256   []byte `cbor:"sha256"` // of the manifest file
	// Since is when the hub began to serve it; absent for a revision the
	// hub served before it noted the time. A reader then goes by when the
	// revision was signed, which its signature file says.
	Since time.Time `cbor:"since,omitzero"`
}

// Statement is one statement the hub had in the month: enough to find it
// in the file and to know it is the one the hub meant.
type Statement struct {
	Kind     string       `cbor:"kind"`
	Device   identity.Key `cbor:"device"`
	Seq      uint64       `cbor:"seq"`
	SHA256   []byte       `cbor:"sha256"` // of the statement as the device sent it
	Received time.Time    `cbor:"received"`
	// Compared is the hub's word on an inventory, one of the Compared
	// values; absent for the other kinds. Differing is for how many
	// members the hub's table held something else.
	Compared  string `cbor:"compared,omitempty"`
	Differing int    `cbor:"differing,omitempty"`
}

// Missing is a run of numbers of one kind from one device that the hub
// did not have in the month: First to Last, both counted. They lie
// between the last number it had before the month and the last it had in
// it.
type Missing struct {
	Kind   string       `cbor:"kind"`
	Device identity.Key `cbor:"device"`
	First  uint64       `cbor:"first"`
	Last   uint64       `cbor:"last"`
}

// Placement is how one member's objects were placed when the report was
// made, as the hub's table of the storage devices' reports had it.
type Placement struct {
	Member      identity.Key `cbor:"member"`
	Objects     int64        `cbor:"objects"`
	Placed      int64        `cbor:"placed"`       // with every share on a device that counts
	UnderPlaced int64        `cbor:"under_placed"` // readable, with shares short
	Unreadable  int64        `cbor:"unreadable"`   // with fewer shares than it takes to read
	Bytes       int64        `cbor:"bytes"`        // before coding
}

// Repairs is what became of the repairs the hub ordered in the month.
type Repairs struct {
	Ordered int64 `cbor:"ordered"`
	Done    int64 `cbor:"done"`
	Failed  int64 `cbor:"failed"`
}

// Deletion is how many of a member's objects storage devices first
// reported deleted in the month.
type Deletion struct {
	Member  identity.Key `cbor:"member"`
	Objects int64        `cbor:"objects"`
}

// Device is a device the hub heard in the month.
type Device struct {
	Device  identity.Key `cbor:"device"`
	Member  identity.Key `cbor:"member"`
	Roles   []string     `cbor:"roles"`
	Days    int          `cbor:"days"`    // days of the month, UTC, the hub heard it on
	Version string       `cbor:"version"` // the last it said it runs
}

// Seal encodes a record and signs it with a hub's key. It fills in the
// version, which is one member's when the record names a member and the
// whole network's when it names none, and the hub's key, and brings the
// times to the second, UTC. No hub of this program calls it: it is here
// for the tests and for whoever writes a hub that makes reports.
func Seal(hub *identity.DeviceKey, r Record) (body, signature []byte, err error) {
	r.V, r.Hub = Version, hub.ID()
	if !r.Member.IsZero() {
		r.V = VersionMember
	}
	second := func(t time.Time) time.Time {
		if t.IsZero() {
			return t
		}
		return t.UTC().Truncate(time.Second)
	}
	r.From, r.To, r.Made, r.Recorded = second(r.From), second(r.To), second(r.Made), second(r.Recorded)
	for i := range r.Revisions {
		r.Revisions[i].Since = second(r.Revisions[i].Since)
	}
	for i := range r.Statements {
		r.Statements[i].Received = second(r.Statements[i].Received)
	}
	// A list with nothing in it is an empty list, not an absent one.
	if r.Revisions == nil {
		r.Revisions = []Revision{}
	}
	if r.Statements == nil {
		r.Statements = []Statement{}
	}
	if r.Missing == nil {
		r.Missing = []Missing{}
	}
	if r.Placement == nil {
		r.Placement = []Placement{}
	}
	if r.Deletions == nil {
		r.Deletions = []Deletion{}
	}
	if r.Devices == nil {
		r.Devices = []Device{}
	}
	for i := range r.Devices {
		if r.Devices[i].Roles == nil {
			r.Devices[i].Roles = []string{}
		}
	}
	if err := r.check(); err != nil {
		return nil, nil, err
	}
	if body, err = identity.Marshal(r); err != nil {
		return nil, nil, err
	}
	return body, hub.Sign(Domain, body), nil
}

// Parse reads a record strictly: a field this version does not have is an
// error, and so is a record that is not in the shape one has. It checks no
// signature: Verify does.
func Parse(body []byte) (*Record, error) {
	var r Record
	if err := identity.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("report: %w", err)
	}
	if r.V != Version && r.V != VersionMember {
		return nil, fmt.Errorf("report: version %d, and this program reads versions %d and %d", r.V, Version, VersionMember)
	}
	if err := r.check(); err != nil {
		return nil, err
	}
	// A record of the whole network has no field for a member at all: an
	// empty one is a field that version does not have.
	if r.V == Version {
		var fields map[string]any
		if err := identity.UnmarshalLenient(body, &fields); err != nil {
			return nil, fmt.Errorf("report: %w", err)
		}
		if _, has := fields["member"]; has {
			return nil, errors.New("report: only a record of version 2 names a member")
		}
	}
	return &r, nil
}

// month says whether two moments are a calendar month, UTC: its first
// moment and the first moment of the next.
func month(from, to time.Time) bool {
	f := from.UTC()
	return f.Equal(time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, time.UTC)) && to.Equal(f.AddDate(0, 1, 0))
}

func hash(b []byte) bool { return len(b) == 32 }

// check is what makes a record one a reader can take in: a month, hashes
// of the size a hash has, and every list in its order with nothing twice.
func (r *Record) check() error {
	if r.Network == "" {
		return errors.New("report: it names no network")
	}
	switch {
	case r.V == VersionMember && r.Member.IsZero():
		return errors.New("report: a record of version 2 is one member's, and this one names no member")
	case r.V != VersionMember && !r.Member.IsZero():
		return errors.New("report: only a record of version 2 names a member")
	}
	if !month(r.From, r.To) {
		return errors.New("report: it is not for a calendar month, UTC")
	}
	if r.Made.Before(r.From) {
		return errors.New("report: it was made before its month began")
	}
	if len(r.Revisions) == 0 {
		return errors.New("report: it lists no manifest revision")
	}
	for i, v := range r.Revisions {
		if !hash(v.SHA256) {
			return errors.New("report: a revision's hash is a SHA-256")
		}
		if i > 0 && v.Revision <= r.Revisions[i-1].Revision {
			return errors.New("report: the revisions are in the order of their numbers, each once")
		}
	}
	for i, s := range r.Statements {
		if !hash(s.SHA256) {
			return errors.New("report: a statement's hash is a SHA-256")
		}
		if s.Kind == "" || s.Seq == 0 {
			return errors.New("report: a statement has a kind and a number")
		}
		switch s.Compared {
		case "", ComparedAgrees, ComparedDiffers, ComparedNot, ComparedWaiting:
		default:
			return fmt.Errorf("report: %q is not what becomes of comparing an inventory", s.Compared)
		}
		if s.Differing < 0 || s.Differing > 0 && s.Compared != ComparedDiffers {
			return errors.New("report: only an inventory that differs says for how many members")
		}
		if i > 0 && !before(statementKey(r.Statements[i-1]), statementKey(s)) {
			return errors.New("report: the statements are in the order of kind, device and number, each once")
		}
	}
	for i, m := range r.Missing {
		if m.Kind == "" || m.First == 0 || m.Last < m.First {
			return errors.New("report: a run of missing numbers has a kind, and ends where it begins or later")
		}
		if i > 0 {
			p := r.Missing[i-1]
			if !before(key{p.Kind, p.Device, p.Last}, key{m.Kind, m.Device, m.First}) {
				return errors.New("report: the missing numbers are in the order of kind, device and number, no run within another")
			}
		}
	}
	for i, p := range r.Placement {
		if p.Objects < 0 || p.Placed < 0 || p.UnderPlaced < 0 || p.Unreadable < 0 || p.Bytes < 0 || p.Placed+p.UnderPlaced+p.Unreadable > p.Objects {
			return errors.New("report: a member's placement counts no more objects than the member has")
		}
		if i > 0 && !r.Placement[i-1].Member.Less(p.Member) {
			return errors.New("report: the placement is in the order of the members' keys, each once")
		}
	}
	if r.Repairs.Ordered < 0 || r.Repairs.Done < 0 || r.Repairs.Failed < 0 {
		return errors.New("report: a count of repairs is below zero")
	}
	for i, d := range r.Deletions {
		if d.Objects < 0 {
			return errors.New("report: a count of deletions is below zero")
		}
		if i > 0 && !r.Deletions[i-1].Member.Less(d.Member) {
			return errors.New("report: the deletions are in the order of the members' keys, each once")
		}
	}
	days := int(r.To.Sub(r.From).Hours()/24 + 0.5)
	for i, d := range r.Devices {
		if d.Days < 0 || d.Days > days {
			return errors.New("report: a device was heard on no more days than the month has")
		}
		if i > 0 && !r.Devices[i-1].Device.Less(d.Device) {
			return errors.New("report: the devices are in the order of their keys, each once")
		}
	}
	if r.V == VersionMember {
		return r.own()
	}
	return nil
}

// OneMembers says whether the record is one member's and not a whole
// network's.
func (r *Record) OneMembers() bool { return r.V == VersionMember }

// memberKinds is the kinds of statement a member's report has: what the
// member's devices say of the member's own data. A scrub, an inventory
// and a retention are what a storage device says of what it holds, which
// is every member's it holds shares of, so none of them is here,
// whoever's the device is. A new kind is not a member's until this list
// says so.
var memberKinds = map[string]bool{statement.KindBackup: true, statement.KindRestoreTest: true}

// own is what makes a record of version 2 one member's: every row that
// names a member names that one, every device a row is about is one the
// record lists, and every statement is of a kind a member's report has.
// Whether the devices are that member's is not for the record to say:
// Verify holds each statement's certificate to it.
func (r *Record) own() error {
	listed := map[identity.Key]bool{}
	for _, d := range r.Devices {
		if d.Member != r.Member {
			return errors.New("report: a member's report lists a device of another member")
		}
		listed[d.Device] = true
	}
	notOwn := func(kind string) error {
		return fmt.Errorf("report: a %s is not in a member's report, which has that member's backup runs and restore tests and nothing a storage device says of what it holds", kind)
	}
	for _, s := range r.Statements {
		if !memberKinds[s.Kind] {
			return notOwn(s.Kind)
		}
		listed[s.Device] = true
	}
	for _, m := range r.Missing {
		if !memberKinds[m.Kind] {
			return notOwn(m.Kind)
		}
		if !listed[m.Device] {
			return errors.New("report: a member's report says numbers are missing of a device it does not list")
		}
	}
	for _, p := range r.Placement {
		if p.Member != r.Member {
			return errors.New("report: a member's report has the placement of another member")
		}
	}
	for _, d := range r.Deletions {
		if d.Member != r.Member {
			return errors.New("report: a member's report has the deletions of another member")
		}
	}
	return nil
}

// key orders statements and missing numbers: by kind, device and number.
type key struct {
	kind   string
	device identity.Key
	seq    uint64
}

func statementKey(s Statement) key { return key{s.Kind, s.Device, s.Seq} }

func before(a, b key) bool {
	if a.kind != b.kind {
		return a.kind < b.kind
	}
	if a.device != b.device {
		return a.device.Less(b.device)
	}
	return a.seq < b.seq
}
