package collector

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

var (
	metricComment = regexp.MustCompile(`^# (HELP|TYPE) ([a-z][a-z0-9_]*) (.+)$`)
	metricSample  = regexp.MustCompile(`^([a-z][a-z0-9_]*)(\{[a-z_]+="(?:[^"\\]|\\["\\n])*"(?:,[a-z_]+="(?:[^"\\]|\\["\\n])*")*\})? (-?[0-9]+(?:\.[0-9]+)?)$`)
)

// The metrics are in the text format a monitoring system reads: every
// family says what it is and its type once, before its samples, and no
// series is there twice.
func TestTheMetricsAreInTheTextFormat(t *testing.T) {
	m, nas := twoHomes()
	w := newWorldWith(t, m, "", "")
	w.c.cfg.Version = "3.9.9"
	w.on(falcon, spare)
	checked := &wire.CensusChecked{Shares: 3, Days: 30}
	w.c.Record(identity.Peer{Device: falcon, Member: alice}, "udp", wire.Census{Version: "3.0.94", Roles: []string{identity.RoleClient, identity.RoleStorage},
		Storage: &wire.CensusStorage{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok", Shares: 4, Bytes: 16384, Checked: checked},
		Peers:   []wire.CensusPeer{{Device: spare, Direct: true, Relay: true}, {Device: nas, Relay: true}},
		Backup:  &wire.CensusBackup{LastBackup: w.now.Add(-time.Hour), LastVerify: w.now.Add(-2 * time.Hour), VerifyOK: true, VerifyStreak: 3}})
	w.report(falcon, 1, share(1, 0, alice), share(1, 1, alice))
	w.report(spare, 1, share(1, 2, alice), share(1, 3, alice))
	rec := httptest.NewRecorder()
	w.c.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("metrics: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	if !strings.HasSuffix(body, "\n") {
		t.Fatal("the metrics do not end with a line feed")
	}
	help, typed, series := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
		if c := metricComment.FindStringSubmatch(line); c != nil {
			seen := help
			if c[1] == "TYPE" {
				seen = typed
				if c[3] != "gauge" {
					t.Fatalf("a type that is no gauge: %s", line)
				}
				if !help[c[2]] {
					t.Fatalf("a type before its help: %s", line)
				}
			}
			if seen[c[2]] {
				t.Fatalf("said twice: %s", line)
			}
			seen[c[2]] = true
			continue
		}
		s := metricSample.FindStringSubmatch(line)
		if s == nil {
			t.Fatalf("a line that is no comment and no sample: %q", line)
		}
		if !typed[s[1]] {
			t.Fatalf("a sample before its family's type: %s", line)
		}
		if series[s[1]+s[2]] {
			t.Fatalf("a series twice: %s", line)
		}
		series[s[1]+s[2]] = true
	}
	for _, want := range []string{
		`redundanet_hub_info{hub="hub",version="3.9.9",network="demo"} 1`,
		`redundanet_manifest_revision 7`,
		`redundanet_storage_devices{state="online"} 2`,
		`redundanet_storage_devices{state="never"} 1`,
		`redundanet_objects{state="placed"} 1`,
		`redundanet_objects_can_lose{devices="1"} 1`,
		`redundanet_shares_bytes 16384`,
		`redundanet_without_member_objects{member="alice",left="unreadable"} 1`,
		`redundanet_device_up{device="falcon",member="alice"} 1`,
		`redundanet_device_disk_free_bytes{device="falcon",member="alice"} 40000000000`,
		`redundanet_device_shares{device="falcon",member="alice"} 4`,
		`redundanet_device_checked_shares{device="falcon",member="alice"} 3`,
		`redundanet_device_paths{device="falcon",member="alice",path="direct"} 1`,
		`redundanet_device_paths{device="falcon",member="alice",path="relayed"} 1`,
		`redundanet_device_info{device="falcon",member="alice",version="3.0.94"} 1`,
		`redundanet_member_contribution_bytes{member="alice"} 100000000000`,
		`redundanet_member_restore_test_weeks{member="alice"} 3`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Fatalf("the metrics lack %s:\n%s", want, body)
		}
	}
	// nas was never seen: it is counted, and has no figures of its own
	// but that it is not up.
	if !strings.Contains(body, `redundanet_device_up{device="nas",member="bob"} 0`) || strings.Contains(body, `redundanet_device_shares{device="nas"`) {
		t.Fatalf("a device that was never seen:\n%s", body)
	}
	// A name is escaped as the format asks.
	if got := labelValue("a\"b\\c\nd"); got != `a\"b\\c\nd` {
		t.Fatalf("a label's value: %q", got)
	}
}

// The listener sends each of its answers compressed to whoever takes
// that, from a copy made once with the status, and as it is to whoever
// does not.
func TestTheListenerAnswersCompressed(t *testing.T) {
	w := newWorld(t, "")
	w.on(falcon, spare)
	h := w.c.Handler()
	for _, path := range []string{"/", "/status.json", "/history.json", "/metrics"} {
		get := func(accept string) (*httptest.ResponseRecorder, []byte) {
			t.Helper()
			req := httptest.NewRequest("GET", path, nil)
			if accept != "" {
				req.Header.Set("Accept-Encoding", accept)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != 200 || rec.Header().Get("Vary") != "Accept-Encoding" || rec.Header().Get("Cache-Control") != "public, max-age=30" {
				t.Fatalf("%s: %d, headers %v", path, rec.Code, rec.Header())
			}
			if n := rec.Header().Get("Content-Length"); n != strconv.Itoa(rec.Body.Len()) {
				t.Fatalf("%s says %q bytes and sends %d", path, n, rec.Body.Len())
			}
			return rec, rec.Body.Bytes()
		}
		plainRec, plain := get("")
		if plainRec.Header().Get("Content-Encoding") != "" || len(plain) == 0 {
			t.Fatalf("%s to a client that takes no compression: %q", path, plainRec.Header().Get("Content-Encoding"))
		}
		for _, accept := range []string{"gzip", "br, gzip;q=0.8, deflate", "GZIP"} {
			rec, sent := get(accept)
			if rec.Header().Get("Content-Encoding") != "gzip" {
				t.Fatalf("%s with %q: not compressed", path, accept)
			}
			zr, err := gzip.NewReader(bytes.NewReader(sent))
			if err != nil {
				t.Fatal(err)
			}
			back, err := io.ReadAll(zr)
			if err != nil || !bytes.Equal(back, plain) {
				t.Fatalf("%s with %q: what was sent is not the answer: %v", path, accept, err)
			}
			if path == "/" && len(sent) >= len(plain)/2 {
				t.Fatalf("the page is %d bytes and %d are sent", len(plain), len(sent))
			}
		}
		for _, accept := range []string{"br", "gzip;q=0", "identity"} {
			if rec, sent := get(accept); rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(sent, plain) {
				t.Fatalf("%s with %q: compressed for a client that does not take it", path, accept)
			}
		}
	}
}

// The hub has the next status ready before anybody asks: a request is
// answered from memory, and starts nothing while the status is fresh.
func TestTheStatusIsReadyBeforeItIsAsked(t *testing.T) {
	w := newWorld(t, "")
	w.on(falcon, spare)
	wait := func() {
		t.Helper()
		w.c.pageMu.Lock()
		next := w.c.pageNext
		w.c.pageMu.Unlock()
		if next != nil {
			<-next
		}
	}
	computing := func() bool {
		w.c.pageMu.Lock()
		defer w.c.pageMu.Unlock()
		return w.c.pageNext != nil
	}
	w.c.warm()
	if !computing() {
		t.Fatal("a hub with no status computes none")
	}
	wait()
	first, err := w.c.served()
	if err != nil || first == nil || computing() {
		t.Fatalf("a request for a fresh status: %v, computing %v", err, computing())
	}
	w.c.warm()
	if computing() {
		t.Fatal("a fresh status is computed again")
	}
	w.advance(pageTTL + time.Second)
	w.c.warm()
	if !computing() {
		t.Fatal("a status older than its time is not computed again")
	}
	wait()
	if next, err := w.c.served(); err != nil || next == first || computing() {
		t.Fatalf("after the next was made: %v, the same %v, computing %v", err, next == first, computing())
	}
}

// A storage device says how much of what it holds it read back in its
// last thirty days, and the page says it as a share of what it holds. A
// device that does not say has the day since which everything was read,
// as before.
func TestThePageSaysHowMuchANodeReadBack(t *testing.T) {
	w := newWorld(t, "")
	w.on(falcon, spare)
	w.c.Record(identity.Peer{Device: falcon, Member: alice}, "udp", wire.Census{Roles: []string{identity.RoleStorage},
		Storage: &wire.CensusStorage{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok", Shares: 200, Bytes: 9e9, Checked: &wire.CensusChecked{Shares: 150, Days: 30}}})
	w.c.Record(identity.Peer{Device: spare, Member: alice}, "udp", wire.Census{Roles: []string{identity.RoleStorage},
		Storage: &wire.CensusStorage{FreeBytes: 40e9, TotalBytes: 100e9, State: "ok", Shares: 200, Bytes: 9e9, Verified: w.now.Add(-48 * time.Hour)}})
	st := w.c.Status()
	var f, s Device
	for _, d := range st.Devices {
		switch d.Name {
		case "falcon":
			f = d
		case "spare":
			s = d
		}
	}
	if f.Checked == nil || *f.Checked != 150 || f.CheckedDays != 30 || s.Checked != nil || s.CheckedDays != 0 || s.Verified != "2026-10-31" {
		t.Fatalf("falcon %+v, spare %+v", f, s)
	}
	rec := httptest.NewRecorder()
	w.c.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/status.json", nil))
	if js := rec.Body.String(); strings.Count(js, `"checked_shares":150,"checked_days":30`) != 1 || strings.Count(js, "checked_shares") != 1 {
		t.Fatalf("status.json: %s", js)
	}
	page, err := w.c.render(st)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"75%<small>in the last 30 days</small>", "all<small>since 2026-10-31</small>"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("the page lacks %q", want)
		}
	}
}

// A hub in its first moments, one without a manifest, one that tracks no
// placement and one whose record is empty each have a page, a history and
// metrics: nothing in them divides by what is not there yet.
func TestAHubThatKnowsLittleStillAnswers(t *testing.T) {
	noFigure := regexp.MustCompile(`\bNaN\b|[+-]Inf\b`)
	c, err := New(Config{Manifest: func() *manifest.Manifest { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	zero := uint64(0)
	for name, st := range map[string]Status{
		"nothing at all":           {},
		"a network and no devices": {Network: "testnet", Grid: &Grid{}},
		"devices that said nothing": {Network: "testnet", Grid: &Grid{}, Devices: []Device{
			{Name: "falcon", Member: "alice", Roles: []string{"storage"}, State: "never"},
			{Name: "spare", Member: "alice", Roles: []string{"storage"}, State: "online", Checked: &zero, CheckedDays: 30}}},
		"objects and no shares counted": {Network: "testnet", Grid: &Grid{Objects: 2, Tombstoned: 2, Spare: map[string]int{}}},
	} {
		for _, hist := range []History{{}, {Since: "2026-11-02", Days: []NetDay{{Day: "2026-11-02"}}, Devices: []DeviceHistory{{Name: "falcon", Days: []DeviceDay{{Day: "2026-11-02"}}}}}} {
			page, err := c.renderWith(st, hist)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if s := string(page); strings.Contains(s, "%!") || noFigure.MatchString(s) || strings.Contains(s, " style=") {
				t.Fatalf("%s: the page has a figure that is none: %s", name, s[strings.Index(s, "<body>"):])
			}
		}
		for _, line := range strings.Split(string(metrics(st)), "\n") {
			if line != "" && !strings.HasPrefix(line, "#") && !metricSample.MatchString(line) {
				t.Fatalf("%s: a line of the metrics that is none: %q", name, line)
			}
		}
	}
}
