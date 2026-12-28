package collector

import (
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// What the hub remembers of the network: one row a day of what it saw,
// one row a day for each storage device, and a short list of what
// happened. It is this hub's own record, of what this hub heard. A device
// sends every hub its heartbeat, so each hub of a network keeps a whole
// record by itself, a hub that stands by included; nothing is handed from
// one to another, and two hubs may differ about a day on which a device
// had a channel to one of them only.
//
// It is kept at the grain the page shows: days. Of a storage device a day
// holds how many of the hub's samples found it on a channel, and of the
// devices that are clients only nothing is kept: when a laptop is open is
// its owner's business. A sample is taken while the hub runs, so a day the
// hub was down for is a day without a record, not a day a device was away.
//
// The record is a file of its own, beside the placement table and not in
// it: a write to that table makes the next reading of every share, and
// this one is written every few minutes. A hub that goes back to the
// version before leaves the file alone.

// sampleEvery is how often the hub notes what it sees. A trial of many
// days at once sets it wider.
var sampleEvery = 5 * time.Minute

// gapAfter is how long without a sample is a hub that was not running:
// longer than an update of the hub takes, which is no event.
func gapAfter() time.Duration { return 4 * sampleEvery }

const (
	// deviceDaysKept and eventsKept are how long a storage device's days
	// and the list of what happened are kept. The network's own days are
	// kept on: a row a day.
	deviceDaysKept = 400
	eventsKept     = 90
	// historyDays is how many of the network's days history.json gives,
	// and pageDays how many the page draws.
	historyDays = 400
	pageDays    = 90
	// eventsGiven is how many of the newest events history.json gives.
	eventsGiven = 200
	// versionText is the longest version of a device that a line of what
	// happened repeats.
	versionText = 40
)

type history struct {
	mu     sync.Mutex
	db     *sql.DB
	closed bool // nothing is noted and nothing read from then on
}

func openHistory(path string) (*history, error) {
	dsn := ":memory:"
	if path != "" {
		dsn = path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		// A day is its number since 1970 in UTC. Of the samples of a day,
		// warn and bad count the ones whose verdict was that; online is the
		// storage devices on a channel summed over the samples; the rest
		// is what the day's last sample saw.
		`CREATE TABLE IF NOT EXISTS net_days (day INTEGER PRIMARY KEY, samples INTEGER NOT NULL, warn INTEGER NOT NULL, bad INTEGER NOT NULL,
			online INTEGER NOT NULL, storage INTEGER NOT NULL, objects INTEGER NOT NULL, bytes INTEGER NOT NULL, data_bytes INTEGER NOT NULL,
			free INTEGER NOT NULL, total INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS device_days (day INTEGER NOT NULL, device BLOB NOT NULL, seen INTEGER NOT NULL, samples INTEGER NOT NULL,
			PRIMARY KEY (day, device))`,
		`CREATE INDEX IF NOT EXISTS device_days_device ON device_days(device)`,
		// away is the storage devices that are not on a channel, since when,
		// and whether the list of events was told that one counts no more.
		`CREATE TABLE IF NOT EXISTS away (device BLOB PRIMARY KEY, since INTEGER NOT NULL, told INTEGER NOT NULL DEFAULT 0)`,
		// An event about a device is kept to the day (day_only): the others
		// are the hub's own or the whole network's, to the minute.
		`CREATE TABLE IF NOT EXISTS events (id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, day_only INTEGER NOT NULL,
			kind TEXT NOT NULL, text TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	} {
		if _, err := db.Exec(q); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("collector: history: %w", err)
		}
	}
	return &history{db: db}, nil
}

func (h *history) close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	return h.db.Close()
}

// sample is what one look at the network found.
type sample struct {
	at         time.Time
	verdict    string // the page's: ok, warn, bad, or "" before placement is tracked
	devices    []sampleDevice
	objects    int // not deleted
	bytes      int64
	dataBytes  int64
	free       uint64
	total      uint64
	due        int // objects a repair is due for, and tasks running
	unreadable int
	revision   uint64
	version    string // the hub's
	deadAfter  time.Duration
}

// sampleDevice is one storage device the manifest lists.
type sampleDevice struct {
	device   identity.Key
	name     string
	state    string // as on the page
	version  string
	lastSeen time.Time
}

func dayOf(t time.Time) int64 { return t.Unix() / 86400 }

func dayName(day int64) string { return time.Unix(day*86400, 0).UTC().Format("2006-01-02") }

// record notes a sample: the day's rows, and what happened since the one
// before.
func (h *history) record(s sample) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	tx, err := h.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	meta := map[string]string{}
	rows, err := tx.Query(`SELECT key, value FROM meta`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return err
		}
		meta[k] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	set := func(k, v string) error {
		if meta[k] == v {
			return nil
		}
		meta[k] = v
		_, err := tx.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v)
		return err
	}
	event := func(dayOnly bool, kind, text string) error {
		_, err := tx.Exec(`INSERT INTO events (at, day_only, kind, text) VALUES (?, ?, ?, ?)`, s.at.Unix(), boolInt(dayOnly), kind, text)
		return err
	}
	now, day := s.at.Unix(), dayOf(s.at)
	// The first sample of a record says what is there and tells of no
	// change: nothing is known of the time before.
	first := meta["last"] == ""
	if first {
		text := "This hub began keeping its history."
		if s.version != "" {
			text = "This hub began keeping its history, on version " + s.version + "."
		}
		if err := event(false, "hub", text); err != nil {
			return err
		}
	} else {
		if last, err := strconv.ParseInt(meta["last"], 10, 64); err == nil && now-last > int64(gapAfter()/time.Second) {
			if err := event(false, "hub", "This hub was not running for "+span(time.Duration(now-last)*time.Second)+"."); err != nil {
				return err
			}
		}
		if s.version != "" && meta["version"] != s.version {
			if err := event(false, "hub", "This hub runs version "+s.version+"."); err != nil {
				return err
			}
		}
		if rev := strconv.FormatUint(s.revision, 10); s.revision != 0 && meta["revision"] != rev {
			if err := event(false, "manifest", "Manifest revision "+rev+" is in force."); err != nil {
				return err
			}
		}
	}
	if err := set("last", strconv.FormatInt(now, 10)); err != nil {
		return err
	}
	if s.version != "" {
		if err := set("version", s.version); err != nil {
			return err
		}
	}
	if s.revision != 0 {
		if err := set("revision", strconv.FormatUint(s.revision, 10)); err != nil {
			return err
		}
	}
	// Repair that is due, and objects that cannot be read: told when they
	// begin and when they end, with how long they lasted.
	for _, w := range []struct {
		key, kind   string
		n           int
		begin, done string
	}{
		{"due_since", "repair", s.due, "Repair is due for %s.", "Nothing waits for repair any more, after %s."},
		{"unreadable_since", "unreadable", s.unreadable, "%s cannot be read.", "Every object can be read again, after %s."},
	} {
		since := meta[w.key]
		switch {
		case w.n > 0 && since == "":
			if err := set(w.key, strconv.FormatInt(now, 10)); err != nil {
				return err
			}
			if !first {
				if err := event(false, w.kind, fmt.Sprintf(w.begin, count(w.n, "object"))); err != nil {
					return err
				}
			}
		case w.n == 0 && since != "":
			if err := set(w.key, ""); err != nil {
				return err
			}
			if at, err := strconv.ParseInt(since, 10, 64); err == nil {
				if err := event(false, w.kind, fmt.Sprintf(w.done, span(time.Duration(now-at)*time.Second))); err != nil {
					return err
				}
			}
		}
	}
	// The storage devices: the day's count for each, and who went and who
	// came back.
	online, fleet, mixed := 0, "", false
	for _, d := range s.devices {
		on := d.state == "online"
		if on {
			online++
			switch {
			case d.version == "" || len(d.version) > versionText:
				// What a device says its version is goes into a line
				// of the record only when it could be one.
				mixed = true
			case fleet == "":
				fleet = d.version
			case fleet != d.version:
				mixed = true
			}
		}
		var known int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM device_days WHERE device = ? LIMIT 1)`, d.device[:]).Scan(&known); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO device_days (day, device, seen, samples) VALUES (?, ?, ?, 1)
			ON CONFLICT(day, device) DO UPDATE SET seen = seen + excluded.seen, samples = samples + 1`, day, d.device[:], boolInt(on)); err != nil {
			return err
		}
		if known == 0 && !first {
			if err := event(true, "device", d.name+" is a storage device of the network now."); err != nil {
				return err
			}
		}
		var since int64
		var told bool
		err := tx.QueryRow(`SELECT since, told FROM away WHERE device = ?`, d.device[:]).Scan(&since, &told)
		gone := err == nil
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		switch {
		case on && gone:
			if _, err := tx.Exec(`DELETE FROM away WHERE device = ?`, d.device[:]); err != nil {
				return err
			}
			if away := time.Duration(now-since) * time.Second; away >= downAfter {
				if err := event(true, "device", d.name+" was away for "+span(away)+"."); err != nil {
					return err
				}
			}
		case !on && !gone && d.state != "never":
			from := now
			if !d.lastSeen.IsZero() && d.lastSeen.Unix() < now {
				from = d.lastSeen.Unix()
			}
			// A device that is dead when the record begins is not news.
			if _, err := tx.Exec(`INSERT INTO away (device, since, told) VALUES (?, ?, ?)`, d.device[:], from, boolInt(first && d.state == "dead")); err != nil {
				return err
			}
		case !on && gone && !told && d.state == "dead":
			if _, err := tx.Exec(`UPDATE away SET told = 1 WHERE device = ?`, d.device[:]); err != nil {
				return err
			}
			if err := event(true, "device", d.name+" has been away for "+span(time.Duration(now-since)*time.Second)+" and counts no more: the shares it holds are made again elsewhere."); err != nil {
				return err
			}
		}
	}
	if fleet != "" && !mixed {
		if !first && meta["fleet"] != fleet {
			if err := event(false, "version", "Every storage device that is online runs version "+fleet+"."); err != nil {
				return err
			}
		}
		if err := set("fleet", fleet); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO net_days (day, samples, warn, bad, online, storage, objects, bytes, data_bytes, free, total)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(day) DO UPDATE SET samples = samples + 1, warn = warn + excluded.warn, bad = bad + excluded.bad, online = online + excluded.online,
			storage = excluded.storage, objects = excluded.objects, bytes = excluded.bytes, data_bytes = excluded.data_bytes,
			free = excluded.free, total = excluded.total`,
		day, boolInt(s.verdict == "warn"), boolInt(s.verdict == "bad"), online, len(s.devices), s.objects, s.bytes, s.dataBytes, int64(s.free), int64(s.total)); err != nil {
		return err
	}
	// Once a day what is older than the record keeps goes.
	if today := strconv.FormatInt(day, 10); meta["pruned"] != today {
		if _, err := tx.Exec(`DELETE FROM device_days WHERE day < ?`, day-deviceDaysKept); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM events WHERE at < ?`, now-eventsKept*86400); err != nil {
			return err
		}
		if err := set("pruned", today); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// count is "1 object" or "12 objects".
func count(n int, word string) string {
	return num(n) + " " + plural(n, word)
}

// span is a length of time in the words of the page: to five minutes under
// an hour, to the hour under two days, in days above.
func span(d time.Duration) string {
	switch {
	case d < 5*time.Minute:
		return "a few minutes"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes())/5*5)
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// History is history.json: this hub's record of the network, day by day.
// It holds counts and names the manifest already carries, and never an
// address, a path, a storage index or a key the manifest does not list.
type History struct {
	Network     string    `json:"network"`
	Hub         string    `json:"hub"`
	HubName     string    `json:"hub_name,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
	// Since is the first day this hub has a record of, "" when none yet.
	Since string `json:"since,omitempty"`
	// SampleSeconds is how far apart the hub's samples are: a day's counts
	// times this are seconds.
	SampleSeconds int             `json:"sample_seconds"`
	Days          []NetDay        `json:"days"`
	Devices       []DeviceHistory `json:"devices"`
	Events        []Event         `json:"events"`
}

// NetDay is one day of the network as this hub saw it.
type NetDay struct {
	Day     string `json:"day"`     // 2006-01-02, UTC
	Samples int    `json:"samples"` // looks the hub took that day
	// Warn and Bad are the samples at which the network was repairing or
	// waiting for a storage device, and at which an object needed
	// attention: the verdicts of the page.
	Warn int `json:"warn"`
	Bad  int `json:"bad"`
	// Online is the storage devices on a channel, summed over the samples:
	// divided by Samples, how many were on in the mean.
	Online  int `json:"online"`
	Storage int `json:"storage"` // storage devices the manifest listed
	// What the day's last sample saw.
	Objects   int    `json:"objects"`
	Bytes     int64  `json:"bytes"`      // of shares
	DataBytes int64  `json:"data_bytes"` // of the data they hold
	Free      uint64 `json:"free_bytes"`
	Total     uint64 `json:"total_bytes"`
}

// DeviceHistory is one storage device's days.
type DeviceHistory struct {
	Device string      `json:"device"`
	Name   string      `json:"name"`
	Member string      `json:"member"`
	Days   []DeviceDay `json:"days"`
}

// DeviceDay is one day of a storage device: of the hub's samples that
// day, how many found it on a channel.
type DeviceDay struct {
	Day     string `json:"day"`
	Seen    int    `json:"seen"`
	Samples int    `json:"samples"`
}

// Event is one line of what happened. At is a day for what a device did
// and a time to the minute for the rest.
type Event struct {
	At   string `json:"at"`
	Kind string `json:"kind"` // hub, manifest, version, repair, unreadable, device
	Text string `json:"text"`
}

// read is the record as history.json gives it, for the storage devices of
// st.
func (h *history) read(st Status) (History, error) {
	out := History{Network: st.Network, Hub: st.Hub, HubName: st.HubName, GeneratedAt: st.GeneratedAt, SampleSeconds: int(sampleEvery / time.Second),
		Days: []NetDay{}, Devices: []DeviceHistory{}, Events: []Event{}}
	today := dayOf(st.GeneratedAt)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return out, nil
	}
	var since sql.NullInt64
	if err := h.db.QueryRow(`SELECT MIN(day) FROM net_days`).Scan(&since); err != nil {
		return out, err
	}
	if since.Valid {
		out.Since = dayName(since.Int64)
	}
	rows, err := h.db.Query(`SELECT day, samples, warn, bad, online, storage, objects, bytes, data_bytes, free, total FROM net_days WHERE day > ? ORDER BY day`, today-historyDays)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var d NetDay
		var day, free, total int64
		if err := rows.Scan(&day, &d.Samples, &d.Warn, &d.Bad, &d.Online, &d.Storage, &d.Objects, &d.Bytes, &d.DataBytes, &free, &total); err != nil {
			rows.Close()
			return out, err
		}
		d.Day, d.Free, d.Total = dayName(day), uint64(free), uint64(total)
		out.Days = append(out.Days, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, d := range st.Devices {
		if d.Name == "" {
			continue
		}
		key, err := identity.ParseKey(d.Device)
		if err != nil {
			continue
		}
		dh := DeviceHistory{Device: d.Device, Name: d.Name, Member: d.Member, Days: []DeviceDay{}}
		rows, err := h.db.Query(`SELECT day, seen, samples FROM device_days WHERE device = ? AND day > ? ORDER BY day`, key[:], today-pageDays)
		if err != nil {
			return out, err
		}
		for rows.Next() {
			var day int64
			var dd DeviceDay
			if err := rows.Scan(&day, &dd.Seen, &dd.Samples); err != nil {
				rows.Close()
				return out, err
			}
			dd.Day = dayName(day)
			dh.Days = append(dh.Days, dd)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
		out.Devices = append(out.Devices, dh)
	}
	sort.Slice(out.Devices, func(i, j int) bool { return out.Devices[i].Name < out.Devices[j].Name })
	rows, err = h.db.Query(`SELECT at, day_only, kind, text FROM events ORDER BY id DESC LIMIT ?`, eventsGiven)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var at int64
		var dayOnly bool
		var e Event
		if err := rows.Scan(&at, &dayOnly, &e.Kind, &e.Text); err != nil {
			rows.Close()
			return out, err
		}
		t := time.Unix(at, 0).UTC()
		if dayOnly {
			e.At = t.Format("2006-01-02")
		} else {
			e.At = t.Format("2006-01-02T15:04Z")
		}
		out.Events = append(out.Events, e)
	}
	rows.Close()
	return out, rows.Err()
}
