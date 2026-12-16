// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"diphy/internal/core/labs"
	"diphy/tools/vesselfeeds/relay"
)

// Links is how the trackers turned on are doing, for Labs' card: one works while Vessels
// streams its vessels and sending to it raises no error.
func (s *Server) Links() *labs.LinkUse {
	st := s.current()
	stream, dests := s.Relay.Status()
	u := &labs.LinkUse{}
	for _, n := range relay.Networks {
		if !st.Networks[n.ID].Enabled {
			continue
		}
		u.Total++
		switch d := dests[n.ID]; {
		case d.Error != "":
			u.Fail(n.Name + ": " + d.Error)
		case stream.Radio == "":
			if stream.Error != "" {
				u.Fail(stream.Error)
			} else {
				u.Fail("Waiting for vessels from Vessels.")
			}
		default:
			u.Working++
		}
	}
	return u
}
