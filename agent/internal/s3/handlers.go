package s3

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

const (
	xmlns   = "http://s3.amazonaws.com/doc/2006-03-01/"
	isoTime = "2006-01-02T15:04:05.000Z"
)

// answer notes what a request came to, for the log.
type answer struct {
	http.ResponseWriter
	op     string
	status int
	out    int64
	in     int64
	net    time.Duration // waiting for the network: storing, reading, confirming
}

func (a *answer) WriteHeader(code int) {
	if a.status == 0 {
		a.status = code
	}
	a.ResponseWriter.WriteHeader(code)
}

func (a *answer) Write(p []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	n, err := a.ResponseWriter.Write(p)
	a.out += int64(n)
	return n, err
}

var requests atomic.Uint64

// ServeHTTP is the S3 API, path style: /bucket/key.
func (g *Gateway) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	start := time.Now()
	w := &answer{ResponseWriter: rw, op: "?"}
	w.Header().Set("Server", "RedundaNet")
	w.Header().Set("X-Amz-Request-Id", strconv.FormatUint(requests.Add(1), 16))
	// What is logged of a request names no bucket and no key: the log's
	// last lines go into the diagnostics bundle.
	defer func() {
		g.log.Debug("request", "op", w.op, "status", w.status, "in", w.in, "out", w.out, "ms", time.Since(start).Milliseconds(), "net_ms", w.net.Milliseconds())
	}()
	keys := g.keys.Load()
	sg, e := authenticate(r, keys.Access, keys.Secret, g.cfg.Now())
	if e != nil {
		w.op = "refused"
		g.refused(e)
		writeError(w, r, e)
		return
	}
	if g.cfg.InFlight != nil {
		g.cfg.InFlight.Add(1)
		defer g.cfg.InFlight.Add(-1)
	}
	// A seat that has ended (RFC 0007) is refused by every storage
	// server and by the device that keeps its buckets: the program is
	// told to ask again, which is what holds once the issuer signed
	// another, and is told nothing that came half way.
	if g.cfg.SeatEnded != nil && g.cfg.SeatEnded() {
		w.op = "seat-ended"
		writeError(w, r, errSeatEnded)
		return
	}
	if err := g.ready(r.Context()); err != nil {
		w.op = "not-ready"
		writeError(w, r, asAPI(err))
		return
	}
	name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	q := r.URL.Query()
	if e := g.route(w, r, sg, name, key, q); e != nil {
		writeError(w, r, e)
	}
}

func (g *Gateway) route(w *answer, r *http.Request, sg *signed, name, key string, q url.Values) *apiError {
	if name == "" {
		switch {
		case r.Method != http.MethodGet:
			return &apiError{http.StatusMethodNotAllowed, "MethodNotAllowed", "only a listing of the buckets is asked here"}
		}
		w.op = "ListBuckets"
		return g.listBuckets(w)
	}
	if key == "" {
		switch r.Method {
		case http.MethodPut:
			if len(q) > 0 {
				return errNotImplemented("a bucket setting")
			}
			w.op = "CreateBucket"
			return g.createBucket(w, r, name)
		case http.MethodPost:
			if !q.Has("delete") {
				return errNotImplemented("this bucket operation")
			}
		}
	}
	b := g.bucketFor(name)
	if b == nil {
		if g.awaited(name) {
			w.op = "awaited"
			return errAwaited
		}
		w.op = "no-bucket"
		return errNoSuchBucket
	}
	if b.keeper == nil {
		// A bucket of this device that has a number is answered while
		// the device keeps it and has read the roots lately (switch.go).
		if e := g.may(r.Context(), name); e != nil {
			w.op = "not-kept"
			return e
		}
	}
	if key == "" {
		switch r.Method {
		case http.MethodHead:
			w.op = "HeadBucket"
			w.WriteHeader(http.StatusOK)
			return nil
		case http.MethodDelete:
			if len(q) > 0 {
				return errNotImplemented("a bucket setting")
			}
			w.op = "DeleteBucket"
			if b.keeper != nil {
				return errKeepers
			}
			// Who the bucket was shared with and lent to is forgotten
			// where the removal is made (Config.Removing), and not
			// here: the bucket is gone also when its root missed a
			// majority and this request is answered 503.
			if e := g.timed(w, func() *apiError { return g.commit(r.Context(), record{Op: opRemove, Bucket: name}) }); e != nil {
				return e
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		case http.MethodPost:
			w.op = "DeleteObjects"
			return g.deleteObjects(w, r, sg, b)
		case http.MethodGet:
			switch {
			case q.Has("location"):
				w.op = "GetBucketLocation"
				writeXML(w, http.StatusOK, struct {
					XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ LocationConstraint"`
				}{})
				return nil
			case q.Has("versioning"):
				w.op = "GetBucketVersioning"
				writeXML(w, http.StatusOK, struct {
					XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ VersioningConfiguration"`
				}{})
				return nil
			case q.Has("object-lock"):
				w.op = "GetObjectLockConfiguration"
				return &apiError{http.StatusNotFound, "ObjectLockConfigurationNotFoundError", "the bucket has no object lock"}
			case q.Has("uploads"):
				w.op = "ListMultipartUploads"
				return g.listUploads(r.Context(), w, b)
			}
			for k := range q {
				switch k {
				case "list-type", "prefix", "delimiter", "max-keys", "marker", "continuation-token", "start-after", "encoding-type", "fetch-owner":
				default:
					return errNotImplemented("the bucket setting " + k)
				}
			}
			w.op = "ListObjects"
			return g.listObjects(w, r, b, q)
		}
		return &apiError{http.StatusMethodNotAllowed, "MethodNotAllowed", "not a bucket operation"}
	}
	for _, sub := range []string{"acl", "tagging", "retention", "legal-hold", "torrent", "restore", "attributes", "versionId", "select"} {
		if q.Has(sub) {
			return errNotImplemented("the object setting " + sub)
		}
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if q.Has("uploadId") {
			w.op = "ListParts"
			return g.listParts(r.Context(), w, b, key, q.Get("uploadId"))
		}
		w.op = "GetObject"
		if r.Method == http.MethodHead {
			w.op = "HeadObject"
		}
		return g.getObject(w, r, b, key)
	case http.MethodPut:
		switch {
		case q.Has("uploadId"):
			if r.Header.Get("X-Amz-Copy-Source") != "" {
				return errNotImplemented("a part copied from another object")
			}
			w.op = "UploadPart"
			return g.uploadPart(w, r, sg, b, key, q)
		case r.Header.Get("X-Amz-Copy-Source") != "":
			w.op = "CopyObject"
			return g.copyObject(w, r, b, key)
		}
		w.op = "PutObject"
		return g.putObject(w, r, sg, b, key)
	case http.MethodDelete:
		if id := q.Get("uploadId"); id != "" {
			w.op = "AbortMultipartUpload"
			if u, e := g.uploadIn(r.Context(), b, id, key, partsNone); e != nil {
				return e
			} else if u == nil {
				return errNoSuchUpload
			}
			if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, record{Op: opAbort, Upload: id}) }); e != nil {
				return e
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		w.op = "DeleteObject"
		if _, _, e := splitKey(key); e != nil {
			w.WriteHeader(http.StatusNoContent) // a key that cannot be here is not here
			return nil
		}
		if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, record{Op: opDelete, Bucket: b.name, Key: key}) }); e != nil {
			return e
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	case http.MethodPost:
		switch {
		case q.Has("uploads"):
			w.op = "CreateMultipartUpload"
			return g.createUpload(w, r, b, key)
		case q.Has("uploadId"):
			w.op = "CompleteMultipartUpload"
			return g.completeUpload(w, r, sg, b, key, q.Get("uploadId"))
		}
	}
	return &apiError{http.StatusMethodNotAllowed, "MethodNotAllowed", "not an object operation"}
}

// refused notes a request that was not let in: why, and nothing of the
// request itself, at most once a minute.
func (g *Gateway) refused(e *apiError) {
	g.mu.Lock()
	now := g.cfg.Now()
	quiet := now.Sub(g.lastRefused) < time.Minute
	if !quiet {
		g.lastRefused = now
	}
	g.mu.Unlock()
	if !quiet {
		g.log.Warn("a request was refused; further ones are not noted for a minute", "code", e.Code)
	}
}

// timed counts what fn waits for as time on the network.
func (g *Gateway) timed(w *answer, fn func() *apiError) *apiError {
	t := time.Now()
	e := fn()
	w.net += time.Since(t)
	return e
}

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// IsBucketName says whether name can be a bucket's.
func IsBucketName(name string) bool { return bucketName.MatchString(name) }

func (g *Gateway) createBucket(w *answer, r *http.Request, name string) *apiError {
	if !bucketName.MatchString(name) {
		return &apiError{http.StatusBadRequest, "InvalidBucketName", "a bucket's name is 3 to 63 lower-case letters, digits, dots and hyphens"}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	if g.attached(name) {
		// A tool that makes its bucket before it uses it is told the
		// bucket is there, as for a bucket of this device.
		return &apiError{http.StatusConflict, "BucketAlreadyOwnedByYou", "the bucket exists"}
	}
	if e := g.timed(w, func() *apiError { return g.MakeBucket(r.Context(), name) }); e != nil {
		return e
	}
	w.Header().Set("Location", "/"+name)
	w.WriteHeader(http.StatusOK)
	return nil
}

func (g *Gateway) listBuckets(w *answer) *apiError {
	type bx struct {
		Name         string
		CreationDate string
	}
	var out struct {
		XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListAllMyBucketsResult"`
		Owner   struct{ ID, DisplayName string }
		Buckets struct{ Bucket []bx }
	}
	out.Owner.ID, out.Owner.DisplayName = g.cfg.Member.String(), "redundanet"
	g.mu.Lock()
	for _, b := range g.buckets {
		out.Buckets.Bucket = append(out.Buckets.Bucket, bx{b.name, b.created.UTC().Format(isoTime)})
	}
	g.mu.Unlock()
	if g.cfg.AttachedList != nil {
		// The buckets other devices of the member keep and this one is
		// attached to, with the day it attached: a tool sees them as
		// its buckets.
		for _, a := range g.cfg.AttachedList() {
			out.Buckets.Bucket = append(out.Buckets.Bucket, bx{a.Name, a.Since.UTC().Format(isoTime)})
		}
	}
	sort.Slice(out.Buckets.Bucket, func(i, j int) bool { return out.Buckets.Bucket[i].Name < out.Buckets.Bucket[j].Name })
	writeXML(w, http.StatusOK, out)
	return nil
}

func unquote(etag string) string { return strings.Trim(strings.TrimSpace(etag), `"`) }

// listKey is a key as a listing gives it: as it is, or in the encoding a
// client asked for, which S3 makes with a plus for a space.
func listKey(key string, encode bool) string {
	if !encode {
		return key
	}
	return strings.ReplaceAll(url.QueryEscape(key), "%2F", "/")
}

func (g *Gateway) listObjects(w *answer, r *http.Request, b *bucket, q url.Values) *apiError {
	v2 := q.Get("list-type") == "2"
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	if delim != "" && delim != "/" {
		return errNotImplemented("a delimiter other than the slash")
	}
	max := 1000
	if s := q.Get("max-keys"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return errInvalid("max-keys is not a number")
		}
		max = min(n, 1000)
	}
	after := q.Get("marker")
	if v2 {
		after = q.Get("start-after")
		if t := q.Get("continuation-token"); t != "" {
			raw, err := base64.RawURLEncoding.DecodeString(t)
			if err != nil {
				return errInvalid("the continuation token is not one of this gateway's")
			}
			after = string(raw)
		}
	}
	var items []listed
	more := false
	if max > 0 {
		var ae *apiError
		t := time.Now()
		items, more, ae = g.listIn(r.Context(), b, prefix, after, delim == "/", max)
		w.net += time.Since(t)
		if ae != nil {
			return ae
		}
	}
	enc := q.Get("encoding-type") == "url"
	type content struct {
		Key          string
		LastModified string
		ETag         string
		Size         int64
		StorageClass string
	}
	type common struct{ Prefix string }
	var out struct {
		XMLName               xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
		Name                  string
		Prefix                string
		Marker                *string `xml:",omitempty"`
		NextMarker            string  `xml:",omitempty"`
		StartAfter            string  `xml:",omitempty"`
		ContinuationToken     string  `xml:",omitempty"`
		NextContinuationToken string  `xml:",omitempty"`
		KeyCount              *int    `xml:",omitempty"`
		MaxKeys               int
		Delimiter             string `xml:",omitempty"`
		EncodingType          string `xml:",omitempty"`
		IsTruncated           bool
		Contents              []content
		CommonPrefixes        []common
	}
	out.Name, out.Prefix, out.MaxKeys, out.Delimiter, out.IsTruncated = b.name, listKey(prefix, enc), max, delim, more
	if enc {
		out.EncodingType = "url"
	}
	for _, it := range items {
		if it.Entry == nil {
			out.CommonPrefixes = append(out.CommonPrefixes, common{listKey(it.Key, enc)})
			continue
		}
		c := content{Key: listKey(it.Key, enc), Size: it.Entry.Size, StorageClass: "STANDARD"}
		if it.Marker {
			c.Size, c.ETag = 0, `"d41d8cd98f00b204e9800998ecf8427e"`
			c.LastModified = g.cfg.Now().UTC().Format(isoTime)
		} else {
			m := metaOf(it.Entry)
			c.ETag, c.LastModified = `"`+m.ETag+`"`, time.Unix(0, m.Modified).UTC().Format(isoTime)
		}
		out.Contents = append(out.Contents, c)
	}
	last := ""
	if more && len(items) > 0 {
		last = items[len(items)-1].Key
	}
	if v2 {
		n := len(items)
		out.KeyCount = &n
		out.StartAfter = listKey(q.Get("start-after"), enc)
		out.ContinuationToken = q.Get("continuation-token")
		if last != "" {
			out.NextContinuationToken = base64.RawURLEncoding.EncodeToString([]byte(last))
		}
	} else {
		m := listKey(q.Get("marker"), enc)
		out.Marker = &m
		out.NextMarker = listKey(last, enc)
	}
	writeXML(w, http.StatusOK, out)
	return nil
}

// metaFrom is what a request says of the object it brings.
// maxUserMeta is the most an object's own metadata may be, names and
// values together, as on S3; maxHeaderMeta bounds the headers kept beside
// it. An entry carries both, into the listing of the object's folder.
const (
	maxUserMeta   = 2 << 10
	maxHeaderMeta = 8 << 10
)

// metaFits refuses a request whose metadata is longer than an entry
// takes, before its body is read.
func metaFits(r *http.Request) *apiError {
	user, kept := 0, len(r.Header.Get("Content-Type"))
	for _, h := range []string{"Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Language", "Expires"} {
		kept += len(r.Header.Get(h))
	}
	for name, vals := range r.Header {
		if k, ok := strings.CutPrefix(strings.ToLower(name), "x-amz-meta-"); ok {
			user += len(k)
			for _, v := range vals {
				user += len(v)
			}
		}
	}
	if user > maxUserMeta || kept > maxHeaderMeta {
		return &apiError{http.StatusBadRequest, "MetadataTooLarge", "the object's metadata is larger than 2 KB"}
	}
	return nil
}

func metaFrom(r *http.Request) meta {
	m := meta{Type: r.Header.Get("Content-Type")}
	for _, h := range []string{"Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Language", "Expires"} {
		v := r.Header.Get(h)
		if h == "Content-Encoding" {
			// aws-chunked is how the body travelled, not what it is.
			var keep []string
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" && !strings.EqualFold(p, "aws-chunked") {
					keep = append(keep, p)
				}
			}
			v = strings.Join(keep, ",")
		}
		if v != "" {
			if m.Headers == nil {
				m.Headers = map[string]string{}
			}
			m.Headers[h] = v
		}
	}
	for name, vals := range r.Header {
		if k, ok := strings.CutPrefix(strings.ToLower(name), "x-amz-meta-"); ok && len(vals) > 0 {
			if m.User == nil {
				m.User = map[string]string{}
			}
			m.User[k] = strings.Join(vals, ",")
		}
	}
	return m
}

// mtimeOf is the file time a restore gives the object: the one rclone
// names in its metadata, or when it was stored.
func mtimeOf(m *meta, stored time.Time) int64 {
	if s := m.User["mtime"]; s != "" {
		if f, err := strconv.ParseFloat(s, 64); err == nil && f > 0 && f < 1e11 {
			return int64(f * 1e9)
		}
	}
	return stored.UnixNano()
}

func (g *Gateway) budget(r *http.Request) *apiError {
	if g.cfg.Budget == nil {
		return nil
	}
	if err := g.cfg.Budget(r.Context()); err != nil {
		return asAPI(fmt.Errorf("%w: %v", errQuota, err))
	}
	return nil
}

func conditional(r *http.Request) bool {
	return r.Header.Get("If-Match") != "" || r.Header.Get("If-None-Match") != "" || r.Header.Get("X-Amz-Copy-Source-If-Match") != "" || r.Header.Get("X-Amz-Copy-Source-If-None-Match") != ""
}

func (g *Gateway) putObject(w *answer, r *http.Request, sg *signed, b *bucket, key string) *apiError {
	_, folder, e := splitKey(key)
	if e != nil {
		return e
	}
	if conditional(r) {
		return errNotImplemented("a conditional write")
	}
	if e := metaFits(r); e != nil {
		return e
	}
	u, e := newUpload(r, sg)
	if e != nil {
		return e
	}
	if folder && u.size != 0 {
		return errInvalid("a key that ends in a slash names a folder and has no bytes")
	}
	if e := g.budget(r); e != nil {
		return e
	}
	t := time.Now()
	caps, small, err := g.store(r.Context(), u.r, u.size, true)
	w.net += time.Since(t)
	w.in = u.size
	if err != nil {
		return asAPI(err)
	}
	if e := u.finish(); e != nil {
		return e
	}
	now := g.cfg.Now()
	m := metaFrom(r)
	m.ETag, m.Modified = hex.EncodeToString(u.md5.Sum(nil)), now.UnixNano()
	rec := record{Op: opPut, Bucket: b.name, Key: key, Entry: entryOf(caps, small, u.size, &m, mtimeOf(&m, now))}
	if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, rec) }); e != nil {
		return e
	}
	w.Header().Set("ETag", `"`+m.ETag+`"`)
	if u.sum != nil {
		w.Header().Set("X-Amz-Checksum-"+u.sumAlgo, u.SumValue)
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

// object is the entry of a key, nil when there is none. A key that ends
// in a slash is an empty folder, which has no bytes.
func (g *Gateway) object(ctx context.Context, b *bucket, key string) (*snapshot.Entry, *apiError) {
	elems, folder, e := splitKey(key)
	if e != nil {
		return nil, nil
	}
	n, err := g.find(ctx, b, elems)
	if err != nil {
		return nil, asAPI(err)
	}
	if n == nil || n.isDir() != folder {
		return nil, nil
	}
	if folder {
		empty := false
		if err := g.with(ctx, n, func(kids map[string]*node) { empty = len(kids) == 0 }); err != nil {
			return nil, asAPI(err)
		}
		if !empty {
			return nil, nil
		}
		return &snapshot.Entry{Kind: snapshot.KindFile, Mtime: g.cfg.Now().UnixNano(), Object: &meta{ETag: "d41d8cd98f00b204e9800998ecf8427e", Modified: g.cfg.Now().UnixNano()}}, nil
	}
	e2 := n.e // an object's node is never changed, only replaced
	return &e2, nil
}

// lazy sends the status with the first byte, so that an object the
// network cannot give right now is still answered with an error.
type lazy struct {
	w      *answer
	status int
	wrote  bool
}

func (l *lazy) Write(p []byte) (int, error) {
	if !l.wrote {
		l.wrote = true
		l.w.WriteHeader(l.status)
	}
	return l.w.Write(p)
}

func (g *Gateway) getObject(w *answer, r *http.Request, b *bucket, key string) *apiError {
	t := time.Now()
	e, ae := g.objectIn(r.Context(), b, key)
	w.net += time.Since(t)
	if ae != nil {
		return ae
	}
	if e == nil {
		return errNoSuchKey
	}
	m := metaOf(e)
	etag := `"` + m.ETag + `"`
	if v := r.Header.Get("If-Match"); v != "" && v != "*" && unquote(v) != m.ETag {
		return &apiError{http.StatusPreconditionFailed, "PreconditionFailed", "the object's ETag is another"}
	}
	h := w.Header()
	h.Set("ETag", etag)
	h.Set("Last-Modified", time.Unix(0, m.Modified).UTC().Format(http.TimeFormat))
	if v := r.Header.Get("If-None-Match"); v != "" && (v == "*" || unquote(v) == m.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	off, length, status := int64(0), e.Size, http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" {
		o, l, ok, valid := parseRange(rg, e.Size)
		if !valid {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
			return &apiError{http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "the range is outside the object"}
		}
		if ok {
			off, length, status = o, l, http.StatusPartialContent
			h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", off, off+length-1, e.Size))
		}
	}
	ct := m.Type
	if ct == "" {
		ct = "binary/octet-stream"
	}
	h.Set("Content-Type", ct)
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	for k, v := range m.Headers {
		h.Set(k, v)
	}
	for k, v := range m.User {
		h.Set("X-Amz-Meta-"+k, v)
	}
	if r.Method == http.MethodHead || length == 0 {
		w.WriteHeader(status)
		return nil
	}
	lw := &lazy{w: w, status: status}
	t = time.Now()
	err := g.read(r.Context(), lw, e, off, length)
	w.net += time.Since(t)
	switch {
	case err == nil:
		return nil
	case !lw.wrote:
		for _, k := range []string{"ETag", "Last-Modified", "Content-Range", "Content-Type", "Accept-Ranges", "Content-Length"} {
			h.Del(k)
		}
		return asAPI(err)
	}
	// Part of the object went out: the connection is cut, so the client
	// sees a body shorter than its length and not a whole one.
	g.log.Warn("an object stopped part way", "err", err)
	panic(http.ErrAbortHandler)
}

// parseRange reads a Range header of one range. ok is false for a header
// to be ignored (several ranges, another unit), valid is false for a
// range no byte of the object is in.
func parseRange(h string, size int64) (off, length int64, ok, valid bool) {
	spec, found := strings.CutPrefix(h, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false, true
	}
	a, b, found := strings.Cut(strings.TrimSpace(spec), "-")
	if !found {
		return 0, 0, false, true
	}
	if a == "" {
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, false, n != 0 || err != nil
		}
		n = min(n, size)
		return size - n, n, true, size > 0
	}
	first, err := strconv.ParseInt(a, 10, 64)
	if err != nil || first < 0 {
		return 0, 0, false, true
	}
	if first >= size {
		return 0, 0, false, false
	}
	last := size - 1
	if b != "" {
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n < first {
			return 0, 0, false, true
		}
		last = min(n, last)
	}
	return first, last - first + 1, true, true
}

func (g *Gateway) copyObject(w *answer, r *http.Request, b *bucket, key string) *apiError {
	if _, folder, e := splitKey(key); e != nil {
		return e
	} else if folder {
		return errInvalid("a folder is not copied")
	}
	if conditional(r) {
		return errNotImplemented("a conditional copy")
	}
	if e := metaFits(r); e != nil {
		return e
	}
	src, err := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
	if err != nil {
		return errInvalid("the copy source does not decode")
	}
	src, _, _ = strings.Cut(src, "?")
	sb, sk, _ := strings.Cut(strings.TrimPrefix(src, "/"), "/")
	from := g.bucketFor(sb)
	if from == nil {
		return errNoSuchBucket
	}
	t := time.Now()
	e, ae := g.objectIn(r.Context(), from, sk)
	w.net += time.Since(t)
	if ae != nil {
		return ae
	}
	if e == nil || strings.HasSuffix(sk, "/") {
		return errNoSuchKey
	}
	now := g.cfg.Now()
	m := metaOf(e)
	if strings.EqualFold(r.Header.Get("X-Amz-Metadata-Directive"), "REPLACE") {
		etag := m.ETag
		m = metaFrom(r)
		m.ETag = etag
	}
	m.Modified = now.UnixNano()
	ne := *e
	ne.Object, ne.Target, ne.Mtime = &m, "", mtimeOf(&m, now)
	if e := g.timed(w, func() *apiError {
		return g.commitIn(r.Context(), b, record{Op: opPut, Bucket: b.name, Key: key, Entry: &ne})
	}); e != nil {
		return e
	}
	writeXML(w, http.StatusOK, struct {
		XMLName      xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ CopyObjectResult"`
		LastModified string
		ETag         string
	}{LastModified: now.UTC().Format(isoTime), ETag: `"` + m.ETag + `"`})
	return nil
}

// body reads a small request body, held against what the request said of
// it.
func body(r *http.Request, sg *signed, limit int64) ([]byte, *apiError) {
	u, e := newUpload(r, sg)
	if e != nil {
		return nil, e
	}
	if u.size > limit {
		return nil, &apiError{http.StatusBadRequest, "MaxMessageLengthExceeded", "the request is too long"}
	}
	b, err := io.ReadAll(u.r)
	if err != nil {
		return nil, asAPI(err)
	}
	if int64(len(b)) != u.size {
		return nil, &apiError{http.StatusBadRequest, "IncompleteBody", "the body is shorter than its length"}
	}
	if e := u.finish(); e != nil {
		return nil, e
	}
	return b, nil
}

func (g *Gateway) deleteObjects(w *answer, r *http.Request, sg *signed, b *bucket) *apiError {
	raw, e := body(r, sg, 4<<20)
	if e != nil {
		return e
	}
	var in struct {
		Quiet  bool
		Object []struct{ Key string }
	}
	if err := xml.Unmarshal(raw, &in); err != nil {
		return &apiError{http.StatusBadRequest, "MalformedXML", "the list of keys does not parse"}
	}
	if len(in.Object) > 1000 {
		return &apiError{http.StatusBadRequest, "MalformedXML", "more than 1000 keys"}
	}
	type deleted struct{ Key string }
	type failed struct{ Key, Code, Message string }
	var out struct {
		XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ DeleteResult"`
		Deleted []deleted
		Error   []failed
	}
	// All at once: the committer takes them into as few roots as it can.
	errs := make([]*apiError, len(in.Object))
	var wg sync.WaitGroup
	t := time.Now()
	if b.keeper != nil {
		// In a bucket another device keeps they are one question, and
		// its answer is the answer for each of them.
		var recs []record
		var at []int
		for i, o := range in.Object {
			if _, _, e := splitKey(o.Key); e == nil {
				recs, at = append(recs, record{Op: opDelete, Bucket: b.name, Key: o.Key}), append(at, i)
			}
		}
		if len(recs) > 0 {
			if e := g.commitIn(r.Context(), b, recs...); e != nil {
				if e.Status >= 500 {
					return e // nothing is known of any of them: the tool asks again
				}
				// One of them was refused, and the answer does not say
				// which: each is asked by itself. A deletion made twice
				// is made once.
				for _, i := range at {
					if errs[i] = g.commitIn(r.Context(), b, record{Op: opDelete, Bucket: b.name, Key: in.Object[i].Key}); errs[i] != nil && errs[i].Status >= 500 {
						return errs[i]
					}
				}
			}
		}
	} else {
		for i, o := range in.Object {
			if _, _, e := splitKey(o.Key); e != nil {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = g.commit(r.Context(), record{Op: opDelete, Bucket: b.name, Key: o.Key})
			}()
		}
		wg.Wait()
	}
	w.net += time.Since(t)
	for i, o := range in.Object {
		switch {
		case errs[i] != nil:
			out.Error = append(out.Error, failed{o.Key, errs[i].Code, errs[i].Message})
		case !in.Quiet:
			out.Deleted = append(out.Deleted, deleted{o.Key})
		}
	}
	writeXML(w, http.StatusOK, out)
	return nil
}

func (g *Gateway) createUpload(w *answer, r *http.Request, b *bucket, key string) *apiError {
	if _, folder, e := splitKey(key); e != nil {
		return e
	} else if folder {
		return errInvalid("a folder is not uploaded in parts")
	}
	if e := metaFits(r); e != nil {
		return e
	}
	if e := g.budget(r); e != nil {
		return e
	}
	m := metaFrom(r)
	id := g.newUploadID()
	rec := record{Op: opUpload, Bucket: b.name, Key: key, Upload: id, Entry: &snapshot.Entry{Kind: snapshot.KindFile, Object: &m}}
	if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, rec) }); e != nil {
		return e
	}
	writeXML(w, http.StatusOK, struct {
		XMLName  xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ InitiateMultipartUploadResult"`
		Bucket   string
		Key      string
		UploadId string
	}{Bucket: b.name, Key: key, UploadId: id})
	return nil
}

func (g *Gateway) uploadPart(w *answer, r *http.Request, sg *signed, b *bucket, key string, q url.Values) *apiError {
	u, ue := g.uploadIn(r.Context(), b, q.Get("uploadId"), key, partsNone)
	if ue != nil {
		return ue
	}
	if u == nil {
		return errNoSuchUpload
	}
	n, err := strconv.Atoi(q.Get("partNumber"))
	if err != nil || n < 1 || n > 10000 {
		return errInvalid("a part number is 1 to 10000")
	}
	up, e := newUpload(r, sg)
	if e != nil {
		return e
	}
	t := time.Now()
	caps, _, err := g.store(r.Context(), up.r, up.size, false)
	w.net += time.Since(t)
	w.in = up.size
	if err != nil {
		return asAPI(err)
	}
	if e := up.finish(); e != nil {
		return e
	}
	etag := hex.EncodeToString(up.md5.Sum(nil))
	// The part is named by the root before the client hears OK for it.
	rec := record{Op: opPart, Upload: u.ID, Part: n, Entry: partEntry(caps, up.size, etag, g.cfg.Now())}
	if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, rec) }); e != nil {
		return e
	}
	w.Header().Set("ETag", `"`+etag+`"`)
	if up.sum != nil {
		w.Header().Set("X-Amz-Checksum-"+up.sumAlgo, up.SumValue)
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

func (g *Gateway) completeUpload(w *answer, r *http.Request, sg *signed, b *bucket, key, id string) *apiError {
	u, ue := g.uploadIn(r.Context(), b, id, key, partsNamed)
	if ue != nil {
		return ue
	}
	if u == nil {
		return errNoSuchUpload
	}
	raw, e := body(r, sg, 4<<20)
	if e != nil {
		return e
	}
	var in struct{ Part []completedPart }
	if err := xml.Unmarshal(raw, &in); err != nil {
		return &apiError{http.StatusBadRequest, "MalformedXML", "the list of parts does not parse"}
	}
	caps, size, etag, e := g.assemble(u, in.Part)
	if e != nil {
		return e
	}
	now := g.cfg.Now()
	g.mu.Lock()
	m := u.Meta
	g.mu.Unlock()
	m.ETag, m.Modified = etag, now.UnixNano()
	rec := record{Op: opPut, Bucket: b.name, Key: key, Upload: id, Entry: entryOf(caps, nil, size, &m, mtimeOf(&m, now))}
	if e := g.timed(w, func() *apiError { return g.commitIn(r.Context(), b, rec) }); e != nil {
		return e
	}
	writeXML(w, http.StatusOK, struct {
		XMLName  xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ CompleteMultipartUploadResult"`
		Location string
		Bucket   string
		Key      string
		ETag     string
	}{Location: "/" + b.name + "/" + key, Bucket: b.name, Key: key, ETag: `"` + etag + `"`})
	return nil
}

func (g *Gateway) listParts(ctx context.Context, w *answer, b *bucket, key, id string) *apiError {
	u, ue := g.uploadIn(ctx, b, id, key, partsShown)
	if ue != nil {
		return ue
	}
	if u == nil {
		return errNoSuchUpload
	}
	type px struct {
		PartNumber   int
		LastModified string
		ETag         string
		Size         int64
	}
	var out struct {
		XMLName     xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListPartsResult"`
		Bucket      string
		Key         string
		UploadId    string
		MaxParts    int
		IsTruncated bool
		Part        []px
	}
	out.Bucket, out.Key, out.UploadId, out.MaxParts = b.name, key, id, 10000
	g.mu.Lock()
	for n, p := range u.Parts {
		out.Part = append(out.Part, px{n, p.At.UTC().Format(isoTime), `"` + p.ETag + `"`, p.Size})
	}
	g.mu.Unlock()
	sort.Slice(out.Part, func(i, j int) bool { return out.Part[i].PartNumber < out.Part[j].PartNumber })
	writeXML(w, http.StatusOK, out)
	return nil
}

func (g *Gateway) listUploads(ctx context.Context, w *answer, b *bucket) *apiError {
	type ux struct {
		Key       string
		UploadId  string
		Initiated string
	}
	var out struct {
		XMLName     xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListMultipartUploadsResult"`
		Bucket      string
		MaxUploads  int
		IsTruncated bool
		Upload      []ux
	}
	out.Bucket, out.MaxUploads = b.name, 1000
	if b.keeper != nil {
		t := time.Now()
		ups, e := b.keeper.Uploads(ctx, b.name)
		w.net += time.Since(t)
		if e != nil {
			return e
		}
		for _, u := range ups {
			out.Upload = append(out.Upload, ux{u.Key, u.ID, u.Created.UTC().Format(isoTime)})
		}
	} else {
		g.mu.Lock()
		for _, u := range g.uploads {
			if u.Bucket == b.name {
				out.Upload = append(out.Upload, ux{u.Key, u.ID, u.Created.UTC().Format(isoTime)})
			}
		}
		g.mu.Unlock()
	}
	sort.Slice(out.Upload, func(i, j int) bool { return out.Upload[i].Key < out.Upload[j].Key })
	writeXML(w, http.StatusOK, out)
	return nil
}

// errSeatEnded is what a program is told on a device whose seat has
// ended and whose issuer has not signed it another yet.
var errSeatEnded = &apiError{http.StatusServiceUnavailable, "SlowDown", "this device's seat has ended and its issuer has not signed it another yet; ask again"}
