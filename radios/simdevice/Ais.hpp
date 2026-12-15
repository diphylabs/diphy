// SPDX-License-Identifier: AGPL-3.0-or-later
// AIS for the simulated radio: a few ships sailing circles around a reference
// point, a moored tug, a sailing yacht (class B), a buoy (aid to navigation) and
// a base station send AIS messages on 161.975 MHz (channel A) and 162.025 MHz
// (channel B): HDLC frames, NRZI coded, GMSK modulated at 9600 Bd as real
// transponders do, so a decoder such as AIS-catcher tuned to a simulated radio
// sees traffic. Their MMSIs use MID 200, which is not allocated to any country,
// so no real vessel's number appears.
#pragma once
#include <cmath>
#include <complex>
#include <cstdint>
#include <cstring>
#include <ctime>
#include <vector>

namespace ais {

constexpr double kChan[2] = {161.975e6, 162.025e6};
constexpr double kBaud = 9600;
constexpr double kSlot = 60.0 / 2250; // one AIS slot, 26.67 ms
constexpr double kGrid = 2.0;         // the schedule repeats on a 2 s grid (75 slots), so transmissions never collide
constexpr double kKmPerDegLat = 111.32;

enum Kind { ClassA, ClassB, AtoN, Base };

struct Station {
    uint32_t mmsi;
    Kind kind;
    const char *name;
    const char *call;
    int type;          // ship type (AIS code) or aid type for an AtoN
    int status;        // navigation status: 0 under way, 5 moored, 7 fishing
    int dim[4];        // to bow, stern, port, starboard (m)
    double draught;    // m
    const char *dest;
    double radiusKm;   // circle around the reference point (0: fixed)
    double speedKn;
    double phase;      // starting angle (radians), or the bearing for a fixed station
    int dir;           // +1 counter-clockwise, -1 clockwise
    double snrDb;      // level above the noise floor at the receiver
    int every;         // a position report every this many grid steps (2 s each)
    int slot;          // slot of the position report within the grid step
    int staticSlot;    // slot of the static report (every 30 s), -1 for none
};

const Station kStations[] = {
    {200100001, ClassA, "DIPHY STAR", "DPHY1", 70, 0, {90, 30, 12, 10}, 7.2, "IJMUIDEN", 12, 12, 0.3, 1, 18, 3, 0, 20},
    {200100002, ClassA, "LABS EXPLORER", "DPHY2", 80, 0, {140, 40, 16, 16}, 11.5, "ROTTERDAM", 25, 14, 2.1, -1, 14, 2, 3, 23},
    {200100003, ClassA, "SPECTRUM", "DPHY3", 60, 0, {70, 20, 8, 8}, 3.8, "AMSTERDAM", 8, 18, 4.0, 1, 22, 1, 6, 26},
    {200100004, ClassA, "WATERFALL", "DPHY4", 30, 7, {15, 5, 3, 3}, 2.5, "", 18, 6, 5.2, -1, 12, 4, 9, 29},
    {200100005, ClassA, "QUIET HARBOUR", "DPHY5", 52, 5, {22, 8, 4, 4}, 3.2, "", 4, 0, 1.0, 1, 20, 15, 12, 32},
    {200200006, ClassB, "SEAGULL", "DPHY6", 37, 0, {8, 2, 2, 2}, 0, "", 5, 6, 3.5, 1, 16, 15, 15, 35},
    {992000001, AtoN, "DIPHY BUOY N", "", 20, 0, {0, 0, 0, 0}, 0, "", 6, 0, 5.8, 1, 18, 30, 40, -1},
    {2000001, Base, "", "", 0, 0, {0, 0, 0, 0}, 0, "", 1.5, 0, 0.8, 1, 24, 5, 44, -1},
};
constexpr int kNumStations = sizeof(kStations) / sizeof(kStations[0]);

struct State {
    double lat, lon, sog, cog; // knots, degrees true
};

inline State stateAt(const Station &s, double lat0, double lon0, double t) {
    const double cosLat0 = std::cos(lat0 * M_PI / 180);
    double th = s.phase;
    if (s.speedKn > 0) th += s.dir * (s.speedKn * 1.852 / 3600) / s.radiusKm * t;
    State st;
    st.lat = lat0 + s.radiusKm * std::cos(th) / kKmPerDegLat;
    st.lon = lon0 + s.radiusKm * std::sin(th) / (kKmPerDegLat * cosLat0);
    st.sog = s.speedKn;
    const double vN = -s.dir * std::sin(th), vE = s.dir * std::cos(th);
    st.cog = s.speedKn > 0 ? std::fmod(std::atan2(vE, vN) * 180 / M_PI + 360, 360) : 0;
    return st;
}

// ---- messages (ITU-R M.1371), as a bit string with the first bit first

struct Bits {
    std::vector<uint8_t> v;
    void put(int64_t x, int width) {
        for (int i = width - 1; i >= 0; i--) v.push_back((x >> i) & 1);
    }
    void text(const char *s, int chars) { // six-bit ASCII, padded with '@'
        const size_t n = std::strlen(s);
        for (int i = 0; i < chars; i++) {
            const int c = i < (int)n ? (unsigned char)s[i] : '@';
            put(c >= 64 ? c - 64 : c, 6);
        }
    }
    void lonLat(double lon, double lat) {
        put((int64_t)std::lround(lon * 600000) & 0xFFFFFFF, 28);
        put((int64_t)std::lround(lat * 600000) & 0x7FFFFFF, 27);
    }
    void dims(const int d[4]) { put(d[0], 9); put(d[1], 9); put(d[2], 6); put(d[3], 6); }
};

// kind: 0 position report, 1 static report (part A for class B), 2 class B static part B
inline Bits message(const Station &s, const State &st, int kind, double wall) {
    Bits m;
    const time_t secs = (time_t)wall;
    std::tm utc{};
    gmtime_r(&secs, &utc);
    const int sog = (int)std::lround(st.sog * 10), cog = (int)std::lround(st.cog * 10) % 3600, hdg = (int)std::lround(st.cog) % 360;
    switch (s.kind) {
    case ClassA:
        if (kind == 0) { // 1: position report
            m.put(1, 6); m.put(0, 2); m.put(s.mmsi, 30);
            m.put(s.status, 4); m.put(0, 8); m.put(sog, 10); m.put(1, 1);
            m.lonLat(st.lon, st.lat);
            m.put(cog, 12); m.put(s.speedKn > 0 ? hdg : 511, 9); m.put(utc.tm_sec, 6);
            m.put(0, 2); m.put(0, 3); m.put(0, 1); m.put(0, 19);
        } else { // 5: static and voyage data
            m.put(5, 6); m.put(0, 2); m.put(s.mmsi, 30);
            m.put(0, 2); m.put(0, 30); m.text(s.call, 7); m.text(s.name, 20);
            m.put(s.type, 8); m.dims(s.dim); m.put(1, 4);
            m.put(*s.dest ? utc.tm_mon % 12 + 1 : 0, 4); m.put(*s.dest ? utc.tm_mday : 0, 5); // ETA: today, 18:00 UTC
            m.put(*s.dest ? 18 : 24, 5); m.put(*s.dest ? 0 : 60, 6);
            m.put((int)std::lround(s.draught * 10), 8); m.text(s.dest, 20);
            m.put(0, 1); m.put(0, 1);
        }
        break;
    case ClassB:
        if (kind == 0) { // 18: class B position report
            m.put(18, 6); m.put(0, 2); m.put(s.mmsi, 30); m.put(0, 8);
            m.put(sog, 10); m.put(0, 1); m.lonLat(st.lon, st.lat);
            m.put(cog, 12); m.put(511, 9); m.put(utc.tm_sec, 6); m.put(0, 2);
            m.put(1, 1); m.put(0, 1); m.put(0, 1); m.put(1, 1); m.put(0, 1); m.put(0, 1); m.put(0, 1);
            m.put(0, 20);
        } else if (kind == 1) { // 24 part A: name
            m.put(24, 6); m.put(0, 2); m.put(s.mmsi, 30); m.put(0, 2); m.text(s.name, 20);
        } else { // 24 part B: type, call sign, size
            m.put(24, 6); m.put(0, 2); m.put(s.mmsi, 30); m.put(1, 2);
            m.put(s.type, 8); m.text("DPH", 3); m.put(1, 4); m.put(1, 20);
            m.text(s.call, 7); m.dims(s.dim); m.put(1, 4); m.put(0, 2);
        }
        break;
    case AtoN: // 21: aid-to-navigation report
        m.put(21, 6); m.put(0, 2); m.put(s.mmsi, 30); m.put(s.type, 5); m.text(s.name, 20);
        m.put(1, 1); m.lonLat(st.lon, st.lat); m.dims(s.dim); m.put(1, 4); m.put(utc.tm_sec, 6);
        m.put(0, 1); m.put(0, 8); m.put(0, 1); m.put(0, 1); m.put(0, 1); m.put(0, 1);
        break;
    case Base: // 4: base station report
        m.put(4, 6); m.put(0, 2); m.put(s.mmsi, 30);
        m.put(utc.tm_year + 1900, 14); m.put(utc.tm_mon + 1, 4); m.put(utc.tm_mday, 5);
        m.put(utc.tm_hour, 5); m.put(utc.tm_min, 6); m.put(utc.tm_sec, 6);
        m.put(1, 1); m.lonLat(st.lon, st.lat); m.put(1, 4); m.put(0, 10); m.put(0, 1); m.put(0, 19);
        break;
    }
    return m;
}

// ---- the link layer: an HDLC frame, NRZI coded, as transmitted symbol levels (+1 / -1)

constexpr int kRampBits = 8, kTrainBits = 24, kTailBits = 8;

inline std::vector<int8_t> frame(const Bits &msg) {
    // Octets as packed in the message, sent least significant bit first; FCS is
    // CRC-16/X.25 over the bits as sent, its low octet first.
    const size_t nbytes = msg.v.size() / 8;
    std::vector<uint8_t> sent;
    uint16_t crc = 0xFFFF;
    for (size_t i = 0; i < nbytes; i++)
        for (int b = 7; b >= 0; b--) {
            const uint8_t bit = msg.v[i * 8 + b];
            sent.push_back(bit);
            crc = ((crc ^ bit) & 1) ? (crc >> 1) ^ 0x8408 : crc >> 1;
        }
    crc ^= 0xFFFF;
    for (int b = 0; b < 16; b++) sent.push_back((crc >> b) & 1);

    std::vector<uint8_t> raw;
    for (int i = 0; i < kRampBits; i++) raw.push_back(0);
    for (int i = 0; i < kTrainBits; i++) raw.push_back(i & 1);
    const uint8_t flag[8] = {0, 1, 1, 1, 1, 1, 1, 0};
    raw.insert(raw.end(), flag, flag + 8);
    int ones = 0;
    for (uint8_t b : sent) { // bit stuffing: a 0 after five 1s
        raw.push_back(b);
        ones = b ? ones + 1 : 0;
        if (ones == 5) { raw.push_back(0); ones = 0; }
    }
    raw.insert(raw.end(), flag, flag + 8);
    for (int i = 0; i < kTailBits; i++) raw.push_back(0);

    std::vector<int8_t> lv;
    int level = 0;
    for (uint8_t b : raw) { // NRZI: a 0 changes the level
        if (!b) level ^= 1;
        lv.push_back(level ? 1 : -1);
    }
    return lv;
}

// ---- GMSK (BT 0.4, modulation index 0.5)

// q(t): the phase response, the integral of the Gaussian-filtered frequency
// pulse, tabulated over [-3T, 3T] in symbol periods; 0 before, 1/2 after.
struct Pulse {
    static constexpr int kPer = 64, kSpan = 3;
    double q[2 * kSpan * kPer + 1];
    Pulse() {
        const double bt = 0.4, a = 2 * M_PI * bt / std::sqrt(std::log(2.0));
        auto Q = [](double x) { return 0.5 * std::erfc(x / std::sqrt(2.0)); };
        auto g = [&](double t) { return 0.5 * (Q(a * (t - 0.5)) - Q(a * (t + 0.5))); }; // t in symbol periods
        const double dt = 1.0 / kPer;
        double acc = 0;
        q[0] = 0;
        for (int i = 1; i <= 2 * kSpan * kPer; i++) {
            const double t = -kSpan + i * dt;
            acc += 0.5 * (g(t - dt) + g(t)) * dt;
            q[i] = acc;
        }
        const double scale = 0.5 / acc; // exactly 1/2 at the end
        for (double &v : q) v *= scale;
    }
    double at(double t) const { // t in symbol periods
        if (t <= -kSpan) return 0;
        if (t >= kSpan) return 0.5;
        const double x = (t + kSpan) * kPer;
        const int i = (int)x;
        const double f = x - i;
        return q[i] + f * (q[i + 1] - q[i]);
    }
};

inline const Pulse &pulse() {
    static const Pulse p;
    return p;
}

// Adds the transmissions on air during samples [t0, t0 + n/rate) to buf, for a
// receiver tuned to freq. t0 counts from wall0, the wall-clock start of the
// stream (seconds since the epoch): symbol timing is done on the small stream
// time, as epoch seconds in a double resolve only about 0.2 µs.
inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq,
                   double noiseAmp, double lat0, double lon0) {
    bool any = false;
    for (double c : kChan) any = any || std::fabs(c - freq) <= rate / 2 - 15e3;
    if (!any) return;
    const size_t n = buf.size();
    const double t1 = t0 + n / rate;
    const long long base = (long long)std::floor(wall0 / kGrid); // grid steps are numbered on the wall clock
    const double frac = wall0 - base * kGrid;                   // so every radio sees the same traffic
    const long long j0 = (long long)std::floor((t0 + frac - 1) / kGrid) - 1;
    const long long j1 = (long long)std::floor((t1 + frac) / kGrid);
    const Pulse &P = pulse();
    const double T = 1 / kBaud;
    for (long long j = j0; j <= j1; j++) {
        const long long g = base + j;
        for (int si = 0; si < kNumStations; si++) {
            const Station &s = kStations[si];
            // What it sends in this grid step: a position report, and every 15 steps (30 s) a static report.
            for (int what = 0; what < 2; what++) {
                int slot, kind;
                if (what == 0) {
                    if (((g + si) % s.every + s.every) % s.every != 0) continue;
                    slot = s.slot, kind = 0;
                } else {
                    if (s.staticSlot < 0 || ((g + si) % 15 + 15) % 15 != 0) continue;
                    slot = s.staticSlot;
                    kind = s.kind == ClassB ? 1 + (int)((g / 15) & 1) : 1;
                }
                const double ts = j * kGrid - frac + slot * kSlot + 1e-3; // stream time of the first symbol
                if (ts >= t1 || ts + 0.06 <= t0) continue;
                const int ch = (int)(((g / s.every) + kind) & 1);
                const double off = kChan[ch] - freq;
                if (std::fabs(off) > rate / 2 - 15e3) continue;
                const double wall = wall0 + ts;
                const std::vector<int8_t> lv = frame(message(s, stateAt(s, lat0, lon0, wall), kind, wall));
                const int nb = (int)lv.size();
                if (ts + nb * T <= t0) continue;
                std::vector<int> pre(nb + 1, 0); // prefix sums of the levels
                for (int k = 0; k < nb; k++) pre[k + 1] = pre[k] + lv[k];
                const double amp = noiseAmp * std::pow(10.0, s.snrDb / 20);
                const double ph0 = std::fmod(g * 2.39996 + si, 2 * M_PI); // a different carrier phase per frame
                const long long i0 = std::max(0LL, (long long)std::floor((ts - t0) * rate));
                const long long i1 = std::min((long long)n, (long long)std::ceil((ts + nb * T - t0) * rate));
                for (long long i = i0; i < i1; i++) {
                    const double t = (t0 + i / rate) - ts, u = t / T; // time into the frame, in symbols
                    if (u < 0 || u >= nb) continue;
                    // Symbol k is centred on (k + 1/2) T; those more than 3 T past add their full 1/2.
                    const int klo = std::max(0, std::min(nb, (int)std::floor(u - 0.5 - Pulse::kSpan)));
                    const int khi = std::min(nb - 1, (int)std::ceil(u - 0.5 + Pulse::kSpan));
                    double phase = 0.5 * pre[klo];
                    for (int k = klo; k <= khi; k++) phase += lv[k] * P.at(u - (k + 0.5));
                    phase *= M_PI; // 2 pi h with h = 1/2
                    // Ramp the carrier up over the first symbols and down over the last.
                    double env = 1;
                    if (u < kRampBits) env = std::sin(0.5 * M_PI * u / kRampBits);
                    else if (u > nb - kTailBits) env = std::sin(0.5 * M_PI * (nb - u) / kTailBits);
                    buf[i] += std::polar(amp * env * env, 2 * M_PI * off * t + phase + ph0);
                }
            }
        }
    }
}

} // namespace ais
