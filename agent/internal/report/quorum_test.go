package report

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/manifest"
)

// quorumIn sets `operator_quorum` in a manifest of the world.
func quorumIn(text string, quorum int) string {
	const after = "  signature_max_age_days: 30\n"
	return strings.Replace(text, after, after+fmt.Sprintf("  operator_quorum: %d\n", quorum), 1)
}

// cosigned is a manifest with the signatures of several operators.
func (w *world) cosigned(text string, at time.Time, ops ...*manifest.OperatorKey) Published {
	w.t.Helper()
	sig, err := manifest.Sign(ops[0], []byte(text), at)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, o := range ops[1:] {
		if added, err := sig.Cosign(o, []byte(text), at); err != nil || !added {
			w.t.Fatalf("cosign: %v %v", added, err)
		}
	}
	enc, err := sig.Encode()
	if err != nil {
		w.t.Fatal(err)
	}
	return Published{Manifest: []byte(text), Signature: enc}
}

// A report's chain of revisions takes each quorum from the revision
// before: a revision with one signature, where the one before it asks
// two, does not check. The first revision is made good by one operator
// the reader trusts, whatever it asks of the next.
func TestAReportFollowsTheQuorumOfEachRevision(t *testing.T) {
	at9, at := from.Add(-30*24*time.Hour), func(w *world, n int) time.Time {
		if n == 10 {
			return w.since10.Add(-time.Minute)
		}
		return w.since11.Add(-time.Minute)
	}
	world := func() (w *world, nine, ten, eleven string) {
		w = newWorld(t)
		nine = quorumIn(w.yaml(9, false, "", w.op, w.op2), 2)
		ten = quorumIn(w.yaml(10, true, "", w.op, w.op2), 2)
		eleven = w.yaml(11, true, "", w.op2) // two of them hand the network to one
		w.manifests[9] = w.signed(w.op, nine, at9)
		w.manifests[10] = w.cosigned(ten, at(w, 10), w.op, w.op2)
		w.manifests[11] = w.cosigned(eleven, at(w, 11), w.op2, w.op)
		return w, nine, ten, eleven
	}

	w, _, ten, eleven := world()
	if res := Verify(w.build(changes{}), w.trust()); !res.OK() || len(res.Manifests) != 3 {
		t.Fatalf("a chain signed by the quorum of each revision does not check: %q", res.Problems)
	}

	said := func(res *Result, parts ...string) bool {
		for _, p := range res.Problems {
			all := true
			for _, part := range parts {
				all = all && strings.Contains(p, part)
			}
			if all {
				return true
			}
		}
		return false
	}
	// Revision 10 by one operator, where revision 9 asks two.
	w.manifests[10] = w.signed(w.op, ten, at(w, 10))
	if res := Verify(w.build(changes{}), w.trust()); res.OK() || !said(res, "revision 10 is not signed by an operator revision 9 names", "1 of the 2 operator signatures") {
		t.Fatalf("revision 10 with one signature of two: %q", res.Problems)
	}
	// Revision 11 by one operator, where revision 10 asks two.
	w, _, _, eleven = world()
	w.manifests[11] = w.signed(w.op2, eleven, at(w, 11))
	if res := Verify(w.build(changes{}), w.trust()); res.OK() || !said(res, "revision 11 is not signed by an operator revision 10 names", "1 of the 2 operator signatures") {
		t.Fatalf("revision 11 with one signature of two: %q", res.Problems)
	}
	// A second signature by someone revision 10 does not name is no help.
	w, _, _, eleven = world()
	w.manifests[11] = w.cosigned(eleven, at(w, 11), w.op2, w.stranger)
	if res := Verify(w.build(changes{}), w.trust()); res.OK() || !said(res, "revision 11 is not signed by an operator revision 10 names") {
		t.Fatalf("revision 11 signed by an operator and a stranger: %q", res.Problems)
	}
}
