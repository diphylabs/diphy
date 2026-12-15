// SPDX-License-Identifier: AGPL-3.0-or-later
// ADS-B for the simulated radio: a few aircraft circling a reference point send
// Mode S extended squitters (DF17: identification, airborne position, velocity)
// on 1090 MHz, pulse-position modulated as real transponders do, so a decoder
// such as dump1090 tuned to a simulated radio sees traffic.
#pragma once
#include <cmath>
#include <complex>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <vector>

namespace adsb {

constexpr double kFreq = 1090e6;
constexpr double kSlot = 0.008;      // one squitter every 8 ms, aircraft and message types in turn
constexpr double kFrameUs = 120;     // 8 µs preamble + 112 µs data
constexpr double kKmPerDegLat = 111.32;

struct Plane {
    uint32_t icao;    // F0xxxx: an ICAO-reserved block, not any real aircraft's address
    const char *call; // up to 8 characters
    double radiusKm;  // circle around the reference point
    double speedKt;
    double altFt;     // mean altitude (it climbs and descends around it)
    double phase;     // starting angle (radians)
    int dir;          // +1 counter-clockwise, -1 clockwise
    double snrDb;     // level above the noise floor at the receiver
};

const Plane kPlanes[] = {
    {0xF0D101, "DPH101", 18, 210, 4500, 0.0, 1, 26},
    {0xF0D102, "DPH202", 45, 420, 24000, 1.7, -1, 20},
    {0xF0D103, "DPH303", 80, 460, 36000, 3.1, 1, 15},
    {0xF0D104, "LABS4", 30, 140, 2500, 4.4, -1, 23},
    {0xF0D105, "SIM5", 120, 480, 39000, 5.6, 1, 12},
    {0xF0D106, "DPH606", 60, 300, 15000, 2.4, -1, 18},
};
constexpr int kNumPlanes = sizeof(kPlanes) / sizeof(kPlanes[0]);

struct State {
    double lat, lon, altFt, vN, vE, vRate; // knots, ft/min
};

inline State stateAt(const Plane &p, double lat0, double lon0, double t) {
    const double speedKmS = p.speedKt * 1.852 / 3600;
    const double th = p.phase + p.dir * speedKmS / p.radiusKm * t;
    const double cosLat0 = std::cos(lat0 * M_PI / 180);
    State s;
    s.lat = lat0 + p.radiusKm * std::cos(th) / kKmPerDegLat;
    s.lon = lon0 + p.radiusKm * std::sin(th) / (kKmPerDegLat * cosLat0);
    s.vN = -p.dir * p.speedKt * std::sin(th);
    s.vE = p.dir * p.speedKt * std::cos(th);
    const double w = 2 * M_PI / 600; // a ten-minute climb/descent cycle
    const double amp = std::min(1500.0, p.altFt * 0.2);
    s.altFt = p.altFt + amp * std::sin(w * t + p.phase);
    s.vRate = amp * w * std::cos(w * t + p.phase) * 60;
    return s;
}

// ---- frame building

struct Bits {
    uint8_t b[14] = {};
    int n = 0;
    void put(uint64_t v, int width) {
        for (int i = width - 1; i >= 0; i--, n++)
            if ((v >> i) & 1) b[n / 8] |= uint8_t(0x80 >> (n % 8));
    }
};

// Mode S parity: the remainder of the 88 message bits (times x^24) by the generator.
inline uint32_t parity(const uint8_t *m) {
    uint32_t r = 0;
    for (int i = 0; i < 88; i++) {
        const uint32_t bit = (m[i / 8] >> (7 - i % 8)) & 1;
        const uint32_t top = ((r >> 23) & 1) ^ bit;
        r = (r << 1) & 0xFFFFFF;
        if (top) r ^= 0xFFF409;
    }
    return r;
}

inline int NL(double lat) {
    lat = std::fabs(lat);
    if (lat == 0) return 59;
    if (lat == 87) return 2;
    if (lat > 87) return 1;
    const double a = 1 - std::cos(M_PI / 30), c = std::cos(M_PI / 180 * lat);
    return (int)std::floor(2 * M_PI / std::acos(1 - a / (c * c)));
}

inline double modPos(double x, double y) { return x - y * std::floor(x / y); }

// Compact position reporting (airborne, 17 bits); odd = 0 for an even frame, 1 for odd.
inline void cpr(double lat, double lon, int odd, uint32_t &yz, uint32_t &xz) {
    const double dlat = 360.0 / (60 - odd);
    const double y = std::floor(131072 * modPos(lat, dlat) / dlat + 0.5);
    const double rlat = dlat * (y / 131072 + std::floor(lat / dlat));
    const int nl = NL(rlat) - odd;
    const double dlon = 360.0 / (nl > 0 ? nl : 1);
    const double x = std::floor(131072 * modPos(lon, dlon) / dlon + 0.5);
    yz = uint32_t(y) & 0x1FFFF;
    xz = uint32_t(x) & 0x1FFFF;
}

inline uint32_t altCode(double ft) {
    const int n = std::max(0, (int)std::lround((ft + 1000) / 25)) & 0x7FF;
    return ((n & 0x7F0) << 1) | 0x10 | (n & 0xF); // Q bit set: 25 ft steps
}

inline int charCode(char c) {
    if (c >= 'A' && c <= 'Z') return c - 'A' + 1;
    if (c >= '0' && c <= '9') return c;
    return 32;
}

// kind: 0 even position, 1 velocity, 2 odd position, 3 velocity, 4 identification
inline Bits frame(const Plane &p, const State &s, int kind) {
    Bits f;
    f.put(17, 5); // DF17
    f.put(5, 3);  // capability: airborne
    f.put(p.icao, 24);
    if (kind == 0 || kind == 2) {
        uint32_t yz, xz;
        const int odd = kind == 2;
        cpr(s.lat, s.lon, odd, yz, xz);
        f.put(11, 5); // TC 11: airborne position, barometric altitude
        f.put(0, 2);  // surveillance status
        f.put(0, 1);  // single antenna
        f.put(altCode(s.altFt), 12);
        f.put(0, 1); // UTC sync
        f.put(odd, 1);
        f.put(yz, 17);
        f.put(xz, 17);
    } else if (kind == 1 || kind == 3) {
        const int ew = (int)std::lround(std::fabs(s.vE)) + 1, ns = (int)std::lround(std::fabs(s.vN)) + 1;
        const int vr = (int)std::lround(std::fabs(s.vRate) / 64) + 1;
        f.put(19, 5); // TC 19: airborne velocity
        f.put(1, 3);  // subtype 1: ground speed, subsonic
        f.put(0, 1);  // intent change
        f.put(0, 1);  // IFR capability
        f.put(1, 3);  // NACv
        f.put(s.vE < 0, 1);
        f.put(std::min(ew, 1023), 10);
        f.put(s.vN < 0, 1);
        f.put(std::min(ns, 1023), 10);
        f.put(0, 1); // vertical rate source: GNSS
        f.put(s.vRate < 0, 1);
        f.put(std::min(vr, 511), 9);
        f.put(0, 2);
        f.put(0, 1); // GNSS above baro
        f.put(0, 7); // difference unknown
    } else {
        f.put(4, 5); // TC 4: identification
        f.put(3, 3); // category A3: large aircraft
        const size_t len = std::strlen(p.call);
        for (size_t i = 0; i < 8; i++) f.put(charCode(i < len ? p.call[i] : ' '), 6);
    }
    f.put(parity(f.b), 24);
    return f;
}

// Pulse-position chips of a frame, 0.5 µs each: preamble pulses at 0, 1, 3.5 and
// 4.5 µs, then each bit a pulse in its first half (1) or second half (0).
inline void chips(const Bits &f, uint8_t out[240]) {
    std::memset(out, 0, 240);
    out[0] = out[2] = out[7] = out[9] = 1;
    for (int k = 0; k < 112; k++) {
        const int bit = (f.b[k / 8] >> (7 - k % 8)) & 1;
        out[16 + 2 * k + (bit ? 0 : 1)] = 1;
    }
}

// Adds the squitters on air during samples [t0, t0 + n/rate) to buf, for a
// receiver tuned to freq. t0 counts from wall0, the wall-clock start of the
// stream (seconds since the epoch): pulse timing is done on the small stream
// time, as epoch seconds in a double resolve only about 0.2 µs.
inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq,
                   double noiseAmp, double lat0, double lon0) {
    const double off = kFreq - freq;
    if (std::fabs(off) > rate / 2 - 0.5e6) return; // outside the passband
    const size_t n = buf.size();
    const double t1 = t0 + n / rate;
    const long long base = (long long)std::floor(wall0 / kSlot); // slots are numbered on the wall clock
    const double frac = wall0 - base * kSlot;                   // so every radio sees the same traffic
    const long long j0 = (long long)std::floor((t0 + frac - kFrameUs * 1e-6 - kSlot) / kSlot);
    const long long j1 = (long long)std::floor((t1 + frac) / kSlot);
    uint8_t ch[240];
    for (long long j = j0; j <= j1; j++) {
        const long long s = base + j;
        const int pi = (int)(((s % kNumPlanes) + kNumPlanes) % kNumPlanes);
        const Plane &p = kPlanes[pi];
        const double ts = j * kSlot - frac + 1.3e-3 * pi; // stream time; the offset keeps frames apart
        if (ts + kFrameUs * 1e-6 <= t0 || ts >= t1) continue;
        const int kind = (int)(((s / kNumPlanes) % 5 + 5) % 5);
        chips(frame(p, stateAt(p, lat0, lon0, wall0 + ts), kind), ch);
        const double amp = noiseAmp * std::pow(10.0, p.snrDb / 20);
        const double ph0 = std::fmod(s * 2.39996, 2 * M_PI); // a different carrier phase per frame
        const long long i0 = std::max(0LL, (long long)std::floor((ts - t0) * rate));
        const long long i1 = std::min((long long)n, (long long)std::ceil((ts + kFrameUs * 1e-6 - t0) * rate) + 1);
        for (long long i = i0; i < i1; i++) {
            // Share of this sample's interval covered by pulses (the receiver integrates).
            const double a = ((t0 + i / rate) - ts) * 2e6, b = a + 2e6 / rate; // in chips
            double on = 0;
            for (int c = std::max(0, (int)std::floor(a)); c <= std::min(239, (int)std::floor(b)); c++)
                if (ch[c]) on += std::min<double>(b, c + 1) - std::max<double>(a, c);
            if (on <= 0) continue;
            const double t = (t0 + i / rate) - ts;
            buf[i] += std::polar(amp * on / (b - a), 2 * M_PI * off * t + ph0);
        }
    }
}

} // namespace adsb
