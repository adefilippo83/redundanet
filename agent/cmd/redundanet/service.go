package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/release"
	"github.com/adefilippo83/redundanet/agent/internal/service"
	"github.com/adefilippo83/redundanet/agent/internal/update"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// ---- service install | uninstall | status ----

func runService(args []string) error {
	if len(args) == 0 {
		return errors.New("service: a subcommand is needed: install, uninstall, status")
	}
	fs := flag.NewFlagSet("service "+args[0], flag.ContinueOnError)
	dir, network := commonFlags(fs)
	channel := fs.String("channel", release.ChannelStable, "install: release channel for self-update: stable or early")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	switch args[0] {
	case "install":
		if *network == "" {
			return errors.New("--network is required")
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		d, err := dataDir(*dir)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		spec, err := agentSpec(exe, d, *network, *channel)
		if err != nil {
			return err
		}
		// A service that is installed and stops at logout (Linux, lingering
		// refused) is said as installed, and the command still fails: the
		// service it promises runs with nobody logged in.
		path, err := serviceInstall(spec)
		var linger *service.LingerError
		if err != nil && !errors.As(err, &linger) {
			return err
		}
		fmt.Printf("service installed: %s\nruns: %s %s\n", path, spec.Executable, strings.Join(spec.Args, " "))
		if spec.Executable != exe {
			fmt.Println("through a launcher that never changes, so what macOS lets it read survives the agent's updates; macOS asks once more for the launcher, then not again")
		}
		if linger != nil {
			return linger
		}
		return nil
	case "uninstall":
		if err := service.Uninstall(""); err != nil {
			return err
		}
		fmt.Println("service removed")
		return nil
	case "status":
		b, _ := json.MarshalIndent(serviceStatus(), "", "  ")
		fmt.Println(string(b))
		return nil
	}
	return fmt.Errorf("service: unknown subcommand %q", args[0])
}

// agentSpec is the service definition for this device's agent. On macOS
// launchd starts the launcher, a copy of this binary that never changes,
// which runs the agent as its child (launch.go): the permissions macOS
// keys to a program's identity then survive the agent's self-updates.
// Elsewhere the service runs the binary itself. An existing launcher is
// kept, whatever version it is: replacing it is what would cost a prompt.
func agentSpec(exe, d, network, channel string) (service.Spec, error) {
	args := []string{"agent", "--network", network, "--data-dir", d}
	if channel != release.ChannelStable {
		args = append(args, "--channel", channel)
	}
	if runtime.GOOS != "darwin" {
		return service.Spec{Executable: exe, Args: args, DataDir: d}, nil
	}
	launcher := filepath.Join(d, "launcher", "redundanet")
	if _, err := os.Stat(launcher); err != nil {
		if err := copyExecutable(exe, launcher); err != nil {
			return service.Spec{}, fmt.Errorf("the launcher: %w", err)
		}
	}
	return service.Spec{Executable: launcher, Args: append([]string{"launch", "--", exe}, args...), DataDir: d}, nil
}

// copyExecutable copies a program byte for byte, signature included, and
// renames it into place.
func copyExecutable(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// ---- release keygen | sign: the maintainer's side of self-update ----

func runRelease(args []string) error {
	if len(args) == 0 {
		return errors.New("release: a subcommand is needed: keygen, add, sign, cosign, verify")
	}
	switch args[0] {
	case "keygen":
		fs := flag.NewFlagSet("release keygen", flag.ContinueOnError)
		path := fs.String("key", "release.key", "where to write the key; keep it offline, CI never holds it")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		k, err := release.NewKey()
		if err != nil {
			return err
		}
		if err := k.Save(*path); err != nil {
			return err
		}
		fmt.Printf("release key written to %s\n", *path)
		fmt.Printf("public key, to write into agent/internal/version (ReleaseKeys): %s\n", k.Public())
		return nil
	case "add":
		// No key here: CI and the maintainer's script both use it to put a
		// release's fragment into the index before anyone signs.
		fs := flag.NewFlagSet("release add", flag.ContinueOnError)
		idxPath := fs.String("index", "releases/index.yaml", "release index file, rewritten in place")
		fragPath := fs.String("fragment", "", "the release's index-fragment.yaml")
		assets := fs.String("assets", "", "a directory with the release's archives as downloaded, checked against the fragment")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *fragPath == "" {
			return errors.New("usage: release add --fragment index-fragment.yaml [--assets DIR] [--index releases/index.yaml]")
		}
		index, err := os.ReadFile(*idxPath)
		if err != nil {
			return err
		}
		fragment, err := os.ReadFile(*fragPath)
		if err != nil {
			return err
		}
		out, rel, err := release.AddFragment(index, fragment)
		if err != nil {
			return err
		}
		if *assets != "" {
			if err := rel.CheckAssets(*assets); err != nil {
				return fmt.Errorf("the archives do not match the fragment: %w", err)
			}
		}
		if err := os.WriteFile(*idxPath, out, 0o644); err != nil {
			return err
		}
		idx, _ := release.Parse(out)
		checked := "not checked against archives"
		if *assets != "" {
			checked = fmt.Sprintf("%d archives checked by sha256 and size", len(rel.Assets))
		}
		fmt.Printf("added %s (%s channel, %s) as revision %d of %s; unsigned until `release sign`\n", rel.Version, rel.Channel, checked, idx.Revision, *idxPath)
		return nil
	case "sign":
		fs := flag.NewFlagSet("release sign", flag.ContinueOnError)
		keyPath := fs.String("key", "release.key", "release key file")
		idxPath := fs.String("index", "releases/index.yaml", "release index file")
		counted := fs.Bool("counted", false, "refuse a key that is not a release key of this build, whose signature would not count")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		k, err := release.LoadKey(*keyPath)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(*idxPath)
		if err != nil {
			return err
		}
		if *counted {
			if err := countsHere(k, data); err != nil {
				return err
			}
		}
		sig, err := release.Sign(k, data, time.Now())
		if err != nil {
			return err
		}
		out := strings.TrimSuffix(*idxPath, filepath.Ext(*idxPath)) + ".sig"
		// A signature file of this very index that other release keys
		// signed is theirs: this key's signature is added to it with
		// `release cosign`, not written over it.
		if others := otherSigners(out, sig.SHA256, k.Public()); others > 0 {
			return fmt.Errorf("%s already carries signatures of this index by other release keys (%d): add yours with `redundanet release cosign`", out, others)
		}
		enc, err := sig.Encode()
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, enc, 0o644); err != nil {
			return err
		}
		fmt.Printf("signed release index revision %d as %s; signature written to %s\n", sig.Revision, k.Public().Short(), out)
		return nil
	case "cosign":
		fs := flag.NewFlagSet("release cosign", flag.ContinueOnError)
		keyPath := fs.String("key", "release.key", "release key file")
		idxPath := fs.String("index", "releases/index.yaml", "release index file")
		sigPath := fs.String("sig", "", "the signature file another release key started (default: the index's, with .sig)")
		counted := fs.Bool("counted", false, "refuse a key that is not a release key of this build, whose signature would not count")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *sigPath == "" {
			*sigPath = strings.TrimSuffix(*idxPath, filepath.Ext(*idxPath)) + ".sig"
		}
		k, err := release.LoadKey(*keyPath)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(*idxPath)
		if err != nil {
			return err
		}
		if *counted {
			if err := countsHere(k, data); err != nil {
				return err
			}
		}
		raw, err := os.ReadFile(*sigPath)
		if err != nil {
			return fmt.Errorf("%w: the first signature is made with `redundanet release sign`", err)
		}
		sig, err := release.ParseSignature(raw)
		if err != nil {
			return err
		}
		added, err := sig.Cosign(k, data, time.Now())
		if err != nil {
			return err
		}
		signers, _ := sig.Signers()
		if !added {
			fmt.Printf("release index revision %d already carries the signature of %s; nothing added\n", sig.Revision, k.Public().Short())
			return nil
		}
		enc, err := sig.Encode()
		if err != nil {
			return err
		}
		if err := os.WriteFile(*sigPath, enc, 0o644); err != nil {
			return err
		}
		fmt.Printf("added the signature of %s to release index revision %d, which now carries %d; written to %s\n", k.Public().Short(), sig.Revision, len(signers), *sigPath)
		return nil
	case "verify":
		fs := flag.NewFlagSet("release verify", flag.ContinueOnError)
		idxPath := fs.String("index", "releases/index.yaml", "release index file")
		sigPath := fs.String("sig", "", "its signature file (default: the index's, with .sig)")
		trustKeys := fs.String("trust", "", "release keys to count against, with commas between them, in place of the ones this build carries")
		quorum := fs.Int("quorum", 0, "with --trust: how many of them must have signed; 1 when not given")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *sigPath == "" {
			*sigPath = strings.TrimSuffix(*idxPath, filepath.Ext(*idxPath)) + ".sig"
		}
		trust, err := releaseTrust()
		whose := "this build asks for"
		if *trustKeys != "" {
			trust, err = release.Trust{Quorum: max(*quorum, 1)}, nil
			for _, text := range strings.Split(*trustKeys, ",") {
				k, perr := identity.ParseKey(strings.TrimSpace(text))
				if perr != nil {
					return fmt.Errorf("--trust: %w", perr)
				}
				trust.Keys = append(trust.Keys, k)
			}
			if cerr := trust.Check(); cerr != nil {
				return fmt.Errorf("--trust: %w", cerr)
			}
			whose = "asked for"
		} else if *quorum != 0 {
			return errors.New("--quorum goes with --trust")
		}
		if err != nil {
			return err
		}
		if trust.None() {
			return errors.New("this build carries no release key: name the keys with --trust")
		}
		data, err := os.ReadFile(*idxPath)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(*sigPath)
		if err != nil {
			return err
		}
		sig, err := release.ParseSignature(raw)
		if err != nil {
			return err
		}
		short := func(keys []identity.Key) string {
			if len(keys) == 0 {
				return "nobody"
			}
			out := make([]string, len(keys))
			for i, k := range keys {
				out[i] = k.Short()
			}
			return strings.Join(out, ", ")
		}
		idx, signed, err := sig.VerifyTrust(data, trust, time.Now())
		var few *release.QuorumError
		if errors.As(err, &few) {
			var missing []identity.Key
			for _, k := range trust.Keys {
				if !slices.Contains(few.Signed, k) {
					missing = append(missing, k)
				}
			}
			fmt.Printf("release index revision %d: %d of the %d signatures %s; signed: %s; not yet: %s\n", few.Revision, len(few.Signed), few.Need, whose, short(few.Signed), short(missing))
			return &exitError{err: err, status: statusTooFew}
		}
		if err != nil {
			return err
		}
		if trust.Need() > 1 {
			fmt.Printf("release index revision %d, %d releases: signed %s by %d release keys (%s) where %d are %s\n", idx.Revision, len(idx.Releases), sig.IssuedAt.Format(time.RFC3339), len(signed), short(signed), trust.Need(), whose)
			return nil
		}
		fmt.Printf("release index revision %d, %d releases: signed %s by the release key %s\n", idx.Revision, len(idx.Releases), sig.IssuedAt.Format(time.RFC3339), short(signed))
		return nil
	}
	return fmt.Errorf("release: unknown subcommand %q", args[0])
}

// countsHere says whether a key is one whose signature this build counts
// on the index given: one of the release keys in its source, or for a
// build with one key the key its rotation chain ends at.
func countsHere(k *release.Key, index []byte) error {
	trust, err := releaseTrust()
	if err != nil {
		return err
	}
	if trust.None() {
		return errors.New("--counted: this build carries no release key")
	}
	idx, err := release.Parse(index)
	if err != nil {
		return err
	}
	keys, err := trust.Counted(idx, time.Now())
	if err != nil {
		return err
	}
	if !slices.Contains(keys, k.Public()) {
		return fmt.Errorf("the key %s is not a release key of this build: its signature would not count", k.Public().Short())
	}
	return nil
}

// otherSigners is how many keys other than own signed the signature file
// at path, when that file is of the index with this hash; none when the
// file is not there, does not read, or is of another index.
func otherSigners(path, sha string, own identity.Key) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	sig, err := release.ParseSignature(raw)
	if err != nil || sig.SHA256 != sha {
		return 0
	}
	signers, err := sig.Signers()
	if err != nil {
		return 0
	}
	others := 0
	for _, k := range signers {
		if k != own {
			others++
		}
	}
	return others
}

// releaseTrust is the release keys this build carries and its quorum, as
// agent/internal/version has them: none when the list is empty, which is
// a build that never updates itself.
func releaseTrust() (release.Trust, error) {
	return trustFrom(version.ReleaseKeys, version.ReleaseQuorum)
}

// trustFrom reads release keys and a quorum as source writes them. Keys
// that do not read, or a quorum that the keys cannot meet, are an error:
// such a build must not go on with some other rule than the one written.
func trustFrom(keys []string, quorum int) (release.Trust, error) {
	var trust release.Trust
	for _, text := range keys {
		k, err := identity.ParseKey(text)
		if err != nil {
			return release.Trust{}, fmt.Errorf("embedded release key: %w", err)
		}
		trust.Keys = append(trust.Keys, k)
	}
	if trust.None() {
		return trust, nil
	}
	trust.Quorum = quorum
	if err := trust.Check(); err != nil {
		return release.Trust{}, fmt.Errorf("embedded release keys: %w", err)
	}
	return trust, nil
}

// ---- update check | apply | status ----

func newUpdater(dir, channel string, probation func(context.Context, string) error, handover func(bool), retryAfter ...time.Duration) (*update.Updater, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return nil, err
	}
	trust, err := releaseTrust()
	if err != nil {
		return nil, err
	}
	return update.New(update.Config{DataDir: dir, Version: version.Version, Trust: trust, IndexURL: version.ReleaseIndexURL,
		Channel: channel, Exe: exe, Probation: probation, Handover: handover, RetryAfter: retryAfter}), nil
}

func runUpdate(args []string) error {
	if len(args) == 0 {
		return errors.New("update: a subcommand is needed: check, apply, status, retry VERSION")
	}
	fs := flag.NewFlagSet("update "+args[0], flag.ContinueOnError)
	dir, _ := commonFlags(fs)
	channel := fs.String("channel", release.ChannelStable, "stable or early")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	d, err := dataDir(*dir)
	if err != nil {
		return err
	}
	// From the CLI the probation is the simplest one: the candidate must
	// run and report a version. The agent's own updater runs the real one.
	u, err := newUpdater(d, *channel, probeVersion, nil)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	switch args[0] {
	case "status":
		b, _ := json.MarshalIndent(u.Status(), "", "  ")
		fmt.Println(string(b))
		return nil
	case "check":
		rel, err := u.Check(ctx)
		if err != nil {
			return err
		}
		if rel == nil {
			fmt.Printf("running %s, nothing newer on the %s channel\n", version.Version, *channel)
			return nil
		}
		fmt.Printf("running %s, available %s (%s)\n", version.Version, rel.Version, rel.Channel)
		return nil
	case "channel":
		if fs.NArg() != 1 {
			return errors.New("update channel needs stable or early")
		}
		if err := u.SetChannel(fs.Arg(0)); err != nil {
			return err
		}
		fmt.Printf("channel %s, chosen on this device; the running agent uses it at its next check\n", fs.Arg(0))
		return nil
	case "retry":
		if fs.NArg() != 1 {
			return errors.New("update retry needs the version that failed probation")
		}
		if err := u.Retry(fs.Arg(0)); err != nil {
			return err
		}
		fmt.Printf("%s may be installed again at the next check\n", fs.Arg(0))
		return nil
	case "apply":
		rel, err := u.Check(ctx)
		if err != nil {
			return err
		}
		if rel == nil {
			fmt.Println("nothing to apply")
			return nil
		}
		err = u.Apply(ctx, rel)
		if errors.Is(err, update.ErrRestart) {
			fmt.Printf("installed %s; restart the agent (or the service) to run it\n", rel.Version)
			return nil
		}
		return err
	}
	return fmt.Errorf("update: unknown subcommand %q", args[0])
}

// probeVersion is the CLI's probation: the candidate starts and names itself.
func probeVersion(ctx context.Context, exe string) error {
	// Either failure speaks against the binary, so the version waits for
	// `update retry`.
	out, err := exec.CommandContext(ctx, exe, "version").Output()
	if err != nil {
		return fmt.Errorf("%w: %v", update.ErrCandidateExited, err)
	}
	if !strings.HasPrefix(string(out), "redundanet ") {
		return fmt.Errorf("%w: unexpected output %q", update.ErrCandidateExited, strings.TrimSpace(string(out)))
	}
	return nil
}

// probeAgent is the agent's probation: the candidate runs as the agent with
// --probation and must report, within the deadline, that it reached the
// hubs and the peers the running agent had.
func probeAgent(ctx context.Context, exe string, args []string) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		// A binary that does not start speaks against the binary too.
		return fmt.Errorf("%w: %v", update.ErrCandidateExited, err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == probationOK {
			return nil
		}
	}
	if ctx.Err() != nil {
		return errors.New("the candidate did not report healthy in time")
	}
	return update.ErrCandidateExited
}

const probationOK = "PROBATION OK"
