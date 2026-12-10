package cleanup

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
)

// BenchmarkCleanup measures one cleanup of a member the size of the
// community's largest in December 2026, on the fake grid: twenty-two
// thousand objects the snapshots reference, in twenty-two folders, and
// four hundred more the servers hold under a delete token. What it
// measures is the job's own work, the walk and the sorting out, since the
// fake's answers cost next to nothing. Run it with
//
//	go test -run '^$' -bench Cleanup -benchtime 10x ./internal/cleanup
func BenchmarkCleanup(b *testing.B) {
	w := newWorld(&testing.T{})
	ctx := context.Background()
	subs := map[string]string{}
	for d := 0; d < 22; d++ {
		files := map[string][]byte{}
		for f := 0; f < 1000; f++ {
			files[fmt.Sprint("f", f)] = []byte(fmt.Sprint("folder ", d, " file ", f))
		}
		subs[fmt.Sprint("d", d)] = w.tree(files, nil)
	}
	top := w.tree(nil, subs)
	w.f.AddRoot(w.device, engine.Root{WrittenAt: w.now, IndexCap: w.index(w.device, top)})
	for i := 0; i < 400; i++ {
		rc := w.put([]byte(fmt.Sprint("deleted ", i)))
		if err := w.f.Delete(ctx, rc); err != nil {
			b.Fatal(err)
		}
	}
	cfg := Config{Grid: w.f, Member: w.member, Now: func() time.Time { return w.now }, Log: slog.New(slog.DiscardHandler)}
	if rep, err := Run(ctx, cfg); err != nil || rep.Reachable < 22000 || rep.Listed < 22400 {
		b.Fatalf("%+v %v", rep, err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Run(ctx, cfg); err != nil {
			b.Fatal(err)
		}
	}
}
