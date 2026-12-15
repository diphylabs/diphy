// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build !linux

package main

import "tinygo.org/x/bluetooth"

// adapter is the Bluetooth adapter the Relay uses: there is only the one outside Linux.
func adapter() *bluetooth.Adapter { return bluetooth.DefaultAdapter }
