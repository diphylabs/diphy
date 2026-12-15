// SPDX-License-Identifier: AGPL-3.0-or-later
// A Morse beacon for the simulated radio: on 14.040 MHz (the CW end of the 20 m
// amateur band) it keys its callsign and locator at 18 words per minute, then a
// long dash, over and over, as a CW decoder (in OpenWebRX+) expects. Its callsign
// starts with Q, a prefix no country has.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <string>
#include <vector>

namespace beacon {

constexpr double kFreq = 14.040e6;
constexpr double kWpm = 18, kDot = 1.2 / kWpm; // seconds
constexpr double kSnrDb = 22;

inline std::string text(double lat0, double lon0) {
    const std::string loc = synth::locator(lat0, lon0);
    return "VVV VVV DE Q0SIM/B Q0SIM/B LOC " + loc.substr(0, 4) + std::string(1, (char)(loc[4] - 32)) +
           std::string(1, (char)(loc[5] - 32)) + " DIPHY LABS SIMULATOR =";
}

// One round: the text, a 4 s dash, then 3 s of silence.
inline synth::Burst burst(double start, double amp, const std::string &txt) {
    int dots = 0;
    std::vector<std::pair<double, double>> on;
    for (const auto &iv : synth::keying(txt.c_str(), dots)) on.push_back({iv.first * kDot, iv.second * kDot});
    const double dash = dots * kDot + 0.5;
    on.push_back({dash, dash + 4});
    synth::Burst b;
    b.start = start, b.hz = kFreq, b.amp = amp, b.rate = 2000;
    b.env = synth::keyed(on, dash + 7, b.rate, 5e-3);
    return b;
}

inline double length(const std::string &txt) {
    int dots = 0;
    synth::keying(txt.c_str(), dots);
    return dots * kDot + 0.5 + 7;
}

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   double lat0, double lon0, synth::Cache &cache) {
    if (std::fabs(kFreq - freq) > rate / 2 - 2e3) return;
    const std::string txt = text(lat0, lon0);
    const double len = length(txt), w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    for (long long c = (long long)std::floor(w0 / len) - 1; c <= (long long)std::floor(w1 / len); c++) {
        const double amp = noiseAmp * std::pow(10.0, kSnrDb / 20);
        synth::render(buf, t0, wall0, rate, freq, cache.get(c, [&] { return burst(c * len, amp, txt); }), 2e3);
    }
}

} // namespace beacon
