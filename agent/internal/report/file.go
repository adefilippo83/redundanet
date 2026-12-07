package report

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/adefilippo83/redundanet/agent/internal/identity"
)

// A report is one file, a tar archive, so that anyone can look inside
// with what they have:
//
//	report.cbor                              the record
//	report.sig                               the hub's signature, base64, one line
//	revisions/NUMBER/manifest.yaml           each revision the record lists,
//	revisions/NUMBER/manifest.sig              as it was published
//	statements/KIND/DEVICE-NUMBER.cbor       each statement the record lists,
//	                                           as the device sent it
//
// Nothing else is in it.

// The names of the two entries every report has.
const (
	recordName    = "report.cbor"
	signatureName = "report.sig"
)

// Limits on what is read from a file somebody handed over: no entry is
// longer than a manifest or a statement can be, and no report has more
// entries or bytes than years of a large network make.
const (
	mostEntry   = 4 << 20
	mostEntries = 1 << 20
	mostBytes   = 1 << 30
)

// Published is a manifest revision as it was published: the file and its
// signature file.
type Published struct {
	Manifest  []byte
	Signature []byte
}

// File is a report as it is kept in one file.
type File struct {
	Record    []byte // the record as the hub signed it
	Signature []byte // the hub's signature over it
	// Revisions is each revision by its number.
	Revisions map[uint64]Published
	// Statements is each statement, as the device sent it, by its name in
	// the file: see StatementName.
	Statements map[string][]byte
}

// StatementName is where a statement is in the file.
func StatementName(kind string, device identity.Key, seq uint64) string {
	return "statements/" + kind + "/" + device.String() + "-" + strconv.FormatUint(seq, 10) + ".cbor"
}

func revisionName(number uint64, part string) string {
	return "revisions/" + strconv.FormatUint(number, 10) + "/" + part
}

// Write writes a report as one file. The entries are in a fixed order and
// carry no time, owner or mode of the machine, so the same report is the
// same bytes wherever it is written.
func Write(w io.Writer, f *File) error {
	tw := tar.NewWriter(w)
	put := func(name string, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := put(recordName, f.Record); err != nil {
		return err
	}
	if err := put(signatureName, []byte(base64.StdEncoding.EncodeToString(f.Signature)+"\n")); err != nil {
		return err
	}
	numbers := make([]uint64, 0, len(f.Revisions))
	for n := range f.Revisions {
		numbers = append(numbers, n)
	}
	sort.Slice(numbers, func(i, j int) bool { return numbers[i] < numbers[j] })
	for _, n := range numbers {
		// A part that is not there is not written as an empty one.
		if p := f.Revisions[n]; p.Manifest != nil {
			if err := put(revisionName(n, "manifest.yaml"), p.Manifest); err != nil {
				return err
			}
		}
		if p := f.Revisions[n]; p.Signature != nil {
			if err := put(revisionName(n, "manifest.sig"), p.Signature); err != nil {
				return err
			}
		}
	}
	names := make([]string, 0, len(f.Statements))
	for name := range f.Statements {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := put(name, f.Statements[name]); err != nil {
			return err
		}
	}
	return tw.Close()
}

// Read reads a report's file. It takes in only what a report is made of:
// an entry that is no plain file, has a name no report has, comes twice
// or is too long ends the reading with an error. It checks no signature:
// Verify does.
func Read(r io.Reader) (*File, error) {
	f := &File{Revisions: map[uint64]Published{}, Statements: map[string][]byte{}}
	seen := map[string]bool{}
	tr := tar.NewReader(r)
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("report: the file does not read as a report: %w", err)
		}
		name := h.Name
		if h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("report: %q is not a plain file", name)
		}
		if name != path.Clean(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
			return nil, fmt.Errorf("report: %q is not a name a report has", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("report: %q is in the file twice", name)
		}
		seen[name] = true
		if len(seen) > mostEntries {
			return nil, errors.New("report: the file has more entries than a report has")
		}
		if h.Size < 0 || h.Size > mostEntry {
			return nil, fmt.Errorf("report: %q is longer than anything in a report is", name)
		}
		if total += h.Size; total > mostBytes {
			return nil, errors.New("report: the file is larger than a report is")
		}
		data, err := io.ReadAll(io.LimitReader(tr, h.Size+1))
		if err != nil {
			return nil, fmt.Errorf("report: %q: %w", name, err)
		}
		if int64(len(data)) != h.Size {
			return nil, fmt.Errorf("report: %q is not as long as the file says", name)
		}
		parts := strings.Split(name, "/")
		switch {
		case name == recordName:
			f.Record = data
		case name == signatureName:
			sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
			if err != nil {
				return nil, fmt.Errorf("report: %s: %w", signatureName, err)
			}
			f.Signature = sig
		case len(parts) == 3 && parts[0] == "revisions" && (parts[2] == "manifest.yaml" || parts[2] == "manifest.sig"):
			n, err := strconv.ParseUint(parts[1], 10, 64)
			if err != nil || strconv.FormatUint(n, 10) != parts[1] {
				return nil, fmt.Errorf("report: %q is not a name a report has", name)
			}
			p := f.Revisions[n]
			if parts[2] == "manifest.yaml" {
				p.Manifest = data
			} else {
				p.Signature = data
			}
			f.Revisions[n] = p
		case len(parts) == 3 && parts[0] == "statements" && parts[1] != "" && strings.HasSuffix(parts[2], ".cbor"):
			f.Statements[name] = data
		default:
			return nil, fmt.Errorf("report: %q is not a name a report has", name)
		}
	}
	if f.Record == nil || f.Signature == nil {
		return nil, errors.New("report: the file has no record or no signature")
	}
	return f, nil
}

// Bytes is the report as the bytes of one file.
func (f *File) Bytes() ([]byte, error) {
	var b bytes.Buffer
	if err := Write(&b, f); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
