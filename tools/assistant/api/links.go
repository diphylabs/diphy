// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import "diphy/internal/core/labs"

// Links is how the model server is doing, for Labs' card: it works once it answers with
// the chosen model. The Assistant answers from the Handbook without one, so with the
// analysis turned off there is nothing to link (nil) and its card shows it running.
func (s *Server) Links() *labs.LinkUse {
	if !s.settings().Enabled {
		return nil
	}
	u := &labs.LinkUse{Total: 1}
	const only = "Answering from the Handbook only. "
	switch st := s.Remote.Status(); {
	case st.State == "ready":
		u.Working++
	case st.Error != "":
		u.Fail(only + "The model server: " + st.Error)
	case st.State == "unreachable":
		u.Fail(only + "The model server does not answer.")
	case st.State == "nomodel":
		u.Fail(only + "The model server does not have the chosen model.")
	default:
		u.Fail(only + "The model is loading.")
	}
	return u
}
