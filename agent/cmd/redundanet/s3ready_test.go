package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/api"
	"github.com/adefilippo83/redundanet/agent/internal/s3"
)

// readySays is an interface that answers the one question; no other is
// put to it here.
type readySays struct {
	api.S3
	r *s3.Ready
}

func (r *readySays) Ready(context.Context) *s3.Ready { return r.r }

// `redundanet s3 ready` ends with an error, which is exit status 1 and
// one line, in every state but the one where a program beside the agent
// may start: no agent, an agent with no identity, and whatever the
// agent says is in the way.
func TestS3Ready(t *testing.T) {
	dir := t.TempDir()
	not := func(when, why string) {
		t.Helper()
		err := runS3([]string{"ready", "--data-dir", dir})
		if err == nil || !strings.HasPrefix(err.Error(), "not ready: ") || !strings.Contains(err.Error(), why) || strings.Contains(err.Error(), "\n") {
			t.Fatalf("%s: %v", when, err)
		}
	}
	not("no agent", "no running agent")

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	srv, err := api.Start(ctx, api.Config{Addr: "127.0.0.1:0", DataDir: dir, Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Setup: &api.SetupActions{}})
	if err != nil {
		t.Fatal(err)
	}
	not("an agent with no identity", "this device has no identity yet")

	says := &readySays{r: &s3.Ready{Missing: "a bucket named at start (--s3-attach) is not attached yet: the device that keeps it is being looked for"}}
	srv.Attach(api.Runtime{Snapshot: func() api.Snapshot { return api.Snapshot{} }, S3: says})
	not("a bucket that is not attached", "is not attached yet")

	says.r = &s3.Ready{Ready: true}
	if err := runS3([]string{"ready", "--data-dir", dir}); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if err := runS3([]string{"ready", "now", "--data-dir", dir}); err == nil || !strings.Contains(err.Error(), "usage") {
		t.Fatalf("a word after ready: %v", err)
	}
	srv.Attach(api.Runtime{Snapshot: func() api.Snapshot { return api.Snapshot{} }})
	not("an agent with no interface", "no S3 interface")
}
