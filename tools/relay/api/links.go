// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"diphy/internal/core/labs"
	"diphy/tools/relay/model"
)

// Links is how the linked displays are doing, for Labs' card: one works while the Relay
// is sending to it. Bluetooth not ready stops them all.
func (s *Server) Links() *labs.LinkUse {
	u := &labs.LinkUse{}
	var links []model.Link
	if err := s.DB.Find(&links).Error; err != nil {
		u.Fail(err.Error())
		return u
	}
	bt, problem := s.Manager.State()
	sessions := s.Manager.Sessions()
	for _, l := range links {
		u.Total++
		name := l.Name
		if name == "" {
			name = l.Address
		}
		ss, ok := sessions[l.Address]
		switch {
		case bt != "ready":
			if problem == "" {
				problem = "Bluetooth is " + bt + "."
			}
			u.Fail(problem)
		case ok && ss.State == "sending":
			u.Working++
		case ok && ss.Error != "":
			u.Fail(name + ": " + ss.Error)
		case ok:
			u.Fail(name + ": " + ss.State)
		default:
			u.Fail(name + " is not in reach.")
		}
	}
	return u
}
