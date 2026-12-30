package seat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// The book is the seats a device made and keeps (RFC 0005): which are
// free, which are lent, under which name and with which buckets, and
// which were ended and wait for the phrase to be revoked. It is a file of
// the data directory, for the owner alone, and not on the network: a
// device that lost its data directory lost its seats, and the phrase
// makes new ones.
//
// A bucket is shared with a seat by lending, and in no other way: Lent is
// the one place that says a seat was lent with a bucket.

// MaxSeats bounds the book. A device keeps at most 256 revocations of one
// member, so seats that are ended in turn are far fewer than this.
const MaxSeats = 1024

// The versions of the book. A book in which no lending only reads is
// version 1, byte for byte what it was before a lending could: an agent
// from before reads it. One in which a lending only reads is version 2,
// which such an agent does not read, and so lends nothing: it would have
// answered that seat's changes.
//
// A book that holds an issuer (RFC 0007) is version 3, which an agent
// from before does not read either, and so answers no seat: it would
// not know a seat that the issuer signed.
const (
	bookVersion = 1
	bookReads   = 2
	bookIssuers = 3
)

// BookFile is where the book is kept.
func BookFile(dir string) string { return filepath.Join(dir, "seats.json") }

// Self is the device whose book it is.
type Self struct {
	Network string
	Member  identity.Key
	Device  identity.Key
}

// Buckets is what the book asks of the S3 interface of its device.
type Buckets interface {
	// Keeps answers nil when this device keeps the bucket and answers
	// other devices for it, and otherwise why not.
	Keeps(ctx context.Context, bucket string) error
	// Unseat ends the questions of these seats that are being answered.
	Unseat(seats []identity.Key)
}

// roomed is a Buckets that says whether a bucket can be lent to one
// more issuer: one whose root has to say so, for a device that takes
// the bucket (RFC 0007), and has no room to.
type roomed interface {
	Room(ctx context.Context, bucket string) error
}

// Config makes a book.
type Config struct {
	Dir  string
	Self Self
	// Guard, when set, says why this device lends no seat: see `seats
	// lend` in RFC 0005, "Older agents".
	Guard func() error
	// GuardReadOnly, when set, says why this device lends no seat to
	// read only: a lending that only reads makes the book version 2,
	// which an agent from before does not read.
	GuardReadOnly func() error
	// GuardIssuer, when set, says why this device appoints no issuer: a
	// book that holds one is version 3, which an agent from before does
	// not read.
	GuardIssuer func() error
	Log         *slog.Logger
	Now         func() time.Time
}

// States of a seat, as Status gives them.
const (
	Free  = "free"
	Lent  = "lent"
	Ended = "ended"
)

// Status is a seat as the book has it. It holds nothing that makes a
// device be the seat.
type Status struct {
	Device  identity.Key
	State   string
	Name    string
	Buckets []string
	// ReadOnly says the seat was lent to read its buckets, and changes
	// nothing in them.
	ReadOnly bool
	Made     time.Time
	Lent     time.Time
	Ended    time.Time
	// Issuer says the entry is no seat: it is a key the member appointed
	// to sign seats that end (RFC 0007), Device is that key, and the
	// buckets are lent with every seat it signs. Serial is its
	// appointment's, which a revocation names, and Hours the longest a
	// seat it signs lasts.
	Issuer bool
	Serial uint64
	Hours  int
}

// Lending is what Lend answers: the seats of a name, each with its text.
type Lending struct {
	Name    string
	Buckets []string
	Seats   []identity.Key
	Texts   []string
	// ReadOnly says the seats read the buckets and change nothing in them.
	ReadOnly bool
	// Again says the name was lent before, and these are the same seats.
	Again bool
}

type bookFile struct {
	Version int      `json:"version"`
	Seats   []*entry `json:"seats"`
}

// entry is one seat in the file. A seat that was ended keeps its device
// key, which a revocation names, and no longer what made a device be it.
type entry struct {
	Device  string    `json:"device"`
	Made    time.Time `json:"made"`
	Seat    string    `json:"seat,omitempty"`
	Name    string    `json:"name,omitempty"`
	Buckets []string  `json:"buckets,omitempty"`
	// ReadOnly is version 2's: the seat was lent to read its buckets, and
	// the device answers it no change. Only a seat that is lent has it.
	ReadOnly bool      `json:"read_only,omitempty"`
	Lent     time.Time `json:"lent,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	// Issuer is version 3's: the entry is an issuer, Device is its key,
	// and it holds no seat's text. The device made the issuer's key and
	// forgot it: what is here is what a lending and a revocation name.
	Issuer *appointed `json:"issuer,omitempty"`

	key identity.Key
}

// appointed is what the book keeps of an issuer's appointment.
type appointed struct {
	Serial uint64    `json:"serial"`
	Hours  int       `json:"hours"`
	Ends   time.Time `json:"ends,omitzero"`
}

func (e *entry) state() string {
	switch {
	case !e.Ended.IsZero():
		return Ended
	case e.Name != "":
		return Lent
	}
	return Free
}

func (e *entry) clone() *entry {
	c := *e
	c.Buckets = append([]string(nil), e.Buckets...)
	if e.Issuer != nil {
		a := *e.Issuer
		c.Issuer = &a
	}
	return &c
}

var (
	// A name a lending is noted under: what a person calls the ones the
	// seats are for, such as a month or a cluster.
	lendName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	// A bucket's name, as the S3 interface has it.
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

const badName = "a name for seats is 1 to 63 letters, digits, dots, hyphens and underscores, and begins with a letter or a digit"

// Book is the seats of one device.
type Book struct {
	cfg Config
	log *slog.Logger

	mu      sync.RWMutex
	seats   []*entry
	unread  string // why the file did not read: nothing is lent then, and it is not written over
	buckets Buckets
}

// Open reads the book of a data directory. A file that is not there is an
// empty book. A file that does not read is no book: Err says why, no seat
// in it counts as lent, and nothing writes over it.
func Open(cfg Config) *Book {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	b := &Book{cfg: cfg, log: cfg.Log.With("component", "seats")}
	seats, err := load(cfg.Dir, cfg.Self)
	if err != nil {
		b.unread = err.Error()
		return b
	}
	b.seats = seats
	return b
}

// Err is why the file did not read, or nil.
func (b *Book) Err() error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.unread == "" {
		return nil
	}
	return errors.New(b.unread)
}

// SetBuckets gives the book the S3 interface of its device.
func (b *Book) SetBuckets(s Buckets) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buckets = s
}

// load reads the file strictly: a word this version does not know may say
// to whom a seat is lent, or with what.
func load(dir string, self Self) ([]*entry, error) {
	path := BookFile(dir)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	unread := func(why string) error { return fmt.Errorf("%s does not read (%s)", path, why) }
	var f bookFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, unread("it is not the file this agent writes")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, unread("there is more after it")
	}
	if f.Version != bookVersion && f.Version != bookReads && f.Version != bookIssuers {
		return nil, unread(fmt.Sprintf("version %d, and this agent reads versions %d, %d and %d", f.Version, bookVersion, bookReads, bookIssuers))
	}
	if len(f.Seats) > MaxSeats {
		return nil, unread("too many seats")
	}
	seen := map[identity.Key]bool{}
	reads, issuers := false, false
	for i, e := range f.Seats {
		n := fmt.Sprintf("seat %d", i+1)
		if e == nil {
			return nil, unread(n)
		}
		if e.ReadOnly {
			// Version 2's and after, and of a seat that is lent.
			if f.Version == bookVersion || e.state() != Lent {
				return nil, unread(n)
			}
			reads = true
		}
		if a := e.Issuer; a != nil {
			// Version 3's: an issuer is lent from the moment it is
			// appointed, and the book never held its text.
			if f.Version != bookIssuers || e.state() == Free || e.Seat != "" || a.Serial == 0 || a.Hours < 1 || a.Hours > identity.MaxSeatHours {
				return nil, unread(n)
			}
			issuers = true
		}
		k, err := identity.ParseKey(e.Device)
		if err != nil || k.IsZero() || k.String() != e.Device || seen[k] || e.Made.IsZero() {
			return nil, unread(n)
		}
		seen[k] = true
		e.key = k
		switch e.state() {
		case Ended:
			// It was lent, and holds its seat no longer.
			if e.Seat != "" || e.Name == "" || e.Lent.IsZero() {
				return nil, unread(n)
			}
		case Lent:
			if e.Lent.IsZero() {
				return nil, unread(n)
			}
		case Free:
			if len(e.Buckets) != 0 || !e.Lent.IsZero() {
				return nil, unread(n)
			}
		}
		if e.Name != "" && !lendName.MatchString(e.Name) {
			return nil, unread(n)
		}
		if !sort.StringsAreSorted(e.Buckets) {
			return nil, unread(n)
		}
		for j, bk := range e.Buckets {
			if !bucketName.MatchString(bk) || (j > 0 && e.Buckets[j-1] == bk) {
				return nil, unread(n)
			}
		}
		if e.state() == Ended || e.Issuer != nil {
			continue
		}
		s, err := Parse(e.Seat)
		if err != nil {
			return nil, unread(n)
		}
		if err := self.holds(s); err != nil || s.Device() != k {
			return nil, unread(n)
		}
	}
	if f.Version == bookReads && !reads {
		// The agent writes version 2 for a lending that only reads, and
		// for nothing else.
		return nil, unread("version 2 without a lending that only reads")
	}
	if f.Version == bookIssuers && !issuers {
		// And version 3 for an issuer, and for nothing else.
		return nil, unread("version 3 without an issuer")
	}
	return f.Seats, nil
}

// holds says whether a seat is one this device keeps: of its network and
// its member, and made by it.
func (s Self) holds(st *Seat) error {
	switch {
	case st.Network() != s.Network:
		return errors.New("a seat of another network")
	case st.Member() != s.Member:
		return errors.New("a seat of another member")
	case st.Keeper != s.Device:
		return errors.New("a seat that another device made and keeps")
	case st.Device() == s.Device:
		return errors.New("a seat with this device's own key")
	}
	return nil
}

// save writes the list beside the file and renames it into place. The
// caller holds b.mu.
func (b *Book) save(seats []*entry) error {
	if b.unread != "" {
		return errors.New(b.unread)
	}
	version := bookVersion
	for _, e := range seats {
		if e.ReadOnly && version < bookReads {
			version = bookReads
		}
		if e.Issuer != nil {
			version = bookIssuers
		}
	}
	raw, err := json.MarshalIndent(bookFile{Version: version, Seats: seats}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(b.cfg.Dir, 0o700); err != nil {
		return err
	}
	// The list is on the disk before it is in force: a seat that was
	// ended is not lent again by a file from before, after a power cut.
	tmp := BookFile(b.cfg.Dir) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, BookFile(b.cfg.Dir)); err != nil {
		return err
	}
	// The directory too, where the system has that: Windows has no
	// such thing to ask, and the rename is what it gives.
	if d, err := os.Open(b.cfg.Dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	b.seats = seats
	return nil
}

// copyAll is the list as one that may be changed and then saved, so that
// a save that fails changes nothing. The caller holds b.mu.
func (b *Book) copyAll() []*entry {
	out := make([]*entry, len(b.seats))
	for i, e := range b.seats {
		out[i] = e.clone()
	}
	return out
}

func shorts(keys []identity.Key) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = k.Short()
	}
	return strings.Join(out, " ")
}

// List is the seats, in the order they were made.
func (b *Book) List() []Status {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Status, 0, len(b.seats))
	for _, e := range b.seats {
		st := Status{Device: e.key, State: e.state(), Name: e.Name, Buckets: append([]string(nil), e.Buckets...), ReadOnly: e.ReadOnly, Made: e.Made, Lent: e.Lent, Ended: e.Ended}
		if e.Issuer != nil {
			st.Issuer, st.Serial, st.Hours = true, e.Issuer.Serial, e.Issuer.Hours
		}
		out = append(out, st)
	}
	return out
}

// Count is how many seats are in each state. An issuer is no seat, and
// is not counted.
func (b *Book) Count() (free, lent, ended int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, e := range b.seats {
		if e.Issuer != nil {
			continue
		}
		switch e.state() {
		case Free:
			free++
		case Lent:
			lent++
		case Ended:
			ended++
		}
	}
	return
}

// Add puts seats in the book, free. They were made with the phrase, by
// whoever calls: the book holds no key that makes one. A seat that is not
// this device's to keep is refused, and then none is added.
func (b *Book) Add(seats []*Seat) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unread != "" {
		return errors.New(b.unread)
	}
	next := b.copyAll()
	have := map[identity.Key]bool{}
	for _, e := range next {
		have[e.key] = true
	}
	now := b.cfg.Now().UTC().Truncate(time.Second)
	var added []identity.Key
	for _, s := range seats {
		if err := s.check(); err != nil {
			return fmt.Errorf("seat: %w", err)
		}
		if err := b.cfg.Self.holds(s); err != nil {
			return err
		}
		if have[s.Device()] {
			return errors.New("a seat that is in the book already")
		}
		t, err := s.Text()
		if err != nil {
			return err
		}
		have[s.Device()] = true
		next = append(next, &entry{Device: s.Device().String(), Made: now, Seat: t, key: s.Device()})
		added = append(added, s.Device())
	}
	if len(next) > MaxSeats {
		return fmt.Errorf("a device keeps at most %d seats, and this would make %d: the ended ones leave when they are revoked (redundanet seats revoke)", MaxSeats, len(next))
	}
	if len(added) == 0 {
		return nil
	}
	if err := b.save(next); err != nil {
		return err
	}
	b.log.Info("seats were made", "count", len(added), "seats", shorts(added))
	return nil
}

func sameBuckets(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Lend lends free seats under a name, with buckets this device keeps:
// count of them, or one when count is 0. The same name again answers the
// same seats, and changes nothing: asked then with other buckets or
// another count, or to read only, it is refused. When too few are free
// none is lent.
//
// The device is asked whether it keeps each bucket before the lending is
// written, for the sake of what is said, and again once it is written,
// for the sake of what is true: a bucket deleted in between forgot no
// lending, there being none yet, and the lending is then taken back.
// One deleted afterwards forgets it (Forget).
func (b *Book) Lend(ctx context.Context, name string, buckets []string, count int) (*Lending, error) {
	return b.lending(ctx, name, buckets, count, false)
}

// LendReadOnly is Lend for seats that read the buckets and are answered
// no change in them: for what only restores. A name that is lent to
// read, write and delete is not lent again to read only, nor the other
// way.
func (b *Book) LendReadOnly(ctx context.Context, name string, buckets []string, count int) (*Lending, error) {
	return b.lending(ctx, name, buckets, count, true)
}

func (b *Book) lending(ctx context.Context, name string, buckets []string, count int, readOnly bool) (*Lending, error) {
	out, err := b.lend(ctx, name, buckets, count, readOnly)
	if err != nil || out.Again {
		return out, err
	}
	b.mu.RLock()
	s3 := b.buckets
	b.mu.RUnlock()
	for _, bk := range out.Buckets {
		kerr := s3.Keeps(ctx, bk)
		if kerr == nil {
			continue
		}
		if berr := b.takeBack(name, out.Seats); berr != nil {
			return nil, fmt.Errorf("%s: %w. Its seats were handed to nobody, and could not be made free again (%v): redundanet seats end %s ends them", bk, kerr, berr, name)
		}
		return nil, fmt.Errorf("%s: %w. None was lent", bk, kerr)
	}
	b.log.Info("seats were lent", "count", len(out.Seats), "buckets", len(out.Buckets), "read_only", out.ReadOnly, "seats", shorts(out.Seats))
	return out, nil
}

// takeBack makes free again the seats of a lending that was written and
// whose texts were handed to nobody.
func (b *Book) takeBack(name string, seats []identity.Key) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	mine := map[identity.Key]bool{}
	for _, k := range seats {
		mine[k] = true
	}
	next := b.copyAll()
	for _, e := range next {
		if e.Name == name && e.state() == Lent && mine[e.key] {
			e.Name, e.Buckets, e.ReadOnly, e.Lent = "", nil, false, time.Time{}
		}
	}
	return b.save(next)
}

// lend is Lend up to the lending being written.
func (b *Book) lend(ctx context.Context, name string, buckets []string, count int, readOnly bool) (*Lending, error) {
	if !lendName.MatchString(name) {
		return nil, errors.New(badName)
	}
	if count < 0 || count > MaxSeats {
		return nil, errors.New("--count is a number of seats")
	}
	buckets, err := cleanBuckets(buckets)
	if err != nil {
		return nil, err
	}
	// The name as it is lent now, if it is: the same seats, and nothing
	// changes.
	again := func() (*Lending, error) {
		out := &Lending{Name: name, Buckets: buckets, ReadOnly: readOnly, Again: true}
		for _, e := range b.seats {
			if e.Name != name || e.state() != Lent {
				continue
			}
			if e.Issuer != nil {
				return nil, fmt.Errorf("%s is lent already, to an issuer that signs its seats. A lending is not changed: lend under another name, and end this one when its seats are no longer used", name)
			}
			if e.ReadOnly != readOnly {
				if e.ReadOnly {
					return nil, fmt.Errorf("%s is lent already, to read only. A lending is not changed: lend under another name, and end this one when its seats are no longer used", name)
				}
				return nil, fmt.Errorf("%s is lent already, to read, write and delete. A lending is not changed: lend under another name with --read-only, and end this one when its seats are no longer used", name)
			}
			if len(e.Buckets) == 0 {
				return nil, fmt.Errorf("%s is lent already, and the bucket it was lent with was deleted. A lending is not changed: lend under another name, and end this one", name)
			}
			if !sameBuckets(e.Buckets, buckets) {
				return nil, fmt.Errorf("%s is lent already, with other buckets (%s). A lending is not changed: lend under another name, and end this one when its seats are no longer used", name, strings.Join(e.Buckets, ", "))
			}
			out.Seats = append(out.Seats, e.key)
			out.Texts = append(out.Texts, e.Seat)
		}
		if len(out.Seats) == 0 {
			return nil, nil
		}
		if count != 0 && count != len(out.Seats) {
			return nil, fmt.Errorf("%s is lent already, and its seats are %d. A lending is not changed: lend the others under another name", name, len(out.Seats))
		}
		return out, nil
	}
	b.mu.RLock()
	unread, s3 := b.unread, b.buckets
	var out *Lending
	if unread == "" {
		out, err = again()
	}
	b.mu.RUnlock()
	if unread != "" {
		return nil, errors.New(unread)
	}
	if out != nil || err != nil {
		return out, err
	}

	// A new lending. What may take a while is asked outside the lock,
	// under which the interface asks whether a seat is lent. count
	// stays what was asked, for the same name lent meanwhile.
	want := count
	if want == 0 {
		want = 1
	}
	if b.cfg.Guard != nil {
		if err := b.cfg.Guard(); err != nil {
			return nil, err
		}
	}
	if readOnly && b.cfg.GuardReadOnly != nil {
		if err := b.cfg.GuardReadOnly(); err != nil {
			return nil, err
		}
	}
	if s3 == nil {
		return nil, errors.New("this device has no S3 interface, and so keeps no bucket to lend a seat with")
	}
	for _, bk := range buckets {
		if err := s3.Keeps(ctx, bk); err != nil {
			return nil, fmt.Errorf("%s: %w", bk, err)
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unread != "" {
		return nil, errors.New(b.unread)
	}
	// The same command may have run beside this one.
	if out, err := again(); out != nil || err != nil {
		return out, err
	}
	out = &Lending{Name: name, Buckets: buckets, ReadOnly: readOnly}
	next := b.copyAll()
	now := b.cfg.Now().UTC().Truncate(time.Second)
	free := 0
	for _, e := range next {
		if e.state() != Free {
			continue
		}
		free++
		if len(out.Seats) == want {
			continue
		}
		e.Name, e.Buckets, e.ReadOnly, e.Lent = name, append([]string(nil), buckets...), readOnly, now
		out.Seats = append(out.Seats, e.key)
		out.Texts = append(out.Texts, e.Seat)
	}
	if len(out.Seats) < want {
		return nil, fmt.Errorf("seats asked for: %d, free: %d. redundanet seats make N, with the phrase, makes more. None was lent", want, free)
	}
	if err := b.save(next); err != nil {
		return nil, err
	}
	return out, nil
}

// cleanBuckets is the buckets of a lending as the book keeps them:
// each once, sorted.
func cleanBuckets(buckets []string) ([]string, error) {
	set := map[string]bool{}
	for _, bk := range buckets {
		if !bucketName.MatchString(bk) {
			return nil, errors.New("a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens")
		}
		set[bk] = true
	}
	out := make([]string, 0, len(set))
	for bk := range set {
		out = append(out, bk)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, errors.New("a seat is lent with a bucket: --bucket names it, and again for another")
	}
	return out, nil
}

// Appoint lends buckets this device keeps under a name to an issuer
// (RFC 0007): every seat the issuer signs under this appointment is
// lent with them, for as long as the seat lasts and the lending is not
// ended. The appointment was signed with the phrase, by whoever calls:
// the book holds no key that signs one, and never the issuer's own. It
// keeps the issuer's public key and the appointment's serial, which a
// lending and a revocation name.
//
// A name is lent one way or the other: one that is lent to seats is not
// lent to an issuer, nor the other way, and the same name again is
// refused, since the issuer's text was written once and is not here to
// be given again. The device is asked whether it keeps each bucket
// before and after the lending is written, as Lend asks.
func (b *Book) Appoint(ctx context.Context, name string, buckets []string, readOnly bool, ap *identity.SignedAppointment) error {
	if !lendName.MatchString(name) {
		return errors.New(badName)
	}
	buckets, err := cleanBuckets(buckets)
	if err != nil {
		return err
	}
	if ap == nil {
		return errors.New("no appointment was given")
	}
	if err := ap.Verify(); err != nil {
		return errors.New("the appointment does not verify")
	}
	a := ap.Appointment
	switch self := b.cfg.Self; {
	case a.Network != self.Network:
		return errors.New("an appointment of another network")
	case a.Member != self.Member:
		return errors.New("an appointment of another member")
	case a.Issuer == self.Device:
		return errors.New("an appointment of this device's own key")
	}
	inUse := func() error {
		for _, e := range b.seats {
			if e.key == a.Issuer {
				return errors.New("an issuer that is in the book already")
			}
			if e.Name == name && e.state() == Lent {
				return fmt.Errorf("%s is lent already. A lending is not changed, and an issuer's text is written once: appoint under another name, and end this one when its seats are no longer used", name)
			}
		}
		if len(b.seats) >= MaxSeats {
			return fmt.Errorf("a device keeps at most %d seats and issuers: the ended ones leave when they are revoked (redundanet seats revoke)", MaxSeats)
		}
		return nil
	}
	b.mu.RLock()
	unread, s3 := b.unread, b.buckets
	if unread == "" {
		err = inUse()
	}
	b.mu.RUnlock()
	if unread != "" {
		return errors.New(unread)
	}
	if err != nil {
		return err
	}
	for _, guard := range []func() error{b.cfg.Guard, b.cfg.GuardIssuer} {
		if guard != nil {
			if err := guard(); err != nil {
				return err
			}
		}
	}
	if readOnly && b.cfg.GuardReadOnly != nil {
		if err := b.cfg.GuardReadOnly(); err != nil {
			return err
		}
	}
	if s3 == nil {
		return errors.New("this device has no S3 interface, and so keeps no bucket to lend with")
	}
	for _, bk := range buckets {
		if err := s3.Keeps(ctx, bk); err != nil {
			return fmt.Errorf("%s: %w", bk, err)
		}
		// A bucket that another device can take says in the root of
		// this one which issuers it is lent to, and that has its room.
		if r, ok := s3.(roomed); ok {
			if err := r.Room(ctx, bk); err != nil {
				return fmt.Errorf("%s: %w", bk, err)
			}
		}
	}
	b.mu.Lock()
	if b.unread != "" {
		b.mu.Unlock()
		return errors.New(b.unread)
	}
	if err := inUse(); err != nil {
		b.mu.Unlock()
		return err
	}
	now := b.cfg.Now().UTC().Truncate(time.Second)
	next := append(b.copyAll(), &entry{Device: a.Issuer.String(), Made: a.IssuedAt.UTC(), Name: name, Buckets: buckets, ReadOnly: readOnly, Lent: now,
		Issuer: &appointed{Serial: a.Serial, Hours: int(a.SeatHours), Ends: a.EndsAt}, key: a.Issuer})
	if err := b.save(next); err != nil {
		b.mu.Unlock()
		return err
	}
	b.mu.Unlock()
	for _, bk := range buckets {
		kerr := s3.Keeps(ctx, bk)
		if kerr == nil {
			continue
		}
		// The issuer's text was handed to nobody yet: the entry goes as
		// if it had not been written.
		if _, berr := b.Revoked([]identity.Key{a.Issuer}); berr != nil {
			return fmt.Errorf("%s: %w. The issuer was handed to nobody, and could not be taken out of the book again (%v): redundanet seats end %s ends it", bk, kerr, berr, name)
		}
		return fmt.Errorf("%s: %w. Nothing was lent", bk, kerr)
	}
	b.log.Info("an issuer was appointed", "issuer", a.Issuer.Short(), "buckets", len(buckets), "read_only", readOnly, "seat_hours", a.SeatHours)
	return nil
}

// EndedBefore takes out of the book what the member's word that every
// seat made before a moment is ended (RFC 0007) ends: the seats whose
// certificate is older, and the issuers whose appointment is. The
// network was told with the member's signature, as it is told of a
// revocation, and what such a record ends is no seat. The questions of
// those that were lent end. It answers how many left.
func (b *Book) EndedBefore(rec *identity.SignedSeatsEnded) (int, error) {
	// The record is this device's member's, on its network, or nothing
	// leaves the book: another member's word ends none of these seats.
	if rec == nil || rec.Verify() != nil {
		return 0, errors.New("the record that ends seats does not verify")
	}
	if rec.SeatsEnded.Network != b.cfg.Self.Network || rec.SeatsEnded.Member != b.cfg.Self.Member {
		return 0, errors.New("the record that ends seats is of another member or another network")
	}
	before := rec.SeatsEnded.Before
	b.mu.RLock()
	if b.unread != "" {
		b.mu.RUnlock()
		return 0, errors.New(b.unread)
	}
	var gone []identity.Key
	for _, e := range b.seats {
		made := e.Made
		// A seat's certificate is a moment older than its entry: the
		// record goes by the certificate, so the book does too while it
		// has it.
		if e.Seat != "" {
			if s, err := Parse(e.Seat); err == nil {
				made = s.Certificate.Certificate.IssuedAt
			}
		}
		if made.Before(before) {
			gone = append(gone, e.key)
		}
	}
	b.mu.RUnlock()
	if len(gone) == 0 {
		return 0, nil
	}
	return b.Revoked(gone)
}

// End ends the seats lent under a name: from now on they are answered
// nothing, and they are never lent again. What made a device be one of
// them is dropped from the book. They wait for the phrase to be revoked.
func (b *Book) End(name string) ([]identity.Key, error) {
	if !lendName.MatchString(name) {
		return nil, errors.New(badName)
	}
	b.mu.Lock()
	if b.unread != "" {
		b.mu.Unlock()
		return nil, errors.New(b.unread)
	}
	next := b.copyAll()
	now := b.cfg.Now().UTC().Truncate(time.Second)
	var ended []identity.Key
	was := false
	for _, e := range next {
		if e.Name != name {
			continue
		}
		if e.state() == Ended {
			was = true
			continue
		}
		// An ended seat is answered nothing, to read or to change: what
		// it was lent for is no longer said.
		e.Ended, e.Seat, e.ReadOnly = now, "", false
		ended = append(ended, e.key)
	}
	if len(ended) == 0 {
		b.mu.Unlock()
		if was {
			return nil, fmt.Errorf("the seats lent to %s were ended already", name)
		}
		return nil, fmt.Errorf("no seat is lent to %s: redundanet seats lists them", name)
	}
	if err := b.save(next); err != nil {
		b.mu.Unlock()
		return nil, err
	}
	s3 := b.buckets
	b.mu.Unlock()
	// Outside the lock: the interface asks the book while it answers.
	if s3 != nil {
		s3.Unseat(ended)
	}
	b.log.Info("seats were ended", "count", len(ended), "seats", shorts(ended))
	return ended, nil
}

// EndedSeats is the seats that were ended and are not revoked yet.
func (b *Book) EndedSeats() []identity.Key {
	b.mu.RLock()
	defer b.mu.RUnlock()
	var out []identity.Key
	for _, e := range b.seats {
		if e.state() == Ended {
			out = append(out, e.key)
		}
	}
	return out
}

// Revoked takes seats out of the book: the network was told, with the
// member's signature, that their certificates are good no longer. A seat
// that was not ended leaves too, and its questions end: a revoked seat is
// no seat. It answers how many left.
func (b *Book) Revoked(seats []identity.Key) (int, error) {
	b.mu.Lock()
	if b.unread != "" {
		b.mu.Unlock()
		return 0, errors.New(b.unread)
	}
	gone := map[identity.Key]bool{}
	for _, k := range seats {
		gone[k] = true
	}
	var next []*entry
	var left, live []identity.Key
	for _, e := range b.seats {
		if !gone[e.key] {
			next = append(next, e.clone())
			continue
		}
		left = append(left, e.key)
		if e.state() == Lent {
			live = append(live, e.key)
		}
	}
	if len(left) == 0 {
		b.mu.Unlock()
		return 0, nil
	}
	if err := b.save(next); err != nil {
		b.mu.Unlock()
		return 0, err
	}
	s3 := b.buckets
	b.mu.Unlock()
	if s3 != nil && len(live) > 0 {
		s3.Unseat(live)
	}
	b.log.Info("seats were revoked, and left the book", "count", len(left), "seats", shorts(left))
	return len(left), nil
}

// Lent reports whether a seat is lent with a bucket: a seat of this book
// that is lent now, and with that bucket. It is the one place that says
// so, and it says in the same breath whether the seat was lent to read
// only: the two are one answer, so that no seat is found lent by one
// question and free to change by another. A seat that was ended, one of
// another device's book and one the file of which did not read are lent
// with nothing.
//
// It goes by the certificate of the connection the question came on,
// which the mesh verified. A seat the member signed is its own key. A
// seat that ends (RFC 0007) is its issuer's: it is lent with what the
// issuer was appointed with here, under the appointment its certificate
// carries, and with nothing when the book holds that key as a seat or
// under another appointment. Whether the seat has ended, or its issuer
// is revoked, is not asked here: that is the rule a connection is made
// by, asked again before every question (shareproto.Remote).
func (b *Book) Lent(c *identity.SignedCertificate, bucket string) (lent, readOnly bool) {
	if c == nil || !c.Seat() {
		return false, false
	}
	key, serial := c.Certificate.Device, uint64(0)
	if c.Ends() {
		key, serial = c.Certificate.Issuer, c.Appointment.Appointment.Serial
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.unread != "" {
		return false, false
	}
	for _, e := range b.seats {
		if e.key != key {
			continue
		}
		if e.state() != Lent {
			return false, false
		}
		if c.Ends() != (e.Issuer != nil) || (e.Issuer != nil && e.Issuer.Serial != serial) {
			return false, false
		}
		for _, bk := range e.Buckets {
			if bk == bucket {
				return true, e.ReadOnly
			}
		}
		return false, false
	}
	return false, false
}

// Issuers is the names that are lent now to an issuer, which signs the
// seats: how many they are is not known here.
func (b *Book) Issuers() map[string]bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := map[string]bool{}
	if b.unread != "" {
		return out
	}
	for _, e := range b.seats {
		if e.state() == Lent && e.Issuer != nil {
			out[e.Name] = true
		}
	}
	return out
}

// ReadOnly is the names seats are lent under now to read only.
func (b *Book) ReadOnly() map[string]bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := map[string]bool{}
	if b.unread != "" {
		return out
	}
	for _, e := range b.seats {
		if e.state() == Lent && e.ReadOnly {
			out[e.Name] = true
		}
	}
	return out
}

// Lendings is the seats that are lent now: by bucket, then by the name
// they were lent under.
func (b *Book) Lendings() map[string]map[string][]identity.Key {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := map[string]map[string][]identity.Key{}
	if b.unread != "" {
		return out
	}
	for _, e := range b.seats {
		if e.state() != Lent {
			continue
		}
		for _, bk := range e.Buckets {
			if out[bk] == nil {
				out[bk] = map[string][]identity.Key{}
			}
			out[bk][e.Name] = append(out[bk][e.Name], e.key)
		}
	}
	return out
}

// Forget is for a bucket of this device that is being deleted, and is
// asked before it is: no seat is lent with it any longer. A bucket made
// again under the name is another bucket. It answers the seats that were
// lent with it. An error is a book that could not be written, and
// nothing is forgotten then, or one that does not read: such a book
// lends nothing while it does not read, and may lend the bucket once it
// is mended. The bucket is not deleted then (Config.Removing in
// internal/s3), so no lending outlives the bucket it names.
func (b *Book) Forget(bucket string) ([]identity.Key, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unread != "" {
		return nil, errors.New(b.unread)
	}
	next := b.copyAll()
	var with []identity.Key
	for _, e := range next {
		if e.state() != Lent {
			continue
		}
		for i, bk := range e.Buckets {
			if bk == bucket {
				e.Buckets = append(e.Buckets[:i], e.Buckets[i+1:]...)
				with = append(with, e.key)
				break
			}
		}
	}
	if len(with) == 0 {
		return nil, nil
	}
	if err := b.save(next); err != nil {
		return nil, fmt.Errorf("the book of seats could not be written: %w", err)
	}
	b.log.Info("a bucket that seats were lent with is being deleted, and is lent with no longer", "seats", len(with))
	return with, nil
}
