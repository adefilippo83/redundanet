package engine

import (
	"context"

	"github.com/adefilippo83/redundanet/agent/internal/object"
)

// SendProgress is told how far the upload of one object has come: sent of
// total, in bytes of the object. It is called on the goroutine that called
// Put, never after Put returned, and sent never goes back. An object the
// servers already hold is not sent and the function is not called for it.
type SendProgress func(sent, total int64)

type sendProgressKey struct{}

// WithSendProgress returns a context under which Put reports its progress
// to fn. It changes nothing about what is stored or where.
func WithSendProgress(ctx context.Context, fn SendProgress) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, sendProgressKey{}, fn)
}

func sendProgress(ctx context.Context) SendProgress {
	fn, _ := ctx.Value(sendProgressKey{}).(SendProgress)
	return fn
}

// ReadHealth is told, after a Get that succeeded, where the object's
// shares were as the read found them: which servers held it live and
// which under a delete token. It is called on the goroutine that called
// Get, before Get returns.
type ReadHealth func(rc object.ReadCap, h *Health)

type readHealthKey struct{}

// WithReadHealth returns a context under which Get tells fn where it found
// each object it read. It changes nothing about what is read or from
// where, and asks the servers nothing more: the read asked already. Being
// in the context, it reaches the engine through whatever is put before it.
func WithReadHealth(ctx context.Context, fn ReadHealth) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, readHealthKey{}, fn)
}

func readHealth(ctx context.Context) ReadHealth {
	fn, _ := ctx.Value(readHealthKey{}).(ReadHealth)
	return fn
}
