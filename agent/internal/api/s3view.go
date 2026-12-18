package api

import (
	"context"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// The S3 view: the interface on and off, what a tool is given to reach it,
// the buckets, and one bucket with its earlier states, a copy and a
// set-back. Reading is a GET that changes nothing; every change is a form.
//
// The key pair is in no page that is merely read. A form asks for it, and
// the one page read after that form shows it: a reload does not, and the
// page's own refresh neither takes it nor uses the asking up.

const s3Path = "/s3"

const (
	// s3ViewTimeout bounds what one read of the view waits for the buckets.
	s3ViewTimeout = 30 * time.Second
	// s3ActTimeout bounds a form: a copy and a set-back are answered when
	// the network holds them, and turning the interface off folds first.
	s3ActTimeout = 3 * time.Minute
)

// s3Tool is the lines that set one tool up against the interface.
type s3Tool struct {
	Name  string
	Lines []string
}

type s3State struct {
	ID    string
	At    time.Time
	Keys  int64
	Bytes int64
	Kind  string // "", "replaced" or "deleted", as s3.State has it
}

// s3Data is what the S3 view shows: the interface and its buckets, or one
// bucket.
type s3Data struct {
	s3.Status
	URL     string   // what a tool is given, while the interface listens
	Default string   // the address the interface takes unless given another
	Keys    *s3.Keys // the key pair, on the one page read after it was asked for
	Tools   []s3Tool // with the key pair in them, so only beside it
	Cleanup string   // the command a cleanup that waits is let go on with

	Bucket  string // the bucket shown, when the view is one bucket's
	Err     string
	Now     *s3.BucketStatus // what the bucket holds; nil while the interface is off
	Gone    bool             // the bucket was deleted: its states are what is left of it
	Days    int
	MaxDays int
	States  []s3State // newest first
}

// Pickable says whether the bucket has an earlier state to copy or to be
// set back to: the one that says the bucket was deleted is neither.
func (d *s3Data) Pickable() bool {
	for _, st := range d.States {
		if st.Kind != "deleted" {
			return true
		}
	}
	return false
}

// s3Tools is the lines that set restic and rclone up, in the shell of the
// system the agent runs on. The secret key is letters, digits, hyphens and
// underscores and may begin with a hyphen, so rclone is given key=value: a
// value on its own that begins with a hyphen it would read as a flag.
func s3Tools(goos, url string, k s3.Keys) []s3Tool {
	env := "export AWS_ACCESS_KEY_ID=" + k.Access + " AWS_SECRET_ACCESS_KEY=" + k.Secret
	if goos == "windows" {
		env = `$env:AWS_ACCESS_KEY_ID = "` + k.Access + `"; $env:AWS_SECRET_ACCESS_KEY = "` + k.Secret + `"`
	}
	return []s3Tool{
		{Name: "restic", Lines: []string{env, "restic -r s3:" + url + "/my-backups init"}},
		{Name: "rclone", Lines: []string{"rclone config create redundanet s3 provider=Other endpoint=" + url + " access_key_id=" + k.Access + " secret_access_key=" + k.Secret + " force_path_style=true"}},
	}
}

// s3Back is a bucket's view as a form's "back" names it, and whether the
// text is one: the name must be a bucket's, so nothing else can be made the
// target of a redirect. A bucket's name needs no escaping in an address.
func s3Back(back string) (string, bool) {
	name, ok := strings.CutPrefix(back, s3Path+"?bucket=")
	if !ok || !s3.IsBucketName(name) {
		return "", false
	}
	return s3Path + "?bucket=" + name, true
}

// s3View reads the view. keys says the key pair is shown; live says the
// page's own refresh asks, which follows the numbers and reads no history.
func (s *Server) s3View(r *http.Request, keys, live bool) *s3Data {
	b := s.s3()
	ctx, cancel := context.WithTimeout(r.Context(), s3ViewTimeout)
	defer cancel()
	d := &s3Data{Status: *b.Status(ctx), Default: s3.DefaultAddr, MaxDays: s3.MaxHistoryDays, Cleanup: "redundanet backup cleanup --force"}
	if s.cfg.DataDir == nodeDataDir {
		d.Cleanup = "sudo redundanet3 backup cleanup --force"
	}
	if d.Listening {
		d.URL = "http://" + d.Addr
	}
	if keys && d.Listening {
		if k, err := b.Keys(false); err == nil {
			d.Keys, d.Tools = &k, s3Tools(runtime.GOOS, d.URL, k)
		}
	}
	name := r.URL.Query().Get("bucket")
	if name == "" {
		return d
	}
	if !s3.IsBucketName(name) {
		// Not a name a bucket can have: the list, which says nothing of it.
		return d
	}
	d.Bucket = name
	for i := range d.Buckets {
		if d.Buckets[i].Name == name {
			d.Now = &d.Buckets[i]
		}
	}
	if live {
		return d
	}
	h, err := b.History(ctx, name, 0)
	if err != nil {
		d.Err = err.Error()
		return d
	}
	d.Days = h.Days
	for i := len(h.States) - 1; i >= 0; i-- {
		st := h.States[i]
		d.States = append(d.States, s3State{ID: st.ID, At: st.At, Keys: st.Keys, Bytes: st.Bytes, Kind: st.Kind})
	}
	// The buckets were read and this one is not among them, and it has
	// states: it was deleted, and a set-back brings it back.
	d.Gone = d.Listening && d.Error == "" && d.Now == nil && len(d.States) > 0
	return d
}

// s3Act is the page action behind the S3 view's forms. The reason of a
// refusal is the agent's own text, as for every other form of the page.
func (s *Server) s3Act(r *http.Request, name string, l tr) (string, bool) {
	b := s.s3()
	if b == nil {
		return "", true
	}
	ctx, cancel := context.WithTimeout(r.Context(), s3ActTimeout)
	defer cancel()
	failed := func(err error) (string, bool) { return l.T("msg.s3.failed", err.Error()), true }
	bucket := strings.TrimSpace(r.FormValue("bucket"))
	switch name {
	case "s3-on":
		addr, _, err := b.On(strings.TrimSpace(r.FormValue("addr")))
		if err != nil {
			return l.T("msg.s3.on.failed", err.Error()), true
		}
		// As the command prints it when it turns the interface on.
		s.showKeys()
		return l.T("msg.s3.on", "http://"+addr), false
	case "s3-off":
		if err := b.Off(); err != nil {
			return failed(err)
		}
		return l.T("msg.s3.off"), false
	case "s3-key":
		if !b.Status(ctx).Listening {
			return failed(s3.ErrOff)
		}
		s.showKeys()
		return "", false
	case "s3-key-new":
		if _, err := b.Keys(true); err != nil {
			return failed(err)
		}
		s.showKeys()
		return l.T("msg.s3.key.new"), false
	case "s3-history":
		days, err := strconv.Atoi(strings.TrimSpace(r.FormValue("days")))
		if err != nil || days < 1 || days > s3.MaxHistoryDays {
			return l.T("msg.s3.days", s3.MaxHistoryDays), true
		}
		h, err := b.History(ctx, bucket, days)
		if err != nil {
			return failed(err)
		}
		return l.T("msg.s3.history", h.Bucket, h.Days), false
	case "s3-copy":
		to := strings.TrimSpace(r.FormValue("name"))
		// The zero key is this device: a bucket of another device of the
		// member is taken over by the command.
		if err := b.Copy(ctx, bucket, to, r.FormValue("at"), identity.Key{}); err != nil {
			return failed(err)
		}
		return l.T("msg.s3.copy", to, bucket), false
	case "s3-set-back":
		at := r.FormValue("at")
		if at == "" {
			return l.T("msg.s3.setback.which"), true
		}
		if err := b.SetBack(ctx, bucket, at); err != nil {
			return failed(err)
		}
		return l.T("msg.s3.setback", bucket), false
	}
	return "", true
}
