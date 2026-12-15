// SPDX-License-Identifier: AGPL-3.0-or-later

package acdb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFetchTypes(t *testing.T) {
	body := `[{"Designator":"B738","ManufacturerCode":"BOEING","ModelFullName":"737-800"}]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	defer func(u string) { TypesURL = u }(TypesURL)
	TypesURL = srv.URL

	path := filepath.Join(t.TempDir(), "types", "doc8643.json")
	n, err := FetchTypes(context.Background(), path)
	if err != nil || n != 1 {
		t.Fatalf("FetchTypes: %d %v", n, err)
	}

	// A database built without the types picks them up once they are fetched.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "4.json"), []byte(`{"CA2D1":{"r":"OO-ABC","t":"B738"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Open(dir)
	if in, _ := d.Lookup("4CA2D1"); in.TypeName != "" {
		t.Fatalf("type name before the types were fetched: %q", in.TypeName)
	}
	d.UseTypes(path)
	if in, _ := d.Lookup("4CA2D1"); in.TypeName != "Boeing 737-800" {
		t.Fatalf("type name %q", in.TypeName)
	}

	// An answer that is not a list of types leaves the saved file as it was.
	body = `<html>maintenance</html>`
	if _, err := FetchTypes(context.Background(), path); err == nil {
		t.Fatal("an HTML page was taken for the types")
	}
	if raw, _ := os.ReadFile(path); len(raw) == 0 || raw[0] != '[' {
		t.Fatalf("saved file replaced: %q", raw)
	}
}
