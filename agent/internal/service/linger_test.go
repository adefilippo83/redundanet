package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// aLoginManager stands in for the machine: a directory of who lingers, a
// polkit that is or is not installed, a loginctl that answers as told, and
// a user who is not root.
type aLoginManager struct {
	dir    string
	asked  [][]string
	answer func(args []string) (string, error)
}

func loginManager(t *testing.T, name string, polkit bool) *aLoginManager {
	t.Helper()
	m := &aLoginManager{dir: t.TempDir()}
	d, p, l, u, e := lingerDir, polkitFile, loginctl, lingerUser, euid
	t.Cleanup(func() { lingerDir, polkitFile, loginctl, lingerUser, euid = d, p, l, u, e })
	lingerDir = filepath.Join(m.dir, "linger")
	polkitFile = filepath.Join(m.dir, "org.freedesktop.PolicyKit1.service")
	if polkit {
		if err := os.WriteFile(polkitFile, []byte("[D-BUS Service]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lingerUser = func() string { return name }
	euid = func() int { return 1000 }
	loginctl = func(args ...string) (string, error) {
		m.asked = append(m.asked, args)
		return m.answer(args)
	}
	return m
}

// refused is what the login manager of a Debian 13 without polkit answers a
// user who asks for their own lingering.
func refused([]string) (string, error) {
	return "Could not enable linger: Access denied\n", errors.New("exit status 1")
}

// granted enables it, as the login manager does: a file named after the user.
func (m *aLoginManager) granted(args []string) (string, error) {
	if err := os.MkdirAll(lingerDir, 0o755); err != nil {
		return "", err
	}
	return "", os.WriteFile(filepath.Join(lingerDir, args[len(args)-1]), nil, 0o644)
}

// A user without polkit is refused lingering. That is not a failed
// install: the error says the service runs, why it stops at logout, and
// the one command that mends it, which needs no package.
func TestLingeringRefusedWithoutPolkit(t *testing.T) {
	m := loginManager(t, "anna", false)
	m.answer = refused
	err := EnableLinger()
	var le *LingerError
	if !errors.As(err, &le) {
		t.Fatalf("a refusal is not a LingerError: %v", err)
	}
	if le.User != "anna" || le.Said != "Could not enable linger: Access denied" || !le.NoPolkit {
		t.Fatalf("the refusal: %+v", le)
	}
	if len(m.asked) != 1 || strings.Join(m.asked[0], " ") != "enable-linger anna" {
		t.Fatalf("loginctl was asked %v", m.asked)
	}
	for _, want := range []string{
		"installed and running", "stops when you log out", "for anna", "Access denied",
		"polkit is not installed", "run once as root: loginctl enable-linger anna",
		"the package polkitd on Debian and Ubuntu", "`redundanet service install` again",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q:\n%s", want, err)
		}
	}
	if strings.Contains(err.Error(), "\u2014") {
		t.Error("an em dash in the message")
	}
}

// With polkit installed, or as root, a refusal has another cause: the
// message does not send anyone to install a package that is there.
func TestLingeringRefusedForAnotherReason(t *testing.T) {
	m := loginManager(t, "anna", true)
	m.answer = func([]string) (string, error) {
		return "==== AUTHENTICATING ====\nCould not enable linger: Interactive authentication required.\n", errors.New("exit status 1")
	}
	var le *LingerError
	if err := EnableLinger(); !errors.As(err, &le) || le.NoPolkit || le.Said != "Could not enable linger: Interactive authentication required." {
		t.Fatalf("with polkit installed: %+v", le)
	} else if strings.Contains(err.Error(), "polkit") || !strings.Contains(err.Error(), "run once as root: loginctl enable-linger anna") {
		t.Fatalf("the message: %s", err)
	}

	m = loginManager(t, "root", false)
	m.answer = refused
	euid = func() int { return 0 }
	if err := EnableLinger(); !errors.As(err, &le) || le.NoPolkit {
		t.Fatalf("root is not refused for want of polkit: %+v", le)
	}
}

// A user who lingers already is not asked for again; one who is granted it
// lingers; and without a name loginctl is asked for the caller.
func TestLingeringGranted(t *testing.T) {
	m := loginManager(t, "anna", false)
	m.answer = m.granted
	if on, known := lingers("anna"); on || !known {
		t.Fatalf("before: on %v known %v", on, known)
	}
	if err := EnableLinger(); err != nil {
		t.Fatal(err)
	}
	if on, known := lingers("anna"); !on || !known {
		t.Fatalf("after: on %v known %v", on, known)
	}
	m.answer = func([]string) (string, error) { t.Error("asked again for a user who lingers"); return "", nil }
	if err := EnableLinger(); err != nil || len(m.asked) != 1 {
		t.Fatalf("a second time: %v, asked %v", err, m.asked)
	}

	m = loginManager(t, "", false)
	m.answer = func([]string) (string, error) { return "", nil }
	if err := EnableLinger(); err != nil || len(m.asked) != 1 || len(m.asked[0]) != 1 {
		t.Fatalf("without a name: %v, asked %v", err, m.asked)
	}
	m.answer = refused
	var le *LingerError
	if err := EnableLinger(); !errors.As(err, &le) || !strings.Contains(err.Error(), "loginctl enable-linger YOUR-USER-NAME") {
		t.Fatalf("a refusal without a name: %v", err)
	}
	for _, name := range []string{"", "a/b", `a\b`} {
		if on, known := lingers(name); on || known {
			t.Errorf("lingers(%q): on %v known %v", name, on, known)
		}
	}
}

// The status of the Linux user service says that it stops at logout for
// as long as its user does not linger, and no longer.
func TestStatusSaysItStopsAtLogout(t *testing.T) {
	m := loginManager(t, "anna", false)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if st := statusSystemd(Spec{}); st.Installed || st.StopsAtLogout {
		t.Fatalf("no unit: %+v", st)
	}
	p, err := unitPath(Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(SystemdUnit(Spec{Executable: "/x/redundanet"})), 0o644); err != nil {
		t.Fatal(err)
	}
	if st := statusSystemd(Spec{}); !st.Installed || !st.StopsAtLogout {
		t.Fatalf("a unit whose user does not linger: %+v", st)
	}
	if _, err := m.granted([]string{"enable-linger", "anna"}); err != nil {
		t.Fatal(err)
	}
	if st := statusSystemd(Spec{}); !st.Installed || st.StopsAtLogout {
		t.Fatalf("a unit whose user lingers: %+v", st)
	}
	// Where the user's name cannot be told, nothing is claimed.
	lingerUser = func() string { return "" }
	if err := os.Remove(filepath.Join(lingerDir, "anna")); err != nil {
		t.Fatal(err)
	}
	if st := statusSystemd(Spec{}); st.StopsAtLogout {
		t.Fatalf("without a name: %+v", st)
	}
}
