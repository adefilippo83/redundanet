// Package release is the signed release index of RFC 0001: what an agent
// consults to learn that a newer binary exists, where to fetch it and what
// its hash must be. The index is signed by the release key, whose public
// half is embedded in the binary and rotates only through its own chain;
// neither the manifest nor an operator key can name a release.
package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/semver"
)

// Channels.
const (
	ChannelStable = "stable"
	ChannelEarly  = "early"
)

const (
	domainIndex    = "release-index"
	domainRotation = "release-key-rotation"
	keyPEMType     = "REDUNDANET RELEASE KEY"
)

// Index is `releases/index.yaml`.
type Index struct {
	Revision  uint64     `yaml:"revision"`
	Releases  []Release  `yaml:"releases"`
	Rotations []Rotation `yaml:"rotations,omitempty"`
}

// Release is one published version.
type Release struct {
	Version   string           `yaml:"version"`
	Channel   string           `yaml:"channel"`
	Withdrawn bool             `yaml:"withdrawn,omitempty"`
	Notes     string           `yaml:"notes,omitempty"`
	Assets    map[string]Asset `yaml:"assets"` // keyed by os/arch
}

// Asset is one downloadable archive.
type Asset struct {
	URL    string `yaml:"url"`
	SHA256 string `yaml:"sha256"`
	Size   int64  `yaml:"size"`
}

// Rotation hands the release key to a successor, signed by the key it
// retires. Verification walks the chain from the embedded key.
type Rotation struct {
	NewKey    identity.Key `yaml:"new_key" cbor:"new_key"`
	ValidFrom time.Time    `yaml:"valid_from" cbor:"valid_from"`
	Signature string       `yaml:"signature" cbor:"-"` // base64, by the previous key
}

type rotationBody struct {
	NewKey    identity.Key `cbor:"new_key"`
	ValidFrom time.Time    `cbor:"valid_from"`
}

// Key is the release signing key, kept offline.
type Key struct {
	priv ed25519.PrivateKey
}

// NewKey draws a key.
func NewKey() (*Key, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &Key{priv: priv}, nil
}

// Public is the half embedded in binaries.
func (k *Key) Public() identity.Key { return identity.KeyOf(k.priv.Public().(ed25519.PublicKey)) }

// Save writes the key as a PEM file readable only by its owner.
func (k *Key) Save(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s exists", path)
	}
	return os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: keyPEMType, Bytes: k.priv.Seed()}), 0o600)
}

// LoadKey reads a key saved by Save.
func LoadKey(path string) (*Key, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != keyPEMType || len(block.Bytes) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a release key", path)
	}
	return &Key{priv: ed25519.NewKeyFromSeed(block.Bytes)}, nil
}

// SignRotation makes the record that hands this key over to next.
func (k *Key) SignRotation(next identity.Key, validFrom time.Time) (Rotation, error) {
	r := Rotation{NewKey: next, ValidFrom: validFrom.UTC().Truncate(time.Second)}
	body, err := identity.Marshal(rotationBody{NewKey: r.NewKey, ValidFrom: r.ValidFrom})
	if err != nil {
		return r, err
	}
	r.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, domainMessage(domainRotation, body)))
	return r, nil
}

func domainMessage(domain string, body []byte) []byte {
	return append([]byte("redundanet/3/"+domain+"\x00"), body...)
}

// Signature is `releases/index.sig`. The first signature is in Signer and
// Signature, where the one signature always was; those of the release
// keys that signed after it are under Cosignatures. Every one of them is
// over the same record: the revision, the time and the hash. A file with
// one signature is byte for byte what it was before there could be more.
type Signature struct {
	Revision     uint64        `yaml:"revision" cbor:"revision"`
	IssuedAt     time.Time     `yaml:"issued_at" cbor:"issued_at"`
	SHA256       string        `yaml:"sha256" cbor:"sha256"`
	Signer       string        `yaml:"signer" cbor:"-"`
	Signature    string        `yaml:"signature" cbor:"-"`
	Cosignatures []Cosignature `yaml:"cosignatures,omitempty" cbor:"-"`
}

// Cosignature is one more release key's signature over the same record.
type Cosignature struct {
	Signer    string `yaml:"signer"`
	Signature string `yaml:"signature"`
}

// Trust is whom a build believes for what it installs: the release keys
// written in its source and how many of them must have signed an index.
// It is the build's own, never the index's: nothing an index says changes
// which keys the build that reads it counts, or how many.
type Trust struct {
	Keys   []identity.Key
	Quorum int
}

// Need is the number of signatures asked for: at least one.
func (t Trust) Need() int {
	if t.Quorum < 1 {
		return 1
	}
	return t.Quorum
}

// None says the build carries no release key, and installs nothing.
func (t Trust) None() bool { return len(t.Keys) == 0 }

// Check says whether a trust can be met at all: keys that differ from
// each other, and a quorum from one to their number.
func (t Trust) Check() error {
	seen := map[identity.Key]bool{}
	for _, k := range t.Keys {
		if k.IsZero() {
			return errors.New("a release key is empty")
		}
		if seen[k] {
			return fmt.Errorf("the release key %s is listed twice", k.Short())
		}
		seen[k] = true
	}
	if len(t.Keys) > 0 && (t.Quorum < 1 || t.Quorum > len(t.Keys)) {
		return fmt.Errorf("the release quorum is %d with %d release keys: it is from 1 to their number", t.Quorum, len(t.Keys))
	}
	return nil
}

// Counted is the keys whose signatures count for a build with this trust
// that reads idx at now. A build with one key follows that key's rotation
// records in the index, each signed by the key it retires: the key that
// counts is the one the chain ends at. A build with several has no chain:
// the keys that count are the ones it carries, whatever the index says.
func (t Trust) Counted(idx *Index, now time.Time) ([]identity.Key, error) {
	if len(t.Keys) != 1 {
		return append([]identity.Key(nil), t.Keys...), nil
	}
	current := t.Keys[0]
	for i, r := range idx.Rotations {
		if r.ValidFrom.After(now) {
			break
		}
		body, err := identity.Marshal(rotationBody{NewKey: r.NewKey, ValidFrom: r.ValidFrom.UTC().Truncate(time.Second)})
		if err != nil {
			return nil, err
		}
		sig, err := base64.StdEncoding.DecodeString(r.Signature)
		if err != nil {
			return nil, fmt.Errorf("rotations[%d]: %w", i, err)
		}
		if !ed25519.Verify(current.Public(), domainMessage(domainRotation, body), sig) {
			return nil, fmt.Errorf("rotations[%d] is not signed by the key it retires", i)
		}
		current = r.NewKey
	}
	return []identity.Key{current}, nil
}

// QuorumError is an index that is the file that was signed, with fewer
// signatures by the build's release keys than the build asks for.
type QuorumError struct {
	Revision uint64
	Signed   []identity.Key // the release keys whose signatures verify
	Need     int
}

func (e *QuorumError) Error() string {
	return fmt.Sprintf("index.sig: revision %d carries %d of the %d release signatures this build asks for", e.Revision, len(e.Signed), e.Need)
}

// CosignSkew is how far ahead of this clock the time in a signature file
// may be for a release key to add its signature to it.
const CosignSkew = 5 * time.Minute

type signatureBody struct {
	Revision uint64    `cbor:"revision"`
	IssuedAt time.Time `cbor:"issued_at"`
	SHA256   string    `cbor:"sha256"`
}

func (s *Signature) body() ([]byte, error) {
	return identity.Marshal(signatureBody{Revision: s.Revision, IssuedAt: s.IssuedAt, SHA256: s.SHA256})
}

// Parse reads an index file.
func Parse(data []byte) (*Index, error) {
	var idx Index
	if err := yaml.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("release index: %w", err)
	}
	if idx.Revision == 0 {
		return nil, errors.New("release index: revision is required")
	}
	for i, r := range idx.Releases {
		if _, err := semver.Parse(r.Version); err != nil {
			return nil, fmt.Errorf("release index: releases[%d]: %w", i, err)
		}
		if r.Channel != ChannelStable && r.Channel != ChannelEarly {
			return nil, fmt.Errorf("release index: %s: channel must be stable or early", r.Version)
		}
		for target, a := range r.Assets {
			if a.URL == "" || len(a.SHA256) != 64 || a.Size <= 0 {
				return nil, fmt.Errorf("release index: %s: asset %s needs url, sha256 and size", r.Version, target)
			}
		}
	}
	return &idx, nil
}

// Sign signs the index file as it is on disk.
func Sign(k *Key, data []byte, now time.Time) (*Signature, error) {
	if _, err := Parse(data); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	s := &Signature{IssuedAt: now.UTC().Truncate(time.Second), SHA256: hex.EncodeToString(sum[:]), Signer: k.Public().String()}
	idx, _ := Parse(data)
	s.Revision = idx.Revision
	body, err := s.body()
	if err != nil {
		return nil, err
	}
	s.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, domainMessage(domainIndex, body)))
	return s, nil
}

// Encode is the YAML form.
func (s *Signature) Encode() ([]byte, error) { return yaml.Marshal(s) }

// ParseSignature reads `index.sig`.
func ParseSignature(data []byte) (*Signature, error) {
	var s Signature
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("index.sig: %w", err)
	}
	return &s, nil
}

// Verify checks the index against one embedded key, the rule of a build
// that carries one: it walks the rotation chain from that key and accepts
// a signature by the key the chain ends at. It returns the index and that
// key.
func (s *Signature) Verify(data []byte, embedded identity.Key, now time.Time) (*Index, identity.Key, error) {
	idx, _, current, err := s.verify(data, Trust{Keys: []identity.Key{embedded}, Quorum: 1}, now)
	return idx, current, err
}

// VerifyTrust checks the index against a build's release keys and its
// quorum: the file must be the one that was signed, and carry valid
// signatures by at least that many different keys of the build. It
// returns the index and the keys that counted, in the file's order.
//
//   - A signature by a key the build does not carry is not counted, and
//     not looked at further.
//   - A signature by a key it carries that does not verify, or two by the
//     same key, make it refuse the whole file.
//   - A build that carries one key follows that key's rotation chain, as
//     every build so far: the key that counts is the one the chain ends
//     at. A build that carries several has no chain. Its keys change with
//     a release, whose source lists them.
func (s *Signature) VerifyTrust(data []byte, trust Trust, now time.Time) (*Index, []identity.Key, error) {
	idx, signed, _, err := s.verify(data, trust, now)
	return idx, signed, err
}

// signer is one signature in the file with its key read.
type signer struct {
	key identity.Key
	sig string
}

// signers reads every signature in the file, the first one first. A key
// that does not read, or that is there twice, is an error for the whole
// file.
func (s *Signature) signers() ([]signer, error) {
	all := append([]Cosignature{{Signer: s.Signer, Signature: s.Signature}}, s.Cosignatures...)
	out := make([]signer, 0, len(all))
	seen := map[identity.Key]bool{}
	for i, c := range all {
		k, err := identity.ParseKey(c.Signer)
		if err != nil {
			if i == 0 {
				return nil, fmt.Errorf("index.sig: signer: %w", err)
			}
			return nil, fmt.Errorf("index.sig: cosignatures[%d]: signer: %w", i-1, err)
		}
		if seen[k] {
			return nil, fmt.Errorf("index.sig: the release key %s signed twice", k.Short())
		}
		seen[k] = true
		out = append(out, signer{key: k, sig: c.Signature})
	}
	return out, nil
}

// Signers is the keys that signed, the first one first, as the file says
// them: nothing is verified.
func (s *Signature) Signers() ([]identity.Key, error) {
	all, err := s.signers()
	if err != nil {
		return nil, err
	}
	out := make([]identity.Key, len(all))
	for i, a := range all {
		out[i] = a.key
	}
	return out, nil
}

// verifyOne checks one signature over the file's record.
func (s *Signature) verifyOne(a signer) error {
	sig, err := base64.StdEncoding.DecodeString(a.sig)
	if err != nil {
		return fmt.Errorf("index.sig: the signature of %s: %w", a.key.Short(), err)
	}
	body, err := s.body()
	if err != nil {
		return err
	}
	if !ed25519.Verify(a.key.Public(), domainMessage(domainIndex, body), sig) {
		return fmt.Errorf("index.sig: the signature of %s does not verify", a.key.Short())
	}
	return nil
}

func (s *Signature) verify(data []byte, trust Trust, now time.Time) (*Index, []identity.Key, identity.Key, error) {
	none := identity.Key{}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, nil, none, errors.New("index.sig: the index file is not the one that was signed")
	}
	idx, err := Parse(data)
	if err != nil {
		return nil, nil, none, err
	}
	if idx.Revision != s.Revision {
		return nil, nil, none, errors.New("index.sig: revision differs from the index")
	}
	if trust.None() {
		return nil, nil, none, errors.New("index.sig: this build carries no release key")
	}
	if err := trust.Check(); err != nil {
		return nil, nil, none, fmt.Errorf("index.sig: %w", err)
	}
	counted, err := trust.Counted(idx, now)
	if err != nil {
		return nil, nil, none, err
	}
	counts := map[identity.Key]bool{}
	for _, k := range counted {
		counts[k] = true
	}
	var current identity.Key
	if len(trust.Keys) == 1 {
		current = counted[0]
	}
	all, err := s.signers()
	if err != nil {
		return nil, nil, none, err
	}
	var signed []identity.Key
	for _, a := range all {
		if !counts[a.key] {
			continue
		}
		if err := s.verifyOne(a); err != nil {
			return nil, nil, none, err
		}
		signed = append(signed, a.key)
	}
	if len(signed) < trust.Need() {
		// One key and one signature, by another key: the words this
		// always had.
		if len(trust.Keys) == 1 && len(all) == 1 {
			return nil, nil, none, fmt.Errorf("index.sig: signed by %s, the release key is %s", all[0].key.Short(), current.Short())
		}
		return nil, nil, none, &QuorumError{Revision: s.Revision, Signed: signed, Need: trust.Need()}
	}
	return idx, signed, current, nil
}

// Cosign adds a release key's signature to a signature file that another
// release key started, over the same record. It refuses unless the file
// is of this index, every signature already in it verifies, and its time
// is not ahead of this clock by more than CosignSkew. A key that has
// signed already adds nothing: added is false.
func (s *Signature) Cosign(k *Key, data []byte, now time.Time) (added bool, err error) {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return false, errors.New("index.sig: the index file is not the one that was signed")
	}
	idx, err := Parse(data)
	if err != nil {
		return false, err
	}
	if idx.Revision != s.Revision {
		return false, errors.New("index.sig: revision differs from the index")
	}
	if s.IssuedAt.After(now.Add(CosignSkew)) {
		return false, fmt.Errorf("index.sig: its time, %s, is ahead of this clock", s.IssuedAt.UTC().Format(time.RFC3339))
	}
	all, err := s.signers()
	if err != nil {
		return false, err
	}
	for _, a := range all {
		if err := s.verifyOne(a); err != nil {
			return false, err
		}
		if a.key == k.Public() {
			return false, nil
		}
	}
	body, err := s.body()
	if err != nil {
		return false, err
	}
	s.Cosignatures = append(s.Cosignatures, Cosignature{Signer: k.Public().String(), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, domainMessage(domainIndex, body)))})
	return true, nil
}

// Target is this build's os/arch key in the assets map.
func Target() string { return runtime.GOOS + "/" + runtime.GOARCH }

// Pick chooses the release to install: the highest version above the
// running one in the member's channel (early sees stable too), not
// withdrawn, with an asset for this target. A manifest min_version above
// the running version widens the choice to any channel, so a required
// update is never blocked by a channel setting.
func (idx *Index) Pick(running, channel, minVersion, target string) *Release {
	var best *Release
	for i := range idx.Releases {
		r := &idx.Releases[i]
		if r.Withdrawn || !Less(running, r.Version) {
			continue
		}
		if _, ok := r.Assets[target]; !ok {
			continue
		}
		inChannel := r.Channel == ChannelStable || channel == ChannelEarly
		required := minVersion != "" && Less(running, minVersion) && !Less(r.Version, minVersion)
		if !inChannel && !required {
			continue
		}
		if best == nil || Less(best.Version, r.Version) {
			best = r
		}
	}
	return best
}

// Less reports whether version a sorts before version b, pre-releases
// before the release they precede (see package semver).
func Less(a, b string) bool { return semver.Less(a, b) }

// Versions lists the index's versions, highest first.
func (idx *Index) Versions() []string {
	out := make([]string, 0, len(idx.Releases))
	for _, r := range idx.Releases {
		out = append(out, r.Version)
	}
	sort.Slice(out, func(i, j int) bool { return Less(out[j], out[i]) })
	return out
}
