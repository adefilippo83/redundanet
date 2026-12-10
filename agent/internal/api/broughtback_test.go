package api

import (
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/backup"
	"github.com/adefilippo83/redundanet/agent/internal/cleanup"
	"github.com/adefilippo83/redundanet/agent/internal/jobs"
	"github.com/adefilippo83/redundanet/agent/internal/restore"
	"github.com/adefilippo83/redundanet/agent/internal/snapshot"
)

// What a cleanup or a restore test brought back from under a delete
// token is told among what the device did, and changes nothing else; a
// cleanup that found objects the versions use on no server is something
// the member is told about.
func TestTheOverviewTellsWhatCameBackAndWhatIsMissing(t *testing.T) {
	now := time.Now()
	set := []backup.Set{{Name: "docs", Folders: []string{"/d"}}}
	done := jobs.RunStatus{Set: "docs", LastAt: now.Add(-2 * time.Hour), Last: &backup.Result{Snapshot: snapshot.Snapshot{Files: 10, Bytes: 2000}}}
	told := func(o overviewData, part string) int {
		n := 0
		for _, a := range o.Activity {
			if strings.Contains(a.Text, part) {
				n++
			}
		}
		return n
	}

	o := buildOverview(Snapshot{Jobs: &jobs.Status{Sets: set, Runs: []jobs.RunStatus{done},
		LastCleanup: &cleanup.Report{At: now, Reachable: 10, BroughtBack: 2}, LastVerify: &restore.Verification{At: now, Sampled: 20, Verified: 20, BroughtBack: 1}}}, "up", tr("en"))
	if o.State != "protected" || len(o.Issues) != 0 || told(o, "brought back, which a cleanup had deleted while a saved version still uses them: 2") != 1 || told(o, "still uses them: 1") != 1 {
		t.Fatalf("brought back: state %s issues %+v activity %+v", o.State, o.Issues, o.Activity)
	}

	o = buildOverview(Snapshot{Jobs: &jobs.Status{Sets: set, Runs: []jobs.RunStatus{done},
		LastCleanup: &cleanup.Report{At: now, Reachable: 10, Missing: 3}}}, "up", tr("en"))
	if o.State != "attention" || len(o.Issues) != 1 || o.Issues[0].Kind != "bad" || !strings.Contains(o.Issues[0].Text, "no storage server holds: 3.") {
		t.Fatalf("missing: state %s issues %+v", o.State, o.Issues)
	}
}
