package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

func size(n int64) string {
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

func moment(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") }

func dayOf(t time.Time) string { return t.UTC().Format("2006-01-02") }

// names turns keys into the names the report's last manifest gives them.
// A key the manifest does not know is shown as its first characters.
type names struct{ r *Result }

func (n names) member(k identity.Key) string {
	if m := n.r.Latest(); m != nil {
		if mem := m.MemberByKey(k); mem != nil {
			return mem.Name
		}
	}
	return k.Short()
}

// whose names the member a report is of, by the last of the report's
// manifests that lists it: a member that left in the month is in an
// earlier one.
func (n names) whose(k identity.Key) string {
	for i := len(n.r.Manifests) - 1; i >= 0; i-- {
		if mem := n.r.Manifests[i].MemberByKey(k); mem != nil {
			return mem.Name + " (" + k.Short() + ")"
		}
	}
	return k.Short()
}

func (n names) storage(device identity.Key) string {
	if m := n.r.Latest(); m != nil {
		for _, s := range m.Storage {
			if s.Device == device {
				return s.Name
			}
		}
	}
	return "-"
}

func (n names) hub(k identity.Key) string {
	if m := n.r.Latest(); m != nil {
		if h := m.HubByKey(k); h != nil && h.Name != "" {
			return h.Name + " (" + k.Short() + ")"
		}
	}
	return k.Short()
}

// perDevice gathers the statements of one kind by device, in the order of
// their numbers, leaving out the ones that do not read.
func perDevice(r *Result, kind string) (devices []identity.Key, by map[identity.Key][]Checked) {
	by = map[identity.Key][]Checked{}
	for _, c := range r.Statements {
		if c.Listed.Kind != kind || c.Signed == nil {
			continue
		}
		if _, seen := by[c.Listed.Device]; !seen {
			devices = append(devices, c.Listed.Device)
		}
		by[c.Listed.Device] = append(by[c.Listed.Device], c)
	}
	return devices, by
}

// Print writes a report for a person: what was checked and what it says.
// A report that does not check is printed too, under a line that says so,
// since what a file claims is worth seeing beside why it is not believed.
func Print(w io.Writer, r *Result) {
	if r.Record == nil {
		fmt.Fprintln(w, "This file does not check as an evidence report.")
		printProblems(w, r)
		return
	}
	rec, n := r.Record, names{r}
	if !r.OK() {
		fmt.Fprintln(w, "THIS REPORT DOES NOT CHECK. What follows is what the file says, not what was verified; the problems are at the end.")
		fmt.Fprintln(w)
	}
	// A member's report says whose it is before anything else, and what it
	// is not: nobody is to take a part for the whole.
	own := rec.OneMembers()
	if own {
		fmt.Fprintf(w, "Evidence report of the member %s of the network %s for %s (UTC)\n", n.whose(rec.Member), rec.Network, rec.From.UTC().Format("January 2006"))
		fmt.Fprintln(w, "one member's report: every row is that member's, and it says nothing of the network's other members")
	} else {
		fmt.Fprintf(w, "Evidence report of the network %s for %s (UTC)\n", rec.Network, rec.From.UTC().Format("January 2006"))
	}
	fmt.Fprintf(w, "signed by the hub %s on %s\n", n.hub(rec.Hub), moment(rec.Made))
	if rec.Made.Before(rec.To) {
		fmt.Fprintln(w, "made before the month ended: it says what the hub had until then")
	}
	if !rec.Recorded.IsZero() && rec.Recorded.After(rec.From) {
		fmt.Fprintf(w, "the hub's daily records begin on %s: the days devices were heard and the deletions are counted from then\n", dayOf(rec.Recorded))
	}

	fmt.Fprintln(w, "\nMANIFEST  the revisions in force in the month")
	for i, v := range rec.Revisions {
		line := fmt.Sprintf("  revision %d", v.Revision)
		if i < len(r.Signed) {
			line += "  signed " + moment(r.Signed[i])
		}
		if !v.Since.IsZero() {
			line += "  served by the hub since " + moment(v.Since)
		}
		if i < len(r.Signed) && !r.Began(i).After(rec.From) {
			line += "  in force when the month began"
		}
		fmt.Fprintln(w, line)
	}

	fmt.Fprintln(w, "\nBACKUPS  as each device signed them, a run of one backup set each")
	if devices, by := perDevice(r, statement.KindBackup); len(devices) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  MEMBER\tDEVICE\tRUNS\tENDED WELL\tPARTIAL\tFAILED\tDAYS WITH ONE THAT ENDED WELL\tLAST THAT ENDED WELL\tITS SNAPSHOT\tSETS")
		for _, d := range devices {
			var runs, done, partial, failed int
			days := map[string]bool{}
			var last, good *statement.Backup
			for _, c := range by[d] {
				st, err := c.Signed.Backup()
				if err != nil {
					continue
				}
				runs++
				switch {
				case st.Failed:
					failed++
				case st.Partial:
					partial++
				default:
					done++
					days[dayOf(st.At)] = true
					good = st
				}
				last = st
			}
			if last == nil {
				continue
			}
			when, holds := "none", "-"
			if good != nil {
				when, holds = moment(good.At), fmt.Sprintf("%d files, %s", good.Files, size(good.Bytes))
			}
			sets := fmt.Sprintf("%d, not every one backed up yet", last.Sets)
			if !last.Oldest.IsZero() {
				sets = fmt.Sprintf("%d, each backed up since %s", last.Sets, moment(last.Oldest))
			}
			fmt.Fprintf(t, "  %s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n", n.member(last.Member), d.Short(), runs, done, partial, failed, len(days), when, holds, sets)
		}
		_ = t.Flush()
	}

	fmt.Fprintln(w, "\nRESTORE TESTS  as each device signed them")
	if devices, by := perDevice(r, statement.KindRestoreTest); len(devices) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  MEMBER\tDEVICE\tTESTS\tPASSED\tLAST SIGNED\tREAD BACK\tOF\tWALK")
		for _, d := range devices {
			tests, passed := 0, 0
			var last *statement.RestoreTest
			for _, c := range by[d] {
				st, err := c.Signed.RestoreTest()
				if err != nil {
					continue
				}
				tests++
				if st.Sampled > 0 && st.Read == st.Sampled && st.Failed == 0 {
					passed++
				}
				last = st
			}
			if last == nil {
				continue
			}
			walk := "-"
			if !last.CycleSince.IsZero() {
				walk = fmt.Sprintf("%d files, %s since %s, of a walk of %d days", last.CycleFiles, size(last.CycleBytes), dayOf(last.CycleSince), last.CycleDays)
			}
			fmt.Fprintf(t, "  %s\t%s\t%d\t%d\t%s\t%d of %d, %s\t%d files, %s\t%s\n", n.member(last.Member), d.Short(), tests, passed, moment(last.At),
				last.Read, last.Sampled, size(last.ReadBytes), last.Files, size(last.Bytes), walk)
		}
		_ = t.Flush()
	}

	if own {
		fmt.Fprintln(w, "\nSCRUBS, INVENTORIES AND RETENTION  not in a member's report: they are what a storage device says of what it holds, which is every member's")
	} else {
		printStorage(w, r, n)
	}

	if own {
		fmt.Fprintln(w, "\nPLACEMENT  the member's objects when the report was made, as the hub's table had them")
	} else {
		fmt.Fprintln(w, "\nPLACEMENT  each member's objects when the report was made, as the hub's table had them")
	}
	if len(rec.Placement) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  MEMBER\tOBJECTS\tFULLY PLACED\tUNDER-PLACED\tUNREADABLE\tSIZE BEFORE CODING")
		for _, p := range rec.Placement {
			fmt.Fprintf(t, "  %s\t%d\t%d\t%d\t%d\t%s\n", n.member(p.Member), p.Objects, p.Placed, p.UnderPlaced, p.Unreadable, size(p.Bytes))
		}
		_ = t.Flush()
	}

	repairs, deletions, devices := "ordered by the hub in the month", "objects that storage devices first reported deleted in the month", "heard by the hub in the month"
	if own {
		repairs, deletions, devices = "of the member's objects, ordered by the hub in the month", "the member's objects that storage devices first reported deleted in the month", "the member's devices that the hub heard in the month"
	}
	fmt.Fprintf(w, "\nREPAIRS  %s: %d; done: %d; ended badly: %d\n", repairs, rec.Repairs.Ordered, rec.Repairs.Done, rec.Repairs.Failed)

	fmt.Fprintf(w, "\nDELETIONS  %s\n", deletions)
	if len(rec.Deletions) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, d := range rec.Deletions {
		fmt.Fprintf(w, "  %s: %d\n", n.member(d.Member), d.Objects)
	}

	fmt.Fprintf(w, "\nDEVICES  %s\n", devices)
	if len(rec.Devices) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		devices := append([]Device{}, rec.Devices...)
		sort.SliceStable(devices, func(i, j int) bool { return n.member(devices[i].Member) < n.member(devices[j].Member) })
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  MEMBER\tDEVICE\tSTORAGE\tROLES\tDAYS HEARD\tVERSION")
		for _, d := range devices {
			fmt.Fprintf(t, "  %s\t%s\t%s\t%s\t%d\t%s\n", n.member(d.Member), d.Device.Short(), n.storage(d.Device), strings.Join(d.Roles, ","), d.Days, d.Version)
		}
		_ = t.Flush()
	}

	fmt.Fprintln(w, "\nMISSING  statements a device numbered that the hub did not have in the month")
	if len(rec.Missing) == 0 {
		fmt.Fprintln(w, "  none")
	}
	for _, m := range rec.Missing {
		which := fmt.Sprintf("numbers %d to %d", m.First, m.Last)
		if m.First == m.Last {
			which = fmt.Sprintf("number %d", m.First)
		}
		fmt.Fprintf(w, "  %s, %s, of device %s\n", m.Kind, which, m.Device.Short())
	}

	fmt.Fprintln(w, "\nCHECKED")
	if r.OK() {
		fmt.Fprintf(w, "  the %d manifest revisions are signed by an operator you trust or by one the revision before names\n", len(rec.Revisions))
		fmt.Fprintln(w, "  the hub is a hub of those manifests, and the record is signed with its key")
		fmt.Fprintf(w, "  the %d statements are in the file as the record lists them, each signed by a device its member certified, the member in the manifest in force, the device not revoked\n", len(rec.Statements))
		fmt.Fprintln(w, "  nothing is in the file that the record does not list")
		if own {
			fmt.Fprintf(w, "  the member %s is a member of those manifests, every statement is of a device that member certified, and the record names no other member\n", n.whose(rec.Member))
		}
		fmt.Fprintln(w, "ok")
		return
	}
	printProblems(w, r)
}

func printProblems(w io.Writer, r *Result) {
	for _, p := range r.Problems {
		fmt.Fprintf(w, "  problem: %s\n", p)
	}
	if r.More > 0 {
		fmt.Fprintf(w, "  and %d more\n", r.More)
	}
}

// printStorage writes what the storage devices signed: their scrubs,
// their inventories and the retention lock each enforces. A whole
// network's report has them, and one member's has none of the three.
func printStorage(w io.Writer, r *Result, n names) {
	fmt.Fprintln(w, "\nSCRUBS  as each storage device signed them, a day each")
	if devices, by := perDevice(r, statement.KindScrub); len(devices) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  STORAGE\tDEVICE\tDAYS\tCHECKED\tFAILED\tUNREADABLE\tLAST DAY\tHELD THEN\tALL CHECKED SINCE")
		for _, d := range devices {
			var days, checked, failed, unreadable int64
			var last *statement.Scrub
			for _, c := range by[d] {
				st, err := c.Signed.Scrub()
				if err != nil {
					continue
				}
				days, checked, failed, unreadable = days+1, checked+st.Checked, failed+st.Failed, unreadable+st.Unreadable
				last = st
			}
			if last == nil {
				continue
			}
			since := "not yet"
			if !last.AllSince.IsZero() {
				since = dayOf(last.AllSince)
			}
			fmt.Fprintf(t, "  %s\t%s\t%d\t%d\t%d\t%d\t%s\t%d shares, %s\t%s\n", n.storage(d), d.Short(), days, checked, failed, unreadable, last.Day, last.Shares, size(last.Bytes), since)
		}
		_ = t.Flush()
	}

	fmt.Fprintln(w, "\nINVENTORIES  what each storage device signed that it holds, beside the hub's own table of its shares")
	if devices, by := perDevice(r, statement.KindInventory); len(devices) == 0 {
		fmt.Fprintln(w, "  none")
	} else {
		t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(t, "  STORAGE\tDEVICE\tSIGNED\tAGREE\tDIFFER\tNOT COMPARED\tLAST DAY\tHELD THEN")
		for _, d := range devices {
			var signed, agree, differ, not int
			var last *statement.Inventory
			for _, c := range by[d] {
				st, err := c.Signed.Inventory()
				if err != nil {
					continue
				}
				signed++
				switch c.Listed.Compared {
				case ComparedAgrees:
					agree++
				case ComparedDiffers:
					differ++
				default:
					not++
				}
				last = st
			}
			if last == nil {
				continue
			}
			var shares, bytes int64
			for _, o := range last.Owners {
				shares, bytes = shares+o.Shares, bytes+o.Bytes
			}
			fmt.Fprintf(t, "  %s\t%s\t%d\t%d\t%d\t%d\t%s\t%d shares of %d members, %s\n", n.storage(d), d.Short(), signed, agree, differ, not, last.Day, shares, len(last.Owners), size(bytes))
		}
		_ = t.Flush()
	}
	printRetention(w, r, n)
}

// lockOf is the retention lock as a storage device stated it, for a
// person: its days, and what a day is where the device does not count 24
// hours.
func lockOf(days int, st *statement.Retention) string {
	if days == 0 {
		return "no lock"
	}
	if !st.FullDays() {
		return fmt.Sprintf("%d days of %s each, a trial's", days, time.Duration(st.DaySeconds)*time.Second)
	}
	return fmt.Sprintf("%d days", days)
}

// printRetention writes the retention lock each storage device signed
// that it enforces, and how many of the storage devices of the last
// manifest state what that manifest asks for. Only a statement counts:
// what a manifest asks for is what an operator signed, and what a device
// states is what the device does. A device whose day is not 24 hours
// states no days anyone can count by, whatever their number.
func printRetention(w io.Writer, r *Result, n names) {
	fmt.Fprintln(w, "\nRETENTION  the lock each storage device signed that it enforces: it drops nothing in less than those days")
	devices, by := perDevice(r, statement.KindRetention)
	last := map[identity.Key]*statement.Retention{}
	signed, days := map[identity.Key]int{}, map[identity.Key]map[string]bool{}
	for _, d := range devices {
		days[d] = map[string]bool{}
		for _, c := range by[d] {
			st, err := c.Signed.Retention()
			if err != nil {
				continue
			}
			signed[d]++
			days[d][dayOf(st.At)] = true
			last[d] = st
		}
	}
	// The storage devices of the last manifest that stated nothing are
	// rows too: a lock nobody stated is one the report does not show.
	if m := r.Latest(); m != nil {
		want, state, wait := m.LockDays(), 0, 0
		for _, s := range m.Storage {
			st := last[s.Device]
			if st == nil {
				if _, seen := by[s.Device]; !seen {
					devices = append(devices, s.Device)
				}
				continue
			}
			if st.FullDays() && st.Days > 0 && st.Days >= want {
				state++
				if st.Waiting() {
					wait++
				}
			}
		}
		line := fmt.Sprintf("  revision %d asks for no retention lock; %d of its %d storage devices state one", m.Revision, state, len(m.Storage))
		if want > 0 {
			line = fmt.Sprintf("  revision %d asks for %d days; %d of its %d storage devices state %d days or more", m.Revision, want, state, len(m.Storage), want)
		}
		if wait > 0 {
			line += fmt.Sprintf(", %d of them with a weaker lock that waits", wait)
		}
		fmt.Fprintln(w, line)
	}
	if len(devices) == 0 {
		fmt.Fprintln(w, "  none")
		return
	}
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(t, "  STORAGE\tDEVICE\tSIGNED\tDAYS IT SIGNED ON\tLAST SIGNED\tENFORCES\tSINCE\tWAITING")
	for _, d := range devices {
		st := last[d]
		if st == nil {
			fmt.Fprintf(t, "  %s\t%s\t0\t0\t-\tnothing stated\t-\t-\n", n.storage(d), d.Short())
			continue
		}
		since, waiting := "-", "-"
		if !st.Since.IsZero() {
			since = dayOf(st.Since)
		}
		if st.Waiting() {
			waiting = fmt.Sprintf("%s from %s", lockOf(st.NextDays, st), moment(st.NextAt))
		}
		fmt.Fprintf(t, "  %s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n", n.storage(d), d.Short(), signed[d], len(days[d]), moment(st.At), lockOf(st.Days, st), since, waiting)
	}
	_ = t.Flush()
}
