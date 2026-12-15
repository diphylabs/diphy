// SPDX-License-Identifier: AGPL-3.0-or-later
// Sensors for the simulated radio: two temperature and humidity sensors (an
// outdoor and an indoor one) on 433.92 MHz send Nexus-TH reports, on-off keyed
// and pulse-position coded, as a sensor decoder such as rtl_433 (in OpenWebRX+)
// expects. Their readings follow the time of day.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <cstdint>
#include <vector>

namespace ism {

constexpr double kFreq = 433.92e6;

struct Sensor {
    uint8_t id;
    int channel;     // 1..3
    double offsetHz; // from 433.92 MHz: cheap sensors are rarely on it
    double every;    // seconds between reports
    double at;       // offset of the schedule
    double tempC, tempSwing, hum, humSwing;
    double snrDb;
};

const Sensor kSensors[] = {
    {0x3C, 1, 14e3, 45, 3, 12, 6, 72, 14, 28},  // outdoor
    {0xC7, 2, -21e3, 50, 23, 21, 0.8, 46, 4, 22}, // indoor
};
constexpr int kNumSensors = sizeof(kSensors) / sizeof(kSensors[0]);

// 36 bits: id (8), battery ok (1), 0 (1), channel - 1 (2), temperature in 0.1 °C (12,
// signed), 1111 (4), humidity in % (8).
inline std::vector<uint8_t> bits(const Sensor &s, double wall) {
    const double d = 2 * M_PI * std::fmod(wall, 86400) / 86400 - 2.4; // warmest in the afternoon
    const int temp = (int)std::lround(10 * (s.tempC + s.tempSwing * std::sin(d)));
    const int hum = std::max(1, std::min(99, (int)std::lround(s.hum - s.humSwing * std::sin(d))));
    std::vector<uint8_t> v;
    auto put = [&](uint32_t x, int width) {
        for (int i = width - 1; i >= 0; i--) v.push_back((x >> i) & 1);
    };
    put(s.id, 8), put(1, 1), put(0, 1), put((uint32_t)(s.channel - 1), 2), put((uint32_t)temp & 0xFFF, 12), put(0xF, 4), put((uint32_t)hum, 8);
    return v;
}

// The burst: 12 repeats, each bit a 500 µs pulse then a 1 ms (0) or 2 ms (1) gap, 4 ms between repeats.
inline synth::Burst burst(const Sensor &s, double start, double amp) {
    const std::vector<uint8_t> v = bits(s, start);
    std::vector<std::pair<double, double>> on;
    double t = 0;
    for (int r = 0; r < 12; r++) {
        for (uint8_t b : v) {
            on.push_back({t, t + 500e-6});
            t += 500e-6 + (b ? 2e-3 : 1e-3);
        }
        on.push_back({t, t + 500e-6}); // the pulse that ends the last gap
        t += 500e-6 + 4e-3;
    }
    synth::Burst b;
    b.start = start, b.hz = kFreq + s.offsetHz, b.amp = amp, b.rate = 100e3;
    b.env = synth::keyed(on, t, b.rate, 10e-6);
    return b;
}

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   synth::Cache &cache) {
    if (std::fabs(kFreq - freq) > rate / 2) return;
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    for (int si = 0; si < kNumSensors; si++) {
        const Sensor &s = kSensors[si];
        for (long long c = (long long)std::floor((w0 - s.at) / s.every) - 1; c <= (long long)std::floor((w1 - s.at) / s.every); c++) {
            const double start = c * s.every + s.at;
            if (start > w1 || start + 2 < w0) continue;
            const double amp = noiseAmp * std::pow(10.0, s.snrDb / 20);
            synth::render(buf, t0, wall0, rate, freq, cache.get(c * kNumSensors + si, [&] { return burst(s, start, amp); }), 5e3);
        }
    }
}

} // namespace ism
