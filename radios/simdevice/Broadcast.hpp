// SPDX-License-Identifier: AGPL-3.0-or-later
// Broadcast stations for the simulated radio, to listen to: FM stations in stereo
// with RDS (station name, radio text, programme type and clock time), as a real
// FM receiver and RDS decoder (redsea, in OpenWebRX+) expect them, and AM
// stations on medium wave. They play music made up as it goes (Synth.hpp), and a
// stereo test card. PI codes use country code 0, which no country has.
#pragma once
#include "Synth.hpp"
#include <climits>
#include <cmath>
#include <complex>
#include <cstdint>
#include <cstring>
#include <ctime>
#include <vector>

namespace broadcast {

enum Program { PopSong, CalmSong, TestCard, WaltzSong, AmPopSong };

struct FmStation {
    double hz;
    uint16_t pi;
    const char *ps; // 8 characters
    int pty;        // programme type (RDS, Europe): 10 pop music, 14 serious classical, 0 none
    const char *rt; // radio text, up to 64 characters
    Program program;
    double snrDb;
};

// In the 2.4 MHz around 98 MHz that the Receiver opens on.
const FmStation kFm[] = {
    {97.2e6, 0x0DF1, "SPECTRUM", 14, "Spectrum: calm music from the Diphy Labs simulator", CalmSong, 18},
    {98.0e6, 0x0DF2, "DIPHY FM", 10, "Diphy FM: simulated radio with RDS. Now playing: Waterfall", PopSong, 24},
    {98.9e6, 0x0DF3, "TESTCARD", 0, "Stereo test: 400 Hz left, 1 kHz right, then both. Time pips", TestCard, 18},
};

struct AmStation {
    double hz;
    Program program;
    double snrDb;
};

const AmStation kAm[] = {{648e3, WaltzSong, 20}, {1215e3, AmPopSong, 17}};

constexpr int kNumFm = sizeof(kFm) / sizeof(kFm[0]), kNumAm = sizeof(kAm) / sizeof(kAm[0]);

inline const synth::Song &song(Program p) {
    static const synth::Song kSongs[] = {
        {synth::Pop, 112, 57, {0, 4, 5, 3}, 11, -0.5f},   // A major: I V vi IV
        {synth::Calm, 70, 62, {0, 5, 3, 4}, 23, 0},       // D major: I vi IV V
        {synth::Pop, 0, 0, {0, 0, 0, 0}, 0, 0},           // (test card: not a song)
        {synth::Waltz, 108, 55, {0, 3, 4, 0}, 37, 0},     // G major: I IV V I
        {synth::Pop, 124, 60, {5, 3, 0, 4}, 41, 0.4f},    // C major: vi IV I V
    };
    return kSongs[p];
}

// One sample of a programme, left and right, at t seconds of the day (UTC).
inline void program(Program p, double t, float &l, float &r) {
    if (p != TestCard) {
        synth::play(song(p), t, l, r);
        l *= 1.5f, r *= 1.5f; // closer to the level of a real station
        return;
    }
    l = r = 0;
    const double s = std::fmod(t, 60);
    if (s >= 55) { // the time signal: five short pips before the minute, then a long one on it
        const double ps = s - std::floor(s);
        if (ps < 0.1) l = r = 0.5f * synth::sin1(1000 * t);
        return;
    }
    if (s < 0.5) {
        l = r = 0.5f * synth::sin1(1000 * t);
        return;
    }
    const double c = std::fmod(s, 18);
    const float ramp = (float)std::min(1.0, std::min(std::fmod(c, 6), 6 - std::fmod(c, 6)) / 0.01);
    if (c < 6) l = 0.5f * ramp * synth::sin1(400 * t);
    else if (c < 12) r = 0.5f * ramp * synth::sin1(1000 * t);
    else l = r = 0.4f * ramp * synth::sin1(1000 * t);
}

// ---- RDS (IEC 62106): groups of four 26-bit blocks, 1187.5 bit/s

constexpr double kRdsRate = 1187.5;
constexpr uint16_t kOffA = 0x0FC, kOffB = 0x198, kOffC = 0x168, kOffD = 0x1B4;

inline uint32_t block(uint16_t info, uint16_t offset) {
    uint32_t reg = (uint32_t)info << 10; // remainder of info·x^10 by x^10+x^8+x^7+x^5+x^4+x^3+1
    for (int i = 25; i >= 10; i--)
        if (reg & (1u << i)) reg ^= 0x5B9u << (i - 10);
    return ((uint32_t)info << 10) | ((reg & 0x3FF) ^ offset);
}

// The 104 bits (first sent first) of group number g, which starts at wall time wall.
inline void group(const FmStation &st, long long g, double wall, uint8_t bits[104]) {
    uint16_t b, c, d;
    const bool ct = (long long)std::floor(wall / 60) != (long long)std::floor((wall - 104 / kRdsRate) / 60); // the minute begins in this group
    const uint16_t tpPty = (uint16_t)(st.pty << 5);
    if (ct) { // 4A: clock time and date, the minute that has just begun
        std::tm utc{};
        const time_t m = (time_t)(std::floor(wall / 60) * 60);
        gmtime_r(&m, &utc);
        const long mjd = (long)(m / 86400) + 40587;
        b = (uint16_t)(4 << 12 | tpPty | ((mjd >> 15) & 3));
        c = (uint16_t)(((mjd & 0x7FFF) << 1) | ((utc.tm_hour >> 4) & 1));
        d = (uint16_t)(((utc.tm_hour & 0xF) << 12) | (utc.tm_min << 6)); // local offset 0: UTC
    } else if (g % 2 == 0) { // 0A: programme service name, two characters per group
        const int seg = (int)((g / 2) % 4);
        const int di = seg == 3 ? 1 : 0; // decoder information: stereo
        b = (uint16_t)(0 << 12 | tpPty | (1 << 3) | (di << 2) | seg); // TA 0, music
        c = (uint16_t)(224 << 8 | 205);                               // no alternative frequencies
        d = (uint16_t)((uint8_t)st.ps[2 * seg] << 8 | (uint8_t)st.ps[2 * seg + 1]);
    } else { // 2A: radio text, four characters per group
        const int seg = (int)((g / 2) % 16);
        char txt[65];
        std::memset(txt, ' ', 64);
        const size_t n = std::min<size_t>(64, std::strlen(st.rt));
        std::memcpy(txt, st.rt, n);
        if (n < 64) txt[n] = '\r'; // the end of a shorter text
        b = (uint16_t)(2 << 12 | tpPty | seg);
        c = (uint16_t)((uint8_t)txt[4 * seg] << 8 | (uint8_t)txt[4 * seg + 1]);
        d = (uint16_t)((uint8_t)txt[4 * seg + 2] << 8 | (uint8_t)txt[4 * seg + 3]);
    }
    const uint32_t blocks[4] = {block(st.pi, kOffA), block(b, kOffB), block(c, kOffC), block(d, kOffD)};
    for (int k = 0; k < 4; k++)
        for (int i = 0; i < 26; i++) bits[26 * k + i] = (blocks[k] >> (25 - i)) & 1;
}

// ---- the receiver: what the stations add to a stream, sample by sample.
// FM is rendered on a modulation grid of about 200 kHz (the multiplex reaches
// 60 kHz), whose integrated phase is interpolated to the stream's rate; audio is
// worked out on every other grid point and interpolated too.

class Receiver {
public:
    void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp) {
        const int k = std::max(1, (int)std::floor(rate / 200e3));
        const double gridRate = rate / k;
        const double day = std::floor(wall0 / 86400) * 86400; // programmes run on the time of day: exact in a double
        for (int i = 0; i < kNumFm; i++) {
            const double off = kFm[i].hz - freq;
            if (std::fabs(off) > rate / 2 - 100e3) {
                _fm[i].g = LLONG_MIN;
                continue;
            }
            renderFm(buf, t0, wall0, day, rate, gridRate, off, kFm[i], _fm[i], noiseAmp * std::pow(10.0, kFm[i].snrDb / 20));
        }
        for (int i = 0; i < kNumAm; i++) {
            const double off = kAm[i].hz - freq;
            if (std::fabs(off) > rate / 2 - 6e3) {
                _am[i].g = LLONG_MIN;
                continue;
            }
            renderAm(buf, t0, wall0, day, rate, gridRate, off, kAm[i], _am[i], noiseAmp * std::pow(10.0, kAm[i].snrDb / 20));
        }
    }

private:
    struct Grid {
        long long g = LLONG_MIN; // last grid point worked out
        double rate = 0;
        double v[2] = {0, 0};    // values at g-1 and g (FM: phase in cycles; AM: envelope)
        float al[2] = {0, 0}, ar[2] = {0, 0}; // audio at the last two even grid points
        float pl = 0, pr = 0;    // the audio point before them, unemphasised (pre-emphasis)
        long long bit = LLONG_MIN; // RDS: last bit worked out, its differential level, and the group in hand
        int level = 0;
        long long grp = LLONG_MIN;
        uint8_t bits[104];
    };

    // Values on the grid from g0 to g1 into _v, carrying on from the last ones when contiguous.
    template <class Next> void grid(Grid &s, long long g0, long long g1, double gridRate, Next next) {
        if (s.g == LLONG_MIN || s.rate != gridRate || g0 < s.g - 1 || g0 > s.g + 1) {
            s = Grid{};
            s.rate = gridRate;
            for (long long g = g0 - 8; g < g0; g++) { // prime the audio and the first values
                const double v = next(s, g);
                s.v[0] = s.v[1], s.v[1] = v, s.g = g;
            }
        }
        _v.resize((size_t)(g1 - g0 + 1));
        for (long long g = g0; g <= g1; g++) {
            if (g == s.g - 1) _v[g - g0] = s.v[0];
            else if (g == s.g) _v[g - g0] = s.v[1];
            else {
                const double v = next(s, g);
                s.v[0] = s.v[1], s.v[1] = v, s.g = g;
                _v[g - g0] = v;
            }
        }
    }

    // Audio for grid point g, two points late: worked out on the even points (the audio
    // rate is half the grid's) and interpolated on the odd ones. Pre-emphasised (50 µs) for FM.
    static void audio(Grid &s, long long g, double gridRate, double day, double wall0, Program p, bool fm, float &l, float &r) {
        if ((g & 1) == 0) {
            float x, y;
            program(p, wall0 - day + g / gridRate, x, y);
            if (fm) { // y = x + τ dx/dt
                const float k = (float)(50e-6 * gridRate / 2);
                const float ex = x + k * (x - s.pl), ey = y + k * (y - s.pr);
                s.pl = x, s.pr = y, x = ex, y = ey;
            }
            s.al[0] = s.al[1], s.ar[0] = s.ar[1];
            s.al[1] = std::max(-1.f, std::min(1.f, x)), s.ar[1] = std::max(-1.f, std::min(1.f, y));
            l = s.al[0], r = s.ar[0]; // point g - 2
        } else {
            l = 0.5f * (s.al[0] + s.al[1]), r = 0.5f * (s.ar[0] + s.ar[1]); // between g - 3 and g - 1
        }
    }

    void renderFm(std::vector<std::complex<double>> &buf, double t0, double wall0, double day, double rate, double gridRate,
                  double off, const FmStation &st, Grid &s, double amp) {
        const size_t n = buf.size();
        const long long g0 = (long long)std::floor(t0 * gridRate), g1 = (long long)std::floor((t0 + (n - 1) / rate) * gridRate) + 1;
        grid(s, g0, g1, gridRate, [&](Grid &s, long long g) {
            float l, r;
            audio(s, g, gridRate, day, wall0, st.program, true, l, r);
            const double t = wall0 - day + g / gridRate; // time of day: the pilot, stereo and RDS carriers lock to it
            // RDS: biphase symbols of the differentially coded bits on 57 kHz.
            const double bt = t * kRdsRate;
            const long long bit = (long long)std::floor(bt);
            while (s.bit < bit) {
                if (s.bit == LLONG_MIN) s.bit = bit - 1;
                const long long nb = s.bit + 1, grp = nb / 104;
                if (grp != s.grp) {
                    s.grp = grp;
                    group(st, grp, day + grp * 104 / kRdsRate, s.bits);
                }
                s.level ^= s.bits[nb % 104];
                s.bit = nb;
            }
            const double rds = (s.level ? 1 : -1) * synth::sin1(bt - bit);
            const double mpx = 0.45 * (l + r) + 0.45 * (l - r) * synth::sin1(38000 * t) + 0.09 * synth::sin1(19000 * t) +
                               0.045 * rds * synth::sin1(57000 * t);
            return s.v[1] + 75000 * mpx / gridRate; // phase in cycles: 75 kHz deviation at full scale
        });
        if (std::fabs(s.v[1]) > 1e6) { // keep the phase small (whole cycles change nothing)
            const double w = std::floor(s.v[1]);
            s.v[0] -= w, s.v[1] -= w;
        }
        for (size_t i = 0; i < n; i++) {
            const double t = t0 + i / rate, u = t * gridRate;
            const long long g = (long long)std::floor(u);
            const size_t j = (size_t)(g - g0);
            const double ph = _v[j] + (u - g) * (_v[j + 1] - _v[j]);
            buf[i] += amp * synth::cis(off * t + ph);
        }
    }

    void renderAm(std::vector<std::complex<double>> &buf, double t0, double wall0, double day, double rate, double gridRate,
                  double off, const AmStation &st, Grid &s, double amp) {
        const size_t n = buf.size();
        const long long g0 = (long long)std::floor(t0 * gridRate), g1 = (long long)std::floor((t0 + (n - 1) / rate) * gridRate) + 1;
        grid(s, g0, g1, gridRate, [&](Grid &s, long long g) {
            float l, r;
            audio(s, g, gridRate, day, wall0, st.program, false, l, r);
            return 1 + 0.8 * std::max(-1.f, std::min(1.f, 0.5f * (l + r) * 1.4f));
        });
        for (size_t i = 0; i < n; i++) {
            const double t = t0 + i / rate, u = t * gridRate;
            const long long g = (long long)std::floor(u);
            const size_t j = (size_t)(g - g0);
            buf[i] += amp * (_v[j] + (u - g) * (_v[j + 1] - _v[j])) * synth::cis(off * t);
        }
    }

    Grid _fm[kNumFm], _am[kNumAm];
    std::vector<double> _v;
};

} // namespace broadcast
