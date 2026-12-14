package manifest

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
	"time"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

const (
	domainManifest  = "manifest"
	operatorPEMType = "REDUNDANET OPERATOR KEY"
)

// OperatorKey is an offline key whose signature makes a manifest take
// effect, alone or with others (see Trust). It is separate from every
// member and device key.
type OperatorKey struct {
	priv ed25519.PrivateKey
}

// NewOperatorKey draws a key.
func NewOperatorKey() (*OperatorKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &OperatorKey{priv: priv}, nil
}

// Public is the key listed in the manifest's operators.
func (k *OperatorKey) Public() identity.Key {
	return identity.KeyOf(k.priv.Public().(ed25519.PublicKey))
}

// Save writes the key as a PEM file readable only by its owner.
func (k *OperatorKey) Save(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s exists", path)
	}
	out := pem.EncodeToMemory(&pem.Block{Type: operatorPEMType, Bytes: k.priv.Seed()})
	return os.WriteFile(path, out, 0o600)
}

// LoadOperatorKey reads a key saved by Save.
func LoadOperatorKey(path string) (*OperatorKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != operatorPEMType || len(block.Bytes) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not an operator key", path)
	}
	return &OperatorKey{priv: ed25519.NewKeyFromSeed(block.Bytes)}, nil
}

// Signature is `manifest.sig`: the operators' statement that the file with
// this hash, at this revision, is the one nodes should run. The record
// they sign is the four fields above the signatures, and every operator
// signs the same bytes. The first signature is in Operator and Signature,
// where it has always been; the others follow in Cosignatures. A file with
// one signature is byte for byte what it was before there could be more.
type Signature struct {
	Network      string        `yaml:"network" cbor:"network"`
	Revision     uint64        `yaml:"revision" cbor:"revision"`
	IssuedAt     time.Time     `yaml:"issued_at" cbor:"issued_at"`
	SHA256       string        `yaml:"sha256" cbor:"sha256"`
	Operator     string        `yaml:"operator" cbor:"-"`
	Signature    string        `yaml:"signature" cbor:"-"`
	Cosignatures []Cosignature `yaml:"cosignatures,omitempty" cbor:"-"`
}

// Cosignature is one more operator's signature over the same record.
type Cosignature struct {
	Operator  string `yaml:"operator"`
	Signature string `yaml:"signature"`
}

type signedBody struct {
	Network  string    `cbor:"network"`
	Revision uint64    `cbor:"revision"`
	IssuedAt time.Time `cbor:"issued_at"`
	SHA256   string    `cbor:"sha256"`
}

func (s *Signature) body() ([]byte, error) {
	return identity.Marshal(signedBody{Network: s.Network, Revision: s.Revision, IssuedAt: s.IssuedAt, SHA256: s.SHA256})
}

// message is the bytes every operator signs: the record under its domain.
func (s *Signature) message() ([]byte, error) {
	body, err := s.body()
	if err != nil {
		return nil, err
	}
	return append([]byte("redundanet/3/"+domainManifest+"\x00"), body...), nil
}

// Trust is whose signatures make a manifest take effect, and how many of
// them it takes: the operators and the quorum of the manifest a device has
// in force, or of the descriptor it joined with. Never those of the
// manifest being checked: a revision does not set the bar for itself.
type Trust struct {
	Keys   []identity.Key
	Quorum int // how many different keys must sign; less than 1 reads as 1
}

// Need is how many signatures the trust asks for.
func (t Trust) Need() int {
	if t.Quorum < 1 {
		return 1
	}
	return t.Quorum
}

func (t Trust) has(k identity.Key) bool {
	for _, x := range t.Keys {
		if x == k {
			return true
		}
	}
	return false
}

// Trust is what the revision after this one must carry: signatures by
// OperatorQuorum of the operators this manifest lists.
func (m *Manifest) Trust() Trust {
	t := Trust{Quorum: m.Network.OperatorQuorum}
	for _, o := range m.Operators {
		t.Keys = append(t.Keys, o.Key)
	}
	return t
}

// QuorumError is a signature file whose signatures are good and too few.
//
// Joining says who asked. Without it the count is against the manifest in
// force, as a device counts that follows the network. With it the count
// is against the manifest's own operators and quorum, as a device counts
// that joins now and has nothing but a descriptor made from this
// manifest (Joins).
type QuorumError struct {
	Revision uint64
	Signed   []identity.Key // the trusted operators whose signatures verify
	Need     int
	Joining  bool
}

func (e *QuorumError) Error() string {
	if e.Joining {
		return fmt.Sprintf("manifest.sig: revision %d carries the signatures of %d of its own operators and asks %d of them: a device that joins now, with this revision's operators to go by, would refuse it", e.Revision, len(e.Signed), e.Need)
	}
	return fmt.Sprintf("manifest.sig: revision %d carries %d of the %d operator signatures the network asks for", e.Revision, len(e.Signed), e.Need)
}

// UntrustedError is a signature file none of whose signers the trust
// names. A device refuses it. A tool that collects signatures may count
// it as none yet, when the file is otherwise the manifest's.
type UntrustedError struct {
	Signers []identity.Key
}

func (e *UntrustedError) Error() string {
	if len(e.Signers) == 1 {
		return fmt.Sprintf("manifest.sig: operator %s is not one this device trusts", e.Signers[0].Short())
	}
	return fmt.Sprintf("manifest.sig: none of the %d operators that signed is one this device trusts", len(e.Signers))
}

// signer is one signature in the file with its key read.
type signer struct {
	key identity.Key
	sig string
}

// signers is every signature the file holds, the first one first. A key
// that does not read, or one that signs twice, makes the file unusable.
func (s *Signature) signers() ([]signer, error) {
	entries := append([]Cosignature{{Operator: s.Operator, Signature: s.Signature}}, s.Cosignatures...)
	out := make([]signer, 0, len(entries))
	for _, e := range entries {
		k, err := identity.ParseKey(e.Operator)
		if err != nil {
			return nil, fmt.Errorf("manifest.sig: operator: %w", err)
		}
		for _, have := range out {
			if have.key == k {
				return nil, fmt.Errorf("manifest.sig: operator %s signs twice", k.Short())
			}
		}
		out = append(out, signer{key: k, sig: e.Signature})
	}
	return out, nil
}

// Signers is the keys that signed, in the file's order.
func (s *Signature) Signers() ([]identity.Key, error) {
	all, err := s.signers()
	if err != nil {
		return nil, err
	}
	keys := make([]identity.Key, len(all))
	for i, x := range all {
		keys[i] = x.key
	}
	return keys, nil
}

// verifyOne checks one signature over the record.
func (s *Signature) verifyOne(x signer, msg []byte) error {
	sig, err := base64.StdEncoding.DecodeString(x.sig)
	if err != nil {
		return fmt.Errorf("manifest.sig: signature of %s: %w", x.key.Short(), err)
	}
	if !ed25519.Verify(x.key.Public(), msg, sig) {
		return fmt.Errorf("manifest.sig: the signature of operator %s does not verify", x.key.Short())
	}
	return nil
}

// Sign signs the manifest file as it is on disk. It parses the file first,
// so an operator never signs a manifest the agent could not read.
func Sign(k *OperatorKey, data []byte, now time.Time) (*Signature, error) {
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if errs := m.Validate().Errors(); len(errs) > 0 {
		return nil, fmt.Errorf("the manifest has %d blocking problems; fix them before signing (%s)", len(errs), errs[0].Msg)
	}
	sum := sha256.Sum256(data)
	s := &Signature{Network: m.Network.Name, Revision: m.Revision, IssuedAt: now.UTC().Truncate(time.Second), SHA256: hex.EncodeToString(sum[:]), Operator: k.Public().String()}
	msg, err := s.message()
	if err != nil {
		return nil, err
	}
	s.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, msg))
	return s, nil
}

// CosignSkew is how far ahead of the clock a signature file's issued_at
// may be for another operator to add a signature: two laptops do not
// agree to the second.
const CosignSkew = 5 * time.Minute

// Cosign adds this operator's signature to a file another operator
// started, over the same record. It reads the manifest as it is on disk
// here, so the operator signs what they have, not what the file says they
// have: the hash is computed from data and must be the file's. Every
// signature already there must verify, and issued_at, which the first
// signer set and the age of the manifest counts from, must not be ahead
// of this clock. An operator whose signature is there already adds
// nothing: added is false and the file is as it was.
func (s *Signature) Cosign(k *OperatorKey, data []byte, now time.Time) (added bool, err error) {
	m, err := Parse(data)
	if err != nil {
		return false, err
	}
	if errs := m.Validate().Errors(); len(errs) > 0 {
		return false, fmt.Errorf("the manifest has %d blocking problems; fix them before signing (%s)", len(errs), errs[0].Msg)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 || m.Network.Name != s.Network || m.Revision != s.Revision {
		return false, fmt.Errorf("manifest.sig signs revision %d of %q with another content than this manifest (revision %d of %q): the first signature of a manifest is made with `manifest sign`", s.Revision, s.Network, m.Revision, m.Network.Name)
	}
	if s.IssuedAt.After(now.Add(CosignSkew)) {
		return false, fmt.Errorf("manifest.sig: issued_at %s is ahead of this machine's clock; a manifest is not dated in the future", s.IssuedAt.Format(time.RFC3339))
	}
	all, err := s.signers()
	if err != nil {
		return false, err
	}
	msg, err := s.message()
	if err != nil {
		return false, err
	}
	for _, x := range all {
		if err := s.verifyOne(x, msg); err != nil {
			return false, err
		}
	}
	for _, x := range all {
		if x.key == k.Public() {
			return false, nil
		}
	}
	s.Cosignatures = append(s.Cosignatures, Cosignature{Operator: k.Public().String(), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(k.priv, msg))})
	return true, nil
}

// Encode is the YAML form written beside the manifest.
func (s *Signature) Encode() ([]byte, error) { return yaml.Marshal(s) }

// ParseSignature reads `manifest.sig`.
func ParseSignature(data []byte) (*Signature, error) {
	var s Signature
	if err := yaml.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("manifest.sig: %w", err)
	}
	return &s, nil
}

// SignedBy is the operators of trust whose signatures over this record
// verify, in the file's order. A signature by a key outside trust is not
// counted and not looked at. One by a key of trust that does not verify
// is an error, and so is a key that signs twice: a damaged file is not
// half believed.
func (s *Signature) SignedBy(trust Trust) ([]identity.Key, error) {
	all, err := s.signers()
	if err != nil {
		return nil, err
	}
	msg, err := s.message()
	if err != nil {
		return nil, err
	}
	var signed []identity.Key
	for _, x := range all {
		if !trust.has(x.key) {
			continue
		}
		if err := s.verifyOne(x, msg); err != nil {
			return nil, err
		}
		signed = append(signed, x.key)
	}
	return signed, nil
}

// Verify checks the signatures against the manifest bytes and a trust:
// the operator keys and how many of them must have signed. It returns the
// parsed manifest. The trust is the caller's and comes from the manifest
// in force or from a descriptor, never from data. Age and revision are
// the caller's rules too (see Freshness); this is the cryptographic check
// and the binding to this exact file. Signatures that are good and too
// few are a *QuorumError.
func (s *Signature) Verify(data []byte, trust Trust) (*Manifest, error) {
	all, err := s.signers()
	if err != nil {
		return nil, err
	}
	known := 0
	for _, x := range all {
		if trust.has(x.key) {
			known++
		}
	}
	if known == 0 {
		signers := make([]identity.Key, len(all))
		for i, x := range all {
			signers[i] = x.key
		}
		return nil, &UntrustedError{Signers: signers}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, errors.New("manifest.sig: the manifest file is not the one that was signed")
	}
	signed, err := s.SignedBy(trust)
	if err != nil {
		return nil, err
	}
	if len(signed) < trust.Need() {
		return nil, &QuorumError{Revision: s.Revision, Signed: signed, Need: trust.Need()}
	}
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if m.Network.Name != s.Network || m.Revision != s.Revision {
		return nil, errors.New("manifest.sig: network or revision differ from the manifest")
	}
	return m, nil
}

// Joins checks the signatures as a device does that joins now. Such a
// device has no manifest in force: it has a descriptor, which is made from
// the newest manifest and carries that manifest's operators and quorum,
// and it takes the manifest only when that many of those signed it. So
// the count here is against the manifest's own operators and its own
// quorum.
//
// A device that follows the network counts against the manifest it has
// (Verify). A revision that changes who signs, or how many, has to
// satisfy both, or the network has a revision its devices follow and no
// new device can join with: the tools that publish ask both. It is also
// all that can be asked when nothing but the file is at hand.
//
// Too few of the manifest's own operators among the signers, none at all
// included, is a *QuorumError with Joining set: an operator the manifest
// names can still add a signature. That is how a revision that hands the
// network to another key is signed, first by the key that leaves and
// then by the one that comes.
func (s *Signature) Joins(data []byte) (*Manifest, error) {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != s.SHA256 {
		return nil, errors.New("manifest.sig: the manifest file is not the one that was signed")
	}
	m, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if m.Network.Name != s.Network || m.Revision != s.Revision {
		return nil, errors.New("manifest.sig: network or revision differ from the manifest")
	}
	own := m.Trust()
	signed, err := s.SignedBy(own)
	if err != nil {
		return nil, err
	}
	if len(signed) < own.Need() {
		return nil, &QuorumError{Revision: s.Revision, Signed: signed, Need: own.Need(), Joining: true}
	}
	return m, nil
}

// Freshness is what an agent applies after Verify: a manifest must be newer
// than the one it runs, and one past its maximum age keeps the node working
// but admits nobody new (the RFC's expiry rule).
type Freshness struct {
	Newer   bool          // revision above the last applied
	Expired bool          // issued_at older than signature_max_age_days
	Age     time.Duration // since issued_at
}

// Freshness evaluates the signature's age and revision.
func (s *Signature) Freshness(m *Manifest, lastApplied uint64, now time.Time) Freshness {
	age := now.Sub(s.IssuedAt)
	return Freshness{
		Newer:   s.Revision > lastApplied,
		Expired: age > time.Duration(m.Network.SignatureMaxAgeDays)*24*time.Hour,
		Age:     age,
	}
}
