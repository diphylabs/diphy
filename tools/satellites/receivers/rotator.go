// SPDX-License-Identifier: AGPL-3.0-or-later

package receivers

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"time"
)

// Rotator talks to hamlib's rotctld over its text protocol: "P az el" points it,
// and it answers "RPRT 0" when it took the command.
type Rotator struct {
	Addr string
	conn net.Conn
	rd   *bufio.Reader
	az   float64
	el   float64
	sent bool
}

// Point turns it, unless it is already within half a degree.
func (r *Rotator) Point(az, el float64) error {
	if r.sent && abs(az-r.az) < 0.5 && abs(el-r.el) < 0.5 {
		return nil
	}
	if r.conn == nil {
		c, err := net.DialTimeout("tcp", r.Addr, 3*time.Second)
		if err != nil {
			return err
		}
		r.conn, r.rd = c, bufio.NewReader(c)
	}
	_ = r.conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := fmt.Fprintf(r.conn, "P %.1f %.1f\n", az, el); err != nil {
		r.Close()
		return err
	}
	line, err := r.rd.ReadString('\n')
	if err != nil {
		r.Close()
		return err
	}
	if line = strings.TrimSpace(line); line != "RPRT 0" {
		return fmt.Errorf("rotctld answered %q", line)
	}
	r.az, r.el, r.sent = az, el, true
	return nil
}

// Close lets it go.
func (r *Rotator) Close() {
	if r.conn != nil {
		r.conn.Close()
		r.conn = nil
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}
