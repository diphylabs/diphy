// SPDX-License-Identifier: AGPL-3.0-or-later

// Package nmea hands the AIS sentences each radio hears to whoever streams them
// (GET api/nmea), so far the Vessel trackers connector. Each listener follows one
// radio, and is let go when that radio stops decoding for Vessels.
package nmea

import "sync"

// Hub fans each radio's sentences out to its listeners.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[*Sub]struct{} // radio name → listeners
}

// Sub is one listener: its sentences arrive on C, which is closed when the radio goes.
type Sub struct {
	C       chan string
	radio   string
	dropped int64 // sentences skipped while the listener lagged behind
}

func (s *Sub) Dropped() int64 { return s.dropped }

// Subscribe follows a radio's sentences until Unsubscribe or the radio goes.
func (h *Hub) Subscribe(radio string) *Sub {
	s := &Sub{C: make(chan string, 1024), radio: radio}
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[string]map[*Sub]struct{}{}
	}
	if h.subs[radio] == nil {
		h.subs[radio] = map[*Sub]struct{}{}
	}
	h.subs[radio][s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Unsubscribe lets a listener go (its channel is closed if it was not already).
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s.radio][s]; ok {
		delete(h.subs[s.radio], s)
		close(s.C)
	}
}

// Publish hands a radio's sentences to its listeners. A listener that lags
// behind misses sentences rather than holding the decoder up.
func (h *Hub) Publish(radio string, sentences []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[radio] {
		for _, line := range sentences {
			select {
			case s.C <- line:
			default:
				s.dropped++
			}
		}
	}
}

// Close lets every listener of a radio go: it stopped decoding for Vessels.
func (h *Hub) Close(radio string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[radio] {
		close(s.C)
	}
	delete(h.subs, radio)
}
