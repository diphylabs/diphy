// SPDX-License-Identifier: AGPL-3.0-or-later
// Signals for the Science tool on the simulated radio:
//  - the 21 cm hydrogen line: the noise is raised by a few percent around
//    1420.406 MHz, in a profile of three clouds whose velocities and strengths
//    follow sidereal time, as a fixed antenna sees the Galaxy drift by;
//  - meteor echoes of a distant transmitter's carrier on 143.050 MHz (where
//    GRAVES is): short pings and now and then a long one, more of them before
//    dawn than in the evening, as real meteors come;
//  - a carrier on 10 MHz whose frequency wanders by a fraction of a hertz over the
//    day, with slower and faster waves on top, and whose level fades at night,
//    as a time-signal station heard over the ionosphere does.
// Like the other simulated signals, all follow the wall clock, so every simulated
// radio hears the same thing at the same time.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <complex>
#include <vector>

namespace science {

// ---- hydrogen line
constexpr double kHiRest = 1420405751.768;
constexpr double kC = 299792.458; // km/s

struct Cloud {
    double v0, swing, phase; // km/s: velocity, and how far it moves over a sidereal day
    double width;            // km/s (FWHM)
    double peak;             // the profile's height, as a share of the noise
};

const Cloud kClouds[] = {
    {-5, 25, 0.0, 20, 0.05},
    {-45, 40, 1.9, 28, 0.03},
    {30, 35, 4.1, 18, 0.025},
};

// Coloured noise around the line: each cloud is the receiver noise through a
// complex one-pole resonator at its frequency. Its output is in phase with the
// noise at its centre, so the spectrum there is |1 + H|² ≈ 1 + 2·peak' above the
// floor: a hump a few percent high, as the line is in a small dish.
struct Hydrogen {
    std::complex<double> y[3];
    std::complex<double> pole[3];
    double gain[3] = {0, 0, 0};
    double rate = 0, freq = 0, at = -1e9;
    bool on = false;

    void prepare(double r, double f, double wall) {
        if (r == rate && f == freq && wall - at < 10) return;
        rate = r, freq = f, at = wall;
        on = std::fabs(kHiRest - freq) < rate / 2;
        const double sid = 2 * M_PI * std::fmod(wall, 86164.0905) / 86164.0905;
        for (int k = 0; k < 3; k++) {
            const Cloud &c = kClouds[k];
            const double v = c.v0 + c.swing * std::sin(sid + c.phase);
            const double hz = kHiRest * (1 - v / kC) - freq;            // offset in the passband
            const double bw = kHiRest * c.width / kC;                   // Hz
            const double r1 = std::exp(-M_PI * bw / rate);
            pole[k] = std::polar(r1, 2 * M_PI * hz / rate);
            const double peak = c.peak * (0.6 + 0.4 * std::cos(sid * 2 + c.phase)); // brighter in some directions
            gain[k] = 0.5 * peak * (1 - r1);
        }
    }

    // The hump to add to one sample of receiver noise nz.
    std::complex<double> add(std::complex<double> nz) {
        std::complex<double> s;
        for (int k = 0; k < 3; k++) {
            y[k] = pole[k] * y[k] + gain[k] * nz;
            s += y[k];
        }
        return s;
    }
};

// ---- meteor echoes
constexpr double kMeteorHz = 143.050e6;

// Echoes per hour at a local solar hour: about 20 in the evening, 80 before dawn.
inline double meteorRate(double wall, double lon) {
    const double h = std::fmod(wall / 3600 + lon / 15 + 48, 24);
    return 20 + 60 * (0.5 + 0.5 * std::cos(2 * M_PI * (h - 6) / 24));
}

inline uint32_t meteorHash(long long k) { return synth::hash((uint32_t)k, 0x6d657465); }

// Whether there is an echo in second slot k (cheap: checked for every slot).
inline bool meteorIn(long long k, double lon) {
    return (meteorHash(k) & 0xFFFFFF) / 16777216.0 < meteorRate((double)k, lon) / 3600;
}

// The echo of slot k.
inline synth::Burst meteor(long long k, double noiseAmp) {
    const uint32_t h2 = synth::hash(meteorHash(k), 0x726f6964), h3 = synth::hash(h2, 7);
    const double u = (h2 & 0xFFFF) / 65536.0, v = (h2 >> 16) / 65536.0, w = (h3 & 0xFFFF) / 65536.0;
    const bool over = u < 0.12;                             // overdense: a long, strong echo
    const double snr = over ? 28 + 12 * v : 12 + 20 * v * v;
    const double len = over ? 1.5 + 8 * w : 0.08 + 0.5 * w; // seconds
    synth::Burst b;
    b.start = (double)k + v;
    b.hz = kMeteorHz + (w - 0.5) * 120; // the trail's own Doppler, a few tens of Hz
    b.amp = noiseAmp * std::pow(10.0, snr / 20);
    b.rate = 1000;
    const int n = (int)((len + 1) * b.rate);
    b.env.resize(n);
    for (int i = 0; i < n; i++) {
        const double t = i / b.rate;
        double e = over ? (t < len ? 1 - 0.3 * t / len : std::exp(-(t - len) / 0.25)) : std::exp(-t / (len / 3));
        if (over) e *= 0.75 + 0.25 * std::sin(2 * M_PI * t * (0.7 + w)); // fading as the trail twists in the wind
        b.env[i] = (float)std::min(1.0, (t < 0.01 ? t / 0.01 : 1.0) * e);
    }
    if (over) { // a long trail drifts slowly in the wind
        std::vector<double> hz(n);
        for (int i = 0; i < n; i++) hz[i] = 3.0 * i / b.rate;
        synth::integrate(b, hz);
    }
    return b;
}

inline void renderMeteors(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                          double lon, synth::Cache &cache) {
    if (std::fabs(kMeteorHz - freq) > rate / 2 - 2e3) return;
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    for (long long k = (long long)std::floor(w0) - 12; k <= (long long)std::floor(w1); k++) {
        if (!meteorIn(k, lon)) continue;
        const synth::Burst &b = cache.get(k, [&] { return meteor(k, noiseAmp); });
        if (b.start > w1 || b.start + b.length() < w0) continue;
        synth::render(buf, t0, wall0, rate, freq, b, 2e3);
    }
}

// ---- a carrier over the ionosphere
constexpr double kDopplerHz = 10e6;

// Its Doppler shift in Hz at a wall-clock time, and the integral of it (cycles),
// so the phase stays continuous: a daily swing (the layer rising at dawn and
// falling at dusk), a 30-minute travelling disturbance, and a 7-minute ripple.
struct Wave { double amp, period, phase; };
const Wave kWaves[] = {{0.35, 86400, 0.8}, {0.12, 1800, 2.1}, {0.04, 420, 4.4}};

inline double dopplerCycles(double wall) {
    double c = 0;
    for (const auto &w : kWaves) {
        const double om = 2 * M_PI / w.period;
        c -= w.amp / om * std::cos(om * std::fmod(wall, w.period) + w.phase);
    }
    return c;
}

// Its level above the noise in dB: strong by day, weaker at night, with fading.
inline double dopplerLevel(double wall, double lon) {
    const double h = std::fmod(wall / 3600 + lon / 15 + 48, 24);
    return 24 + 8 * std::cos(2 * M_PI * (h - 13) / 24) + 4 * std::sin(2 * M_PI * wall / 97) + 2 * std::sin(2 * M_PI * wall / 23);
}

inline void renderCarrier(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                          double lon) {
    const double off = kDopplerHz - freq;
    if (std::fabs(off) > rate / 2 - 1e3) return;
    const double w0 = wall0 + t0;
    const double amp = noiseAmp * std::pow(10.0, dopplerLevel(w0, lon) / 20);
    // The Doppler phase moves slowly: worked out at the ends of the block, in between linearly.
    const double n = (double)buf.size();
    const double c0 = dopplerCycles(w0), c1 = dopplerCycles(w0 + n / rate);
    const double base = std::fmod(off * t0, 1.0);
    for (size_t i = 0; i < buf.size(); i++) {
        const double cyc = base + off * i / rate + c0 + (c1 - c0) * i / n;
        buf[i] += amp * synth::cis(cyc);
    }
}

} // namespace science
