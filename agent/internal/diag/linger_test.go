package diag

import (
	"strings"
	"testing"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/service"
)

// The bundle says a service that stops when its user logs out: an agent
// that is down between two logins is the first thing to rule out.
func TestTheSummarySaysAServiceThatStopsAtLogout(t *testing.T) {
	in := Input{Now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC), Version: "3.0.0-test", Network: "testnet",
		Service: &service.Status{Installed: true, Running: true, StopsAtLogout: true}}
	const line = "service: stops when its user logs out (lingering is off)"
	if got := text(Summarise(in)); !strings.Contains(got, line) {
		t.Fatalf("the summary does not say it:\n%s", got)
	}
	in.Service.StopsAtLogout = false
	if got := text(Summarise(in)); strings.Contains(got, line) {
		t.Fatalf("the summary says it of a service that lingers:\n%s", got)
	}
}
