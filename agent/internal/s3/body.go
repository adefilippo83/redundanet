package s3

import (
	"bufio"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// The bodies S3 clients send: as they are, or in chunks of their own
// ("aws-chunked"), each signed in a chain from the request's signature or
// not signed, with or without a checksum after the last one.

const (
	streamSigned        = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD"
	streamSignedTrailer = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER"
	streamPlainTrailer  = "STREAMING-UNSIGNED-PAYLOAD-TRAILER"
	unsignedPayload     = "UNSIGNED-PAYLOAD"
	maxWireChunk        = 64 << 20
)

var errBody = errors.New("s3: the body is not as its headers say")

type chunked struct {
	br      *bufio.Reader
	sg      *signed // nil: the chunks carry no signature
	trailer bool
	prev    string
	buf     []byte
	off     int
	done    bool
	trailed map[string]string
}

func (c *chunked) line() (string, error) {
	var b []byte
	for {
		part, err := c.br.ReadSlice('\n')
		b = append(b, part...)
		if err == nil {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) || len(b) > 8192 {
			return "", fmt.Errorf("%w: a chunk's header line", errBody)
		}
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func (c *chunked) check(kind, sig, hashed string) error {
	if c.sg == nil {
		return nil
	}
	toSign := kind + "\n" + c.sg.amzDate + "\n" + c.sg.scope + "\n" + c.prev + "\n"
	if kind == "AWS4-HMAC-SHA256-PAYLOAD" {
		toSign += emptySHA256 + "\n"
	}
	want := hex.EncodeToString(hmacSHA256(c.sg.key, toSign+hashed))
	if subtle.ConstantTimeCompare([]byte(want), []byte(sig)) != 1 {
		return fmt.Errorf("%w: a chunk's signature", errBody)
	}
	c.prev = want
	return nil
}

func (c *chunked) Read(p []byte) (int, error) {
	for c.off == len(c.buf) {
		if c.done {
			return 0, io.EOF
		}
		head, err := c.line()
		if err != nil {
			return 0, err
		}
		sizeHex, ext, _ := strings.Cut(head, ";")
		size, err := strconv.ParseUint(strings.TrimSpace(sizeHex), 16, 32)
		if err != nil || size > maxWireChunk {
			return 0, fmt.Errorf("%w: a chunk's size", errBody)
		}
		sig := strings.TrimPrefix(strings.TrimSpace(ext), "chunk-signature=")
		if cap(c.buf) < int(size) {
			c.buf = make([]byte, size)
		}
		c.buf, c.off = c.buf[:size], 0
		if _, err := io.ReadFull(c.br, c.buf); err != nil {
			return 0, fmt.Errorf("%w: a chunk ends early", errBody)
		}
		if err := c.check("AWS4-HMAC-SHA256-PAYLOAD", sig, hexSHA256(c.buf)); err != nil {
			return 0, err
		}
		if size > 0 {
			if l, err := c.line(); err != nil || l != "" {
				return 0, fmt.Errorf("%w: a chunk's end", errBody)
			}
			continue
		}
		// The last chunk: what follows is the trailer, when one was
		// announced, and an empty line.
		c.done, c.trailed = true, map[string]string{}
		var lines strings.Builder
		for {
			l, err := c.line()
			if err != nil {
				return 0, err
			}
			if l == "" {
				break
			}
			if !c.trailer {
				return 0, fmt.Errorf("%w: a trailer nobody announced", errBody)
			}
			k, v, _ := strings.Cut(l, ":")
			k = strings.ToLower(strings.TrimSpace(k))
			if k == "x-amz-trailer-signature" {
				if err := c.check("AWS4-HMAC-SHA256-TRAILER", strings.TrimSpace(v), hexSHA256([]byte(lines.String()))); err != nil {
					return 0, err
				}
				continue
			}
			c.trailed[k] = strings.TrimSpace(v)
			lines.WriteString(k + ":" + strings.TrimSpace(v) + "\n")
		}
	}
	n := copy(p, c.buf[c.off:])
	c.off += n
	return n, nil
}

var crc64NVME = crc64.MakeTable(0x9a6c9329ac4bc9b5)

func checksum(algo string) hash.Hash {
	switch algo {
	case "crc32":
		return crc32.NewIEEE()
	case "crc32c":
		return crc32.New(crc32.MakeTable(crc32.Castagnoli))
	case "crc64nvme":
		return crc64.New(crc64NVME)
	case "sha1":
		return sha1.New()
	case "sha256":
		return sha256.New()
	}
	return nil
}

// upload is a request's body as the object's bytes, with what the client
// said of them to be held against what arrived.
type upload struct {
	r        io.Reader
	size     int64
	ch       *chunked
	md5      hash.Hash
	sha      hash.Hash // when the payload hash was given
	shaWant  string
	sum      hash.Hash // the checksum announced, in a header or a trailer
	sumAlgo  string
	sumWant  string // "" when it comes in the trailer
	md5Want  string
	SumValue string // the checksum as it turned out, base64
}

func newUpload(r *http.Request, sg *signed) (*upload, *apiError) {
	u := &upload{md5: md5.New(), md5Want: r.Header.Get("Content-MD5")}
	var src io.Reader = r.Body
	switch mode := sg.payload; mode {
	case streamSigned, streamSignedTrailer, streamPlainTrailer:
		n, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
		if err != nil || n < 0 {
			return nil, &apiError{http.StatusLengthRequired, "MissingContentLength", "a streamed body needs x-amz-decoded-content-length"}
		}
		u.size = n
		u.ch = &chunked{br: bufio.NewReaderSize(r.Body, 64<<10), trailer: mode != streamSigned, prev: sg.seed}
		if mode != streamPlainTrailer {
			u.ch.sg = sg
		}
		src = u.ch
	case unsignedPayload:
		u.size = r.ContentLength
	default:
		if len(mode) != 64 {
			return nil, &apiError{http.StatusNotImplemented, "NotImplemented", "this kind of body signature is not taken: " + mode}
		}
		u.size, u.sha, u.shaWant = r.ContentLength, sha256.New(), mode
	}
	if u.size < 0 {
		return nil, &apiError{http.StatusLengthRequired, "MissingContentLength", "the body needs a length"}
	}
	for _, algo := range []string{"crc32", "crc32c", "crc64nvme", "sha1", "sha256"} {
		name := "x-amz-checksum-" + algo
		if v := r.Header.Get(name); v != "" {
			u.sum, u.sumAlgo, u.sumWant = checksum(algo), algo, v
		} else if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Amz-Trailer")), name) {
			u.sum, u.sumAlgo = checksum(algo), algo
		}
	}
	ws := []io.Writer{u.md5}
	if u.sha != nil {
		ws = append(ws, u.sha)
	}
	if u.sum != nil {
		ws = append(ws, u.sum)
	}
	u.r = io.TeeReader(io.LimitReader(src, u.size), io.MultiWriter(ws...))
	return u, nil
}

// finish reads the body to its end and holds it against its hashes.
func (u *upload) finish() *apiError {
	if u.ch != nil {
		var one [1]byte
		if n, err := u.ch.Read(one[:]); n != 0 || err != io.EOF {
			return &apiError{http.StatusBadRequest, "IncompleteBody", fmt.Sprintf("the streamed body does not end where its length says: %v", err)}
		}
	}
	if u.sha != nil && hex.EncodeToString(u.sha.Sum(nil)) != u.shaWant {
		return &apiError{http.StatusBadRequest, "XAmzContentSHA256Mismatch", "the body is not the one the request was signed for"}
	}
	if u.md5Want != "" && base64.StdEncoding.EncodeToString(u.md5.Sum(nil)) != u.md5Want {
		return &apiError{http.StatusBadRequest, "BadDigest", "the body does not have the Content-MD5 given"}
	}
	if u.sum != nil {
		u.SumValue = base64.StdEncoding.EncodeToString(u.sum.Sum(nil))
		want := u.sumWant
		if want == "" && u.ch != nil {
			want = u.ch.trailed["x-amz-checksum-"+u.sumAlgo]
		}
		if want != u.SumValue {
			return &apiError{http.StatusBadRequest, "BadDigest", "the body does not have the " + u.sumAlgo + " checksum given"}
		}
	}
	return nil
}
