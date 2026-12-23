package s3

import (
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
)

// apiError is a refusal as S3 clients read it.
type apiError struct {
	Status  int
	Code    string
	Message string
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

func errAccessDenied(msg string) *apiError {
	return &apiError{http.StatusForbidden, "AccessDenied", msg}
}

var (
	errNoSuchBucket = &apiError{http.StatusNotFound, "NoSuchBucket", "no such bucket"}
	errNoSuchKey    = &apiError{http.StatusNotFound, "NoSuchKey", "no such key"}
	errNoSuchUpload = &apiError{http.StatusNotFound, "NoSuchUpload", "no such multipart upload"}
)

func errInvalid(format string, a ...any) *apiError {
	return &apiError{http.StatusBadRequest, "InvalidArgument", fmt.Sprintf(format, a...)}
}

func errNotImplemented(what string) *apiError {
	return &apiError{http.StatusNotImplemented, "NotImplemented", what + " is not built"}
}

// asAPI is the refusal an error stands for. What the network could not do
// right now is a 503, which every S3 client tries again.
func asAPI(err error) *apiError {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, engine.ErrSize):
		return &apiError{http.StatusBadRequest, "IncompleteBody", "the body is shorter than its length"}
	case errors.Is(err, errBody):
		return &apiError{http.StatusBadRequest, "IncompleteBody", err.Error()}
	case errors.Is(err, errQuota):
		return &apiError{http.StatusForbidden, "QuotaExceeded", err.Error()}
	}
	return &apiError{http.StatusServiceUnavailable, "ServiceUnavailable", err.Error()}
}

type errorBody struct {
	XMLName  xml.Name `xml:"Error"`
	Code     string
	Message  string
	Resource string
}

func writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, e *apiError) {
	if r.Method == http.MethodHead {
		w.Header().Set("X-Amz-Error-Code", e.Code)
		w.WriteHeader(e.Status)
		return
	}
	writeXML(w, e.Status, errorBody{Code: e.Code, Message: e.Message, Resource: r.URL.Path})
}

// errSeatKeeps answers a request to make a bucket on a device that runs
// on a seat (RFC 0005). A bucket named with --s3-attach is answered 503
// before this, attached or not, so a tool that makes the bucket it does
// not find is told to wait for that one and is refused any other.
var errSeatKeeps = &apiError{http.StatusForbidden, "AccessDenied", "this device runs on a seat, which keeps no bucket: it reads and writes the buckets its seat was lent with"}

// ErrSeatKeeps is the same for the commands: what a seat keeps none of.
var ErrSeatKeeps = errors.New("this device runs on a seat, which keeps no bucket: it reads and writes the buckets its seat was lent with, on the device that made the seat")
