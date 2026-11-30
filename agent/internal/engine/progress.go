package engine

import "context"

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
