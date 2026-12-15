// SPDX-License-Identifier: AGPL-3.0-or-later
// Building blocks for the simulated radio's listenable signals: a fast sine
// table, the music the broadcast stations play (made up as it goes, from a
// chord progression, so it never repeats exactly and needs no audio files), and
// bursts: short transmissions (packet radio, pagers, sensors, Morse) rendered
// from a precomputed phase or envelope table.
#pragma once
#include <algorithm>
#include <cmath>
#include <complex>
#include <cstdint>
#include <map>
#include <string>
#include <vector>

namespace synth {

// ---- sine table: sin(2π·cycles), linearly interpolated (errors near -130 dB)

constexpr int kTab = 4096;

struct Table {
    float s[kTab + 1];
    Table() {
        for (int i = 0; i <= kTab; i++) s[i] = (float)std::sin(2 * M_PI * i / kTab);
    }
};

inline const Table &table() {
    static const Table t;
    return t;
}

inline float sin1(double cycles) {
    const double x = (cycles - std::floor(cycles)) * kTab;
    const int i = (int)x;
    const float f = (float)(x - i), *s = table().s;
    return s[i] + f * (s[i + 1] - s[i]);
}

inline float cos1(double cycles) { return sin1(cycles + 0.25); }

inline std::complex<double> cis(double cycles) { return {cos1(cycles), sin1(cycles)}; }

inline uint32_t hash(uint32_t a, uint32_t b = 0, uint32_t c = 0) {
    uint32_t h = a * 0x9E3779B1u ^ (b + 0x7F4A7C15u) * 0x85EBCA77u ^ (c + 0x165667B1u) * 0xC2B2AE3Du;
    h ^= h >> 15, h *= 0x2C1B3C6Du, h ^= h >> 12, h *= 0x297A2D39u, h ^= h >> 15;
    return h;
}

// ---- music

inline double midiHz(int n) {
    static const auto t = [] {
        std::vector<double> v(128);
        for (int i = 0; i < 128; i++) v[i] = 440 * std::pow(2.0, (i - 69) / 12.0);
        return v;
    }();
    return t[std::max(0, std::min(127, n))];
}

// A degree of the major scale (0 the tonic, 7 an octave up) in semitones.
inline int degree(int d) {
    static const int kMajor[7] = {0, 2, 4, 5, 7, 9, 11};
    const int o = (int)std::floor(d / 7.0);
    return 12 * o + kMajor[d - 7 * o];
}

// An envelope: attack, exponential decay, and a short release before the note ends
// (len seconds), so notes never click.
inline float env(double t, double len, double decay, double attack = 0.004, double release = 0.012) {
    if (t < 0 || t >= len) return 0;
    float e = (float)std::exp(-decay * t);
    if (t < attack) e *= (float)(t / attack);
    if (len - t < release) e *= (float)((len - t) / release);
    return e;
}

enum Style { Pop, Calm, Waltz };

struct Song {
    Style style;
    double bpm;
    int key;     // MIDI note of the tonic
    int prog[4]; // chord roots (scale degrees), one per bar (two bars each for Calm)
    uint32_t seed;
    float lead;  // pan of the lead voice, -1 left .. +1 right
};

// One sample of a song at t seconds (any running time), left and right, peaks near ±0.8.
inline void play(const Song &s, double t, float &l, float &r) {
    l = r = 0;
    const double spb = 60 / s.bpm; // seconds per beat
    const int perBar = s.style == Waltz ? 3 : 4;
    const double beat = t / spb;
    const long long bar = (long long)std::floor(beat / perBar);
    const double bb = beat - (double)bar * perBar; // beat within the bar
    const int chordBar = (int)((s.style == Calm ? bar / 2 : bar) & 3);
    const int root = s.prog[chordBar];
    const float gl = (float)std::sqrt((1 - s.lead) / 2), gr = (float)std::sqrt((1 + s.lead) / 2);
    auto add = [&](float v, float pan) { // pan -1 .. +1
        l += v * std::sqrt((1 - pan) / 2);
        r += v * std::sqrt((1 + pan) / 2);
    };

    if (s.style == Pop) {
        const int step = (int)(bb * 2); // eighth notes
        const double tn = (bb * 2 - step) * spb / 2, len8 = spb / 2;
        // Bass: the chord's root, an octave jump on the last eighth of each half bar.
        {
            const int n = s.key - 24 + degree(root) + (step % 4 == 3 ? 12 : 0);
            const double f = midiHz(n);
            const float e = env(tn, len8, 4);
            add(0.2f * e * (sin1(f * tn) + 0.35f * sin1(2 * f * tn)), 0);
        }
        // Pad: the chord, held through the bar, slightly detuned between the sides.
        {
            const double tb = bb * spb, lenBar = perBar * spb;
            const float e = env(tb, lenBar, 0.4, 0.25, 0.2) * 0.045f;
            for (int k = 0; k < 3; k++) {
                const double f = midiHz(s.key + degree(root + 2 * k));
                l += e * (sin1(f * tb) + 0.3f * sin1(2 * f * tb) + 0.12f * sin1(3 * f * tb));
                r += e * (sin1(1.003 * f * tb) + 0.3f * sin1(2.006 * f * tb) + 0.12f * sin1(3.009 * f * tb));
            }
        }
        // Lead: a pluck on most eighths, from the chord and the octave above.
        {
            const uint32_t h = hash(s.seed, (uint32_t)bar, (uint32_t)step);
            if (h % 10 >= 3) {
                static const int kPick[5] = {0, 2, 4, 7, 9};
                const int n = s.key + 12 + degree(root + kPick[(h >> 8) % 5]);
                const double f = midiHz(n);
                const float e = env(tn, len8, 7) * 0.11f;
                const float v = e * (sin1(f * tn) + 0.5f * (float)std::exp(-10 * tn) * sin1(2 * f * tn) +
                                     0.25f * (float)std::exp(-15 * tn) * sin1(3 * f * tn));
                l += v * gl, r += v * gr;
            }
        }
        // Drums: kick on 1 and 3, snare on 2 and 4, hi-hat on the off-beats.
        const int b = (int)bb;
        const double tk = (bb - b) * spb;
        if (b % 2 == 0) {
            const float e = env(tk, spb, 9, 0.002) * 0.34f;
            if (e > 1e-4f) add(e * sin1(45 * tk + 120.0 / 35 * (1 - std::exp(-35 * tk))), 0);
        } else {
            const float e = env(tk, spb, 18, 0.001);
            if (e > 1e-4f) {
                static const double kRattle[6] = {1130, 1710, 2290, 2940, 3610, 4470};
                float v = 0.07f * (sin1(185 * tk) + 0.6f * sin1(330 * tk));
                for (int k = 0; k < 6; k++) v += 0.018f * sin1(kRattle[k] * tk + 0.37 * k);
                add(e * v, 0.1f);
            }
        }
        if (step % 2 == 1) {
            const double th = tn;
            const float e = env(th, len8, 45, 0.001);
            if (e > 1e-4f) {
                static const double kMetal[5] = {6450, 7320, 8150, 9030, 10110};
                float v = 0;
                for (int k = 0; k < 5; k++) v += sin1(kMetal[k] * th + 0.21 * k);
                add(0.01f * e * v, 0.35f);
            }
        }
    } else if (s.style == Calm) {
        // Slow pads (two bars per chord) under bell-like notes that cross from side to side.
        const double tc = (std::fmod(bar, 2) * perBar + bb) * spb, lenC = 2 * perBar * spb;
        const float e = env(tc, lenC, 0.15, 0.8, 0.6) * 0.07f;
        for (int k = 0; k < 4; k++) {
            const double f = midiHz(s.key - 12 + degree(root + 2 * k));
            const double wob = 0.2 * sin1(0.11 * t + k * 0.3); // slow drift between the sides
            l += e * (sin1(f * tc + wob) + 0.2f * sin1(2 * f * tc));
            r += e * (sin1(1.002 * f * tc - wob) + 0.2f * sin1(2.004 * f * tc));
        }
        const int q = (int)bb;
        const double tq = (bb - q) * spb;
        const uint32_t h = hash(s.seed, (uint32_t)bar, (uint32_t)q);
        if (h % 4 != 0) {
            static const int kPick[4] = {0, 2, 4, 7};
            const double f = midiHz(s.key + 12 + degree(root + kPick[(h >> 4) % 4]));
            const float v = env(tq, spb, 2.2, 0.003, 0.03) * 0.16f * (sin1(f * tq) + 0.35f * sin1(2.76 * f * tq));
            add(v, (bar * perBar + q) % 2 ? 0.6f : -0.6f);
        }
    } else { // Waltz: oom-pah-pah and a melody, for the AM stations (mono)
        const int b = (int)bb;
        const double tb = (bb - b) * spb;
        if (b == 0) {
            const double f = midiHz(s.key - 24 + degree(root));
            const float e = env(tb, spb, 3) * 0.28f;
            add(e * (sin1(f * tb) + 0.5f * sin1(2 * f * tb) + 0.25f * sin1(3 * f * tb)), 0);
        } else {
            const float e = env(tb, spb, 6) * 0.07f;
            for (int k = 0; k < 3; k++) {
                const double f = midiHz(s.key + degree(root + 2 * k));
                add(e * (sin1(f * tb) + 0.4f * sin1(2 * f * tb)), 0);
            }
        }
        const uint32_t h = hash(s.seed, (uint32_t)bar, (uint32_t)b);
        static const int kPick[5] = {0, 2, 4, 5, 7};
        const double f = midiHz(s.key + 12 + degree(root + kPick[h % 5]));
        const float e = env(tb, spb, 1.5, 0.02, 0.04) * 0.18f;
        const float vib = 0.004f * sin1(5.5 * t);
        add(e * (sin1(f * tb * (1 + vib)) + 0.3f * sin1(2 * f * tb) + 0.15f * sin1(3 * f * tb)), 0);
    }
}

// ---- Morse code: the on/off timing of a text, in dot units

inline const char *morse(char c) {
    static const char *kLetters[26] = {".-", "-...", "-.-.", "-..", ".", "..-.", "--.", "....", "..", ".---", "-.-", ".-..", "--",
                                       "-.", "---", ".--.", "--.-", ".-.", "...", "-", "..-", "...-", ".--", "-..-", "-.--", "--.."};
    static const char *kDigits[10] = {"-----", ".----", "..---", "...--", "....-", ".....", "-....", "--...", "---..", "----."};
    if (c >= 'A' && c <= 'Z') return kLetters[c - 'A'];
    if (c >= 'a' && c <= 'z') return kLetters[c - 'a'];
    if (c >= '0' && c <= '9') return kDigits[c - '0'];
    switch (c) {
    case '/': return "-..-.";
    case '=': return "-...-";
    case '?': return "..--..";
    case '.': return ".-.-.-";
    case ',': return "--..--";
    }
    return "";
}

// Key-down intervals [on, off) in dot units for a text; total is set to its length.
inline std::vector<std::pair<int, int>> keying(const char *text, int &total) {
    std::vector<std::pair<int, int>> on;
    int t = 0;
    for (const char *p = text; *p; p++) {
        if (*p == ' ') {
            t += 4; // 7 between words: 3 already follow every letter
            continue;
        }
        for (const char *m = morse(*p); *m; m++) {
            const int len = *m == '-' ? 3 : 1;
            on.push_back({t, t + len});
            t += len + 1;
        }
        t += 2;
    }
    total = t;
    return on;
}

// ---- bursts: a transmission rendered from tables at a fixed rate

struct Burst {
    double start = 0;          // wall-clock time of its first sample (seconds since the epoch)
    double hz = 0;             // carrier
    double amp = 0;            // peak amplitude
    double rate = 48000;       // rate of the tables
    std::vector<double> phase; // FM: carrier phase in cycles (empty: none)
    std::vector<float> env;    // amplitude envelope (empty: constant)
    double length() const { return std::max(phase.size(), env.size()) / rate; }
};

// Adds a burst to the samples [t0, t0 + n/rate) of a stream that started at wall0,
// for a receiver tuned to freq, if it is in the passband.
inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, const Burst &b,
                   double margin) {
    const double off = b.hz - freq;
    if (std::fabs(off) > rate / 2 - margin) return;
    const double ts = b.start - wall0; // stream time of the start
    const size_t n = buf.size(), len = std::max(b.phase.size(), b.env.size());
    if (len < 2) return;
    const double t1 = t0 + n / rate, te = ts + (len - 1) / b.rate;
    if (ts >= t1 || te <= t0) return;
    const long long i0 = std::max(0LL, (long long)std::ceil((ts - t0) * rate));
    const long long i1 = std::min((long long)n, (long long)std::ceil((te - t0) * rate));
    const double ph0 = (hash((uint32_t)(long long)b.start, (uint32_t)b.hz) & 0xFFFF) / 65536.0; // a carrier phase per burst
    for (long long i = i0; i < i1; i++) {
        const double tb = t0 + i / rate - ts, u = tb * b.rate; // time into the burst, in table samples
        const size_t k = (size_t)u;
        if (k + 1 >= len) break;
        const double f = u - k;
        double cyc = off * tb + ph0;
        if (!b.phase.empty()) cyc += b.phase[k] + f * (b.phase[k + 1] - b.phase[k]);
        double a = b.amp;
        if (!b.env.empty()) a *= b.env[k] + f * (b.env[k + 1] - b.env[k]);
        if (a != 0) buf[i] += a * cis(cyc);
    }
}

// Bursts already built, by a key of the caller's choosing, until they are over.
struct Cache {
    std::map<long long, Burst> bursts;
    template <class Make> const Burst &get(long long key, Make make) {
        auto it = bursts.find(key);
        if (it == bursts.end()) it = bursts.emplace(key, make()).first;
        return it->second;
    }
    void prune(double wallNow) {
        for (auto it = bursts.begin(); it != bursts.end();)
            it = it->second.start + it->second.length() + 5 < wallNow ? bursts.erase(it) : std::next(it);
    }
};

// A frequency-modulated burst from a baseband signal (in Hz of deviation) sampled at rate.
inline void integrate(Burst &b, const std::vector<double> &hz) {
    b.phase.resize(hz.size());
    double acc = 0;
    for (size_t i = 0; i < hz.size(); i++) {
        b.phase[i] = acc;
        acc += hz[i] / b.rate;
    }
}

// The envelope of key-down intervals (seconds) with raised-cosine edges of width edge.
inline std::vector<float> keyed(const std::vector<std::pair<double, double>> &on, double length, double rate, double edge) {
    std::vector<float> e((size_t)std::ceil(length * rate) + 2, 0.f);
    for (const auto &iv : on) {
        const long long a = (long long)std::floor(iv.first * rate), z = (long long)std::ceil((iv.second + edge) * rate);
        for (long long i = std::max(0LL, a); i <= z && i < (long long)e.size(); i++) {
            const double t = i / rate;
            double v = 0;
            if (t >= iv.first && t < iv.first + edge) v = 0.5 - 0.5 * std::cos(M_PI * (t - iv.first) / edge);
            else if (t >= iv.first + edge && t < iv.second) v = 1;
            else if (t >= iv.second && t < iv.second + edge) v = 0.5 + 0.5 * std::cos(M_PI * (t - iv.second) / edge);
            e[i] = std::max(e[i], (float)v);
        }
    }
    return e;
}

// The Maidenhead locator (6 characters) of a position.
inline std::string locator(double lat, double lon) {
    double x = std::fmod(lon + 180, 360), y = std::fmod(lat + 90, 180);
    std::string s(6, 'A');
    s[0] = (char)('A' + (int)(x / 20)), s[1] = (char)('A' + (int)(y / 10));
    x = std::fmod(x, 20), y = std::fmod(y, 10);
    s[2] = (char)('0' + (int)(x / 2)), s[3] = (char)('0' + (int)y);
    x = std::fmod(x, 2), y = std::fmod(y, 1);
    s[4] = (char)('a' + (int)(x * 12)), s[5] = (char)('a' + (int)(y * 24));
    return s;
}

} // namespace synth
