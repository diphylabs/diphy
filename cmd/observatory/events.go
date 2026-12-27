// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"log/slog"
	"math"
	"os"
	"time"

	"diphy/internal/core/config"
	"diphy/internal/core/events"
	"diphy/internal/core/text"
	"diphy/tools/observatory/model"
	"diphy/tools/observatory/recordings"
)

// signalEvent turns an Observatory signal's lifecycle change into a Labs event
// about the signal's entity. signal.logged (someone picking it for the Logbook) and
// signal.named (someone naming it) are not times it was heard.
func signalEvent(kind string, s model.Signal, at time.Time) events.Event {
	name := s.Label
	if name == "" {
		name = s.Band
	}
	summary := map[string]string{
		"signal.new":        "New signal",
		"signal.active":     "Back on air",
		"signal.heard":      "On the air",
		"signal.idle":       "Went quiet",
		"signal.identified": "Identified",
		"signal.logged":     "Logged",
		"signal.unlogged":   "Unlogged",
		"signal.named":      "Named",
	}[kind]
	if name != "" {
		summary += ": " + name
	}
	if kind == "signal.identified" && s.IQSummary != "" {
		summary += " (" + s.IQSummary + ")"
	}
	// identity is what it was identified as, by its sweep spectrum, an IQ capture or
	// someone in the Observatory; empty while only its allocation is known.
	identity := ""
	if s.LabelLocked || (s.IdentSource != "band" && s.IdentSource != "") {
		identity = s.Label
	}
	attrs := events.JSON(map[string]any{"service": s.Service, "band": s.Band, "modulation": s.Modulation,
		"bandwidth_hz": s.BandwidthHz, "signal_id": s.ID, "label_locked": s.LabelLocked, "identity": identity})
	seen := at
	if kind == "signal.logged" || kind == "signal.unlogged" || kind == "signal.named" {
		seen = s.LastSeen
	}
	return events.Event{
		Time: at, Kind: kind, Source: "observatory", FreqHz: s.CenterHz, LevelDb: s.SNRDb,
		Summary: text.Truncate(summary, 255),
		Data: events.JSON(map[string]any{"signal_id": s.ID, "snr_db": s.SNRDb, "avg_dbm": s.AvgDbm, "duty": s.Duty,
			"device_id": s.DeviceID, "score": s.IdentScore, "source": s.IdentSource}),
		Entity: &events.Entity{Kind: "rf.signal", Key: fmt.Sprintf("observatory/signal/%d", s.ID), Name: text.Truncate(name, 128),
			Source: "observatory", FreqHz: s.CenterHz, Attrs: attrs, FirstSeen: s.FirstSeen, LastSeen: seen},
	}
}

// newRecordings is where the IQ of signals in the Logbook is kept: RECORDINGS_DIR,
// the oldest going first beyond RECORDINGS_MAX_MB. None is kept when the folder
// cannot be made.
func newRecordings() *recordings.Store {
	rs := &recordings.Store{Dir: config.Env("RECORDINGS_DIR", "/var/lib/diphy-observatory/recordings"), Recorder: "Diphy Labs Observatory " + version}
	rs.MaxBytes = int64(config.EnvInt("RECORDINGS_MAX_MB", 2000)) << 20
	if err := os.MkdirAll(rs.Dir, 0o755); err != nil {
		slog.Warn("IQ recordings not kept", "dir", rs.Dir, "err", err)
		rs.Dir = ""
	}
	return rs
}

// recordingEvent puts an IQ recording kept of a signal on its Logbook entry, with
// the link the Logbook downloads it from (through Labs). watch: the one it was recorded for, 0 for none.
func recordingEvent(s model.Signal, in recordings.Info, watch uint) events.Event {
	ev := signalEvent("signal.recording", s, in.Start)
	ev.Summary = fmt.Sprintf("IQ recording, %.1f s at %.0f kS/s", in.Seconds, in.RateHz/1e3)
	data := recordingData(in)
	data["signal_id"], data["name"], data["modulation"] = s.ID, s.Label, s.Modulation
	if watch != 0 {
		data["recorded_for"] = watch
	}
	ev.Data = events.JSON(data)
	return ev
}

// recordingData is what the event of a recording says of its file.
func recordingData(in recordings.Info) map[string]any {
	return map[string]any{"file": in.Name + ".sigmf", "url": tool.Path + "api/recordings/" + in.Name + ".sigmf",
		"seconds": math.Round(in.Seconds*10) / 10, "bytes": in.Bytes, "rate_hz": in.RateHz, "datatype": in.Datatype}
}

// truncate shortens s to at most n bytes without splitting a character.
