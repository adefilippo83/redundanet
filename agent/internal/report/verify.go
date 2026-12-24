package report

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/manifest"
	"github.com/adefilippo83/redundanet/agent/internal/statement"
)

// mostProblems is how many problems a result spells out; the rest are
// counted.
const mostProblems = 50

// Checked is one statement the record lists, as it was found in the file.
type Checked struct {
	Listed Statement
	// Signed is the statement, nil when the file does not have it or it
	// does not read.
	Signed *statement.Signed
	// Good says the statement is the one the record lists and verifies:
	// signed by the device, the device certified by a member the manifest
	// in force listed, the device not revoked.
	Good bool
	// Revision is the manifest revision that was in force when the hub
	// had it; zero when the manifests could not be checked.
	Revision uint64
}

// Result is a report as it was read, and what checking it found.
type Result struct {
	// Record is nil when the file's record does not read.
	Record *Record
	// Manifests is the revisions the record lists, as far as each is
	// signed by an operator the reader trusts or the revision before it
	// names; all of them when that chain holds.
	Manifests []*manifest.Manifest
	// Signed is when each of Manifests was signed, by its operator's
	// clock, as its signature file says.
	Signed []time.Time
	// Statements is every statement the record lists, in its order.
	Statements []Checked
	// Problems is what does not hold, in words; empty for a report that
	// checks. More counts the problems beyond the ones spelled out.
	Problems []string
	More     int
}

// OK says whether everything held.
func (r *Result) OK() bool { return r.Record != nil && len(r.Problems) == 0 }

func (r *Result) fail(format string, args ...any) {
	if len(r.Problems) < mostProblems {
		r.Problems = append(r.Problems, fmt.Sprintf(format, args...))
		return
	}
	r.More++
}

// Began is when the revision at a place in Manifests began to be in force,
// as far as the report says: when the hub began to serve it, or, where
// the hub did not note that, when its operator signed it.
func (r *Result) Began(i int) time.Time {
	if since := r.Record.Revisions[i].Since; !since.IsZero() {
		return since
	}
	return r.Signed[i]
}

// Latest is the last manifest revision of the report whose signature
// holds, nil when none does: where the names of members and storage
// devices come from.
func (r *Result) Latest() *manifest.Manifest {
	if len(r.Manifests) == 0 {
		return nil
	}
	return r.Manifests[len(r.Manifests)-1]
}

// Verify checks a report with the file and the operator keys the reader
// trusts, and nothing else. Four things have to hold:
//
//  1. The first revision in the file is signed by a trusted operator, and
//     each later one by an operator the one before it names.
//  2. The hub's key is a hub of those manifests, and the record's
//     signature is the hub's.
//  3. Every statement the record lists is in the file, with the hash the
//     record gives. Its certificate is by a member of the revision that
//     was in force when the hub had it, the device was not revoked in
//     that revision, and the signature is the device's.
//  4. Nothing is in the file that the record does not list.
//
// A report of one member has a fifth: the member is one of those
// manifests', and every statement is signed by a device that member
// certified. That the record names nobody else is held where it is read.
//
// It goes on after a problem where it can, so that a reader sees all of
// what is wrong and not the first.
func Verify(f *File, trusted []identity.Key) *Result {
	res := &Result{}
	rec, err := Parse(f.Record)
	if err != nil {
		res.fail("the record does not read: %v", err)
		return res
	}
	res.Record = rec

	// 1. The manifests, each made good by the one before: signed by as
	// many of that one's operators as its quorum asks. The first is made
	// good by one operator the reader trusts: what quorum the revision
	// before it asked is not in the report.
	trust, chain := manifest.Trust{Keys: trusted, Quorum: 1}, true
	if len(trusted) == 0 {
		res.fail("no operator key to trust was given: a report is checked against the keys of the network's operators")
		chain = false
	}
	for i, v := range rec.Revisions {
		if !chain {
			break
		}
		p, has := f.Revisions[v.Revision]
		if !has || len(p.Manifest) == 0 || len(p.Signature) == 0 {
			res.fail("revision %d is listed in the record and not whole in the file", v.Revision)
			chain = false
			break
		}
		if sum := sha256.Sum256(p.Manifest); !bytes.Equal(sum[:], v.SHA256) {
			res.fail("revision %d in the file is not the manifest the record lists", v.Revision)
			chain = false
			break
		}
		sig, err := manifest.ParseSignature(p.Signature)
		if err != nil {
			res.fail("revision %d: %v", v.Revision, err)
			chain = false
			break
		}
		m, err := sig.Verify(p.Manifest, trust)
		switch {
		case err != nil && i == 0:
			res.fail("revision %d, the first of the report, is not signed by an operator you trust: %v", v.Revision, err)
		case err != nil:
			res.fail("revision %d is not signed by an operator revision %d names: %v", v.Revision, rec.Revisions[i-1].Revision, err)
		case m.Network.Name != rec.Network || m.Revision != v.Revision:
			err = fmt.Errorf("it is revision %d of %q", m.Revision, m.Network.Name)
			res.fail("revision %d of the report is another manifest: %v", v.Revision, err)
		}
		if err != nil {
			chain = false
			break
		}
		if i > 0 && !v.Since.IsZero() && v.Since.Before(rec.Revisions[i-1].Since) {
			res.fail("revision %d is said to be served before revision %d was", v.Revision, rec.Revisions[i-1].Revision)
		}
		res.Manifests = append(res.Manifests, m)
		res.Signed = append(res.Signed, sig.IssuedAt)
		trust = m.Trust()
	}
	listed := map[uint64]bool{}
	for _, v := range rec.Revisions {
		listed[v.Revision] = true
	}
	extra := make([]uint64, 0)
	for n := range f.Revisions {
		if !listed[n] {
			extra = append(extra, n)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	for _, n := range extra {
		res.fail("revision %d is in the file and not in the record", n)
	}

	// 2. The hub is one of those manifests', and the record is its.
	if chain {
		if last := res.Latest(); last.HubByKey(rec.Hub) == nil {
			res.fail("the record names the hub %s, which is no hub of revision %d", rec.Hub.Short(), last.Revision)
		}
	}
	if err := identity.VerifyDevice(rec.Hub, Domain, f.Record, f.Signature); err != nil {
		res.fail("the record is not signed by the hub it names: %v", err)
	}

	// 5, for one member's report: the member is one the manifests list.
	// Which revision is not asked: a member that joined in the month is
	// not in the first, and one that left is not in the last.
	if chain && rec.OneMembers() {
		known := false
		for _, m := range res.Manifests {
			if m.MemberByKey(rec.Member) != nil {
				known = true
			}
		}
		if !known {
			res.fail("the report is of the member %s, which no revision of the report lists", rec.Member.Short())
		}
	}

	// 3. The statements.
	policies := make([]*manifest.Policy, len(res.Manifests))
	for i, m := range res.Manifests {
		policies[i] = manifest.NewPolicy(m, nil)
	}
	// The revision in force at a moment is the last one that began before
	// it. A revision began when the hub says it served it; for one the
	// hub did not note the time of, when its operator signed it, which is
	// in the file and not the hub's to say.
	inForce := func(s Statement) int {
		at := 0
		for i := range res.Manifests {
			if !res.Began(i).After(s.Received) {
				at = i
			}
		}
		return at
	}
	names := map[string]bool{}
	for _, l := range rec.Statements {
		c := Checked{Listed: l}
		name := StatementName(l.Kind, l.Device, l.Seq)
		names[name] = true
		what := fmt.Sprintf("the %s number %d of device %s", l.Kind, l.Seq, l.Device.Short())
		good := true
		bad := func(format string, args ...any) {
			good = false
			res.fail(what+" "+format, args...)
		}
		if l.Received.Before(rec.From) || !l.Received.Before(rec.To) || l.Received.After(rec.Made) {
			bad("is said to have reached the hub outside the month, or after the report was made")
		}
		if l.Compared != "" && l.Kind != statement.KindInventory {
			bad("is no inventory, and the record says what became of comparing it")
		}
		data, has := f.Statements[name]
		switch {
		case !has:
			bad("is listed in the record and not in the file")
		case sha256.Sum256(data) != [32]byte(l.SHA256):
			bad("in the file is not the statement the record lists")
		default:
			st, err := statement.Decode(data)
			if err != nil {
				bad("does not read: %v", err)
				break
			}
			c.Signed = st
			h, err := st.Verify(rec.Network)
			if err != nil {
				bad("does not verify: %v", err)
				break
			}
			if st.Kind != l.Kind || h.Device != l.Device || h.Seq != l.Seq {
				bad("is listed as another kind, device or number than it is")
			}
			if rec.OneMembers() && h.Member != rec.Member {
				bad("is of a device of another member, in a report of the member %s", rec.Member.Short())
			}
			if !chain {
				// Said once, below: without the manifests no statement's
				// member can be looked up.
				good = false
				break
			}
			i := inForce(l)
			c.Revision = res.Manifests[i].Revision
			if err := policies[i].Allow(identity.Peer{Device: h.Device, Member: h.Member, Certificate: &st.Certificate}); err != nil {
				bad("is of a device revision %d does not admit: %v", c.Revision, err)
			}
		}
		c.Good = good
		res.Statements = append(res.Statements, c)
	}
	if !chain && len(rec.Statements) > 0 {
		res.fail("the %d statements could not be checked against a manifest: the manifests do not hold", len(rec.Statements))
	}

	// 4. Nothing more than the record lists.
	unlisted := make([]string, 0)
	for name := range f.Statements {
		if !names[name] {
			unlisted = append(unlisted, name)
		}
	}
	sort.Strings(unlisted)
	for _, name := range unlisted {
		res.fail("%s is in the file and not in the record", strings.TrimPrefix(name, "statements/"))
	}

	// What the record says is missing is what its own list is short of: a
	// number between two the hub had is one it never had.
	res.gaps()
	return res
}

// gaps checks the record's runs of missing numbers against its own list
// of statements. Between the first and the last number the hub had in the
// month of a kind from a device, every number it does not list is one it
// says is missing, and no number is both. A run before the first number
// is the hub's own word: it knows what it held before the month.
func (r *Result) gaps() {
	type who struct {
		kind   string
		device identity.Key
	}
	runs := map[who][]Missing{}
	for _, m := range r.Record.Missing {
		w := who{m.Kind, m.Device}
		runs[w] = append(runs[w], m)
	}
	missing := func(w who, seq uint64) bool {
		for _, m := range runs[w] {
			if m.First <= seq && seq <= m.Last {
				return true
			}
		}
		return false
	}
	var prev *Statement
	for i := range r.Record.Statements {
		s := &r.Record.Statements[i]
		w := who{s.Kind, s.Device}
		if missing(w, s.Seq) {
			r.fail("the %s number %d of device %s is listed as kept and as missing", s.Kind, s.Seq, s.Device.Short())
		}
		if prev != nil && prev.Kind == s.Kind && prev.Device == s.Device && s.Seq > prev.Seq+1 {
			// The whole gap is one or more runs that follow one another.
			for next := prev.Seq + 1; next < s.Seq; {
				covered := false
				for _, m := range runs[w] {
					if m.First <= next && next <= m.Last {
						next, covered = m.Last+1, true
						break
					}
				}
				if !covered {
					r.fail("the %s numbers of device %s go from %d to %d, and the record does not say %d is missing", s.Kind, s.Device.Short(), prev.Seq, s.Seq, next)
					break
				}
			}
		}
		prev = s
	}
}
