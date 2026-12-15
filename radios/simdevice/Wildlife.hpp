// SPDX-License-Identifier: AGPL-3.0-or-later
// Animal radio tags for the Wildlife tool on the simulated radio:
//  - coded tags of the Motus network on 150.100 MHz (Europe) and 166.380 MHz
//    (the Americas): bursts of four 2.5 ms pulses whose gaps are the tag's code,
//    every burst interval. One is a bat at a roost near the antenna, heard all
//    the time and weakly; the others are birds flying past every hour or two,
//    rising out of the noise for a few minutes and fading again;
//  - two collar beacons near 150.1 MHz, one 20 to 25 ms pulse at a steady rate,
//    each on its own frequency. The fox's collar goes into mortality mode (twice
//    the rate) for half an hour every three hours.
// Their codes are made up (none is a registered Motus tag). Like the other
// simulated signals, all follow the wall clock, so every simulated radio hears
// the same thing at the same time.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <complex>
#include <vector>

namespace wildlife {

constexpr double kBinHz = 2000;  // levels are given as the detector sees them: in a 2 kHz bin
constexpr double kPulse = 0.0025;

struct Coded {
    double hz;       // where it sends (nominal plus its own offset)
    double gaps[3];  // ms
    double bi;       // s
    double period;   // s between visits (0: always there)
    double stay;     // s each visit lasts
    double offset;   // s, where in the period the visit is
    double peak;     // dB in a 2 kHz bin at the closest
};

const Coded kCoded[] = {
    {150.100e6 + 1200, {22.0, 19.6, 24.4}, 9.7, 0, 0, 0, 13},          // a bat at its roost
    {150.100e6 - 600, {31.7, 44.2, 27.5}, 12.3, 2700, 300, 400, 26},    // a thrush passing, every 45 min
    {150.100e6 + 300, {25.1, 36.9, 41.3}, 19.9, 5400, 420, 2100, 21},   // a warbler, every 90 min
    {166.380e6 + 900, {28.4, 23.2, 33.8}, 6.1, 3600, 360, 1200, 24},    // a sparrow in the Americas
    {166.380e6 - 1500, {19.8, 46.5, 30.2}, 14.9, 4800, 480, 3000, 18},
};

struct Collar {
    double hz;
    double ppm;      // pulses a minute
    double width;    // s
    double db;       // dB in a 2 kHz bin
    bool mortality;  // goes to twice the rate now and then
};

const Collar kCollars[] = {
    {150.0605e6, 40, 0.020, 12, true},   // a fox
    {150.1825e6, 55, 0.025, 9, false},   // a roe deer, farther
};

// A tag's level at a wall-clock time (dB in a 2 kHz bin), or below -50 when it is away.
inline double codedLevel(const Coded &c, double wall, int i) {
    double db = c.peak;
    if (c.period > 0) {
        const double ph = std::fmod(wall - c.offset + 1e9 * c.period, c.period);
        if (ph > c.stay) return -99;
        const double u = (ph - c.stay / 2) / (c.stay / 2); // -1 .. 1 over the visit
        db = c.peak - 22 * u * u;
    }
    return db + 2.0 * std::sin(wall / (37.0 + 11 * i)) + 1.0 * std::sin(wall / 7.3 + i); // fading
}

inline double collarRate(const Collar &c, double wall) {
    if (c.mortality && std::fmod(wall, 3 * 3600.0) < 1800) return 2 * c.ppm;
    return c.ppm;
}

// The amplitude of a level given in a 2 kHz bin, for samples at rate.
inline double ampOf(double db, double noiseAmp, double rate) {
    return noiseAmp * std::pow(10.0, (db - 10 * std::log10(rate / kBinHz)) / 20);
}

// One burst: four pulses with raised-cosine edges, as an envelope at 20 kHz.
inline synth::Burst burst(const Coded &c, long long k, double amp) {
    synth::Burst b;
    b.start = k * c.bi;
    b.hz = c.hz;
    b.amp = amp;
    b.rate = 20000;
    std::vector<std::pair<double, double>> on;
    double t = 0;
    for (int i = 0; i < 4; i++) {
        if (i > 0) t += c.gaps[i - 1] / 1000;
        on.push_back({t, t + kPulse - 0.0002});
    }
    b.env = synth::keyed(on, t + kPulse + 0.002, b.rate, 0.0002);
    return b;
}

inline synth::Burst pulse(const Collar &c, double start, double amp) {
    synth::Burst b;
    b.start = start;
    b.hz = c.hz;
    b.amp = amp;
    b.rate = 20000;
    b.env = synth::keyed({{0, c.width - 0.001}}, c.width + 0.002, b.rate, 0.001);
    return b;
}

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   synth::Cache &cache) {
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    const double edge = rate / 2 - 3e3;
    for (int i = 0; i < (int)(sizeof(kCoded) / sizeof(kCoded[0])); i++) {
        const Coded &c = kCoded[i];
        if (std::fabs(c.hz - freq) > edge) continue;
        for (long long k = (long long)std::floor(w0 / c.bi) - 1; k <= (long long)std::floor(w1 / c.bi); k++) {
            const double db = codedLevel(c, k * c.bi, i);
            if (db < -50) continue;
            const synth::Burst &b = cache.get(((long long)i << 40) | (k & 0xFFFFFFFFFFLL),
                                              [&] { return burst(c, k, ampOf(db, noiseAmp, rate)); });
            if (b.start > w1 || b.start + b.length() < w0) continue;
            synth::render(buf, t0, wall0, rate, freq, b, 2e3);
        }
    }
    for (int i = 0; i < (int)(sizeof(kCollars) / sizeof(kCollars[0])); i++) {
        const Collar &c = kCollars[i];
        if (std::fabs(c.hz - freq) > edge) continue;
        // Pulses on a grid of the fast rate; the slow rate keeps every other one.
        const double step = 60 / (2 * c.ppm);
        for (long long k = (long long)std::floor(w0 / step) - 1; k <= (long long)std::floor(w1 / step); k++) {
            const double at = k * step + 0.3 * i;
            if (collarRate(c, at) < 2 * c.ppm && (k & 1)) continue;
            const double db = c.db + 2.5 * std::sin(at / (53.0 + 17 * i)) + 1.0 * std::sin(at / 5.1 + i);
            const synth::Burst &b = cache.get(((long long)(16 + i) << 40) | (k & 0xFFFFFFFFFFLL),
                                              [&] { return pulse(c, at, ampOf(db, noiseAmp, rate)); });
            if (b.start > w1 || b.start + b.length() < w0) continue;
            synth::render(buf, t0, wall0, rate, freq, b, 2e3);
        }
    }
}

} // namespace wildlife
