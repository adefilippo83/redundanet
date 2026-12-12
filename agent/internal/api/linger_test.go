package api

import (
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/service"
)

// The page says a service that stops when its user logs out, as it says an
// agent that is not a service at all, and says neither of one that lingers.
func TestThePageSaysAServiceThatStopsAtLogout(t *testing.T) {
	titles := func(sv *service.Status) (stops, none bool) {
		o := buildOverview(Snapshot{Service: sv}, "up", tr("en"))
		for _, i := range o.Issues {
			switch i.Title {
			case "The agent stops when you log out":
				stops = true
				if i.Kind != "info" || i.Text == "" || i.Text == "issue.nolinger.text" {
					t.Errorf("the issue: %+v", i)
				}
			case "The agent is not installed as a service":
				none = true
			}
		}
		return stops, none
	}
	for _, c := range []struct {
		name        string
		sv          *service.Status
		stops, none bool
	}{
		{"no status", nil, false, false},
		{"not installed", &service.Status{}, false, true},
		{"installed and lingering", &service.Status{Installed: true, Running: true}, false, false},
		{"installed, stops at logout", &service.Status{Installed: true, Running: true, StopsAtLogout: true}, true, false},
	} {
		if stops, none := titles(c.sv); stops != c.stops || none != c.none {
			t.Errorf("%s: stops at logout %v, not a service %v", c.name, stops, none)
		}
	}
}
