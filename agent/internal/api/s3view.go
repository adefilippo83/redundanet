package api

import (
	"context"
	"errors"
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
// A bucket shared by the member's devices (RFC 0004) is on the view too:
// on the device that keeps it, with whom it is shared and the forms that
// change that; on a device attached to it, the device that keeps it and
// whether it answers. A device is named as the commands name it, by the
// name this device knows it under and the start of its key, and chosen
// from the devices this one knows or given by its whole key.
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
	Kind  string // "", "replaced", "before" or "deleted", as s3.State has it
}

// s3Device is a device of the member as the view names it.
type s3Device struct {
	Key  string
	Name string // as this device knows it; none for a device it only has the key of
}

// Label is the device's name here, when it has one, and the start of its
// key, as `redundanet s3 status` shows a device.
func (d s3Device) Label() string {
	short := d.Key
	if len(short) > 12 {
		short = short[:12]
	}
	if d.Name != "" {
		return d.Name + " (" + short + ")"
	}
	return short
}

// s3SharedWith is one device a bucket is shared with, or one that asked
// about a bucket shared with every device.
type s3SharedWith struct {
	s3Device
	Changes int64 // made for it since the agent started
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

	Known []s3Device // the member's other devices this one knows, to share with and to attach to
	// The bucket shown, as this device shares it: with every device of
	// the member, or with the devices in With. With every device, With
	// is the ones that asked.
	IsShared bool
	Every    bool
	With     []s3SharedWith
}

// Device is a device of the member by its key, as the view names it.
func (d *s3Data) Device(key string) string {
	for _, k := range d.Known {
		if k.Key == key {
			return k.Label()
		}
	}
	return s3Device{Key: key}.Label()
}

// SharedWith is how a bucket of the list is shared: nil when it is not.
func (d *s3Data) SharedWith(bucket string) *s3.SharedStatus {
	for i := range d.Shared {
		if d.Shared[i].Bucket == bucket {
			return &d.Shared[i]
		}
	}
	return nil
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
	snap := s.snapshot()
	for _, dev := range snap.Devices {
		if dev.Key != snap.Device {
			d.Known = append(d.Known, s3Device{Key: dev.Key, Name: dev.Name})
		}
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
	if sh := d.SharedWith(name); sh != nil {
		d.IsShared, d.Every = true, sh.Every
		for _, dev := range sh.Devices {
			d.With = append(d.With, s3SharedWith{s3Device: s3Device{Key: dev.Device}, Changes: dev.Changes})
		}
		for i := range d.With {
			for _, k := range d.Known {
				if k.Key == d.With[i].Key {
					d.With[i].Name = k.Name
				}
			}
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

// s3FormDevice is the device a form names: the whole key typed into it,
// or else the one chosen from the devices this one knows. None is the
// zero key. A text that is not a device key is an error, so that a slip
// in the key never shares a bucket with every device.
func s3FormDevice(r *http.Request) (identity.Key, bool, error) {
	word := strings.TrimSpace(r.FormValue("key"))
	if word == "" {
		word = strings.TrimSpace(r.FormValue("device"))
	}
	if word == "" {
		return identity.Key{}, false, nil
	}
	k, err := identity.ParseKey(word)
	return k, err == nil, err
}

// s3Labels names devices as the view does, for the word after a form.
func (s *Server) s3Labels(devices []identity.Key) string {
	snap := s.snapshot()
	out := make([]string, len(devices))
	for i, k := range devices {
		dev := s3Device{Key: k.String()}
		for _, known := range snap.Devices {
			if known.Key == dev.Key {
				dev.Name = known.Name
			}
		}
		out[i] = dev.Label()
	}
	return strings.Join(out, ", ")
}

// s3Which names the devices that have a bucket of one name, for the
// person who has to pick one: a device the form's choice offers by its
// label there, and any other by its whole key, which the form takes.
func (s *Server) s3Which(devices []identity.Key) string {
	snap := s.snapshot()
	out := make([]string, len(devices))
	for i, k := range devices {
		out[i] = k.String()
		for _, known := range snap.Devices {
			if known.Key == out[i] {
				out[i] = s3Device{Key: known.Key, Name: known.Name}.Label()
			}
		}
	}
	return strings.Join(out, ", ")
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
	case "s3-share", "s3-unshare":
		dev, named, err := s3FormDevice(r)
		if err != nil {
			return l.T("msg.s3.device"), true
		}
		var devices []identity.Key
		if named {
			devices = []identity.Key{dev}
		}
		if name == "s3-share" {
			with, err := b.Share(ctx, bucket, devices)
			if err != nil {
				return failed(err)
			}
			if len(with) == 0 {
				return l.T("msg.s3.share.every", bucket), false
			}
			return l.T("msg.s3.share", bucket, s.s3Labels(with)), false
		}
		left, err := b.Unshare(bucket, devices)
		if err != nil {
			return failed(err)
		}
		if len(left) == 0 {
			return l.T("msg.s3.unshare", bucket), false
		}
		return l.T("msg.s3.unshare.left", bucket, s.s3Labels(left)), false
	case "s3-attach":
		from, _, err := s3FormDevice(r)
		if err != nil {
			return l.T("msg.s3.device"), true
		}
		a, err := b.Attach(ctx, strings.TrimSpace(r.FormValue("name")), from)
		var which *s3.WhichDevice
		if errors.As(err, &which) {
			// The command's words name its flag; the form has a choice. A
			// device the choice does not offer is named by its whole key,
			// which is what the form's other field takes.
			if len(which.Devices) == 0 {
				return l.T("msg.s3.attach.none"), true
			}
			return l.T("msg.s3.attach.several", s.s3Which(which.Devices)), true
		}
		if err != nil {
			return failed(err)
		}
		keeper := a.Device
		if k, err := identity.ParseKey(a.Device); err == nil {
			keeper = s.s3Labels([]identity.Key{k})
		}
		if a.Warning != "" {
			return l.T("msg.s3.attach.warn", a.Bucket, keeper, a.Warning), false
		}
		return l.T("msg.s3.attach", a.Bucket, keeper), false
	case "s3-detach":
		if err := b.Detach(bucket); err != nil {
			return failed(err)
		}
		return l.T("msg.s3.detach", bucket), false
	}
	return "", true
}
