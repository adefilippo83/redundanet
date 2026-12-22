package api

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// A bucket shared by the member's devices, with a browser's session: on
// the device that keeps it, shared with every device, with one chosen from
// the devices this one knows and with one given by its key, and taken
// back; on another device, attached and detached. A slip in a key shares
// nothing, no read changes anything, and the log names no bucket.
func TestSharedBucketsFromThePage(t *testing.T) {
	h := newHarness(t)
	link, err := NewClient(h.srv.Addr(), h.token).LoginLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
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
	get := func(path string) string {
		t.Helper()
		b, _ := read(browser.Get(base + path))
		return b
	}
	post := func(action, back string, v url.Values) (string, string) {
		t.Helper()
		v.Set("csrf", csrf)
		v.Set("back", back)
		b, r := read(browser.PostForm(base+"/action/"+action, v))
		return b, strings.TrimPrefix(r.Request.URL.String(), base)
	}

	// Two other devices of the member: one this device knows by a name,
	// one it has only the key of.
	var falcon, other identity.Key
	falcon[0], other[0] = 1, 2
	fake := &buckets{on: true, keys: s3.Keys{Access: "RNOLD", Secret: "-old_secret"}}
	rt := *h.srv.rt()
	rt.S3 = fake
	snapshot := rt.Snapshot
	rt.Snapshot = func() Snapshot {
		s := snapshot()
		s.Devices = []Device{{Key: falcon.String(), Name: "falcon", Roles: []string{"client", "storage"}}}
		return s
	}
	h.srv.Attach(rt)
	asked := func() string {
		var out []string
		for _, a := range fake.asked {
			if a != "status" && !strings.HasPrefix(a, "history") {
				out = append(out, a)
			}
		}
		fake.asked = nil
		return strings.Join(out, "|")
	}
	falconLabel := "falcon (" + falcon.String()[:12] + ")"

	// Nothing is shared and nothing attached: the list has no column for
	// it, and the form that attaches offers the device this one knows.
	page = get("/s3")
	if !strings.Contains(page, `action="action/s3-attach"`) || !strings.Contains(page, `<option value="`+falcon.String()+`">`+falconLabel+`</option>`) ||
		strings.Contains(page, "Shared with</th>") || strings.Contains(page, `action="action/s3-detach"`) {
		t.Fatalf("the list with nothing shared: %s", page)
	}
	// The bucket: not shared, and the form that shares it.
	page = get("/s3?bucket=restic")
	if !strings.Contains(page, "Not shared: only this device") || !strings.Contains(page, `action="action/s3-share"`) || strings.Contains(page, `action="action/s3-unshare"`) ||
		!strings.Contains(page, `<option value="">every device of yours</option><option value="`+falcon.String()+`">`+falconLabel+`</option>`) {
		t.Fatalf("a bucket that is not shared: %s", page)
	}
	if got := asked(); got != "" {
		t.Fatalf("reading the view asked the interface for %q", got)
	}

	// No form without the session's token, and none by a GET.
	for _, a := range []string{"s3-share", "s3-unshare", "s3-attach", "s3-detach"} {
		r, err := browser.PostForm(base+"/action/"+a, url.Values{"back": {"/s3"}, "bucket": {"restic"}, "name": {"restic"}})
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("the form %s without the token: %d", a, r.StatusCode)
		}
		if r, err = browser.Get(base + "/action/" + a + "?csrf=" + csrf + "&bucket=restic&name=restic"); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusNotFound {
			t.Fatalf("GET of the form %s: %d", a, r.StatusCode)
		}
	}
	if got := asked(); got != "" {
		t.Fatalf("the refused forms reached the interface: %q", got)
	}

	// Shared with every device, and the page is the bucket's again.
	bucket := "/s3?bucket=restic"
	page, at := post("s3-share", bucket, url.Values{"bucket": {"restic"}, "device": {""}, "key": {""}})
	if at != bucket || !strings.Contains(page, "restic is shared with every device of yours.") || asked() != "share restic" {
		t.Fatalf("sharing with every device: %s %s", at, page)
	}
	// With the device chosen, which is named as this device knows it.
	page, _ = post("s3-share", bucket, url.Values{"bucket": {"restic"}, "device": {falcon.String()}})
	if !strings.Contains(page, "restic is shared with: "+falconLabel+".") || asked() != "share restic "+falcon.Short() {
		t.Fatalf("sharing with a device of the list: %s", page)
	}
	// With a key typed in, which counts before the choice beside it.
	page, _ = post("s3-share", bucket, url.Values{"bucket": {"restic"}, "device": {falcon.String()}, "key": {" " + other.String() + " "}})
	if !strings.Contains(page, "restic is shared with: "+other.String()[:12]+".") || asked() != "share restic "+other.Short() {
		t.Fatalf("sharing with a device by its key: %s", page)
	}
	// A slip in the key shares with nobody: never with every device.
	for _, slip := range []string{"falcon", other.String()[:51], other.String() + "a"} {
		page, _ = post("s3-share", bucket, url.Values{"bucket": {"restic"}, "key": {slip}})
		if !strings.Contains(page, "That is not a device key") || asked() != "" {
			t.Fatalf("a key that is none (%q): %s", slip, page)
		}
		page, _ = post("s3-unshare", bucket, url.Values{"bucket": {"restic"}, "device": {slip}})
		if !strings.Contains(page, "That is not a device key") || asked() != "" {
			t.Fatalf("taking a bucket back from a key that is none (%q): %s", slip, page)
		}
		page, _ = post("s3-attach", "/s3", url.Values{"name": {"restic"}, "key": {slip}})
		if !strings.Contains(page, "That is not a device key") || asked() != "" {
			t.Fatalf("attaching to a key that is none (%q): %s", slip, page)
		}
	}
	// A refusal is in the agent's words.
	page, _ = post("s3-share", "/s3", url.Values{"bucket": {"nobody"}})
	if !strings.Contains(page, "Not done: this device has no bucket of that name") {
		t.Fatalf("sharing a bucket that is not there: %s", page)
	}
	asked()

	// Shared with the devices named: each with what was made for it and a
	// form that takes it back from that one, and the form that adds one.
	fake.shared = []s3.SharedStatus{{Bucket: "restic", Devices: []s3.SharedDevice{{Device: falcon.String(), Changes: 41}, {Device: other.String(), Changes: 7}}}}
	page = get(bucket)
	if !strings.Contains(page, "Shared with these devices.") || !strings.Contains(page, "<td class=\"name\">"+falconLabel+"</td><td>41</td>") || !strings.Contains(page, "<td class=\"name\">"+other.String()[:12]+"</td><td>7</td>") ||
		!strings.Contains(page, `name="device" value="`+falcon.String()+`"><button`) || !strings.Contains(page, `name="device" value="`+other.String()+`"><button`) ||
		!strings.Contains(page, `action="action/s3-share"`) || !strings.Contains(page, "Stop sharing restic") {
		t.Fatalf("a bucket shared with two devices: %s", page)
	}
	if list := get("/s3"); !strings.Contains(list, "Shared with</th>") || !strings.Contains(list, "<td>2 of your devices</td>") {
		t.Fatalf("the list with a shared bucket: %s", list)
	}
	asked()
	// Taken back from one: the page says who still has it.
	fake.left = []identity.Key{other}
	page, at = post("s3-unshare", bucket, url.Values{"bucket": {"restic"}, "device": {falcon.String()}})
	if at != bucket || !strings.Contains(page, "restic is still shared with: "+other.String()[:12]+".") || asked() != "unshare restic "+falcon.Short() {
		t.Fatalf("taking a bucket back from one device: %s %s", at, page)
	}
	// Taken back from all.
	fake.left = nil
	page, _ = post("s3-unshare", bucket, url.Values{"bucket": {"restic"}})
	if !strings.Contains(page, "restic is no longer shared.") || asked() != "unshare restic" {
		t.Fatalf("taking a bucket back: %s", page)
	}
	// Shared with every device: nobody to add and nobody to take out, and
	// the devices are the ones that asked.
	fake.shared = []s3.SharedStatus{{Bucket: "restic", Every: true, Devices: []s3.SharedDevice{{Device: falcon.String(), Changes: 3}}}}
	page = get(bucket)
	if !strings.Contains(page, "Shared with every device of yours, also the ones you add later.") || !strings.Contains(page, "<td class=\"name\">"+falconLabel+"</td><td>3</td>") ||
		strings.Contains(page, `action="action/s3-share"`) || strings.Contains(page, `name="device" value="`+falcon.String()+`"><button`) || !strings.Contains(page, "Stop sharing restic") {
		t.Fatalf("a bucket shared with every device: %s", page)
	}
	if list := get("/s3"); !strings.Contains(list, "<td>every device of yours</td>") {
		t.Fatalf("the list with a bucket every device has: %s", list)
	}
	asked()

	// Attached, on another device. Without a device the agent looks for
	// the one, and when it cannot tell, the page says what the form has.
	fake.which = &s3.WhichDevice{}
	page, at = post("s3-attach", "/s3", url.Values{"name": {" family "}})
	if at != "/s3" || !strings.Contains(page, "None of your other devices has a bucket of that name.") || strings.Contains(page, "--from") || asked() != "attach family "+(identity.Key{}).Short() {
		t.Fatalf("attaching without the device, which the agent does not find: %s %s", at, page)
	}
	// More than one has it, after a take-over: the page names them, the
	// one the form offers as the form does and the other by the whole
	// key the form takes.
	fake.which = &s3.WhichDevice{Devices: []identity.Key{falcon, other}}
	page, _ = post("s3-attach", "/s3", url.Values{"name": {"family"}})
	if !strings.Contains(page, "More than one of your devices has a bucket of that name: "+falconLabel+", "+other.String()+".") || strings.Contains(page, "--from") {
		t.Fatalf("attaching without the device, when two have the bucket: %s", page)
	}
	asked()
	fake.which = nil
	// A device that does not answer just then: attached, and said so.
	page, _ = post("s3-attach", "/s3", url.Values{"name": {"family"}, "device": {falcon.String()}})
	if !strings.Contains(page, "This device is attached to family, which "+falconLabel+" keeps") || !strings.Contains(page, "did not answer just now") || asked() != "attach family "+falcon.Short() {
		t.Fatalf("attaching to a device that is away: %s", page)
	}
	fake.answers = true
	page, _ = post("s3-attach", "/s3", url.Values{"name": {"family"}, "key": {other.String()}})
	if !strings.Contains(page, "This device answers family too, which "+other.String()[:12]+" keeps.") || asked() != "attach family "+other.Short() {
		t.Fatalf("attaching by a key: %s", page)
	}
	// The attached buckets, with the device that keeps each and whether
	// it answers, and why when it does not.
	fake.attached = []s3.AttachedStatus{{Bucket: "family", Device: falcon.String(), Answers: true}, {Bucket: "photos", Device: other.String(), Error: "the device that keeps the bucket did not answer"}}
	page = get("/s3")
	if !strings.Contains(page, "<td class=\"name\">family</td><td class=\"name\">"+falconLabel+"</td>") || !strings.Contains(page, "it answers") || !strings.Contains(page, "<td class=\"name\">photos</td><td class=\"name\">"+other.String()[:12]+"</td>") ||
		!strings.Contains(page, "it does not answer") || !strings.Contains(page, "the device that keeps the bucket did not answer") || strings.Count(page, `action="action/s3-detach"`) != 2 {
		t.Fatalf("the attached buckets: %s", page)
	}
	// A bucket this device is attached to is none of its own: it has no
	// view of its own with a history.
	if strings.Contains(page, `href="s3?bucket=family"`) {
		t.Fatalf("an attached bucket with a view of its own: %s", page)
	}
	asked()
	page, at = post("s3-detach", "/s3", url.Values{"bucket": {"family"}})
	if at != "/s3" || !strings.Contains(page, "This device no longer answers family.") || asked() != "detach family" {
		t.Fatalf("detaching: %s %s", at, page)
	}

	// A list that does not read is said, on the view.
	fake.sharingErr = "s3-shared.json does not read (a bucket it shares)"
	if page = get("/s3"); !strings.Contains(page, "The list of shared buckets does not read") || !strings.Contains(page, "s3-shared.json does not read (a bucket it shares)") {
		t.Fatalf("a list that does not read: %s", page)
	}

	// The log names no bucket and no device's key, after all of it.
	for _, ln := range h.srv.logs().Last(100) {
		for _, name := range []string{"restic", "family", "photos", "nobody", falcon.String(), other.String(), "bucket="} {
			if strings.Contains(ln.Msg, name) || strings.Contains(ln.Attrs, name) {
				t.Fatalf("the log names %q: %s %s", name, ln.Msg, ln.Attrs)
			}
		}
	}
}
