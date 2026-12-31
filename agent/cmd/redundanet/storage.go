package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/object"
	"github.com/adefilippo83/redundanet/agent/internal/store"
)

// `storage status|has|drop` work on this node's own share store, beside
// the running agent: the index is SQLite in WAL mode, so a second process
// may read and write it, and a removal bumps the census generation the
// agent polls, so the hub learns of it within seconds. `status` says what
// the store keeps and for how long: the retention lock it enforces, a
// weaker one that waits, and what is waiting to be dropped. `drop` is the
// operator's way to lose one share on purpose, which is how repair is
// drilled and how a disk is freed by hand. Run it as the service user, so
// the files it touches keep their owner.
func runStorage(args []string) error {
	if len(args) == 0 {
		return errors.New("storage: a subcommand is needed: status, has, drop")
	}
	fs := flag.NewFlagSet("storage "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	storagePath := fs.String("storage-path", "", "the disk the store lives on, as given to the agent (default: the data directory)")
	floor := fs.Int64("storage-floor-gb", 10, "the agent's floor; a drop needs none")
	reason := fs.String("reason", "dropped by the operator", "drop: the reason recorded in the log")
	ownerFlag := fs.String("owner", "", "drop: the member key of the object's owner, needed only when two members hold that share number under the storage index")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	disk := *storagePath
	if disk == "" {
		disk = d
	}
	switch args[0] {
	case "status":
		if fs.NArg() != 0 {
			return errors.New("usage: storage status [--storage-path DIR]")
		}
		return storageStatus(os.Stdout, disk, d, *floor)
	case "has":
		if fs.NArg() != 1 {
			return errors.New("usage: storage has [--storage-path DIR] STORAGE_INDEX")
		}
		si, err := object.ParseStorageIndex(fs.Arg(0))
		if err != nil {
			return err
		}
		return storageHas(disk, d, *floor, si)
	case "drop":
		if fs.NArg() != 2 {
			return errors.New("usage: storage drop [--storage-path DIR] [--owner MEMBER_KEY] STORAGE_INDEX SHARE_NUMBER")
		}
		si, err := object.ParseStorageIndex(fs.Arg(0))
		if err != nil {
			return err
		}
		n, err := strconv.ParseUint(fs.Arg(1), 10, 8)
		if err != nil {
			return fmt.Errorf("share number: %w", err)
		}
		var owner identity.Key
		if *ownerFlag != "" {
			if owner, err = identity.ParseKey(*ownerFlag); err != nil {
				return fmt.Errorf("--owner: %w", err)
			}
		}
		return storageDrop(disk, d, *floor, owner, si, uint8(n), *reason)
	}
	return fmt.Errorf("storage: unknown subcommand %q", args[0])
}

// storageStatus prints the retention lock as the store's index holds it,
// which is what the agent that serves the store last noted, and what the
// store still holds only because its time has not come.
func storageStatus(w io.Writer, disk, dataDir string, floorGB int64) error {
	st, err := openStore(disk, dataDir, floorGB, nil)
	if err != nil {
		return err
	}
	defer st.Close()
	lock, err := st.Lock()
	if err != nil {
		return err
	}
	held, err := st.Held()
	if err != nil {
		return err
	}
	grace, err := st.Grace()
	if err != nil {
		return err
	}
	when := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }
	if lock.Days == 0 {
		fmt.Fprintln(w, "retention lock: none")
	} else {
		fmt.Fprintf(w, "retention lock: %d days, in force since %s\n", lock.Days, when(lock.Since))
		fmt.Fprintln(w, "  nothing is dropped in less: a deleted object, a removed member's data, a surplus share, the newest root of each day")
	}
	switch {
	case lock.Waiting && lock.NextDays == 0:
		fmt.Fprintf(w, "  the manifest asks for no lock: this one stays in force until %s\n", when(lock.NextAt))
	case lock.Waiting:
		fmt.Fprintf(w, "  the manifest asks for %d days: this one stays in force until %s\n", lock.NextDays, when(lock.NextAt))
	}
	if lock.Day != 24*time.Hour {
		fmt.Fprintf(w, "a day is %s on this device: its agent was started for a trial (--trial-day)\n", lock.Day)
	}
	kept := int(lock.DeletedKept() / lock.Day)
	fmt.Fprintf(w, "deleted by their owners and still kept: %d objects, each for %d days", held.Deleted, kept)
	if held.Deleted > 0 {
		fmt.Fprintf(w, "; the first goes on %s", when(held.DeletedFirst.Add(lock.DeletedKept())))
	}
	fmt.Fprintln(w)
	// The grace is in days of 24 hours, as the manifest names it.
	days := func(n int) string {
		if n == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", n)
	}
	graceDays := func(d time.Duration) int { return int(d / (24 * time.Hour)) }
	fmt.Fprintf(w, "members leaving or removed whose data is still kept: %d, each for %s", held.Gone, days(max(graceDays(grace.Span), lock.Days)))
	if held.Gone > 0 {
		fmt.Fprintf(w, "; the first noted on %s", when(held.GoneFirst))
	}
	fmt.Fprintln(w)
	if grace.Waiting {
		fmt.Fprintf(w, "  the manifest names a grace of %s: the %s in force stay until %s\n", days(graceDays(grace.Next)), days(graceDays(grace.Span)), when(grace.NextAt))
	}
	fmt.Fprintf(w, "roots kept: %d\n", held.Roots)
	return nil
}

func storageHas(disk, dataDir string, floorGB int64, si object.StorageIndex) error {
	st, err := openStore(disk, dataDir, floorGB, nil)
	if err != nil {
		return err
	}
	defer st.Close()
	// An object is one owner's under the storage index; more than one
	// owner is a member storing under an index it saw another announce.
	owners, err := st.Owners(si)
	if err != nil {
		return err
	}
	if len(owners) == 0 {
		fmt.Println("nothing held")
		return nil
	}
	for _, owner := range owners {
		p, err := st.Has(owner, si)
		if err != nil {
			return err
		}
		if p == nil {
			continue
		}
		fmt.Printf("owner %s, descriptor %s\n", p.Owner, p.DescriptorHash.String()[:8])
		fmt.Printf("complete shares %v\n", p.Complete)
		for n, got := range p.Partial {
			fmt.Printf("partial share %d: %d segments\n", n, got)
		}
		if p.Tombstoned {
			fmt.Println("tombstoned")
		}
	}
	return nil
}

// storageDrop removes one share. Without an owner it is the share of
// whichever member holds that number under the storage index, which is
// one member unless two store under the same index.
func storageDrop(disk, dataDir string, floorGB int64, owner identity.Key, si object.StorageIndex, n uint8, reason string) error {
	st, err := openStore(disk, dataDir, floorGB, nil)
	if err != nil {
		return err
	}
	defer st.Close()
	if owner.IsZero() {
		owners, err := st.Owners(si)
		if err != nil {
			return err
		}
		var holding []identity.Key
		for _, o := range owners {
			p, err := st.Has(o, si)
			if err != nil {
				return err
			}
			if p == nil {
				continue
			}
			_, partial := p.Partial[n]
			complete := false
			for _, c := range p.Complete {
				complete = complete || c == n
			}
			if partial || complete {
				holding = append(holding, o)
			}
		}
		switch len(holding) {
		case 0:
			return fmt.Errorf("share %d of %s is not held here", n, si)
		case 1:
			owner = holding[0]
		default:
			return fmt.Errorf("%d members hold share %d under %s; say whose with --owner (storage has lists them)", len(holding), n, si)
		}
	}
	if err := st.Remove(owner, si, n, reason); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("share %d of %s is not held here", n, si)
		}
		return err
	}
	fmt.Printf("dropped share %d of %s; the census tells the hub within seconds\n", n, si)
	return nil
}
