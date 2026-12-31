package release

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ArchiveName is the one folder a release archive of this target holds,
// as scripts/build-agent.sh names it: redundanet-VERSION-OS-ARCH. The
// program is the one file in it.
func ArchiveName(version string) string {
	return "redundanet-" + version + "-" + runtime.GOOS + "-" + runtime.GOARCH
}

// Download fetches an asset into dir, checks its size and hash against the
// index, and extracts the `redundanet` executable from the archive into
// dir. It returns the executable's path. name is the folder the archive
// holds (ArchiveName of the release's version).
func Download(ctx context.Context, a Asset, name, dir string, fetch func(ctx context.Context, url string, w io.Writer) error) (string, error) {
	if fetch == nil {
		fetch = httpFetch
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	archive := filepath.Join(dir, "asset")
	f, err := os.Create(archive)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = fetch(ctx, a.URL, io.MultiWriter(f, h))
	_ = f.Close()
	if err != nil {
		return "", err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return "", err
	}
	if info.Size() != a.Size {
		return "", fmt.Errorf("asset is %d bytes, the index says %d", info.Size(), a.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA256 {
		return "", errors.New("asset hash does not match the index")
	}
	exe := filepath.Join(dir, exeName())
	if err := Extract(archive, name, exe); err != nil {
		return "", err
	}
	_ = os.Remove(archive)
	return exe, nil
}

func exeName() string {
	if strings.HasSuffix(Target(), "windows/amd64") {
		return "redundanet.exe"
	}
	return "redundanet"
}

// errArchive is an archive that is not what a release builds: one folder
// with the program in it.
var errArchive = errors.New("the archive holds something other than the one program of this release")

// Extract takes the executable out of a release archive (tar.gz or zip, as
// the release workflow builds them) into dest, mode 0755.
//
// An archive is one folder, name, with one file in it, the program, and
// it is taken whole or not at all: a member under another path, a second
// member, a link or any other kind of file refuses the archive. What the
// maintainer compares with a build before signing (scripts/sign.sh) is
// that one path, so the file a device installs is the file that was
// compared, and no other file of the archive can be. Nothing is written
// anywhere but dest.
func Extract(archive, name, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	var head [4]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	var found bool
	if head[0] == 'P' && head[1] == 'K' {
		found, err = extractZip(archive, name+"/redundanet.exe", name+"/", tmp)
	} else {
		found, err = extractTar(f, name+"/redundanet", name+"/", tmp)
	}
	if err == nil && !found {
		err = errors.New("archive holds no redundanet executable")
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

func extractTar(f io.Reader, want, folder, tmp string) (bool, error) {
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false, fmt.Errorf("archive is neither zip nor tar.gz: %w", err)
	}
	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return found, nil
		}
		if err != nil {
			return false, err
		}
		switch {
		case hdr.Typeflag == tar.TypeDir && hdr.Name == folder:
		case hdr.Typeflag == tar.TypeReg && hdr.Name == want && !found:
			found = true
			if err := writeExe(tmp, io.LimitReader(tr, 256<<20)); err != nil {
				return false, err
			}
		default:
			return false, errArchive
		}
	}
}

func extractZip(archive, want, folder, tmp string) (bool, error) {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return false, err
	}
	defer zr.Close()
	found := false
	for _, zf := range zr.File {
		switch {
		case zf.FileInfo().IsDir() && zf.Name == folder:
		case zf.Mode().IsRegular() && zf.Name == want && !found:
			found = true
			rc, err := zf.Open()
			if err != nil {
				return false, err
			}
			err = writeExe(tmp, io.LimitReader(rc, 256<<20))
			_ = rc.Close()
			if err != nil {
				return false, err
			}
		default:
			return false, errArchive
		}
	}
	return found, nil
}

func writeExe(tmp string, r io.Reader) error {
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func httpFetch(ctx context.Context, url string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "redundanet/3")
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// FetchBytes is the small-file fetch for the index and its signature.
func FetchBytes(ctx context.Context, url string) ([]byte, error) {
	var b strings.Builder
	if err := httpFetch(ctx, url, &b); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}
