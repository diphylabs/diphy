// SPDX-License-Identifier: AGPL-3.0-or-later

package orbit

import (
	"bufio"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// TLE is a two-line element set, with the name line that usually comes before it.
type TLE struct {
	Name  string    `json:"name"`
	Norad int       `json:"norad"`
	Line1 string    `json:"line1"`
	Line2 string    `json:"line2"`
	Epoch time.Time `json:"epoch"`
}

// Satellite is a TLE ready to propagate.
type Satellite struct {
	TLE
	sat     *Sat
	epochJD float64
}

// field reads columns a..b (1-based, as the format is written) of a line.
func field(line string, a, b int) string {
	if len(line) < b {
		if len(line) < a {
			return ""
		}
		return strings.TrimSpace(line[a-1:])
	}
	return strings.TrimSpace(line[a-1 : b])
}

// implied reads a number written with an implied decimal point and exponent: " 12345-3" is 0.12345e-3.
func implied(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	sign := 1.0
	if s[0] == '-' || s[0] == '+' {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	mant, exp := s, "0"
	if i := strings.LastIndexAny(s, "+-"); i > 0 {
		mant, exp = s[:i], s[i:]
	}
	m, err := strconv.ParseFloat("0."+strings.TrimSpace(mant), 64)
	if err != nil {
		return 0, err
	}
	e, err := strconv.Atoi(exp)
	if err != nil {
		return 0, err
	}
	return sign * m * math.Pow(10, float64(e)), nil
}

// checksum is the TLE check digit of a line: the sum of its digits, a minus counting one, modulo ten.
func checksum(line string) int {
	sum := 0
	for _, c := range line[:min(68, len(line))] {
		switch {
		case c >= '0' && c <= '9':
			sum += int(c - '0')
		case c == '-':
			sum++
		}
	}
	return sum % 10
}

// Parse reads one element set. The check digits are verified when present.
func Parse(name, line1, line2 string) (*Satellite, error) {
	line1, line2 = strings.TrimRight(line1, " \r\n"), strings.TrimRight(line2, " \r\n")
	if len(line1) < 64 || !strings.HasPrefix(line1, "1 ") || len(line2) < 63 || !strings.HasPrefix(line2, "2 ") {
		return nil, fmt.Errorf("orbit: not a two-line element set")
	}
	for _, l := range []string{line1, line2} {
		if len(l) >= 69 && l[68] >= '0' && l[68] <= '9' && int(l[68]-'0') != checksum(l) {
			return nil, fmt.Errorf("orbit: check digit wrong on line %c of %q", l[0], strings.TrimSpace(name))
		}
	}
	if field(line1, 3, 7) != field(line2, 3, 7) {
		return nil, fmt.Errorf("orbit: the two lines are of different satellites")
	}
	norad, err := catalogNumber(field(line1, 3, 7))
	if err != nil {
		return nil, err
	}
	bad := func(what string, err error) error { return fmt.Errorf("orbit: %s of %d: %v", what, norad, err) }
	yy, err := strconv.Atoi(field(line1, 19, 20))
	if err != nil {
		return nil, bad("epoch year", err)
	}
	days, err := strconv.ParseFloat(field(line1, 21, 32), 64)
	if err != nil {
		return nil, bad("epoch day", err)
	}
	ndot, err := strconv.ParseFloat(field(line1, 34, 43), 64)
	if err != nil {
		return nil, bad("first derivative", err)
	}
	nddot, err := implied(field(line1, 45, 52))
	if err != nil {
		return nil, bad("second derivative", err)
	}
	bstar, err := implied(field(line1, 54, 61))
	if err != nil {
		return nil, bad("drag term", err)
	}
	num := func(a, b int, what string) (float64, error) {
		x, err := strconv.ParseFloat(field(line2, a, b), 64)
		if err != nil {
			return 0, bad(what, err)
		}
		return x, nil
	}
	incl, err := num(9, 16, "inclination")
	if err != nil {
		return nil, err
	}
	node, err := num(18, 25, "right ascension")
	if err != nil {
		return nil, err
	}
	ecc, err := strconv.ParseFloat("0."+strings.ReplaceAll(field(line2, 27, 33), " ", "0"), 64)
	if err != nil {
		return nil, bad("eccentricity", err)
	}
	argp, err := num(35, 42, "argument of perigee")
	if err != nil {
		return nil, err
	}
	mo, err := num(44, 51, "mean anomaly")
	if err != nil {
		return nil, err
	}
	n, err := num(53, 63, "mean motion")
	if err != nil {
		return nil, err
	}
	if n <= 0 {
		return nil, bad("mean motion", fmt.Errorf("%g", n))
	}
	year := 1900 + yy
	if yy < 57 {
		year = 2000 + yy
	}
	epoch := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration((days - 1) * 86400 * float64(time.Second)))
	jd := julian(epoch)

	const xpdotp = 1440.0 / (2 * math.Pi)
	const d2r = math.Pi / 180
	s, err := newSat(jd-2433281.5, bstar, ndot/(xpdotp*1440), nddot/(xpdotp*1440*1440), ecc,
		argp*d2r, incl*d2r, mo*d2r, n/xpdotp, node*d2r)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "0 "))
	return &Satellite{TLE: TLE{Name: name, Norad: norad, Line1: line1, Line2: line2, Epoch: epoch}, sat: s, epochJD: jd}, nil
}

// catalogNumber reads a catalogue number, including the Alpha-5 form (A0001 is 100001).
func catalogNumber(s string) (int, error) {
	if s != "" && s[0] >= 'A' && s[0] <= 'Z' {
		c := int(s[0] - 'A')
		if s[0] > 'I' {
			c--
		}
		if s[0] > 'O' {
			c--
		}
		rest, err := strconv.Atoi(s[1:])
		if err != nil {
			return 0, fmt.Errorf("orbit: catalogue number %q", s)
		}
		return (c+10)*10000 + rest, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("orbit: catalogue number %q", s)
	}
	return n, nil
}

// ParseAll reads a file of element sets, with or without name lines (as CelesTrak
// and Space-Track write them). What it cannot read is reported, not fatal.
func ParseAll(text string) (sats []*Satellite, problems []string) {
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if l := strings.TrimRight(sc.Text(), " \r"); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "1 ") || i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "2 ") {
			continue
		}
		name := ""
		if i > 0 && !strings.HasPrefix(lines[i-1], "1 ") && !strings.HasPrefix(lines[i-1], "2 ") {
			name = lines[i-1]
		}
		s, err := Parse(name, lines[i], lines[i+1])
		if err != nil {
			problems = append(problems, err.Error())
		} else {
			sats = append(sats, s)
		}
		i++
	}
	return sats, problems
}

// julian is the Julian date of a time.
func julian(t time.Time) float64 {
	return float64(t.UnixNano())/86400e9 + 2440587.5
}

// Age is how old the elements are at t.
func (s *Satellite) Age(t time.Time) time.Duration { return t.Sub(s.Epoch) }

// MeanMotion is the revolutions per day the elements give.
func (s *Satellite) MeanMotion() float64 { return s.sat.noKozai * 1440 / (2 * math.Pi) }

// PeriodMinutes is the orbital period.
func (s *Satellite) PeriodMinutes() float64 { return 1440 / s.MeanMotion() }

// Geostationary says whether it stays over one place (a period within half an hour of a sidereal day, nearly circular, low inclination).
func (s *Satellite) Geostationary() bool {
	p := s.PeriodMinutes()
	return math.Abs(p-1436.07) < 30 && s.sat.ecco < 0.01 && s.sat.inclo < 15*math.Pi/180
}

// At is the satellite's position (km) and velocity (km/s) in TEME at t.
func (s *Satellite) At(t time.Time) (r, v [3]float64, err error) {
	return s.sat.Propagate((julian(t) - s.epochJD) * 1440)
}

// FormatTLE writes an element set (angles in degrees, mean motion in revolutions
// per day; no drag) as its two lines, with their check digits.
func FormatTLE(norad int, epoch time.Time, incl, raan, ecc, argp, ma, n float64) (string, string) {
	epoch = epoch.UTC()
	day := float64(epoch.YearDay()) + float64(epoch.Sub(epoch.Truncate(24*time.Hour)))/float64(24*time.Hour)
	l1 := fmt.Sprintf("1 %05dU %02d001A   %02d%012.8f  .00000000  00000-0  00000-0 0  999", norad, epoch.Year()%100, epoch.Year()%100, day)
	l2 := fmt.Sprintf("2 %05d %8.4f %8.4f %07d %8.4f %8.4f %11.8f%5d", norad, incl, raan, int(math.Round(ecc*1e7)), argp, ma, n, 1)
	return l1 + strconv.Itoa(checksum(l1)), l2 + strconv.Itoa(checksum(l2))
}
