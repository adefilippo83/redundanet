package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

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
	Copy(ctx context.Context, bucket, name, at string, device identity.Key) error
	SetBack(ctx context.Context, bucket, at string) error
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
	if s.s3() == nil {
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
func (c *Client) S3Copy(ctx context.Context, bucket, name, at, device string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/copy", map[string]string{"bucket": bucket, "name": name, "at": at, "device": device}, nil)
}

// S3SetBack makes a bucket what it was at a state.
func (c *Client) S3SetBack(ctx context.Context, bucket, at string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/s3/set-back", map[string]string{"bucket": bucket, "at": at}, nil)
}
