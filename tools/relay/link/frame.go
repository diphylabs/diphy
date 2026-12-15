// SPDX-License-Identifier: AGPL-3.0-or-later

// Package link is how the Relay talks to its displays over Bluetooth LE. A display
// (firmware/relay, a Seeed XIAO ESP32) is a GATT server with two characteristics:
// Info, which it fills with what it is and where it stands, and Inbox, which the
// Relay writes frames to. A frame is JSON signed with a key made from the link
// code the display shows on its setup page, so nobody else nearby can write to it.
package link

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"tinygo.org/x/bluetooth"
)

// The Relay service and its characteristics (the same in firmware/relay/src/main.cpp).
var (
	ServiceUUID = mustUUID("5bcf0000-3cc4-499a-935e-034325afac79")
	InfoUUID    = mustUUID("5bcf0001-3cc4-499a-935e-034325afac79")
	InboxUUID   = mustUUID("5bcf0002-3cc4-499a-935e-034325afac79")
)

// NamePrefix starts the name a display advertises: "Diphy Relay A1B2".
const NamePrefix = "Diphy Relay"

func mustUUID(s string) bluetooth.UUID {
	u, err := bluetooth.ParseUUID(s)
	if err != nil {
		panic(err)
	}
	return u
}

// Info is what a display says about itself (its Info characteristic).
type Info struct {
	V     int    `json:"v"`
	ID    string `json:"id"`   // from its MAC: A1B2C3
	Name  string `json:"name"` // what it was called in setup
	FW    string `json:"fw"`
	Nonce string `json:"n"`    // new at every boot; frames must carry it
	Last  int64  `json:"last"` // the newest item it holds
	Items int    `json:"items"`
	IP    string `json:"ip"`
	Host  string `json:"host"` // its mDNS name: diphy-relay-a1b2.local
	WiFi  string `json:"wifi"` // ok | connecting | setup
	Auth  string `json:"auth"` // none | ok | bad: whether our last frame checked out
}

// Frame is one write to a display: new items, and the status when it changed.
type Frame struct {
	Nonce  string `json:"n"`
	Seq    int64  `json:"s"`   // grows with every frame, so an old one cannot be replayed
	Now    int64  `json:"now"` // Labs' clock (Unix seconds): displays have no clock of their own
	Status any    `json:"status,omitempty"`
	Items  any    `json:"items,omitempty"`
}

// MacLen is how much of the HMAC-SHA256 goes after the JSON.
const MacLen = 16

// The first byte of every chunk written to Inbox.
const (
	chunkFirst = 0x01
	chunkLast  = 0x02
)

// NormalizeCode keeps the letters and digits of a link code, in capitals:
// "k7qm-2xpa r9td" is K7QM2XPAR9TD.
func NormalizeCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ErrCode is a link code that cannot be one: displays make twelve characters.
var ErrCode = errors.New("a link code has 12 letters and digits, as the display's setup page shows it")

// Key is the signing key of a link code.
func Key(code string) ([]byte, error) {
	c := NormalizeCode(code)
	if len(c) != 12 {
		return nil, ErrCode
	}
	k := sha256.Sum256([]byte("diphy-relay:" + c))
	return k[:], nil
}

// Seal writes a frame as JSON followed by its MAC.
func Seal(key []byte, f Frame) ([]byte, error) {
	raw, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	m.Write(raw)
	return m.Sum(raw)[:len(raw)+MacLen], nil
}

// Open checks a sealed frame and returns its JSON (the displays do the same).
func Open(key, sealed []byte) ([]byte, bool) {
	if len(sealed) < MacLen {
		return nil, false
	}
	raw, mac := sealed[:len(sealed)-MacLen], sealed[len(sealed)-MacLen:]
	m := hmac.New(sha256.New, key)
	m.Write(raw)
	return raw, hmac.Equal(m.Sum(nil)[:MacLen], mac)
}

// Chunks cuts a sealed frame into writes of at most size bytes, each starting
// with a byte that marks the first and the last.
func Chunks(sealed []byte, size int) [][]byte {
	n := max(size-1, 1)
	var out [][]byte
	for i := 0; i < len(sealed) || i == 0; i += n {
		end := min(i+n, len(sealed))
		var flag byte
		if i == 0 {
			flag |= chunkFirst
		}
		if end == len(sealed) {
			flag |= chunkLast
		}
		out = append(out, append([]byte{flag}, sealed[i:end]...))
	}
	return out
}
