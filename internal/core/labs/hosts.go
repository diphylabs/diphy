// SPDX-License-Identifier: AGPL-3.0-or-later

package labs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"diphy/internal/core/broker"
	"diphy/internal/core/models"
)

// FindFunc lists the radios a SoapySDRServer at address (host:port) offers.
type FindFunc func(ctx context.Context, address string) ([]broker.Found, error)

// SoapyFind asks diphy-soapy (SoapySDR with the remote module) for a host's radios.
func SoapyFind(ctx context.Context, address string) ([]broker.Found, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "diphy-soapy", "find", "--remote", address)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := lastLine(stderr.String())
		if ctx.Err() != nil {
			msg = "no answer from " + address
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	var found []struct{ Kind, Serial, Label, Args string }
	if err := json.Unmarshal(out, &found); err != nil {
		return nil, fmt.Errorf("diphy-soapy find: %w", err)
	}
	if len(found) == 0 {
		// SoapyRemote reports an unreachable server as "no radios"; say which it is.
		if m := lastLine(stderr.String()); strings.Contains(strings.ToLower(m), "fail") || strings.Contains(m, "TIMEOUT") {
			return nil, errors.New(m)
		}
	}
	res := make([]broker.Found, 0, len(found))
	for _, f := range found {
		res = append(res, broker.Found{Kind: f.Kind, Serial: f.Serial, Label: f.Label, Args: f.Args})
	}
	return res, nil
}

// lastLine returns the last meaningful stderr line, without terminal colours.
func lastLine(s string) string {
	var last string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(stripANSI(l))
		if l == "" || strings.Contains(l, "avahi") || strings.Contains(l, "DNS-SD") || strings.HasPrefix(l, "[WARNING]") {
			continue
		}
		last = l
	}
	return last
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// SeedHosts makes sure the hosts listed as "name=host:port,..." exist (RADIO_HOSTS).
func (s *Server) SeedHosts(list string) {
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, addr, ok := strings.Cut(item, "=")
		if !ok {
			name, addr = item, item
		}
		h := models.RadioHost{Name: strings.TrimSpace(name), Address: strings.TrimSpace(addr), Enabled: true}
		if err := s.DB.Where(models.RadioHost{Address: h.Address}).Attrs(h).FirstOrCreate(&h).Error; err != nil {
			slog.Warn("radio host", "address", h.Address, "err", err)
		}
	}
}

// RunDiscovery scans every radio host now and then every interval, and any host
// asked for in between (added, or "Scan" pressed), until ctx is done.
func (s *Server) RunDiscovery(ctx context.Context, interval time.Duration) {
	s.init()
	tk := time.NewTicker(interval)
	defer tk.Stop()
	s.discoverAll(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			s.discoverAll(ctx)
			s.ExpireTools()
		case id := <-s.scan:
			var h models.RadioHost
			if s.DB.First(&h, id).Error == nil {
				s.discover(ctx, h)
			}
		}
	}
}

func (s *Server) discoverAll(ctx context.Context) {
	var hosts []models.RadioHost
	s.DB.Where("enabled").Order("id").Find(&hosts)
	for _, h := range hosts {
		s.discover(ctx, h)
	}
}

func (s *Server) discover(ctx context.Context, h models.RadioHost) {
	found, err := s.Find(ctx, h.Address)
	now := time.Now()
	h.LastScan = &now
	h.LastError = ""
	if err != nil {
		h.LastError = err.Error()
	}
	s.DB.Model(&models.RadioHost{}).Where("id = ?", h.ID).Updates(map[string]any{"last_scan": now, "last_error": h.LastError})
	if err := s.Broker.Discovered(h, found, err == nil); err != nil {
		slog.Error("radio discovery", "host", h.Address, "err", err)
	}
}

// HostView is a radio host with what was found on it.
type HostView struct {
	models.RadioHost
	Radios []string `json:"radios"`
	OK     bool     `json:"ok"`
}

func (s *Server) listHosts(w http.ResponseWriter, _ *http.Request) {
	var hosts []models.RadioHost
	if err := s.DB.Order("id").Find(&hosts).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	devs := s.Broker.Devices()
	out := make([]HostView, 0, len(hosts))
	for _, h := range hosts {
		v := HostView{RadioHost: h, Radios: []string{}, OK: h.LastScan != nil && h.LastError == ""}
		for _, d := range devs {
			if d.HostID != nil && *d.HostID == h.ID && d.Online {
				v.Radios = append(v.Radios, d.Name)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, 200, map[string]any{"hosts": out})
}

func (s *Server) addHost(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name, Address string }
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	addr, err := hostAddress(req.Address)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = addr
	}
	h := models.RadioHost{Name: name, Address: addr, Enabled: true}
	if err := s.DB.Create(&h).Error; err != nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("could not add %s: %w", addr, err))
		return
	}
	s.queueScan(h.ID)
	writeJSON(w, 200, h)
}

// hostAddress checks a radio host's address and gives it SoapyRemote's port when it has none:
// "192.168.1.20", "radios.local:55132", "[fe80::1]:55132".
func hostAddress(in string) (string, error) {
	addr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(in), "tcp://"))
	if addr == "" {
		return "", errors.New("address is required, e.g. 192.168.1.20:55132")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host, port = strings.Trim(addr, "[]"), "55132" // SoapyRemote's default port
	}
	bad := fmt.Errorf("%q is not a radio host's address. Give a name or IP address, and a port if it is not 55132, e.g. 192.168.1.20:55132", in)
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return "", bad
	}
	if net.ParseIP(host) == nil {
		if host == "" || len(host) > 253 || strings.HasPrefix(host, "-") || strings.HasPrefix(host, ".") {
			return "", bad
		}
		for _, c := range host {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_') {
				return "", bad
			}
		}
	}
	return net.JoinHostPort(host, port), nil
}

func (s *Server) hostID(r *http.Request) (uint, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, err
	}
	return uint(id), nil
}

func (s *Server) removeHost(w http.ResponseWriter, r *http.Request) {
	id, err := s.hostID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DB.Delete(&models.RadioHost{}, id).Error; err != nil {
		writeErr(w, 500, err)
		return
	}
	s.Broker.HostRemoved(id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) scanHost(w http.ResponseWriter, r *http.Request) {
	id, err := s.hostID(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var h models.RadioHost
	if err := s.DB.First(&h, id).Error; err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	s.discover(r.Context(), h) // synchronous: the UI waits for the result
	s.listHosts(w, r)
}

func (s *Server) queueScan(id uint) {
	select {
	case s.scan <- id:
	default:
	}
}
