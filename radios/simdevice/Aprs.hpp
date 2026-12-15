// SPDX-License-Identifier: AGPL-3.0-or-later
// APRS for the simulated radio: a few stations around the reference point (a home
// station, a car driving circles, a weather station and a digipeater) send AX.25
// UI frames on 144.800 MHz, AFSK at 1200 Bd (Bell 202 tones) on FM, as a packet
// decoder such as Direwolf (in OpenWebRX+) expects. Their callsigns start with Q,
// a prefix no country has, so no real station's callsign appears.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

namespace aprs {

constexpr double kFreq = 144.8e6;
constexpr double kBaud = 1200, kMark = 1200, kSpace = 2200, kDeviation = 3000;
constexpr double kCycle = 60; // the schedule repeats every minute
constexpr double kKmPerDegLat = 111.32;

enum Kind { Home, Car, Weather, Digi };

struct Station {
    const char *call;
    int ssid;
    Kind kind;
    char table, symbol; // APRS symbol
    double radiusKm;    // circle around the reference point (0: fixed)
    double speedKmh;
    double bearing;     // fixed position (or start of the circle), radians from north
    double at[2];       // seconds into each minute it sends (-1: not)
    double snrDb;
    const char *comment;
};

const Station kStations[] = {
    {"Q0SIM", 10, Home, '/', '-', 0, 0, 0.6, {5, -1}, 26, "Diphy Labs simulated station"},
    {"Q1LAB", 9, Car, '/', '>', 9, 50, 2.0, {14, 44}, 20, "Simulated car, driving circles"},
    {"Q2WX", 0, Weather, '/', '_', 0, 0, 3.9, {24, -1}, 22, ""},
    {"Q3DIG", 0, Digi, '/', '#', 0, 0, 5.1, {34, -1}, 18, "WIDE1-1 digipeater (simulated)"},
};
constexpr int kNumStations = sizeof(kStations) / sizeof(kStations[0]);

inline void position(const Station &s, double lat0, double lon0, double wall, double &lat, double &lon, double &course, double &kmh) {
    double th = s.bearing, r = s.radiusKm > 0 ? s.radiusKm : 2.5 + 1.5 * s.bearing; // fixed stations: a few km out
    if (s.speedKmh > 0) th += (s.speedKmh / 3600) / s.radiusKm * std::fmod(wall, 86400);
    lat = lat0 + r * std::cos(th) / kKmPerDegLat;
    lon = lon0 + r * std::sin(th) / (kKmPerDegLat * std::cos(lat0 * M_PI / 180));
    course = std::fmod(th * 180 / M_PI + 90 + 360, 360); // clockwise: the heading is the bearing plus 90°
    kmh = s.speedKmh;
}

// The APRS information field: an uncompressed position report (with course and
// speed, or weather), without timestamp.
inline std::string info(const Station &s, double lat0, double lon0, double wall) {
    double lat, lon, course, kmh;
    position(s, lat0, lon0, wall, lat, lon, course, kmh);
    char la[16], lo[16], out[200];
    const double alat = std::fabs(lat), alon = std::fabs(lon);
    std::snprintf(la, sizeof la, "%02d%05.2f%c", (int)alat, (alat - (int)alat) * 60, lat >= 0 ? 'N' : 'S');
    std::snprintf(lo, sizeof lo, "%03d%05.2f%c", (int)alon, (alon - (int)alon) * 60, lon >= 0 ? 'E' : 'W');
    if (s.kind == Car) {
        const int crs = (int)std::lround(course) % 360;
        std::snprintf(out, sizeof out, "!%s%c%s%c%03d/%03d%s", la, s.table, lo, s.symbol, crs ? crs : 360, // 000: unknown
                      (int)std::lround(kmh / 1.852), s.comment);
    } else if (s.kind == Weather) { // a daily cycle: wind, temperature (°F), humidity and pressure (0.1 hPa)
        const double d = 2 * M_PI * std::fmod(wall, 86400) / 86400;
        const int wdir = (int)std::lround(225 + 40 * std::sin(d * 3)) % 360, wspd = (int)std::lround(8 + 5 * std::sin(d * 5));
        const int gust = wspd + 6, temp = (int)std::lround(54 + 9 * std::sin(d - 2.2)), hum = (int)std::lround(72 - 15 * std::sin(d - 2.2));
        const int baro = (int)std::lround(10150 + 30 * std::sin(d / 2));
        std::snprintf(out, sizeof out, "!%s%c%s%c%03d/%03dg%03dt%03dr000p000P000h%02db%05dDiphy Labs simulated weather", la, s.table,
                      lo, s.symbol, wdir, wspd, gust, temp, hum % 100, baro);
    } else {
        std::snprintf(out, sizeof out, "!%s%c%s%c%s", la, s.table, lo, s.symbol, s.comment);
    }
    return out;
}

// ---- AX.25: the frame as sent, bits after stuffing, with the flags around it

inline void address(std::vector<uint8_t> &f, const char *call, int ssid, bool last, bool cmd) {
    const size_t len = std::strlen(call);
    for (size_t i = 0; i < 6; i++) f.push_back((uint8_t)((i < len ? call[i] : ' ') << 1));
    f.push_back((uint8_t)((cmd ? 0x80 : 0) | 0x60 | (ssid << 1) | (last ? 1 : 0)));
}

inline std::vector<uint8_t> bits(const Station &s, const std::string &text) {
    std::vector<uint8_t> f;
    address(f, "APZDPH", 0, false, true); // destination: APZ, an experimental software id
    address(f, s.call, s.ssid, false, false);
    address(f, "WIDE1", 1, false, false);
    address(f, "WIDE2", 1, true, false);
    f.push_back(0x03); // UI frame
    f.push_back(0xF0); // no layer 3
    f.insert(f.end(), text.begin(), text.end());
    uint16_t crc = 0xFFFF; // CRC-16/X.25, low octet first
    std::vector<uint8_t> data;
    for (uint8_t byte : f)
        for (int b = 0; b < 8; b++) {
            const uint8_t bit = (byte >> b) & 1;
            data.push_back(bit);
            crc = ((crc ^ bit) & 1) ? (crc >> 1) ^ 0x8408 : crc >> 1;
        }
    crc ^= 0xFFFF;
    for (int b = 0; b < 16; b++) data.push_back((crc >> b) & 1);

    std::vector<uint8_t> raw;
    const uint8_t flag[8] = {0, 1, 1, 1, 1, 1, 1, 0};
    for (int i = 0; i < 32; i++) raw.insert(raw.end(), flag, flag + 8); // about 210 ms of flags to open the squelch
    int ones = 0;
    for (uint8_t b : data) { // bit stuffing: a 0 after five 1s
        raw.push_back(b);
        ones = b ? ones + 1 : 0;
        if (ones == 5) { raw.push_back(0); ones = 0; }
    }
    for (int i = 0; i < 3; i++) raw.insert(raw.end(), flag, flag + 8);
    return raw;
}

// The burst: NRZI (a 0 changes the tone) at 1200 Bd, mark 1200 Hz, space 2200 Hz, on FM.
inline synth::Burst burst(const Station &s, double start, double amp, double lat0, double lon0) {
    const std::vector<uint8_t> raw = bits(s, info(s, lat0, lon0, start));
    synth::Burst b;
    b.start = start, b.hz = kFreq, b.amp = amp, b.rate = 48000;
    const double spb = b.rate / kBaud;
    const size_t n = (size_t)std::ceil(raw.size() * spb) + 1;
    std::vector<double> dev(n);
    bool mark = true;
    double tone = 0; // audio tone phase, cycles
    size_t k = 0;
    for (size_t i = 0; i < n; i++) {
        const size_t bit = std::min(raw.size() - 1, (size_t)(i / spb));
        while (k <= bit) {
            if (!raw[k]) mark = !mark;
            k++;
        }
        dev[i] = kDeviation * synth::sin1(tone);
        tone += (mark ? kMark : kSpace) / b.rate;
    }
    synth::integrate(b, dev);
    // A short rise and fall of the carrier.
    b.env.assign(n, 1.f);
    for (size_t i = 0; i < std::min<size_t>(n, 480); i++) b.env[i] = b.env[n - 1 - i] = (float)i / 480;
    return b;
}

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   double lat0, double lon0, synth::Cache &cache) {
    if (std::fabs(kFreq - freq) > rate / 2 - 10e3) return;
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    const long long c0 = (long long)std::floor(w0 / kCycle) - 1, c1 = (long long)std::floor(w1 / kCycle);
    for (long long c = c0; c <= c1; c++)
        for (int si = 0; si < kNumStations; si++)
            for (int a = 0; a < 2; a++) {
                const Station &s = kStations[si];
                if (s.at[a] < 0) continue;
                const double start = c * kCycle + s.at[a];
                if (start > w1 || start + 2 < w0) continue;
                const long long key = (long long)start * 16 + si * 2 + a;
                const double amp = noiseAmp * std::pow(10.0, s.snrDb / 20);
                synth::render(buf, t0, wall0, rate, freq, cache.get(key, [&] { return burst(s, start, amp, lat0, lon0); }), 10e3);
            }
}

} // namespace aprs
