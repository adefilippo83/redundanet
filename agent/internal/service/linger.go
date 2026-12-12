package service

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
)

// Lingering, on Linux: a user's services stop when the user's last session
// ends, unless the login manager was told that this user lingers. The
// service is for a machine that backs up while nobody is logged in, so
// Install asks for it.
//
// A user may ask for their own lingering, and the login manager puts the
// question to polkit. On a machine without polkit (a minimal Debian, most
// containers) it refuses everyone but root: "Could not enable linger:
// Access denied". That leaves a service that is installed and running and
// stops at logout, which is neither a failed install nor a finished one:
// Install returns a LingerError for it, with the unit's path, and Query
// says so every time after, until root has run the one command.

// What the tests put their own in for.
var (
	// lingerDir is where the login manager keeps who lingers: a file named
	// after the user. It is the manager's own record, read without asking
	// it, so a status costs no process.
	lingerDir = "/var/lib/systemd/linger"
	// polkitFile is what tells the system bus how to start polkit; every
	// distribution's polkit installs it there.
	polkitFile = "/usr/share/dbus-1/system-services/org.freedesktop.PolicyKit1.service"
	loginctl   = func(args ...string) (string, error) { return run("loginctl", args...) }
	lingerUser = currentUser
	euid       = os.Geteuid
)

// currentUser is the name of the user this process runs as: by its user
// ID, and by the environment only where the ID has no entry to read.
func currentUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	for _, k := range []string{"USER", "LOGNAME"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}

// lingers reports whether the login manager keeps name's services running
// after logout. known is false where that cannot be told: no name.
func lingers(name string) (on, known bool) {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return false, false
	}
	_, err := os.Stat(filepath.Join(lingerDir, name))
	return err == nil, true
}

// LingerError is a service that is installed and started and stops when
// its user logs out, because lingering could not be enabled.
type LingerError struct {
	User     string // whose lingering; empty when the name is not known
	Said     string // what loginctl answered
	NoPolkit bool   // the login manager asks polkit, and polkit is not installed
}

// Fix is the command that enables it, for root to run once. It needs no
// polkit.
func (e *LingerError) Fix() string {
	if e.User == "" {
		return "loginctl enable-linger YOUR-USER-NAME"
	}
	return "loginctl enable-linger " + e.User
}

// Why is the refusal with its cause, when the cause is known.
func (e *LingerError) Why() string {
	why := "lingering could not be enabled"
	if e.User != "" {
		why += " for " + e.User
	}
	if e.Said != "" {
		why += " (" + e.Said + ")"
	}
	if e.NoPolkit {
		why += ": the login manager asks polkit for it, and polkit is not installed"
	}
	return why
}

// Remedy is what to do about it.
func (e *LingerError) Remedy() string {
	r := "run once as root: " + e.Fix()
	if e.NoPolkit {
		r += "; or install polkit (the package polkitd on Debian and Ubuntu) and run `redundanet service install` again"
	}
	return r
}

func (e *LingerError) Error() string {
	return fmt.Sprintf("the service is installed and running, but it stops when you log out: %s. To keep it running, %s", e.Why(), e.Remedy())
}

// EnableLinger asks the login manager to keep this user's services running
// after logout. It asks nothing when they already are. A refusal is a
// *LingerError.
func EnableLinger() error {
	name := lingerUser()
	if on, known := lingers(name); known && on {
		return nil
	}
	args := []string{"enable-linger"}
	if name != "" {
		args = append(args, name) // without a name loginctl takes the caller
	}
	out, err := loginctl(args...)
	if err == nil {
		return nil
	}
	_, statErr := os.Stat(polkitFile)
	return &LingerError{User: name, Said: lastLine(out), NoPolkit: euid() != 0 && os.IsNotExist(statErr)}
}

// lastLine is the last line of a command's output that says something.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
