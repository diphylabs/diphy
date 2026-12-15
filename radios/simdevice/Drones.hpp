// SPDX-License-Identifier: AGPL-3.0-or-later
// Drones for the simulated radio: three drones fly near DIPHYSIM_LAT/DIPHYSIM_LON
// and broadcast Remote ID (ASTM F3411) in Bluetooth LE advertisements, as a
// broadcast module does: every 100 ms an advertisement on each of the three
// advertising channels (2402, 2426 and 2480 MHz), carrying in turn their Basic ID,
// Location (every other one), System (with the pilot's position), Self-ID and
// Operator ID. The packets are real: GFSK at 1 Mbit/s, whitened, with their CRC.
// Each drone flies for a while and is then switched off, so flights begin and end.
// Their IDs start with Q, which no manufacturer or authority uses.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <cstdint>
#include <cstring>
#include <vector>

namespace drones {

constexpr double kChannelHz[3] = {2402e6, 2426e6, 2480e6};
constexpr int kChannelIdx[3] = {37, 38, 39};
constexpr uint32_t kAccessAddress = 0x8E89BED6;
constexpr double kEvery = 0.1; // seconds between advertising events
constexpr double kTableRate = 8e6;

struct Drone {
    const char *id;       // the Basic ID
    int idType;           // 1 serial number, 2 CAA registration
    int uaType;           // 2 multirotor, 4 VTOL
    const char *operatorID;
    const char *selfID;
    uint8_t addr[6];      // Bluetooth static random address, as sent (least significant byte first)
    int path;             // 0 circle, 1 survey, 2 out and back
    double east, north;   // km from the reference point: where the pilot stands
    double on, off;       // minutes switched on, then off
    double phase;         // minutes into the cycle at the epoch
    double height;        // m, cruising
    double speed;         // m/s
};

const Drone kDrones[] = {
    {"QSIM0DRONE00001", 1, 2, "QQQ-OP-SIM-0001", "Roof inspection", {0x01, 0x00, 0x4D, 0x51, 0x00, 0xC0}, 0, 1.2, 0.9, 15, 8, 0, 90, 7},
    {"QSIM0DRONE00002", 1, 2, "QQQ-OP-SIM-0002", "Field survey", {0x02, 0x00, 0x4D, 0x51, 0x00, 0xC0}, 1, -2.4, 0.3, 25, 10, 11, 80, 6},
    {"QQQ-RID-SIM-0003", 2, 4, "QQQ-OP-SIM-0003", "Training flight", {0x03, 0x00, 0x4D, 0x51, 0x00, 0xC0}, 2, 0.2, -0.8, 10, 20, 4, 120, 12},
};
constexpr int kNumDrones = sizeof(kDrones) / sizeof(kDrones[0]);

// ---- where a drone is

struct State {
    bool on;          // switched on (broadcasting)
    int status;       // 1 on the ground, 2 airborne
    double east, north, height; // m from the reference point, m above takeoff
    double speed, dir, vspeed;  // m/s, degrees true, m/s
};

// The position along the path, s seconds into the flight (m east and north of the pilot).
inline void pathAt(const Drone &d, double s, double &e, double &n) {
    const double v = d.speed;
    switch (d.path) {
    case 0: { // circles of 300 m around a point 400 m north-east of the pilot
        const double r = 300, a = v * s / r;
        e = 280 + r * std::sin(a), n = 280 + r * std::cos(a);
        break;
    }
    case 1: { // lawnmower lines 500 m long, 80 m apart, over 6 lines, and back
        const double leg = 500, gap = 80, per = 6 * (leg + gap);
        double x = std::fmod(v * s, 2 * per);
        if (x > per) x = 2 * per - x;
        const int line = (int)(x / (leg + gap));
        const double in = x - line * (leg + gap);
        n = 100 + line * gap + std::max(0.0, in - leg);
        e = (line % 2 == 0 ? std::min(in, leg) : leg - std::min(in, leg)) - 250;
        break;
    }
    default: { // out 1.6 km to the south-east and back
        const double len = 1600;
        double x = std::fmod(v * s, 2 * len);
        if (x > len) x = 2 * len - x;
        e = x * 0.6, n = -x * 0.8;
    }
    }
}

inline State stateAt(const Drone &d, double wall) {
    State st{};
    const double cyc = (d.on + d.off) * 60, t = std::fmod(wall + d.phase * 60, cyc);
    st.on = t < d.on * 60;
    if (!st.on) return st;
    const double up = 25, down = d.on * 60 - 25; // seconds on the ground at each end
    st.status = t > up && t < down ? 2 : 1;
    const double climb = 20; // seconds to climb or descend
    const double fly = std::max(0.0, std::min(t, down) - up);
    double e, n, e2, n2;
    pathAt(d, fly, e, n);
    pathAt(d, fly + 1, e2, n2);
    st.east = d.east * 1000 + e * std::min(1.0, fly / climb), st.north = d.north * 1000 + n * std::min(1.0, fly / climb);
    const double frac = t <= up ? 0 : t < up + climb ? (t - up) / climb : t < down - climb ? 1 : t < down ? (down - t) / climb : 0;
    st.height = d.height * frac;
    st.vspeed = t > up && t < up + climb ? d.height / climb : t > down - climb && t < down ? -d.height / climb : 0;
    if (st.status == 2) {
        st.speed = std::hypot(e2 - e, n2 - n);
        st.dir = std::fmod(std::atan2(e2 - e, n2 - n) * 180 / M_PI + 360, 360);
    }
    return st;
}

// ---- Remote ID messages (25 bytes, as opendroneid-core-c encodes them)

inline void put16(uint8_t *p, uint16_t v) { p[0] = v & 0xFF, p[1] = v >> 8; }
inline void put32(uint8_t *p, int32_t v) {
    for (int i = 0; i < 4; i++) p[i] = (uint8_t)((uint32_t)v >> (8 * i));
}
inline uint16_t alt(double m) { return (uint16_t)std::lround(std::max(0.0, (m + 1000) / 0.5)); }

inline std::vector<uint8_t> basicID(const Drone &d) {
    std::vector<uint8_t> m(25, 0);
    m[0] = 0x02, m[1] = (uint8_t)(d.idType << 4 | d.uaType);
    std::memcpy(&m[2], d.id, std::min<size_t>(20, std::strlen(d.id)));
    return m;
}

inline std::vector<uint8_t> location(const State &st, double lat, double lon, double wall) {
    std::vector<uint8_t> m(25, 0);
    m[0] = 0x12;
    int dir = (int)std::lround(st.dir);
    const bool west = dir >= 180;
    if (west) dir -= 180;
    m[1] = (uint8_t)(st.status << 4 | (west ? 0x02 : 0));
    m[2] = (uint8_t)dir;
    m[3] = (uint8_t)std::lround(std::min(254.0, st.speed / 0.25));
    m[4] = (uint8_t)(int8_t)std::lround(st.vspeed / 0.5);
    put32(&m[5], (int32_t)std::lround(lat * 1e7));
    put32(&m[9], (int32_t)std::lround(lon * 1e7));
    put16(&m[13], alt(st.height + 32)), put16(&m[15], alt(st.height + 45)), put16(&m[17], alt(st.height));
    m[19] = 0x4B, m[20] = 0x34; // 10 m vertical, 3 m horizontal; 3 m baro, 0.3 m/s
    put16(&m[21], (uint16_t)std::lround(std::fmod(wall, 3600) * 10));
    m[23] = 0x01;
    return m;
}

inline std::vector<uint8_t> system(double plat, double plon, double wall) {
    std::vector<uint8_t> m(25, 0);
    m[0] = 0x42, m[1] = 0x04 | 0x01; // EU classification, live pilot position
    put32(&m[2], (int32_t)std::lround(plat * 1e7));
    put32(&m[6], (int32_t)std::lround(plon * 1e7));
    put16(&m[10], 1), m[12] = 0;
    put16(&m[13], 0), put16(&m[15], 0);
    m[17] = 0x12; // open category, class C1
    put16(&m[18], alt(46));
    put32(&m[20], (int32_t)(wall - 1546300800)); // seconds since 2019-01-01
    return m;
}

inline std::vector<uint8_t> text(uint8_t type, uint8_t sub, const char *s, size_t n) {
    std::vector<uint8_t> m(25, 0);
    m[0] = type, m[1] = sub;
    std::memcpy(&m[2], s, std::min(n, std::strlen(s)));
    return m;
}

// ---- Bluetooth LE: the PDU, its CRC and whitening, and the bits on air

inline std::vector<uint8_t> advPDU(const Drone &d, uint8_t counter, const std::vector<uint8_t> &msg) {
    std::vector<uint8_t> payload(d.addr, d.addr + 6);
    const uint8_t sd[] = {0x1E, 0x16, 0xFA, 0xFF, 0x0D, counter}; // service data 0xFFFA, app code 0x0D, counter
    payload.insert(payload.end(), sd, sd + 6);
    payload.insert(payload.end(), msg.begin(), msg.end());
    std::vector<uint8_t> pdu = {0x42, (uint8_t)payload.size()}; // ADV_NONCONN_IND, random address
    pdu.insert(pdu.end(), payload.begin(), payload.end());
    return pdu;
}

inline uint8_t rev8(uint8_t b) {
    uint8_t r = 0;
    for (int i = 0; i < 8; i++) r |= ((b >> i) & 1) << (7 - i);
    return r;
}

// CRC-24 as its three bytes on air (as scapy's BTLE.compute_crc).
inline void crc24(const std::vector<uint8_t> &pdu, uint8_t out[3]) {
    uint32_t state = rev8(0x55) | rev8(0x55) << 8 | rev8(0x55) << 16;
    for (uint8_t byte : pdu) {
        for (int j = 0; j < 8; j++) {
            const uint32_t next = (state ^ byte) & 1;
            byte >>= 1, state >>= 1;
            if (next) state |= 1u << 23, state ^= 0x5A6000;
        }
    }
    out[0] = state & 0xFF, out[1] = (state >> 8) & 0xFF, out[2] = (state >> 16) & 0xFF;
}

inline std::vector<uint8_t> airBits(const std::vector<uint8_t> &pdu, int channel) {
    std::vector<uint8_t> bits = {0, 1, 0, 1, 0, 1, 0, 1}; // preamble 0xAA: the access address starts with a 0
    for (int i = 0; i < 32; i++) bits.push_back((kAccessAddress >> i) & 1);
    std::vector<uint8_t> body(pdu);
    uint8_t c[3];
    crc24(pdu, c);
    body.insert(body.end(), c, c + 3);
    uint8_t reg[7] = {1};
    for (int i = 0; i < 6; i++) reg[1 + i] = (channel >> (5 - i)) & 1;
    for (uint8_t byte : body) {
        for (int j = 0; j < 8; j++) {
            const uint8_t o = reg[6];
            bits.push_back(((byte >> j) & 1) ^ o);
            const uint8_t nreg[7] = {o, reg[0], reg[1], reg[2], (uint8_t)(reg[3] ^ o), reg[4], reg[5]};
            std::memcpy(reg, nreg, 7);
        }
    }
    return bits;
}

// GFSK: ±250 kHz, Gaussian-filtered with BT = 0.5, at kTableRate.
inline synth::Burst burst(const std::vector<uint8_t> &bits, double start, double hz, double amp) {
    const int sps = (int)(kTableRate / 1e6), n = (int)bits.size() * sps;
    std::vector<double> nrz(n);
    for (int i = 0; i < n; i++) nrz[i] = bits[i / sps] ? 1 : -1;
    const double sigma = std::sqrt(std::log(2.0)) / (2 * M_PI * 0.5) * sps;
    const int half = (int)std::ceil(3 * sigma);
    std::vector<double> g(2 * half + 1);
    double sum = 0;
    for (int k = -half; k <= half; k++) sum += g[k + half] = std::exp(-0.5 * k * k / (sigma * sigma));
    std::vector<double> f(n + 2 * sps, 0.0);
    for (int i = 0; i < (int)f.size(); i++) {
        double acc = 0;
        for (int k = -half; k <= half; k++) {
            const int j = i - sps + k;
            acc += g[k + half] * (j < 0 ? -1.0 : j >= n ? nrz[n - 1] : nrz[j]);
        }
        f[i] = 250e3 * acc / sum;
    }
    synth::Burst b;
    b.start = start, b.hz = hz, b.amp = amp, b.rate = kTableRate;
    synth::integrate(b, f);
    b.env.assign(f.size(), 1.f);
    for (int i = 0; i < sps && i < (int)f.size(); i++) b.env[i] = b.env[f.size() - 1 - i] = (float)i / sps; // soft edges
    return b;
}

// ---- rendering

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   double lat0, double lon0, synth::Cache &cache) {
    bool any = false;
    for (double ch : kChannelHz) any = any || std::fabs(ch - freq) < rate / 2 - 0.6e6; // the packet is about 1.2 MHz wide
    if (!any) return;
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    const double mPerDegLat = 111320, mPerDegLon = 111320 * std::cos(lat0 * M_PI / 180);
    for (int di = 0; di < kNumDrones; di++) {
        const Drone &d = kDrones[di];
        const double offset = di * 0.031; // the drones' events do not line up
        for (long long k = (long long)std::floor((w0 - offset) / kEvery) - 1; k <= (long long)std::floor((w1 - offset) / kEvery); k++) {
            const double at = k * kEvery + offset;
            for (int c = 0; c < 3; c++) {
                if (std::fabs(kChannelHz[c] - freq) >= rate / 2 - 0.6e6) continue;
                const double start = at + c * 0.0006;
                if (start > w1 || start + 0.0005 < w0) continue;
                const long long key = (k * kNumDrones + di) * 3 + c;
                const synth::Burst &b = cache.get(key, [&] {
                    const State st = stateAt(d, at);
                    if (!st.on) return synth::Burst{};
                    const double lat = lat0 + st.north / mPerDegLat, lon = lon0 + st.east / mPerDegLon;
                    const double plat = lat0 + d.north * 1000 / mPerDegLat, plon = lon0 + d.east * 1000 / mPerDegLon;
                    std::vector<uint8_t> msg;
                    switch (k % 8) {
                    case 0: msg = basicID(d); break;
                    case 2: msg = system(plat, plon, at); break;
                    case 4: msg = text(0x32, 0, d.selfID, 23); break;
                    case 6: msg = text(0x52, 0, d.operatorID, 20); break;
                    default: msg = location(st, lat, lon, at);
                    }
                    // Weaker with distance: about 30 dB above the noise at 1 km.
                    const double km = std::max(0.2, std::hypot(st.east, st.north) / 1000);
                    const double snr = std::max(12.0, std::min(45.0, 30 - 20 * std::log10(km)));
                    return burst(airBits(advPDU(d, (uint8_t)(k / 8), msg), kChannelIdx[c]), start, kChannelHz[c],
                                 noiseAmp * std::pow(10.0, snr / 20));
                });
                if (b.amp > 0) synth::render(buf, t0, wall0, rate, freq, b, 0.6e6);
            }
        }
    }
}

} // namespace drones
