// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"testing"
	"time"

	"diphy/internal/core/booking"
	"diphy/internal/core/broker"
	"diphy/internal/core/models"
)

// A lent radio goes to the Receiver with its job, without its own tool's settings,
// and is back with that tool, and them, once the loan is over.
func TestAssignedWithLoan(t *testing.T) {
	b := broker.New(nil)
	if err := b.Discovered(models.RadioHost{ID: 1, Name: "shack"}, []broker.Found{{Kind: "hackrf", Serial: "0a", Args: "driver=remote"}}, true); err != nil {
		t.Fatal(err)
	}
	s := &Server{Broker: b}
	b.Assign("hackrf-0a", "observatory")
	gain := `{"gain":"20"}`
	if _, err := b.Configure("hackrf-0a", nil, &gain); err != nil {
		t.Fatal(err)
	}
	b.Lend(map[string]broker.Loan{"hackrf-0a": {Tool: "receiver", Until: time.Now().Add(time.Minute), Job: booking.Job{Run: 7, Name: "Fax"}}})
	got := s.assigned("receiver")
	if len(got) != 1 || got[0].Booking == nil || got[0].Booking.Run != 7 || len(got[0].Settings) != 0 || len(s.assigned("observatory")) != 0 {
		t.Fatalf("lent: %+v", got)
	}
	b.Lend(nil)
	got = s.assigned("observatory")
	if len(got) != 1 || got[0].Booking != nil || got[0].Settings["gain"] != "20" || len(s.assigned("receiver")) != 0 {
		t.Fatalf("back: %+v", got)
	}
}
