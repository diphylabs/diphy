// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: the Handbook's band pages. The bands themselves (name, range, service, typical
// mode) are the band plan the Observatory uses (internal/core/bandplan, served at /api/labs/bands);
// this file says what each one is for, what you will hear there, how to listen or decode it here,
// and which antenna and radio work best. Bands of one kind (shortwave broadcast, amateur, HF aero,
// HF maritime, mobile networks) share a template with their own details.
//   Handbook.doc(band) → { use, hear, listen, antenna, go: [[label, href], …] }
(function () {
  const listen = (mhz, mode, dec) => `/tools/receiver/?f=${mhz}&mode=${mode}${dec ? '&dec=' + dec : ''}`;
  const OBSERVATORY = ['See it in the Observatory', '/tools/observatory/'];
  const EXPOSURE = ['Estimate the field in Exposure', '/tools/exposure/'];

  // Radios and antennas, the same advice on many pages.
  const HF_RADIO = 'An RTL-SDR Blog V4 receives HF as it is. Older RTL-SDR dongles need direct sampling (<b>Driver settings</b> <code>direct_samp=2</code>) or an upconverter. A HackRF reaches HF but is deaf there and easily overloaded by strong stations, so a filter in front of it helps.';
  const HF_ANTENNA = 'A random wire of 10 to 20 m with a 9:1 unun, as high and as far from the house as you can, is a good start. Indoors, an active loop picks up much less of the noise from chargers and screens than a whip.';
  const VHF_RADIO = 'Any RTL-SDR or HackRF works well here.';
  const DISCONE = 'A discone on the roof covers this band and most of VHF and UHF at once, at the cost of some gain.';

  const BANDS = {
    'NDB beacons': {
      use: 'Non-directional beacons help aircraft find airfields. Each one sends a steady carrier with its two or three letter identifier in Morse, over and over.',
      hear: 'A carrier with a Morse identifier every few seconds, about 1 kHz wide. By day you hear the ones within a few hundred kilometres; at night many more come in from far away.',
      listen: 'Tune the Receiver in CW and look for steady lines in the waterfall. Many beacons key a 1020 Hz tone instead, which is easier to hear in USB or AM. Write down the identifier and look it up in an online NDB list.',
      antenna: `${HF_ANTENNA} ${HF_RADIO}`,
      go: [['Listen in CW', listen(0.515, 'cw')], OBSERVATORY],
    },
    'MW AM broadcast': {
      use: 'Medium wave AM radio: national and local broadcasters, sports and talk stations. In Europe the stations sit every 9 kHz, in the Americas every 10 kHz.',
      hear: 'Speech and music in AM, about 9 kHz wide. By day you hear the stations within about 100 km. After dark the sky wave brings in stations from across the continent, and they fade and mix on the same channel.',
      listen: 'Tune the Receiver to a station in AM. If two stations share a channel, narrowing the passband helps. Evenings and the hour before sunrise are the best time for distant stations.',
      antenna: `Medium wave reaches far with a long wire or a loop. A loop can be turned to null out a strong local station. ${HF_RADIO}`,
      go: [['Listen in AM', listen(1.008, 'am')], OBSERVATORY],
    },
    'Radio astronomy (H I line) · protected': {
      use: 'Kept free for radio astronomy. Clouds of hydrogen in our galaxy glow at 1420.406 MHz, and nobody may transmit here so that telescopes can see them.',
      hear: 'Nothing should be on the air. A small dish or horn pointed at the Milky Way shows a faint bump in the spectrum, shifted by the movement of the gas. Anything else you see here is interference.',
      listen: 'There is nothing to hear. Give a radio to <b>Science</b> and set it to the hydrogen line: it records the spectrum with frequency switching and works out where in the galaxy the antenna looks.',
      antenna: 'A horn or a dish of 1 m or more, a low noise amplifier with a filter for 1420 MHz right at the antenna, and an RTL-SDR or an Airspy. A HackRF is too noisy for this.',
      go: [['Measure it in Science', '/tools/science/'], OBSERVATORY],
    },
    'Standard frequency': { // both 5 and 10 MHz
      use: 'Time and frequency stations such as WWV and WWVH in the United States, BPM in China and RWM in Russia. They send seconds ticks and time code on a carrier that is exact to a fraction of a hertz.',
      hear: 'Clicks every second, tones, and spoken time announcements from WWV. The carrier moves by a few hertz as the ionosphere rises and falls, which is what HamSCI measures.',
      listen: 'Tune the Receiver in AM to hear the ticks. To check your radio, tune in USB 1 kHz below the carrier and compare the tone with 1000 Hz. <b>Science</b> follows the Doppler shift of these carriers over days and weeks.',
      antenna: `${HF_ANTENNA} ${HF_RADIO}`,
      go: [['Listen to 10 MHz in AM', listen(10.0, 'am')], ['Follow the Doppler in Science', '/tools/science/']],
    },
    '13.56 MHz ISM (RFID / NFC)': {
      use: 'Contactless cards, NFC phones, access badges and payment terminals use this band. Industrial heaters and medical devices may use it too.',
      hear: 'Readers send a carrier with short bursts of ASK data. They only reach a few centimetres, so you only see one when the antenna is right next to it.',
      listen: 'Not much to hear. The Observatory may show a reader that is very close. The band is a useful marker when you calibrate HF reception.',
      antenna: `${HF_RADIO}`,
      go: [OBSERVATORY],
    },
    'CB radio / 27 MHz ISM': {
      use: 'Citizens Band: 40 voice channels that anyone may use without a licence, starting at 26.965 MHz. Truckers and hobbyists still use it, and 27 MHz is also home to model remote controls and some alarms.',
      hear: 'AM and FM voice, some SSB on the upper channels. When sporadic E or a strong solar cycle opens the band, stations from far away come in by the hundred.',
      listen: 'Channel 19 (27.185 MHz) is the road channel in many countries, channel 9 the emergency channel. Most of Europe uses FM, the United States AM. SSB stations are around 27.385 MHz (channel 38) in LSB.',
      antenna: `A vertical of about 2.7 m (a quarter wave) or a CB whip. ${HF_RADIO}`,
      go: [['Listen to channel 19 in FM', listen(27.185, 'nfm')], ['Channel 19 in AM', listen(27.185, 'am')]],
    },
    'VHF low land mobile': {
      use: 'Private and public service radio between 68 and 74.8 MHz in Europe: utilities, railways, some military and older public safety networks.',
      hear: 'FM voice on 12.5 kHz channels, often short and mostly quiet. Some channels carry data bursts or digital voice.',
      listen: 'Use the Receiver in FM with the squelch set so it stays quiet between calls. Save the busy channels you find to the Logbook.',
      antenna: `A vertical of about 1 m, or a discone. ${VHF_RADIO}`,
      go: [['Listen in FM', listen(70.0, 'nfm')], OBSERVATORY],
    },
    'FM broadcast': {
      use: 'FM radio: national, regional and local stations every 100 kHz, most in stereo with RDS data that names the station and the song.',
      hear: 'Wide FM, about 200 kHz per station, with a 19 kHz stereo pilot and RDS at 57 kHz. Strong and always on.',
      listen: 'Tune the Receiver to a station in WFM. The RDS station name shows when the signal is good. In summer, sporadic E can bring stations 1000 to 2000 km away for a few minutes or hours.',
      antenna: `Almost any antenna works. A strong FM station nearby can overload a radio on other bands, so an FM band stop filter helps the rest of the bench. ${VHF_RADIO}`,
      go: [['Listen to FM radio', listen(100.0, 'wfm')], OBSERVATORY],
    },
    'VOR / ILS navaids': {
      use: 'Radio navigation for aircraft. VOR beacons tell a pilot their bearing from the beacon; ILS localisers line an aircraft up with the runway on the way down.',
      hear: 'A steady AM carrier with a 30 Hz navigation tone and a Morse identifier every few seconds. VORs are on 50 kHz channels from 108 to 117.95 MHz.',
      listen: 'Tune the Receiver in AM to a VOR near you and wait for the Morse identifier. VORs are useful to test a new antenna since they never stop.',
      antenna: `An airband antenna or a discone. ${VHF_RADIO}`,
      go: [['Listen in AM', listen(113.0, 'am')], OBSERVATORY],
    },
    'VHF airband (voice)': {
      use: 'Pilots and air traffic control talk here: towers, approach, area control and airline operations. Aircraft at altitude are heard 200 km away or more.',
      hear: 'Short AM voice calls on 8.33 kHz or 25 kHz channels, mostly pilots answering controllers. ACARS data bursts are around 131.5 MHz and VDL Mode 2 data around 136.9 MHz.',
      listen: 'Tune the Receiver in AM and set the squelch so you hear only the calls. 121.5 MHz is the emergency frequency. Find your local tower and approach frequencies in your country’s aeronautical publication or on an airport’s web page, then save them to the Logbook.',
      antenna: `A quarter wave ground plane of about 57 cm, or a discone. Aircraft are high up, so height matters less than for ground stations. ${VHF_RADIO}`,
      go: [['Listen to the emergency channel', listen(121.5, 'am')], ['See the aircraft in Aircraft', '/tools/aircraft/']],
    },
    'Weather satellites (APT)': {
      use: 'Polar orbiting weather satellites pass overhead a few times a day and send pictures of the clouds below them. The Meteor-M satellites send LRPT on 137.9 MHz; the old NOAA satellites sent APT here until 2025.',
      hear: 'A pass lasts 10 to 15 minutes. LRPT is a digital QPSK signal about 120 kHz wide that sounds like noise; APT had a tick tock sound.',
      listen: 'Let <b>Satellites</b> do it: give it a radio with the <code>weather</code> setting and your location, and it records every good pass and decodes the pictures.',
      antenna: `A V dipole of two 53 cm rods at 120 degrees, lying flat and pointing north and south, outdoors with a clear view of the sky. A QFH or turnstile is better. An FM band stop filter helps if FM stations are strong. ${VHF_RADIO}`,
      go: [['Get pictures in Satellites', '/tools/satellites/']],
    },
    'VHF land mobile / paging': {
      use: 'Business and private radio: taxis, security, building sites, utilities, railways. Pager networks for hospitals and fire brigades live here too.',
      hear: 'FM voice, DMR and dPMR digital voice (a rough buzz), and pager bursts in POCSAG or FLEX that sound like a fast warble.',
      listen: 'Use FM with the squelch for voice. For pagers, find a busy warbling channel and pick the pager decoder in the Receiver. Messages to emergency services can be personal: listen and decode, but keep what you read to yourself.',
      antenna: `A vertical of about 50 cm or a discone. ${VHF_RADIO}`,
      go: [['Listen in FM', listen(152.0, 'nfm')], OBSERVATORY],
    },
    'Marine VHF': {
      use: 'Ships talk to each other, to harbours and to the coast guard on 25 kHz channels. Channel 16 (156.8 MHz) is distress and calling, channel 70 carries digital selective calling, and AIS position reports are on 161.975 and 162.025 MHz.',
      hear: 'FM voice on the working channels, DSC data bursts on channel 70, and AIS bursts every few seconds from every ship in range.',
      listen: 'Listen to channel 16 in FM for calls and channel 12 or 14 for port operations. <b>Vessels</b> decodes AIS and puts the ships on a map.',
      antenna: `A quarter wave of about 46 cm, or a marine whip. Height matters most: ships are at sea level, so a roof antenna near the coast hears 30 to 60 km. ${VHF_RADIO}`,
      go: [['Listen to channel 16', listen(156.8, 'nfm')], ['See the ships in Vessels', '/tools/vessels/']],
    },
    'DAB+ Band III': {
      use: 'Digital radio. Each multiplex is a 1.5 MHz block that carries a dozen or more stations.',
      hear: 'Flat topped blocks of noise in the waterfall, always on. There is no audio to hear without a DAB decoder.',
      listen: 'The Receiver cannot play DAB yet; a dedicated DAB program such as welle.io can. The Observatory shows the multiplexes well, and they make a good test of a UHF antenna’s height.',
      antenna: `A vertical of about 40 cm or a discone. ${VHF_RADIO}`,
      go: [OBSERVATORY],
    },
    'Military aero UHF': {
      use: 'Military air traffic and other government services, including satellite communication channels around 240 to 270 MHz.',
      hear: 'AM voice like the civil airband, but much less of it. Military satellite channels carry narrow digital signals and sometimes pirate voice traffic.',
      listen: 'Tune the Receiver in AM and use the squelch. Activity depends a lot on where you live: near an air base it can be busy.',
      antenna: `A discone or a quarter wave of about 25 cm. ${VHF_RADIO}`,
      go: [['Listen in AM', listen(243.0, 'am')], OBSERVATORY],
    },
    'TETRA public safety': {
      use: 'Digital trunked radio for police, fire and ambulance services in most of Europe.',
      hear: 'Base stations send continuous 25 kHz carriers. The voice is encrypted in most countries.',
      listen: 'You can see the carriers and the control channels, but the calls are encrypted and stay private. The Observatory shows where the base stations are on the band.',
      antenna: `A discone or a quarter wave of about 19 cm. ${VHF_RADIO}`,
      go: [OBSERVATORY],
    },
    'Radiosondes / met aids': {
      use: 'Weather balloons. Weather services launch them twice a day, around 11:15 and 23:15 UTC, and each one sends its position, temperature, humidity and pressure for about two hours as it climbs to 30 km and bursts.',
      hear: 'A steady stream of GFSK data, about 10 kHz wide, mostly between 400 and 406 MHz. The Vaisala RS41 is the most common sonde in Europe.',
      listen: 'Watch the band in the Observatory around launch times. Decoding needs a radiosonde decoder such as radiosonde_auto_rx, which Diphy does not run yet. Sondes land somewhere near you, and people go and find them.',
      antenna: `A quarter wave of about 18 cm or a 70 cm collinear. ${VHF_RADIO}`,
      go: [OBSERVATORY],
    },
    'LPD433 ISM': {
      use: 'Licence free low power devices: weather stations, car keys, doorbells, tyre pressure sensors, alarm sensors and LPD walkie talkies.',
      hear: 'Short OOK and FSK bursts, a fraction of a second each. Weather stations send every 30 to 60 seconds, so the band looks like scattered dots in the waterfall.',
      listen: '<b>Sensors</b> decodes hundreds of these devices with rtl_433 and keeps their readings. LPD walkie talkies use FM on 25 kHz channels from 433.075 MHz.',
      antenna: `A quarter wave of 17 cm. ${VHF_RADIO}`,
      go: [['Decode in Sensors', '/tools/sensors/'], ['Listen to LPD channel 1', listen(433.075, 'nfm')]],
    },
    'PMR446': {
      use: 'Licence free walkie talkies anyone can buy: 16 FM channels, plus digital ones for dPMR446 and DMR446.',
      hear: 'FM voice, sometimes children, hunters, building sites and events. The range is a few kilometres at most.',
      listen: 'Channels are 12.5 kHz apart from 446.00625 MHz. Use the Receiver in FM with the squelch on, or watch the band in the waterfall for a while to find the busy channels.',
      antenna: `A quarter wave of about 16 cm, or a discone. ${VHF_RADIO}`,
      go: [['Listen to channel 1', listen(446.00625, 'nfm')]],
    },
    'DVB-T UHF TV': {
      use: 'Digital terrestrial television. Each 8 MHz channel carries a multiplex of several TV programmes.',
      hear: 'Wide flat blocks of noise, always on. There is no audio to hear in the Receiver.',
      listen: 'Watch the blocks in the Observatory. TV needs a DVB-T receiver, not an SDR. The empty channels between them are where wireless microphones and some radio astronomy live.',
      antenna: `A TV antenna or a discone. ${VHF_RADIO}`,
      go: [OBSERVATORY],
    },
    'SRD868 / LoRa': {
      use: 'Short range devices at 868 MHz: LoRaWAN sensors, Meshtastic, smart meters, alarms, and Sigfox. Devices may only send a small share of the time, so traffic is bursty.',
      hear: 'LoRa chirps 125 to 500 kHz wide that sweep across the channel, FSK bursts from alarms and meters, and very narrow Sigfox bursts.',
      listen: 'Watch the band in the Observatory. Some meters and alarms decode in <b>Sensors</b>. LoRaWAN payloads are encrypted.',
      antenna: `A quarter wave of 8.6 cm or a 868 MHz collinear. ${VHF_RADIO}`,
      go: [['Decode in Sensors', '/tools/sensors/'], OBSERVATORY],
    },
    'DME / SSR / ADS-B': {
      use: 'Aircraft navigation and surveillance: DME pulse pairs that measure the distance to a beacon, radar interrogations on 1030 MHz, and transponder replies and ADS-B on 1090 MHz.',
      hear: 'Short pulses, hundreds per second near busy airspace. ADS-B messages give each aircraft’s identity, position, altitude and speed.',
      listen: '<b>Aircraft</b> decodes 1090 MHz with dump1090 and maps every aircraft in range, often 200 to 300 km.',
      antenna: 'A quarter wave of 6.9 cm on a ground plane, or a 1090 MHz collinear, as high as possible. A 1090 MHz filter and LNA add a lot of range. An RTL-SDR works very well; a HackRF works too.',
      go: [['See the aircraft in Aircraft', '/tools/aircraft/']],
    },
    'GNSS': { // L1, L2 and L5
      use: 'Satellite navigation: GPS, Galileo, GLONASS and BeiDou. Every phone and car receives these signals to know where it is.',
      hear: 'Nothing. The signals arrive below the noise floor, and a GNSS receiver digs them out by knowing the code each satellite sends. A sweep shows an empty band.',
      listen: 'There is nothing to listen to. If the Observatory shows a strong signal here, it is interference, maybe a jammer in a passing car.',
      antenna: 'A GNSS patch antenna with an LNA, powered with the bias tee. An RTL-SDR works for experiments with GNSS software; Diphy does not decode it.',
      go: [OBSERVATORY],
    },
    'Inmarsat L-band downlink': {
      use: 'Inmarsat’s geostationary satellites. They carry maritime safety messages (Inmarsat-C, EGC weather and navigation warnings), aeronautical data and satellite phone calls.',
      hear: 'Narrow BPSK and QPSK carriers, weak and steady, from a satellite that stays in one place in the sky.',
      listen: 'Diphy does not decode Inmarsat yet. With a patch antenna pointed at the satellite and an LNA, the carriers show in the Observatory.',
      antenna: 'A patch or helix pointed at the satellite with a clear view, and an L-band LNA. An RTL-SDR works.',
      go: [OBSERVATORY],
    },
    'Iridium': {
      use: 'Iridium satellite phones, pagers and data, from 66 satellites in low orbit.',
      hear: 'Short TDMA bursts from satellites passing overhead. A simple antenna hears them because the satellites are low and move fast.',
      listen: 'Diphy does not decode Iridium yet; gr-iridium does. The bursts show in the Observatory as quick dots.',
      antenna: 'A small patch or a quarter wave of 4.6 cm with a view of the sky, and an L-band LNA. An RTL-SDR or HackRF works.',
      go: [OBSERVATORY],
    },
    'DECT cordless': {
      use: 'Cordless phones at home and in offices, and some baby monitors.',
      hear: 'Ten carriers 1.728 MHz apart. Base stations send all the time, handsets in short bursts during calls. The voice is digital and usually encrypted.',
      listen: 'There is nothing to listen to. The Observatory shows how busy the band is around you.',
      antenna: 'A short whip is enough. A HackRF or an RTL-SDR that reaches 1.9 GHz.',
      go: [OBSERVATORY],
    },
    'MSS uplink (S-band)': {
      use: 'Satellite terminals sending up to mobile satellite services.',
      hear: 'Rarely anything on the ground, unless a terminal is close by.',
      listen: 'There is nothing to listen to here.',
      antenna: 'A HackRF; most RTL-SDR dongles stop around 1.7 GHz.',
      go: [OBSERVATORY],
    },
  };
  for (const n of ['GNSS L5 / E5', 'GNSS L2 / E6', 'GNSS L1 / E1 / G1']) BANDS[n] = BANDS.GNSS;
  for (const n of ['Standard frequency 5 MHz', 'Standard frequency 10 MHz']) BANDS[n] = BANDS['Standard frequency'];

  // Amateur bands: what each one is like, and where its FT8 and voice are.
  const AMATEUR = {
    '160 m': ['A night band for CW and SSB, the hardest to work with a small antenna.', 1.84, 1.85],
    '80 m': ['Regional SSB nets in the evening, CW and data at the bottom of the band.', 3.573, 3.7],
    '40 m': ['Busy day and night: all of Europe by day, the whole world at night.', 7.074, 7.15],
    '30 m': ['CW and data only, no voice. WSPR beacons are on 10.1387 MHz.', 10.136, null],
    '20 m': ['The main band for long distance, open to much of the world by day.', 14.074, 14.2],
    '17 m': ['A daytime long distance band, quieter than 20 m.', 18.1, 18.13],
    '15 m': ['A daytime long distance band, best when the sun is active.', 21.074, 21.3],
    '12 m': ['A daytime long distance band, open mostly near solar maximum.', 24.915, 24.95],
    '10 m': ['A wide band with SSB, CW, FM repeaters around 29.6 MHz and FT8. Near solar maximum it opens to the whole world.', 28.074, 28.5],
    '6 m': ['The magic band: in summer, sporadic E brings stations 500 to 2000 km away, often without warning.', 50.313, 50.15],
    '2 m': ['The busiest VHF band: FM repeaters and simplex, SSB and CW from 144.0 to 144.4 MHz, and APRS on 144.800 MHz in Europe (144.390 MHz in the Americas).', null, 145.5],
    '70 cm': ['FM repeaters, DMR and other digital voice, and amateur satellites between 435 and 438 MHz. It shares 433 to 435 MHz with licence free devices.', null, 433.5],
    '23 cm': ['Amateur microwave: ATV, repeaters, satellites and moonbounce. Quiet unless someone nearby is active.', null, 1297.5],
  };
  function amateur(b) {
    const m = /^(\d+ c?m) amateur/.exec(b.name), a = AMATEUR[m?.[1]];
    if (!a) return null;
    const [note, ft8, voice] = a, hf = b.hi <= 30e6, sideband = b.lo < 10e6 ? 'lsb' : 'usb';
    const go = [];
    if (ft8) go.push(['Decode FT8', listen(ft8, 'usb', 'ft8')]);
    if (voice) go.push([hf || b.lo < 52e6 ? `Listen in ${sideband.toUpperCase()}` : 'Listen in FM', listen(voice, hf || b.lo < 52e6 ? sideband : 'nfm')]);
    if (m[1] === '2 m') go.unshift(['Decode APRS', listen(144.8, 'nfm', 'packet')]);
    if (m[1] === '70 cm') go.push(['Hear the satellites in Satellites', '/tools/satellites/']);
    if (m[1] === '30 m') go.push(['Decode WSPR', listen(10.1387, 'usb', 'wspr')]);
    return {
      use: `Amateur radio: licensed operators talk, send Morse and data, and run experiments. ${note}`,
      hear: hf
        ? 'SSB voice (LSB below 10 MHz, USB above), CW in the lowest part of the band, and digital modes such as FT8, which sounds like a row of quiet tones every 15 seconds.'
        : 'FM voice on repeaters and simplex channels, SSB and CW near the bottom of the band, digital voice (DMR, D-STAR, System Fusion) and packet data.',
      listen: hf
        ? 'For voice, tune slowly in SSB until the voices sound natural. For the most activity with the least effort, pick the FT8 decoder in the Receiver: within a minute you see which countries are coming in, which is a good way to tell when the band is open.'
        : 'Use the Receiver in FM with the squelch on, or SSB near the bottom of the band. Local repeaters are the easiest place to start; your national amateur society lists them.',
      antenna: hf ? `${HF_ANTENNA} A dipole cut for the band is better still. ${HF_RADIO}`
        : b.lo < 60e6 ? `A vertical or dipole cut for 6 m, about 2.8 m long. ${HF_RADIO}`
        : `A vertical cut for the band, or a dual band collinear for 2 m and 70 cm. ${b.lo > 1e9 ? 'Use short, good coax at 1.2 GHz, or an LNA at the antenna.' : VHF_RADIO}`,
      go,
    };
  }

  function shortwave(b) {
    const m = /^(\d+) m SW broadcast/.exec(b.name);
    if (!m) return null;
    const mid = Math.sqrt(b.lo * b.hi), when = mid < 8e6 ? 'best after dark' : mid < 14e6 ? 'good day and night' : 'mostly a daytime band';
    return {
      use: `International shortwave broadcasting in the ${m[1]} metre band. Stations reach across continents by bouncing off the ionosphere. ${+m[1] >= 60 ? 'This is one of the tropical bands, used mostly for regional broadcasting, and many of its stations have closed.' : ''}`,
      hear: `AM voice and music on a 5 kHz raster, some DRM digital broadcasts that sound like a hiss, and the occasional station speaking in a language you do not know. The band is ${when}.`,
      listen: 'Tune the Receiver in AM and sweep slowly. Schedules change twice a year, so a current list such as the EiBi schedule tells you who you are hearing. Signals fade in and out as the ionosphere moves.',
      antenna: `${HF_ANTENNA} ${HF_RADIO}`,
      go: [['Listen in AM', listen(+((b.lo + b.hi) / 2e6).toFixed(3), 'am')], OBSERVATORY],
    };
  }

  function hfService(b) {
    if (!/^HF (aero|maritime)/.test(b.name)) return null;
    const aero = b.svc === 'aero', mid = +((b.lo + b.hi) / 2e6).toFixed(3);
    return {
      use: aero
        ? 'Aircraft over the oceans and remote areas, beyond the reach of VHF, report their position and talk to control centres such as Shanwick and Gander on HF.'
        : 'Ships at sea talk to coast stations and to each other on HF, and coast stations send weather and navigation warnings.',
      hear: aero
        ? 'USB voice: position reports, SELCAL tones that call a single aircraft, and HFDL data bursts. Traffic follows the transatlantic tracks, westbound in the afternoon and eastbound at night.'
        : 'USB voice, DSC calls, weather fax and NAVTEX style data. Much of the traffic moved to satellites, so the band is quieter than it was.',
      listen: aero
        ? 'Tune the Receiver in USB to a frequency of your region’s network (NAT, EUR or AFI) and leave it on with the squelch: calls are short and come in bursts.'
        : 'Tune the Receiver in USB and scan slowly. Weather fax from coast stations is a good catch here.',
      antenna: `${HF_ANTENNA} ${HF_RADIO}`,
      go: [['Listen in USB', listen(mid, 'usb')], OBSERVATORY],
    };
  }

  function mobile(b) {
    if (b.svc !== 'mobile') return null;
    const up = /uplink/.test(b.name);
    return {
      use: up
        ? 'Phones sending to the mobile network. Each phone only sends while it is in use, and only as loud as it needs to.'
        : 'Mobile network base stations sending to phones: LTE and 5G carriers, and some GSM where it is still running.',
      hear: up
        ? 'Weak, short bursts, strongest when a phone is in use close to the antenna.'
        : 'Wide flat blocks of 5 to 20 MHz (LTE and 5G) that are always on, and narrow 200 kHz GSM carriers.',
      listen: up
        ? 'There is nothing to listen to; calls and data are digital and encrypted. The Observatory shows when phones nearby are busy.'
        : 'There is nothing to listen to. <b>Exposure</b> uses these carriers to estimate the field around the antenna and compares it with the public limits.',
      antenna: 'A wideband antenna or a discone. An RTL-SDR covers up to about 1.7 GHz; above that you need a HackRF.',
      go: up ? [OBSERVATORY] : [EXPOSURE, OBSERVATORY],
    };
  }

  // The page for a band of the band plan; a band nobody wrote about yet gets what the plan says.
  function doc(b) {
    return BANDS[b.name] || amateur(b) || shortwave(b) || hfService(b) || mobile(b) || {
      use: `Part of the band plan, used by the ${b.svc} service.`,
      hear: b.mod ? `Mostly ${b.mod}.` : '',
      listen: 'Look at it in the Observatory, and open the Receiver on anything that stands out.',
      antenna: '',
      go: [OBSERVATORY],
    };
  }

  window.Handbook = { doc };
})();
