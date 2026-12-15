// SPDX-License-Identifier: AGPL-3.0-or-later

// Package ism names the ISM devices rtl_433 decodes (weather stations, tyre
// sensors, meters, remotes ...) the same way in every tool, so the Sensors tool
// and the Receiver's sensor decoder add to one Logbook entry per device.
package ism

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ID formats an rtl_433 "id" (a number or a string) as text: "60", "0a1b2c3d".
// Large numbers stay whole ("4012345", not "4.012345e+06").
func ID(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case string:
		return strings.TrimSpace(x)
	}
	return strings.TrimSuffix(fmt.Sprintf("%v", v), ".0")
}

// Key is a device's entity key: "sensor/<model>/<id>".
func Key(model string, id any) string {
	k := "sensor/" + model + "/" + ID(id)
	if len(k) > 128 {
		k = k[:128]
	}
	return k
}

// Name is how a device is called: its model and id ("Nexus-TH #60").
func Name(model string, id any) string {
	if s := ID(id); s != "" {
		return model + " #" + s
	}
	return model
}
