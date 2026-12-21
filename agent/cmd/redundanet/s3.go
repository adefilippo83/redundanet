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

	"github.com/adefilippo83/redundanet/agent/internal/release"
)

// ---- s3 on | off | status | key | history | copy | set-back ----

func runS3(args []string) error {
	const subs = "on, off, status, key, history, copy, set-back"
	if len(args) == 0 {
		return errors.New("s3: a subcommand is needed: " + subs)
	}
	fs := flag.NewFlagSet("s3 "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	addr := fs.String("addr", "", "on: the loopback address to listen on (default: where it was last, else 127.0.0.1:4471)")
	renew := fs.Bool("new", false, "key: replace the key pair; a tool that has the old one is refused from then on")
	days := fs.Int("days", 0, "history: for how many days the bucket keeps its earlier states")
	at := fs.String("at", "", "copy, set-back: the earlier state, by its name in `redundanet s3 history`")
	device := fs.String("device", "", "copy: the device of the member whose bucket it is, by its key in `redundanet restore list`")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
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
		if st.Listening && st.Error == "" {
			if len(st.Buckets) == 0 {
				fmt.Println("no buckets: a tool makes its own")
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
			fmt.Printf("%s keeps the last state of each hour for a day, and of each day for %d days.\n", h.Bucket, h.Days)
		}
		for _, s := range h.States {
			note := ""
			switch s.Kind {
			case "deleted":
				note = "  the bucket was deleted then"
			case "replaced":
				note = "  what the bucket was when it was set back"
			}
			fmt.Printf("  %s  %8d keys  %10s%s\n", s.ID, s.Keys, humanBytes(s.Bytes), note)
		}
		if len(h.States) == 0 {
			fmt.Println("  no earlier state yet")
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
	}
	return fmt.Errorf("s3: unknown subcommand %q; there are: %s", args[0], subs)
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
