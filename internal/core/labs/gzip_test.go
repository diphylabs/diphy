// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzip(t *testing.T) {
	body := strings.Repeat(`{"signal":"amateur"}`, 200)
	h := Gzip(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, body)
		case "/png":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, body)
		case "/sniff":
			io.WriteString(w, "<!doctype html><p>"+body)
		}
	}))
	get := func(path, ae string) *http.Response {
		req := httptest.NewRequest("GET", path, nil)
		if ae != "" {
			req.Header.Set("Accept-Encoding", ae)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result()
	}
	res := get("/json", "gzip, deflate, br")
	if res.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("json not compressed: %v", res.Header)
	}
	zr, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); string(b) != body {
		t.Errorf("round trip: %d bytes", len(b))
	}
	if res := get("/sniff", "gzip"); res.Header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Errorf("sniffed html: %v", res.Header)
	}
	if res := get("/png", "gzip"); res.Header.Get("Content-Encoding") != "" {
		t.Errorf("png compressed: %v", res.Header)
	}
	if res := get("/json", ""); res.Header.Get("Content-Encoding") != "" {
		t.Errorf("compressed without Accept-Encoding: %v", res.Header)
	}
	if res := get("/json", "gzip;q=0"); res.Header.Get("Content-Encoding") != "" {
		t.Errorf("compressed with gzip;q=0: %v", res.Header)
	}
}
