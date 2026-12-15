// SPDX-License-Identifier: AGPL-3.0-or-later

// Package httpx holds the small HTTP helpers every tool's API uses.
package httpx

import (
	"encoding/json"
	"net/http"
)

// WriteJSON answers with v as JSON. Answers are never cached: they describe the
// station as it is now.
func WriteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteErr answers with {"error": "..."}.
func WriteErr(w http.ResponseWriter, code int, err error) {
	WriteJSON(w, code, map[string]string{"error": err.Error()})
}
