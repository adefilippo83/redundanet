package s3

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Signature Version 4, as S3 clients sign a request with a header. A
// request signed in its query (a presigned link) is not taken.

const (
	algorithm   = "AWS4-HMAC-SHA256"
	amzTime     = "20060102T150405Z"
	maxSkew     = 15 * time.Minute
	emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// signed is what a verified request leaves behind for its body: the key
// and the signature the chunks of a streamed body chain from.
type signed struct {
	key     []byte
	scope   string
	amzDate string
	seed    string
	payload string // x-amz-content-sha256 as the client sent it
}

func hmacSHA256(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func hexSHA256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// awsEscape is the URI encoding the signature is made over: everything
// but the unreserved characters, and the slash where a path keeps it.
func awsEscape(s string, keepSlash bool) string {
	const up = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~', c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(up[c>>4])
			b.WriteByte(up[c&15])
		}
	}
	return b.String()
}

func canonicalQuery(raw string) (string, bool) {
	if raw == "" {
		return "", true
	}
	var pairs []string
	for _, p := range strings.Split(raw, "&") {
		if p == "" {
			continue
		}
		k, v, _ := strings.Cut(p, "=")
		dk, err1 := url.QueryUnescape(k)
		dv, err2 := url.QueryUnescape(v)
		if err1 != nil || err2 != nil {
			return "", false
		}
		pairs = append(pairs, awsEscape(dk, false)+"="+awsEscape(dv, false))
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&"), true
}

func headerValue(r *http.Request, name string) string {
	var vals []string
	switch name {
	case "host":
		vals = []string{r.Host}
	default:
		vals = r.Header.Values(name)
		if len(vals) == 0 && name == "content-length" && r.ContentLength >= 0 {
			vals = []string{strconv.FormatInt(r.ContentLength, 10)}
		}
		if len(vals) == 0 && name == "transfer-encoding" {
			vals = []string{strings.Join(r.TransferEncoding, ",")}
		}
	}
	for i, v := range vals {
		vals[i] = strings.Join(strings.Fields(v), " ")
	}
	return strings.Join(vals, ",")
}

// signature is the signature a request with these signed headers has
// under a secret, and what its body chains from.
func signature(r *http.Request, secret, date, region, service, amzDate string, headers []string) (*signed, bool) {
	query, ok := canonicalQuery(r.URL.RawQuery)
	if !ok {
		return nil, false
	}
	var canon strings.Builder
	canon.WriteString(r.Method + "\n" + awsEscape(r.URL.Path, true) + "\n" + query + "\n")
	for _, h := range headers {
		canon.WriteString(h + ":" + headerValue(r, h) + "\n")
	}
	payload := r.Header.Get("X-Amz-Content-Sha256")
	if payload == "" {
		payload = emptySHA256
	}
	canon.WriteString("\n" + strings.Join(headers, ";") + "\n" + payload)
	scope := date + "/" + region + "/" + service + "/aws4_request"
	toSign := algorithm + "\n" + amzDate + "\n" + scope + "\n" + hexSHA256([]byte(canon.String()))
	key := hmacSHA256(hmacSHA256(hmacSHA256(hmacSHA256([]byte("AWS4"+secret), date), region), service), "aws4_request")
	return &signed{key: key, scope: scope, amzDate: amzDate, seed: hex.EncodeToString(hmacSHA256(key, toSign)), payload: payload}, true
}

// authenticate checks a request's signature against the gateway's key.
func authenticate(r *http.Request, access, secret string, now time.Time) (*signed, *apiError) {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return nil, errAccessDenied("the request is not signed")
	}
	rest, ok := strings.CutPrefix(auth, algorithm+" ")
	if !ok {
		return nil, errAccessDenied("only AWS4-HMAC-SHA256 signatures are taken")
	}
	var cred, hdrs, sig string
	for _, part := range strings.Split(rest, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch k {
		case "Credential":
			cred = v
		case "SignedHeaders":
			hdrs = v
		case "Signature":
			sig = v
		}
	}
	c := strings.Split(cred, "/")
	if len(c) != 5 || c[4] != "aws4_request" || c[3] != "s3" || hdrs == "" || sig == "" {
		return nil, errAccessDenied("the Authorization header is not one of Signature Version 4 for s3")
	}
	if subtle.ConstantTimeCompare([]byte(c[0]), []byte(access)) != 1 {
		return nil, &apiError{http.StatusForbidden, "InvalidAccessKeyId", "the access key is not this gateway's"}
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if amzDate == "" {
		if t, err := http.ParseTime(r.Header.Get("Date")); err == nil {
			amzDate = t.UTC().Format(amzTime)
		}
	}
	at, err := time.Parse(amzTime, amzDate)
	if err != nil || !strings.HasPrefix(amzDate, c[1]) {
		return nil, errAccessDenied("the request carries no usable date")
	}
	if d := now.Sub(at); d > maxSkew || d < -maxSkew {
		return nil, &apiError{http.StatusForbidden, "RequestTimeTooSkewed", "the request's time is too far from this machine's"}
	}
	headers := strings.Split(hdrs, ";")
	hasHost := false
	for _, h := range headers {
		hasHost = hasHost || h == "host"
	}
	if !hasHost {
		return nil, errAccessDenied("the signature does not cover the host")
	}
	sg, ok := signature(r, secret, c[1], c[2], c[3], amzDate, headers)
	if !ok || subtle.ConstantTimeCompare([]byte(sg.seed), []byte(sig)) != 1 {
		return nil, &apiError{http.StatusForbidden, "SignatureDoesNotMatch", "the signature does not match the request"}
	}
	return sg, nil
}
