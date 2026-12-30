package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/issuer"
	"github.com/adefilippo83/redundanet/agent/internal/seat"
)

// ---- issuer --file FILE --listen ADDRESS (--local | --kubernetes) ----
//
// The issuer (RFC 0007) is a process of its own and not an agent. It
// holds the issuer's text, which `seats appoint` wrote, and nothing
// else: no secret of the member, no identity on the network, no data
// directory. It connects to no storage server and no hub. It answers one
// question: a device that proves a key asks for a seat for it.
//
// The text comes from a file and never from the command line, and
// nothing of it is printed or logged. Where the issuer runs says who may
// ask, and it is told one place and no more. --local is one machine,
// where the address is a loopback one and whoever reaches it is given a
// seat. --kubernetes is a pod of a cluster: a pod of the issuer's own
// namespace that carries the label is given a seat, shown by the token
// the cluster made for it and for this issuer (internal/issuer, kube.go).
// There the issuer listens on the pod's address, which is the one thing
// of this program that does: what the files beside it let reach that
// port is theirs to say (agent/deploy/issuer).

// issuerTextMax bounds what is read as an issuer's file.
const issuerTextMax = 64 << 10

// issuerStarted, when a test sets it, is told the address the issuer
// answers on once it does.
var issuerStarted func(addr string)

// issuerUntil is until when the issuer answers: until the process is
// told to stop. A test's is its own.
var issuerUntil = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// issuerCluster is the cluster of the pod this process runs in. A
// test's is its own.
var issuerCluster = func(key identity.Key, lg *slog.Logger) (*issuer.Cluster, error) {
	return issuer.InCluster(key, issuer.AccountDir, os.Getenv, lg)
}

func runIssuer(args []string) error {
	fs := flag.NewFlagSet("issuer", flag.ContinueOnError)
	file := fs.String("file", "", "the `file` that holds the issuer, as redundanet seats appoint --out wrote it")
	listen := fs.String("listen", "", "the `address` it answers on, such as 127.0.0.1:4474")
	local := fs.Bool("local", false, "one machine: the address is a loopback one, and whoever reaches it is given a seat")
	kube := fs.Bool("kubernetes", false, "a pod of a cluster: a pod of this namespace that carries the label "+issuer.SeatLabel+" and shows the token the cluster made for it and for this issuer is given a seat")
	var standing words
	fs.Var(&standing, "standby", "a device of the member that stands by for the one that keeps the buckets (redundanet s3 standby), by its `key`; the flag again for another. A device on a seat follows a bucket to one of them")
	verbose := fs.Bool("v", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return err
	}
	const usage = "usage: issuer --file FILE --listen ADDRESS (--local | --kubernetes) [--standby KEY ...]"
	if fs.NArg() != 0 {
		return errors.New("issuer: an issuer is read from --file, never from the command line: a command line is seen by others. " + usage)
	}
	if *file == "" || *listen == "" {
		return errors.New(usage)
	}
	if *local == *kube {
		return errors.New("issuer: say where it runs, and say one place. --local is one machine: the address is a loopback one, and whoever reaches it is given a seat. --kubernetes is a pod of a cluster: a pod of its namespace that carries the label " + issuer.SeatLabel + " is given a seat")
	}
	is, err := issuerFromFile(*file)
	if err != nil {
		return err
	}
	standbys, err := issuerStandbys(standing, is)
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	may, said := issuer.Local, "the issuer answers: whoever reaches this address is given a seat"
	var where []any
	if *kube {
		cl, err := issuerCluster(is.Key(), lg)
		if err != nil {
			return err
		}
		// A cluster that gives the issuer no keys says so now, and not
		// to the first pod that asks.
		rctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err = cl.Ready(rctx)
		cancel()
		if err != nil {
			return err
		}
		may, said = cl.May, "the issuer answers: a pod of its namespace that carries the label and shows the token the cluster made for it and for this issuer is given a seat"
		where = []any{"namespace", cl.Namespace(), "label", issuer.SeatLabel}
	}
	srv, err := issuer.New(issuer.Config{Issuer: is, Standbys: standbys, May: may, Log: lg})
	if err != nil {
		return err
	}
	ln, err := issuer.Listen(*listen, *local)
	if err != nil {
		return err
	}
	ctx, stop := issuerUntil()
	defer stop()
	a := is.Appointment.Appointment
	attrs := []any{"addr", ln.Addr().String(), "issuer", is.Key().Short(), "network", a.Network, "member", a.Member.Short(), "kept_by", is.Keeper.Short(), "seat_hours", a.SeatHours}
	if !a.EndsAt.IsZero() {
		attrs = append(attrs, "signs_until", a.EndsAt.UTC().Format(time.RFC3339))
	}
	if len(standbys) > 0 {
		attrs = append(attrs, "standbys", len(standbys))
	}
	lg.Info(said, append(attrs, where...)...)
	if issuerStarted != nil {
		issuerStarted(ln.Addr().String())
	}
	return srv.Serve(ctx, ln)
}

// issuerFromFile reads the issuer of a file: one, and nothing of it is
// in an error.
func issuerFromFile(path string) (*seat.Issuer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("the issuer's file does not read: %w", err)
	}
	raw, err := io.ReadAll(io.LimitReader(f, issuerTextMax+1))
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("the issuer's file does not read: %w", err)
	}
	defer func() {
		for i := range raw {
			raw[i] = 0
		}
	}()
	if len(raw) > issuerTextMax {
		return nil, fmt.Errorf("the issuer's file holds more than %d bytes, and that is no issuer", issuerTextMax)
	}
	is, err := seat.ParseOneIssuer(raw)
	if err != nil {
		return nil, fmt.Errorf("the issuer's file: %w", err)
	}
	return is, nil
}

// ---- a device that asks an issuer for its seat ----

// seatFrom is the issuer a device asks for its seat: where it answers,
// the key it was appointed with, and the file of the token that says
// who asks, where the issuer wants one.
type seatFrom struct {
	addr   string
	issuer identity.Key
	token  string
}

// parseSeatFrom holds the three flags to each other.
func parseSeatFrom(addr, key, token string) (*seatFrom, error) {
	if addr == "" && key == "" && token == "" {
		return nil, nil
	}
	if addr == "" || key == "" {
		return nil, errors.New("--seat-from ADDRESS and --issuer KEY go together: a device asks the issuer it was told of, by its key, and no other")
	}
	k, err := identity.ParseKey(key)
	if err != nil || k.IsZero() {
		return nil, errors.New("--issuer is the issuer's public key, as redundanet seats appoint and redundanet seats print it")
	}
	return &seatFrom{addr: addr, issuer: k, token: token}, nil
}

// seatTokenMax bounds the token a device shows.
const seatTokenMax = 8 << 10

// ask asks the issuer once. The token is read at each asking: the place
// the device runs in may write another.
func (f *seatFrom) ask(ctx context.Context, dev *identity.DeviceKey, now time.Time) (*issuer.Seat, error) {
	var token []byte
	if f.token != "" {
		t, err := os.ReadFile(f.token)
		if err != nil {
			return nil, fmt.Errorf("the token file does not read: %w", err)
		}
		if len(t) > seatTokenMax {
			return nil, errors.New("the token file holds more than a token")
		}
		token = t
	}
	return issuer.Ask(ctx, f.addr, f.issuer, dev, token, now)
}

// issuerStandbys reads the devices named with --standby: each by its
// whole key, once, and none of them the device that keeps the buckets or
// the issuer itself.
func issuerStandbys(words []string, is *seat.Issuer) ([]identity.Key, error) {
	var out []identity.Key
	seen := map[identity.Key]bool{}
	for _, w := range words {
		k, err := identity.ParseKey(w)
		switch {
		case err != nil || k.IsZero() || k.String() != w:
			return nil, errors.New("issuer: --standby names a device by its whole key, as redundanet identity show gives it on that device")
		case k == is.Keeper:
			return nil, errors.New("issuer: --standby names the device that keeps the buckets, which the issuer names already: it is for the other devices that stand by for that one")
		case k == is.Key():
			return nil, errors.New("issuer: --standby names the issuer's own key")
		case seen[k]:
			return nil, errors.New("issuer: --standby names a device twice")
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}
