package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/release"
)

// ---- s3 on | off | status | key | make | history | copy | set-back | share | unshare | attach | detach ----

// words is a flag that may be given more than once.
type words []string

func (w *words) String() string     { return strings.Join(*w, " ") }
func (w *words) Set(s string) error { *w = append(*w, s); return nil }

// s3Devices is the member's devices as this device knows them, to name
// one by and to show one as.
type s3Devices struct {
	list []api.Device
	self string
}

func knownDevices(ctx context.Context, c *api.Client) (*s3Devices, error) {
	snap, err := c.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("the agent did not answer: %w", err)
	}
	return &s3Devices{list: snap.Devices, self: snap.Device}, nil
}

// key is the key of the device a word names, as `redundanet open` reads
// one: a name, a whole key, or the start of a key.
func (d *s3Devices) key(word string) (string, error) {
	if word == "" {
		return "", errors.New("a device is named by the name this device knows it under, or by its key")
	}
	if word == d.self {
		return "", errors.New("that is this device")
	}
	k, err := ownDevice(d.list, d.self, word)
	if err != nil {
		return "", err
	}
	if k == d.self {
		return "", errors.New("that is this device")
	}
	return k, nil
}

// show is a device by its name, when it has one here, and the start of
// its key.
func (d *s3Devices) show(key string) string {
	short := key
	if len(short) > 12 {
		short = short[:12]
	}
	for _, dev := range d.list {
		if dev.Key == key && dev.Name != "" {
			return dev.Name + " (" + short + ")"
		}
	}
	return short
}

// everyCounts is the line about a bucket that is not held to the devices
// it is shared with yet.
const everyCounts = "every device of yours counts for this bucket, as on an earlier release: the device that keeps it has not said yet that only the devices it is shared with do. It says so once it runs this release and has read the roots of your devices"

// countedStill is the line about the devices a bucket was taken back
// from whose claim to it this device still goes by, and empty when
// there is none.
func countedStill(known *s3Devices, counted []string, every bool) string {
	const why = "a device that waits is answered nothing and begins no taking, and this device still gives the bucket up to it if it claims it, until it has read in the roots that it does not. It is one that claims the bucket just now"
	switch {
	case every:
		return "taken back from every device of yours, and waiting still: " + why
	case len(counted) > 0:
		return "taken back from " + known.showAll(counted) + ", and waiting still: " + why
	}
	return ""
}

func (d *s3Devices) showAll(keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = d.show(k)
	}
	return strings.Join(out, ", ")
}

func runS3(args []string) error {
	const subs = "on, off, status, ready, key, make, history, copy, set-back, share, unshare, attach, detach, standby, take"
	if len(args) == 0 {
		return errors.New("s3: a subcommand is needed: " + subs)
	}
	fs := flag.NewFlagSet("s3 "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	addr := fs.String("addr", "", "on: the loopback address to listen on (default: where it was last, else 127.0.0.1:4471)")
	renew := fs.Bool("new", false, "key: replace the key pair; a tool that has the old one is refused from then on")
	days := fs.Int("days", 0, "history: for how many days the bucket keeps its earlier states")
	at := fs.String("at", "", "copy, set-back: the earlier state, by its name in `redundanet s3 history`")
	var devices words
	fs.Var(&devices, "device", "copy: the device of the member whose bucket it is, by its key in `redundanet restore list`; share, unshare: a device of yours, by its name or its key, and the flag again for another")
	from := fs.String("from", "", "attach: the device of yours that keeps the bucket, by its name or its key")
	standOff := fs.Bool("off", false, "standby: stand by for the bucket no longer")
	standAfter := fs.Duration("after", 0, "standby: for how long the device that keeps the bucket gives no answer before this one takes it (default: the wait it stands by with already, or 2m)")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	if len(devices) > 1 && args[0] != "share" && args[0] != "unshare" {
		return errors.New("s3 " + args[0] + ": --device is given once")
	}
	device := new(string)
	if len(devices) == 1 {
		*device = devices[0]
	}
	if args[0] == "ready" {
		if len(pos) != 0 {
			return errors.New("usage: s3 ready")
		}
		return s3Ready(*dir)
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	// A copy from another device and a set-back are folded before they
	// are answered, which takes as long as a few objects take.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch args[0] {
	case "on":
		if len(pos) != 0 {
			return errors.New("usage: s3 on [--addr 127.0.0.1:4471]")
		}
		on, err := c.S3On(ctx, *addr)
		if err != nil {
			return err
		}
		fmt.Printf("The S3 interface is on at http://%s\n\n  access key  %s\n  secret key  %s\n\n", on.Addr, on.AccessKey, on.SecretKey)
		fmt.Printf("A tool is given the address and the two keys. For restic:\n\n  export AWS_ACCESS_KEY_ID=%s AWS_SECRET_ACCESS_KEY=%s\n  restic -r s3:http://%s/BUCKET init\n\n", on.AccessKey, on.SecretKey, on.Addr)
		fmt.Println("It listens on this machine only. redundanet s3 off turns it off; the buckets stay on the network.")
		return nil
	case "off":
		if len(pos) != 0 {
			return errors.New("usage: s3 off")
		}
		if err := c.S3Off(ctx); err != nil {
			return err
		}
		fmt.Println("The S3 interface is off. The buckets stay on the network and in redundanet restore list.")
		return nil
	case "key":
		if len(pos) != 0 {
			return errors.New("usage: s3 key [--new]")
		}
		k, err := c.S3Key(ctx, *renew)
		if err != nil {
			return err
		}
		if *renew {
			fmt.Println("A new key pair. A tool that has the old one is refused from now on.")
		}
		fmt.Printf("access key  %s\nsecret key  %s\n", k.AccessKey, k.SecretKey)
		return nil
	case "status":
		if len(pos) != 0 {
			return errors.New("usage: s3 status")
		}
		st, err := c.S3Status(ctx)
		if err != nil {
			return err
		}
		switch {
		case st.Listening:
			fmt.Printf("on at http://%s\n", st.Addr)
		case st.On:
			fmt.Printf("on, and not listening at %s\n", st.Addr)
		default:
			fmt.Println("off (redundanet s3 on turns it on)")
		}
		if st.Error != "" {
			fmt.Println(st.Error)
		}
		if st.Seat != "" {
			fmt.Printf("this device runs on a seat, made by the device %s: it keeps no bucket, and answers the ones the seat was lent with\n", short(st.Seat))
		}
		if line := seatEndLine(st.SeatEnds, st.SeatAsks, time.Now()); line != "" {
			fmt.Println(line)
		}
		if st.Listening && st.Error == "" && st.Seat == "" {
			if len(st.Buckets) == 0 {
				fmt.Println("no buckets: a tool makes its own, and redundanet s3 make NAME makes one for a tool that does not")
			}
			for _, b := range st.Buckets {
				fmt.Printf("  %-24s %8d keys  %10s  last change %s  history %d days\n", b.Name, b.Keys, humanBytes(b.Bytes), when(b.Changed), b.HistoryDays)
			}
			fmt.Printf("changes that wait for a fold: %d (%.1f KiB of %d KiB at most)", st.Waiting, float64(st.WaitingBytes)/1024, st.WaitingLimit/1024)
			if st.Uploads > 0 {
				fmt.Printf(", uploads in parts open: %d", st.Uploads)
			}
			fmt.Printf("\nlast fold: %s\n", when(st.LastFold))
		}
		if st.CleanupWaits {
			fmt.Println("The last cleanup refused to delete so large a share of what you store. If a large bucket was deleted, that is right: redundanet backup cleanup --force")
		}
		if len(st.Awaited) > 0 {
			fmt.Println("buckets the agent was started to attach to by itself (--s3-attach) and has not attached to yet; a tool that asks for one is told to ask again (503):")
		}
		for _, a := range st.Awaited {
			why := a.Why
			if why == "" {
				why = "the device that keeps it is being looked for"
			}
			fmt.Printf("  %-24s %s\n", a.Bucket, why)
		}
		if len(st.Lent) > 0 {
			fmt.Println("buckets seats are lent with (redundanet seats lists the seats; the changes are those made since the agent started):")
		}
		for _, l := range st.Lent {
			// An issuer signs the seats (RFC 0007): how many is not
			// known here.
			seats := fmt.Sprintf("seats: %d", l.Seats)
			if l.Issuer {
				seats = "seats: signed by its issuer"
			}
			if l.ReadOnly {
				fmt.Printf("  %-24s lent to %s to read only, %s\n", l.Bucket, l.Name, seats)
				continue
			}
			fmt.Printf("  %-24s lent to %s, %s, changes: %d\n", l.Bucket, l.Name, seats, l.Changes)
		}
		if len(st.Lent) > 0 && !st.Listening {
			fmt.Println("    not answered while the interface is off")
		}
		if len(st.Standbys) > 0 {
			fmt.Printf("devices that stand by for the one that made the seat, and that this device follows a bucket to: %d\n", len(st.Standbys))
		}
		if len(st.Shared)+len(st.Attached)+len(st.Switch) == 0 {
			return nil
		}
		// The names the devices have here; without them, their keys.
		known, err := knownDevices(ctx, c)
		if err != nil {
			known = &s3Devices{}
		}
		if len(st.Shared) > 0 {
			fmt.Println("buckets this device keeps for your other devices (the changes are those made since the agent started):")
		}
		for _, sh := range st.Shared {
			with := "every device of yours"
			if !sh.Every {
				with = fmt.Sprintf("%d of your devices", len(sh.Devices))
			}
			fmt.Printf("  %-24s shared with %s\n", sh.Bucket, with)
			for _, d := range sh.Devices {
				fmt.Printf("    %-34s %8d changes\n", known.show(d.Device), d.Changes)
			}
			if !st.Listening {
				fmt.Println("    not answered while the interface is off")
			}
		}
		if len(st.Attached) > 0 {
			fmt.Println("buckets another device of yours keeps, which this interface answers too:")
		}
		for _, a := range st.Attached {
			answers := "it answers"
			switch {
			case !st.Listening:
				answers = "not asked while the interface is off"
			case !a.Answers && a.Error != "":
				answers = "it does not answer: " + a.Error
			case !a.Answers:
				answers = "it does not answer"
			}
			fmt.Printf("  %-24s kept by %s, %s\n", a.Bucket, known.show(a.Device), answers)
		}
		if len(st.Switch) > 0 {
			fmt.Println("buckets that several of your devices can keep, one at a time (redundanet s3 standby):")
		}
		for _, sw := range st.Switch {
			var what []string
			switch {
			case sw.Keeps && sw.Unsure:
				// By its own root alone: it has not read the others' since
				// it started, or cannot just now.
				last := "has not read the roots of your devices since it started"
				if !sw.Read.IsZero() {
					last = "last read the roots of your devices at " + when(sw.Read)
				}
				what = append(what, fmt.Sprintf("this device kept it at number %d and %s: it answers nothing for it until it reads them, and a device that stands by may have taken it", sw.Number, last))
			case sw.Keeps:
				what = append(what, fmt.Sprintf("this device keeps it, number %d, and reads the roots of your devices before it answers OK", sw.Number))
			case sw.Given:
				what = append(what, fmt.Sprintf("this device kept it at number %d and gave it up: another device of yours is taking it", sw.Number))
			}
			if sw.Claims > 0 {
				what = append(what, fmt.Sprintf("this device claims it at number %d", sw.Claims))
			}
			if sw.StandsBy {
				after := "the default wait"
				if sw.After > 0 {
					after = (time.Duration(sw.After) * time.Second).String()
				}
				if sw.Unheard {
					what = append(what, "this device stands by since the bucket was taken from it, and takes it after "+after+" without an answer once the device that took it has answered this one (redundanet s3 take takes it now)")
				} else {
					what = append(what, "this device stands by, and takes it after "+after+" without an answer")
				}
			}
			fmt.Printf("  %-24s %s\n", sw.Bucket, strings.Join(what, "; "))
			var others []string
			for _, d := range sw.Standbys {
				if d != known.self {
					others = append(others, d)
				}
			}
			if len(others) > 0 {
				fmt.Printf("    standing by, when the roots were last read (%s): %s\n", when(sw.Read), known.showAll(others))
			}
			if line := countedStill(known, sw.Counted, sw.CountedEvery); line != "" {
				fmt.Println("    " + line)
			}
			switch {
			case sw.EveryCounts && sw.Number > 0:
				fmt.Println("    " + everyCounts)
			case sw.EveryCounts:
				// A bucket of another device: by the roots as they
				// were last read, which a device that stands by does
				// when the one that keeps the bucket gives no answer.
				fmt.Printf("    %s (by the roots as they were last read, %s)\n", everyCounts, when(sw.Read))
			}
		}
		return nil
	case "history":
		if len(pos) != 1 {
			return errors.New("usage: s3 history BUCKET [--days N]")
		}
		if *days < 0 {
			return errors.New("s3 history: --days is 1 or more")
		}
		h, err := c.S3History(ctx, pos[0], *days)
		if err != nil {
			return err
		}
		if *days > 0 {
			fmt.Printf("%s keeps its earlier states for %d days from now on.\n", h.Bucket, h.Days)
		} else {
			fmt.Printf("%s keeps the last state of each hour for a day, and of each day for %d days. What it held before a key was deleted or replaced it keeps for a day, then the first of each day for those days.\n", h.Bucket, h.Days)
		}
		for _, s := range h.States {
			note := ""
			switch s.Kind {
			case "deleted":
				note = "  the bucket was deleted then"
			case "replaced":
				note = "  what the bucket was when it was set back"
			case "before":
				note = "  before a key was deleted or replaced"
			}
			fmt.Printf("  %s  %8d keys  %10s%s\n", s.ID, s.Keys, humanBytes(s.Bytes), note)
		}
		if len(h.States) == 0 {
			fmt.Println("  no earlier state yet")
		}
		return nil
	case "make":
		if len(pos) != 1 {
			return errors.New("usage: s3 make BUCKET")
		}
		made, err := c.S3Make(ctx, pos[0])
		if err != nil {
			return err
		}
		if made {
			fmt.Printf("Bucket %s is made, and empty.\n", pos[0])
		} else {
			fmt.Printf("Bucket %s is there already, and is left as it is.\n", pos[0])
		}
		return nil
	case "copy":
		if len(pos) != 2 {
			return errors.New("usage: s3 copy BUCKET NEW [--at STATE] [--device DEVICE]")
		}
		if err := c.S3Copy(ctx, pos[0], pos[1], *at, *device); err != nil {
			return err
		}
		switch {
		case *device != "":
			fmt.Printf("Bucket %s is the bucket %s of that device, taken over. No bytes moved. If that device is still in use, the two go separate ways from here.\n", pos[1], pos[0])
		case *at != "":
			fmt.Printf("Bucket %s is %s as it was at %s. No bytes moved.\n", pos[1], pos[0], *at)
		default:
			fmt.Printf("Bucket %s is %s as it is now. No bytes moved.\n", pos[1], pos[0])
		}
		return nil
	case "set-back":
		if len(pos) != 1 || *at == "" {
			return errors.New("usage: s3 set-back BUCKET --at STATE (redundanet s3 history BUCKET lists the states)")
		}
		if err := c.S3SetBack(ctx, pos[0], *at); err != nil {
			return err
		}
		fmt.Printf("Bucket %s is what it was at %s. What it was until now is kept for its history days: redundanet s3 history %s\n", pos[0], *at, pos[0])
		return nil
	case "share", "unshare":
		if len(pos) != 1 {
			return fmt.Errorf("usage: s3 %s BUCKET [--device DEVICE ...]", args[0])
		}
		known, err := knownDevices(ctx, c)
		if err != nil {
			return err
		}
		var keys []string
		for _, word := range devices {
			k, err := known.key(word)
			if err != nil {
				return err
			}
			keys = append(keys, k)
		}
		if args[0] == "unshare" {
			left, err := c.S3Unshare(ctx, pos[0], keys)
			if err != nil {
				return err
			}
			if len(left.Devices) == 0 {
				fmt.Printf("Bucket %s is shared with no device any more. A request that was being answered ended, and the next is refused. Nothing of the bucket changed.\n", pos[0])
			} else {
				fmt.Printf("Bucket %s is still shared with: %s. For the others, a request that was being answered ended, and the next is refused.\n", pos[0], known.showAll(left.Devices))
			}
			// A bucket that several devices can keep: whether a device
			// it was taken back from can still take it.
			if st, err := c.S3Status(ctx); err == nil {
				for _, sw := range st.Switch {
					if line := countedStill(known, sw.Counted, sw.CountedEvery); sw.Bucket == pos[0] && line != "" {
						fmt.Println(line)
					}
				}
			}
			return nil
		}
		sh, err := c.S3Share(ctx, pos[0], keys)
		if err != nil {
			return err
		}
		if sh.Every {
			fmt.Printf("Bucket %s is shared with every device of yours.\n", pos[0])
		} else {
			fmt.Printf("Bucket %s is shared with: %s.\n", pos[0], known.showAll(sh.Devices))
		}
		fmt.Printf("On such a device, with its own S3 interface on: redundanet s3 attach %s\n", pos[0])
		fmt.Println("This device keeps the bucket: the others store their bytes themselves and ask it for every change, so they write only while it runs with its interface on.")
		return nil
	case "attach":
		if len(pos) != 1 {
			return errors.New("usage: s3 attach BUCKET [--from DEVICE]")
		}
		known, err := knownDevices(ctx, c)
		if err != nil {
			return err
		}
		key := ""
		if *from != "" {
			if key, err = known.key(*from); err != nil {
				return err
			}
		}
		a, err := c.S3Attach(ctx, pos[0], key)
		if err != nil {
			return err
		}
		fmt.Printf("Bucket %s, which %s keeps, is answered by this device's S3 interface too, with this device's address and key pair.\n", pos[0], known.show(a.Device))
		if a.Warning != "" {
			fmt.Printf("Warning: %s. Until it does, a tool is told to ask again (503).\n", a.Warning)
		}
		return nil
	case "standby":
		if len(pos) != 1 || (*standOff && *standAfter != 0) {
			return errors.New("usage: s3 standby BUCKET [--after 2m], or s3 standby BUCKET --off")
		}
		st, err := c.S3Standby(ctx, pos[0], *standOff, *standAfter)
		if err != nil {
			return err
		}
		if !st.On {
			fmt.Printf("This device stands by for bucket %s no longer. The bucket is as it was, on the device that keeps it, which goes on reading the roots of your devices before it answers OK.\n", pos[0])
		} else {
			known, err := knownDevices(ctx, c)
			if err != nil {
				known = &s3Devices{}
			}
			fmt.Printf("This device stands by for bucket %s, which %s keeps at number %d: when that device has given no answer for %s, and enough storage servers answer, this one takes the bucket as it is, with whom it is shared with and lent to.\n",
				pos[0], known.show(st.Device), st.Number, time.Duration(st.After)*time.Second)
			fmt.Println("From now on the device that keeps the bucket reads the roots of your devices before it tells a program OK, so a change takes a little longer, and it is told to ask again (503) while too few storage servers answer.")
			fmt.Println("This device keeps the bucket only while it runs with its S3 interface on and answers your other devices. redundanet s3 take takes the bucket at once.")
			fmt.Println("The device a bucket is taken from stands by for it in its turn, by itself, once it is back and has let the bucket go, with the same wait.")
		}
		if st.Warning != "" {
			fmt.Printf("Warning: %s.\n", st.Warning)
		}
		return nil
	case "take":
		if len(pos) != 1 {
			return errors.New("usage: s3 take BUCKET")
		}
		tk, err := c.S3Take(ctx, pos[0])
		if err != nil {
			return err
		}
		fmt.Printf("Bucket %s is this device's now, at number %d: it was taken as the device that kept it left it, with whom it was shared with and lent to. That device gives it up when it next reads the roots, is attached to this one and stands by for the bucket from then on: redundanet s3 standby %s --off on it says otherwise.\n", pos[0], tk.Number, pos[0])
		if tk.Warning != "" {
			fmt.Printf("Warning: %s.\n", tk.Warning)
		}
		return nil
	case "detach":
		if len(pos) != 1 {
			return errors.New("usage: s3 detach BUCKET")
		}
		if err := c.S3Detach(ctx, pos[0]); err != nil {
			return err
		}
		fmt.Printf("Bucket %s is no longer answered by this device's S3 interface. The bucket is as it was, on the device that keeps it.\n", pos[0])
		return nil
	}
	return fmt.Errorf("s3: unknown subcommand %q; there are: %s", args[0], subs)
}

// s3Ready is `redundanet s3 ready`: it ends with 0 when a program beside
// the agent may start, and otherwise with 1 and one line that says what
// is in the way, the first thing only. It is what a startup probe runs,
// or a script that waits: it asks once and waits for nothing, and
// whatever asks, asks again. An agent that is not running, and one that
// does not answer, are not ready. The line names no bucket.
func s3Ready(dir string) error {
	c, err := localClient(dir)
	if err != nil {
		return fmt.Errorf("not ready: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := c.S3Ready(ctx)
	if err != nil {
		return fmt.Errorf("not ready: the agent did not say: %w", err)
	}
	if !r.Ready {
		return errors.New("not ready: " + r.Missing)
	}
	fmt.Println("ready")
	return nil
}

func when(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// s3Reads is the first release whose agent reads what the S3 interface
// writes: a bucket's listings, and the changes a root carries (RFC 0003,
// the second of its three releases).
const s3Reads = "3.0.66"

// s3Guard refuses the S3 interface on a device that keeps, beside its
// agent, an earlier agent that would harm a bucket if the device were put
// back to it: one from before s3Reads loses the changes that wait, or
// thins a bucket's history by the backup's retention. The updater keeps
// one earlier binary, as NAME.old, and says nothing of which it is, so
// that binary is asked.
func s3Guard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	old := exe + ".old"
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one could not be looked at (%w), and the S3 interface is not turned on beside one it does not know", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := ask(ctx, old)
	const out = "Once this device has run this version for as long as you would want to go back from it, remove that file and turn the interface on"
	if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one, %s, did not say its version (%w). A device put back to an agent before %s harms its buckets, so the S3 interface is not turned on beside one it does not know. %s", old, err, s3Reads, out)
	}
	if v == "dev" {
		return nil // a build of the source tree, which a developer put there
	}
	if !release.Less(v, s3Reads) {
		return nil
	}
	return fmt.Errorf("the earlier agent kept beside this one, %s, is %s, which is before %s. A device put back to it would lose the changes its buckets wait with and thin their history, so the S3 interface is not turned on while it is there. %s", old, v, s3Reads, out)
}

// pagesRead is the first release whose agent reads a folder that is
// stored in pages (RFC 0003, "Listings in pages").
const pagesRead = "3.0.77"

// pagesGuard says why this device does not store a bucket's folders in
// pages: it keeps, beside its agent, an earlier agent that does not read
// them. A device put back to that one could not list a folder its newer
// agent had stored so, nor fold a change into it, until it was updated
// again. No bucket is harmed either way, which is why this is no reason
// to refuse the interface: the device stores a folder as one listing,
// as before, until the agent kept beside it is one that reads pages.
func pagesGuard(exe string, ask func(ctx context.Context, exe string) (string, error)) error {
	old := exe + ".old"
	if _, err := os.Stat(old); errors.Is(err, os.ErrNotExist) {
		return nil // nothing to be put back to
	} else if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one could not be looked at: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := ask(ctx, old)
	if err != nil {
		return fmt.Errorf("the earlier agent kept beside this one, %s, did not say its version: %w", old, err)
	}
	if v == "dev" || !release.Less(v, pagesRead) {
		return nil
	}
	return fmt.Errorf("the earlier agent kept beside this one, %s, is %s, which is before %s and does not read pages", old, v, pagesRead)
}

// versionOf asks a binary of the agent for its version.
func versionOf(ctx context.Context, exe string) (string, error) {
	cmd := exec.CommandContext(ctx, exe, "version")
	cmd.WaitDelay = 2 * time.Second
	b, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return versionIn(string(b))
}

// versionIn reads what `redundanet version` prints, as in
// "redundanet 3.0.66 (linux/amd64, go1.27.3)".
func versionIn(said string) (string, error) {
	f := strings.Fields(said)
	if len(f) < 2 || f[0] != "redundanet" {
		return "", errors.New("it answered something else to `version`")
	}
	return f[1], nil
}

// seatEndLine is what the status says of a seat that ends (RFC 0007):
// when, and whether the agent asks its issuer for another. An agent that
// was not told its issuer asks nobody, and the line says so, not that a
// seat is on its way.
func seatEndLine(ends string, asks bool, now time.Time) string {
	at, err := time.Parse(time.RFC3339, ends)
	if err != nil {
		return ""
	}
	switch before := now.Before(at); {
	case before && asks:
		return fmt.Sprintf("its seat ends %s; the agent asks its issuer for another at half of the seat's life", ends)
	case before:
		return fmt.Sprintf("its seat ends %s, and the agent was not told its issuer (--seat-from and --issuer): it asks for no other, and every request is answered 503 from then on", ends)
	case asks:
		return fmt.Sprintf("its seat ended %s: every request is answered 503 until its issuer signs it another", ends)
	default:
		return fmt.Sprintf("its seat ended %s, and the agent was not told its issuer (--seat-from and --issuer): every request is answered 503", ends)
	}
}
