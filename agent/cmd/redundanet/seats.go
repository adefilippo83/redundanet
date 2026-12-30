package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// ---- seats | seats make N | lend NAME | appoint NAME | end NAME | revoke | show ----
//
// A seat (RFC 0005) is an identity of the member made ahead for a device
// that will come later: a device key, a certificate whose one role is
// `seat`, and the key of this device, which keeps its buckets. It holds
// no key of the member.
//
// A seat is made with the phrase and with nothing else, and it is ended
// for good with the phrase and with nothing else: `make` and `revoke` ask
// for it, and it stays in this process. In between, `lend` and `end`
// need no phrase. The running agent keeps the book; these commands change
// it through the agent, which is the book's one writer.
//
// An issuer (RFC 0007) is a key the member appoints to sign seats that
// end: `appoint` asks for the phrase, makes the key, signs the
// appointment and lends buckets to every seat the issuer signs. The
// issuer's text goes to the output of `appoint`, once, and the device
// keeps nothing of it but the public key.
//
// The text of a seat goes to the output of `lend` and to nothing else:
// never to an argument, and never to a log. `show` reads texts and says
// which seats they are, and prints nothing of them.

// seatsOut and seatsErr are where the commands write; a test's are its
// own.
var (
	seatsOut io.Writer = os.Stdout
	seatsErr io.Writer = os.Stderr
	// seatsOnTerminal says whether the output of `lend` is a terminal,
	// where a seat's text is shown to whoever looks.
	seatsOnTerminal = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }
)

func runSeats(args []string) error {
	const subs = "make, lend, appoint, end, revoke, show; and none, for the list"
	sub := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(strings.TrimSpace("seats "+sub), flag.ContinueOnError)
	dir, network := commonFlags(fs)
	var buckets words
	fs.Var(&buckets, "bucket", "lend, appoint: a `bucket` of this device the seats are lent with, and the flag again for another")
	count := fs.Int("count", 0, "lend: how many seats under the name (default 1)")
	out := fs.String("out", "", "lend, appoint: write the seats, or the issuer, to this `file`, for its owner alone, and not to the output")
	readOnly := fs.Bool("read-only", false, "lend, appoint: the seats read the buckets and change nothing in them: for what only restores")
	hours := fs.Int("hours", seat.DefaultSeatHours, "appoint: how many hours a seat the issuer signs lasts, 1 to 168; a device asks for another at half of them")
	days := fs.Int("days", 0, "appoint: the issuer signs nothing after this many `days` (default: it signs until it is revoked)")
	yes := fs.Bool("yes", false, "appoint: do not ask before appointing while some storage devices run a version that refuses a seat that ends")
	madeBefore := fs.String("made-before", "", "revoke: end every seat and every issuer of the member made before this `moment` with one record, the ones that are lent too: now, or a time such as 2026-12-29T10:00:00Z")
	seatFile := fs.String("seat-file", "", "revoke: revoke the seats in this `file`, a seat's text on a line each, and not the ones that were ended here: for the seats of a keeping device that is lost; show: read the seats from this file and not from the input")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if sub != "lend" && sub != "appoint" && (len(buckets) != 0 || *out != "" || *readOnly) {
		return errors.New("--bucket, --out and --read-only are for seats lend and seats appoint")
	}
	if sub != "lend" && *count != 0 {
		return errors.New("--count is for seats lend: an issuer signs a seat for each device that asks")
	}
	if sub != "appoint" && (*hours != seat.DefaultSeatHours || *days != 0 || *yes) {
		return errors.New("--hours, --days and --yes are for seats appoint")
	}
	if sub != "revoke" && *madeBefore != "" {
		return errors.New("--made-before is for seats revoke")
	}
	if sub != "revoke" && sub != "show" && *seatFile != "" {
		return errors.New("--seat-file is for seats revoke and seats show")
	}
	switch sub {
	case "", "make", "lend", "appoint", "end", "revoke", "show":
	default:
		return fmt.Errorf("seats: unknown subcommand %q: %s", sub, subs)
	}
	// show before anything of this device is read: it asks no agent and
	// needs no data directory, so it runs where there is no device.
	if sub == "show" {
		if len(pos) != 0 {
			return errors.New("seats show: a seat is read from the input or from --seat-file, never from the command line: a command line is seen by others")
		}
		return seatsShow(*seatFile)
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	// make and revoke wait for the phrase to be typed, and revoke each
	// seat in turn: they bound each thing they ask of the agent, and not
	// the whole (seatsAsk).
	if sub == "make" {
		n, err := strconv.Atoi(arg(pos, 0))
		if len(pos) != 1 || err != nil || n < 1 || n > seat.MaxSeats {
			return fmt.Errorf("usage: seats make N, for N free seats (1 to %d); it asks for the phrase", seat.MaxSeats)
		}
		return seatsMake(c, n)
	}
	if sub == "revoke" {
		if len(pos) != 0 || (*seatFile != "" && *madeBefore != "") {
			return errors.New("usage: seats revoke [--seat-file FILE | --made-before MOMENT]; it asks for the phrase")
		}
		if *madeBefore != "" {
			return seatsRevokeBefore(c, *madeBefore)
		}
		return seatsRevoke(c, *seatFile)
	}
	if sub == "appoint" {
		if len(pos) != 1 || len(buckets) == 0 {
			return errors.New("usage: seats appoint NAME --bucket BUCKET [--bucket BUCKET] [--read-only] [--hours 24] [--days N] [--out FILE]; it asks for the phrase")
		}
		d, err := dataDir(*dir)
		if err != nil {
			return err
		}
		return seatsAppoint(c, d, *network, pos[0], buckets, *readOnly, *hours, *days, *out, *yes)
	}
	ctx, cancel := seatsAsk()
	defer cancel()
	switch sub {
	case "":
		if len(pos) != 0 {
			return errors.New("usage: seats")
		}
		return seatsList(ctx, c)
	case "lend":
		if len(pos) != 1 || len(buckets) == 0 || *count < 0 {
			return errors.New("usage: seats lend NAME --bucket BUCKET [--bucket BUCKET] [--count N] [--read-only] [--out FILE]")
		}
		return seatsLend(ctx, c, pos[0], buckets, *count, *readOnly, *out)
	case "end":
		if len(pos) != 1 {
			return errors.New("usage: seats end NAME")
		}
		return seatsEnd(ctx, c, pos[0])
	}
	return fmt.Errorf("seats: unknown subcommand %q: %s", sub, subs)
}

// seatsAsk bounds one thing asked of the running agent. A command that
// waits for the phrase to be typed asks before and after, each under a
// bound of its own: the time somebody takes to fetch twelve words is
// not the agent's.
func seatsAsk() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// seatsBook is the book as the running agent has it. A book that does
// not read is an error to every command.
func seatsBook(ctx context.Context, c *api.Client) (*api.SeatsList, error) {
	list, err := c.Seats(ctx)
	if err != nil {
		return nil, err
	}
	if list.Error != "" {
		return nil, fmt.Errorf("the book of seats did not read, so no seat is lent and none is changed: %s", list.Error)
	}
	return list, nil
}

func seatsCount(list *api.SeatsList) (free, lent, ended int) {
	for _, s := range list.Seats {
		if s.Issuer {
			continue
		}
		switch s.State {
		case seat.Free:
			free++
		case seat.Lent:
			lent++
		case seat.Ended:
			ended++
		}
	}
	return
}

func seatsList(ctx context.Context, c *api.Client) error {
	list, err := seatsBook(ctx, c)
	if err != nil {
		return err
	}
	if len(list.Seats) == 0 {
		fmt.Fprintln(seatsOut, "no seats: redundanet seats make N makes them, with the phrase, and redundanet seats appoint NAME appoints an issuer that signs seats that end")
		return nil
	}
	free, lent, ended := seatsCount(list)
	issuers, issuersEnded := 0, 0
	for _, s := range list.Seats {
		if s.Issuer {
			issuers++
			if s.State == seat.Ended {
				issuersEnded++
			}
		}
	}
	head := fmt.Sprintf("seats: %d (%d free, %d lent, %d ended)", len(list.Seats)-issuers, free, lent, ended)
	if issuers > 0 {
		head += fmt.Sprintf("; issuers: %d (%d lent, %d ended)", issuers, issuers-issuersEnded, issuersEnded)
	}
	fmt.Fprintln(seatsOut, head)
	for _, s := range list.Seats {
		line := fmt.Sprintf("  %-10s %-6s", short(s.Device), s.State)
		if s.Issuer {
			line = fmt.Sprintf("  %-10s %-6s", short(s.Device), "issuer")
		}
		switch {
		case s.Issuer && s.State == seat.Ended:
			line += fmt.Sprintf(" was lent to %s, ended %s", s.Name, when(s.Ended))
		case s.Issuer:
			line += fmt.Sprintf(" lent to %s since %s, with %s, signs seats of %s", s.Name, when(s.Lent), seatsBuckets(s.Buckets), seatHours(s.Hours))
			if s.ReadOnly {
				line += ", to read only"
			}
			// Its public key whole: it is what a device is told with
			// --issuer, and no secret.
			line += "\n             --issuer " + s.Device
		case s.State == seat.Free:
			line += fmt.Sprintf(" made %s", when(s.Made))
		case s.State == seat.Lent:
			line += fmt.Sprintf(" to %s since %s, with %s", s.Name, when(s.Lent), seatsBuckets(s.Buckets))
			if s.ReadOnly {
				line += ", to read only"
			}
		case s.State == seat.Ended:
			line += fmt.Sprintf(" was lent to %s, ended %s", s.Name, when(s.Ended))
		}
		fmt.Fprintln(seatsOut, line)
	}
	if ended > 0 {
		fmt.Fprintln(seatsOut, "An ended seat is answered nothing and can still store until it is revoked: redundanet seats revoke, with the phrase.")
	}
	if issuersEnded > 0 {
		fmt.Fprintln(seatsOut, "An ended issuer's seats are answered nothing, and it can still sign seats that store until it is revoked: redundanet seats revoke, with the phrase.")
	}
	return nil
}

func seatsBuckets(b []string) string {
	if len(b) == 0 {
		return "no bucket (the one it was lent with was deleted)"
	}
	return strings.Join(b, ", ")
}

// seatsSelf is this device as the running agent says it, for what the
// phrase is held to and for what a seat is made of.
type seatsSelf struct {
	network string
	member  identity.Key
	device  identity.Key
}

func seatsDevice(ctx context.Context, c *api.Client) (*seatsSelf, error) {
	snap, err := c.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("the agent did not answer: %w", err)
	}
	member, err := identity.ParseKey(snap.Member)
	if err != nil {
		return nil, errors.New("this device has no identity yet")
	}
	device, err := identity.ParseKey(snap.Device)
	if err != nil {
		return nil, errors.New("this device has no identity yet")
	}
	return &seatsSelf{network: snap.Network, member: member, device: device}, nil
}

// seatsPhrase asks for the phrase and holds it to this device's member:
// the seats of another member would be nothing here, and a revocation
// another member signed revokes nothing.
func seatsPhrase(self *seatsSelf) (identity.Seed, error) {
	seed, err := readPhrase()
	if err != nil {
		return identity.Seed{}, err
	}
	if of := seed.MemberKey(); of != self.member {
		seed.Zero()
		return identity.Seed{}, fmt.Errorf("these twelve words are the phrase of member %s, and this device belongs to member %s: nothing was done", of.Short(), self.member.Short())
	}
	return seed, nil
}

// seatsMake makes seats until n are free, and, with the phrase there,
// revokes the ones that were ended.
func seatsMake(c *api.Client, n int) error {
	ctx, cancel := seatsAsk()
	list, err := seatsBook(ctx, c)
	var self *seatsSelf
	if err == nil {
		self, err = seatsDevice(ctx, c)
	}
	cancel()
	if err != nil {
		return err
	}
	free, _, ended := seatsCount(list)
	need := n - free
	if need <= 0 && ended == 0 {
		fmt.Fprintf(seatsErr, "%d free already; none was made\n", free)
		return nil
	}
	if need > 0 && len(list.Seats)+need > seat.MaxSeats {
		return fmt.Errorf("a device keeps at most %d seats, and it has %d: the ended ones leave when they are revoked (redundanet seats revoke)", seat.MaxSeats, len(list.Seats))
	}
	if err := seatsRoom(list, ended); err != nil {
		return err
	}
	seed, err := seatsPhrase(self)
	if err != nil {
		return err
	}
	defer seed.Zero()
	if need > 0 {
		texts := make([]string, 0, need)
		serial, now := restoreSerial(), time.Now()
		for i := 0; i < need; i++ {
			s, err := seat.Make(seed, self.network, self.device, serial+uint64(i), now)
			if err != nil {
				return err
			}
			t, err := s.Text()
			if err != nil {
				return err
			}
			texts = append(texts, t)
		}
		ctx, cancel := seatsAsk()
		err := c.SeatsAdd(ctx, texts)
		cancel()
		if err != nil {
			return err
		}
		fmt.Fprintf(seatsErr, "seats made: %d; free now: %d\n", need, free+need)
	} else {
		fmt.Fprintf(seatsErr, "%d free already; none was made\n", free)
	}
	if ended == 0 {
		return nil
	}
	return seatsRevokeEnded(c, seed, self, seatsEndedKeys(list), true)
}

// revocationsKept is how many revocations of one member `seats revoke`
// leaves room for: a device keeps a bounded number of them, and a lost
// laptop or storage node has to be revoked whatever was done with seats.
const revocationsKept = 32

// seatsRoom refuses to revoke seats that do not fit in the revocations
// a device keeps of one member, less the room kept for devices, and
// names the one record that ends them all. It is asked before the
// phrase is.
func seatsRoom(list *api.SeatsList, n int) error {
	if list == nil || list.RevocationsMost == 0 {
		return nil
	}
	if room := list.RevocationsMost - revocationsKept - list.Revocations; n > room {
		if room < 0 {
			room = 0
		}
		return fmt.Errorf("there are %d to revoke and room for %d: a device keeps at most %d revocations of one member, this one keeps %d, and %d are kept for a laptop or a storage node that is lost. None was revoked. redundanet seats revoke --made-before now ends every seat and every issuer of the member made before now with one record that is not one of them, the ones that are lent too",
			n, room, list.RevocationsMost, list.Revocations, revocationsKept)
	}
	return nil
}

// revokee is what one revocation names: a seat by its key and every
// certificate of it, or an issuer (RFC 0007) by its key and the serial
// of its appointment, which ends every seat it signed.
type revokee struct {
	key    identity.Key
	serial uint64
}

func seatsEndedKeys(list *api.SeatsList) []revokee {
	var out []revokee
	for _, s := range list.Seats {
		if s.State != seat.Ended {
			continue
		}
		if k, err := identity.ParseKey(s.Device); err == nil {
			r := revokee{key: k}
			if s.Issuer {
				r.serial = s.Serial
			}
			out = append(out, r)
		}
	}
	return out
}

func seatsLend(ctx context.Context, c *api.Client, name string, buckets []string, count int, readOnly bool, out string) error {
	lend := c.SeatsLend
	if readOnly {
		lend = c.SeatsLendReadOnly
	}
	l, err := lend(ctx, name, buckets, count)
	if err != nil {
		return err
	}
	if len(l.Texts) == 0 || len(l.Texts) != len(l.Seats) {
		return errors.New("the agent answered no seat")
	}
	if out != "" {
		// A file for its owner alone, whatever the shell would have
		// made of one, and plain bytes, whatever a shell writes.
		if err := seatsWrite(out, l.Texts); err != nil {
			return fmt.Errorf("the seats are lent and were not written to %s (%w): the same command again gives the same seats", out, err)
		}
	} else {
		// The seats, a line each, and nothing else on this output.
		for _, t := range l.Texts {
			fmt.Fprintln(seatsOut, t)
		}
	}
	shorts := make([]string, len(l.Seats))
	for i, k := range l.Seats {
		shorts[i] = short(k)
	}
	with := strings.Join(l.Buckets, ", ")
	if readOnly {
		with += ", to read only"
	}
	if l.Again {
		fmt.Fprintf(seatsErr, "%s is lent already: these are its seats, %d (%s), with %s. Nothing changed.\n", name, len(l.Seats), strings.Join(shorts, " "), with)
	} else {
		fmt.Fprintf(seatsErr, "seats lent to %s: %d (%s), with %s.\n", name, len(l.Seats), strings.Join(shorts, " "), with)
	}
	if readOnly {
		fmt.Fprintln(seatsErr, "Each line is a seat: whoever holds it reads those buckets, and changes nothing in them, until redundanet seats end "+name+".")
	} else {
		fmt.Fprintln(seatsErr, "Each line is a seat: whoever holds it reads, writes and deletes in those buckets until redundanet seats end "+name+".")
	}
	if out == "" && seatsOnTerminal() {
		fmt.Fprintln(seatsErr, "note: the seats were shown on this terminal. Written to a file, they are not: redundanet seats lend "+name+" ... --out FILE gives the same seats again.")
	}
	return nil
}

// seatsWrite writes seats to a file, a line each, for the file's owner
// alone: a file that was there is written over, and is the owner's alone
// afterwards too.
func seatsWrite(path string, texts []string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	// A file that was there keeps the mode it had. Windows has no such
	// mode to set, and says so: a file there is its maker's by where it
	// is.
	if err := f.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		_ = f.Close()
		return err
	}
	_, err = f.WriteString(strings.Join(texts, "\n") + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func seatsEnd(ctx context.Context, c *api.Client, name string) error {
	// Whether the name is an issuer's, for what is said afterwards.
	hours := 0
	if list, err := c.Seats(ctx); err == nil {
		for _, s := range list.Seats {
			if s.Issuer && s.Name == name && s.State == seat.Lent {
				hours = s.Hours
			}
		}
	}
	e, err := c.SeatsEnd(ctx, name)
	if err != nil {
		return err
	}
	if e.Warning != "" {
		defer fmt.Fprintf(seatsErr, "note: %s.\n", e.Warning)
	}
	if hours > 0 {
		fmt.Fprintf(seatsErr, "the issuer lent to %s was ended. The seats it signed, and the ones it signs from now on, are answered nothing by this device, and it is never lent again.\n", name)
		fmt.Fprintf(seatsErr, "Until it is revoked it can still sign seats, and a storage server still takes what they store, each for at most %s: redundanet seats revoke, with the phrase, ends them all at once.\n", seatHours(hours))
		return nil
	}
	fmt.Fprintf(seatsErr, "seats lent to %s that were ended: %d. They are answered nothing from now on, and are never lent again.\n", name, len(e.Seats))
	fmt.Fprintln(seatsErr, "Until they are revoked their certificates are good, and a storage server still takes what they store: redundanet seats revoke, with the phrase.")
	return nil
}

// seatsRevoke revokes the seats that were ended, or the seats of a file.
// The seats of a file need no book: a file kept elsewhere is what is
// left of the seats when the book does not read, or is lost.
func seatsRevoke(c *api.Client, file string) error {
	ctx, cancel := seatsAsk()
	defer cancel()
	self, err := seatsDevice(ctx, c)
	if err != nil {
		return err
	}
	var keys []revokee
	var list *api.SeatsList
	if file == "" {
		if list, err = seatsBook(ctx, c); err != nil {
			return err
		}
		if keys = seatsEndedKeys(list); len(keys) == 0 {
			fmt.Fprintln(seatsErr, "no seat was ended, so there is none to revoke: redundanet seats end NAME ends the seats lent to a name")
			return nil
		}
	} else {
		// The count of revocations is asked of a book that may not
		// read: the seats of a file need none.
		list, _ = c.Seats(ctx)
		raw, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("the seat file does not read: %w", err)
		}
		seats, err := seat.ParseAll(raw)
		for i := range raw {
			raw[i] = 0
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if len(seats) == 0 {
			return fmt.Errorf("%s holds no seat", file)
		}
		for i, s := range seats {
			switch {
			case s.Network() != self.network:
				return fmt.Errorf("%s: seat %d is of another network; none was revoked", file, i+1)
			case s.Member() != self.member:
				return fmt.Errorf("%s: seat %d is of another member; none was revoked", file, i+1)
			}
			keys = append(keys, revokee{key: s.Device()})
		}
	}
	if err := seatsRoom(list, len(keys)); err != nil {
		return err
	}
	seed, err := seatsPhrase(self)
	if err != nil {
		return err
	}
	defer seed.Zero()
	return seatsRevokeEnded(c, seed, self, keys, file == "")
}

// seatsRevokeEnded signs a revocation for each seat and hands it to the
// running agent, which applies it and sends it to every storage server
// and hub, as `device revoke` does. A seat leaves the book when its
// revocation reached a hub, which tells every device that connects, or
// every storage server; one whose revocation got no further than this
// device stays ended, to be revoked again. The book is told of each seat
// as it is revoked, so that a command that is stopped, or that a silent
// server keeps long, loses nothing of what it did. inBook is false for
// the seats of a file, which the book may not hold and need not read
// for.
func seatsRevokeEnded(c *api.Client, seed identity.Seed, self *seatsSelf, keys []revokee, inBook bool) error {
	done, waits, untold := 0, 0, 0
	why, last := "", api.RevokeReport{}
	for _, kr := range keys {
		k := kr.key
		// Every certificate of the seat's key: the key is the seat's
		// alone. An issuer is named with the serial of its appointment:
		// one revocation, however many seats it signed.
		rv, err := identity.Revoke(seed, identity.Revocation{Network: self.network, Device: k, Serial: kr.serial})
		if err != nil {
			return err
		}
		ctx, cancel := seatsAsk()
		rep, err := c.Revoke(ctx, rv)
		cancel()
		switch {
		case err != nil:
			waits++
			why = err.Error()
			if strings.Contains(why, membership.ErrTooManyRevocations.Error()) {
				// No later seat fares better.
				return fmt.Errorf("seats revoked: %d, and no more can be: a device keeps at most %d revocations of one member, and this member has them. Its seats that were ended stay ended, and are answered nothing by this device; no further seat and no device of the member is revoked this way", done, membership.MaxRevocations)
			}
			continue
		case rep.Hubs > 0 || (rep.ServersTotal > 0 && rep.Servers == rep.ServersTotal):
			done++
			last = rep
		default:
			waits++
			why = fmt.Sprintf("it reached %d of %d storage servers and no hub", rep.Servers, rep.ServersTotal)
			continue
		}
		ctx, cancel = seatsAsk()
		err = c.SeatsRevoked(ctx, []string{k.String()})
		cancel()
		if err != nil && inBook {
			return fmt.Errorf("seats revoked on the network: %d, and the book could not be told of the last: %w", done, err)
		}
		if err != nil {
			untold++
		}
	}
	if done > 0 {
		what := "seats"
		for _, kr := range keys {
			if kr.serial != 0 {
				// An issuer among them: every seat it signed goes with it.
				what = "seats and issuers"
			}
		}
		fmt.Fprintf(seatsErr, "%s revoked: %d. The storage servers and the hubs refuse them from now on, and they left the list\n", what, done)
		if untold > 0 {
			fmt.Fprintf(seatsErr, "The book of seats was not told of %d of them: it does not read, or does not hold them. They are revoked all the same.\n", untold)
		}
		if last.OfMemberMost > 0 {
			fmt.Fprintf(seatsErr, "Revocations of this member that this device keeps: %d, of the %d a device keeps at most. Each seat, each issuer with every seat it signed, and each device that is revoked is one, for good.\n", last.OfMember, last.OfMemberMost)
			if last.OfMemberMost-last.OfMember < last.OfMemberMost/8 {
				fmt.Fprintln(seatsErr, "Few are left. When there is none, no seat and no device of the member is revoked this way: keep them for a device that is lost.")
			}
		}
	}
	if waits > 0 {
		return fmt.Errorf("seats not revoked on the network: %d (%s). They stay ended, and redundanet seats revoke tries again", waits, why)
	}
	return nil
}

// seatsRead is the first release whose agent reads an object a seat wrote
// (version 2 of the descriptor, RFC 0005 step 3).
const seatsRead = "3.0.83"

// seatsShowMax bounds what `seats show` reads: the most seats a device
// keeps, each a text of at most a couple of thousand bytes.
const seatsShowMax = 4 << 20

// seatsShow says which seats a file or the input holds: a line for each,
// in the order they were read, that begins with the key of the device the
// seat is, as `identity show` gives it on the device that took the seat.
// So whoever holds seats for devices that come and go, such as the pods
// of a cluster, tells which seat a device runs on and which is free
// without a list of its own. It takes no seat, asks no agent and reads
// no data directory. Nothing of a text is printed, and an error names a
// line by its number.
func seatsShow(file string) error {
	var (
		raw []byte
		err error
	)
	if file != "" {
		f, oerr := os.Open(file)
		if oerr != nil {
			return fmt.Errorf("the seat file does not read: %w", oerr)
		}
		raw, err = io.ReadAll(io.LimitReader(f, seatsShowMax+1))
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("the seat file does not read: %w", err)
		}
	} else if raw, err = io.ReadAll(io.LimitReader(stdin, seatsShowMax+1)); err != nil {
		return err
	}
	zero := func() {
		for i := range raw {
			raw[i] = 0
		}
	}
	if len(raw) > seatsShowMax {
		zero()
		return fmt.Errorf("more than %d bytes were given, and that is no file of seats", seatsShowMax)
	}
	// An issuer's file is read too: its public key is what a device is
	// told with --issuer.
	if bytes.Contains(raw, []byte("rn3:issuer:")) {
		is, err := seat.ParseOneIssuer(raw)
		zero()
		if err != nil {
			return err
		}
		a := is.Appointment.Appointment
		fmt.Fprintf(seatsOut, "%s  network %s  issuer, kept by %s, signs seats of %s", is.Key(), a.Network, is.Keeper, seatHours(a.SeatHours))
		if !a.EndsAt.IsZero() {
			fmt.Fprintf(seatsOut, " until %s", a.EndsAt.UTC().Format(time.RFC3339))
		}
		fmt.Fprintln(seatsOut)
		return nil
	}
	seats, err := seat.ParseAll(raw)
	zero()
	if err != nil {
		return err
	}
	if len(seats) == 0 {
		return errors.New("no seat was given: a seat is one line, as redundanet seats lend prints it")
	}
	for _, s := range seats {
		fmt.Fprintf(seatsOut, "%s  network %s  made by %s\n", s.Device(), s.Network(), s.Keeper)
	}
	return nil
}

// readOnlyRead is the first release whose agent reads a book of seats in
// which a lending only reads (version 2 of seats.json). An agent before
// it does not read such a book, and then lends nothing and answers no
// seat, whatever the seat was lent for.
const readOnlyRead = "3.0.86"

// seatsGuard refuses to lend a seat on a device that keeps, beside its
// agent, an earlier agent that does not read what a seat writes: a way
// back to it would leave this device unable to read what its seats
// stored. The updater keeps one earlier binary, as NAME.old, and says
// nothing of which it is, so that binary is asked.
func seatsGuard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	return earlierGuard(exe, ask, seatsRead,
		"A device put back to an agent before %s does not read what its seats stored, so no seat is lent beside one it does not know",
		"A device put back to it would not read what its seats stored, so no seat is lent")
}

// readOnlyGuard refuses to lend a seat to read only beside an earlier
// agent that does not read a book with such a lending in it: the updater
// goes back to that agent by itself when a new one does not start well,
// and every seat of this device would then be answered nothing until
// the lending was ended.
func readOnlyGuard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	return earlierGuard(exe, ask, readOnlyRead,
		"A device put back to an agent before %s does not read the book of seats while a lending in it only reads, and answers no seat at all then, so no seat is lent to read only beside one it does not know",
		"A device put back to it would not read the book of seats while a lending in it only reads, and would answer no seat at all, so no seat is lent to read only")
}

// issuerRead is the first release whose agent reads a book of seats that
// holds an issuer (version 3 of seats.json, RFC 0007), and knows a seat
// that an issuer signed. An agent before it does not read such a book,
// and then lends nothing and answers no seat.
const issuerRead = "3.0.96"

// issuerGuard refuses to appoint an issuer beside an earlier agent that
// does not read a book with one in it: the updater goes back to that
// agent by itself when a new one does not start well, and every seat of
// this device would then be answered nothing until the issuer's lending
// was ended and revoked.
func issuerGuard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	return earlierGuard(exe, ask, issuerRead,
		"A device put back to an agent before %s does not read the book of seats while it holds an issuer, and answers no seat at all then, so no issuer is appointed beside one it does not know",
		"A device put back to it would not read the book of seats while it holds an issuer, and would answer no seat at all, so no issuer is appointed")
}

// standbyGuard refuses to give a bucket a number, to stand by for one
// and to take one beside an earlier agent: its root would carry who
// keeps the bucket in records such an agent does not know, which it
// drops at its next fold, and it would answer for a bucket without
// reading the roots first, as if no device stood by (RFC 0007).
func standbyGuard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	return earlierGuard(exe, ask, issuerRead,
		"A device put back to an agent before %s does not know a bucket that several devices can keep, and would answer for it without looking whether another device took it, so no device stands by beside one it does not know",
		"A device put back to it would not know a bucket that several devices can keep, and would answer for it without looking whether another device took it, so no device stands by")
}

// earlierGuard is the two guards: no is said beside an earlier agent
// that is before the release first, and beside one that does not say
// which it is.
func earlierGuard(exe string, ask func(ctx context.Context, exe string) (string, error), first, unknown, before string) error {
	old := exe + ".old"
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one could not be looked at (%w), and no seat is lent beside one this device does not know", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := ask(ctx, old)
	const out = "Once this device has run this version for as long as you would want to go back from it, remove that file and lend again"
	if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one, %s, did not say its version (%w). "+unknown+". %s", old, err, first, out)
	}
	if v == "dev" || !release.Less(v, first) {
		return nil
	}
	return fmt.Errorf("the earlier agent kept beside this one, %s, is %s, which is before %s. "+before+". %s", old, v, first, out)
}
