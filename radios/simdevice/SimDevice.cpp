// SPDX-License-Identifier: AGPL-3.0-or-later
// diphysim: a simulated SoapySDR receiver for trying Diphy Labs without hardware.
//
// It streams noise plus a handful of fixed emitters at real-time pace, like a real
// radio tuned anywhere from 500 kHz to 2.5 GHz, ADS-B traffic on 1090 MHz from a few
// aircraft circling DIPHYSIM_LAT/DIPHYSIM_LON, and AIS on 161.975 / 162.025 MHz
// from a few ships sailing around the same point. For the Receiver, it also carries
// signals to listen to and decode: FM stations in stereo with RDS, AM stations,
// APRS, a pager, ISM sensors and a Morse beacon. For Science: the hydrogen line,
// meteor echoes on 143.050 MHz and a carrier on 10 MHz moved by the ionosphere.
// For Drones: three drones broadcasting Remote ID over Bluetooth LE on 2.4 GHz.
// For Satellites: three polar-orbiting satellites sending APT on 137 MHz as they pass.
// For Wildlife: Motus coded tags on 150.1 and 166.38 MHz (a bat at its roost, birds
// flying past) and two collar beacons near 150.1 MHz.
// Three devices are offered (sim-a, sim-b, sim-c) so radios can be switched
// between tools. Served over the network by SoapySDRServer like any other module.
#include <SoapySDR/Device.hpp>
#include <SoapySDR/Registry.hpp>
#include <SoapySDR/Formats.hpp>
#include <SoapySDR/Errors.hpp>
#include "Adsb.hpp"
#include "Ais.hpp"
#include "Aprs.hpp"
#include "Beacon.hpp"
#include "Broadcast.hpp"
#include "Drones.hpp"
#include "Ism.hpp"
#include "Pocsag.hpp"
#include "Satellites.hpp"
#include "Science.hpp"
#include "Wildlife.hpp"
#include <algorithm>
#include <chrono>
#include <cmath>
#include <complex>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <random>
#include <thread>

namespace {

struct Emitter {
    double hz;     // carrier
    double width;  // occupied bandwidth (Hz), 0 = pure carrier
    double db;     // level above the noise floor
    double duty;   // share of time on air (1 = continuous)
    double period; // on/off period in seconds (for duty < 1)
};

// A few signals across the range, so sweeps find something everywhere: carriers
// with a wobble, for the look of them. The ones to listen to and decode (broadcast,
// APRS, pager, sensors, beacon) are rendered for real, below.
const Emitter kEmitters[] = {
    {531e3, 9e3, 30, 1, 0},      {3615e3, 2.4e3, 22, 0.6, 4}, {7074e3, 3e3, 20, 0.8, 15},
    {9410e3, 10e3, 32, 1, 0},    {14074e3, 3e3, 18, 0.8, 15}, {27185e3, 8e3, 26, 0.4, 6},
    {156.8e6, 12e3, 28, 0.3, 8}, {446.05e6, 12e3, 30, 0.3, 7}, {868.3e6, 120e3, 30, 0.2, 4},
    {935.2e6, 200e3, 34, 1, 0},  {1575.42e6, 2e6, 12, 1, 0},  {1880e6, 1.5e6, 30, 1, 0},
};

class SimDevice : public SoapySDR::Device {
public:
    explicit SimDevice(const std::string &serial) : _serial(serial), _rng(std::hash<std::string>{}(serial)) {
        if (const char *v = std::getenv("DIPHYSIM_LAT")) _lat = std::atof(v);
        if (const char *v = std::getenv("DIPHYSIM_LON")) _lon = std::atof(v);
    }

    std::string getDriverKey() const override { return "diphysim"; }
    std::string getHardwareKey() const override { return "diphysim"; }
    SoapySDR::Kwargs getHardwareInfo() const override { return {{"serial", _serial}}; }

    size_t getNumChannels(const int dir) const override { return dir == SOAPY_SDR_RX ? 1 : 0; }

    std::vector<std::string> listAntennas(const int, const size_t) const override { return {"RX"}; }
    std::string getAntenna(const int, const size_t) const override { return "RX"; }
    void setAntenna(const int, const size_t, const std::string &) override {}

    std::vector<std::string> listGains(const int, const size_t) const override { return {"LNA"}; }
    void setGain(const int, const size_t, const double v) override { _gain = v; }
    double getGain(const int, const size_t) const override { return _gain; }
    SoapySDR::Range getGainRange(const int, const size_t) const override { return SoapySDR::Range(0, 40); }
    bool hasGainMode(const int, const size_t) const override { return true; }
    void setGainMode(const int, const size_t, const bool) override {}

    void setFrequency(const int, const size_t, const double f, const SoapySDR::Kwargs &) override {
        std::lock_guard<std::mutex> l(_mu);
        _freq = f;
    }
    double getFrequency(const int, const size_t) const override { return _freq; }
    SoapySDR::RangeList getFrequencyRange(const int, const size_t) const override { return {SoapySDR::Range(500e3, 2500e6)}; }

    void setSampleRate(const int, const size_t, const double r) override {
        std::lock_guard<std::mutex> l(_mu);
        _rate = r;
    }
    double getSampleRate(const int, const size_t) const override { return _rate; }
    std::vector<double> listSampleRates(const int, const size_t) const override { return {240e3, 1.024e6, 2.048e6, 2.4e6, 8e6, 10e6, 20e6}; }
    SoapySDR::RangeList getSampleRateRange(const int, const size_t) const override { return {SoapySDR::Range(225e3, 20e6)}; }

    std::vector<std::string> getStreamFormats(const int, const size_t) const override { return {SOAPY_SDR_CS8, SOAPY_SDR_CF32}; }
    std::string getNativeStreamFormat(const int, const size_t, double &fullScale) const override {
        fullScale = 127;
        return SOAPY_SDR_CS8;
    }

    SoapySDR::Stream *setupStream(const int dir, const std::string &format, const std::vector<size_t> &, const SoapySDR::Kwargs &) override {
        if (dir != SOAPY_SDR_RX) throw std::runtime_error("diphysim: receive only");
        if (format != SOAPY_SDR_CS8 && format != SOAPY_SDR_CF32) throw std::runtime_error("diphysim: format " + format);
        _cf32 = format == SOAPY_SDR_CF32;
        return reinterpret_cast<SoapySDR::Stream *>(this);
    }
    void closeStream(SoapySDR::Stream *) override {}
    size_t getStreamMTU(SoapySDR::Stream *) const override { return 16384; }

    int activateStream(SoapySDR::Stream *, const int, const long long, const size_t) override {
        _start = std::chrono::steady_clock::now();
        _wall0 = std::chrono::duration<double>(std::chrono::system_clock::now().time_since_epoch()).count();
        _sent = 0;
        return 0;
    }
    int deactivateStream(SoapySDR::Stream *, const int, const long long) override { return 0; }

    int readStream(SoapySDR::Stream *, void *const *buffs, const size_t numElems, int &flags, long long &timeNs, const long timeoutUs) override {
        double rate, freq;
        {
            std::lock_guard<std::mutex> l(_mu);
            rate = _rate;
            freq = _freq;
        }
        // Real-time pace: hand out only the samples "received" so far.
        const auto now = std::chrono::steady_clock::now();
        const double elapsed = std::chrono::duration<double>(now - _start).count();
        long long due = (long long)(elapsed * rate) - _sent;
        // Hand out at least ~2 ms (or what was asked for) at a time, as a real radio's
        // USB transfers do: tiny reads make every client spin.
        const long long chunk = std::min<long long>((long long)numElems, (long long)(rate * 0.002) + 1);
        if (due < chunk) {
            const double waitUs = std::min<double>(timeoutUs, 1e6 * (chunk - std::max(0LL, due)) / rate);
            std::this_thread::sleep_for(std::chrono::microseconds((long)waitUs));
            return SOAPY_SDR_TIMEOUT;
        }
        if (due <= 0) {
            const double waitUs = std::min<double>(timeoutUs, 1e6 * std::min<double>(numElems, 4096) / rate);
            std::this_thread::sleep_for(std::chrono::microseconds((long)waitUs));
            return SOAPY_SDR_TIMEOUT;
        }
        const size_t n = (size_t)std::min<long long>(due, (long long)numElems);
        synth(buffs[0], n, rate, freq);
        timeNs = (long long)(1e9 * _sent / rate);
        _sent += n;
        flags = SOAPY_SDR_HAS_TIME;
        return (int)n;
    }

private:
    void synth(void *out, size_t n, double rate, double freq) {
        std::normal_distribution<float> noise(0.f, 1.f);
        const double t0 = _sent / rate;
        const double tSec = _wall0 + t0; // stream time on the wall clock
        // Emitters inside the passband, with their offsets and per-call state.
        struct Live { double off, width, amp; };
        std::vector<Live> live;
        for (const auto &e : kEmitters) {
            const double off = e.hz - freq;
            // Only what fits in the passband: a real radio filters the rest out before
            // sampling, while here it would fold back in at the other edge (an image
            // rate away, which the sweep would see as a signal that is not there).
            if (std::abs(off) + e.width / 2 > rate / 2) continue;
            if (e.duty < 1 && std::fmod(tSec + e.hz * 1e-6, e.period) > e.duty * e.period) continue;
            live.push_back({off, e.width, std::pow(10.0, e.db / 20.0)});
        }
        const float noiseAmp = 0.02f; // keeps CS8 well clear of clipping
        const double tau = 2 * M_PI;
        _hydrogen.prepare(rate, freq, tSec);
        _buf.assign(n, {});
        for (size_t i = 0; i < n; i++) {
            const double t = t0 + i / rate;
            std::complex<double> s(noise(_rng) * noiseAmp, noise(_rng) * noiseAmp);
            if (_hydrogen.on) s += _hydrogen.add(s);
            for (const auto &l : live) {
                // A carrier plus a wobble across the occupied width (enough to look wide in a spectrum).
                const double dev = l.width > 0 ? 0.45 * l.width * std::sin(tau * 997.0 * t + l.off * 1e-3) : 0;
                const double ph = tau * (l.off * t) + (l.width > 0 ? dev / 997.0 : 0);
                s += std::polar(noiseAmp * l.amp / 4, ph);
            }
            _buf[i] = s;
        }
        adsb::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon);
        ais::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon);
        _broadcast.render(_buf, t0, _wall0, rate, freq, noiseAmp);
        aprs::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon, _aprs);
        pocsag::render(_buf, t0, _wall0, rate, freq, noiseAmp, _pocsag);
        ism::render(_buf, t0, _wall0, rate, freq, noiseAmp, _ism);
        beacon::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon, _beacon);
        science::renderMeteors(_buf, t0, _wall0, rate, freq, noiseAmp, _lon, _meteors);
        science::renderCarrier(_buf, t0, _wall0, rate, freq, noiseAmp, _lon);
        drones::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon, _drones);
        sats::render(_buf, t0, _wall0, rate, freq, noiseAmp, _lat, _lon, _sats);
        wildlife::render(_buf, t0, _wall0, rate, freq, noiseAmp, _wildlife);
        if (++_prune % 256 == 0)
            for (synth::Cache *c : {&_aprs, &_pocsag, &_ism, &_beacon, &_meteors, &_drones, &_wildlife}) c->prune(_wall0 + t0);
        for (size_t i = 0; i < n; i++) {
            const double re = std::max(-1.0, std::min(1.0, _buf[i].real())), im = std::max(-1.0, std::min(1.0, _buf[i].imag()));
            if (_cf32) {
                ((float *)out)[2 * i] = (float)re;
                ((float *)out)[2 * i + 1] = (float)im;
            } else {
                ((int8_t *)out)[2 * i] = (int8_t)std::lround(re * 127);
                ((int8_t *)out)[2 * i + 1] = (int8_t)std::lround(im * 127);
            }
        }
    }

    std::string _serial;
    std::mt19937 _rng;
    std::mutex _mu;
    double _freq = 100e6, _rate = 2.4e6, _gain = 20;
    bool _cf32 = false;
    std::chrono::steady_clock::time_point _start;
    long long _sent = 0;
    double _wall0 = 0;
    double _lat = 52.3105, _lon = 4.7683; // where the simulated aircraft fly and ships sail (DIPHYSIM_LAT / DIPHYSIM_LON)
    std::vector<std::complex<double>> _buf;
    broadcast::Receiver _broadcast;              // FM and AM stations (they keep state between reads)
    synth::Cache _aprs, _pocsag, _ism, _beacon, _meteors, _drones, _wildlife; // bursts already built
    science::Hydrogen _hydrogen;                          // the line's resonators (they keep state between reads)
    std::array<sats::State, 3> _sats;                     // the satellites' FM phase and picture lines
    unsigned _prune = 0;
};

SoapySDR::KwargsList findSim(const SoapySDR::Kwargs &args) {
    SoapySDR::KwargsList out;
    for (const char *serial : {"sim-a", "sim-b", "sim-c"}) {
        const auto it = args.find("serial");
        if (it != args.end() && it->second != serial) continue;
        out.push_back({{"driver", "diphysim"}, {"serial", serial}, {"label", serial}});
    }
    return out;
}

SoapySDR::Device *makeSim(const SoapySDR::Kwargs &args) {
    const auto it = args.find("serial");
    return new SimDevice(it != args.end() ? it->second : "sim-a");
}

SoapySDR::Registry registerSim("diphysim", &findSim, &makeSim, SOAPY_SDR_ABI_VERSION);

} // namespace
