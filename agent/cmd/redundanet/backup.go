package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// `backup` and `restore` are thin clients of the running agent's API, as
// the RFC's CLI section says: the agent does the work, the commands ask.

// runningLine is a run in progress as `backup list` prints it: how far it
// is once the run has counted its files, and what a run without a count
// always said otherwise.
func runningLine(p *backup.Progress) string {
	switch {
	case p.Phase == "counting":
		return fmt.Sprintf("running: counting, %d files so far", p.TotalFiles)
	case !p.Counted:
		return fmt.Sprintf("running: %s, %d files, %d bytes sent", p.Phase, p.Files, p.Uploaded)
	}
	line := fmt.Sprintf("running: %s, %d%%, %d of %d files", p.Phase, p.Percent, p.Files, max(p.TotalFiles, p.Files))
	if p.Work > 0 {
		line += fmt.Sprintf(", %d of %d bytes", min(p.Done, p.Work), p.Work)
	}
	line += fmt.Sprintf(", %d bytes sent", p.Uploaded)
	if left := api.TimeLeft(p.SecondsLeft); left != "" {
		line += ", " + strings.ToLower(left[:1]) + left[1:]
	}
	return line
}

// parseInterspersed parses flags that come before or after positional
// arguments, which is how people type `restore start DEV SNAP --to DIR`.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return positional, nil
		}
		i := 0
		for i < len(rest) && !strings.HasPrefix(rest[i], "-") {
			i++
		}
		positional = append(positional, rest[:i]...)
		if i == len(rest) {
			return positional, nil
		}
		args = rest[i:]
	}
}

func arg(pos []string, i int) string {
	if i < len(pos) {
		return pos[i]
	}
	return ""
}

func runBackup(args []string) error {
	if len(args) == 0 {
		return errors.New("backup: a subcommand is needed: add, remove, list, run, verify, cleanup, rebalance, limit, schedule, retention, exclude")
	}
	fs := flag.NewFlagSet("backup "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	exclude := fs.String("exclude", "", "add: comma-separated excludes beside the defaults (base-name globs or relative prefixes)")
	dryRun := fs.Bool("dry-run", false, "cleanup: count what would be deleted and delete nothing")
	force := fs.Bool("force", false, "cleanup: lift the bound on how much one run may delete")
	upload := fs.Int("upload", -1, "limit: kilobytes per second this device sends over the mesh, 0 for no cap")
	every := fs.String("every", "", "schedule: between runs of each set, for example 24h (at most hourly)")
	verifyEvery := fs.String("verify-every", "", "schedule: between restore tests, for example 168h (at most daily)")
	verifyFor := fs.String("verify-for", "", "schedule: how long one restore test goes on reading, for example 10m (a minute to a day)")
	cleanupEvery := fs.String("cleanup-every", "", "schedule: between cleanups, for example 168h (at most daily)")
	days := fs.Int("days", -1, "retention: keep everything this many days")
	daily := fs.Int("daily", -1, "retention: then one snapshot a day for this many days")
	weekly := fs.Int("weekly", -1, "retention: then one a week for this many weeks")
	monthly := fs.Int("monthly", -1, "retention: then one a month for this many months")
	download := fs.Int("download", -1, "limit: kilobytes per second this device receives over the mesh, 0 for no cap")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	switch args[0] {
	case "add":
		if len(pos) < 2 {
			return errors.New("usage: backup add NAME FOLDER [FOLDER...] [--exclude a,b]")
		}
		set := backup.Set{Name: arg(pos, 0), Folders: pos[1:]}
		if *exclude != "" {
			set.Excludes = strings.Split(*exclude, ",")
		}
		if err := c.BackupAdd(ctx, set); err != nil {
			return err
		}
		fmt.Printf("set %s saved: %s\n", set.Name, strings.Join(set.Folders, ", "))
		return nil
	case "remove":
		if len(pos) != 1 {
			return errors.New("usage: backup remove NAME")
		}
		return c.BackupRemove(ctx, arg(pos, 0))
	case "list":
		st, err := c.Backups(ctx)
		if err != nil {
			return err
		}
		if len(st.Sets) == 0 {
			fmt.Println("no backup set; add one with: redundanet backup add NAME FOLDER")
			return nil
		}
		for _, rs := range st.Runs {
			var set *backup.Set
			for i := range st.Sets {
				if st.Sets[i].Name == rs.Set {
					set = &st.Sets[i]
				}
			}
			fmt.Printf("%s: %s\n", rs.Set, strings.Join(set.Folders, ", "))
			for _, n := range rs.Needs {
				fmt.Printf("  needs attention: %s\n", n)
			}
			switch {
			case rs.Running && rs.Progress != nil:
				fmt.Printf("  %s\n", runningLine(rs.Progress))
			case rs.LastErr != "":
				fmt.Printf("  last run %s failed: %s\n", rs.LastAt.Format(time.RFC3339), rs.LastErr)
			case rs.Last != nil:
				s := rs.Last.Snapshot
				fmt.Printf("  last run %s: %d files, %d bytes, %d sent, %d skipped%s, root %d\n", rs.LastAt.Format(time.RFC3339), s.Files, s.Bytes, s.Uploaded, s.Skipped, map[bool]string{true: ", partial", false: ""}[s.Partial], rs.Last.RootVersion)
				if why := rs.Last.SkipReasons(); why != "" {
					fmt.Printf("  skipped: %s\n", why)
				}
			default:
				fmt.Println("  not run yet")
			}
		}
		fmt.Printf("every %s; restore test every %s, reading for up to %s; cleanup every %s\n", st.Every, st.VerifyEvery, st.VerifyFor, st.CleanupEvery)
		fmt.Printf("retention: everything %d days, then daily for %d days, weekly for %d weeks, monthly for %d months\n", st.Retention.Days, st.Retention.Daily, st.Retention.Weekly, st.Retention.Monthly)
		if b := st.Budget; b != nil {
			fmt.Printf("allocation: %.1f of %d GB used", b.UsedGB, b.AllowedGB)
			if b.Exhausted {
				fmt.Print(" (used up: prune snapshots or ask the operator for a larger allocation)")
			} else if b.Answered < b.Servers {
				fmt.Printf(" (from %d of %d servers)", b.Answered, b.Servers)
			}
			fmt.Println()
		}
		if st.UploadKBps > 0 || st.DownloadKBps > 0 {
			fmt.Printf("bandwidth: upload %s, download %s\n", capWord(st.UploadKBps), capWord(st.DownloadKBps))
		}
		if v := st.LastVerify; v != nil {
			fmt.Printf("last verified restore %s: %d of %d files read back, %d compared with unchanged sources, %d failed\n", v.At.Format(time.RFC3339), v.Verified, v.Sampled, v.Compared, len(v.Failed))
			if v.UnderToken > 0 {
				fmt.Printf("  %d objects of the files read back were under a delete token; %d brought back\n", v.UnderToken, v.BroughtBack)
			}
		}
		if c := st.LastCleanup; c != nil && !c.DryRun && (c.UnderToken > 0 || c.Missing > 0) {
			fmt.Printf("last cleanup %s: %d objects the snapshots use were under a delete token, %d brought back; %d are held by no server\n", c.At.Format(time.RFC3339), c.UnderToken, c.BroughtBack, c.Missing)
		}
		// How far the tests have walked through what the sets hold.
		if c := st.Coverage; c != nil && c.Files > 0 {
			fmt.Printf("restore tests have read back %d of %d files, %s of %s, since %s; a walk through all of them is meant to take %d days\n",
				c.DoneFiles, c.Files, humanBytes(c.DoneBytes), humanBytes(c.Bytes), c.Since.Format("2006-01-02"), c.Days)
		}
		if st.VerifyStreak > 0 {
			fmt.Printf("restore tests passing %d weeks in a row\n", st.VerifyStreak)
		}
		for i, v := range st.Verifications {
			if i == 0 {
				fmt.Println("restore tests:")
			}
			result := "passed"
			if !v.Passed() {
				result = fmt.Sprintf("%d failed", len(v.Failed))
			}
			fmt.Printf("  %s  snapshot %s: %d of %d read back, %d compared, %s\n", v.At.Format("2006-01-02 15:04"), v.Snapshot, v.Verified, v.Sampled, v.Compared, result)
		}
		return nil
	case "run":
		if err := c.BackupRun(ctx, arg(pos, 0)); err != nil {
			return err
		}
		fmt.Println("backup requested; follow it with: redundanet backup list")
		return nil
	case "verify":
		if err := c.BackupVerify(ctx); err != nil {
			return err
		}
		fmt.Println("restore test requested; the result shows in: redundanet backup list")
		return nil
	case "cleanup":
		lctx, lcancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer lcancel()
		rep, err := c.BackupCleanup(lctx, *dryRun, *force)
		if err != nil {
			return err
		}
		what := "deleted"
		if rep.DryRun {
			what = "would be deleted"
		}
		fmt.Printf("roots: %d walked from %d of %d servers; %d objects reachable; %d held for the member\n", rep.Roots, rep.RootsAnswered, rep.Servers, rep.Reachable, rep.Listed)
		fmt.Printf("garbage: %d; %s: %d; waiting out the immunity: %d; holders not all answering: %d; failed: %d\n", rep.Garbage, what, rep.Tombstoned, rep.Recent, rep.Incomplete, rep.Failed)
		switch {
		case rep.DryRun && (rep.UnderToken > 0 || rep.Missing > 0):
			fmt.Printf("referenced but under a delete token, would be brought back: %d; referenced but held by no server: %d\n", rep.UnderToken, rep.Missing)
		case rep.UnderToken > 0 || rep.Missing > 0:
			fmt.Printf("referenced but under a delete token: %d; brought back: %d; referenced but held by no server: %d\n", rep.UnderToken, rep.BroughtBack, rep.Missing)
		}
		if rep.Error != "" {
			return errors.New(rep.Error)
		}
		return nil
	case "schedule":
		if *every == "" && *verifyEvery == "" && *verifyFor == "" && *cleanupEvery == "" {
			return errors.New("usage: backup schedule [--every 24h] [--verify-every 168h] [--verify-for 10m] [--cleanup-every 168h]")
		}
		var s api.Settings
		if *every != "" {
			s.Every = every
		}
		if *verifyEvery != "" {
			s.VerifyEvery = verifyEvery
		}
		if *verifyFor != "" {
			s.VerifyFor = verifyFor
		}
		if *cleanupEvery != "" {
			s.CleanupEvery = cleanupEvery
		}
		if err := c.Settings(ctx, s); err != nil {
			return err
		}
		fmt.Println("schedule saved; the scheduler uses it from now")
		return nil
	case "retention":
		if *days < 0 && *daily < 0 && *weekly < 0 && *monthly < 0 {
			return errors.New("usage: backup retention [--days N] [--daily N] [--weekly N] [--monthly N]")
		}
		st, err := c.Backups(ctx)
		if err != nil {
			return err
		}
		ret := st.Retention
		for v, dst := range map[*int]*int{days: &ret.Days, daily: &ret.Daily, weekly: &ret.Weekly, monthly: &ret.Monthly} {
			if *v >= 0 {
				*dst = *v
			}
		}
		if err := c.Settings(ctx, api.Settings{Retention: &ret}); err != nil {
			return err
		}
		fmt.Printf("retention: everything %d days, then daily for %d days, weekly for %d weeks, monthly for %d months\n", ret.Days, ret.Daily, ret.Weekly, ret.Monthly)
		return nil
	case "exclude":
		if len(pos) != 1 {
			return errors.New("usage: backup exclude NAME --exclude a,b   (replaces the set's own excludes; --exclude \"\" clears them)")
		}
		var excludes []string
		for _, e := range strings.Split(*exclude, ",") {
			if e = strings.TrimSpace(e); e != "" {
				excludes = append(excludes, e)
			}
		}
		if err := c.BackupExcludes(ctx, arg(pos, 0), excludes); err != nil {
			return err
		}
		fmt.Printf("excludes of %s: %s\n", arg(pos, 0), strings.Join(append([]string{}, excludes...), ", "))
		return nil
	case "limit":
		if *upload < 0 && *download < 0 {
			return errors.New("usage: backup limit [--upload KBPS] [--download KBPS] (kilobytes per second, 0 for no cap)")
		}
		// The caps are the device's: a storage node that holds no key
		// has them and no backup settings. An agent from before the
		// request has them in its backup settings.
		up, down := 0, 0
		if l, err := c.Limits(ctx); err == nil {
			up, down = l.UploadKBps, l.DownloadKBps
		} else {
			st, serr := c.Backups(ctx)
			if serr != nil {
				return serr
			}
			up, down = st.UploadKBps, st.DownloadKBps
		}
		if *upload >= 0 {
			up = *upload
		}
		if *download >= 0 {
			down = *download
		}
		if err := c.BackupLimit(ctx, up, down); err != nil {
			return err
		}
		fmt.Printf("bandwidth: upload %s, download %s\n", capWord(up), capWord(down))
		return nil
	case "rebalance":
		lctx, lcancel := context.WithTimeout(context.Background(), 12*time.Hour)
		defer lcancel()
		st, err := c.BackupRebalance(lctx)
		if err != nil {
			return err
		}
		if st.Nothing {
			fmt.Println("nothing to convert: no encoding transition in the manifest, or no backup yet")
			return nil
		}
		fmt.Printf("%s to %s: %d of %d snapshots converted, %d objects re-encoded, %d bytes\n", st.From, st.To, st.Done, st.Snapshots, st.Objects, st.Bytes)
		if st.Err != "" {
			return errors.New(st.Err)
		}
		return nil
	}
	return fmt.Errorf("backup: unknown subcommand %q", args[0])
}

// capWord words one cap.
func capWord(kbps int) string {
	if kbps <= 0 {
		return "no cap"
	}
	return fmt.Sprintf("%d kB/s", kbps)
}

func runRestore(args []string) error {
	if len(args) == 0 {
		return errors.New("restore: a subcommand is needed: list, browse, start, status")
	}
	fs := flag.NewFlagSet("restore "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	to := fs.String("to", "", "start: the directory to restore into")
	overwrite := fs.Bool("overwrite", false, "start: replace files that exist")
	pos, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return err
	}
	c, err := localClient(*dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch args[0] {
	case "list":
		l, err := c.RestoreList(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("roots from %d of %d servers\n", l.Answered, l.Servers)
		for _, d := range l.Devices {
			fmt.Printf("device %s (root version %d)\n", d.Device.String(), d.Version)
			if d.Err != "" {
				fmt.Printf("  %s\n", d.Err)
				continue
			}
			for _, s := range d.Index.Snapshots {
				fmt.Printf("  %s  set %s, %d files, %d bytes%s\n", s.ID, s.Set, s.Files, s.Bytes, map[bool]string{true: ", partial", false: ""}[s.Partial])
			}
		}
		return nil
	case "browse":
		if len(pos) < 2 {
			return errors.New("usage: restore browse DEVICE SNAPSHOT [PATH]")
		}
		entry, d, err := c.RestoreBrowse(ctx, arg(pos, 0), arg(pos, 1), arg(pos, 2))
		if err != nil {
			return err
		}
		if d == nil {
			fmt.Printf("%s %s %d bytes\n", entry.Kind, entry.NameString(), entry.Size)
			return nil
		}
		for _, e := range d.Entries {
			switch e.Kind {
			case snapshot.KindDir:
				fmt.Printf("dir      %s/  (%d files, %d bytes)\n", e.NameString(), e.Entries, e.Bytes)
			case snapshot.KindFile:
				fmt.Printf("file     %s  %d bytes\n", e.NameString(), e.Size)
			case snapshot.KindSymlink:
				fmt.Printf("symlink  %s -> %s\n", e.NameString(), e.Target)
			default:
				fmt.Printf("skipped  %s  (%s)\n", e.NameString(), e.Reason)
			}
		}
		return nil
	case "start":
		if len(pos) < 2 || *to == "" {
			return errors.New("usage: restore start DEVICE SNAPSHOT [PATH] --to DIR [--overwrite]")
		}
		if err := c.RestoreStart(ctx, api.RestoreRequest{Device: arg(pos, 0), Snapshot: arg(pos, 1), Path: arg(pos, 2), Target: *to, Overwrite: *overwrite}); err != nil {
			return err
		}
		fmt.Println("restore started; follow it with: redundanet restore status")
		return nil
	case "status":
		st, err := c.Backups(ctx)
		if err != nil {
			return err
		}
		r := st.Restore
		switch {
		case r == nil:
			fmt.Println("no restore yet")
		case r.Running:
			fmt.Printf("running: %s from snapshot %s to %s\n", r.Path, r.Snap, r.Target)
		case r.Err != "":
			fmt.Printf("failed: %s\n", r.Err)
		default:
			fmt.Printf("done %s: %d files, %d bytes, %d directories, %d symlinks to %s\n", r.At.Format(time.RFC3339), r.Report.Files, r.Report.Bytes, r.Report.Dirs, r.Report.Symlinks, r.Target)
			for _, e := range r.Report.Exceptions {
				fmt.Printf("  exception: %s\n", e)
			}
			if len(r.Report.Exceptions) > 0 {
				fmt.Println("complete with exceptions")
			}
		}
		return nil
	}
	return fmt.Errorf("restore: unknown subcommand %q", args[0])
}

var _ = os.Stdout

// humanBytes writes a size in the unit that fits it, in thousands.
func humanBytes(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d B", n)
	}
	v, unit := float64(n), ""
	for _, u := range []string{"kB", "MB", "GB", "TB", "PB"} {
		v, unit = v/1000, u
		if v < 999.5 {
			break
		}
	}
	if v < 9.95 {
		return fmt.Sprintf("%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}
