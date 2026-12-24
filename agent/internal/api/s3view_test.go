package api

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// The S3 view, with a browser's session: the interface on and off, the key
// pair shown once and only when asked, a bucket with its history, a copy
// and a set-back. No read changes anything, and the log names no bucket
// and no key.
func TestS3FromThePage(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	link, err := NewClient(h.srv.Addr(), h.token).LoginLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	// The same session, for a form whose answer is looked at before the
	// page it sends the browser to.
	held := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page, base := openPage(t, browser, link)
	csrf := extract(page, `name="csrf" value="`, `"`)
	read := func(r *http.Response, err error) (string, *http.Response) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "%!") || strings.Contains(string(b), "<no value>") {
			t.Fatalf("a text was formatted with the wrong arguments: %s", b)
		}
		return string(b), r
	}
	get := func(path string, live bool) string {
		t.Helper()
		req, _ := http.NewRequest("GET", base+path, nil)
		if live {
			req.Header.Set(liveHeader, "1")
		}
		b, _ := read(browser.Do(req))
		return b
	}
	post := func(action, back string, v url.Values) (string, string) {
		t.Helper()
		v.Set("csrf", csrf)
		v.Set("back", back)
		b, r := read(browser.PostForm(base+"/action/"+action, v))
		return b, strings.TrimPrefix(r.Request.URL.String(), base)
	}

	// A device without the interface has no such view and no entry for it.
	if strings.Contains(page, `href="s3"`) {
		t.Fatal("the menu names the S3 view on a device without the interface")
	}
	if page = get("/s3", false); !strings.Contains(page, "404") {
		t.Fatalf("the S3 view without an interface: %s", firstLines(page))
	}
	if page, _ = post("s3-on", "/s3", url.Values{}); !strings.Contains(page, "404") {
		t.Fatalf("turning on what the device has not: %s", firstLines(page))
	}

	fake := &buckets{keys: s3.Keys{Access: "RNOLD", Secret: "-old_secret"}}
	rt := *h.srv.rt()
	rt.S3 = fake
	h.srv.Attach(rt)
	secrets := func(page string) bool {
		return strings.Contains(page, "RNOLD") || strings.Contains(page, "old_secret") || strings.Contains(page, "RNNEW") || strings.Contains(page, "new secret")
	}

	// Off: the form that turns it on, at the address it takes by itself.
	page = get("/s3", false)
	if !strings.Contains(page, `href="s3"`) || !strings.Contains(page, `action="action/s3-on"`) || !strings.Contains(page, `name="addr" value="`+s3.DefaultAddr+`"`) ||
		strings.Contains(page, "action/s3-key") || secrets(page) {
		t.Fatalf("the view while the interface is off: %s", page)
	}
	if strings.Join(fake.asked, "|") != "status" {
		t.Fatalf("reading the view asked the interface for %v", fake.asked)
	}

	// No form without the session's token, and none by a GET.
	r, err := browser.PostForm(base+"/action/s3-on", url.Values{"back": {"/s3"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("a form without the token: %d", r.StatusCode)
	}
	for _, a := range []string{"s3-on", "s3-off", "s3-key", "s3-key-new", "s3-history", "s3-copy", "s3-set-back"} {
		r, err := browser.Get(base + "/action/" + a + "?csrf=" + csrf + "&bucket=restic&name=copy&days=3&at=x")
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusNotFound {
			t.Fatalf("GET of the form %s: %d", a, r.StatusCode)
		}
	}
	if strings.Join(fake.asked, "|") != "status" {
		t.Fatalf("the refused forms reached the interface: %v", fake.asked)
	}

	// A refusal is shown in the agent's own words, and nothing is on.
	fake.fail = errors.New("s3: 127.0.0.1:4471 is not free to listen on; another address is given with --addr")
	if page, _ = post("s3-on", "/s3", url.Values{"addr": {""}}); !strings.Contains(page, "S3 was not turned on: s3: 127.0.0.1:4471 is not free") || secrets(page) {
		t.Fatalf("an on that is refused: %s", page)
	}
	fake.fail = nil

	// On: the address, and the key pair with the lines for the tools, on
	// the page the form leads to and on no page after it.
	page, at := post("s3-on", "/s3", url.Values{"addr": {" 127.0.0.1:4472 "}})
	if at != "/s3" || !strings.Contains(page, "S3 is on at http://127.0.0.1:4472.") || !strings.Contains(page, "<code>RNOLD</code>") || !strings.Contains(page, "<code>-old_secret</code>") {
		t.Fatalf("turning it on: %s %s", at, page)
	}
	env := "export AWS_ACCESS_KEY_ID=RNOLD AWS_SECRET_ACCESS_KEY=-old_secret"
	if runtime.GOOS == "windows" {
		env = `$env:AWS_ACCESS_KEY_ID = &#34;RNOLD&#34;; $env:AWS_SECRET_ACCESS_KEY = &#34;-old_secret&#34;`
	}
	for _, want := range []string{env, "restic -r s3:http://" + s3.DefaultAddr + "/my-backups init", "access_key_id=RNOLD secret_access_key=-old_secret force_path_style=true", `action="action/s3-off"`, `href="s3?bucket=restic"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("the page after turning it on lacks %q: %s", want, page)
		}
	}
	if page = get("/s3", false); secrets(page) || !strings.Contains(page, `action="action/s3-key"`) || !strings.Contains(page, `href="s3?bucket=restic"`) {
		t.Fatalf("the view read again: %s", page)
	}

	// Asking for the pair: the page's own refresh neither shows it nor
	// uses the asking up; the next read shows it, the one after does not.
	r, err = held.PostForm(base+"/action/s3-key", url.Values{"csrf": {csrf}, "back": {"/s3"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != http.StatusSeeOther || !strings.HasSuffix(r.Header.Get("Location"), "/s3") {
		t.Fatalf("the form that asks for the pair: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	if page = get("/s3", true); secrets(page) {
		t.Fatalf("the page's refresh shows the key pair: %s", page)
	}
	if page = get("/s3", false); !strings.Contains(page, "<code>-old_secret</code>") {
		t.Fatalf("the read after the asking: %s", page)
	}
	if page = get("/s3", false); secrets(page) {
		t.Fatalf("the key pair on a second read: %s", page)
	}
	// Asked for on one view and read on another: used up, and shown nowhere.
	r, err = held.PostForm(base+"/action/s3-key", url.Values{"csrf": {csrf}, "back": {"/s3"}})
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if page = get("/", false); secrets(page) {
		t.Fatalf("the key pair on the overview: %s", firstLines(page))
	}
	if page = get("/s3", false); secrets(page) {
		t.Fatalf("the key pair after another view was read: %s", page)
	}

	// A new pair, shown the same way.
	if page, _ = post("s3-key-new", "/s3", url.Values{}); !strings.Contains(page, "A new key pair.") || !strings.Contains(page, "<code>RNNEW</code>") || !strings.Contains(page, "<code>new secret</code>") || strings.Contains(page, "old_secret") {
		t.Fatalf("a new key pair: %s", page)
	}
	if page = get("/s3", false); secrets(page) {
		t.Fatalf("the new pair on a second read: %s", page)
	}

	// One bucket: what it holds, its history, and the forms that return
	// to it.
	fake.more = []s3.State{{ID: "2026-12-18T12:30:00.000Z", At: time.Date(2026, 12, 18, 12, 30, 0, 0, time.UTC), Keys: 6, Kind: "before"},
		{ID: "2026-12-18T13:00:00.000Z", At: time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC), Keys: 5, Kind: "replaced"}, {ID: "2026-12-18T14:00:00.000Z", At: time.Date(2026, 12, 18, 14, 0, 0, 0, time.UTC), Kind: "deleted"}}
	fake.asked = nil
	page = get("/s3?bucket=restic", false)
	for _, want := range []string{`name="back" value="/s3?bucket=restic"`, `name="days" value="7"`, `<option value="2026-12-18T12:00:00.000Z">`, `<option value="2026-12-18T13:00:00.000Z">`,
		// What the bucket held before a removal is listed and can be gone back to.
		`<option value="2026-12-18T12:30:00.000Z">`, "before a key was deleted or replaced",
		"what the bucket was when it was set back", "the bucket was deleted then", `action="action/s3-copy"`, `action="action/s3-set-back"`, `<a href="s3">`, "4.1 kB"} {
		if !strings.Contains(page, want) {
			t.Fatalf("the bucket's view lacks %q: %s", want, page)
		}
	}
	// The state that says the bucket was deleted is listed, and is nothing
	// to copy or to go back to.
	if strings.Contains(page, `<option value="2026-12-18T14:00:00.000Z">`) {
		t.Fatalf("the deleted state is offered: %s", page)
	}
	// Newest first.
	if i, j := strings.Index(page, "the bucket was deleted then"), strings.Index(page, "what the bucket was when it was set back"); i > j {
		t.Fatalf("the states are not newest first: %s", page)
	}
	if strings.Join(fake.asked, "|") != "status|history restic" {
		t.Fatalf("reading a bucket's view asked for %v", fake.asked)
	}
	// The refresh follows the numbers and reads no history.
	fake.asked = nil
	if page = get("/s3?bucket=restic", true); !strings.Contains(page, `id="s3-bucket"`) || strings.Join(fake.asked, "|") != "status" {
		t.Fatalf("the refresh of a bucket's view asked for %v", fake.asked)
	}
	// A name no bucket can have shows the list, and is not on the page.
	if page = get("/s3?bucket=Not_A_Name", false); strings.Contains(page, "Not_A_Name") || !strings.Contains(page, `href="s3?bucket=restic"`) {
		t.Fatalf("a name that is none: %s", page)
	}
	if page = get("/s3?bucket=nobody", false); !strings.Contains(page, "the device has no bucket of that name") || strings.Contains(page, "action/s3-copy") {
		t.Fatalf("a bucket that is not there: %s", page)
	}
	// A bucket that was deleted: its states are what is left, the page
	// says so, and there is no "as it is now" to copy.
	fake.list = []s3.BucketStatus{{Name: "another", Keys: 1, HistoryDays: 7}}
	if page = get("/s3?bucket=restic", false); !strings.Contains(page, "This bucket is not there now: it was deleted.") || strings.Contains(page, `<option value="">`) ||
		!strings.Contains(page, `action="action/s3-set-back"`) || strings.Contains(page, `href="s3?bucket=restic"`) {
		t.Fatalf("the view of a deleted bucket: %s", page)
	}
	fake.list = nil
	if page = get("/s3?bucket=restic", false); strings.Contains(page, "This bucket is not there now") || !strings.Contains(page, `<option value="">as it is now</option>`) {
		t.Fatalf("the view of a bucket that is there: %s", page)
	}

	fake.asked = nil
	back := "/s3?bucket=restic"
	if page, at = post("s3-history", back, url.Values{"bucket": {"restic"}, "days": {"30"}}); at != back || !strings.Contains(page, "restic keeps its history for 37 days from now on.") {
		t.Fatalf("history days: %s %s", at, page)
	}
	for _, days := range []string{"0", "-3", "3651", "many", ""} {
		if page, _ = post("s3-history", back, url.Values{"bucket": {"restic"}, "days": {days}}); !strings.Contains(page, "The days of history are 1 to 3650.") {
			t.Fatalf("history days of %q: %s", days, page)
		}
	}
	if page, at = post("s3-copy", back, url.Values{"bucket": {"restic"}, "name": {" copy "}, "at": {"2026-12-18T12:00:00.000Z"}}); at != back || !strings.Contains(page, "copy is a copy of restic.") {
		t.Fatalf("a copy: %s %s", at, page)
	}
	if page, _ = post("s3-copy", back, url.Values{"bucket": {"restic"}, "name": {"now"}}); !strings.Contains(page, "now is a copy of restic.") {
		t.Fatalf("a copy of the bucket as it is: %s", page)
	}
	if page, _ = post("s3-set-back", back, url.Values{"bucket": {"restic"}}); !strings.Contains(page, "Choose the state to set the bucket back to.") {
		t.Fatalf("a set-back to no state: %s", page)
	}
	if page, at = post("s3-set-back", back, url.Values{"bucket": {"restic"}, "at": {"2026-12-18T13:00:00.000Z"}}); at != back || !strings.Contains(page, "restic is what it was then.") {
		t.Fatalf("a set-back: %s %s", at, page)
	}
	var this identity.Key
	want := []string{"history restic days", "copy restic copy 2026-12-18T12:00:00.000Z " + this.Short(), "copy restic now  " + this.Short(), "set-back restic 2026-12-18T13:00:00.000Z"}
	var changes []string
	for _, a := range fake.asked {
		if a != "status" && a != "history restic" {
			changes = append(changes, a)
		}
	}
	if strings.Join(changes, "|") != strings.Join(want, "|") {
		t.Fatalf("what the forms asked of the interface:\n%v\nand not\n%v", changes, want)
	}
	// A form returns to a view of the page and nowhere else.
	for _, elsewhere := range []string{"//example.org/s3?bucket=restic", "/s3?bucket=restic&x=//example.org", "/s3?bucket=../advanced", "https://example.org/"} {
		if _, at = post("s3-history", elsewhere, url.Values{"bucket": {"restic"}, "days": {"9"}}); at != "/" {
			t.Fatalf("a form with back=%s led to %s", elsewhere, at)
		}
	}

	// The word of a cleanup that waits, with the command that lets it go on.
	fake.cleanup = true
	if page = get("/s3", false); !strings.Contains(page, "A cleanup waits for your word") || !strings.Contains(page, `<p class="code">redundanet backup cleanup --force</p>`) {
		t.Fatalf("a cleanup that waits: %s", page)
	}
	fake.cleanup = false

	// In another language, the view and the message of a form.
	post("language", "/s3", url.Values{"lang": {"it"}})
	if page = get("/s3", false); !strings.Contains(page, catalogs["it"]["s3.title"]) || !strings.Contains(page, catalogs["it"]["s3.key.show"]) {
		t.Fatalf("the view in Italian: %s", page)
	}
	post("language", "/s3", url.Values{"lang": {"en"}})

	// Off again: the buckets are not listed, the pair is not offered.
	if page, _ = post("s3-off", "/s3", url.Values{}); !strings.Contains(page, "S3 is off. The buckets stay on the network.") || strings.Contains(page, "action/s3-key") || !strings.Contains(page, `action="action/s3-on"`) {
		t.Fatalf("turning it off: %s", page)
	}
	if page, _ = post("s3-key", "/s3", url.Values{}); secrets(page) || !strings.Contains(page, "Not done:") {
		t.Fatalf("asking for the pair while it is off: %s", page)
	}
	// A bucket's history reads while the interface is off; a copy and a
	// set-back wait for it.
	if page = get("/s3?bucket=restic", false); !strings.Contains(page, "Turn S3 on to make a copy or to set the bucket back.") || strings.Contains(page, "action/s3-copy") || !strings.Contains(page, `action="action/s3-history"`) {
		t.Fatalf("a bucket's view while the interface is off: %s", page)
	}

	// The log names no bucket and no key, after all of it.
	for _, ln := range h.srv.logs().Last(100) {
		for _, name := range []string{"restic", "nobody", "RNOLD", "old_secret", "RNNEW", "new secret", "bucket="} {
			if strings.Contains(ln.Msg, name) || strings.Contains(ln.Attrs, name) {
				t.Fatalf("the log names %q: %s %s", name, ln.Msg, ln.Attrs)
			}
		}
	}
}

// The view renders in every language of the page, with every part of it
// shown, and its own links are relative.
func TestTheS3ViewInEveryLanguage(t *testing.T) {
	tmpl, err := parseTemplates()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	keys := s3.Keys{Access: "RNSAMPLE", Secret: "sample"}
	st := s3.Status{On: true, Listening: true, Addr: s3.DefaultAddr, Waiting: 3, LastFold: now.Add(-5 * time.Minute), CleanupWaits: true,
		Buckets: []s3.BucketStatus{{Name: "restic", Keys: 12, Bytes: 5 << 20, Changed: now.Add(-time.Hour), HistoryDays: 7}}}
	cases := map[string]*s3Data{
		"off":     {Status: s3.Status{}, Default: s3.DefaultAddr},
		"deaf":    {Status: s3.Status{On: true, Addr: s3.DefaultAddr, Error: "the port is taken"}, Default: s3.DefaultAddr},
		"on":      {Status: st, URL: "http://" + s3.DefaultAddr, Keys: &keys, Tools: s3Tools("linux", "http://"+s3.DefaultAddr, keys), Cleanup: "redundanet backup cleanup --force"},
		"windows": {Status: st, URL: "http://" + s3.DefaultAddr, Keys: &keys, Tools: s3Tools("windows", "http://"+s3.DefaultAddr, keys)},
		"none":    {Status: s3.Status{On: true, Listening: true, Addr: s3.DefaultAddr}, URL: "http://" + s3.DefaultAddr},
		"bucket": {Status: st, Bucket: "restic", Now: &st.Buckets[0], Days: 7, MaxDays: s3.MaxHistoryDays,
			States: []s3State{{ID: "c", At: now, Kind: "deleted"}, {ID: "b", At: now.Add(-time.Hour), Keys: 3, Kind: "replaced"}, {ID: "a", At: now.Add(-2 * time.Hour), Keys: 2}}},
		"gone":    {Status: st, Bucket: "nobody", MaxDays: s3.MaxHistoryDays},
		"deleted": {Status: st, Bucket: "old", Gone: true, Days: 7, MaxDays: s3.MaxHistoryDays, States: []s3State{{ID: "b", At: now, Kind: "deleted"}, {ID: "a", At: now.Add(-time.Hour), Keys: 2}}},
		"nothing": {Status: st, Bucket: "old", Gone: true, Days: 7, MaxDays: s3.MaxHistoryDays, States: []s3State{{ID: "b", At: now, Kind: "deleted"}}},
		"offline": {Status: s3.Status{}, Default: s3.DefaultAddr, Bucket: "restic", Days: 7, MaxDays: s3.MaxHistoryDays, States: []s3State{{ID: "a", At: now, Keys: 2}}},
	}
	// A bucket shared by the member's devices: the list on a device that
	// shares one and is attached to two, one bucket shared with every
	// device and one with the devices named.
	known := []s3Device{{Key: "ne6ftzx2aaaaaaaaaaaaaaaa", Name: "falcon"}}
	sharing := st
	sharing.SharingError = "s3-shared.json does not read (a bucket it shares)"
	sharing.Shared = []s3.SharedStatus{{Bucket: "restic", Every: true, Devices: []s3.SharedDevice{{Device: "ne6ftzx2aaaaaaaaaaaaaaaa", Changes: 12}}}}
	sharing.Attached = []s3.AttachedStatus{{Bucket: "family", Device: "ne6ftzx2aaaaaaaaaaaaaaaa", Answers: true}, {Bucket: "photos", Device: "ikpijbsqaaaaaaaaaaaaaaaa", Error: "it has not answered yet"}}
	some := st
	some.Shared = []s3.SharedStatus{{Bucket: "restic", Devices: []s3.SharedDevice{{Device: "ne6ftzx2aaaaaaaaaaaaaaaa", Changes: 12}}}}
	with := []s3SharedWith{{s3Device: known[0], Changes: 12}}
	cases["sharing"] = &s3Data{Status: sharing, URL: "http://" + s3.DefaultAddr, Known: known}
	cases["shared with every device"] = &s3Data{Status: sharing, Bucket: "restic", Now: &st.Buckets[0], Days: 7, MaxDays: s3.MaxHistoryDays, Known: known, IsShared: true, Every: true, With: with}
	cases["shared with one device"] = &s3Data{Status: some, Bucket: "restic", Now: &st.Buckets[0], Days: 7, MaxDays: s3.MaxHistoryDays, Known: known, IsShared: true, With: with}
	absolute := regexp.MustCompile(`(?:href|action|src)="(/[^"]*)"`)
	// A style or a handler as an attribute, a style element, a script
	// with a body: the content policy lets none of them through.
	inline := regexp.MustCompile(`<[^>]*\s(?:style|on[a-z]+)=|<style|<script(?: [^>]*)?>[^<]`)
	for _, lang := range Languages {
		for name, d := range cases {
			data := buildPage(Snapshot{buckets: true}, view{Path: s3Path, Name: "s3"}, tr(lang.Code))
			data.S3 = d
			var out bytes.Buffer
			if err := tmpl.ExecuteTemplate(&out, "page", data); err != nil {
				t.Fatalf("%s, %s: %v", lang.Code, name, err)
			}
			page := out.String()
			if strings.Contains(page, "%!") || strings.Contains(page, "<no value>") {
				t.Fatalf("%s, %s: a text was formatted with the wrong arguments: %s", lang.Code, name, page)
			}
			for _, m := range absolute.FindAllStringSubmatch(page, -1) {
				if !strings.HasPrefix(m[1], "/static/") {
					t.Errorf("%s, %s: %s is absolute", lang.Code, name, m[0])
				}
			}
			if !strings.Contains(page, `aria-current`) || !strings.Contains(page, catalogs[lang.Code]["s3.title"]) {
				t.Fatalf("%s, %s: the view is not the one shown: %s", lang.Code, name, firstLines(page))
			}
			// The page takes no inline style and no inline script.
			// The PowerShell line, as the page writes its quotes.
			if name == "windows" && !strings.Contains(page, `<p class="code">$env:AWS_ACCESS_KEY_ID = &#34;RNSAMPLE&#34;; $env:AWS_SECRET_ACCESS_KEY = &#34;sample&#34;</p>`) {
				t.Fatalf("%s: the line for PowerShell: %s", lang.Code, page)
			}
			// A deleted bucket with no state to take has no form that would
			// offer an empty choice.
			if name == "nothing" && (strings.Contains(page, `<select name="at"`) || strings.Contains(page, `action="action/s3-copy"`) || strings.Contains(page, `action="action/s3-set-back"`)) {
				t.Fatalf("%s: a choice with nothing in it: %s", lang.Code, page)
			}
			if inline.MatchString(page) {
				t.Fatalf("%s, %s: the view carries a style or a script of its own", lang.Code, name)
			}
			// Every text of a shared bucket is there in the language, and a
			// device is named by the name this one knows it under.
			c := catalogs[lang.Code]
			has := func(keys ...string) bool {
				for _, k := range keys {
					if !strings.Contains(page, template.HTMLEscapeString(c[k])) {
						t.Errorf("%s, %s: the text %s is not on the page", lang.Code, name, k)
						return false
					}
				}
				return true
			}
			switch name {
			case "sharing":
				has("s3.sharing.error", "s3.sharing.error.text", "s3.shared", "s3.shared.every", "s3.attached", "s3.attached.text", "s3.attached.by", "s3.attached.now",
					"s3.attached.answers", "s3.attached.silent", "s3.detach", "s3.attach", "s3.attach.name", "s3.attach.from", "s3.attach.find", "s3.device.key", "s3.attach.do", "s3.attach.text")
				if !strings.Contains(page, "falcon (ne6ftzx2aaaa)") || !strings.Contains(page, "<td class=\"name\">ikpijbsqaaaa</td>") || !strings.Contains(page, "it has not answered yet") {
					t.Fatalf("%s: the devices of the attached buckets: %s", lang.Code, page)
				}
			case "shared with every device":
				has("s3.share.title", "s3.share.text", "s3.share.every", "s3.share.device", "s3.share.changes", "s3.unshare.all", "s3.unshare.text")
				// Every device has it: there is no one to add and no one to take out.
				if strings.Contains(page, `action="action/s3-share"`) || strings.Contains(page, `name="device" value="ne6ftzx2aaaaaaaaaaaaaaaa"`) {
					t.Fatalf("%s: a bucket every device has, with a form for one device: %s", lang.Code, page)
				}
			case "shared with one device":
				has("s3.share.some", "s3.share.with", "s3.share.all", "s3.share.do", "s3.unshare.one", "s3.device.key")
				if !strings.Contains(page, `name="device" value="ne6ftzx2aaaaaaaaaaaaaaaa"`) || !strings.Contains(page, `<option value="ne6ftzx2aaaaaaaaaaaaaaaa">falcon (ne6ftzx2aaaa)</option>`) {
					t.Fatalf("%s: the device a bucket is shared with: %s", lang.Code, page)
				}
			case "bucket":
				has("s3.share.none")
			case "on":
				if strings.Contains(page, c["s3.shared"]+"</th>") {
					t.Fatalf("%s: a column for sharing where nothing is shared", lang.Code)
				}
			}
		}
	}
}

// The lines a tool is set up with: in the shell of the system, and with the
// secret key where a leading hyphen is not read as a flag.
func TestTheLinesThatSetAToolUp(t *testing.T) {
	k := s3.Keys{Access: "RNAB", Secret: "-s_e-c"}
	unix, win := s3Tools("linux", "http://127.0.0.1:4471", k), s3Tools("windows", "http://127.0.0.1:4471", k)
	if unix[0].Name != "restic" || unix[0].Lines[0] != "export AWS_ACCESS_KEY_ID=RNAB AWS_SECRET_ACCESS_KEY=-s_e-c" || unix[0].Lines[1] != "restic -r s3:http://127.0.0.1:4471/my-backups init" {
		t.Fatalf("restic: %q", unix[0].Lines)
	}
	if win[0].Lines[0] != `$env:AWS_ACCESS_KEY_ID = "RNAB"; $env:AWS_SECRET_ACCESS_KEY = "-s_e-c"` || win[0].Lines[1] != unix[0].Lines[1] {
		t.Fatalf("restic on Windows: %q", win[0].Lines)
	}
	want := "rclone config create redundanet s3 provider=Other endpoint=http://127.0.0.1:4471 access_key_id=RNAB secret_access_key=-s_e-c force_path_style=true"
	if unix[1].Name != "rclone" || len(unix[1].Lines) != 1 || unix[1].Lines[0] != want || win[1].Lines[0] != want {
		t.Fatalf("rclone: %q", unix[1].Lines)
	}
	for _, f := range strings.Fields(want)[1:] {
		if strings.HasPrefix(f, "-") {
			t.Fatalf("rclone would read %q as a flag", f)
		}
	}
}

// A form returns to a bucket's view only when the name is a bucket's.
func TestTheWayBackToABucket(t *testing.T) {
	for back, want := range map[string]string{
		"/s3?bucket=restic":           "/s3?bucket=restic",
		"/s3?bucket=my.backups-2":     "/s3?bucket=my.backups-2",
		"/s3?bucket=":                 "",
		"/s3?bucket=ab":               "",
		"/s3?bucket=Restic":           "",
		"/s3?bucket=restic&x=1":       "",
		"/s3?bucket=restic#x":         "",
		"/s3?bucket=a/../b":           "",
		"/s3?bucket=restic%2F":        "",
		"//example.org/s3?bucket=abc": "",
		"/s3":                         "",
		"s3?bucket=restic":            "",
	} {
		got, ok := s3Back(back)
		if got != want || ok != (want != "") {
			t.Errorf("back %q: %q %v", back, got, ok)
		}
	}
}
