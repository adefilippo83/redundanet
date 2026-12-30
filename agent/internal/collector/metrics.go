package collector

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The same numbers for a monitoring system, in the text format Prometheus
// reads. They are the status the page shows and nothing more: names the
// manifest carries, counts and bytes, and never an address, a path, a
// storage index or a key. A device is named as the manifest names it, and
// one the manifest does not name is counted and not listed.
//
// It is written here by hand: the format is a few lines, and a client
// library is a dependency in every agent's binary for one page of a hub.

// metrics is the answer to GET /metrics for a status.
func metrics(st Status) []byte {
	var b bytes.Buffer
	family := func(name, kind, help string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
	}
	value := func(name string, v float64, labels ...string) {
		b.WriteString(name)
		if len(labels) > 0 {
			b.WriteByte('{')
			for i := 0; i+1 < len(labels); i += 2 {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(labels[i])
				b.WriteString(`="`)
				b.WriteString(labelValue(labels[i+1]))
				b.WriteByte('"')
			}
			b.WriteByte('}')
		}
		b.WriteByte(' ')
		b.WriteString(strconv.FormatFloat(v, 'f', -1, 64))
		b.WriteByte('\n')
	}
	gauge := func(name, help string, v float64, labels ...string) {
		family(name, "gauge", help)
		value(name, v, labels...)
	}

	family("redundanet_hub_info", "gauge", "This hub: its name in the manifest, the version it runs and its network.")
	value("redundanet_hub_info", 1, "hub", st.HubName, "version", st.HubVersion, "network", st.Network)
	if up, err := time.ParseDuration(st.HubUptime); err == nil {
		gauge("redundanet_hub_uptime_seconds", "Seconds since this hub started.", up.Seconds())
	}
	gauge("redundanet_manifest_revision", "The manifest revision this hub has in force.", float64(st.ManifestRevision))
	gauge("redundanet_status_generated_timestamp_seconds", "When the status these numbers are of was computed.", float64(st.GeneratedAt.Unix()))

	states := map[string]int{"online": 0, "recent": 0, "down": 0, "dead": 0, "never": 0}
	clients := 0
	var servers []Device
	for _, d := range st.Devices {
		if !stores(d) {
			if d.State == "online" {
				clients++
			}
			continue
		}
		states[d.State]++
		if d.Name != "" {
			servers = append(servers, d)
		}
	}
	family("redundanet_storage_devices", "gauge", "Storage devices by state: online, recent (away under ten minutes), down, dead (counted as gone), never (listed and not yet seen).")
	for _, s := range sortedKeys(states) {
		value("redundanet_storage_devices", float64(states[s]), "state", s)
	}
	gauge("redundanet_client_devices_online", "Devices that are clients only and are on a channel to this hub.", float64(clients))

	if g := st.Grid; g != nil {
		family("redundanet_objects", "gauge", "Objects by state. An object that is not deleted is placed, under_placed or arriving (its shares are still coming in); unreadable is of the under_placed; deleted waits for its purge.")
		for _, x := range []struct {
			state string
			n     int
		}{{"placed", g.Placed}, {"under_placed", g.UnderPlaced}, {"unreadable", g.Unreadable}, {"arriving", g.Arriving}, {"deleted", g.Tombstoned}} {
			value("redundanet_objects", float64(x.n), "state", x.state)
		}
		if len(g.Spare) > 0 {
			family("redundanet_objects_can_lose", "gauge", "Objects that are not deleted and not still arriving, by how many storage devices each can lose, whichever they are, and still be read.")
			for _, k := range sortedKeys(g.Spare) {
				value("redundanet_objects_can_lose", float64(g.Spare[k]), "devices", k)
			}
		}
		gauge("redundanet_objects_surplus", "Objects with a share more than their encoding asks for.", float64(g.Surplus))
		gauge("redundanet_objects_conflicts", "Objects whose shares do not agree on what the object is.", float64(g.Conflicts))
		gauge("redundanet_shares_bytes", "Bytes of shares the storage devices hold.", float64(g.Bytes))
		gauge("redundanet_deleted_shares_bytes", "Bytes of shares still held of deleted objects: what their purge gives back.", float64(g.TombstonedBytes))
		family("redundanet_repair_objects", "gauge", "Objects by where their repair is: due, running, blocked (no server has room), beyond (too few shares to repair from).")
		for _, x := range []struct {
			state string
			n     int
		}{{"due", g.Repair}, {"running", g.RepairRunning}, {"blocked", g.RepairBlocked}, {"beyond", g.BeyondRepair}} {
			value("redundanet_repair_objects", float64(x.n), "state", x.state)
		}
		family("redundanet_repair_tasks_24h", "gauge", "Repair tasks that ended in the last 24 hours, by result.")
		value("redundanet_repair_tasks_24h", float64(g.RepairDone), "result", "done")
		value("redundanet_repair_tasks_24h", float64(g.RepairFailed), "result", "failed")
		if len(g.Without) > 0 {
			family("redundanet_without_member_objects", "gauge", "What the loss of every storage device of one member would leave of the objects that have a share there: no_spare could still be read and lose no further device, unreadable could not be read.")
			for _, w := range g.Without {
				value("redundanet_without_member_objects", float64(w.NoSpare), "member", w.Member, "left", "no_spare")
				value("redundanet_without_member_objects", float64(w.Unreadable), "member", w.Member, "left", "unreadable")
			}
		}
	}

	// One sample of each family for each storage device the manifest names.
	device := func(name, help string, of func(Device) (float64, bool)) {
		first := true
		for _, d := range servers {
			v, ok := of(d)
			if !ok {
				continue
			}
			if first {
				family(name, "gauge", help)
				first = false
			}
			value(name, v, "device", d.Name, "member", d.Member)
		}
	}
	device("redundanet_device_up", "1 while the storage device is on a channel to this hub.", func(d Device) (float64, bool) {
		return float64(boolInt(d.State == "online")), true
	})
	device("redundanet_device_last_seen_timestamp_seconds", "When this hub last heard the storage device.", func(d Device) (float64, bool) {
		if d.LastSeen == nil {
			return 0, false
		}
		return float64(d.LastSeen.Unix()), true
	})
	device("redundanet_device_disk_free_bytes", "Free bytes of the disk the store is on.", func(d Device) (float64, bool) {
		if d.FreeBytes == nil {
			return 0, false
		}
		return float64(*d.FreeBytes), true
	})
	device("redundanet_device_disk_total_bytes", "Size of the disk the store is on.", func(d Device) (float64, bool) {
		if d.TotalBytes == nil {
			return 0, false
		}
		return float64(*d.TotalBytes), true
	})
	device("redundanet_device_shares", "Complete shares the storage device holds.", func(d Device) (float64, bool) {
		return float64(d.Shares), d.FreeBytes != nil
	})
	device("redundanet_device_shares_bytes", "Bytes of the complete shares the storage device holds.", func(d Device) (float64, bool) {
		return float64(d.Stored), d.FreeBytes != nil
	})
	device("redundanet_device_checked_shares", "Complete shares the storage device read back and checked within the days it counts over (checked_days in status.json).", func(d Device) (float64, bool) {
		if d.Checked == nil {
			return 0, false
		}
		return float64(*d.Checked), true
	})
	family("redundanet_device_paths", "gauge", "Paths a storage device has to other devices, counted at its own end: direct, or through a hub's relay.")
	for _, d := range servers {
		if d.State != "online" {
			continue
		}
		value("redundanet_device_paths", float64(d.Direct), "device", d.Name, "member", d.Member, "path", "direct")
		value("redundanet_device_paths", float64(d.Relayed), "device", d.Name, "member", d.Member, "path", "relayed")
	}
	family("redundanet_device_info", "gauge", "The version a storage device runs.")
	for _, d := range servers {
		// The version is what the device says of itself: one that could
		// not be a version is left out.
		if d.Version != "" && len(d.Version) <= versionText {
			value("redundanet_device_info", 1, "device", d.Name, "member", d.Member, "version", d.Version)
		}
	}

	member := func(name, help string, of func(Member) (float64, bool)) {
		first := true
		for _, m := range st.Members {
			v, ok := of(m)
			if !ok {
				continue
			}
			if first {
				family(name, "gauge", help)
				first = false
			}
			value(name, v, "member", m.Name)
		}
	}
	member("redundanet_member_contribution_bytes", "What the member gives the network.", func(m Member) (float64, bool) {
		return float64(m.ContributionGB) * 1e9, true
	})
	member("redundanet_member_allocation_bytes", "What the member may store.", func(m Member) (float64, bool) {
		return float64(m.AllocationGB) * 1e9, true
	})
	member("redundanet_member_stored_bytes", "Bytes of the data the member has stored, before it is cut into shares.", func(m Member) (float64, bool) {
		return float64(m.StoredData), true
	})
	member("redundanet_member_objects", "Objects of the member that are not deleted.", func(m Member) (float64, bool) {
		return float64(m.Objects), true
	})
	member("redundanet_member_last_backup_timestamp_seconds", "The day of the member's newest backup, at midnight UTC.", func(m Member) (float64, bool) {
		t, err := time.Parse("2006-01-02", m.LastBackup)
		return float64(t.Unix()), err == nil
	})
	member("redundanet_member_restore_test_weeks", "Weeks in a row, counting back from this one, in which a restore test of the member passed.", func(m Member) (float64, bool) {
		return float64(m.VerifyStreak), m.LastVerified != ""
	})
	return b.Bytes()
}

// labelValue escapes a label's value as the format asks: the backslash,
// the quote and the line feed.
func labelValue(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
