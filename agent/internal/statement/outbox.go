package statement

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

const (
	outboxFile = "statements.json"
	// keepFor is how long a statement no hub acknowledged is kept, and
	// keepMost how many of each kind at most: a device that is away from
	// its hub for a season sends what it signed in the last hundred days,
	// and a kind it signs every hour does not push out one it signs once
	// a week.
	keepFor  = 100 * 24 * time.Hour
	keepMost = 512
)

// Outbox is what a device signed and no hub has acknowledged yet, with
// the number its next statement of each kind gets. It is a file in the
// data directory, written whole each time, and it is there only on a
// device whose hub asked for statements: Wanted says so, and a device
// nobody asked signs nothing.
type Outbox struct {
	mu   sync.Mutex
	path string
	st   outbox
}

type outbox struct {
	Device identity.Key `json:"device"`
	// Next is, for each kind a hub asked for, the number of the next
	// statement.
	Next    map[string]uint64 `json:"next"`
	Pending []pending         `json:"pending,omitempty"`
}

type pending struct {
	Kind   string    `json:"kind"`
	Seq    uint64    `json:"seq"`
	At     time.Time `json:"at"`
	Signed []byte    `json:"signed"` // the statement as it is sent
}

// Open reads the device's outbox in a data directory. No file, a file
// that does not read, and a file another device key wrote all give an
// empty one: the numbers start again, and a hub that holds statements of
// this device says in its welcome how far they went.
func Open(dir string, device identity.Key) *Outbox {
	o := &Outbox{path: filepath.Join(dir, outboxFile), st: outbox{Device: device, Next: map[string]uint64{}}}
	b, err := os.ReadFile(o.path)
	if err != nil {
		return o
	}
	var st outbox
	if json.Unmarshal(b, &st) != nil || st.Device != device {
		return o
	}
	if st.Next == nil {
		st.Next = map[string]uint64{}
	}
	o.st = st
	return o
}

// Wanted says whether a hub ever asked this device for statements of a
// kind.
func (o *Outbox) Wanted(kind string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	_, ok := o.st.Next[kind]
	return ok
}

// Held takes what a hub's welcome says: the kinds it wants and the
// highest number it holds of each from this device. The next statement of
// a kind gets a number above that, so a device that lost its file does
// not sign a number twice.
func (o *Outbox) Held(held map[string]uint64) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	changed := false
	for kind, have := range held {
		if !kinds[kind] {
			continue // a kind a later agent signs
		}
		if next, ok := o.st.Next[kind]; !ok || next <= have {
			o.st.Next[kind], changed = max(have+1, 1), true
		}
	}
	if !changed {
		return nil
	}
	return o.save()
}

// Add signs the next statement of a kind and keeps it until a hub
// acknowledges it: sign is given the number and returns the statement as
// it is sent. It answers those bytes. Nothing is signed for a kind no hub
// asked for.
func (o *Outbox) Add(kind string, at time.Time, sign func(seq uint64) ([]byte, error)) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	seq, ok := o.st.Next[kind]
	if !ok {
		return nil, errors.New("statement: no hub asked for " + kind)
	}
	signed, err := sign(seq)
	if err != nil {
		return nil, err
	}
	o.st.Next[kind] = seq + 1
	o.st.Pending = append(o.st.Pending, pending{Kind: kind, Seq: seq, At: at.UTC().Truncate(time.Second), Signed: signed})
	o.prune(at)
	return signed, o.save()
}

// Pending is what no hub acknowledged yet, of the kinds a hub's welcome
// names, oldest first.
func (o *Outbox) Pending(held map[string]uint64, now time.Time) [][]byte {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.prune(now)
	var out [][]byte
	for _, p := range o.st.Pending {
		if _, wanted := held[p.Kind]; wanted {
			out = append(out, p.Signed)
		}
	}
	return out
}

// Ack drops the statement a hub says it has kept.
func (o *Outbox) Ack(kind string, seq uint64) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i, p := range o.st.Pending {
		if p.Kind == kind && p.Seq == seq {
			o.st.Pending = append(o.st.Pending[:i], o.st.Pending[i+1:]...)
			return o.save()
		}
	}
	return nil
}

// Waiting is how many statements no hub acknowledged yet.
func (o *Outbox) Waiting() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.st.Pending)
}

// prune drops what is older than keepFor and, of each kind, all but the
// newest keepMost.
func (o *Outbox) prune(now time.Time) {
	sort.SliceStable(o.st.Pending, func(i, j int) bool { return o.st.Pending[i].At.Before(o.st.Pending[j].At) })
	have := map[string]int{}
	for _, p := range o.st.Pending {
		if now.Sub(p.At) <= keepFor {
			have[p.Kind]++
		}
	}
	kept := o.st.Pending[:0]
	for _, p := range o.st.Pending {
		if now.Sub(p.At) > keepFor {
			continue
		}
		// Oldest first: the ones over the most of a kind are its oldest.
		if have[p.Kind] > keepMost {
			have[p.Kind]--
			continue
		}
		kept = append(kept, p)
	}
	o.st.Pending = kept
}

// save writes the file beside itself and renames it into place, for this
// user alone.
func (o *Outbox) save() error {
	b, err := json.MarshalIndent(o.st, "", "  ")
	if err != nil {
		return err
	}
	tmp := o.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, o.path)
}
