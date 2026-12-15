// SPDX-License-Identifier: AGPL-3.0-or-later

package acdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// TypesURL is where ICAO serves its aircraft type designators (Doc 8643), as JSON, to a POST.
var TypesURL = "https://doc8643.icao.int/external/aircrafttypes"

const (
	typesMaxAge   = 30 * 24 * time.Hour
	typesMaxBytes = 32 << 20
)

// KeepTypes fetches ICAO's type designators into path for the station, and fetches them again
// once they are a month old. They are not shipped in the image: the station downloads them from
// ICAO for its own use. Without internet Aircraft shows type codes only (A320, not Airbus A-320),
// and it keeps trying every hour. d reads the new file as soon as it is saved. Runs until ctx is done.
func KeepTypes(ctx context.Context, d *DB, path string) {
	if fresh(path) {
		d.UseTypes(path)
	}
	warned := false
	for {
		wait := time.Hour
		if !fresh(path) {
			n, err := FetchTypes(ctx, path)
			switch {
			case err != nil && ctx.Err() == nil:
				if !warned {
					slog.Info("ICAO's aircraft types not fetched, showing type codes only; trying again every hour", "err", err)
					warned = true
				}
			case err == nil:
				warned = false
				slog.Info("fetched ICAO's aircraft types", "types", n)
				d.UseTypes(path)
			}
		} else if _, err := os.Stat(path); err == nil {
			d.UseTypes(path) // a file another run saved
			wait = 24 * time.Hour
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// fresh tells whether path holds types fetched in the last month.
func fresh(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Size() > 0 && time.Since(st.ModTime()) < typesMaxAge
}

// FetchTypes downloads Doc 8643 into path (replacing it only with a list that reads), and says
// how many rows it holds.
func FetchTypes(ctx context.Context, path string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// An empty POST: ICAO answers 411 to one without Content-Length: 0.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TypesURL, http.NoBody)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("ICAO answered %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, typesMaxBytes+1))
	if err != nil {
		return 0, err
	}
	if len(raw) > typesMaxBytes {
		return 0, errors.New("ICAO's answer is too large")
	}
	var rows []struct{ Designator string }
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) || json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return 0, errors.New("ICAO's answer is not a list of aircraft types")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return 0, err
	}
	return len(rows), os.Rename(tmp, path)
}
