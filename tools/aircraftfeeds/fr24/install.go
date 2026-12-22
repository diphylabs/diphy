// SPDX-License-Identifier: AGPL-3.0-or-later

package fr24

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// fr24feed's license lets a station use it to feed Flightradar24, not pass it on, so no image
// carries it. The connector downloads it from Flightradar24's own package repository the first
// time Flightradar24 is turned on, checks it against the SHA-256 the repository's index
// (dists/flightradar24/raspberrypi-stable/binary-<arch>/Packages) gives, and keeps it in its
// directory. A new release means a new Version and new sums here.
const Version = "1.0.57-1"

var sums = map[string]string{
	"amd64": "2db8d2cbe1143060aab24a42a8d42c089d7c2721b47f8ef44e588a5ba9bc2435",
	"arm64": "67ab7c998a4675de572ff759f80b43e8ca0b22cf1985c19a8b09ad101584963a",
}

// Repo is where the packages are fetched from.
var Repo = "https://repo-feed.flightradar24.com/pool/raspberrypi-stable/f/fr24feed/"

const maxPackage = 64 << 20

// Installed is where Install puts fr24feed in dir.
func Installed(dir string) string { return filepath.Join(dir, "fr24feed-"+Version, "fr24feed") }

// Install makes sure fr24feed is in dir, downloading it if it is not, and says where it is.
// Next to it go the license texts that come in its package (licences/).
func Install(ctx context.Context, dir string) (string, error) {
	bin := Installed(dir)
	if st, err := os.Stat(bin); err == nil && st.Mode().IsRegular() && st.Mode()&0o100 != 0 {
		return bin, nil
	}
	sum, ok := sums[runtime.GOARCH]
	if !ok {
		return "", fmt.Errorf("Flightradar24 makes fr24feed for amd64 and arm64, not %s", runtime.GOARCH)
	}
	deb, err := download(ctx, Repo+"fr24feed_"+Version+"_"+runtime.GOARCH+".deb", sum)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".fr24feed-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := unpack(deb, tmp); err != nil {
		return "", fmt.Errorf("fr24feed's package: %w", err)
	}
	final := filepath.Dir(bin)
	_ = os.RemoveAll(final) // a broken earlier attempt
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return bin, nil
}

func download(ctx context.Context, url, sum string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching fr24feed from Flightradar24: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetching fr24feed from Flightradar24: %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPackage+1))
	if err != nil {
		return nil, fmt.Errorf("fetching fr24feed from Flightradar24: %w", err)
	}
	if len(raw) > maxPackage {
		return nil, errors.New("fr24feed's package is larger than expected")
	}
	if got := sha256.Sum256(raw); hex.EncodeToString(got[:]) != sum {
		return nil, errors.New("fr24feed's package does not match its SHA-256 and was not used")
	}
	return raw, nil
}

// unpack takes fr24feed and its license texts out of a Debian package (an ar archive holding
// data.tar.gz) into dir.
func unpack(deb []byte, dir string) error {
	data, err := arMember(deb, "data.tar.gz")
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	tr := tar.NewReader(zr)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		// only plain files, and never one that climbs out of the package: what is written goes
		// to fixed names under dir (fr24feed, licences/<base name>), but a name with .. is not
		// even looked at
		if h.Typeflag != tar.TypeReg || strings.Contains(h.Name, "..") {
			continue
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		var dst string
		var mode os.FileMode = 0o644
		switch {
		case name == "usr/bin/fr24feed":
			dst, mode, found = filepath.Join(dir, "fr24feed"), 0o755, true
		case path.Dir(name) == "usr/share/fr24/licences":
			if err := os.MkdirAll(filepath.Join(dir, "licences"), 0o755); err != nil {
				return err
			}
			dst = filepath.Join(dir, "licences", path.Base(name))
		default:
			continue
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(tr, maxPackage))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	if !found {
		return errors.New("no usr/bin/fr24feed in it")
	}
	return nil
}

// arMember returns one member of an ar archive (the common format Debian packages use).
func arMember(ar []byte, want string) ([]byte, error) {
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(ar, []byte(magic)) {
		return nil, errors.New("not a Debian package")
	}
	for off := len(magic); off+60 <= len(ar); {
		h := ar[off : off+60]
		name := strings.TrimSuffix(strings.TrimSpace(string(h[0:16])), "/")
		// at most 10 digits, so it fits an int on the 64-bit platforms Diphy runs on
		size, err := strconv.Atoi(strings.TrimSpace(string(h[48:58])))
		if err != nil || size < 0 || size > len(ar)-off-60 {
			return nil, errors.New("a damaged Debian package")
		}
		body := ar[off+60 : off+60+size]
		if name == want {
			return body, nil
		}
		off += 60 + size + size%2
	}
	return nil, fmt.Errorf("no %s in the package", want)
}
