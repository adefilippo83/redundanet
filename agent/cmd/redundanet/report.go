package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
	"github.com/adefilippo83/redundanet/agent/internal/membership"
	"github.com/adefilippo83/redundanet/agent/internal/report"
	"github.com/adefilippo83/redundanet/agent/internal/version"
)

// trusted is the operator keys a reader of a report trusts: each --trust
// is one key, or a network's descriptor, which names its operators.
type trusted []identity.Key

func (t *trusted) String() string { return fmt.Sprint(len(*t), " keys") }

func (t *trusted) Set(s string) error {
	s = strings.TrimSpace(s)
	if d, err := membership.ParseDescriptor(s); err == nil {
		if len(d.Operators) == 0 {
			return errors.New("the descriptor names no operator")
		}
		*t = append(*t, d.Operators...)
		return nil
	}
	k, err := identity.ParseKey(s)
	if err != nil {
		return fmt.Errorf("neither an operator key nor a network descriptor: %w", err)
	}
	*t = append(*t, k)
	return nil
}

// errReportDoesNotCheck is what `report verify` ends with for a report
// that does not check: the problems are printed already.
var errReportDoesNotCheck = errors.New("the report does not check")

// runReport is `redundanet report`: so far, verify.
func runReport(args []string) error {
	if len(args) == 0 || args[0] != "verify" {
		return errors.New("usage: report verify FILE [--trust OPERATOR_KEY_OR_DESCRIPTOR]...")
	}
	return reportVerify(args[1:], os.Stdout)
}

// reportVerify checks a hub's evidence report with the file and the
// operator keys the reader trusts, prints what it says and what was
// checked, and ends with an error when anything does not hold. It reads
// nothing but the file: no agent need run, and the machine need not be a
// member of the network. Without --trust it takes the operators of the
// network this program was built for, which is right only for a report
// of that network.
func reportVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("report verify", flag.ContinueOnError)
	var keys trusted
	fs.Var(&keys, "trust", "an operator key you trust, or the network's descriptor; may be given more than once")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: report verify FILE [--trust OPERATOR_KEY_OR_DESCRIPTOR]...")
	}
	in, err := os.Open(pos[0])
	if err != nil {
		return err
	}
	defer in.Close()
	file, err := report.Read(in)
	if err != nil {
		return err
	}
	builtIn := false
	if len(keys) == 0 && version.Network != "" {
		// The network this program was built for, when the report is its.
		if d, err := membership.ParseDescriptor(version.Network); err == nil {
			if rec, err := report.Parse(file.Record); err == nil && rec.Network == d.Network {
				keys, builtIn = d.Operators, true
			}
		}
	}
	if len(keys) == 0 {
		return errors.New("give the operator keys you trust with --trust: a key, or the network's descriptor, from the network's operator and not from whoever handed you the report")
	}
	res := report.Verify(file, keys)
	report.Print(out, res)
	if !res.OK() {
		return errReportDoesNotCheck
	}
	if builtIn {
		fmt.Fprintln(out, "checked against the operators of the network this program was built for")
	}
	return nil
}
