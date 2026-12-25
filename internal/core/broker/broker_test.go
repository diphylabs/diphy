// SPDX-License-Identifier: AGPL-3.0-or-later

package broker

import (
	"errors"
	"testing"
	"time"

	"diphy/internal/core/models"
	"diphy/internal/core/sdr"
)

func TestLeases(t *testing.T) {
	b := New(nil)
	if _, err := b.Acquire("hackrf-0", "observatory", "sweep"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown device: got %v", err)
	}
	if _, err := b.Register(Spec{Name: "hackrf-0", Driver: "hackrf"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Acquire("hackrf-0", "", "sweep"); err == nil {
		t.Fatal("lease without holder accepted")
	}
	if _, err := b.Acquire("hackrf-0", "observatory", "sweep"); err != nil {
		t.Fatal(err)
	}
	// Same holder: re-acquiring renews and changes the mode.
	if l, err := b.Acquire("hackrf-0", "observatory", "capture"); err != nil || l.Mode != "capture" {
		t.Fatalf("re-acquire: %+v %v", l, err)
	}
	// Another holder: busy, and told who has it.
	l, err := b.Acquire("hackrf-0", "adsb", "decode")
	if !errors.Is(err, ErrBusy) || l.Holder != "observatory" {
		t.Fatalf("conflict: %+v %v", l, err)
	}
	if err := b.Release("hackrf-0", "adsb"); !errors.Is(err, ErrBusy) {
		t.Fatalf("release by non-holder: %v", err)
	}
	if err := b.Release("hackrf-0", "observatory"); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.LeaseOf("hackrf-0"); ok {
		t.Fatal("lease survived release")
	}
	if _, err := b.Acquire("hackrf-0", "adsb", "decode"); err != nil {
		t.Fatalf("free device: %v", err)
	}
	if err := b.Release("rtl-0", "adsb"); err != nil {
		t.Fatalf("releasing a free device: %v", err)
	}
}

func TestLeaseExpires(t *testing.T) {
	b := New(nil)
	now := time.Now()
	b.now = func() time.Time { return now }
	b.Register(Spec{Name: "rtl-0", Driver: "rtlsdr"})
	if _, err := b.Acquire("rtl-0", "observatory", "sweep"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(LeaseTTL - time.Second)
	if _, err := b.Acquire("rtl-0", "adsb", "decode"); !errors.Is(err, ErrBusy) {
		t.Fatalf("lease should still hold: %v", err)
	}
	now = now.Add(2 * time.Second) // the holder stopped renewing
	if _, err := b.Acquire("rtl-0", "adsb", "decode"); err != nil {
		t.Fatalf("expired lease should free the radio: %v", err)
	}
}

func TestOfflineDropsLease(t *testing.T) {
	b := New(nil)
	b.Register(Spec{Name: "rtl-0", Driver: "rtlsdr", Remote: true, Owner: "observatory"})
	if _, err := b.Acquire("rtl-0", "observatory", "sweep"); err != nil {
		t.Fatal(err)
	}
	b.ToolGone("observatory")
	if _, ok := b.LeaseOf("rtl-0"); ok {
		t.Fatal("gone tool kept its lease")
	}
	if _, err := b.Acquire("rtl-0", "observatory", "sweep"); err == nil {
		t.Fatal("leased an offline device")
	}
	devs := b.Devices()
	if len(devs) != 1 || devs[0].Online || devs[0].Lease != nil {
		t.Fatalf("inventory: %+v", devs)
	}
	if n, ok := b.NameOf(b.DeviceID("rtl-0")); !ok || n != "rtl-0" {
		t.Fatalf("NameOf: %q %v", n, ok)
	}
}

// A radio on a radio host goes only to the tool it is assigned to, and moves
// between tools by reassignment: the old holder lets go, the new one takes it.
func TestAssignmentHandover(t *testing.T) {
	b := New(nil)
	host := models.RadioHost{ID: 7, Name: "mac", Address: "host.docker.internal:55132"}
	args := "driver=remote,remote=tcp://host.docker.internal:55132,remote:driver=hackrf,serial=0000000000000000a06063c8"
	if err := b.Discovered(host, []Found{{Kind: "hackrf", Serial: "0000000000000000a06063c8", Label: "HackRF One", Args: args}}, true); err != nil {
		t.Fatal(err)
	}
	const name = "hackrf-a06063c8"
	if _, err := b.Acquire(name, "observatory", "sweep"); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("unassigned radio leased: %v", err)
	}
	if _, err := b.Assign(name, "observatory"); err != nil {
		t.Fatal(err)
	}
	if got := b.AssignedTo("observatory"); len(got) != 1 || got[0].Args != args {
		t.Fatalf("assigned list: %+v", got)
	}
	if _, err := b.Acquire(name, "observatory", "sweep"); err != nil {
		t.Fatal(err)
	}
	b.Report("observatory", []sdr.Status{{Name: name, State: "scanning", LastRow: time.Now()}})
	if d := b.Devices()[0]; !d.Connected || d.Status == nil {
		t.Fatalf("reported scanning but not connected: %+v", d)
	}

	// Switch to another tool: it cannot take the radio until the observatory lets go.
	b.Assign(name, "aircraft")
	if len(b.AssignedTo("observatory")) != 0 {
		t.Fatal("observatory still sees the radio")
	}
	if _, err := b.Acquire(name, "aircraft", "decode"); !errors.Is(err, ErrBusy) {
		t.Fatalf("handover before release: %v", err)
	}
	if _, err := b.Acquire(name, "observatory", "sweep"); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("old holder renewed after reassignment: %v", err)
	}
	b.Release(name, "observatory")
	if _, err := b.Acquire(name, "aircraft", "decode"); err != nil {
		t.Fatalf("handover after release: %v", err)
	}
	// The old holder's last report does not make the radio look connected for the new one.
	if d := b.Devices()[0]; d.Connected || d.Status != nil {
		t.Fatalf("stale report from the old holder: %+v", d)
	}
	b.Report("observatory", []sdr.Status{{Name: name, State: "scanning", LastRow: time.Now()}})
	if d := b.Devices()[0]; d.Connected {
		t.Fatal("report from a tool without the lease accepted")
	}
	b.Report("aircraft", []sdr.Status{{Name: name, State: "decoding", LastRow: time.Now(), Unit: "messages"}})
	if d := b.Devices()[0]; !d.Connected || d.Status.State != "decoding" {
		t.Fatalf("decoding radio not connected: %+v", d)
	}
	// Without a lease, the assigned tool still says why it waits.
	b.Release(name, "aircraft")
	b.Report("aircraft", []sdr.Status{{Name: name, State: "waiting", Error: "settings: bad gain"}})
	if d := b.Devices()[0]; d.Connected || d.Status == nil || d.Status.Error != "settings: bad gain" {
		t.Fatalf("waiting radio: %+v", d)
	}

	// The host loses the radio (unplugged): offline, lease gone.
	b.Discovered(host, nil, true)
	if d := b.Devices()[0]; d.Online || d.Lease != nil {
		t.Fatalf("unplugged radio: %+v", d)
	}
	// Attached devices cannot be reassigned.
	b.Register(Spec{Name: "simulator", Driver: "simulator", Owner: "observatory"})
	if _, err := b.Assign("simulator", "aircraft"); err == nil {
		t.Fatal("attached device reassigned")
	}
}

// Only a radio that is gone can be forgotten; if its host offers it again, it comes back as new.
func TestForget(t *testing.T) {
	b := New(nil)
	host := models.RadioHost{ID: 3, Name: "mac", Address: "host.docker.internal:55132"}
	found := []Found{{Kind: "rtlsdr", Serial: "00001090", Args: "driver=remote,remote=tcp://host.docker.internal:55132,remote:driver=rtlsdr,serial=00001090"}}
	const name = "rtlsdr-00001090"
	if err := b.Forget(name); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown radio: %v", err)
	}
	b.Discovered(host, found, true)
	b.Assign(name, "aircraft")
	if err := b.Forget(name); !errors.Is(err, ErrInUse) {
		t.Fatalf("online radio forgotten: %v", err)
	}
	b.Register(Spec{Name: "rtl-0", Driver: "rtlsdr", Owner: "observatory"})
	b.Acquire("rtl-0", "observatory", "sweep")
	b.online["rtl-0"] = false // gone, but the lease has not been dropped yet
	if err := b.Forget("rtl-0"); !errors.Is(err, ErrInUse) {
		t.Fatalf("held radio forgotten: %v", err)
	}
	b.Release("rtl-0", "observatory")
	if err := b.Forget("rtl-0"); err != nil {
		t.Fatal(err)
	}

	b.Discovered(host, nil, true) // unplugged
	if err := b.Forget(name); err != nil {
		t.Fatal(err)
	}
	if devs := b.Devices(); len(devs) != 0 {
		t.Fatalf("still in the inventory: %+v", devs)
	}
	b.Discovered(host, found, true) // plugged in again
	if devs := b.Devices(); len(devs) != 1 || !devs[0].Online || devs[0].AssignedTo != "" {
		t.Fatalf("rediscovered: %+v", devs)
	}
}

func TestRadioName(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"hackrf", "0000000000000000a06063c8dd2f5d4f"}: "hackrf-dd2f5d4f",
		{"rtlsdr", "00000001"}:                         "rtlsdr-00000001",
		{"diphysim", "sim-a"}:                          "diphysim-sim-a",
		{"rtlsdr", ""}:                                 "rtlsdr-0",
	} {
		if got := radioName(in[0], in[1]); got != want {
			t.Errorf("radioName(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

// A radio's last_seen in the inventory follows its data, not only the database.
func TestTouchUpdatesInventory(t *testing.T) {
	b := New(nil)
	if _, err := b.Register(Spec{Name: "rtl-0", Driver: "rtlsdr"}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 5, 9, 30, 0, 0, time.UTC)
	b.Touch("rtl-0", at)
	b.Touch("rtl-0", at.Add(-time.Minute)) // an older stamp never moves it back
	for _, d := range b.Devices() {
		if d.Name == "rtl-0" && !d.LastSeen.Equal(at) {
			t.Errorf("last_seen %v, want %v", d.LastSeen, at)
		}
	}
}

// A radio lent for a booking is the other tool's until then, and its own tool's
// again afterwards, without anyone assigning it back.
func TestLend(t *testing.T) {
	b := New(nil)
	now := time.Date(2026, 12, 26, 13, 59, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	host := models.RadioHost{ID: 1, Name: "shack"}
	if err := b.Discovered(host, []Found{{Kind: "rtlsdr", Serial: "00000001", Args: "driver=remote"}}, true); err != nil {
		t.Fatal(err)
	}
	const name = "rtlsdr-00000001"
	b.Assign(name, "observatory")
	b.Acquire(name, "observatory", "sweep")
	b.Lend(map[string]Loan{name: {Tool: "receiver", Until: now.Add(21 * time.Minute)}, "gone": {Tool: "receiver", Until: now.Add(time.Hour)}})
	if len(b.AssignedTo("observatory")) != 0 || len(b.AssignedTo("receiver")) != 1 {
		t.Fatal("the loan does not show in who may use it")
	}
	if _, err := b.Acquire(name, "observatory", "sweep"); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("its own tool renewed during the loan: %v", err)
	}
	if _, err := b.Acquire(name, "receiver", "booking"); !errors.Is(err, ErrBusy) {
		t.Fatalf("taken before the other let go: %v", err)
	}
	b.Release(name, "observatory")
	if _, err := b.Acquire(name, "receiver", "booking"); err != nil {
		t.Fatal(err)
	}
	b.Report("receiver", []sdr.Status{{Name: name, State: "recording"}})
	d := b.Devices()[0]
	if d.AssignedTo != "observatory" || d.Loan == nil || d.Loan.Tool != "receiver" || !d.Connected {
		t.Fatalf("lent radio: %+v", d)
	}
	now = now.Add(21 * time.Minute)
	if b.Devices()[0].Loan != nil || len(b.AssignedTo("observatory")) != 1 {
		t.Fatal("the loan did not end by itself")
	}
	b.Release(name, "receiver")
	if _, err := b.Acquire(name, "observatory", "sweep"); err != nil {
		t.Fatalf("back with its own tool: %v", err)
	}
	// A radio free for other apps goes back to nobody; a loan withdrawn ends at once.
	b.Release(name, "observatory")
	b.Assign(name, "")
	b.Lend(map[string]Loan{name: {Tool: "receiver", Until: now.Add(time.Hour)}})
	if _, err := b.Acquire(name, "receiver", "booking"); err != nil {
		t.Fatal(err)
	}
	b.Lend(nil)
	if _, err := b.Acquire(name, "receiver", "booking"); !errors.Is(err, ErrNotAssigned) {
		t.Fatalf("renewed after the loan was withdrawn: %v", err)
	}
}

func TestTag(t *testing.T) {
	b := New(nil)
	b.Register(Spec{Name: "rtl-0", Driver: "rtlsdr"})
	if d, err := b.Tag("rtl-0", "dual-band", " 144M-146M,  430M-440M "); err != nil || d.Antenna != "dual-band" || d.AntennaRanges != "144M-146M, 430M-440M" {
		t.Fatalf("%+v %v", d, err)
	}
	if b.Devices()[0].Antenna != "dual-band" {
		t.Error("not in the inventory")
	}
	if _, err := b.Tag("rtl-0", "bedspring", ""); err == nil {
		t.Error("an unknown antenna accepted")
	}
	if _, err := b.Tag("gone", "loop", ""); !errors.Is(err, ErrUnknown) {
		t.Errorf("a radio that is not there: %v", err)
	}
	if d, err := b.Tag("rtl-0", "", ""); err != nil || d.Antenna != "" {
		t.Errorf("untagged: %+v %v", d, err)
	}
}
