package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// The operator commands of the RFC: an offline key, `manifest sign` after a
// merge and `manifest cosign` for each further operator a network asks
// for, `manifest verify` for anyone, and `validate` for CI and humans.
func runOperator(args []string) error {
	if len(args) == 0 || args[0] != "init" {
		return errors.New("operator: the subcommand is init")
	}
	fs := flag.NewFlagSet("operator init", flag.ContinueOnError)
	path := fs.String("key", "operator.key", "where to write the key; keep it offline")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	k, err := manifest.NewOperatorKey()
	if err != nil {
		return err
	}
	if err := k.Save(*path); err != nil {
		return err
	}
	fmt.Printf("operator key written to %s\n", *path)
	fmt.Printf("public key, for the manifest's operators list: %s\n", k.Public())
	return nil
}

func runManifest(args []string) error {
	if len(args) == 0 {
		return errors.New("manifest: a subcommand is needed: sign, cosign, verify")
	}
	switch args[0] {
	case "sign":
		return manifestSign(args[1:], os.Stdout)
	case "cosign":
		return manifestCosign(args[1:], os.Stdout)
	case "verify":
		return manifestVerify(args[1:], os.Stdout)
	}
	return fmt.Errorf("manifest: unknown subcommand %q", args[0])
}

// statusTooFew is the exit status of `manifest verify` for a signature
// file whose signatures are good and fewer than the network asks for: the
// one outcome that another operator's signature mends, which a script
// that collects signatures tells from every other failure by it.
const statusTooFew = 3

// exitError ends a command with a status of its own.
type exitError struct {
	err    error
	status int
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// baseManifest reads the manifest in force, the one a new revision is
// counted against: its operators and its quorum are what the revision's
// signatures must satisfy.
func baseManifest(path string, next *manifest.Manifest) (*manifest.Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	base, err := manifest.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("--base: %w", err)
	}
	if base.Network.Name != next.Network.Name {
		return nil, fmt.Errorf("--base is the manifest of %q, not of %q", base.Network.Name, next.Network.Name)
	}
	if base.Revision >= next.Revision {
		return nil, fmt.Errorf("--base is revision %d, which is not before the manifest's revision %d: give the manifest in force, the one this revision replaces", base.Revision, next.Revision)
	}
	return base, nil
}

// operatorOf refuses a key that the manifest in force does not list: its
// signature would be made and never counted.
func operatorOf(base *manifest.Manifest, k *manifest.OperatorKey) error {
	for _, o := range base.Operators {
		if o.Key == k.Public() {
			return nil
		}
	}
	return fmt.Errorf("the key %s is not an operator of revision %d, the manifest in force: its signature would not count", k.Public().Short(), base.Revision)
}

// operatorNames names keys as a manifest lists them, and by the start of
// the key where it does not.
func operatorNames(m *manifest.Manifest, keys []identity.Key) string {
	names := make([]string, 0, len(keys))
	for _, k := range keys {
		name := k.Short()
		if m != nil {
			for _, o := range m.Operators {
				if o.Key == k {
					name = o.Name
				}
			}
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

type signFlags struct {
	fs                       *flag.FlagSet
	key, manifest, sig, base *string
}

func newSignFlags(name, sigUsage string) signFlags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	return signFlags{
		fs:       fs,
		key:      fs.String("key", "operator.key", "operator key file"),
		manifest: fs.String("manifest", "manifests/manifest.yaml", "manifest file"),
		sig:      fs.String(sigUsage, "", "signature file (default: manifest.sig beside the manifest)"),
		base:     fs.String("base", "", "the manifest in force, which this revision replaces: refuse a key it does not list as an operator"),
	}
}

// load reads what both signing commands need: the key, the manifest's
// bytes, and where the signature file is.
func (f signFlags) load() (k *manifest.OperatorKey, data []byte, sigPath string, err error) {
	if k, err = manifest.LoadOperatorKey(*f.key); err != nil {
		return nil, nil, "", err
	}
	if data, err = os.ReadFile(*f.manifest); err != nil {
		return nil, nil, "", err
	}
	sigPath = *f.sig
	if sigPath == "" {
		sigPath = filepath.Join(filepath.Dir(*f.manifest), "manifest.sig")
	}
	if *f.base != "" {
		m, err := manifest.Parse(data)
		if err != nil {
			return nil, nil, "", err
		}
		base, err := baseManifest(*f.base, m)
		if err != nil {
			return nil, nil, "", err
		}
		if err := operatorOf(base, k); err != nil {
			return nil, nil, "", err
		}
	}
	return k, data, sigPath, nil
}

// manifestSign makes the first signature of a manifest and writes the
// signature file anew. It does not write over the signatures other
// operators gave this very manifest: that is what cosign is for.
func manifestSign(args []string, out io.Writer) error {
	f := newSignFlags("manifest sign", "out")
	if err := f.fs.Parse(args); err != nil {
		return err
	}
	k, data, sigPath, err := f.load()
	if err != nil {
		return err
	}
	sig, err := manifest.Sign(k, data, time.Now())
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(sigPath); err == nil {
		if have, err := manifest.ParseSignature(old); err == nil && have.SHA256 == sig.SHA256 && have.Revision == sig.Revision {
			others := 0
			if signers, err := have.Signers(); err == nil {
				for _, s := range signers {
					if s != k.Public() {
						others++
					}
				}
			}
			if others > 0 {
				return fmt.Errorf("%s already carries signatures of this manifest by other operators (%d), and signing anew would drop them: add yours with `manifest cosign`", sigPath, others)
			}
		}
	}
	enc, err := sig.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile(sigPath, enc, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "signed %s revision %d as operator %s; signature written to %s\n", sig.Network, sig.Revision, k.Public().Short(), sigPath)
	return nil
}

// manifestCosign adds this operator's signature to the file another
// operator started for this manifest.
func manifestCosign(args []string, out io.Writer) error {
	f := newSignFlags("manifest cosign", "sig")
	if err := f.fs.Parse(args); err != nil {
		return err
	}
	k, data, sigPath, err := f.load()
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(sigPath)
	if err != nil {
		return fmt.Errorf("%w: the first signature of a manifest is made with `manifest sign`", err)
	}
	sig, err := manifest.ParseSignature(raw)
	if err != nil {
		return err
	}
	added, err := sig.Cosign(k, data, time.Now())
	if err != nil {
		return err
	}
	if !added {
		fmt.Fprintf(out, "operator %s has signed %s revision %d already; nothing added\n", k.Public().Short(), sig.Network, sig.Revision)
		return nil
	}
	enc, err := sig.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile(sigPath, enc, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "added the signature of operator %s to %s revision %d, which now carries %d; written to %s\n", k.Public().Short(), sig.Network, sig.Revision, 1+len(sig.Cosignatures), sigPath)
	return nil
}

// manifestVerify checks a signature file against a manifest and against
// whom the caller trusts. With --base that is the manifest in force: its
// operators and its quorum, which is what every device asks of the
// revision. With --trust it is the keys given, and --quorum of them.
// With neither it is one of the operators the manifest lists itself,
// which proves only that the file is consistent.
func manifestVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("manifest verify", flag.ContinueOnError)
	mPath := fs.String("manifest", "manifests/manifest.yaml", "manifest file")
	sPath := fs.String("sig", "", "signature file (default: manifest.sig beside the manifest)")
	trust := fs.String("trust", "", "comma-separated operator keys to trust (default: the manifest's own operators list, which only proves self-consistency)")
	quorum := fs.Int("quorum", 1, "with --trust: how many of those keys must have signed")
	basePath := fs.String("base", "", "the manifest in force, which this revision replaces: count the signatures against its operators and its quorum, as a device does")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *basePath != "" && *trust != "" {
		return errors.New("--base and --trust are two ways to say whom to trust: give one")
	}
	if *quorum < 1 {
		return errors.New("--quorum is at least 1")
	}
	data, err := os.ReadFile(*mPath)
	if err != nil {
		return err
	}
	if *sPath == "" {
		*sPath = filepath.Join(filepath.Dir(*mPath), "manifest.sig")
	}
	sigData, err := os.ReadFile(*sPath)
	if err != nil {
		return err
	}
	sig, err := manifest.ParseSignature(sigData)
	if err != nil {
		return err
	}
	var trusted manifest.Trust
	var names *manifest.Manifest // who is called what
	switch {
	case *basePath != "":
		next, err := manifest.Parse(data)
		if err != nil {
			return err
		}
		base, err := baseManifest(*basePath, next)
		if err != nil {
			return err
		}
		trusted, names = base.Trust(), base
	case *trust != "":
		trusted.Quorum = *quorum
		for _, s := range strings.Split(*trust, ",") {
			k, err := identity.ParseKey(s)
			if err != nil {
				return err
			}
			trusted.Keys = append(trusted.Keys, k)
		}
	default:
		own, err := manifest.Parse(data)
		if err != nil {
			return err
		}
		trusted, names = own.OwnTrust(), own
		fmt.Fprintln(os.Stderr, "note: trusting the operators listed in the manifest itself; pass --base or --trust to check against the keys in force")
	}
	m, err := sig.Verify(data, trusted)
	var few *manifest.QuorumError
	if errors.As(err, &few) {
		var missing []identity.Key
		for _, k := range trusted.Keys {
			signed := false
			for _, s := range few.Signed {
				signed = signed || s == k
			}
			if !signed {
				missing = append(missing, k)
			}
		}
		fmt.Fprintf(out, "%s revision %d: %d of the %d signatures the network asks for; signed: %s; not yet: %s\n", sig.Network, sig.Revision, len(few.Signed), few.Need, operatorNames(names, few.Signed), operatorNames(names, missing))
		return &exitError{err: err, status: statusTooFew}
	}
	if err != nil {
		return err
	}
	signed, err := sig.SignedBy(trusted)
	if err != nil {
		return err
	}
	fr := sig.Freshness(m, 0, time.Now())
	if len(signed) == 1 && trusted.Need() == 1 {
		fmt.Fprintf(out, "ok: %s revision %d, signed %s by operator %s, age %s", m.Network.Name, m.Revision, sig.IssuedAt.Format(time.RFC3339), signed[0].String()[:8], fr.Age.Round(time.Hour))
	} else {
		fmt.Fprintf(out, "ok: %s revision %d, signed %s by %d operators (%s) where the network asks for %d, age %s", m.Network.Name, m.Revision, sig.IssuedAt.Format(time.RFC3339), len(signed), operatorNames(names, signed), trusted.Need(), fr.Age.Round(time.Hour))
	}
	if fr.Expired {
		fmt.Fprintf(out, " (past signature_max_age_days=%d: nodes admit nobody new until it is re-signed)", m.Network.SignatureMaxAgeDays)
	}
	fmt.Fprintln(out)
	return nil
}

func runValidate(args []string) error {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	mPath := fs.String("manifest", "manifests/manifest.yaml", "manifest file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := os.ReadFile(*mPath)
	if err != nil {
		return err
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return err
	}
	ps := m.Validate()
	for _, p := range ps {
		fmt.Println(p)
	}
	if errs := ps.Errors(); len(errs) > 0 {
		return fmt.Errorf("%d blocking problems", len(errs))
	}
	fmt.Printf("ok: %s revision %d, %d-of-%d, %d operators, %d hubs, %d members, %d storage devices\n",
		m.Network.Name, m.Revision, m.Network.Encoding.K, m.Network.Encoding.N, len(m.Operators), len(m.Hubs), len(m.Members), len(m.Storage))
	for _, mem := range m.Members {
		fmt.Printf("  %-20s contributes %6d GB  allocation %6d GB  %s\n", mem.Name, mem.ContributionGB, m.Allocation(mem.Name), mem.Status)
	}
	return nil
}
