package shareproto

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/wire"
)

func remoteKey(t *testing.T) identity.Key {
	t.Helper()
	k, err := identity.NewDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	return k.ID()
}

// A device answers the view and the act of a device of its own member,
// and of nobody else; what it is not asked through these two it does not
// do, storage node or not.
func TestRemoteAnswersOnlyTheMembersOwnDevices(t *testing.T) {
	member, stranger := remoteKey(t), remoteKey(t)
	var acts []string
	remote := &Remote{Member: member,
		View: func() ([]byte, error) { return []byte(`{"snapshot":{}}`), nil },
		Act: func(a string) error {
			if a != "backup-run" {
				return errors.New("unknown action")
			}
			acts = append(acts, a)
			return nil
		}}
	handle := Serve(nil, remote, nil)
	as := func(m identity.Key) *Client {
		return NewClient(LocalOpener(identity.Peer{Device: remoteKey(t), Member: m}, handle))
	}
	ctx := context.Background()
	far := remoteKey(t)

	body, err := as(member).View(ctx, far)
	if err != nil || string(body) != `{"snapshot":{}}` {
		t.Fatalf("the member's own device: %q %v", body, err)
	}
	if err := as(member).Act(ctx, far, "backup-run"); err != nil || len(acts) != 1 {
		t.Fatalf("act: %v %v", err, acts)
	}
	status := func(err error) string {
		var se *StatusError
		if errors.As(err, &se) {
			return se.Status
		}
		return "no status: " + errString(err)
	}
	if err := as(member).Act(ctx, far, "restore-start"); status(err) != StatusBad {
		t.Errorf("an action the device does not know: %v", err)
	}
	// Another member's device, and one with no member at all, get nothing.
	for _, m := range []identity.Key{stranger, {}} {
		if _, err := as(m).View(ctx, far); status(err) != StatusRefused {
			t.Errorf("view by another member: %v", err)
		}
		if err := as(m).Act(ctx, far, "backup-run"); status(err) != StatusRefused {
			t.Errorf("act by another member: %v", err)
		}
	}
	if len(acts) != 1 {
		t.Fatalf("a stranger started something: %v", acts)
	}
	// A device with no store still refuses the storage protocol.
	if _, err := as(member).Usage(ctx, far); status(err) != StatusRefused {
		t.Errorf("usage on a device without a store: %v", err)
	}
	// Turned off, and a device with no member of its own: refused.
	for _, r := range []*Remote{nil, {View: remote.View, Act: remote.Act}} {
		c := NewClient(LocalOpener(identity.Peer{Device: remoteKey(t), Member: member}, Serve(nil, r, nil)))
		if _, err := c.View(ctx, far); status(err) != StatusRefused {
			t.Errorf("view on a device that does not answer: %v", err)
		}
	}
	// A device from before the view existed refuses the request, which the
	// asking side reads as "too old".
	old := NewClient(LocalOpener(identity.Peer{Device: remoteKey(t), Member: member}, RefuseAll))
	if _, err := old.View(ctx, far); status(err) != StatusRefused {
		t.Errorf("view on an older device: %v", err)
	}
}

func errString(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}

// A device answers a question about a bucket for a device of its own
// member and nobody else, hands the question on as it came, and bounds
// the answering: it ends when the asking device stops waiting, and after
// a time of its own.
func TestABucketQuestionBetweenAMembersDevices(t *testing.T) {
	member, stranger, asker, far := remoteKey(t), remoteKey(t), remoteKey(t), remoteKey(t)
	var mu sync.Mutex
	var asked []string
	started, ended := make(chan struct{}, 4), make(chan error, 4)
	remote := &Remote{Member: member,
		Bucket: func(ctx context.Context, peer identity.Peer, ask []byte) ([]byte, error) {
			mu.Lock()
			asked = append(asked, peer.Device.Short()+" "+string(ask))
			mu.Unlock()
			switch string(ask) {
			case "wait":
				started <- struct{}{}
				<-ctx.Done()
				ended <- ctx.Err()
				return nil, ctx.Err()
			case "fail":
				return nil, errors.New("could not be answered")
			case "large":
				return make([]byte, maxMessage), nil
			}
			return append([]byte("answer to "), ask...), nil
		}}
	handle := Serve(nil, remote, nil)
	as := func(m identity.Key) *Client {
		return NewClient(LocalOpener(identity.Peer{Device: asker, Member: m}, handle))
	}
	ctx := context.Background()
	status := func(err error) string {
		var se *StatusError
		if errors.As(err, &se) {
			return se.Status + " " + se.Message
		}
		return "no status: " + errString(err)
	}

	if body, err := as(member).Bucket(ctx, far, []byte("a question")); err != nil || string(body) != "answer to a question" {
		t.Fatalf("the member's own device: %q %v", body, err)
	}
	if body, err := as(member).Bucket(ctx, far, nil); err != nil || string(body) != "answer to " {
		t.Fatalf("an empty question: %q %v", body, err)
	}
	// Another member's device, and one with no member, are not handed on.
	for _, m := range []identity.Key{stranger, {}} {
		if _, err := as(m).Bucket(ctx, far, []byte("theirs")); !strings.HasPrefix(status(err), StatusRefused) {
			t.Errorf("a question by another member's device: %v", err)
		}
	}
	mu.Lock()
	if got := strings.Join(asked, "|"); got != asker.Short()+" a question|"+asker.Short()+" " {
		t.Fatalf("what was handed on: %s", got)
	}
	mu.Unlock()
	if _, err := as(member).Bucket(ctx, far, []byte("fail")); status(err) != StatusFailed+" could not be answered" {
		t.Errorf("a question that could not be answered: %v", err)
	}
	if _, err := as(member).Bucket(ctx, far, []byte("large")); !strings.HasPrefix(status(err), StatusFailed) || !strings.Contains(status(err), "too large") {
		t.Errorf("an answer longer than a message: %v", err)
	}
	// A device that answers nobody, one without the interface, and one
	// from before the question existed.
	for what, h := range map[string]func(identity.Peer, string, wire.Stream){
		"turned off":        Serve(nil, nil, nil),
		"keeps no bucket":   Serve(nil, &Remote{Member: member, View: remote.View}, nil),
		"an older device":   RefuseAll,
		"no member its own": Serve(nil, &Remote{Bucket: remote.Bucket}, nil),
	} {
		c := NewClient(LocalOpener(identity.Peer{Device: asker, Member: member}, h))
		if _, err := c.Bucket(ctx, far, []byte("q")); !strings.HasPrefix(status(err), StatusRefused) {
			t.Errorf("%s: %v", what, err)
		}
	}

	// The asking device stops waiting: the answering ends.
	cctx, cancel := context.WithCancel(ctx)
	got := make(chan error, 1)
	go func() {
		_, err := as(member).Bucket(cctx, far, []byte("wait"))
		got <- err
	}()
	select {
	case <-started:
	case <-time.After(30 * time.Second):
		t.Fatal("the question was not handed on")
	}
	cancel()
	for _, c := range []chan error{got, ended} {
		select {
		case err := <-c:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("after the asking device stopped waiting: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the answering went on after the asking device stopped waiting")
		}
	}
	// A time of its own.
	was := bucketTime
	bucketTime = 50 * time.Millisecond
	defer func() { bucketTime = was }()
	if _, err := as(member).Bucket(ctx, far, []byte("wait")); !strings.HasPrefix(status(err), StatusFailed) || !strings.Contains(status(err), "deadline") {
		t.Errorf("a question that took longer than its time: %v", err)
	}
	if err := <-ended; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the answering ended with %v", err)
	}
	// The asking side has an end of its own too: a device that took the
	// question and says nothing, not even that its time ran out, is not
	// waited for beyond it, whatever the caller's own patience.
	grace := bucketGrace
	bucketGrace = 50 * time.Millisecond
	defer func() { bucketGrace = grace }()
	release := make(chan struct{})
	mute := &Remote{Member: member, Bucket: func(context.Context, identity.Peer, []byte) ([]byte, error) {
		<-release // it heeds no context
		return nil, errors.New("late")
	}}
	silent := NewClient(LocalOpener(identity.Peer{Device: asker, Member: member}, Serve(nil, mute, nil)))
	done := make(chan error, 1)
	go func() {
		_, err := silent.Bucket(ctx, far, []byte("q"))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrSilent) {
			t.Errorf("a device that took the question and said nothing: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Error("the asking device waited without end for a device that said nothing")
	}
	close(release)
}
