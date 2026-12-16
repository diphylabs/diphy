// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "diphy/internal/core/labs"

// Links is how the aircraft trackers turned on are doing, for Labs' card. So far only
// Flightradar24: it works while fr24feed runs and says it is connected.
func (s *Server) Links() *labs.LinkUse {
	u := &labs.LinkUse{}
	if !s.masked().FR24.Enabled {
		return u
	}
	u.Total++
	st := s.FR24.Status()
	switch {
	case st.State == "running" && st.Feed != nil && st.Feed.Status == "connected":
		u.Working++
	case st.Error != "":
		u.Fail("Flightradar24: " + st.Error)
	case s.Bridge.Status().Error != "":
		u.Fail(s.Bridge.Status().Error)
	default:
		u.Fail("Flightradar24 is not connected yet.")
	}
	return u
}
