// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"

	"tinygo.org/x/bluetooth"
)

// adapter is the Bluetooth adapter the Relay uses: RELAY_ADAPTER (hci1, for a
// USB dongle beside the computer's own), else BlueZ's first.
func adapter() *bluetooth.Adapter {
	if id := os.Getenv("RELAY_ADAPTER"); id != "" {
		return bluetooth.NewAdapter(id)
	}
	return bluetooth.DefaultAdapter
}
