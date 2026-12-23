package main

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
)

// podRun is what a test's `pod` was about to become: the program and its
// command line and environment. Nothing is started.
type podRun struct {
	bin  string
	argv []string
	env  []string
	log  string
}

// podImageAt stands in for an image: a file that is its agent, of a
// version. A copy of an agent says its version by what the file holds,
// "agent VERSION", and one that holds something else does not say it.
func podImageAt(t *testing.T, v string) string {
	t.Helper()
	image := filepath.Join(t.TempDir(), "redundanet")
	if err := os.WriteFile(image, []byte("agent "+v), 0o755); err != nil {
		t.Fatal(err)
	}
	self, ver, img, tmp := podSelf, podVersionOf, podImage, podTempOK
	podSelf = func() (string, error) { return image, nil }
	podImage = func() string { return v }
	podVersionOf = func(exe string) (string, error) {
		b, err := os.ReadFile(exe)
		if err != nil {
			return "", err
		}
		said, ok := strings.CutPrefix(string(b), "agent ")
		if !ok {
			return "", errors.New("exec format error")
		}
		return said, nil
	}
	podTempOK = func() bool { return true }
	t.Cleanup(func() { podSelf, podVersionOf, podImage, podTempOK = self, ver, img, tmp })
	return image
}

// pod runs `redundanet pod` up to the point where the agent would take
// its place, and gives what it logged.
func pod(t *testing.T, args ...string) (*podRun, error) {
	t.Helper()
	var run *podRun
	exec := podExec
	podExec = func(bin string, argv, env []string) error {
		run = &podRun{bin: bin, argv: argv, env: env}
		return nil
	}
	logFile, err := os.Create(filepath.Join(t.TempDir(), "log"))
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = logFile
	runErr := runPod(args)
	os.Stderr = stderr
	podExec = exec
	// What the agent's exit does: the next start finds the volume free.
	podRelease()
	_ = logFile.Close()
	logged, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		run = &podRun{}
	}
	run.log = string(logged)
	return run, runErr
}

func podHolds(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s holds %q (%v), not %q", path, b, err, want)
	}
}

// `pod` takes its own flags out of the command line and gives the agent
// every other argument as it is.
func TestThePodsFlagsAndTheAgents(t *testing.T) {
	p, err := splitPodArgs([]string{"--join", "rn3:net:x", "--s3", "--phrase-file", "/phrase/phrase", "--channel", "early"})
	if err != nil || p.join != "rn3:net:x" || p.phraseFile != "/phrase/phrase" || p.noUpdate || p.dir != "" || p.network != "" ||
		!slices.Equal(p.agent, []string{"--s3", "--channel", "early"}) {
		t.Fatalf("%+v, %v", p, err)
	}
	p, err = splitPodArgs([]string{"-join=rn3:net:x", "--phrase-file=/p", "--data-dir", "/data", "--network=labnet", "--no-update", "--status-every", "10m", "--s3-credentials=/rn/credentials", "--s3-attach", "velero", "--s3-attach=other"})
	if err != nil || p.join != "rn3:net:x" || p.phraseFile != "/p" || !p.noUpdate || p.dir != "/data" || p.network != "labnet" ||
		!slices.Equal(p.agent, []string{"--status-every", "10m", "--s3-credentials=/rn/credentials", "--s3-attach", "velero", "--s3-attach=other"}) {
		t.Fatalf("%+v, %v", p, err)
	}
	if p, err = splitPodArgs([]string{"--no-update=false"}); err != nil || p.noUpdate || len(p.agent) != 0 {
		t.Fatalf("%+v, %v", p, err)
	}
	for _, bad := range [][]string{{"--join"}, {"--join="}, {"--phrase-file"}, {"--data-dir"}, {"--no-update=perhaps"}, {"--probation"}, {"--probation-peers", "a,b"}} {
		if _, err := splitPodArgs(bad); err == nil {
			t.Errorf("pod %s: no error", strings.Join(bad, " "))
		}
	}
}

// A container's device keeps its own copy of the agent on its volume,
// because an agent updates itself by replacing the file it runs from: the
// image's the first time, the image's again when that is the later one,
// and otherwise the copy as the agent's own updates left it.
func TestAPodRunsTheAgentItKeepsOnItsVolume(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data") // not there yet, as a new volume's directory is not
	own := filepath.Join(d, "bin", "redundanet")
	podImageAt(t, "3.0.80")

	run, err := pod(t, "--data-dir", d, "--s3", "--status-every", "10m")
	if err != nil {
		t.Fatal(err)
	}
	if run.bin != own || !slices.Equal(run.argv, []string{own, "agent", "--data-dir", d, "--s3", "--status-every", "10m"}) {
		t.Fatalf("the first start runs %s as %q", run.bin, run.argv)
	}
	podHolds(t, own, "agent 3.0.80")
	if _, err := os.Stat(own + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a first copy left a version before it: %v", err)
	}
	if !strings.Contains(run.log, "has no identity yet") || !strings.Contains(run.log, "redundanet identity pair") {
		t.Errorf("a device with no identity is not told how it gets one:\n%s", run.log)
	}

	// The agent updated itself, and the container started again from the
	// same image: the device's copy runs, and the image's is not put back.
	if err := os.WriteFile(own, []byte("agent 3.0.85"), 0o755); err != nil {
		t.Fatal(err)
	}
	if run, err = pod(t, "--data-dir", d); err != nil || run.bin != own {
		t.Fatalf("after an update of its own: %s, %v", run.bin, err)
	}
	podHolds(t, own, "agent 3.0.85")

	// A later image takes the copy's place, and the copy stays beside it
	// as the version before, as after an update the agent made.
	podImageAt(t, "3.0.90")
	if run, err = pod(t, "--data-dir", d); err != nil || run.bin != own {
		t.Fatalf("with a later image: %s, %v", run.bin, err)
	}
	podHolds(t, own, "agent 3.0.90")
	podHolds(t, own+".old", "agent 3.0.85")

	// A copy that does not say its version, as one made for another kind
	// of machine does not: the image's takes its place.
	if err := os.WriteFile(own, []byte("for another machine"), 0o755); err != nil {
		t.Fatal(err)
	}
	if run, err = pod(t, "--data-dir", d); err != nil || run.bin != own {
		t.Fatalf("with a copy that does not run: %s, %v", run.bin, err)
	}
	podHolds(t, own, "agent 3.0.90")
	podHolds(t, own+".old", "for another machine")

	// Started from the volume's copy itself, there is nothing to copy.
	podSelf = func() (string, error) { return own, nil }
	podImage = func() string { return "3.0.90" }
	if run, err = pod(t, "--data-dir", d); err != nil || run.bin != own {
		t.Fatalf("started from the volume: %s, %v", run.bin, err)
	}
	podHolds(t, own, "agent 3.0.90")
}

// With --no-update the image's agent runs and nothing is copied, for
// whoever pins the image. A volume whose copy is the later one is
// refused: a device is not put back to an earlier agent without a word.
func TestAPodOfAPinnedImage(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	own := filepath.Join(d, "bin", "redundanet")
	image := podImageAt(t, "3.0.80")

	run, err := pod(t, "--data-dir", d, "--no-update", "--s3")
	if err != nil {
		t.Fatal(err)
	}
	if run.bin != image || !slices.Equal(run.argv, []string{image, "agent", "--data-dir", d, "--no-update", "--s3"}) {
		t.Fatalf("a pinned image runs %s as %q", run.bin, run.argv)
	}
	if _, err := os.Stat(filepath.Dir(own)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a pinned image copied its agent to the volume: %v", err)
	}

	// The volume ran an agent that updated itself, to this image's
	// version or an earlier one: the image's runs.
	for _, had := range []string{"3.0.80", "3.0.79", "3.0.80-rc.1"} {
		if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(own, []byte("agent "+had), 0o755); err != nil {
			t.Fatal(err)
		}
		if run, err = pod(t, "--data-dir", d, "--no-update"); err != nil || run.bin != image {
			t.Fatalf("a volume that ran %s: %s, %v", had, run.bin, err)
		}
		podHolds(t, own, "agent "+had)
	}

	// To a later one: refused, and the error names both versions.
	if err := os.WriteFile(own, []byte("agent 3.0.85"), 0o755); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--no-update")
	if err == nil || run.bin != "" || !strings.Contains(err.Error(), "3.0.85") || !strings.Contains(err.Error(), "3.0.80") {
		t.Fatalf("a volume that ran a later agent than the pinned image's: ran %q, %v", run.bin, err)
	}
	podHolds(t, own, "agent 3.0.85")
	// Without the flag that same volume runs its own copy.
	if run, err = pod(t, "--data-dir", d); err != nil || run.bin != own {
		t.Fatalf("the same volume without --no-update: %s, %v", run.bin, err)
	}
}

// With --phrase-file a device with no identity becomes one more device of
// the member whose phrase the file holds, once. Nothing of the phrase is
// in the log or in an error, and the file is not read again.
func TestAPodTakesItsIdentityFromAPhraseFile(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	podImageAt(t, "3.0.80")
	var seed identity.Seed
	for i := range seed {
		seed[i] = byte(7*i + 3)
	}
	words := seed.Phrase()
	file := filepath.Join(t.TempDir(), "phrase")
	silent := func(when, text string) {
		t.Helper()
		for _, w := range words {
			if strings.Contains(" "+text+" ", " "+w+" ") || strings.Contains(text, "="+w) {
				t.Fatalf("%s: a word of the phrase is in %q", when, text)
			}
		}
	}

	// No identity and a file that is there and is no file: an error, and
	// nothing is started. (One that is not there is waited for:
	// TestAPodWaitsForItsPhraseFile.)
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	run, err := pod(t, "--data-dir", d, "--phrase-file", file)
	if err == nil || run.bin != "" {
		t.Fatalf("a phrase file that does not read: ran %q, %v", run.bin, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	// A phrase that does not check out, and one that is short.
	wrong := append([]string(nil), words...)
	wrong[0], wrong[1] = wrong[1], wrong[0]
	if wrong[0] == wrong[1] {
		t.Fatal("this test's phrase begins with the same word twice")
	}
	for _, bad := range []string{strings.Join(wrong, " "), strings.Join(words[:11], " "), ""} {
		if err := os.WriteFile(file, []byte(bad+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run, err = pod(t, "--data-dir", d, "--phrase-file", file)
		if err == nil || run.bin != "" {
			t.Fatalf("a phrase that is wrong: ran %q, %v", run.bin, err)
		}
		silent("the error of a wrong phrase", err.Error())
		silent("the log of a wrong phrase", run.log)
		if _, err := os.Stat(identityPath(d)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a wrong phrase made an identity: %v", err)
		}
	}

	// The member's phrase, as a Secret holds it: on lines, with space around.
	if err := os.WriteFile(file, []byte("\n  "+strings.Join(words[:6], " ")+"\n"+strings.Join(words[6:], "\t")+" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run, err = pod(t, "--data-dir", d, "--phrase-file", file, "--s3")
	if err != nil || run.bin == "" {
		t.Fatalf("with the member's phrase: %v\n%s", err, run.log)
	}
	silent("the log", run.log)
	network := defaultNetwork()
	st, err := identity.Load(identityPath(d), network, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := st.Certificate.Certificate
	if st.Member != seed.MemberKey() || c.Network != network || !slices.Equal(c.Roles, []string{identity.RoleClient}) || c.Serial < 2 {
		t.Fatalf("the identity made: member %s, network %q, roles %v, serial %d", st.Member.Short(), c.Network, c.Roles, c.Serial)
	}
	if err := st.Certificate.Verify(); err != nil {
		t.Fatalf("the certificate made: %v", err)
	}
	if !strings.Contains(run.log, identity.DisplayCode(st.Member)) || strings.Contains(run.log, "has no identity yet") {
		t.Errorf("the log of the start that made the identity:\n%s", run.log)
	}
	if slices.Contains(run.argv, "--phrase-file") || slices.Contains(run.argv, file) {
		t.Fatalf("the agent was given the phrase file: %q", run.argv)
	}

	// The next start has its identity: the file is not read, and may be
	// gone; the device is the same one.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if run, err = pod(t, "--data-dir", d, "--phrase-file", file); err != nil || run.bin == "" {
		t.Fatalf("a start with its identity and no phrase file: %v", err)
	}
	again, err := identity.Load(identityPath(d), network, nil)
	if err != nil || again.Certificate.Certificate.Device != c.Device {
		t.Fatalf("the device after a second start: %v", err)
	}
}

// A container whose device has no identity and whose phrase file is not
// there waits, and does not end: ended, it would be started again and
// again. The file comes, as a Secret made later comes into a volume
// that is mounted, and the device is made. Or the device is given its
// identity another way, and the file is not waited for any longer.
func TestAPodWaitsForItsPhraseFile(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	podImageAt(t, "3.0.82")
	every := podPhraseEvery
	podPhraseEvery = 5 * time.Millisecond
	t.Cleanup(func() { podPhraseEvery = every })
	var seed identity.Seed
	for i := range seed {
		seed[i] = byte(5*i + 1)
	}
	file := filepath.Join(t.TempDir(), "phrase")
	const waited = 300 * time.Millisecond
	wrote := make(chan error, 1)
	go func() {
		time.Sleep(waited)
		// Whole at once, as a cluster puts a Secret's file in place.
		tmp := file + ".tmp"
		err := os.WriteFile(tmp, []byte(strings.Join(seed.Phrase(), " ")+"\n"), 0o600)
		if err == nil {
			err = os.Rename(tmp, file)
		}
		wrote <- err
	}()
	start := time.Now()
	run, err := pod(t, "--data-dir", d, "--phrase-file", file, "--s3")
	if werr := <-wrote; werr != nil {
		t.Fatal(werr)
	}
	if err != nil || run.bin == "" {
		t.Fatalf("after the file came: %v\n%s", err, run.log)
	}
	if took := time.Since(start); took < waited {
		t.Fatalf("it went on after %s, before the file was there", took)
	}
	if n := strings.Count(run.log, "the container waits for the file"); n != 1 {
		t.Fatalf("it said that it waits %d times:\n%s", n, run.log)
	}
	for _, w := range seed.Phrase() {
		if strings.Contains(" "+run.log+" ", " "+w+" ") {
			t.Fatalf("a word of the phrase is in the log:\n%s", run.log)
		}
	}
	st, err := identity.Load(identityPath(d), defaultNetwork(), nil)
	if err != nil || st.Member != seed.MemberKey() {
		t.Fatalf("the identity made after the wait: %v", err)
	}

	// Given its identity another way while it waits.
	d2 := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(d2, 0o700); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "never")
	go func() {
		time.Sleep(waited)
		b, err := os.ReadFile(identityPath(d))
		if err == nil {
			err = os.WriteFile(identityPath(d2), b, 0o600)
		}
		wrote <- err
	}()
	lg := slog.New(slog.NewTextHandler(io.Discard, nil))
	made, err := podAwaitPhrase(d2, gone, lg)
	if werr := <-wrote; werr != nil {
		t.Fatal(werr)
	}
	if err != nil || !made {
		t.Fatalf("a device given its identity while it waited: made=%v %v", made, err)
	}
	// A phrase file that is there is not waited for, whatever it holds.
	if made, err := podAwaitPhrase(filepath.Join(t.TempDir(), "none"), file, lg); err != nil || made {
		t.Fatalf("a phrase file that is there: made=%v %v", made, err)
	}
}

// --join is taken once, by a volume that has joined no network. A volume
// that has joined keeps the operator keys it has, whatever the flag says
// at a later start; one that has joined another network is refused.
func TestAPodJoinsItsNetworkOnce(t *testing.T) {
	nowhere := httptest.NewServer(http.NotFoundHandler())
	defer nowhere.Close()
	podImageAt(t, "3.0.80")
	descriptor := func(network string, operator byte) string {
		t.Helper()
		var k identity.Key
		k[0] = operator
		text, err := (&membership.Descriptor{Network: network, Repository: nowhere.URL, Operators: []identity.Key{k}}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	d := filepath.Join(t.TempDir(), "data")
	kept := filepath.Join(d, membership.DescriptorFile)

	run, err := pod(t, "--data-dir", d, "--join", descriptor("labnet", 9))
	if err != nil || run.bin == "" {
		t.Fatalf("a first start with --join: %v\n%s", err, run.log)
	}
	if got := networkOf(d); got != "labnet" {
		t.Fatalf("the volume has joined %q", got)
	}
	// The agent is given the directory, whose network it then means, and
	// not the descriptor.
	if slices.Contains(run.argv, "--join") || slices.Contains(run.argv, "--network") {
		t.Fatalf("the agent's command line: %q", run.argv)
	}
	if !strings.Contains(run.log, "could not be fetched yet") {
		t.Errorf("a member list that could not be fetched is not said:\n%s", run.log)
	}
	first, err := os.ReadFile(kept)
	if err != nil {
		t.Fatal(err)
	}

	// The same network with other operator keys, at a later start: the
	// volume keeps what it has.
	if run, err = pod(t, "--data-dir", d, "--join", descriptor("labnet", 10)); err != nil || run.bin == "" {
		t.Fatalf("a later start with --join: %v", err)
	}
	if now, err := os.ReadFile(kept); err != nil || string(now) != string(first) {
		t.Fatalf("a later start took the descriptor again: %v", err)
	}

	// An identity made by a start that joins is of the network joined.
	var seed identity.Seed
	seed[0] = 1
	file := filepath.Join(t.TempDir(), "phrase")
	if err := os.WriteFile(file, []byte(strings.Join(seed.Phrase(), " ")), 0o600); err != nil {
		t.Fatal(err)
	}
	if run, err = pod(t, "--data-dir", d, "--join", descriptor("labnet", 9), "--phrase-file", file); err != nil || run.bin == "" {
		t.Fatalf("a start that joins and makes its identity: %v", err)
	}
	if st, err := identity.Load(identityPath(d), "labnet", nil); err != nil || st.Certificate.Certificate.Network != "labnet" {
		t.Fatalf("the identity of a device that joined labnet: %v", err)
	}

	// Another network, an invite, and what is neither: refused, and
	// nothing is started.
	for _, bad := range []string{descriptor("othernet", 9), inviteText(t, "labnet", nowhere.URL), "nonsense"} {
		run, err = pod(t, "--data-dir", d, "--join", bad)
		if err == nil || run.bin != "" {
			t.Errorf("--join %.20s on a volume that joined labnet: ran %q, %v", bad, run.bin, err)
		}
	}
	if now, err := os.ReadFile(kept); err != nil || string(now) != string(first) {
		t.Fatalf("a refused --join changed the descriptor: %v", err)
	}
	if run, err = pod(t, "--data-dir", t.TempDir(), "--join", inviteText(t, "labnet", nowhere.URL)); err == nil || run.bin != "" {
		t.Errorf("an invite on a new volume: ran %q, %v", run.bin, err)
	}
}

// An empty image has no place for temporary files: the agent is given a
// directory of the device's volume, emptied of what an earlier run left.
// A container that has such a place keeps it.
func TestAPodWithNoPlaceForTemporaryFiles(t *testing.T) {
	d := filepath.Join(t.TempDir(), "data")
	tmp := filepath.Join(d, "tmp")
	podImageAt(t, "3.0.80")
	t.Setenv("TMPDIR", os.TempDir())

	run, err := pod(t, "--data-dir", d)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(run.env, "TMPDIR="+os.TempDir()) {
		t.Fatalf("a container that has a place for temporary files was given another")
	}
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a directory was made on the volume all the same: %v", err)
	}

	podTempOK = func() bool { return false }
	if err := os.MkdirAll(filepath.Join(tmp, "left"), 0o700); err != nil {
		t.Fatal(err)
	}
	if run, err = pod(t, "--data-dir", d); err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, kv := range run.env {
		if strings.HasPrefix(kv, "TMPDIR=") {
			named = append(named, kv)
		}
	}
	if !slices.Equal(named, []string{"TMPDIR=" + tmp}) {
		t.Fatalf("the agent's place for temporary files: %q", named)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Fatalf("the directory as the agent finds it: %v %v", left, err)
	}
}
