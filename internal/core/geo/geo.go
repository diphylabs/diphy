// SPDX-License-Identifier: AGPL-3.0-or-later

// Package geo holds positions on the Earth: parsing a station's location and
// the distance between two points.
package geo

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// earthRadiusKm is the Earth's mean radius.
const earthRadiusKm = 6371.0

// Haversine is the great-circle distance in km between two points given in degrees.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	rad := math.Pi / 180
	dLat, dLon := (lat2-lat1)*rad, (lon2-lon1)*rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(a)))
}

// ParseLocation parses "latitude,longitude" in degrees, e.g. "52.31,4.77".
// An empty string is no location: nil, nil and no error.
func ParseLocation(s string) (lat, lon *float64, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil, nil
	}
	a, b, ok := strings.Cut(s, ",")
	la, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	lo, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if !ok || err1 != nil || err2 != nil || la < -90 || la > 90 || lo < -180 || lo > 180 {
		return nil, nil, fmt.Errorf("location %q: want latitude,longitude in degrees, e.g. 52.31,4.77", s)
	}
	return &la, &lo, nil
}

// FormatLocation shows a location for the logs: "52.3105,4.7683", or "not set".
func FormatLocation(lat, lon *float64) string {
	if lat == nil || lon == nil {
		return "not set"
	}
	return strconv.FormatFloat(*lat, 'f', 4, 64) + "," + strconv.FormatFloat(*lon, 'f', 4, 64)
}
