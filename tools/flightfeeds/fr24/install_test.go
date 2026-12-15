// SPDX-License-Identifier: AGPL-3.0-or-later

package fr24

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeDeb builds a Debian package as Flightradar24's are laid out: an ar archive with
// debian-binary, control.tar.gz and data.tar.gz (GNU member names, ending in /).
func fakeDeb(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	zw := gzip.NewWriter(&data)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = zw.Close()
	var ar bytes.Buffer
	ar.WriteString("!<arch>\n")
	for _, m := range []struct {
		name string
		body []byte
	}{{"debian-binary/", []byte("2.0\n")}, {"control.tar.gz/", []byte("x")}, {"data.tar.gz/", data.Bytes()}} {
		fmt.Fprintf(&ar, "%-16s%-12s%-6s%-6s%-8s%-10d`\n", m.name, "0", "0", "0", "100644", len(m.body))
		ar.Write(m.body)
		if len(m.body)%2 == 1 {
			ar.WriteByte('\n')
		}
	}
	return ar.Bytes()
}

func TestInstall(t *testing.T) {
	deb := fakeDeb(t, map[string]string{
		"./etc/fr24feed.ini":                               "",
		"./usr/bin/fr24feed":                               "#!/bin/sh\necho fr24feed\n",
		"./usr/share/fr24/licences/LICENSE.fr24feed.txt":   "fr24feed license",
		"./usr/share/fr24/licences/../../../../etc/passwd": "outside",
	})
	sum := sha256.Sum256(deb)
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/fr24feed_"+Version+"_"+runtime.GOARCH+".deb" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(deb)
	}))
	defer srv.Close()
	defer func(repo string, s map[string]string) { Repo, sums = repo, s }(Repo, sums)
	Repo = srv.URL + "/"
	sums = map[string]string{runtime.GOARCH: hex.EncodeToString(sum[:])}

	dir := t.TempDir()
	bin, err := Install(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if bin != Installed(dir) {
		t.Fatalf("installed at %s", bin)
	}
	if st, err := os.Stat(bin); err != nil || st.Mode()&0o100 == 0 {
		t.Fatalf("not executable: %v", err)
	}
	if raw, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "licences", "LICENSE.fr24feed.txt")); string(raw) != "fr24feed license" {
		t.Fatalf("license %q", raw)
	}
	if _, err := os.Stat(filepath.Join(dir, "etc")); err == nil {
		t.Fatal("a path outside licences/ was written")
	}
	// Installed once: the next call downloads nothing.
	if _, err := Install(context.Background(), dir); err != nil || requests != 1 {
		t.Fatalf("second install: %v, %d requests", err, requests)
	}

	// A package that does not match its sum is not used.
	sums = map[string]string{runtime.GOARCH: hex.EncodeToString(make([]byte, 32))}
	if _, err := Install(context.Background(), t.TempDir()); err == nil {
		t.Fatal("a package with the wrong SHA-256 was installed")
	}
}
