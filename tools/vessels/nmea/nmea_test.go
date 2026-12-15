// SPDX-License-Identifier: AGPL-3.0-or-later

package nmea

import "testing"

func TestHub(t *testing.T) {
	var h Hub
	a, b := h.Subscribe("rtlsdr-1"), h.Subscribe("rtlsdr-2")
	h.Publish("rtlsdr-1", []string{"!AIVDM,2,1,3,B,5…,0*0F", "!AIVDM,2,2,3,B,Q…,2*46"})
	if got := <-a.C; got != "!AIVDM,2,1,3,B,5…,0*0F" {
		t.Errorf("first sentence %q", got)
	}
	if got := <-a.C; got != "!AIVDM,2,2,3,B,Q…,2*46" {
		t.Errorf("second sentence %q", got)
	}
	if len(b.C) != 0 {
		t.Error("another radio's listener got the sentences")
	}
	h.Close("rtlsdr-1")
	if _, open := <-a.C; open {
		t.Error("listener kept after its radio went")
	}
	h.Unsubscribe(a) // already let go: no second close
	h.Unsubscribe(b)
	if _, open := <-b.C; open {
		t.Error("unsubscribed listener still open")
	}
}

func TestLagging(t *testing.T) {
	var h Hub
	s := h.Subscribe("r")
	for range cap(s.C) + 5 {
		h.Publish("r", []string{"x"})
	}
	if s.Dropped() != 5 {
		t.Errorf("dropped %d", s.Dropped())
	}
}
