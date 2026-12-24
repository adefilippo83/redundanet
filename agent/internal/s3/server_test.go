package s3

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/engine"
	"github.com/adefilippo83/redundanet/agent/internal/head"
	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// service is an agent's interface over the fake: its settings in a
// directory of the test, its port any free one of this machine.
func service(t *testing.T, e *engine.Fake, dir string, change func(*ServiceConfig)) *Service {
	t.Helper()
	m, d := ids()
	cfg := ServiceConfig{DataDir: dir, Engine: e, Head: head.New(head.Config{Engine: e, Member: m, Device: d}), Member: m, Device: d}
	if change != nil {
		change(&cfg)
	}
	s, err := NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() {
		s.Stop()
		cancel()
	})
	return s
}

// noteOf is the note of the device's root, as the servers hold it.
func noteOf(t *testing.T, e *engine.Fake) string {
	t.Helper()
	m, d := ids()
	roots, err := e.GetRoots(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range roots.Views {
		if v.Device == d && v.Root != nil {
			return v.Root.Note
		}
	}
	return ""
}

func ask(t *testing.T, addr string, k Keys, method, path string, body []byte) reply {
	t.Helper()
	return request(t, "http://"+addr, k, time.Now(), method, path, nil, nil, body)
}

// The interface is off until it is turned on, is turned on and off while
// the agent runs, and comes back with the agent as it was left.
func TestTheInterfaceIsTurnedOnAndOff(t *testing.T) {
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	s := service(t, e, dir, nil)
	if st := s.Status(context.Background()); st.On || st.Listening || st.Addr != DefaultAddr || len(st.Buckets) != 0 {
		t.Fatalf("a device that never turned it on: %+v", st)
	}
	if _, err := os.Stat(SettingsFile(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("settings were written before anything was set: %v", err)
	}
	if err := s.Copy(context.Background(), "abc", "abd", "", identity.Key{}); !errors.Is(err, ErrOff) {
		t.Fatalf("a copy with the interface off: %v", err)
	}
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(k.Access, "RN") || len(k.Access) != 22 || len(k.Secret) != 40 {
		t.Fatalf("the key pair made: %q, a secret of %d characters", k.Access, len(k.Secret))
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(SettingsFile(dir)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("the settings are not the owner's alone: %v %v", fi, err)
		}
	}
	if rp := ask(t, addr, k, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a bucket made: %d %s", rp.Status, rp.Body)
	}
	if rp := ask(t, addr, k, "PUT", "/bkt/key", []byte("value")); rp.Status != 200 {
		t.Fatalf("an object put: %d %s", rp.Status, rp.Body)
	}
	if rp := ask(t, addr, Keys{Access: k.Access, Secret: "another"}, "GET", "/bkt/key", nil); rp.Status != 403 {
		t.Fatalf("a request signed with another secret: %d", rp.Status)
	}
	st := s.Status(context.Background())
	if !st.On || !st.Listening || st.Addr != addr || st.Error != "" || st.Waiting != 1 || st.WaitingBytes == 0 || st.WaitingLimit != 32<<10 || st.LastFold.IsZero() {
		t.Fatalf("status: %+v", st)
	}
	if len(st.Buckets) != 1 || st.Buckets[0].Name != "bkt" || st.Buckets[0].Keys != 1 || st.Buckets[0].Bytes != 5 || st.Buckets[0].HistoryDays != DefaultHistoryDays || st.Buckets[0].Changed.IsZero() {
		t.Fatalf("the bucket in the status: %+v", st.Buckets)
	}
	// On again, where it is: the same address and keys, and nothing restarts.
	if a2, k2, err := s.On(""); err != nil || a2 != addr || k2 != k {
		t.Fatalf("on again: %s %v", a2, err)
	}

	// A new key pair is taken at once, and the old one refused.
	k2, err := s.Keys(true)
	if err != nil || k2 == k {
		t.Fatalf("a new key pair: %v", err)
	}
	if rp := ask(t, addr, k, "GET", "/bkt/key", nil); rp.Status != 403 {
		t.Fatalf("the old key pair is still taken: %d", rp.Status)
	}
	if rp := ask(t, addr, k2, "GET", "/bkt/key", nil); rp.Status != 200 || string(rp.Body) != "value" {
		t.Fatalf("the new key pair: %d %s", rp.Status, rp.Body)
	}
	if k3, err := s.Keys(false); err != nil || k3 != k2 {
		t.Fatalf("the key pair asked for: %v", err)
	}

	// Off: the port is closed, what waited is folded, and the head is let
	// go, so a backup run publishes as before.
	if noteOf(t, e) == "" {
		t.Fatal("no change waits before the interface is turned off, so this test does not see it folded")
	}
	if err := s.Off(); err != nil {
		t.Fatal(err)
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("the port is open after off")
	}
	if st := s.Status(context.Background()); st.On || st.Listening {
		t.Fatalf("status after off: %+v", st)
	}
	if note := noteOf(t, e); note != "" {
		t.Fatalf("off left %d bytes of changes waiting in the root", len(note))
	}
	if x, _, err := s.cfg.Head.Read(context.Background()); err != nil || x.LatestOf("s3:bkt") == nil || x.LatestOf("s3:bkt").Files != 1 {
		t.Fatalf("the bucket's newest snapshot after off does not hold its key: %v", err)
	}
	if _, err := s.cfg.Head.Publish(context.Background(), func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "a backup", Set: "docs", Started: time.Now(), Finished: time.Now()})
		return nil
	}); err != nil {
		t.Fatalf("a publish with the interface off: %v", err)
	}
	// On again where it was, by its settings, with the object and the
	// backup's snapshot.
	addr2, k4, err := s.On("")
	if err != nil || k4 != k2 {
		t.Fatalf("on again: %v", err)
	}
	if rp := ask(t, addr2, k2, "GET", "/bkt/key", nil); rp.Status != 200 || string(rp.Body) != "value" {
		t.Fatalf("the object after off and on: %d %s", rp.Status, rp.Body)
	}
	s.Stop()

	// The agent starts again: on, by its settings, with its key pair.
	set, err := loadSettings(dir)
	if err != nil || !set.On || set.Access != k2.Access || set.Secret != k2.Secret {
		t.Fatalf("the settings kept: on=%v %v", set.On, err)
	}
	s2 := service(t, e, dir, nil)
	st = s2.Status(context.Background())
	if !st.On || !st.Listening || len(st.Buckets) != 1 || st.Waiting != 0 {
		t.Fatalf("after a restart: %+v", st)
	}
	if rp := ask(t, st.Addr, k2, "GET", "/bkt/key", nil); rp.Status != 200 || string(rp.Body) != "value" {
		t.Fatalf("the object after a restart: %d %s", rp.Status, rp.Body)
	}
	var x *snapshot.Index
	if x, _, err = s2.cfg.Head.Read(context.Background()); err != nil || x.LatestOf("docs") == nil || x.LatestOf("s3:bkt") == nil {
		t.Fatalf("the index after all of it: %v", err)
	}
}

// Turning the interface off when the fold cannot be made still turns it
// off, and loses nothing: the root goes on carrying what waits, through a
// backup run, until the interface is on again. The agent's own stop does
// not fold at all.
func TestOffKeepsWhatItCannotFold(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	ue := &unstorable{Fake: engine.NewFake(m, d, 2, 4)}
	dir := t.TempDir()
	wire := func(c *ServiceConfig) {
		c.Engine = ue
		c.Head = head.New(head.Config{Engine: ue, Member: m, Device: d})
	}
	s := service(t, ue.Fake, dir, wire)
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if rp := ask(t, addr, k, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("a bucket made: %d %s", rp.Status, rp.Body)
	}
	// No object is stored from here: a small object is in its entry and
	// needs none, a fold needs its listings.
	ue.set(true)
	if rp := ask(t, addr, k, "PUT", "/bkt/key", []byte("value")); rp.Status != 200 {
		t.Fatalf("a small object put: %d %s", rp.Status, rp.Body)
	}
	if err := s.Off(); err != nil {
		t.Fatalf("off, with a fold that cannot be made: %v", err)
	}
	if st := s.Status(ctx); st.On || st.Listening {
		t.Fatalf("status after off: %+v", st)
	}
	note := noteOf(t, ue.Fake)
	if note == "" {
		t.Fatal("the change that could not be folded is in no root")
	}
	ue.set(false)
	if _, err := s.cfg.Head.Publish(ctx, func(x *snapshot.Index) error {
		x.Snapshots = append(x.Snapshots, snapshot.Snapshot{ID: "a backup", Set: "docs", Started: time.Now(), Finished: time.Now()})
		return nil
	}); err != nil {
		t.Fatalf("a publish with the interface off: %v", err)
	}
	if noteOf(t, ue.Fake) != note {
		t.Fatal("a publish with the interface off dropped the change that waited")
	}
	addr, k, err = s.On("")
	if err != nil {
		t.Fatal(err)
	}
	if rp := ask(t, addr, k, "GET", "/bkt/key", nil); rp.Status != 200 || string(rp.Body) != "value" {
		t.Fatalf("the object after off and on: %d %s", rp.Status, rp.Body)
	}
	// The agent stops: nothing is folded, and the next start reads it.
	s.Stop()
	if noteOf(t, ue.Fake) != note {
		t.Fatal("the agent's stop folded, or dropped, the change that waited")
	}
	s2 := service(t, ue.Fake, dir, wire)
	st := s2.Status(ctx)
	if !st.Listening || st.Waiting != 1 {
		t.Fatalf("after a restart: %+v", st)
	}
	// And this off folds it.
	if err := s2.Off(); err != nil || noteOf(t, ue.Fake) != "" {
		t.Fatalf("off with the servers back: %v, %d bytes still wait", err, len(noteOf(t, ue.Fake)))
	}
}

// It listens on this machine only, says so when its port is taken, and
// an agent whose interface cannot listen runs on.
func TestWhereTheInterfaceListens(t *testing.T) {
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	s := service(t, e, dir, nil)
	for _, addr := range []string{"0.0.0.0:0", "192.0.2.1:4471", "[::]:0", ":4471", "localhost:4471", "example.org:4471"} {
		if _, _, err := s.On(addr); !errors.Is(err, ErrNotLoopback) {
			t.Fatalf("on at %s: %v", addr, err)
		}
	}
	if _, _, err := s.On("127.0.0.1"); err == nil || errors.Is(err, ErrNotLoopback) {
		t.Fatalf("an address without a port: %v", err)
	}
	if st := s.Status(context.Background()); st.On || st.Listening {
		t.Fatalf("after the refusals: %+v", st)
	}
	if _, err := os.Stat(SettingsFile(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused on wrote the settings")
	}
	// A port that is taken.
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if _, _, err := s.On(taken.Addr().String()); err == nil || !strings.Contains(err.Error(), "--addr") {
		t.Fatalf("on at a port that is taken: %v", err)
	}
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// It is on, and asked to move to the taken port: it stays where it
	// is, and its port was not closed for a moment, in which another
	// program could have taken it.
	s.mu.Lock()
	was := s.run
	s.mu.Unlock()
	if _, _, err := s.On(taken.Addr().String()); err == nil {
		t.Fatal("moved to a port that is taken")
	}
	s.mu.Lock()
	same := s.run == was
	s.mu.Unlock()
	if !same {
		t.Fatal("a move that failed closed the port the interface was on")
	}
	if rp := ask(t, addr, k, "PUT", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("after a move that failed, where it was: %d %s", rp.Status, rp.Body)
	}
	if set, err := loadSettings(dir); err != nil || !set.On || set.Addr != "127.0.0.1:0" {
		t.Fatalf("the settings after a move that failed: %+v %v", set.Addr, err)
	}
	s.Stop()

	// The agent starts with its port taken: it runs, says why, and the
	// interface is turned on elsewhere.
	set, _ := loadSettings(dir)
	set.Addr = taken.Addr().String()
	if err := set.save(dir); err != nil {
		t.Fatal(err)
	}
	s2 := service(t, e, dir, nil)
	st := s2.Status(context.Background())
	if !st.On || st.Listening || !strings.Contains(st.Error, "--addr") {
		t.Fatalf("started with its port taken: %+v", st)
	}
	addr, k, err = s2.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if rp := ask(t, addr, k, "HEAD", "/bkt", nil); rp.Status != 200 {
		t.Fatalf("the bucket, on another port: %d", rp.Status)
	}
	if st := s2.Status(context.Background()); !st.Listening || st.Error != "" {
		t.Fatalf("status then: %+v", st)
	}
	// Settings that do not read stop the service from being made: the
	// agent says so and runs without it, and nothing is written over.
	if err := os.WriteFile(SettingsFile(dir), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewService(ServiceConfig{DataDir: dir, Engine: e, Head: s2.cfg.Head, Member: m, Device: d}); err == nil {
		t.Fatal("settings that do not read were taken")
	}
}

// The guard is asked before the interface is turned on, and not when it
// is already on by its settings.
func TestTheGuardIsAskedBeforeTheInterfaceIsTurnedOn(t *testing.T) {
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	why := errors.New("an earlier agent is kept beside this one")
	asked := 0
	guard := func(c *ServiceConfig) {
		c.Guard = func() error {
			asked++
			return why
		}
	}
	s := service(t, e, dir, guard)
	if _, _, err := s.On("127.0.0.1:0"); !errors.Is(err, why) || asked != 1 {
		t.Fatalf("on with a guard that refuses: %v, asked %d times", err, asked)
	}
	if st := s.Status(context.Background()); st.On || st.Listening {
		t.Fatalf("after the refusal: %+v", st)
	}
	if _, err := os.Stat(SettingsFile(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused on wrote the settings, a key pair with them")
	}
	why = nil
	if _, _, err := s.On("127.0.0.1:0"); err != nil || asked != 2 {
		t.Fatalf("on with a guard that agrees: %v, asked %d times", err, asked)
	}
	s.Stop()
	// An agent that starts with the interface on does not ask: what the
	// guard is for is turning it on.
	why = errors.New("refused")
	s2 := service(t, e, dir, guard)
	if st := s2.Status(context.Background()); !st.Listening || asked != 2 {
		t.Fatalf("started with the interface on: %+v, asked %d times", st, asked)
	}
}

// History, a copy and a set-back, as the commands ask for them.
func TestTheCommandsOfABucket(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	dir := t.TempDir()
	at := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { return at }
	var g *Gateway
	s := service(t, e, dir, func(c *ServiceConfig) {
		c.Now = now
		c.CleanupWaits = func() bool { return true }
	})
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g, _ = s.running()
	do := func(method, path string, body []byte) reply {
		t.Helper()
		rp := request(t, "http://"+addr, k, at, method, path, nil, nil, body)
		if rp.Status != 200 && rp.Status != 204 {
			t.Fatalf("%s %s: %d %s", method, path, rp.Status, rp.Body)
		}
		return rp
	}
	fold := func() {
		t.Helper()
		if err := g.Fold(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// A bucket keeps the last state of each hour: three hours, three states.
	do("PUT", "/live", nil)
	at = at.Add(time.Hour)
	do("PUT", "/live/a", []byte("first"))
	fold()
	at = at.Add(time.Hour)
	do("PUT", "/live/a", []byte("second"))
	do("PUT", "/live/b", []byte("more"))
	fold()

	if _, err := s.History(ctx, "Not A Bucket", 0); err == nil {
		t.Fatal("history of a name that is no bucket's")
	}
	if _, err := s.History(ctx, "nobody", 30); err == nil {
		t.Fatal("history days set for a bucket the device does not have")
	}
	if _, err := s.History(ctx, "live", MaxHistoryDays+1); err == nil {
		t.Fatal("more history days than there are")
	}
	// And what it held before a key was given other content.
	h, err := s.History(ctx, "live", 0)
	if err != nil || h.Days != DefaultHistoryDays || len(h.States) != 4 {
		t.Fatalf("history: %+v %v", h, err)
	}
	first, before := h.States[1], h.States[2]
	if first.Keys != 1 || first.Bytes != 5 || first.Kind != "" || before.Keys != 1 || before.Bytes != 5 || before.Kind != "before" || !before.At.Equal(at) || h.States[3].Keys != 2 {
		t.Fatalf("the states: %+v", h.States)
	}
	// The days are the bucket's, kept with the settings.
	if h, err = s.History(ctx, "live", 30); err != nil || h.Days != 30 {
		t.Fatalf("history days set: %+v %v", h, err)
	}
	if set, _ := loadSettings(dir); set.History["live"] != 30 {
		t.Fatalf("the settings: %+v", set.History)
	}
	if st := s.Status(ctx); len(st.Buckets) != 1 || st.Buckets[0].HistoryDays != 30 || !st.CleanupWaits {
		t.Fatalf("status: %+v", st)
	}

	// A copy of the bucket as it was, and as it is.
	if err := s.Copy(ctx, "live", "was", first.ID, identity.Key{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Copy(ctx, "live", "now", "", identity.Key{}); err != nil {
		t.Fatal(err)
	}
	if rp := do("GET", "/was/a", nil); string(rp.Body) != "first" {
		t.Fatalf("the copy as it was: %s", rp.Body)
	}
	if rp := do("GET", "/now/b", nil); string(rp.Body) != "more" {
		t.Fatalf("the copy as it is: %s", rp.Body)
	}
	if err := s.Copy(ctx, "live", "was", "", identity.Key{}); err == nil {
		t.Fatal("a copy over a bucket that is there")
	}
	if err := s.Copy(ctx, "live", "other", "no such state", identity.Key{}); err == nil {
		t.Fatal("a copy at a state that is not there")
	}

	fold()

	// A set-back, and what the bucket was until then.
	if err := s.SetBack(ctx, "live", ""); err == nil {
		t.Fatal("a set-back to no state")
	}
	at = at.Add(time.Hour)
	if err := s.SetBack(ctx, "live", first.ID); err != nil {
		t.Fatal(err)
	}
	if rp := do("GET", "/live/a", nil); string(rp.Body) != "first" {
		t.Fatalf("after the set-back: %s", rp.Body)
	}
	if rp := request(t, "http://"+addr, k, at, "HEAD", "/live/b", nil, nil, nil); rp.Status != 404 {
		t.Fatalf("a key of later, after the set-back: %d", rp.Status)
	}
	fold()
	h, err = s.History(ctx, "live", 0)
	if err != nil {
		t.Fatal(err)
	}
	var replaced *State
	for i := range h.States {
		if h.States[i].Kind == "replaced" {
			replaced = &h.States[i]
		}
	}
	if replaced == nil || replaced.Keys != 2 {
		t.Fatalf("what the bucket was before the set-back is not in its history: %+v", h.States)
	}
	if err := s.Copy(ctx, "live", "before", replaced.ID, identity.Key{}); err != nil {
		t.Fatal(err)
	}
	if rp := do("GET", "/before/b", nil); string(rp.Body) != "more" {
		t.Fatalf("a copy of what the bucket was before the set-back: %s", rp.Body)
	}

	// A deleted bucket keeps its last state, and the history says so with
	// the interface off too.
	at = at.Add(time.Hour)
	do("DELETE", "/now/a", nil)
	do("DELETE", "/now/b", nil)
	do("DELETE", "/now", nil)
	fold()
	if err := s.Off(); err != nil {
		t.Fatal(err)
	}
	h, err = s.History(ctx, "now", 0)
	if err != nil || len(h.States) < 2 || h.States[len(h.States)-1].Kind != "deleted" {
		t.Fatalf("the history of a deleted bucket, with the interface off: %+v %v", h, err)
	}
	if err := s.SetBack(ctx, "live", first.ID); !errors.Is(err, ErrOff) {
		t.Fatalf("a set-back with the interface off: %v", err)
	}
	// The restore test's pass reads the buckets with the interface off:
	// each bucket's objects, and nothing of what the interface keeps for
	// itself as if it were a bucket.
	rb, err := s.ReadBack(ctx, time.Minute)
	if err != nil || rb.Buckets != 3 || rb.Objects != 4 || rb.OK != 4 || len(rb.Failed) != 0 {
		t.Fatalf("read back with the interface off: %+v %v", rb, err)
	}
}

// A tool that stores to a bucket and makes none is given one by the
// device: empty, folded before the command is answered, and answered
// like any other bucket. A bucket that is there is left as it is.
func TestABucketIsMadeForAToolThatMakesNone(t *testing.T) {
	ctx := context.Background()
	m, d := ids()
	e := engine.NewFake(m, d, 2, 4)
	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	s := service(t, e, t.TempDir(), func(c *ServiceConfig) { c.Now = func() time.Time { return at } })
	if _, err := s.Make(ctx, "velero"); !errors.Is(err, ErrOff) {
		t.Fatalf("a bucket made with the interface off: %v", err)
	}
	addr, k, err := s.On("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if made, err := s.Make(ctx, "velero"); err != nil || !made {
		t.Fatalf("a bucket made: %v %v", made, err)
	}
	st := s.Status(ctx)
	if len(st.Buckets) != 1 || st.Buckets[0].Name != "velero" || st.Buckets[0].Keys != 0 || st.Waiting != 0 {
		t.Fatalf("the bucket, made and folded: %+v", st)
	}
	// A tool stores to it and reads it back.
	if rp := request(t, "http://"+addr, k, at, "PUT", "/velero/backups/a", nil, nil, []byte("one")); rp.Status != 200 {
		t.Fatalf("a write to the bucket: %d %s", rp.Status, rp.Body)
	}
	// Made again, it is the bucket it was.
	if made, err := s.Make(ctx, "velero"); err != nil || made {
		t.Fatalf("a bucket that was there: %v %v", made, err)
	}
	if rp := request(t, "http://"+addr, k, at, "GET", "/velero/backups/a", nil, nil, nil); rp.Status != 200 || string(rp.Body) != "one" {
		t.Fatalf("the object after the bucket was made again: %d %s", rp.Status, rp.Body)
	}
	for _, name := range []string{"", "ab", "Velero", "a_b", "-ab", "ab-"} {
		if made, err := s.Make(ctx, name); err == nil || made {
			t.Fatalf("a bucket named %q: %v %v", name, made, err)
		}
	}
	if st := s.Status(ctx); len(st.Buckets) != 1 {
		t.Fatalf("the buckets after the refusals: %+v", st.Buckets)
	}
}

// An object's own metadata is bounded as on S3, before its body is read.
func TestMetadataIsBounded(t *testing.T) {
	r := start(t, nil, "", nil)
	r.must(r.do("PUT", "/bkt", nil, nil, nil), 200)
	fits := map[string]string{"X-Amz-Meta-Note": strings.Repeat("n", 1900)}
	r.must(r.do("PUT", "/bkt/fits", nil, fits, []byte("v")), 200)
	if rp := r.must(r.do("HEAD", "/bkt/fits", nil, nil, nil), 200); len(rp.Header.Get("X-Amz-Meta-Note")) != 1900 {
		t.Fatalf("metadata of 1.9 kB came back as %d bytes", len(rp.Header.Get("X-Amz-Meta-Note")))
	}
	long := map[string]string{"X-Amz-Meta-Note": strings.Repeat("n", 2100)}
	for _, rp := range []reply{
		r.do("PUT", "/bkt/long", nil, long, []byte("v")),
		r.do("POST", "/bkt/long", map[string][]string{"uploads": {""}}, long, nil),
		r.do("PUT", "/bkt/long", nil, map[string]string{"X-Amz-Copy-Source": "/bkt/fits", "X-Amz-Metadata-Directive": "REPLACE", "X-Amz-Meta-Note": strings.Repeat("n", 2100)}, nil),
	} {
		if rp.Status != 400 || !bytes.Contains(rp.Body, []byte("<Code>MetadataTooLarge</Code>")) {
			t.Fatalf("metadata of 2.1 kB: %d %s", rp.Status, rp.Body)
		}
	}
	r.must(r.do("HEAD", "/bkt/long", nil, nil, nil), 404)
}
