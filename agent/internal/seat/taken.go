package seat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A device that took a seat keeps two files: the identity file every
// device has, with the seat's device key and certificate and no secret
// of the member, and this one, which names the device that made the
// seat. The agent on a seat attaches to that device and to no other.

const takenVersion = 1

// KeeperFile is where a device that runs on a seat keeps the key of the
// device that made it.
func KeeperFile(dir string) string { return filepath.Join(dir, "seat-keeper.json") }

type taken struct {
	Version int    `json:"version"`
	Keeper  string `json:"keeper"`
}

// State is the identity a device has once it took the seat: the seat's
// device key and its certificate. It holds no secret of the member: a
// seat has none to give.
func (s *Seat) State() *identity.State {
	return &identity.State{Network: s.Network(), Member: s.Member(), DeviceSeed: append([]byte(nil), s.DeviceSeed...), Certificate: s.Certificate}
}

// SaveKeeper writes down, for the owner alone, which device made the
// seat a device took.
func SaveKeeper(dir string, s *Seat) error {
	if err := s.check(); err != nil {
		return err
	}
	b, err := json.Marshal(taken{Version: takenVersion, Keeper: s.Keeper.String()})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "seat-keeper-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(b, '\n'))
	if werr == nil {
		werr = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, KeeperFile(dir))
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// ErrNoKeeper says the device has a seat's identity and no record of
// the device that made the seat.
var ErrNoKeeper = errors.New("this device's certificate is a seat's, and the file that names the device that made the seat is not there: a seat is taken whole, with redundanet identity take or redundanet pod --seat-file, into an empty data directory")

// Keeper reads which device made the seat this device runs on, for the
// state the device has. The file is read strictly, and it is held to
// the identity: a seat is not kept by its own device.
func Keeper(dir string, st *identity.State) (identity.Key, error) {
	if !st.Certificate.Seat() {
		return identity.Key{}, errors.New("this device's certificate is not a seat's")
	}
	raw, err := os.ReadFile(KeeperFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return identity.Key{}, ErrNoKeeper
	}
	if err != nil {
		return identity.Key{}, err
	}
	var t taken
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return identity.Key{}, fmt.Errorf("%s does not read: %w", filepath.Base(KeeperFile(dir)), err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return identity.Key{}, fmt.Errorf("%s does not read: something follows the record", filepath.Base(KeeperFile(dir)))
	}
	if t.Version != takenVersion {
		return identity.Key{}, fmt.Errorf("%s has version %d, and this agent reads version %d", filepath.Base(KeeperFile(dir)), t.Version, takenVersion)
	}
	k, err := identity.ParseKey(t.Keeper)
	if err != nil || k.IsZero() || k.String() != t.Keeper {
		return identity.Key{}, fmt.Errorf("%s does not name a device", filepath.Base(KeeperFile(dir)))
	}
	if k == st.Certificate.Certificate.Device {
		return identity.Key{}, fmt.Errorf("%s names this device itself: a seat is not kept by its own device", filepath.Base(KeeperFile(dir)))
	}
	return k, nil
}

// The devices that stand by for the one that made the seat (RFC 0007),
// as the seat's issuer named them: a device on a seat follows a bucket
// to one of them when it takes the bucket, and to no other device. The
// list is a file of its own, which an agent from before does not look
// for, so the file that names the device that made the seat is byte for
// byte what it was.

const standbysVersion = 1

// MaxStandbys bounds the list: what an issuer's answer names at most,
// less the device that made the seat.
const MaxStandbys = 15

// StandbysFile is where a device that runs on a seat keeps them.
func StandbysFile(dir string) string { return filepath.Join(dir, "seat-standbys.json") }

type standbys struct {
	Version  int      `json:"version"`
	Standbys []string `json:"standbys"`
}

// SaveStandbys writes the list down for the owner alone. An empty list
// is no file.
func SaveStandbys(dir string, keys []identity.Key) error {
	if len(keys) == 0 {
		if err := os.Remove(StandbysFile(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if len(keys) > MaxStandbys {
		return fmt.Errorf("at most %d devices stand by", MaxStandbys)
	}
	out := standbys{Version: standbysVersion}
	for _, k := range keys {
		if k.IsZero() {
			return errors.New("a device that stands by is named by its key")
		}
		out.Standbys = append(out.Standbys, k.String())
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "seat-standbys-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(b, '\n'))
	if werr == nil {
		werr = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, StandbysFile(dir))
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// Standbys reads the list, for the state the device has: none when the
// file is not there. The file is read strictly, and one that does not
// read is an error: the agent says so and follows a bucket nowhere.
func Standbys(dir string, st *identity.State) ([]identity.Key, error) {
	raw, err := os.ReadFile(StandbysFile(dir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	base := filepath.Base(StandbysFile(dir))
	var t standbys
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("%s does not read: %w", base, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s does not read: something follows the record", base)
	}
	if t.Version != standbysVersion {
		return nil, fmt.Errorf("%s has version %d, and this agent reads version %d", base, t.Version, standbysVersion)
	}
	if len(t.Standbys) == 0 || len(t.Standbys) > MaxStandbys {
		return nil, fmt.Errorf("%s names no device, or more than %d", base, MaxStandbys)
	}
	seen := map[identity.Key]bool{}
	var out []identity.Key
	for _, word := range t.Standbys {
		k, err := identity.ParseKey(word)
		if err != nil || k.IsZero() || k.String() != word || seen[k] || k == st.Certificate.Certificate.Device {
			return nil, fmt.Errorf("%s does not name a device on every line, or names one twice, or this device itself", base)
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}
