package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

type member struct {
	name string
	kind byte // tar.TypeReg, tar.TypeDir, tar.TypeSymlink
	body string
}

func tarOf(t *testing.T, members ...member) string {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		h := &tar.Header{Name: m.name, Mode: 0o755, Typeflag: m.kind}
		switch m.kind {
		case tar.TypeReg:
			h.Size = int64(len(m.body))
		case tar.TypeSymlink:
			h.Linkname = m.body
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if m.kind == tar.TypeReg {
			if _, err := tw.Write([]byte(m.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func zipOf(t *testing.T, members ...member) string {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, m := range members {
		h := &zip.FileHeader{Name: m.name, Method: zip.Deflate}
		switch m.kind {
		case tar.TypeSymlink:
			h.SetMode(os.ModeSymlink | 0o777)
		case tar.TypeDir:
			h.SetMode(os.ModeDir | 0o755)
		default:
			h.SetMode(0o755)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(m.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// An archive is one folder with one program in it, and the program a
// device installs is the one at the path the maintainer compared with a
// build before signing. An archive that holds anything else is refused
// whole: nothing is installed from it and nothing is left behind.
func TestAnArchiveIsOneFolderWithOneProgram(t *testing.T) {
	const name = "redundanet-3.0.1-linux-amd64"
	const win = "redundanet-3.0.1-windows-amd64"
	dir := member{name + "/", tar.TypeDir, ""}
	prog := member{name + "/redundanet", tar.TypeReg, "the program"}
	wprog := member{win + "/redundanet.exe", tar.TypeReg, "the program"}

	// As the release builds them, with and without the folder's own entry.
	for what, archive := range map[string]string{
		"a tar with the folder's entry":    tarOf(t, dir, prog),
		"a tar without the folder's entry": tarOf(t, prog),
	} {
		dest := filepath.Join(t.TempDir(), "redundanet")
		if err := Extract(archive, name, dest); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got, _ := os.ReadFile(dest); string(got) != "the program" {
			t.Fatalf("%s: installed %q", what, got)
		}
	}
	for what, archive := range map[string]string{
		"a zip with the folder's entry":    zipOf(t, member{win + "/", tar.TypeDir, ""}, wprog),
		"a zip without the folder's entry": zipOf(t, wprog),
	} {
		dest := filepath.Join(t.TempDir(), "redundanet.exe")
		if err := Extract(archive, win, dest); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got, _ := os.ReadFile(dest); string(got) != "the program" {
			t.Fatalf("%s: installed %q", what, got)
		}
	}

	other := "another file"
	refused := map[string]string{
		"a second file beside the program":             tarOf(t, dir, prog, member{name + "/README", tar.TypeReg, other}),
		"a file before the program":                    tarOf(t, member{name + "/README", tar.TypeReg, other}, prog),
		"a program of that name in another folder":     tarOf(t, member{"other/redundanet", tar.TypeReg, other}, dir, prog),
		"a program of that name at the top":            tarOf(t, member{"redundanet", tar.TypeReg, other}, prog),
		"the same path twice":                          tarOf(t, dir, prog, member{name + "/redundanet", tar.TypeReg, other}),
		"a link at the program's path":                 tarOf(t, dir, member{name + "/redundanet", tar.TypeSymlink, "elsewhere"}),
		"a link beside the program":                    tarOf(t, dir, prog, member{name + "/also", tar.TypeSymlink, "elsewhere"}),
		"another folder":                               tarOf(t, dir, prog, member{"other/", tar.TypeDir, ""}),
		"the folder of another version":                tarOf(t, member{"redundanet-3.0.2-linux-amd64/redundanet", tar.TypeReg, other}),
		"a path that leaves the folder":                tarOf(t, dir, prog, member{name + "/../redundanet", tar.TypeReg, other}),
		"a folder and no program":                      tarOf(t, dir),
		"a zip with a second file":                     zipOf(t, wprog, member{win + "/README", tar.TypeReg, other}),
		"a zip with a program in another folder":       zipOf(t, member{"other/redundanet.exe", tar.TypeReg, other}, wprog),
		"a zip with the same path twice":               zipOf(t, wprog, member{win + "/redundanet.exe", tar.TypeReg, other}),
		"a zip with a link at the program's path":      zipOf(t, member{win + "/redundanet.exe", tar.TypeSymlink, "elsewhere"}),
		"a zip whose program has the name without exe": zipOf(t, member{win + "/redundanet", tar.TypeReg, other}),
	}
	for what, archive := range refused {
		folder := name
		if filepath.Ext(archive) == ".zip" {
			folder = win
		}
		d := t.TempDir()
		dest := filepath.Join(d, "redundanet")
		if err := Extract(archive, folder, dest); err == nil {
			got, _ := os.ReadFile(dest)
			t.Errorf("%s: the archive was taken, and %q installed", what, got)
		}
		if left, _ := os.ReadDir(d); len(left) != 0 {
			t.Errorf("%s: %d files were left behind", what, len(left))
		}
	}
}
