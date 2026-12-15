// SPDX-License-Identifier: AGPL-3.0-or-later
// Pagers for the simulated radio: POCSAG at 1200 Bd on 439.9875 MHz (where the
// amateur paging network DAPNET sends in Europe), FSK at ±4.5 kHz, as a pager
// decoder such as multimon-ng (in OpenWebRX+) expects. A page goes out every 30
// seconds: text messages to a few addresses, and the time as a numeric page.
#pragma once
#include "Synth.hpp"
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <ctime>
#include <string>
#include <vector>

namespace pocsag {

constexpr double kFreq = 439.9875e6;
constexpr double kBaud = 1200, kDeviation = 4500;
constexpr double kEvery = 30, kAt = 9; // a page every 30 s, 9 s into each half minute
constexpr uint32_t kSync = 0x7CD215D8, kIdle = 0x7A89C197;
constexpr double kSnrDb = 24;

struct Page {
    uint32_t ric; // address (21 bits)
    bool numeric;
    const char *text; // %s: the time, HH:MM UTC
};

const Page kPages[] = {
    {1234567, false, "Diphy Labs: this is a simulated page, sent at %s UTC"},
    {1600020, false, "Bench check: radios-sim running, all simulated radios streaming"},
    {1234567, false, "Reminder: the simulator's signals are made up; real ones need an antenna"},
    {200100, true, "%s"},
};
constexpr int kNumPages = sizeof(kPages) / sizeof(kPages[0]);

// A codeword: 21 bits (flag and payload) with BCH(31,21) check bits and even parity.
inline uint32_t codeword(uint32_t top21) {
    uint32_t reg = top21 << 10;
    for (int i = 30; i >= 10; i--)
        if (reg & (1u << i)) reg ^= 0x769u << (i - 10);
    uint32_t cw = (top21 << 11) | ((reg & 0x3FF) << 1);
    uint32_t p = cw;
    p ^= p >> 16, p ^= p >> 8, p ^= p >> 4, p ^= p >> 2, p ^= p >> 1;
    return cw | (p & 1);
}

// The message's payload bits, first sent first: 7-bit characters least significant
// bit first, or 4-bit BCD digits likewise.
inline std::vector<uint8_t> payload(const Page &pg, const std::string &text) {
    std::vector<uint8_t> v;
    if (pg.numeric) {
        for (char c : text) {
            int d = c >= '0' && c <= '9' ? c - '0' : c == ' ' ? 0xC : c == '-' ? 0xD : c == ':' ? 0xA : 0xC;
            for (int b = 0; b < 4; b++) v.push_back((d >> b) & 1);
        }
        while (v.size() % 20) { // pad with spaces
            for (int b = 0; b < 4; b++) v.push_back((0xC >> b) & 1);
        }
    } else {
        for (char c : text)
            for (int b = 0; b < 7; b++) v.push_back(((uint8_t)c >> b) & 1);
        for (int b = 0; b < 7 && v.size() % 20; b++) v.push_back((0x04 >> b) & 1); // end of text, if there is room
        while (v.size() % 20) v.push_back(0);
    }
    return v;
}

// The transmission's bits: preamble, then batches of a sync word and 16 codewords.
inline std::vector<uint8_t> bits(const Page &pg, const std::string &text) {
    std::vector<uint32_t> cws; // codewords after the sync words, 16 per batch
    const int frame = (int)(pg.ric & 7);
    for (int i = 0; i < 2 * frame; i++) cws.push_back(kIdle);
    cws.push_back(codeword((pg.ric >> 3) << 2 | (pg.numeric ? 0 : 3))); // function 0: numeric, 3: text
    const std::vector<uint8_t> p = payload(pg, text);
    for (size_t i = 0; i < p.size(); i += 20) {
        uint32_t d = 1; // message flag
        for (int b = 0; b < 20; b++) d = d << 1 | p[i + b];
        cws.push_back(codeword(d));
    }
    cws.push_back(kIdle);
    while (cws.size() % 16) cws.push_back(kIdle);

    std::vector<uint8_t> out;
    for (int i = 0; i < 576; i++) out.push_back(i % 2 == 0); // preamble: 1010…
    for (size_t i = 0; i < cws.size(); i++) {
        if (i % 16 == 0)
            for (int b = 31; b >= 0; b--) out.push_back((kSync >> b) & 1);
        for (int b = 31; b >= 0; b--) out.push_back((cws[i] >> b) & 1);
    }
    return out;
}

// The burst: NRZ FSK, a 1 sent below the carrier and a 0 above it, as pagers expect.
inline synth::Burst burst(long long n, double start, double amp) {
    const Page &pg = kPages[(size_t)(n % kNumPages)];
    const time_t secs = (time_t)start;
    std::tm utc{};
    gmtime_r(&secs, &utc);
    char hhmm[8], text[160];
    std::snprintf(hhmm, sizeof hhmm, pg.numeric ? "%02d%02d" : "%02d:%02d", utc.tm_hour, utc.tm_min);
    std::snprintf(text, sizeof text, pg.text, hhmm);
    const std::vector<uint8_t> raw = bits(pg, text);
    synth::Burst b;
    b.start = start, b.hz = kFreq, b.amp = amp, b.rate = 48000;
    const double spb = b.rate / kBaud;
    const size_t len = (size_t)std::ceil(raw.size() * spb) + 1;
    std::vector<double> dev(len);
    for (size_t i = 0; i < len; i++) {
        // Smooth each change of level over an eighth of a bit.
        const double u = i / spb;
        const size_t k = std::min(raw.size() - 1, (size_t)u);
        const double lv = raw[k] ? -1 : 1, prev = k > 0 ? (raw[k - 1] ? -1 : 1) : lv, x = (u - k) * 8;
        dev[i] = kDeviation * (x < 1 ? prev + (lv - prev) * (0.5 - 0.5 * std::cos(M_PI * x)) : lv);
    }
    synth::integrate(b, dev);
    b.env.assign(len, 1.f);
    for (size_t i = 0; i < std::min<size_t>(len, 240); i++) b.env[i] = b.env[len - 1 - i] = (float)i / 240;
    return b;
}

inline void render(std::vector<std::complex<double>> &buf, double t0, double wall0, double rate, double freq, double noiseAmp,
                   synth::Cache &cache) {
    if (std::fabs(kFreq - freq) > rate / 2 - 10e3) return;
    const double w0 = wall0 + t0, w1 = w0 + buf.size() / rate;
    for (long long c = (long long)std::floor(w0 / kEvery) - 1; c <= (long long)std::floor(w1 / kEvery); c++) {
        const double start = c * kEvery + kAt;
        if (start > w1 || start + 3 < w0) continue;
        const double amp = noiseAmp * std::pow(10.0, kSnrDb / 20);
        synth::render(buf, t0, wall0, rate, freq, cache.get(c * 16 + 15, [&] { return burst(c, start, amp); }), 10e3);
    }
}

} // namespace pocsag
