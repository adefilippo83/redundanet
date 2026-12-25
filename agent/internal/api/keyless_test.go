package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/update"
)

// keylessHarness is the local API of a storage node that holds no key
// (RFC 0006): no jobs, no S3 interface and no book of seats, and the
// bandwidth caps the agent keeps for it.
func keylessHarness(t *testing.T) (*harness, *Limits) {
	t.Helper()
	h := newHarness(t)
	caps := &Limits{UploadKBps: 800}
	h.srv.Attach(Runtime{
		Logs: h.srv.rt().Logs,
		Snapshot: func() Snapshot {
			return Snapshot{Version: "3.0.0-test", Network: "testnet", Device: "dev", Member: "mem", Admission: "listed",
				Roles: []string{"storage", "keyless"}, Keyless: true, Placement: &Placement{K: 2, N: 3, Servers: 4},
				Update: &update.Status{Enabled: true, Running: "3.0.0-test", Channel: "stable"}, Generated: time.Now()}
		},
		Actions: Actions{
			PairDevice: func(context.Context, string, string, bool, bool) (Device, error) {
				return Device{}, errors.New("this device is a storage node that holds no key of its member")
			},
		},
		Limits: func() (Limits, error) { return *caps, nil },
		SetLimits: func(l Limits) error {
			if l.UploadKBps < 0 || l.DownloadKBps < 0 {
				return errors.New("a bandwidth cap is 0 or a number of kilobytes per second")
			}
			*caps = l
			return nil
		},
	})
	return h, caps
}

// What a device with the key does, a storage node that holds no key
// answers with one line, the same for a backup, a restore, a bucket and
// a seat. It says what the node is and where the thing is done, and it
// is not the line of a device whose interface did not start.
func TestANodeWithoutTheKeyAnswersOneLine(t *testing.T) {
	h, _ := keylessHarness(t)
	ctx := context.Background()
	c := NewClient(h.srv.Addr(), h.token)
	const words = "storage node that holds no key of its member"
	_, backups := c.Backups(ctx)
	_, restores := c.RestoreList(ctx)
	_, buckets := c.S3Status(ctx)
	_, seats := c.Seats(ctx)
	for what, err := range map[string]error{
		"backup":       backups,
		"backup run":   c.BackupRun(ctx, ""),
		"restore test": c.BackupVerify(ctx),
		"restore":      restores,
		"s3":           buckets,
		"seats":        seats,
	} {
		if err == nil || !strings.Contains(err.Error(), words) || strings.Contains(err.Error(), "settings did not read") {
			t.Errorf("%s on a storage node without the key: %v", what, err)
		}
	}
	if r, err := c.S3Ready(ctx); err != nil || r.Ready || !strings.Contains(r.Missing, words) {
		t.Errorf("s3 ready on a storage node without the key: %+v %v", r, err)
	}
	// A device that is no such node and has no jobs says what it said.
	h.srv.Attach(Runtime{Snapshot: func() Snapshot { return Snapshot{Roles: []string{"hub"}} }})
	if _, err := c.Backups(ctx); err == nil || strings.Contains(err.Error(), words) || !strings.Contains(err.Error(), "runs no backup jobs") {
		t.Errorf("a device without jobs that is no such node: %v", err)
	}
	if _, err := c.Limits(ctx); err == nil || !strings.Contains(err.Error(), "runs no backup jobs") {
		t.Errorf("the caps of a device that has none: %v", err)
	}
	if err := c.BackupLimit(ctx, 1, 1); err == nil || !strings.Contains(err.Error(), "runs no backup jobs") {
		t.Errorf("setting the caps of a device that has none: %v", err)
	}
}

// The bandwidth caps are the device's, and a storage node without the
// key has them with no backup settings: they are read and set by the
// requests every device takes, with the token and not without.
func TestTheCapsOfADeviceWithoutJobs(t *testing.T) {
	h, caps := keylessHarness(t)
	ctx := context.Background()
	c := NewClient(h.srv.Addr(), h.token)
	if l, err := c.Limits(ctx); err != nil || l.UploadKBps != 800 || l.DownloadKBps != 0 {
		t.Fatalf("the caps: %+v %v", l, err)
	}
	if err := c.BackupLimit(ctx, 2000, 300); err != nil || caps.UploadKBps != 2000 || caps.DownloadKBps != 300 {
		t.Fatalf("setting the caps: %v, %+v", err, *caps)
	}
	if err := c.BackupLimit(ctx, -1, 0); err == nil || caps.UploadKBps != 2000 {
		t.Fatalf("a cap below zero: %v, %+v", err, *caps)
	}
	for _, r := range []*http.Response{
		h.req(http.MethodGet, "/api/limits", nil, ""),
		h.req(http.MethodPost, "/api/backup/limit", map[string]string{"Content-Type": "application/json"}, `{"upload_kbps":1}`),
		h.req(http.MethodGet, "/api/limits", map[string]string{"Authorization": "Bearer wrong"}, ""),
	} {
		if r.StatusCode != http.StatusUnauthorized && r.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s without the token: %d", r.Request.Method, r.Request.URL.Path, r.StatusCode)
		}
		r.Body.Close()
	}
	if caps.UploadKBps != 2000 {
		t.Fatalf("the caps were set without the token: %+v", *caps)
	}
}

// The page of a storage node without the key says that the node holds
// no encryption key and backs up nothing, and has no form that takes the
// twelve words: the phrase is not typed on such a node.
func TestThePageOfANodeWithoutTheKey(t *testing.T) {
	h, _ := keylessHarness(t)
	ctx := context.Background()
	link, err := NewClient(h.srv.Addr(), h.token).LoginLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	page, base := openPage(t, browser, link)
	get := func(path string) string {
		t.Helper()
		r, err := browser.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b := new(strings.Builder)
		buf := make([]byte, 32<<10)
		for {
			n, err := r.Body.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		if strings.Contains(b.String(), "%!") {
			t.Fatalf("a page with a broken text: %s", firstLines(b.String()))
		}
		return b.String()
	}
	if !strings.Contains(page, "This device is part of the network") || !strings.Contains(page, "does not hold your encryption key, so it runs no backup of its own") {
		t.Fatalf("the overview of a storage node without the key: %s", firstLines(page))
	}
	// The card that says where the device's files are is for a device
	// that has files of its own on the network: nothing is encrypted on
	// this one.
	if strings.Contains(page, "Where your files are") || strings.Contains(page, "encrypted on this computer") {
		t.Errorf("the overview of a storage node without the key says where its files are, and it stores none of its own")
	}
	network := get("/network")
	for _, want := range []string{"storage, keyless", "Encryption key", "Not on this device: it stores for the network"} {
		if !strings.Contains(network, want) {
			t.Errorf("the network view of a storage node without the key lacks %q", want)
		}
	}
	for _, not := range []string{`action="action/device-pair"`, `name="phrase"`, `name="withkey"`} {
		if strings.Contains(network, not) {
			t.Errorf("the network view of a storage node without the key has %q: the phrase is not typed there", not)
		}
	}
	// A device with the key has the form, with the choice, and no such line.
	h2 := newHarness(t)
	link, err = NewClient(h2.srv.Addr(), h2.token).LoginLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ = cookiejar.New(nil)
	browser = &http.Client{Jar: jar}
	_, base = openPage(t, browser, link)
	network = get("/network")
	for _, want := range []string{`action="action/device-pair"`, `name="storage"`, `name="withkey"`} {
		if !strings.Contains(network, want) {
			t.Errorf("the network view of a device with the key lacks %q", want)
		}
	}
	if strings.Contains(network, "Not on this device: it stores for the network") {
		t.Error("a device with the key says it holds none")
	}
}

// The page of the member's computer shows a storage node without the key
// as what it is: the key is not on it, and the two things a member may
// start on a device that backs up are not offered. A device that holds
// the key has no such line.
func TestTheRemoteViewOfANodeWithoutTheKey(t *testing.T) {
	node, laptop := testDeviceKey(t), testDeviceKey(t)
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	srv, err := Start(ctx, Config{Addr: "127.0.0.1:0", DataDir: dir, Log: lg,
		Snapshot: func() Snapshot {
			return Snapshot{Version: "3.0.0-near", Network: "testnet", Device: "near", Member: "mem", Roles: []string{"client"},
				Devices: []Device{{Key: node, Name: "shelf", Roles: []string{"storage", "keyless"}}, {Key: laptop, Name: "desk", Roles: []string{"client"}}}, Generated: time.Now()}
		},
		Actions: Actions{
			RemoteView: func(_ context.Context, device string) (*RemoteView, error) {
				s := Snapshot{Version: "9.9.9-far", Uptime: "5h", Device: device, Update: &update.Status{Enabled: true, Running: "9.9.9-far"}}
				if device == node {
					s.Roles, s.Keyless = []string{"storage", "keyless"}, true
				} else {
					s.Roles = []string{"client"}
				}
				return &RemoteView{Snapshot: s}, nil
			},
		}})
	if err != nil {
		t.Fatal(err)
	}
	_, token, err := ReadClientConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	browser := &http.Client{Jar: jar}
	view := func(device string) string {
		t.Helper()
		link, err := NewClient(srv.Addr(), token).LoginLinkTo(ctx, device)
		if err != nil {
			t.Fatal(err)
		}
		r, err := browser.Get(link)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil || r.StatusCode != http.StatusOK || strings.Contains(string(b), "%!") {
			t.Fatalf("the view of a device: %d %v", r.StatusCode, err)
		}
		return string(b)
	}
	far := view(node)
	for _, want := range []string{"storage, keyless", "Encryption key", "Not on this device: it stores for the network", `value="update-check"`} {
		if !strings.Contains(far, want) {
			t.Errorf("the view of a storage node without the key lacks %q", want)
		}
	}
	for _, not := range []string{`value="backup-run"`, `value="backup-verify"`} {
		if strings.Contains(far, not) {
			t.Errorf("the view of a storage node without the key offers %q, and it backs up nothing", not)
		}
	}
	if desk := view(laptop); strings.Contains(desk, "Encryption key") || strings.Contains(desk, "Not on this device") {
		t.Errorf("the view of a device that holds the key says that it holds none")
	}
}
