// Package logfile keeps the service log bounded where the agent's own
// output is a file: on macOS launchd writes it to service.log in the data
// directory, appending, and nothing rotates it. On Linux the output goes
// to the journal, which keeps itself bounded, and the Windows task writes
// no file.
package logfile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
)

const (
	// Name is the service log in the data directory.
	Name = "service.log"
	// Most is the size past which the log is trimmed, and Keep how much of
	// its newest end is kept, in Name + ".1".
	Most = 50 << 20
	Keep = 10 << 20
)

// Trim keeps the log at path bounded: once it is larger than most, its
// newest keep bytes, from the start of a line, go to path + ".1" in place
// of what was there, and path is emptied. The writer goes on at the new
// end only when it appends, as launchd's does; see Writing. A line written
// in the instant between the copy and the emptying is lost. It says
// whether it trimmed.
func Trim(path string, most, keep int64) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return false, err
	}
	if st.Size() <= most {
		f.Close()
		return false, nil
	}
	b := make([]byte, min(keep, st.Size()))
	n, err := f.ReadAt(b, st.Size()-int64(len(b)))
	f.Close()
	if err != nil && err != io.EOF {
		return false, err
	}
	b = b[:n]
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	}
	tmp := path + ".1.new"
	if err := os.WriteFile(tmp, b, st.Mode().Perm()); err != nil {
		return false, err
	}
	if err := os.Rename(tmp, path+".1"); err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, os.Truncate(path, 0)
}

// Writing says whether f, the process's own output, is the file at path,
// opened to append: then Trim leaves the writer going on at the file's new
// end. A file written at an offset of its own would go on where it was,
// and is never trimmed.
func Writing(f *os.File, path string) bool {
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	pi, err := os.Stat(path)
	if err != nil || !os.SameFile(fi, pi) {
		return false
	}
	return appending(f)
}
