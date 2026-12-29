package collector

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/hub"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

// on has the hub hold a channel to these storage devices and to no
// other, and records a heartbeat of each.
func (w *world) on(devs ...identity.Key) {
	var live hub.Status
	for _, d := range devs {
		live.Clients = append(live.Clients, hub.ClientStatus{Device: d.String(), Carrier: "udp", Observed: "203.0.113.5:4000"})
		w.c.Record(identity.Peer{Device: d, Member: alice}, "udp", wire.Census{Version: "3.0.94", Roles: []string{identity.RoleStorage},
			Storage: &wire.CensusStorage{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok"}})
	}
	w.setLive(live)
}

func (w *world) history(t *testing.T) History {
	t.Helper()
	h, err := w.c.hist.read(w.c.Status())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func texts(h History) string {
	var b strings.Builder
	for _, e := range h.Events {
		b.WriteString(e.At + " " + e.Kind + " " + e.Text + "\n")
	}
	return b.String()
}

// The hub notes what it sees every few minutes: of a storage device, how
// many of the looks of a day found it on a channel, and of the network,
// what the page's verdict was. A device that comes back is one line that
// says how long it was away, to the day.
func TestTheHubRemembersItsDays(t *testing.T) {
	w := newWorld(t, "")
	sample := func(devs ...identity.Key) {
		t.Helper()
		w.advance(sampleEvery)
		w.on(devs...)
		w.c.Sample()
	}
	for i := 0; i < 13; i++ {
		sample(falcon, spare)
	}
	for i := 0; i < 6; i++ {
		sample(falcon) // spare is away for half an hour
	}
	sample(falcon, spare)
	h := w.history(t)
	if h.Network != "demo" || h.HubName != "hub" || h.Since != "2026-11-02" || h.SampleSeconds != 300 || len(h.Days) != 1 {
		t.Fatalf("the history: %+v", h)
	}
	if d := h.Days[0]; d.Day != "2026-11-02" || d.Samples != 20 || d.Online != 13*2+6+2 || d.Storage != 2 || d.Warn != 6 || d.Bad != 0 || d.Free != 80e9 || d.Total != 200e9 {
		t.Fatalf("the day: %+v", d)
	}
	if len(h.Devices) != 2 || h.Devices[0].Name != "falcon" || h.Devices[1].Name != "spare" {
		t.Fatalf("the devices: %+v", h.Devices)
	}
	if d := h.Devices[0].Days; len(d) != 1 || d[0] != (DeviceDay{Day: "2026-11-02", Seen: 20, Samples: 20}) {
		t.Fatalf("falcon's day: %+v", d)
	}
	if d := h.Devices[1].Days; len(d) != 1 || d[0] != (DeviceDay{Day: "2026-11-02", Seen: 14, Samples: 20}) {
		t.Fatalf("spare's day: %+v", d)
	}
	if len(h.Events) != 2 || h.Events[0] != (Event{At: "2026-11-02", Kind: "device", Text: "spare was away for 35 min."}) ||
		h.Events[1].Kind != "hub" || !strings.HasPrefix(h.Events[1].Text, "This hub began keeping its history") || h.Events[1].At != "2026-11-02T12:05Z" {
		t.Fatalf("what happened:\n%s", texts(h))
	}
	// The page draws it and says it, with nothing but what the style
	// block colors.
	page, err := w.c.renderWith(w.c.Status(), h)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`<svg class="strip"`, "spare was away for 35 min.", "fully placed on 0 of 1 day on record", "online 70% of the time on record", `<a href="history.json">`, `<a href="metrics">`} {
		if !strings.Contains(string(page), s) {
			t.Fatalf("the page lacks %q", s)
		}
	}
	if strings.Contains(string(page), " style=") || strings.Contains(string(page), "<script") || strings.Contains(string(page), "%!") {
		t.Fatal("the page has an inline style, a script or a formatting error")
	}

	// The hub is down for a day. That is a gap of the hub's: no device
	// was away, and the day it missed has no record.
	w.advance(26 * time.Hour)
	w.on(falcon, spare)
	w.c.Sample()
	h = w.history(t)
	if len(h.Days) != 2 || h.Days[1].Day != "2026-11-03" || h.Days[1].Samples != 1 {
		t.Fatalf("after the gap: %+v", h.Days)
	}
	if h.Events[0] != (Event{At: "2026-11-03T15:40Z", Kind: "hub", Text: "This hub was not running for 26 h."}) || len(h.Events) != 3 {
		t.Fatalf("after the gap:\n%s", texts(h))
	}
	if d := h.Devices[1].Days; len(d) != 2 || d[1] != (DeviceDay{Day: "2026-11-03", Seen: 1, Samples: 1}) {
		t.Fatalf("spare after the gap: %+v", d)
	}
}

// A device that stays away is told once when it counts no more, and once
// more when it is back; a new revision of the manifest and a new version
// of the hub are a line each; repair that is due is told when it begins
// and when it ends.
func TestWhatHappenedIsToldOnce(t *testing.T) {
	// Three days at a look an hour: the hub's own gap is counted in looks.
	defer func(d time.Duration) { sampleEvery = d }(sampleEvery)
	sampleEvery = time.Hour
	m := demoManifest()
	dir := t.TempDir()
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	start := func(version string) *world {
		t.Helper()
		c, err := New(Config{Device: hubKey, Manifest: func() *manifest.Manifest { return m }, Placement: filepath.Join(dir, "placement.sqlite"),
			History: filepath.Join(dir, "history.sqlite"), Started: clock(), Now: clock, Version: version})
		if err != nil {
			t.Fatal(err)
		}
		w := &world{c: c}
		c.SetLive(func() hub.Status { w.mu.Lock(); defer w.mu.Unlock(); return w.live })
		t.Cleanup(func() { _ = c.Close() }) // whatever the test did: the files are closed before their folder goes
		return w
	}
	step := func(w *world, d time.Duration, devs ...identity.Key) {
		t.Helper()
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
		w.on(devs...)
		w.c.Sample()
	}
	w := start("3.0.94")
	step(w, sampleEvery, falcon, spare)
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	step(w, sampleEvery, falcon, spare)
	// spare stays away past the time after which it counts no more: the
	// object lost two of its shares and is due for repair.
	for i := 0; i < 75; i++ {
		step(w, sampleEvery, falcon)
	}
	h := w.history(t)
	said := texts(h)
	if strings.Count(said, "spare has been away for 3 days and counts no more") != 1 || strings.Count(said, "Repair is due for 1 object.") != 1 {
		t.Fatalf("a device that counts no more:\n%s", said)
	}
	if strings.Contains(said, "This hub was not running") {
		t.Fatalf("a hub that looked every time was taken for one that was down:\n%s", said)
	}
	// It comes back with its shares, and a new revision is in force.
	m.Revision = 8
	step(w, sampleEvery, falcon, spare)
	step(w, sampleEvery, falcon, spare)
	said = texts(w.history(t))
	for _, s := range []string{"device spare was away for 3 days.", "manifest Manifest revision 8 is in force.", "repair Nothing waits for repair any more, after 3 h."} {
		if strings.Count(said, s) != 1 {
			t.Fatalf("what happened lacks %q, or says it twice:\n%s", s, said)
		}
	}
	// The hub is updated: the next one reads the same file, and its start
	// is no gap.
	if err := w.c.Close(); err != nil {
		t.Fatal(err)
	}
	w = start("3.0.95")
	step(w, 2*time.Minute, falcon, spare)
	step(w, sampleEvery, falcon, spare)
	h = w.history(t)
	said = texts(h)
	if strings.Count(said, "hub This hub runs version 3.0.95.") != 1 || strings.Contains(said, "not running") || strings.Count(said, "began keeping") != 1 {
		t.Fatalf("after an update of the hub:\n%s", said)
	}
	if h.Since != "2026-11-02" || len(h.Days) < 4 {
		t.Fatalf("the hub after the update does not have the days of the one before: %+v", h.Days)
	}
}

// A storage device's days are kept for four hundred days and what
// happened for ninety; the network's own days stay, a row each.
func TestTheHistoryForgetsWhatIsOld(t *testing.T) {
	h, err := openHistory("")
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	at := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	const days = 500
	for d := 0; d < days; d++ {
		// Away in the morning and back at noon: an event every day.
		for i, state := range []string{"down", "online"} {
			now := at.AddDate(0, 0, d).Add(time.Duration(i) * time.Hour)
			if err := h.record(sample{at: now, verdict: "ok", revision: 7, version: "3.0.94", objects: d,
				devices: []sampleDevice{{device: falcon, name: "falcon", state: state, version: "3.0.94", lastSeen: now.Add(-time.Hour)}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	var n, oldest int64
	if err := h.db.QueryRow(`SELECT COUNT(*), MIN(day) FROM net_days`).Scan(&n, &oldest); err != nil || n != days {
		t.Fatalf("the network's days: %d kept, %v; want %d", n, err, days)
	}
	last := dayOf(at.AddDate(0, 0, days-1))
	if err := h.db.QueryRow(`SELECT COUNT(*), MIN(day) FROM device_days`).Scan(&n, &oldest); err != nil || oldest != last-deviceDaysKept || n != deviceDaysKept+1 {
		t.Fatalf("a device's days: %d kept from day %d, %v; want %d from %d", n, oldest, err, deviceDaysKept+1, last-deviceDaysKept)
	}
	var first int64
	if err := h.db.QueryRow(`SELECT COUNT(*), MIN(at) FROM events`).Scan(&n, &first); err != nil || n < eventsKept || n > 3*(eventsKept+1) ||
		first < at.AddDate(0, 0, days-1-eventsKept).Unix() {
		t.Fatalf("what happened: %d kept, the oldest of %s, %v", n, time.Unix(first, 0).UTC().Format("2006-01-02"), err)
	}
	// What is given out is bounded whatever is kept.
	got, err := h.read(Status{GeneratedAt: at.AddDate(0, 0, days-1), Devices: []Device{{Device: falcon.String(), Name: "falcon", Member: "alice"}}})
	if err != nil || len(got.Days) != historyDays || len(got.Devices) != 1 || len(got.Devices[0].Days) != pageDays || len(got.Events) > eventsGiven {
		t.Fatalf("what is read: %d days, %d devices, %d events, %v", len(got.Days), len(got.Devices), len(got.Events), err)
	}
}

// Every hub of a network keeps its own history, of what it heard itself.
// A device that lost its channel to one hub was away for that hub and for
// no other, and each page says where the other hub's is.
func TestEachHubKeepsItsOwnHistory(t *testing.T) {
	m := demoManifest()
	second := key(8)
	m.Hubs = []manifest.Hub{{Name: "hub", Key: hubKey, Status: "https://hub.example/"}, {Name: "hub-b", Key: second, Status: "https://hub-b.example/"}}
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	start := func(dev identity.Key) *world {
		t.Helper()
		c, err := New(Config{Device: dev, Manifest: func() *manifest.Manifest { return m }, Placement: filepath.Join(t.TempDir(), "placement.sqlite"),
			History: filepath.Join(t.TempDir(), "history.sqlite"), Started: clock(), Now: clock, Version: "3.0.94"})
		if err != nil {
			t.Fatal(err)
		}
		w := &world{c: c}
		c.SetLive(func() hub.Status { w.mu.Lock(); defer w.mu.Unlock(); return w.live })
		t.Cleanup(func() { _ = c.Close() })
		return w
	}
	a, b := start(hubKey), start(second)
	step := func(onA, onB []identity.Key) {
		mu.Lock()
		now = now.Add(sampleEvery)
		mu.Unlock()
		a.on(onA...)
		b.on(onB...)
		a.c.Sample()
		b.c.Sample()
	}
	both := []identity.Key{falcon, spare}
	step(both, both)
	step(both, both)
	for i := 0; i < 4; i++ {
		step(both, []identity.Key{falcon}) // spare has no channel to the second hub
	}
	step(both, both)
	ha, hb := a.history(t), b.history(t)
	if strings.Contains(texts(ha), "away") || !strings.Contains(texts(hb), "spare was away for 25 min.") {
		t.Fatalf("the first hub:\n%sthe second:\n%s", texts(ha), texts(hb))
	}
	if ha.HubName != "hub" || hb.HubName != "hub-b" || ha.Hub != hubKey.String() || hb.Hub != second.String() {
		t.Fatalf("whose history: %q %q", ha.HubName, hb.HubName)
	}
	if sa, sb := ha.Devices[1].Days[0], hb.Devices[1].Days[0]; sa.Seen != 7 || sb.Seen != 3 || sa.Samples != 7 || sb.Samples != 7 {
		t.Fatalf("spare's day: %+v at the first hub, %+v at the second", sa, sb)
	}
	for _, x := range []struct {
		w     *world
		h     History
		link  string
		other string
	}{{a, ha, `the hub <a href="https://hub-b.example/" rel="noreferrer">hub-b</a> keeps its own`, "https://hub.example/"},
		{b, hb, `the hub <a href="https://hub.example/" rel="noreferrer">hub</a> keeps its own`, "https://hub-b.example/"}} {
		st := x.w.c.Status()
		page, err := x.w.c.renderWith(st, x.h)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(page), x.link) || strings.Contains(string(page), x.other) {
			t.Fatalf("the page of %s does not link to the other hub and to no other", st.HubName)
		}
		if len(st.Hubs) != 1 {
			t.Fatalf("the other hubs of %s: %+v", st.HubName, st.Hubs)
		}
	}
}

// keysOf is the keys of a JSON object, sorted, joined by spaces.
func keysOf(t *testing.T, v any) string {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("not an object: %T", v)
	}
	return strings.Join(sortedKeysOf(m), " ")
}

func sortedKeysOf(m map[string]any) []string {
	n := map[string]int{}
	for k := range m {
		n[k] = 1
	}
	return sortedKeys(n)
}

// history.json and the metrics hold what this list says and nothing
// else: days, counts, bytes, the names the manifest carries and the
// lines of what happened. No address, no path, no storage index, and no
// device the manifest does not name. A new field is not given out until
// it is here.
func TestTheHistoryAndTheMetricsHoldWhatTheListSays(t *testing.T) {
	w := newWorld(t, "")
	record := func() {
		w.on(falcon, spare)
		// A laptop on a channel, from an address the hub sees.
		w.c.Record(identity.Peer{Device: bobPC, Member: bob}, "tcp", wire.Census{Version: "3.0.94", OS: "darwin/arm64", Roles: []string{identity.RoleClient}})
		w.mu.Lock()
		w.live.Clients = append(w.live.Clients, hub.ClientStatus{Device: bobPC.String(), Member: bob.String(), Carrier: "tcp", Observed: "198.51.100.7:51000"})
		w.mu.Unlock()
	}
	record()
	var e wire.ShareEntry
	e.StorageIndex = [16]byte{0xab, 0xcd, 0xef, 0x12, 0x34}
	e.Number, e.Owner, e.Size, e.K, e.N = 0, alice, 4096, 2, 4
	e.DescriptorHash[0] = 0x99
	w.report(falcon, 1, e)
	for i := 0; i < 3; i++ {
		w.advance(sampleEvery)
		record()
		w.c.Sample()
	}
	get := func(path string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		w.c.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	hist, met, page := get("/history.json"), get("/metrics"), get("/")
	for name, body := range map[string]string{"history.json": hist, "metrics": met, "the page": page} {
		for what, s := range map[string]string{"an address": "203.0.113", "a laptop's address": "198.51.100", "a storage index": "abcdef1234", "a descriptor": "99000000"} {
			if strings.Contains(strings.ToLower(body), s) {
				t.Fatalf("%s has %s", name, what)
			}
		}
	}
	for name, body := range map[string]string{"history.json": hist, "metrics": met} {
		if strings.Contains(body, bobPC.String()) || strings.Contains(body, short(bobPC.String())) || strings.Contains(body, "darwin") {
			t.Fatalf("%s has a device that is no storage device of the manifest", name)
		}
		if strings.Contains(body, falcon.String()) != (name == "history.json") {
			t.Fatalf("%s: the key of a storage device the manifest lists is in history.json and not in the metrics", name)
		}
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(hist), &doc); err != nil {
		t.Fatal(err)
	}
	if got, want := keysOf(t, doc), "days devices events generated_at hub hub_name network sample_seconds since"; got != want {
		t.Fatalf("history.json has %q, the list says %q", got, want)
	}
	for _, d := range doc["days"].([]any) {
		if got, want := keysOf(t, d), "bad bytes data_bytes day free_bytes objects online samples storage total_bytes warn"; got != want {
			t.Fatalf("a day has %q, the list says %q", got, want)
		}
	}
	devices := doc["devices"].([]any)
	if len(devices) != 2 {
		t.Fatalf("%d devices in history.json, want the manifest's two storage devices", len(devices))
	}
	for _, d := range devices {
		if got, want := keysOf(t, d), "days device member name"; got != want {
			t.Fatalf("a device has %q, the list says %q", got, want)
		}
		for _, dd := range d.(map[string]any)["days"].([]any) {
			if got, want := keysOf(t, dd), "day samples seen"; got != want {
				t.Fatalf("a device's day has %q, the list says %q", got, want)
			}
		}
	}
	events := doc["events"].([]any)
	if len(events) == 0 {
		t.Fatal("nothing happened")
	}
	for _, ev := range events {
		if got, want := keysOf(t, ev), "at kind text"; got != want {
			t.Fatalf("an event has %q, the list says %q", got, want)
		}
	}
	// The metrics: the labels the list says, and of devices and members
	// the names the manifest carries.
	labels := map[string]bool{"hub": true, "version": true, "network": true, "state": true, "devices": true, "result": true,
		"member": true, "left": true, "device": true, "path": true}
	names := map[string]map[string]bool{"device": {"falcon": true, "spare": true}, "member": {"alice": true, "bob": true}}
	for _, line := range strings.Split(strings.TrimSpace(met), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		open, end := strings.IndexByte(line, '{'), strings.LastIndexByte(line, '}')
		if open < 0 {
			continue
		}
		for _, pair := range strings.Split(line[open+1:end], ",") {
			name, value, _ := strings.Cut(pair, "=")
			if !labels[name] {
				t.Fatalf("the metrics have the label %q, which the list does not say: %s", name, line)
			}
			if of := names[name]; of != nil && !of[strings.Trim(value, `"`)] {
				t.Fatalf("the metrics name %s, which the manifest does not: %s", value, line)
			}
		}
	}
}

// A hub that began its record yesterday draws ninety days in a few
// elements: the days without a record that follow each other are one
// mark, and a day that was not full keeps a mark of its own.
func TestDaysWithoutARecordAreOneMark(t *testing.T) {
	day := func(i int) time.Time { return time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i) }
	var days []stripDay
	for i := 0; i < 90; i++ {
		switch {
		case i == 40:
			days = append(days, deviceDay(day(i), DeviceDay{Seen: 100, Samples: 288}, true))
		case i >= 88:
			days = append(days, deviceDay(day(i), DeviceDay{Seen: 288, Samples: 288}, true))
		default:
			days = append(days, deviceDay(day(i), DeviceDay{}, false))
		}
	}
	svg := string(strip(days, 4, 2, 30, "the last 90 days"))
	if n := strings.Count(svg, "<rect"); n != 6 {
		t.Fatalf("%d rectangles for two runs without a record and one day away, want 6: %s", n, svg)
	}
	for _, want := range []string{"<title>30 Sep to 8 Nov: no record</title>", "<title>10 Nov to 26 Dec: no record</title>", "<title>9 Nov: away for about ",
		`<rect class="m-none" x="0" y="28" width="238" height="2">`, `<rect class="m-none" x="246" y="28" width="280" height="2">`} {
		if !strings.Contains(svg, want) {
			t.Errorf("the strip lacks %q: %s", want, svg)
		}
	}
	// One day without a record between two with one is named by itself.
	one := string(strip([]stripDay{deviceDay(day(0), DeviceDay{Seen: 1, Samples: 1}, true), deviceDay(day(1), DeviceDay{}, false), deviceDay(day(2), DeviceDay{Seen: 1, Samples: 1}, true)}, 4, 2, 30, ""))
	if !strings.Contains(one, "<title>1 Oct: no record</title>") || strings.Count(one, "<rect") != 2 {
		t.Fatalf("one day without a record: %s", one)
	}
}
