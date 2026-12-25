package report

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

// retention is a storage device's statement of its lock, signed five
// minutes into a day.
func (w *world) retention(dev *identity.DeviceKey, seq uint64, day time.Time, change func(*statement.Retention)) []byte {
	st := statement.Retention{Head: statement.Head{Seq: seq, At: day.Add(5 * time.Minute)}, Days: 150, Since: from.Add(-9 * 24 * time.Hour), DaySeconds: 86400}
	if change != nil {
		change(&st)
	}
	return w.sent(statement.SignRetention(dev, w.certs[dev.ID()], st))
}

// locked is the world with a second storage device, and with its last
// revision asking for a retention lock of some days, or for none.
func locked(t *testing.T, days int) (*world, *identity.DeviceKey) {
	t.Helper()
	w := newWorld(t)
	two := deviceOf(0x41)
	c, err := identity.Issue(w.site, identity.Certificate{Network: network, Device: two.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: from.Add(-24 * time.Hour), Serial: 2})
	if err != nil {
		t.Fatal(err)
	}
	w.certs[two.ID()] = c
	text := w.yaml(11, true, "", w.op2) + fmt.Sprintf("  - member: site\n    device: %s\n    name: nas-two\n", two.ID())
	if days > 0 {
		asks := fmt.Sprintf("  signature_max_age_days: 30\n  retention_lock:\n    days: %d\n", days)
		if strings.Count(text, "  signature_max_age_days: 30\n") != 1 {
			t.Fatal("the manifest of the world has no line to put the lock after")
		}
		text = strings.Replace(text, "  signature_max_age_days: 30\n", asks, 1)
	}
	w.manifests[11] = w.signed(w.op2, text, w.since11.Add(-time.Minute))
	return w, two
}

// A network's report says what retention lock each storage device signed
// that it enforces, and how many of the last manifest's storage devices
// state what that manifest asks for. What counts is a statement: a device
// that stated nothing, less, or days that are not days, is not counted,
// and is shown as what it is.
func TestTheRetentionInAReport(t *testing.T) {
	day := func(n int) time.Time { return from.Add(time.Duration(n) * 24 * time.Hour) }
	printed := func(w *world, more ...entry) string {
		t.Helper()
		f := w.build(changes{entries: func(e []entry) []entry { return append(e, more...) }})
		res := Verify(f, w.trust())
		if !res.OK() {
			t.Fatalf("a report with retention statements does not check: %q", res.Problems)
		}
		for _, c := range res.Statements {
			if c.Listed.Kind == statement.KindRetention && (!c.Good || c.Signed == nil) {
				t.Errorf("the retention number %d is not good", c.Listed.Seq)
			}
		}
		var out bytes.Buffer
		Print(&out, res)
		return out.String()
	}
	section := func(text string) string {
		t.Helper()
		i := strings.Index(text, "\nRETENTION  ")
		j := strings.Index(text, "\nPLACEMENT  ")
		if i < 0 || j < i {
			t.Fatalf("the printed report has no retention between the inventories and the placement:\n%s", text)
		}
		return text[i+1 : j]
	}
	has := func(text string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("the retention lacks %q:\n%s", want, text)
			}
		}
	}

	// The manifest asks for 150 days. One device states them on two
	// days, the second time with a weaker lock that waits; the other
	// stated nothing.
	w, two := locked(t, 150)
	wait := day(24).Add(150 * 24 * time.Hour)
	text := section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), nil), "", 0},
		entry{statement.KindRetention, w.nas, 2, day(25).Add(6 * time.Minute), w.retention(w.nas, 2, day(25), func(r *statement.Retention) { r.NextDays, r.NextAt = 30, wait }), "", 0}))
	has(text,
		"RETENTION  the lock each storage device signed that it enforces: it drops nothing in less than those days\n",
		"  revision 11 asks for 150 days; 1 of its 2 storage devices state 150 days or more, 1 of them with a weaker lock that waits\n",
		"nas-one  "+w.nas.ID().Short()+"  2       2                  2026-12-26 00:05:00 UTC  150 days        2026-11-22  30 days from 2027-05-24 00:00:00 UTC\n",
		"nas-two  "+two.ID().Short()+"  0       0                  -                        nothing stated  -           -\n")

	// Both state it, one of them more: two of two, and nothing waits.
	text = section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), nil), "", 0},
		entry{statement.KindRetention, two, 1, day(22).Add(7 * time.Minute), w.retention(two, 1, day(22), func(r *statement.Retention) { r.Days = 365 }), "", 0}))
	has(text, "  revision 11 asks for 150 days; 2 of its 2 storage devices state 150 days or more\n", "365 days")
	if strings.Contains(text, "waits") || strings.Contains(text, "nothing stated") {
		t.Errorf("two devices that state the lock:\n%s", text)
	}

	// A device that states fewer days than the manifest asks for, one
	// that states none, and one that waits to have none at all.
	text = section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), func(r *statement.Retention) { r.Days = 31 }), "", 0},
		entry{statement.KindRetention, two, 1, day(22).Add(7 * time.Minute), w.retention(two, 1, day(22), func(r *statement.Retention) { r.Days, r.Since = 0, time.Time{} }), "", 0}))
	has(text, "  revision 11 asks for 150 days; 0 of its 2 storage devices state 150 days or more\n", "  31 days  ", "  no lock  ")
	text = section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), func(r *statement.Retention) { r.NextAt = wait }), "", 0}))
	has(text, "1 of its 2 storage devices state 150 days or more, 1 of them with a weaker lock that waits\n", "no lock from 2027-05-24 00:00:00 UTC\n")

	// A device started for a trial states days that are no days: it is
	// shown with the day it counts by, and is not counted.
	text = section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), func(r *statement.Retention) { r.DaySeconds = 20 }), "", 0}))
	has(text, "  revision 11 asks for 150 days; 0 of its 2 storage devices state 150 days or more\n", "150 days of 20s each, a trial's")

	// A manifest that asks for none: a device that still enforces one
	// says so, and is counted as stating one.
	w, two = locked(t, 0)
	text = section(printed(w))
	has(text, "  revision 11 asks for no retention lock; 0 of its 2 storage devices state one\n", "nas-one  "+w.nas.ID().Short()+"  0 ", "nas-two  "+two.ID().Short()+"  0 ")
	text = section(printed(w,
		entry{statement.KindRetention, two, 1, day(22).Add(7 * time.Minute), w.retention(two, 1, day(22), func(r *statement.Retention) { r.Days = 31 }), "", 0}))
	has(text, "  revision 11 asks for no retention lock; 1 of its 2 storage devices state one\n", "  31 days  ")
	// A device that states that it has no lock states none, where none
	// is asked for too.
	text = section(printed(w,
		entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), func(r *statement.Retention) { r.Days, r.Since = 0, time.Time{} }), "", 0},
		entry{statement.KindRetention, two, 1, day(22).Add(7 * time.Minute), w.retention(two, 1, day(22), func(r *statement.Retention) { r.Days = 31 }), "", 0}))
	has(text, "  revision 11 asks for no retention lock; 1 of its 2 storage devices state one\n", "  31 days  ", "  no lock  ")

	// A statement of a device the last manifest does not list as storage
	// is shown, under no storage's name, and counted for nothing.
	stray := deviceOf(0x42)
	c, err := identity.Issue(w.site, identity.Certificate{Network: network, Device: stray.ID(), Roles: []string{identity.RoleClient, identity.RoleStorage}, IssuedAt: from.Add(-24 * time.Hour), Serial: 3})
	if err != nil {
		t.Fatal(err)
	}
	w.certs[stray.ID()] = c
	text = section(printed(w,
		entry{statement.KindRetention, stray, 1, day(22).Add(8 * time.Minute), w.retention(stray, 1, day(22), nil), "", 0}))
	has(text, "0 of its 2 storage devices state one\n", "  -        "+stray.ID().Short()+"  1 ")

	// What the hub says became of comparing an inventory is not said of
	// a retention.
	w, _ = locked(t, 150)
	f := w.build(changes{entries: func(e []entry) []entry {
		return append(e, entry{statement.KindRetention, w.nas, 1, day(22).Add(6 * time.Minute), w.retention(w.nas, 1, day(22), nil), ComparedAgrees, 0})
	}})
	if res := Verify(f, w.trust()); res.OK() || !strings.Contains(strings.Join(res.Problems, "\n"), "is no inventory") {
		t.Errorf("a retention the record says was compared: %q", res.Problems)
	}
}
