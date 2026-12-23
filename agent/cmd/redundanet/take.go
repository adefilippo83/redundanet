package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// A device takes a seat (RFC 0005): the seat becomes the device's
// identity. The seat was made ahead by a device of the member and lent,
// and holds no key of the member, so nothing is typed and nothing is
// signed here. A seat's text comes from the input or from a file, never
// from the command line, and nothing of it is printed or logged.

// seatTextMax bounds what is read as a seat: a text is a few hundred
// bytes.
const seatTextMax = 64 << 10

// oneSeat reads the seat a device is to take: one, and no more. A file
// of several is the output of `seats lend --count`, which is for as many
// devices: a device that took the first of them would share it with the
// next device that did.
func oneSeat(raw []byte) (*seat.Seat, error) {
	seats, err := seat.ParseAll(raw)
	for i := range raw {
		raw[i] = 0
	}
	switch {
	case err != nil:
		return nil, err
	case len(seats) == 0:
		return nil, errors.New("no seat was given: a seat is one line, as redundanet seats lend prints it")
	case len(seats) > 1:
		return nil, fmt.Errorf("%d seats were given, and a device takes one: each device is given a seat of its own", len(seats))
	}
	return seats[0], nil
}

// takeSeat makes a seat the identity of a device that has none. It
// writes over no identity, and takes no seat of another network than
// the one the device is on.
func takeSeat(d, network string, s *seat.Seat) (*identity.State, error) {
	path := identityPath(d)
	if _, err := os.Stat(path); err == nil {
		return nil, hasIdentity(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.Network() != network {
		return nil, fmt.Errorf("the seat is of network %q, and this device is on network %q", s.Network(), network)
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	// The keeper first: an identity that is a seat's is never there
	// without the device that made it.
	if err := seat.SaveKeeper(d, s); err != nil {
		return nil, err
	}
	st := s.State()
	if err := identity.Save(path, st, nil); err != nil {
		_ = os.Remove(seat.KeeperFile(d))
		return nil, err
	}
	return st, nil
}

// identityTake is `redundanet identity take`.
func identityTake(args []string) error {
	fs := flag.NewFlagSet("identity take", flag.ContinueOnError)
	dir, network := commonFlags(fs)
	file := fs.String("seat-file", "", "read the seat from this `file` and not from the input")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("identity take: a seat is read from the input or from --seat-file, never from the command line: a command line is seen by others")
	}
	if *network == "" {
		return errors.New("--network is required")
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	// Before the seat is read: a device that has its identity is told
	// so, whatever it was handed.
	if _, err := os.Stat(identityPath(d)); err == nil {
		return hasIdentity(identityPath(d))
	}
	var raw []byte
	if *file != "" {
		f, err := os.Open(*file)
		if err != nil {
			return fmt.Errorf("the seat file does not read: %w", err)
		}
		raw, err = io.ReadAll(io.LimitReader(f, seatTextMax))
		_ = f.Close()
		if err != nil {
			return fmt.Errorf("the seat file does not read: %w", err)
		}
	} else if raw, err = io.ReadAll(io.LimitReader(stdin, seatTextMax)); err != nil {
		return err
	}
	s, err := oneSeat(raw)
	if err != nil {
		return err
	}
	st, err := takeSeat(d, *network, s)
	if err != nil {
		return err
	}
	fmt.Fprintf(seatsOut, "This device runs on a seat of member %s on network %s.\n", identity.DisplayCode(st.Member), st.Network)
	fmt.Fprintf(seatsOut, "  device  %s\n", st.Certificate.Certificate.Device)
	fmt.Fprintf(seatsOut, "  made by %s, the device that keeps the buckets the seat was lent with\n", s.Keeper)
	fmt.Fprintln(seatsOut, "It holds no key of the member: it reads and writes those buckets and nothing else of the member's.")
	fmt.Fprintln(seatsOut, "Start the agent with --s3 and --s3-attach BUCKET for each bucket.")
	return nil
}
