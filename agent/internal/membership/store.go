package membership

import (
	"log/slog"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// The pinned operator keys and the revocation list are the two pieces of
// state that outlive any one manifest.

// trustFile is operators.yaml: the operators of the manifest this device
// last applied, and how many of them must sign the next. The quorum is
// written only when it is more than one, so the file of a network without
// one is what it always was.
type trustFile struct {
	Operators []identity.Key `yaml:"operators"`
	Quorum    int            `yaml:"quorum,omitempty"`
}

func saveTrust(path string, t manifest.Trust) error {
	f := trustFile{Operators: t.Keys}
	if t.Need() > 1 {
		f.Quorum = t.Need()
	}
	b, err := yaml.Marshal(f)
	if err != nil {
		return err
	}
	return writeFile(path, b, 0o644)
}

func loadTrust(path string) (manifest.Trust, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return manifest.Trust{}, err
	}
	var f trustFile
	if err := yaml.Unmarshal(b, &f); err != nil {
		return manifest.Trust{}, err
	}
	return manifest.Trust{Keys: f.Operators, Quorum: f.Quorum}, nil
}

type revocationFile struct {
	Revocations []*identity.SignedRevocation `cbor:"revocations"`
}

func saveRevocations(path string, revs []*identity.SignedRevocation) error {
	b, err := identity.Marshal(revocationFile{Revocations: revs})
	if err != nil {
		return err
	}
	return writeFile(path, b, 0o644)
}

func loadRevocations(path string, lg *slog.Logger) []*identity.SignedRevocation {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc revocationFile
	if err := identity.Unmarshal(b, &doc); err != nil {
		lg.Warn("revocation file unreadable, starting without it", "err", err)
		return nil
	}
	var out []*identity.SignedRevocation
	for _, r := range doc.Revocations {
		if r.Verify() == nil {
			out = append(out, r)
		}
	}
	return out
}

// seatsEndedFile is seats-ended.cbor: each member's word that every seat
// it made before a moment is ended, one record for a member.
type seatsEndedFile struct {
	SeatsEnded []*identity.SignedSeatsEnded `cbor:"seats_ended"`
}

func saveSeatsEnded(path string, recs []*identity.SignedSeatsEnded) error {
	b, err := identity.Marshal(seatsEndedFile{SeatsEnded: recs})
	if err != nil {
		return err
	}
	return writeFile(path, b, 0o644)
}

func loadSeatsEnded(path string, lg *slog.Logger) []*identity.SignedSeatsEnded {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc seatsEndedFile
	if err := identity.Unmarshal(b, &doc); err != nil {
		lg.Warn("the file of ended seats is unreadable, starting without it", "err", err)
		return nil
	}
	var out []*identity.SignedSeatsEnded
	for _, r := range doc.SeatsEnded {
		if r != nil && r.Verify() == nil {
			out = append(out, r)
		}
	}
	return out
}
