// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: what to do with something heard (an entity of the Labs record).
// Heard.action(entity) gives the link that opens it: The Receiver tuned to it, as wide as logged, in
// the mode (and decoder) that fits, the Aircraft or Vessels map, a sensor's readings in Sensors, a satellite's passes in Satellites, or an animal tag's detections in Wildlife. Used by the home page and the Logbook.
(function () {
  const attrsOf = e => { try { return typeof e.attrs === 'string' ? JSON.parse(e.attrs || '{}') : e.attrs || {}; } catch { return {}; } };

  // Decoders the Receiver has for what its own decoders logged (attrs.mode).
  const DECODED = { APRS: 'nfm+packet', AIS: 'nfm+ais', POCSAG: 'nfm+page', FLEX: 'nfm+page', ISM: 'nfm+ism', WMBUS: 'nfm+wmbus',
    FT8: 'usb+ft8', FT4: 'usb+ft4', WSPR: 'usb+wspr', JT65: 'usb+jt65', JT9: 'usb+jt9', FST4: 'usb+fst4', Q65: 'usb+q65', JS8: 'usb+js8' };

  // The Receiver mode for a signal: "mode" or "mode+decoder", or null when there is
  // nothing to hear (pulses, data bursts). The Observatory only estimates modulation,
  // so the name (its band plan) and frequency decide first.
  function mode(name, attrs, f) {
    if (attrs.receiver_mode) return attrs.receiver_mode + (attrs.receiver_dec ? '+' + attrs.receiver_dec : ''); // a channel saved from the Receiver
    if (attrs.heard_by === 'receiver' && DECODED[String(attrs.mode || '').toUpperCase()]) return DECODED[String(attrs.mode).toUpperCase()];
    const m = String(attrs.modulation || '').toUpperCase(), n = String(name || '').toLowerCase();
    if (/broadcast/.test(n) && f > 87e6 && f < 108.5e6) return 'wfm';
    if (/airband|aero|aircraft/.test(n) && f > 108e6 && f < 137e6) return 'am';
    if (/aprs/.test(n)) return 'nfm+packet';
    if (/\bais\b/.test(n)) return 'nfm+ais';
    if (/pager|pocsag|flex/.test(n)) return 'nfm+page';
    if (/ism|sensor/.test(n) && !/lora/.test(n)) return 'nfm+ism';
    if (/tetra/.test(n)) return 'tetra';
    if (/marine|pmr|cb radio|land mobile|repeater|amateur|walkie/.test(n) && f > 26e6) return 'nfm';
    if (/amateur|ssb/.test(n) && f < 30e6) return f < 10e6 ? 'lsb' : 'usb';
    if (/PULSE|PPM|GFSK|TDMA|LORA|CSS|OFDM|MBIT|RADAR|DME|DECT|LTE|GSM/.test(m) || /lora|dect|dme|lte|gsm|radar|ads-b/.test(n)) return null;
    if (/WFM|WIDE ?FM/.test(m)) return 'wfm';
    if (/SSB|USB|LSB/.test(m)) return f < 10e6 ? 'lsb' : 'usb';
    if (/\bCW\b|MORSE/.test(m)) return 'cw';
    if (/\bAM\b/.test(m)) return 'am';
    if (/FM/.test(m)) return 'nfm';
    return f < 30e6 ? (f < 10e6 ? 'lsb' : 'usb') : 'nfm';
  }

  const WORD = { wfm: 'FM radio', nfm: 'FM', am: 'AM', usb: 'USB', lsb: 'LSB', cw: 'Morse', tetra: 'TETRA', packet: 'the APRS decoder',
    ais: 'the AIS decoder', page: 'the pager decoder', ism: 'the sensor decoder', wmbus: 'the meter decoder' };

  const fmtF = hz => hz >= 1e9 ? +(hz / 1e9).toFixed(4) + ' GHz' : hz >= 1e6 ? +(hz / 1e6).toFixed(3) + ' MHz' : hz >= 1e3 ? +(hz / 1e3).toFixed(1) + ' kHz' : Math.round(hz) + ' Hz';

  // { href, label, title, kind: 'receiver' | 'map' } or null. running(id) says whether a tool is up.
  function action(e, running) {
    const f = e.freq_hz, a = attrsOf(e), name = e.name || '';
    if ((e.kind === 'aircraft' || /ads-b|mode s/i.test(name)) && running('aircraft')) {
      return { kind: 'map', href: '/tools/aircraft/', label: 'Map', title: 'Aircraft on the map' };
    }
    if (e.kind === 'vessel' && running('vessels')) {
      return { kind: 'map', href: '/tools/vessels/', label: 'Map', title: 'Vessels on the map' };
    }
    if (e.kind === 'drone' && e.key && running('drones')) {
      return { kind: 'open', href: '/tools/drones/?key=' + encodeURIComponent(e.key), label: 'Map', title: 'The drone and its flights in Drones' };
    }
    if (e.kind === 'satellite' && e.key && running('satellites')) {
      return { kind: 'open', href: '/tools/satellites/?sat=' + encodeURIComponent(String(e.key).split('/').pop()), label: 'Passes', title: 'Its passes and pictures in Satellites' };
    }
    if (e.kind === 'wildlife' && e.key && running('wildlife')) {
      return { kind: 'open', href: '/tools/wildlife/?key=' + encodeURIComponent(String(e.key).replace(/^wildlife\//, '')), label: 'Detections', title: 'The tag and its detections in Wildlife' };
    }
    if (e.kind === 'sensor' && e.key && running('sensors')) {
      return { kind: 'open', href: '/tools/sensors/?key=' + encodeURIComponent(e.key), label: 'Readings', title: 'Its readings in Sensors' };
    }
    if (!f || !running('receiver')) return null;
    const how = mode(name, a, f);
    if (!how) return null;
    const [md, dec] = how.split('+');
    const bw = Math.round(a.bandwidth_hz > 0 ? a.bandwidth_hz : a.hi_hz > a.lo_hz ? a.hi_hz - a.lo_hz : 0); // as logged
    return { kind: 'receiver', href: `/tools/receiver/?f=${+(f / 1e6).toFixed(6)}&mode=${md}${dec ? '&dec=' + dec : ''}${bw ? '&bw=' + bw : ''}`, label: 'Receiver',
      title: `Open the Receiver on ${fmtF(f)}, ${WORD[dec] || (dec ? dec.toUpperCase() : WORD[md])}${bw ? ', ' + fmtF(bw) + ' wide' : ''}` };
  }

  // Where an IQ recording of the Observatory (its .sigmf address) is heard in a mode, or '' when it
  // cannot be: these are the modes the Observatory plays (tools/observatory/recordings). One of a
  // whole band (band-….sigmf) has no one signal to hear.
  const iqAudio = (url, how) => { const m = (how || '').split('+')[0]; return !/\/band-[^/]*$/.test(url) && ['wfm', 'nfm', 'am', 'usb', 'lsb'].includes(m) ? url.replace(/\.sigmf$/, '.wav') + '?mode=' + m : ''; };

  window.Heard = { attrsOf, mode, action, iqAudio, fmtF };
})();
