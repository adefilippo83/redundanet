package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/adefilippo83/redundanet/agent/internal/service"
)

// refusedLinger is a Linux user service on a machine without polkit: it is
// installed and running, and its user was refused lingering.
func refusedLinger() *service.LingerError {
	return &service.LingerError{User: "anna", Said: "Could not enable linger: Access denied", NoPolkit: true}
}

// aService stands in for the system's service manager on such a machine.
type aService struct {
	st        service.Status
	installs  int
	lingers   int
	install   error // what an install answers
	linger    error // what asking for lingering answers
	lingersOn bool  // asking for lingering turns it on
}

func (a *aService) use(t *testing.T) {
	t.Helper()
	i, l := serviceInstall, serviceLinger
	t.Cleanup(func() { serviceInstall, serviceLinger = i, l })
	serviceInstall = func(service.Spec) (string, error) {
		a.installs++
		var le *service.LingerError
		if a.install == nil || errors.As(a.install, &le) {
			a.st.Installed, a.st.Running, a.st.StopsAtLogout = true, true, le != nil
		}
		return "unit", a.install
	}
	serviceLinger = func() error {
		a.lingers++
		if a.lingersOn {
			a.st.StopsAtLogout = false
		}
		return a.linger
	}
}

func (a *aService) status() service.Status { return a.st }

func aSpec() (service.Spec, error) {
	return service.Spec{Executable: "/x/redundanet", Args: []string{"agent"}}, nil
}

// A user refused lingering has a service that runs: the setup says what is
// missing and goes on to the join request. On a later run it asks again,
// so the setup run after root's one command, or after polkit was
// installed, finds lingering on. Any other failure of an install stops it.
func TestSetupGoesOnWhenLingeringIsRefused(t *testing.T) {
	a := &aService{install: refusedLinger()}
	a.use(t)
	sv, linger, err := ensureService(a.status, aSpec)
	if err != nil {
		t.Fatalf("a service that runs and stops at logout stopped the setup: %v", err)
	}
	if linger == nil || !sv.Installed || !sv.Running || !sv.StopsAtLogout || a.installs != 1 || a.lingers != 0 {
		t.Fatalf("first run: status %+v, linger %v, %d installs, %d asked", sv, linger, a.installs, a.lingers)
	}

	// Run again while nothing changed: asked again, said again, no install.
	a.linger = refusedLinger()
	sv, linger, err = ensureService(a.status, aSpec)
	if err != nil || linger == nil || !sv.StopsAtLogout || a.installs != 1 || a.lingers != 1 {
		t.Fatalf("second run: status %+v, linger %v, err %v, %d installs, %d asked", sv, linger, err, a.installs, a.lingers)
	}

	// Polkit was installed since: the same call is granted now.
	a.linger, a.lingersOn = nil, true
	sv, linger, err = ensureService(a.status, aSpec)
	if err != nil || linger != nil || sv.StopsAtLogout || a.installs != 1 || a.lingers != 2 {
		t.Fatalf("third run: status %+v, linger %v, err %v, %d installs, %d asked", sv, linger, err, a.installs, a.lingers)
	}

	// A service that lingers is left alone.
	sv, linger, err = ensureService(a.status, aSpec)
	if err != nil || linger != nil || a.installs != 1 || a.lingers != 2 {
		t.Fatalf("fourth run: status %+v, linger %v, err %v, %d installs, %d asked", sv, linger, err, a.installs, a.lingers)
	}

	// An install that failed is an error, and a spec that cannot be made.
	b := &aService{install: errors.New("systemctl --user daemon-reload: exit status 1")}
	b.use(t)
	if _, _, err := ensureService(b.status, aSpec); err == nil || !strings.Contains(err.Error(), "installing the service") {
		t.Fatalf("a failed install: %v", err)
	}
	if _, _, err := ensureService(b.status, func() (service.Spec, error) { return service.Spec{}, errors.New("no launcher") }); err == nil || b.installs != 1 {
		t.Fatalf("a spec that cannot be made: %v, %d installs", err, b.installs)
	}
}

// What the setup prints of the service at its step.
func TestSetupSaysAServiceThatStopsAtLogout(t *testing.T) {
	said := func(sv service.Status, linger *service.LingerError) string {
		var b strings.Builder
		sayService(func(name, format string, a ...any) { fmt.Fprintf(&b, "%-9s %s\n", name, fmt.Sprintf(format, a...)) }, sv, linger)
		return b.String()
	}
	running := service.Status{Installed: true, Running: true}
	if got := said(running, nil); got != "service   installed and running, starts at login\n" {
		t.Errorf("a service that lingers:\n%s", got)
	}
	if got := said(service.Status{Installed: true}, nil); !strings.HasPrefix(got, "service   installed, not running yet") || strings.Count(got, "\n") != 1 {
		t.Errorf("a service that does not run:\n%s", got)
	}
	stops := service.Status{Installed: true, Running: true, StopsAtLogout: true}
	want := "service   installed and running, but it stops when you log out\n" +
		"          lingering could not be enabled for anna (Could not enable linger: Access denied): the login manager asks polkit for it, and polkit is not installed\n" +
		"          to keep it running, run once as root: loginctl enable-linger anna; or install polkit (the package polkitd on Debian and Ubuntu) and run `redundanet service install` again\n"
	if got := said(stops, refusedLinger()); got != want {
		t.Errorf("a service that stops at logout:\n got:\n%s\nwant:\n%s", got, want)
	}
	if got := said(stops, nil); !strings.Contains(got, "but it stops when you log out") || !strings.Contains(got, "`redundanet service install` says how to turn it on") {
		t.Errorf("a service that stops at logout, with no refusal in hand:\n%s", got)
	}
}

// `service install` says the service is installed and still fails, with
// the remedy: what it promises is a service that runs with nobody logged in.
func TestServiceInstallSaysAServiceThatStopsAtLogout(t *testing.T) {
	a := &aService{install: refusedLinger()}
	a.use(t)
	out, err := printed(t, func() error {
		return runService([]string{"install", "--network", "testnet", "--data-dir", t.TempDir()})
	})
	var le *service.LingerError
	if !errors.As(err, &le) {
		t.Fatalf("the command's error: %v", err)
	}
	if !strings.Contains(out, "service installed: unit") {
		t.Fatalf("the command did not say the service is installed:\n%s", out)
	}
	for _, want := range []string{"installed and running", "stops when you log out", "polkit is not installed", "run once as root: loginctl enable-linger anna"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}

	b := &aService{install: errors.New("systemctl --user enable: exit status 1")}
	b.use(t)
	out, err = printed(t, func() error {
		return runService([]string{"install", "--network", "testnet", "--data-dir", t.TempDir()})
	})
	if err == nil || errors.As(err, &le) || strings.Contains(out, "service installed") {
		t.Fatalf("a failed install: %v\n%s", err, out)
	}

	c := &aService{}
	c.use(t)
	if out, err = printed(t, func() error {
		return runService([]string{"install", "--network", "testnet", "--data-dir", t.TempDir()})
	}); err != nil || !strings.Contains(out, "service installed: unit") {
		t.Fatalf("an install: %v\n%s", err, out)
	}
}

// A reset puts the service back; one that then stops at logout is back,
// and the reset says what is missing instead of "could not be put back".
func TestResetSaysAServiceThatStopsAtLogout(t *testing.T) {
	dir, _ := resetDir(t, true)
	t.Setenv("REDUNDANET_DATA_DIR", dir)
	stubService(t, true)
	serviceInstall = func(service.Spec) (string, error) { return "unit", refusedLinger() }
	answer(t, "reset\n")
	out, err := printed(t, func() error { return runReset([]string{"--network", "testnet"}) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "could not be put back") || !strings.Contains(out, "the service runs again") ||
		!strings.Contains(out, "it stops when you log out") || !strings.Contains(out, "run once as root: loginctl enable-linger anna") {
		t.Fatalf("the reset said:\n%s", out)
	}
}

// `status` says a running service that stops at logout, and nothing new of
// any other.
func TestStatusSaysAServiceThatStopsAtLogout(t *testing.T) {
	for _, c := range []struct {
		sv   service.Status
		want string
	}{
		{service.Status{}, "service: not installed"},
		{service.Status{Installed: true}, "service: installed, not running"},
		{service.Status{Installed: true, Running: true}, "service: installed and running"},
		{service.Status{Installed: true, Running: true, Detail: "system unit, active"}, "service: installed and running (system unit redundanet-agent)"},
		{service.Status{Installed: true, Running: true, StopsAtLogout: true}, "service: installed and running, but it stops when you log out: lingering is off (`redundanet service install` says how to turn it on)"},
	} {
		if got := serviceLine(c.sv); got != c.want {
			t.Errorf("%+v:\n got %q\nwant %q", c.sv, got, c.want)
		}
	}
}
