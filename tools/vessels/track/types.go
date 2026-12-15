// SPDX-License-Identifier: AGPL-3.0-or-later

package track

// What an AIS message type says about the station that sent it.
func classOf(msgType int) string {
	switch msgType {
	case 1, 2, 3, 5, 27:
		return "A"
	case 18, 19, 24:
		return "B"
	case 4, 11:
		return "base"
	case 21:
		return "aton"
	case 9:
		return "sar"
	}
	return ""
}

// ShipType names an AIS ship type code, and the group the map colours it by:
// cargo, tanker, passenger, fishing, special (tugs, pilots, rescue, authorities),
// leisure (sailing and pleasure craft), fast (high-speed craft and WIG), other.
func ShipType(code int) (name, group string) {
	switch {
	case code >= 20 && code <= 29:
		return "Wing in ground", "fast"
	case code == 30:
		return "Fishing", "fishing"
	case code == 31 || code == 32:
		return "Towing", "special"
	case code == 33:
		return "Dredging", "special"
	case code == 34:
		return "Diving", "special"
	case code == 35:
		return "Military", "special"
	case code == 36:
		return "Sailing", "leisure"
	case code == 37:
		return "Pleasure craft", "leisure"
	case code >= 40 && code <= 49:
		return "High-speed craft", "fast"
	case code == 50:
		return "Pilot", "special"
	case code == 51:
		return "Search and rescue", "special"
	case code == 52:
		return "Tug", "special"
	case code == 53:
		return "Port tender", "special"
	case code == 54:
		return "Anti-pollution", "special"
	case code == 55:
		return "Law enforcement", "special"
	case code == 58:
		return "Medical transport", "special"
	case code >= 60 && code <= 69:
		return "Passenger", "passenger"
	case code >= 70 && code <= 79:
		return "Cargo", "cargo"
	case code >= 80 && code <= 89:
		return "Tanker", "tanker"
	case code >= 90 && code <= 99:
		return "Other", "other"
	}
	return "", "other"
}
