package service

import (
	"strings"
	"testing"
)

// The file of a service carries each value as one value. A path or an
// argument with a control character in it is refused before anything is
// written: a line break in a unit begins another line of it, whatever the
// quoting.
func TestAServiceTakesNoControlCharacter(t *testing.T) {
	good := Spec{Executable: "/usr/local/bin/redundanet", Args: []string{"agent", "--network", "lab", "--data-dir", "/home/a b/.redundanet"}, DataDir: "/home/a b/.redundanet"}
	if err := good.check(); err != nil {
		t.Fatalf("an ordinary service: %v", err)
	}
	for _, v := range []string{"x\ny", "x\ry", "x\ty", "x\x00y", "x\x1by", "x\x7fy"} {
		for what, s := range map[string]Spec{
			"an argument":        {Executable: good.Executable, Args: []string{"agent", "--network", v}, DataDir: good.DataDir},
			"the program's path": {Executable: v, Args: good.Args, DataDir: good.DataDir},
			"the data directory": {Executable: good.Executable, Args: good.Args, DataDir: v},
		} {
			if err := s.check(); err == nil {
				t.Errorf("%s with %q in it was taken", what, v)
			}
			if path, err := Install(s); err == nil {
				t.Fatalf("a service with %q in %s was installed at %s", v, what, path)
			}
		}
	}
	// What is written has one line for the command, with every argument.
	unit := SystemdUnit(good)
	lines := 0
	for _, l := range strings.Split(unit, "\n") {
		if strings.HasPrefix(l, "ExecStart=") {
			lines++
			if !strings.HasSuffix(l, `"/home/a b/.redundanet"`) {
				t.Fatalf("the command's line: %s", l)
			}
		}
	}
	if lines != 1 {
		t.Fatalf("%d lines for the command:\n%s", lines, unit)
	}
}

// An argument is quoted for Windows so that the program reads it back as
// it was: a quote is escaped, and the backslashes before a quote, the
// closing one too, are doubled.
func TestWindowsQuote(t *testing.T) {
	for in, want := range map[string]string{
		`agent`:           `agent`,
		`C:\Users\a\data`: `C:\Users\a\data`,
		`C:\Users\a b`:    `"C:\Users\a b"`,
		`C:\Users\a b\`:   `"C:\Users\a b\\"`,
		`a "b" c`:         `"a \"b\" c"`,
		`a\"b c`:          `"a\\\"b c"`,
		`a b\\`:           `"a b\\\\"`,
	} {
		if got := windowsQuote(in); got != want {
			t.Errorf("%s quoted as %s, want %s", in, got, want)
		}
	}
}
