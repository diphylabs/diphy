// SPDX-License-Identifier: AGPL-3.0-or-later

// Package broker owns the radios: the inventory of devices known to Diphy Labs,
// which tool each radio is assigned to, and exclusive leases so two tools never
// drive the same radio at once.
//
// Radios come from two places:
//   - radio hosts (SoapySDRServer): found by discovery, reached by tools over
//     SoapyRemote, and assigned to a tool by the user (or left free for other apps);
//   - attached devices registered by a tool itself (its built-in simulator, or a
//     scanner streamed in by one of its agents).
//
// Leases expire unless renewed, so a tool that dies gives its radios back.
//
// A radio can also be lent for a time (Lend): until then it counts as assigned to
// the tool it is lent to, and then to its own again. The assignment itself never
// changes, so nothing has to be put back, not even after a restart.
package broker

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"diphy/internal/core/antenna"
	"diphy/internal/core/booking"
	"diphy/internal/core/models"
	"diphy/internal/core/sdr"
)

var (
	// ErrBusy is returned when a device is leased by another holder.
	ErrBusy = errors.New("device is busy")
	// ErrUnknown is returned for a device the broker has never seen.
	ErrUnknown = errors.New("unknown device")
	// ErrNotAssigned is returned when a tool asks for a radio assigned to someone else.
	ErrNotAssigned = errors.New("radio is not assigned to this tool")
	// ErrInUse is returned when forgetting a radio that is online or held.
	ErrInUse = errors.New("radio is in use")
)

// LeaseTTL is how long a lease lasts without renewal.
const LeaseTTL = 20 * time.Second

// statusTTL: a tool's report about a radio counts for this long.
const statusTTL = 15 * time.Second

// Lease is exclusive use of one device by one holder (a tool).
type Lease struct {
	Device  string    `json:"device"`
	Holder  string    `json:"holder"` // e.g. "observatory"
	Mode    string    `json:"mode"`   // what the holder does with it: sweep, capture, decode ...
	Since   time.Time `json:"since"`
	Expires time.Time `json:"expires"`
}

// Loan is a radio lent to a tool for a booking, until a time.
type Loan struct {
	Tool  string      `json:"tool"`
	Until time.Time   `json:"until"`
	Job   booking.Job `json:"job"`
	// Settings are the booking's, over the radio's own when it is that tool's already.
	Settings map[string]string `json:"settings,omitempty"`
}

// Device is a device row with its live state.
type Device struct {
	models.Device
	Online    bool        `json:"online"`    // radio host reachable and radio present, or attached by a live tool
	Connected bool        `json:"connected"` // the radio answers: its holder reports data flowing
	Lease     *Lease      `json:"lease"`     // nil: free
	Status    *sdr.Status `json:"status"`    // the holder's last report (scanning, backoff, ...)
	Loan      *Loan       `json:"loan"`      // lent to another tool for a booking now; nil: with the tool it is assigned to
	Host      string      `json:"host,omitempty"`
	Owner     string      `json:"owner,omitempty"` // tool that registered an attached device
}

// Spec describes an attached device when a tool registers it.
type Spec struct {
	Name, Driver, Serial string
	Remote               bool
	Lo, Hi               float64
	Config               string // definition as JSON
	Owner                string // registering tool
	Offline              bool   // registered while unreachable (an agent's scanner after it disconnects)
}

// Found is a radio reported by a radio host's discovery.
type Found struct {
	Kind, Serial, Label, Args string
}

type report struct {
	st   sdr.Status
	at   time.Time
	tool string // who reported it: only the lease holder's word counts
}

type Broker struct {
	db *gorm.DB

	mu      sync.Mutex
	devices map[string]models.Device
	online  map[string]bool
	owner   map[string]string // attached device -> tool that registered it
	leases  map[string]*Lease
	loans   map[string]Loan
	reports map[string]report
	touched map[string]time.Time // last_seen written (at most once a minute per device)
	hosts   map[uint]string      // host id -> name (for display)
	now     func() time.Time
}

// New returns a broker persisting its inventory with db (nil: memory only, for tests).
func New(db *gorm.DB) *Broker {
	return &Broker{db: db, devices: map[string]models.Device{}, online: map[string]bool{}, owner: map[string]string{},
		leases: map[string]*Lease{}, reports: map[string]report{}, touched: map[string]time.Time{}, hosts: map[uint]string{}, now: time.Now}
}

// Load reads the stored inventory (everything starts offline until seen again).
func (b *Broker) Load() error {
	if b.db == nil {
		return nil
	}
	var rows []models.Device
	if err := b.db.Find(&rows).Error; err != nil {
		return err
	}
	var hosts []models.RadioHost
	b.db.Find(&hosts)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range rows {
		b.devices[d.Name] = d
	}
	for _, h := range hosts {
		b.hosts[h.ID] = h.Name
	}
	return nil
}

func (b *Broker) save(d *models.Device, cols map[string]any) error {
	if b.db == nil {
		return nil
	}
	return b.db.Model(&models.Device{}).Where("id = ?", d.ID).Updates(cols).Error
}

// Register upserts an attached device and marks it online.
func (b *Broker) Register(s Spec) (models.Device, error) {
	d := models.Device{Name: s.Name}
	if b.db != nil {
		err := b.db.Where(models.Device{Name: s.Name}).
			Assign(map[string]any{"driver": s.Driver, "serial": s.Serial, "remote": s.Remote, "lo_hz": s.Lo, "hi_hz": s.Hi, "config": s.Config}).
			FirstOrCreate(&d).Error
		if err != nil {
			return d, fmt.Errorf("register %s: %w", s.Name, err)
		}
	} else {
		b.mu.Lock()
		d = b.devices[s.Name]
		if d.ID == 0 {
			d.ID = uint(len(b.devices) + 1)
		}
		b.mu.Unlock()
		d.Name, d.Driver, d.Serial, d.Remote, d.LoHz, d.HiHz, d.Config = s.Name, s.Driver, s.Serial, s.Remote, s.Lo, s.Hi, s.Config
	}
	b.mu.Lock()
	b.devices[s.Name] = d
	b.online[s.Name] = !s.Offline
	if s.Offline {
		delete(b.leases, s.Name)
	}
	if s.Owner != "" {
		b.owner[s.Name] = s.Owner
	}
	b.mu.Unlock()
	return d, nil
}

// radioName names a discovered radio: its kind and the end of its serial ("hackrf-1a2b3c4d").
func radioName(kind, serial string) string {
	s := strings.ToLower(strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' {
			return r
		}
		return -1
	}, serial))
	if len(s) > 8 {
		s = s[len(s)-8:]
	}
	if s == "" {
		s = "0"
	}
	return kind + "-" + s
}

// Discovered records the radios a host offers now. Radios of that host that are
// gone go offline (and lose their lease). reachable=false takes them all offline.
func (b *Broker) Discovered(host models.RadioHost, found []Found, reachable bool) error {
	b.mu.Lock()
	b.hosts[host.ID] = host.Name
	b.mu.Unlock()
	seen := map[string]bool{}
	for _, f := range found {
		name := radioName(f.Kind, f.Serial)
		seen[name] = true
		b.mu.Lock()
		d, ok := b.devices[name]
		b.mu.Unlock()
		hid := host.ID
		if !ok {
			d = models.Device{Name: name, Driver: f.Kind, Serial: f.Serial, Remote: true, HostID: &hid, Args: f.Args, Label: f.Label}
			if b.db != nil {
				if err := b.db.Create(&d).Error; err != nil {
					return fmt.Errorf("add radio %s: %w", name, err)
				}
			} else {
				b.mu.Lock()
				d.ID = uint(len(b.devices) + 1)
				b.mu.Unlock()
			}
		} else if d.Args != f.Args || d.HostID == nil || *d.HostID != hid || d.Driver != f.Kind {
			// Moved to another host (or first seen on one): follow it, keeping the user's label and assignment.
			d.Args, d.HostID, d.Driver, d.Serial, d.Remote = f.Args, &hid, f.Kind, f.Serial, true
			if d.Label == "" {
				d.Label = f.Label
			}
			if err := b.save(&d, map[string]any{"args": d.Args, "host_id": hid, "driver": d.Driver, "serial": d.Serial, "remote": true, "label": d.Label}); err != nil {
				return err
			}
		}
		b.mu.Lock()
		b.devices[name] = d
		b.online[name] = reachable
		b.mu.Unlock()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, d := range b.devices {
		if d.HostID != nil && *d.HostID == host.ID && (!seen[name] || !reachable) {
			b.online[name] = false
			delete(b.leases, name)
		}
	}
	return nil
}

// HostRemoved takes a host's radios offline and forgets the host.
func (b *Broker) HostRemoved(id uint) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.hosts, id)
	for name, d := range b.devices {
		if d.HostID != nil && *d.HostID == id {
			b.online[name] = false
			delete(b.leases, name)
		}
	}
}

// Forget removes a radio that is no longer around from the inventory: offline and
// held by no tool. Should its host offer it again, discovery adds it back as new
// (unassigned, without its label and settings).
func (b *Broker) Forget(name string) error {
	b.mu.Lock()
	d, ok := b.devices[name]
	online, l := b.online[name], b.lease(name)
	b.mu.Unlock()
	switch {
	case !ok:
		return fmt.Errorf("%w %q", ErrUnknown, name)
	case online:
		return fmt.Errorf("%w: %s is online", ErrInUse, name)
	case l != nil:
		return fmt.Errorf("%w: %s is held by %s", ErrInUse, name, l.Holder)
	}
	if b.db != nil {
		if err := b.db.Delete(&models.Device{}, d.ID).Error; err != nil {
			return fmt.Errorf("forget radio %s: %w", name, err)
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.devices, name)
	delete(b.online, name)
	delete(b.owner, name)
	delete(b.leases, name)
	delete(b.reports, name)
	delete(b.touched, name)
	return nil
}

// ToolGone takes a tool's attached devices offline and ends all its leases.
func (b *Broker) ToolGone(tool string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for name, o := range b.owner {
		if o == tool {
			b.online[name] = false
		}
	}
	for name, l := range b.leases {
		if l.Holder == tool {
			delete(b.leases, name)
		}
	}
}

// DeviceID returns the database id of a device (0 if unknown).
func (b *Broker) DeviceID(name string) uint {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.devices[name].ID
}

// NameOf returns the name of the device with database id id.
func (b *Broker) NameOf(id uint) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for n, d := range b.devices {
		if d.ID == id {
			return n, true
		}
	}
	return "", false
}

// lease returns the live lease on device (expired ones are dropped). Called with b.mu held.
func (b *Broker) lease(device string) *Lease {
	l := b.leases[device]
	if l != nil && !l.Expires.IsZero() && b.now().After(l.Expires) {
		delete(b.leases, device)
		return nil
	}
	return l
}

// Acquire leases a device to holder for LeaseTTL. Acquiring a device the holder
// already has renews it (and updates the mode); one held by someone else fails
// with ErrBusy. A radio on a radio host only goes to the tool it is assigned to.
func (b *Broker) Acquire(device, holder, mode string) (Lease, error) {
	if holder == "" {
		return Lease{}, errors.New("lease needs a holder")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	d, ok := b.devices[device]
	if !ok {
		return Lease{}, fmt.Errorf("%w %q", ErrUnknown, device)
	}
	if !b.online[device] {
		return Lease{}, fmt.Errorf("device %q is offline", device)
	}
	if user := b.user(d); d.HostID != nil && user != holder {
		to := user
		if to == "" {
			to = "nobody (free for other apps)"
		}
		return Lease{}, fmt.Errorf("%w: %s is assigned to %s", ErrNotAssigned, device, to)
	}
	now := b.now()
	if l := b.lease(device); l != nil {
		if l.Holder != holder {
			return *l, fmt.Errorf("%w: %s is held by %s (%s) for %s now", ErrBusy, device, l.Holder, l.Mode, b.now().Sub(l.Since).Round(time.Second))
		}
		l.Mode, l.Expires = mode, now.Add(LeaseTTL)
		return *l, nil
	}
	l := &Lease{Device: device, Holder: holder, Mode: mode, Since: now, Expires: now.Add(LeaseTTL)}
	b.leases[device] = l
	return *l, nil
}

// Release ends holder's lease on device. Releasing a free device is not an error;
// releasing someone else's lease is.
func (b *Broker) Release(device, holder string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.lease(device)
	if l == nil {
		return nil
	}
	if l.Holder != holder {
		return fmt.Errorf("%w: %s is held by %s, not %s", ErrBusy, device, l.Holder, holder)
	}
	delete(b.leases, device)
	return nil
}

// LeaseOf returns the current lease on device, if any.
func (b *Broker) LeaseOf(device string) (Lease, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l := b.lease(device); l != nil {
		return *l, true
	}
	return Lease{}, false
}

// loan returns the loan a radio is on now. Called with b.mu held.
func (b *Broker) loan(device string) *Loan {
	l, ok := b.loans[device]
	if !ok || !b.now().Before(l.Until) {
		return nil
	}
	return &l
}

// user is the tool that may use a radio on a radio host now: the one it is lent
// to, else the one it is assigned to. Called with b.mu held.
func (b *Broker) user(d models.Device) string {
	if l := b.loan(d.Name); l != nil {
		return l.Tool
	}
	return d.AssignedTo
}

// Lend sets which radios are lent now, by name; the others are with their own
// tools. As with Assign, the tool that has a radio lets go on its next sync.
// Radios a tool attached itself cannot be lent.
func (b *Broker) Lend(loans map[string]Loan) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loans = map[string]Loan{}
	for name, l := range loans {
		if d, ok := b.devices[name]; ok && d.HostID != nil {
			b.loans[name] = l
		}
	}
}

// Assign gives a radio to a tool ("" = nobody: free for other apps). The current
// holder sees the change on its next sync and lets go; the new tool then takes it.
func (b *Broker) Assign(device, tool string) (models.Device, error) {
	b.mu.Lock()
	d, ok := b.devices[device]
	b.mu.Unlock()
	if !ok {
		return d, fmt.Errorf("%w %q", ErrUnknown, device)
	}
	if d.HostID == nil {
		return d, fmt.Errorf("%s is attached to %s and cannot be reassigned", device, b.ownerOf(device))
	}
	d.AssignedTo = tool
	if err := b.save(&d, map[string]any{"assigned_to": tool}); err != nil {
		return d, err
	}
	b.mu.Lock()
	b.devices[device] = d
	b.mu.Unlock()
	return d, nil
}

func (b *Broker) ownerOf(device string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if o := b.owner[device]; o != "" {
		return o
	}
	return "a tool"
}

// Configure sets a radio's label and/or its settings (JSON) for the tool it is assigned to.
func (b *Broker) Configure(device string, label, settings *string) (models.Device, error) {
	b.mu.Lock()
	d, ok := b.devices[device]
	b.mu.Unlock()
	if !ok {
		return d, fmt.Errorf("%w %q", ErrUnknown, device)
	}
	cols := map[string]any{}
	if label != nil {
		d.Label, cols["label"] = *label, *label
	}
	if settings != nil {
		d.Settings, cols["settings"] = *settings, *settings
	}
	if len(cols) > 0 {
		if err := b.save(&d, cols); err != nil {
			return d, err
		}
	}
	b.mu.Lock()
	b.devices[device] = d
	b.mu.Unlock()
	return d, nil
}

// Tag says which antenna is on a radio ("" for not known), and where it works when
// that is not where its type does.
func (b *Broker) Tag(device, typ, ranges string) (models.Device, error) {
	ranges = strings.Join(strings.Fields(ranges), " ")
	b.mu.Lock()
	d, ok := b.devices[device]
	b.mu.Unlock()
	if !ok {
		return d, fmt.Errorf("%w %q", ErrUnknown, device)
	}
	if err := antenna.Check(typ, ranges); err != nil {
		return d, err
	}
	if len(ranges) > 255 {
		return d, errors.New("an antenna's ranges: at most 255 characters")
	}
	if err := b.save(&d, map[string]any{"antenna": typ, "antenna_ranges": ranges}); err != nil {
		return d, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	d = b.devices[device]
	d.Antenna, d.AntennaRanges = typ, ranges
	b.devices[device] = d
	return d, nil
}

// AssignedTo lists the online radios on radio hosts that tool may use now: those
// assigned to it, without the ones lent to another, and those lent to it.
func (b *Broker) AssignedTo(tool string) []Device {
	var out []Device
	for _, d := range b.Devices() {
		user := d.AssignedTo
		if d.Loan != nil {
			user = d.Loan.Tool
		}
		if d.HostID != nil && user == tool && d.Online {
			out = append(out, d)
		}
	}
	return out
}

// Report records a tool's view of the radios it drives (state, rows, errors),
// and stamps last_seen for radios producing data. A tool that no longer holds a
// radio's lease (it was just handed over) is not heard about it.
func (b *Broker) Report(tool string, statuses []sdr.Status) {
	b.mu.Lock()
	now := b.now()
	var touch []sdr.Status
	for _, st := range statuses {
		if _, ok := b.devices[st.Name]; ok {
			if l := b.lease(st.Name); l != nil && l.Holder != tool {
				continue
			}
			b.reports[st.Name] = report{st, now, tool}
			if !st.LastRow.IsZero() && now.Sub(st.LastRow) < time.Minute && now.Sub(b.touched[st.Name]) >= time.Minute {
				b.touched[st.Name] = now
				touch = append(touch, st)
			}
		}
	}
	b.mu.Unlock()
	for _, st := range touch {
		b.Touch(st.Name, st.LastRow)
	}
}

// Devices returns the inventory with live state, sorted by name.
func (b *Broker) Devices() []Device {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	out := make([]Device, 0, len(b.devices))
	for name, d := range b.devices {
		dev := Device{Device: d, Online: b.online[name], Owner: b.owner[name], Loan: b.loan(name)}
		if d.HostID != nil {
			dev.Host = b.hosts[*d.HostID]
		}
		if l := b.lease(name); l != nil {
			c := *l
			dev.Lease = &c
		}
		// The status comes from the lease holder or, while nobody holds the radio, from the
		// tool that may use it (which says why it is waiting, e.g. bad settings).
		from := b.user(d)
		if dev.Lease != nil {
			from = dev.Lease.Holder
		}
		if r, ok := b.reports[name]; ok && now.Sub(r.at) < statusTTL && from != "" && r.tool == from {
			st := r.st
			dev.Status = &st
			dev.Connected = dev.Lease != nil && dev.Online && (st.State == "scanning" || st.State == "capturing" || st.State == "decoding" || st.State == "measuring" || st.State == "streaming" || st.State == "recording" ||
				(!st.LastRow.IsZero() && now.Sub(st.LastRow) < statusTTL && st.State != "backoff" && st.State != "stopped"))
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Touch stamps a device's last_seen, in the inventory and in the database.
func (b *Broker) Touch(name string, at time.Time) {
	b.mu.Lock()
	if d, ok := b.devices[name]; ok && at.After(d.LastSeen) {
		d.LastSeen = at
		b.devices[name] = d
	}
	b.mu.Unlock()
	id := b.DeviceID(name)
	if id == 0 || b.db == nil {
		return
	}
	b.db.Model(&models.Device{}).Where("id = ?", id).Update("last_seen", at)
}
