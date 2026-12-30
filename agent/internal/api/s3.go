package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// S3 is the agent's S3 interface as the API turns it on and off and asks
// it: internal/s3's Service. The interface itself listens on a port of
// its own; here are only its commands.
type S3 interface {
	On(addr string) (string, s3.Keys, error)
	Off() error
	Keys(renew bool) (s3.Keys, error)
	Status(ctx context.Context) *s3.Status
	History(ctx context.Context, bucket string, days int) (*s3.History, error)
	Make(ctx context.Context, bucket string) (made bool, err error)
	Copy(ctx context.Context, bucket, name, at string, device identity.Key) error
	SetBack(ctx context.Context, bucket, at string) error
	// A bucket shared by the member's devices (RFC 0004).
	Share(ctx context.Context, bucket string, devices []identity.Key) ([]identity.Key, error)
	Unshare(bucket string, devices []identity.Key) ([]identity.Key, error)
	Attach(ctx context.Context, bucket string, from identity.Key) (*s3.Attachment, error)
	Detach(bucket string) error
	// Whether a program beside the agent may start (RFC 0005).
	Ready(ctx context.Context) *s3.Ready
	// Several devices that can keep one bucket (RFC 0007): this device
	// stands by for a bucket another keeps, or takes it. Told has the
	// device's root say whom its buckets are lent to, after that
	// changed, for the device that takes one.
	Standby(ctx context.Context, bucket string, on bool, after time.Duration) (*s3.Standing, error)
	Take(ctx context.Context, bucket string) (*s3.Taken, error)
	Told(ctx context.Context) error
}

// S3Shared is the answer to sharing a bucket and to taking it back: who
// it is shared with from now on.
type S3Shared struct {
	Bucket string `json:"bucket"`
	// Every says it is shared with every device of the member. Devices
	// is otherwise the devices, by their keys; none, it is not shared.
	Every   bool     `json:"every_device"`
	Devices []string `json:"devices"`
}

// S3On is the answer to turning the interface on, and to asking for the
// key pair, which has no address.
type S3On struct {
	Addr      string `json:"addr,omitempty"`
	AccessKey string `json:"access_key"`
	SecretKey string `json:"secret_key"`
}

func (s *Server) s3() S3 {
	if rt := s.rt(); rt != nil {
		return rt.S3
	}
	return nil
}

// needS3 lets a request through to the interface's commands. None of
// them is a GET that changes anything, and the key pair is only ever
// answered to a POST.
func (s *Server) needS3(w http.ResponseWriter, r *http.Request) bool {
	if !s.requireAPI(w, r) {
		return false
	}
	return s.haveS3(w)
}

// haveS3 says the device has an interface, and answers why not.
func (s *Server) haveS3(w http.ResponseWriter) bool {
	if s.s3() == nil {
		if s.keyless() {
			http.Error(w, noKeyHere, http.StatusNotImplemented)
			return false
		}
		http.Error(w, "this device has no S3 interface: it runs no backup jobs, or the interface's settings did not read (see the agent's log)", http.StatusNotImplemented)
		return false
	}
	return true
}

func s3Input(w http.ResponseWriter, r *http.Request, in any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(in); err != nil && err != io.EOF {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) apiS3Status(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	writeJSON(w, s.s3().Status(r.Context()))
}

// apiS3Ready answers `redundanet s3 ready`. It is answered in every
// state of the agent, the one without an identity too: what asks is
// whatever starts the program beside the agent, and it asks until the
// answer is yes.
func (s *Server) apiS3Ready(w http.ResponseWriter, r *http.Request) {
	if !s.requireAPI(w, r) {
		return
	}
	switch rt := s.rt(); {
	case rt == nil:
		writeJSON(w, &s3.Ready{Missing: "this device has no identity yet"})
	case rt.S3 == nil && s.keyless():
		writeJSON(w, &s3.Ready{Missing: noKeyHere})
	case rt.S3 == nil:
		writeJSON(w, &s3.Ready{Missing: "this device has no S3 interface: it runs no backup jobs, or the interface's settings did not read (see the agent's log)"})
	default:
		writeJSON(w, rt.S3.Ready(r.Context()))
	}
}

func (s *Server) apiS3On(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Addr string `json:"addr"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	addr, keys, err := s.s3().On(in.Addr)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, S3On{Addr: addr, AccessKey: keys.Access, SecretKey: keys.Secret})
}

func (s *Server) apiS3Off(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	if err := s.s3().Off(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"result": "the S3 interface is off"})
}

func (s *Server) apiS3Key(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		New bool `json:"new"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	keys, err := s.s3().Keys(in.New)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, S3On{AccessKey: keys.Access, SecretKey: keys.Secret})
}

func (s *Server) apiS3History(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	in := struct {
		Bucket string `json:"bucket"`
		Days   int    `json:"days"`
	}{Bucket: r.URL.Query().Get("bucket")}
	if r.Method == http.MethodPost {
		if !s3Input(w, r, &in) {
			return
		}
		if in.Days <= 0 {
			http.Error(w, "the history days are 1 or more", http.StatusBadRequest)
			return
		}
	}
	h, err := s.s3().History(r.Context(), in.Bucket, in.Days)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, h)
}

func (s *Server) apiS3Make(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	made, err := s.s3().Make(r.Context(), in.Bucket)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"made": made})
}

func (s *Server) apiS3Copy(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
		Name   string `json:"name"`
		At     string `json:"at"`
		Device string `json:"device"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	var dev identity.Key
	if in.Device != "" {
		k, err := identity.ParseKey(in.Device)
		if err != nil {
			http.Error(w, "the device is not a device's key, as redundanet restore list shows it", http.StatusBadRequest)
			return
		}
		dev = k
	}
	if err := s.s3().Copy(r.Context(), in.Bucket, in.Name, in.At, dev); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"result": "bucket " + in.Name + " made"})
}

func (s *Server) apiS3SetBack(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
		At     string `json:"at"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	if err := s.s3().SetBack(r.Context(), in.Bucket, in.At); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"result": "bucket " + in.Bucket + " set back"})
}

// s3Devices reads a request that names a bucket and devices of the
// member by their keys.
func (s *Server) s3Devices(w http.ResponseWriter, r *http.Request) (bucket string, devices []identity.Key, ok bool) {
	var in struct {
		Bucket  string   `json:"bucket"`
		Devices []string `json:"devices"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil && err != io.EOF {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return "", nil, false
	}
	for _, d := range in.Devices {
		k, err := identity.ParseKey(d)
		if err != nil {
			http.Error(w, "a device is named by its key", http.StatusBadRequest)
			return "", nil, false
		}
		devices = append(devices, k)
	}
	return in.Bucket, devices, true
}

func s3Shared(bucket string, share bool, left []identity.Key) S3Shared {
	out := S3Shared{Bucket: bucket, Every: share && len(left) == 0, Devices: []string{}}
	for _, k := range left {
		out.Devices = append(out.Devices, k.String())
	}
	return out
}

func (s *Server) apiS3Share(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	bucket, devices, ok := s.s3Devices(w, r)
	if !ok {
		return
	}
	with, err := s.s3().Share(r.Context(), bucket, devices)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s3Shared(bucket, true, with))
}

func (s *Server) apiS3Unshare(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	bucket, devices, ok := s.s3Devices(w, r)
	if !ok {
		return
	}
	left, err := s.s3().Unshare(bucket, devices)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, s3Shared(bucket, false, left))
}

func (s *Server) apiS3Attach(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
		From   string `json:"from"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	var from identity.Key
	if in.From != "" {
		k, err := identity.ParseKey(in.From)
		if err != nil {
			http.Error(w, "the device is named by its key", http.StatusBadRequest)
			return
		}
		from = k
	}
	a, err := s.s3().Attach(r.Context(), in.Bucket, from)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, a)
}

func (s *Server) apiS3Detach(w http.ResponseWriter, r *http.Request) {
	if !s.needS3(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	if err := s.s3().Detach(in.Bucket); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]string{"result": "detached"})
}

// needS3Switch is needS3 for the two requests that move a bucket from
// one device to another. They are the command line's alone, as the
// requests about seats are: no page asks them.
func (s *Server) needS3Switch(w http.ResponseWriter, r *http.Request) bool {
	if !s.auth.bearer(r) {
		http.Error(w, "standing by for a bucket and taking one are the command line's: redundanet s3 standby, redundanet s3 take", http.StatusForbidden)
		return false
	}
	// The request was held to the token once, and is not again: what
	// signs it is good for one asking.
	return s.haveS3(w)
}

func (s *Server) apiS3Standby(w http.ResponseWriter, r *http.Request) {
	if !s.needS3Switch(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
		Off    bool   `json:"off"`
		After  int    `json:"after_s"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	if in.After < 0 {
		http.Error(w, "the wait is a number of seconds", http.StatusBadRequest)
		return
	}
	out, err := s.s3().Standby(r.Context(), in.Bucket, !in.Off, time.Duration(in.After)*time.Second)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, out)
}

func (s *Server) apiS3Take(w http.ResponseWriter, r *http.Request) {
	if !s.needS3Switch(w, r) {
		return
	}
	var in struct {
		Bucket string `json:"bucket"`
	}
	if !s3Input(w, r, &in) {
		return
	}
	out, err := s.s3().Take(r.Context(), in.Bucket)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, out)
}

// told has the device's root say whom its buckets are lent to, after
// the book changed, and answers what could not be done yet: nothing on
// a device none of whose buckets a device stands by for.
func (s *Server) told(ctx context.Context) string {
	x := s.s3()
	if x == nil {
		return ""
	}
	if err := x.Told(ctx); err != nil {
		return err.Error()
	}
	return ""
}

// S3Standby makes this device stand by for a bucket another device of
// the member keeps, or no longer. An agent from before has no such
// request.
func (c *Client) S3Standby(ctx context.Context, bucket string, off bool, after time.Duration) (*s3.Standing, error) {
	var out s3.Standing
	err := c.doJSON(ctx, http.MethodPost, "/api/s3/standby", map[string]any{"bucket": bucket, "off": off, "after_s": int(after / time.Second)}, &out)
	if err != nil && unknown(err) {
		return nil, errors.New("the running agent is older than this command, and stands by for no bucket. Restarting the service brings the agent this command is")
	}
	return &out, err
}

// S3Take takes a bucket another device of the member keeps.
func (c *Client) S3Take(ctx context.Context, bucket string) (*s3.Taken, error) {
	var out s3.Taken
	err := c.doJSON(ctx, http.MethodPost, "/api/s3/take", map[string]any{"bucket": bucket}, &out)
	if err != nil && unknown(err) {
		return nil, errors.New("the running agent is older than this command, and takes no bucket. Restarting the service brings the agent this command is")
	}
	return &out, err
}

// S3Share shares a bucket this device keeps with the member's other
// devices: all of them, or the ones named by their keys.
func (c *Client) S3Share(ctx context.Context, bucket string, devices []string) (*S3Shared, error) {
	var out S3Shared
	return &out, c.doJSON(ctx, http.MethodPost, "/api/s3/share", map[string]any{"bucket": bucket, "devices": devices}, &out)
}

// S3Unshare takes a bucket back: from all, or from the devices named.
func (c *Client) S3Unshare(ctx context.Context, bucket string, devices []string) (*S3Shared, error) {
	var out S3Shared
	return &out, c.doJSON(ctx, http.MethodPost, "/api/s3/unshare", map[string]any{"bucket": bucket, "devices": devices}, &out)
}

// S3Attach makes this device's interface answer a bucket another device
// of the member keeps: the one named by its key, or the one found.
func (c *Client) S3Attach(ctx context.Context, bucket, from string) (*s3.Attachment, error) {
	var out s3.Attachment
	return &out, c.doJSON(ctx, http.MethodPost, "/api/s3/attach", map[string]string{"bucket": bucket, "from": from}, &out)
}

// S3Detach makes this device's interface no longer answer it.
func (c *Client) S3Detach(ctx context.Context, bucket string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/detach", map[string]string{"bucket": bucket}, nil)
}

// S3Ready asks the agent whether a program beside it may start.
func (c *Client) S3Ready(ctx context.Context) (*s3.Ready, error) {
	var out s3.Ready
	return &out, c.do(ctx, http.MethodGet, "/api/s3/ready", &out)
}

// S3Status asks the agent how its S3 interface is.
func (c *Client) S3Status(ctx context.Context) (*s3.Status, error) {
	var st s3.Status
	return &st, c.do(ctx, http.MethodGet, "/api/s3/status", &st)
}

// S3On turns the interface on, at addr or where it was last.
func (c *Client) S3On(ctx context.Context, addr string) (*S3On, error) {
	var out S3On
	return &out, c.doJSON(ctx, http.MethodPost, "/api/s3/on", map[string]string{"addr": addr}, &out)
}

// S3Off turns the interface off.
func (c *Client) S3Off(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/off", struct{}{}, nil)
}

// S3Key is the interface's key pair; renew replaces it.
func (c *Client) S3Key(ctx context.Context, renew bool) (*S3On, error) {
	var out S3On
	return &out, c.doJSON(ctx, http.MethodPost, "/api/s3/key", map[string]bool{"new": renew}, &out)
}

// S3History lists a bucket's earlier states, and sets its history days
// when days is not zero.
func (c *Client) S3History(ctx context.Context, bucket string, days int) (*s3.History, error) {
	var h s3.History
	if days == 0 {
		return &h, c.do(ctx, http.MethodGet, "/api/s3/history?bucket="+url.QueryEscape(bucket), &h)
	}
	return &h, c.doJSON(ctx, http.MethodPost, "/api/s3/history", map[string]any{"bucket": bucket, "days": days}, &h)
}

// S3Copy makes the bucket name from a bucket: as it is, as it was at a
// state, or from another device of the member.
// S3Make makes an empty bucket. made is false when a bucket of that
// name was there already.
func (c *Client) S3Make(ctx context.Context, bucket string) (made bool, err error) {
	var out struct {
		Made bool `json:"made"`
	}
	err = c.doJSON(ctx, http.MethodPost, "/api/s3/make", map[string]string{"bucket": bucket}, &out)
	return out.Made, err
}

func (c *Client) S3Copy(ctx context.Context, bucket, name, at, device string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/copy", map[string]string{"bucket": bucket, "name": name, "at": at, "device": device}, nil)
}

// S3SetBack makes a bucket what it was at a state.
func (c *Client) S3SetBack(ctx context.Context, bucket, at string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/set-back", map[string]string{"bucket": bucket, "at": at}, nil)
}
