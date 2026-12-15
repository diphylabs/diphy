// SPDX-License-Identifier: AGPL-3.0-or-later
// Satellites for the Satellites tool on the simulated radio: three made-up polar
// orbiters (DIPHY SIM-1, -2 and -3, catalogue numbers 99901-99903, which no real
// satellite has) sending APT the way the NOAA satellites did until 2025: a 2400 Hz
// subcarrier, amplitude-modulated by two picture channels at 4160 words a second,
// on FM. Each one's picture is a made-up Earth under it (sea, land, clouds that
// drift, dark at night in the visible channel), line by line as it flies.
//
// Where they are comes from SGP4 (its near-Earth part, here in C++) on the same
// element sets the tool builds (tools/satellites/catalog), so the passes, the
// Doppler shift and the strength the radio hears follow what the tool predicts.
// Like the other simulated signals, they follow the wall clock.
#pragma once
#include "Synth.hpp"
#include <algorithm>
#include <array>
#include <cmath>
#include <complex>
#include <cstdint>
#include <map>
#include <vector>

namespace sats {

constexpr double kRe = 6378.135, kMu = 398600.8, kJ2 = 0.001082616, kJ3 = -0.00000253881, kJ4 = -0.00000165597;
constexpr double kD2r = M_PI / 180, kTwoPi = 2 * M_PI;
constexpr double kEpochJD = 2461041.5; // 2026-01-01 00:00 UTC, the elements' epoch

struct Elements {
    double freq;      // Hz
    double raan, ma;  // degrees
};
// As in the tool's catalogue: 98.7°, e 0.0001, argument of perigee 0, 14.25 revolutions a day.
const Elements kSats[] = {{137.1e6, 0, 0}, {137.62e6, 60, 120}, {137.9125e6, 120, 240}};
constexpr double kIncl = 98.7, kEcc = 0.0001, kArgp = 0, kRevs = 14.25;

// SGP4, near-Earth, without drag (the elements have none): mean motion and the
// secular rates as sgp4init sets them, then the long- and short-period terms.
struct Sgp4 {
    double xke, no, ecco, inclo, nodeo, argpo, mo;
    double con41, x1mth2, x7thm1, mdot, argpdot, nodedot, aycof, xlcof;

    explicit Sgp4(const Elements &e) {
        xke = 60.0 / std::sqrt(kRe * kRe * kRe / kMu);
        ecco = kEcc, inclo = kIncl * kD2r, nodeo = e.raan * kD2r, argpo = kArgp * kD2r, mo = e.ma * kD2r;
        const double noKozai = kRevs / (1440.0 / kTwoPi);
        const double x2o3 = 2.0 / 3.0, eccsq = ecco * ecco, omeosq = 1 - eccsq, rteosq = std::sqrt(omeosq);
        const double cosio = std::cos(inclo), cosio2 = cosio * cosio, sinio = std::sin(inclo);
        const double ak = std::pow(xke / noKozai, x2o3);
        const double d1 = 0.75 * kJ2 * (3 * cosio2 - 1) / (rteosq * omeosq);
        double del = d1 / (ak * ak);
        const double adel = ak * (1 - del * del - del * (1.0 / 3.0 + 134 * del * del / 81));
        del = d1 / (adel * adel);
        no = noKozai / (1 + del);
        const double ao = std::pow(xke / no, x2o3), po = ao * omeosq, posq = po * po;
        const double con42 = 1 - 5 * cosio2;
        con41 = -con42 - cosio2 - cosio2;
        x1mth2 = 1 - cosio2;
        x7thm1 = 7 * cosio2 - 1;
        const double pinvsq = 1 / posq, cosio4 = cosio2 * cosio2;
        const double temp1 = 1.5 * kJ2 * pinvsq * no, temp2 = 0.5 * temp1 * kJ2 * pinvsq, temp3 = -0.46875 * kJ4 * pinvsq * pinvsq * no;
        mdot = no + 0.5 * temp1 * rteosq * con41 + 0.0625 * temp2 * rteosq * (13 - 78 * cosio2 + 137 * cosio4);
        argpdot = -0.5 * temp1 * con42 + 0.0625 * temp2 * (7 - 114 * cosio2 + 395 * cosio4) + temp3 * (3 - 36 * cosio2 + 49 * cosio4);
        nodedot = -temp1 * cosio + (0.5 * temp2 * (4 - 19 * cosio2) + 2 * temp3 * (3 - 7 * cosio2)) * cosio;
        const double j3oj2 = kJ3 / kJ2;
        aycof = -0.5 * j3oj2 * sinio;
        xlcof = -0.25 * j3oj2 * sinio * (3 + 5 * cosio) / (1 + cosio);
        (void)sinio;
    }

    // Position (km) and velocity (km/s) in TEME, t minutes from the epoch.
    void at(double t, double r[3], double v[3]) const {
        const double x2o3 = 2.0 / 3.0;
        double mm = mo + mdot * t, argpm = argpo + argpdot * t, nodem = nodeo + nodedot * t;
        const double am = std::pow(xke / no, x2o3), nm = xke / std::pow(am, 1.5);
        double em = std::max(ecco, 1e-6);
        const double xlm = std::fmod(mm + argpm + nodem, kTwoPi);
        nodem = std::fmod(nodem, kTwoPi);
        argpm = std::fmod(argpm, kTwoPi);
        mm = std::fmod(xlm - argpm - nodem + 4 * kTwoPi, kTwoPi);
        const double sinip = std::sin(inclo), cosip = std::cos(inclo);
        const double axnl = em * std::cos(argpm);
        double temp = 1 / (am * (1 - em * em));
        const double aynl = em * std::sin(argpm) + temp * aycof;
        const double xl = mm + argpm + nodem + temp * xlcof * axnl;
        const double u = std::fmod(xl - nodem + 4 * kTwoPi, kTwoPi);
        double eo1 = u, tem5 = 9999.9, sineo1 = 0, coseo1 = 0;
        for (int k = 0; std::fabs(tem5) >= 1e-12 && k < 10; k++) {
            sineo1 = std::sin(eo1), coseo1 = std::cos(eo1);
            tem5 = (u - aynl * coseo1 + axnl * sineo1 - eo1) / (1 - coseo1 * axnl - sineo1 * aynl);
            if (std::fabs(tem5) >= 0.95) tem5 = tem5 > 0 ? 0.95 : -0.95;
            eo1 += tem5;
        }
        const double ecose = axnl * coseo1 + aynl * sineo1, esine = axnl * sineo1 - aynl * coseo1;
        const double el2 = axnl * axnl + aynl * aynl, pl = am * (1 - el2);
        const double rl = am * (1 - ecose), rdotl = std::sqrt(am) * esine / rl, rvdotl = std::sqrt(pl) / rl;
        const double betal = std::sqrt(1 - el2);
        temp = esine / (1 + betal);
        const double sinu = am / rl * (sineo1 - aynl - axnl * temp), cosu = am / rl * (coseo1 - axnl + aynl * temp);
        double su = std::atan2(sinu, cosu);
        const double sin2u = (cosu + cosu) * sinu, cos2u = 1 - 2 * sinu * sinu;
        temp = 1 / pl;
        const double temp1 = 0.5 * kJ2 * temp, temp2 = temp1 * temp;
        const double mrt = rl * (1 - 1.5 * temp2 * betal * con41) + 0.5 * temp1 * x1mth2 * cos2u;
        su -= 0.25 * temp2 * x7thm1 * sin2u;
        const double xnode = nodem + 1.5 * temp2 * cosip * sin2u, xinc = inclo + 1.5 * temp2 * cosip * sinip * cos2u;
        const double mvt = rdotl - nm * temp1 * x1mth2 * sin2u / xke, rvdot = rvdotl + nm * temp1 * (x1mth2 * cos2u + 1.5 * con41) / xke;
        const double sinsu = std::sin(su), cossu = std::cos(su), snod = std::sin(xnode), cnod = std::cos(xnode);
        const double sini = std::sin(xinc), cosi = std::cos(xinc), xmx = -snod * cosi, xmy = cnod * cosi;
        const double ux = xmx * sinsu + cnod * cossu, uy = xmy * sinsu + snod * cossu, uz = sini * sinsu;
        const double vx = xmx * cossu - cnod * sinsu, vy = xmy * cossu - snod * sinsu, vz = sini * cossu;
        const double mr = mrt * kRe, vk = kRe * xke / 60;
        r[0] = mr * ux, r[1] = mr * uy, r[2] = mr * uz;
        v[0] = (mvt * ux + rvdot * vx) * vk, v[1] = (mvt * uy + rvdot * vy) * vk, v[2] = (mvt * uz + rvdot * vz) * vk;
    }
};

// Greenwich sidereal angle at a Julian date (as the tool's gstime).
inline double gmst(double jd) {
    const double t = (jd - 2451545.0) / 36525.0;
    double s = -6.2e-6 * t * t * t + 0.093104 * t * t + (876600.0 * 3600 + 8640184.812866) * t + 67310.54841;
    s = std::fmod(s * kD2r / 240, kTwoPi);
    return s < 0 ? s + kTwoPi : s;
}

// Seen from the ground.
struct Seen {
    double el, rangeKm, rate;  // degrees, km, km/s (away)
    double lat, lon;           // the point under it, degrees
    double heading;            // its direction over the ground, degrees from north
};

inline void ecefOf(double lat, double lon, double out[3]) {
    const double a = 6378.137, f = 1 / 298.257223563, e2 = f * (2 - f);
    const double la = lat * kD2r, lo = lon * kD2r, n = a / std::sqrt(1 - e2 * std::sin(la) * std::sin(la));
    out[0] = n * std::cos(la) * std::cos(lo), out[1] = n * std::cos(la) * std::sin(lo), out[2] = n * (1 - e2) * std::sin(la);
}

inline Seen see(const Sgp4 &s, double wall, double lat, double lon) {
    const double jd = wall / 86400.0 + 2440587.5;
    double r[3], v[3];
    s.at((jd - kEpochJD) * 1440, r, v);
    const double th = gmst(jd), c = std::cos(th), sn = std::sin(th), w = 7.292115146706979e-5;
    const double re[3] = {c * r[0] + sn * r[1], -sn * r[0] + c * r[1], r[2]};
    const double ve[3] = {c * v[0] + sn * v[1] + w * re[1], -sn * v[0] + c * v[1] - w * re[0], v[2]};
    double o[3];
    ecefOf(lat, lon, o);
    const double d[3] = {re[0] - o[0], re[1] - o[1], re[2] - o[2]};
    const double la = lat * kD2r, lo = lon * kD2r;
    const double up = std::cos(la) * std::cos(lo) * d[0] + std::cos(la) * std::sin(lo) * d[1] + std::sin(la) * d[2];
    Seen out;
    out.rangeKm = std::sqrt(d[0] * d[0] + d[1] * d[1] + d[2] * d[2]);
    out.el = std::asin(up / out.rangeKm) / kD2r;
    out.rate = (d[0] * ve[0] + d[1] * ve[1] + d[2] * ve[2]) / out.rangeKm;
    const double p = std::hypot(re[0], re[1]);
    out.lat = std::atan2(re[2], p) / kD2r; // geocentric: good enough for a made-up picture
    out.lon = std::atan2(re[1], re[0]) / kD2r;
    // heading: the ground velocity's north and east parts
    const double sla = std::sin(out.lat * kD2r), cla = std::cos(out.lat * kD2r), slo = std::sin(out.lon * kD2r), clo = std::cos(out.lon * kD2r);
    const double north = -sla * clo * ve[0] - sla * slo * ve[1] + cla * ve[2], east = -slo * ve[0] + clo * ve[1];
    out.heading = std::atan2(east, north) / kD2r;
    return out;
}

// ---- a made-up Earth: value noise on the sphere

inline double vnoise(double x, double y, double z, uint32_t seed) {
    const double fx = std::floor(x), fy = std::floor(y), fz = std::floor(z);
    const int ix = (int)fx, iy = (int)fy, iz = (int)fz;
    double tx = x - fx, ty = y - fy, tz = z - fz;
    tx = tx * tx * (3 - 2 * tx), ty = ty * ty * (3 - 2 * ty), tz = tz * tz * (3 - 2 * tz);
    auto h = [&](int a, int b, int c) { return (synth::hash((uint32_t)a, (uint32_t)b * 7919u + seed, (uint32_t)c) & 0xFFFF) / 65535.0; };
    const double c00 = h(ix, iy, iz) + (h(ix + 1, iy, iz) - h(ix, iy, iz)) * tx, c10 = h(ix, iy + 1, iz) + (h(ix + 1, iy + 1, iz) - h(ix, iy + 1, iz)) * tx;
    const double c01 = h(ix, iy, iz + 1) + (h(ix + 1, iy, iz + 1) - h(ix, iy, iz + 1)) * tx, c11 = h(ix, iy + 1, iz + 1) + (h(ix + 1, iy + 1, iz + 1) - h(ix, iy + 1, iz + 1)) * tx;
    const double c0 = c00 + (c10 - c00) * ty, c1 = c01 + (c11 - c01) * ty;
    return c0 + (c1 - c0) * tz;
}

inline double fbm(double x, double y, double z, uint32_t seed, int oct) {
    double s = 0, a = 0.5, f = 1;
    for (int i = 0; i < oct; i++, a *= 0.5, f *= 2.03) s += a * vnoise(x * f, y * f, z * f, seed + i * 101u);
    return s;
}

inline double smooth(double a, double b, double x) {
    const double t = std::clamp((x - a) / (b - a), 0.0, 1.0);
    return t * t * (3 - 2 * t);
}

// The two channels (0–255) at a point on the ground at a time: A visible (dark at
// night), B infrared (cold is bright, as in APT). Continents and seas, ice near the
// poles, and weather: cloud fields bent into fronts and swirls by a warped noise,
// with thin high cloud over them, drifting slowly. High clouds are the coldest.
inline void ground(double lat, double lon, double wall, uint8_t &a, uint8_t &b) {
    const double la = lat * kD2r, lo = lon * kD2r;
    const double x = std::cos(la) * std::cos(lo), y = std::cos(la) * std::sin(lo), z = std::sin(la);
    // continents, with a rough coast
    const double c = fbm(1.7 * x + 7, 1.7 * y, 1.7 * z, 11, 7);
    const double landness = smooth(0.50, 0.53, c);
    const double relief = fbm(9 * x, 9 * y + 4, 9 * z, 17, 4);             // dry and green land, hills
    // weather, moving east and changing over hours
    const double t = wall / 3600.0;
    const double wx = x + 0.04 * t, wy = y - 0.025 * t, wz = z;
    const double qx = fbm(2.5 * wx + 1, 2.5 * wy, 2.5 * wz, 31, 4), qy = fbm(2.5 * wx, 2.5 * wy + 5, 2.5 * wz, 37, 4), qz = fbm(2.5 * wx + 3, 2.5 * wy, 2.5 * wz + 2, 41, 4);
    const double ux = wx + 0.9 * (qx - 0.5), uy = wy + 0.9 * (qy - 0.5), uz = wz + 0.9 * (qz - 0.5);
    const double band = 0.5 + 0.5 * std::cos(2 * la * 2.2 - 0.6);            // stormier at mid latitudes
    const double field = fbm(8 * ux, 8 * uy, 8 * uz + 0.02 * t, 23, 7);
    const double cover = smooth(0.50 - 0.06 * band, 0.62 - 0.04 * band, field);
    const double cirrus = 0.45 * smooth(0.55, 0.72, fbm(16 * ux + 2, 3 * uy, 16 * uz, 53, 5)) * (1 - cover);
    const double tops = fbm(4 * ux + 9, 4 * uy, 4 * uz, 61, 4);              // how high the cloud reaches
    const double lumps = fbm(40 * ux, 40 * uy, 40 * uz, 71, 3) - 0.5;        // the texture of cloud tops
    // the Sun: its height from the local solar time and the season's declination
    const double days = (wall / 86400.0 + 2440587.5) - 2451545.0;
    const double decl = 23.44 * kD2r * std::sin(kTwoPi * (days - 80) / 365.25);
    const double ha = (std::fmod(wall / 3600 + lon / 15 + 48, 24) - 12) * 15 * kD2r;
    const double sunh = std::sin(la) * std::sin(decl) + std::cos(la) * std::cos(decl) * std::cos(ha);
    const double light = std::clamp(sunh * 2.2 + 0.08, 0.0, 1.0);
    const double ice = smooth(64, 72, std::fabs(lat) + 6 * (relief - 0.5));
    // visible: dark sea, grey-green to bright desert land, white ice and cloud
    double vis = 0.07 * (1 - landness) + landness * (0.22 + 0.35 * smooth(0.45, 0.7, relief));
    vis = vis * (1 - ice) + 0.85 * ice;
    vis = vis * (1 - cover) + (0.66 + 0.28 * tops + 0.25 * lumps) * cover;
    vis = vis * (1 - cirrus) + 0.75 * cirrus;
    // infrared: warm sea and warmer land by day, colder towards the poles; cloud tops 215–265 K
    const double sea = 301 - 32 * std::pow(std::fabs(std::sin(la)), 1.6);
    double temp = sea * (1 - landness) + landness * (sea + 2 + 9 * std::max(0.0, sunh) - 6 * (relief - 0.5));
    temp = temp * (1 - ice) + 250 * ice;
    temp = temp * (1 - cover) + (268 - 60 * tops - 14 * lumps) * cover;
    temp = temp * (1 - cirrus) + 228 * cirrus;
    a = (uint8_t)std::clamp(vis * light * 255 + 3, 0.0, 255.0);
    b = (uint8_t)std::clamp((318 - temp) / 105 * 255, 0.0, 255.0);
}

// ---- APT

constexpr int kWords = 2080;        // a line: two channels, each sync, space, picture, telemetry
constexpr double kWordRate = 4160;  // words a second: two lines a second
constexpr double kSwathKm = 2900;   // the picture's width on the ground

inline std::array<uint8_t, kWords> aptLine(const Sgp4 &s, long long n) {
    static const uint8_t syncA[39] = {0, 0, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0};
    static const uint8_t syncB[39] = {0, 0, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0, 1, 1, 1, 0, 0};
    static const uint8_t wedges[16] = {31, 63, 95, 127, 159, 191, 223, 255, 0, 104, 104, 106, 103, 107, 30, 0};
    std::array<uint8_t, kWords> L{};
    const double wall = n / 2.0;
    const Seen sub = see(s, wall, 0, 0);
    // across the track, west to east of the ground track as it flies (left to right)
    const double h = sub.heading * kD2r, lat0 = sub.lat * kD2r, lon0 = sub.lon * kD2r;
    uint8_t ca[909], cb[909];
    for (int i = 0; i < 909; i++) {
        const double d = (i - 454) / 909.0 * kSwathKm / kRe; // radians along the ground
        const double brg = h + M_PI / 2;
        const double lat = std::asin(std::sin(lat0) * std::cos(d) + std::cos(lat0) * std::sin(d) * std::cos(brg));
        const double lon = lon0 + std::atan2(std::sin(brg) * std::sin(d) * std::cos(lat0), std::cos(d) - std::sin(lat0) * std::sin(lat));
        ground(lat / kD2r, lon / kD2r, wall, ca[i], cb[i]);
    }
    const int wedge = (int)((n / 8) % 16);
    for (int ch = 0; ch < 2; ch++) {
        uint8_t *o = L.data() + ch * 1040;
        const uint8_t *sync = ch ? syncB : syncA;
        for (int i = 0; i < 39; i++) o[i] = sync[i] ? 244 : 11;
        const uint8_t mark = (n % 120) < 4 ? ((n % 120) < 2 ? 0 : 255) : (ch ? 220 : 30); // minute markers
        for (int i = 0; i < 47; i++) o[39 + i] = mark;
        for (int i = 0; i < 909; i++) o[86 + i] = ch ? cb[i] : ca[i];
        const uint8_t tv = wedge == 15 ? (ch ? 127 : 63) : wedges[wedge]; // the 16th wedge names the channel: 2 (visible), 4 (infrared)
        for (int i = 0; i < 45; i++) o[995 + i] = tv;
    }
    return L;
}

struct State {
    double phase = 0;                                     // FM phase, cycles
    double lastT = -1;                                    // the stream time it was at
    std::map<long long, std::array<uint8_t, kWords>> lines; // lines made, by number
};

// Renders the satellites that are up and inside the band.
inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   double lat, double lon, std::array<State, 3> &st) {
    static const std::vector<Sgp4> orbits = [] {
        std::vector<Sgp4> v;
        for (const auto &e : kSats) v.emplace_back(e);
        return v;
    }();
    const double w0 = wall0 + t0, dur = buf.size() / rate;
    for (int k = 0; k < 3; k++) {
        const double off = kSats[k].freq - freq;
        if (std::fabs(off) > rate / 2 + 25e3) continue;
        const Seen a = see(orbits[k], w0, lat, lon), b = see(orbits[k], w0 + dur, lat, lon);
        State &S = st[k];
        if (a.el < -1 && b.el < -1) { S.lastT = -1; continue; }
        // the strength: free space from 850 km, and multipath near the horizon
        auto level = [&](const Seen &s) {
            double db = 26 - 20 * std::log10(s.rangeKm / 850);
            if (s.el < 10) db -= (10 - s.el) * 1.6;
            return s.el < 0 ? 0.0 : noiseAmp * std::pow(10.0, db / 20) * (0.8 + 0.2 * synth::sin1(w0 / 7.3 + k));
        };
        const double ampA = level(a), ampB = level(b);
        const double dopA = -kSats[k].freq * a.rate / 299792.458, dopB = -kSats[k].freq * b.rate / 299792.458;
        if (S.lastT >= 0 && std::fabs(S.lastT - t0) > 1e-3) S.phase = 0; // a gap: start over
        for (size_t i = 0; i < buf.size(); i++) {
            const double f = (double)i / buf.size();
            const double wall = w0 + i / rate;
            const double words = wall * kWordRate;
            const long long word = (long long)std::floor(words);
            const long long line = word / kWords;
            auto it = S.lines.find(line);
            if (it == S.lines.end()) it = S.lines.emplace(line, aptLine(orbits[k], line)).first;
            const double v = it->second[word % kWords] / 255.0;
            const double audio = (0.08 + 0.92 * v) * synth::sin1(wall * 2400.0);
            S.phase += (off + dopA + (dopB - dopA) * f + 17000.0 * audio) / rate;
            buf[i] += (ampA + (ampB - ampA) * f) * synth::cis(S.phase);
        }
        S.phase -= std::floor(S.phase);
        S.lastT = t0 + dur;
        while (S.lines.size() > 8) S.lines.erase(S.lines.begin());
    }
}

} // namespace sats
