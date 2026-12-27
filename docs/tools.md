# Tools

The **Observatory** sweeps the spectrum with **RTL-SDR** and **HackRF** receivers, as far as each one reaches: about 500 kHz–1.7 GHz on an RTL-SDR (below 24 MHz with a V4 or direct sampling), 1 MHz–6 GHz on a HackRF. Its default ranges are 500 kHz–24 MHz on an RTL-SDR and 24–2000 MHz on a HackRF; set any others under **Settings for Observatory**. It is a spectrum analyser that shows how the whole spectrum looks and how busy each part is, over time. Its UI is the Fibonacci-spiral spectrum explorer (`tools/observatory/web/index.html`), fed with live data. Inside the bands someone locked (shared by everyone, kept by the Observatory) it also tracks the signals that rise above the noise floor, works out what each one probably is and stores them in **PostgreSQL** (the detection notes below are about that); outside them it only shows the spectrum. **Latest signals** lists the signals of every locked band. None of them goes to the Logbook by itself: the book on a signal's row puts that one in the Logbook, identified or not (until it is identified, its entry is named after its allocation; a green seal marks the identified ones: by their spectrum, an IQ capture or a name someone gave them), and keeps it up to date (when it comes on the air, goes quiet or is identified again) until it is clicked again; what was logged stays. Beside it, the padlock locks exactly that emitter and the fingerprint identifies it from an IQ capture. A locked band's panel lists its signals with the same rows; a green seal marks the identified ones. The book icon beside a locked band's play button saves the band itself as a Logbook entry (kind `band`). The Observatory then reports on that entry every signal that comes on the air in the band, new or back after going quiet, identified or not (`band.signal`), and hears it once a minute while one stays on (`band.active`), without logging the signals. A task on it (the calendar on its row) alerts on each signal that comes on the air there, even while the band is busy, and when the whole band goes quiet. Channels are also logged from the **Receiver**, where someone has tuned to them and listened. `OBSERVATORY_SIGNALS=off` makes it a spectrum analyser only.

**Aircraft** decodes ADS-B and Mode S on 1090 MHz with [dump1090-fa](https://github.com/flightaware/dump1090) on any radio assigned to it. It shows the aircraft on a live map with trails and altitude colours, points out what passes overhead and what is worth a look, keeps every flight, type and operator heard as a collection, and plays past days back. Registration and type come from the aircraft database that ships with dump1090-fa. The full type name comes from ICAO's aircraft type designators (Doc 8643), which Aircraft downloads from ICAO itself when the station has internet, and again each month. Without them it shows type codes (A320, not Airbus A-320). The country comes from the block of ICAO addresses it was registered in, and the airline from the callsign, using Virtual Radar Server's airline list. Usual routes and military address blocks come from the same source and are built into the image, so they work offline. None of these need an account or key.

**Vessels** decodes AIS on 161.975 and 162.025 MHz with [AIS-catcher](https://github.com/jvde-github/AIS-catcher) on any radio assigned to it. It shows ships, buoys and base stations on the same map as Aircraft, coloured by ship type, points out what passes by and what is worth a look, keeps every passage, ship and flag heard as a collection, and plays past days back. Name, call sign, type, size, destination and ETA come from the ships' own static reports, and the flag from the MMSI.

**Sensors** decodes the small ISM devices around the antenna with [rtl_433](https://github.com/merbanan/rtl_433): weather stations, tyre pressure sensors, energy and utility meters, doorbells, remotes and alarm sensors on 433, 868 and 915 MHz. rtl_433 reaches the radio through SoapySDR, so any radio with a SoapySDR module works (RTL-SDR, HackRF, Airspy, SDRplay …), not only RTL-SDRs. Each device shows its current values, and its readings are kept to chart over hours and weeks.

**Exposure** estimates the field from mobile networks around the antenna (700–2000 MHz) from the Observatory's sweeps, and compares it with the exposure limits for the public in Europe, the United States and China. It is an estimate, not a compliance measurement.

**Drones** shows the drones nearby and their pilots on a live map, from the **Remote ID** they broadcast (ASTM F3411, required in the United States and the EU). A HackRF listens to Bluetooth LE advertising on 2.4 GHz; `diphy-soapy ble` demodulates it and checks each packet's CRC, and the tool decodes the Remote ID messages (their layouts and scalings as in [opendroneid-core-c](https://github.com/opendroneid/opendroneid-core-c)): the drone's ID, type and class, its position, height and speed, the pilot's position, the operator's registration and the flight's description. Every flight is kept with its track. Drones sits under Aircraft: it has no card of its own on the home page, and its drones and pilots show on the Aircraft map. Clicking one opens it in the Drones page, which keeps the flights.

**Satellites** records the satellites that pass over the antenna. It predicts every pass from the satellites' orbital elements (SGP4, checked against the reference implementation's own test run), plans which radio records which pass, records each one from rise to set with the Doppler shift taken out, and decodes it afterwards: weather pictures from the Meteor-M satellites (LRPT on 137.9 MHz with any radio, HRPT and MetOp's AHRPT on 1.7 GHz with a dish) with [SatDump](https://www.satdump.org), and recordings from the ISS and FM amateur satellites. Every pass is kept with its pictures, its signal and its track across the sky.

**Science** measures nature by radio and keeps the measurements for years. It counts **meteor echoes**: a transmitter beyond the horizon (the GRAVES radar on 143.050 MHz in Europe) is heard for a moment when a meteor trail reflects it. It records the **hydrogen line**, the 1420 MHz glow of the Milky Way's hydrogen, with frequency switching, and with [astropy](https://www.astropy.org) works out where in the Galaxy the antenna looks and the velocities against the local standard of rest. And it follows the **Doppler shift of time-signal carriers** (WWV, CHU, BPM …) heard over the ionosphere, as HamSCI's Grape receivers do. Each radio given to Science does one of the three, through `diphy-soapy` over SoapySDR.

**Wildlife** hears the radio tags on animals that pass the antenna or live near it. Birds, bats and insects of the [Motus](https://motus.org) network carry coded tags (Lotek NanoTags) on 150.1 MHz in Europe and Africa, 166.38 MHz in the Americas and 151.5 MHz in Australia. Each sends a burst of four 2.5 ms pulses every few seconds; the gaps between the pulses and the time between bursts say which tag it is. Tracking collars send one longer pulse at a steady rate on their own frequency, and many send faster when the animal has not moved for hours. `diphy-soapy pulses` finds every pulse as [SensorGnome](https://sensorgnome.org) does, and the tool works out which tag it came from with the tolerances of Motus's tag finder. Tags come from a registry (a Motus tag list imports as CSV) or are learned from their own bursts. Every detection is kept with the signal of each burst.

The **Receiver** is a web receiver with decoders. [OpenWebRX+](https://github.com/luarvique/openwebrx) does the receiving, demodulating and decoding, behind a page in the Labs design. It covers FM, AM, SSB, CW and more, digital voice where available, and decoders such as FT8/WSPR, APRS, pagers, ISM sensors (rtl_433), NAVTEX, RTTY and ADS-B. OpenWebRX+'s own interface is not used.

## Aircraft (ADS-B)

1. In Labs, press **R** and set **Used by → Aircraft** on a radio with a 1090 MHz antenna.
2. Under **Settings for Aircraft**, enter the antenna location (`52.31,4.77`). It is used for ranges, range rings and faster positions; `RECEIVER_LAT`/`RECEIVER_LON` set a default for every radio.
3. Gain: `max` (default), `auto` (AGC; not on a HackRF), a value in dB, or per stage for a HackRF (`LNA=40,VGA=30,AMP=0`, the default). On an RTL-SDR, **Adaptive gain** (on by default) lets dump1090 back the gain off when nearby aircraft overload the radio.
4. **Driver settings** pass key=value pairs to the SoapySDR driver, e.g. `biastee=true` to power an LNA from an RTL-SDR Blog dongle.

The page shows the aircraft heard in the last minute, with trails for the last 10 minutes, in three views:

- **Sky** is the live map. Its panel shows the next aircraft to pass near the antenna and where to look, then what is worth a look: emergencies, military aircraft, aircraft circling, types heard on five flights or fewer (once the station is a month old) and types heard for the first time (from its second week). Private aircraft are only pointed out in an emergency. Click an aircraft for its card: its usual route, altitude profile, sightings by month, earlier flights and technical details. **Tell me when it's back** opens a Planner task on it.
- **Collection** lists the types heard, by family and with gaps for common ones not heard yet, the operators, and every aircraft. The search takes a registration, address, flight, type or operator.
- **Replay** plays a day back on the map, with its moments (an emergency, the rarest type, the farthest, the busiest hour) and all its flights. It needs the stored positions, kept for `POSITIONS_RETENTION_DAYS`; older days list their flights only.

The route is where a callsign usually flies, not a flight plan. It is left out when the aircraft is clearly not on it. The radios popover shows how far the station has heard aircraft in each direction.

A flight ends after 10 minutes of silence. Restarting or updating the tool resumes the open flights instead of splitting them. Events go to the Labs timeline: `aircraft.seen`, `aircraft.emergency` (emergency status or squawk 7500/7600/7700) and `aircraft.gone`.

On a real radio, dump1090 also sends its messages in the Beast format on a port of its own inside the container, and Aircraft streams them at `GET /api/beast` for the Aircraft trackers connector. A simulated radio has no such stream: its aircraft are made up and never leave the station.

## Vessels (AIS)

1. In Labs, press **R** and set **Used by → Vessels** on a radio with an antenna for 162 MHz (a quarter-wave vertical is about 46 cm). One radio hears both AIS channels.
2. Under **Settings for Vessels**, enter the antenna location (`52.46,4.58`). It is used for ranges and range rings; `RECEIVER_LAT`/`RECEIVER_LON` set a default for every radio.
3. Gain: `auto` (default, AGC), a value in dB, or per stage for a HackRF (`LNA=32,VGA=40,AMP=0`, the default). **Sample rate** defaults to 1.536 MS/s on an RTL-SDR and 6.144 MS/s on a HackRF. **Frequency correction** (ppm) helps an RTL-SDR without a TCXO; AIS-catcher measures the error and shows it per message.
4. **Driver settings** pass key=value pairs to the SoapySDR driver, e.g. `biastee=true`.

The page shows the stations heard in the last 15 minutes (moored ships report every 3 minutes), with trails for the last 30 minutes, in three views:

- **Water** is the live map. Its panel shows the next ship to pass near the antenna as it looks on the horizon, then what is worth a look: distress beacons, ships aground or not under command, the biggest ship yet, big ships with a pilot boat alongside, military ships, cruise ships, tall ships, ships in tow, rare types and first visits of ships over 100 m. Click a ship for its card: destination, size beside things you know, draught and how it changed since the last visit, visits by month, earlier passages and technical details. **Tell me when it's back** opens a Planner task on it.
- **Collection** lists the types heard, with gaps for those not heard yet, the flags, and every ship. **Longest** draws them to scale. The search takes a name, MMSI, IMO number, call sign or destination.
- **Replay** plays a day back on the map, with its moments (the biggest, the fastest, the farthest, the busiest hour) and all its ships. It needs the stored positions, kept for `POSITIONS_RETENTION_DAYS`; older days list their ships only.

The destination is what the crew entered. A port's name is added when they entered its code (NLRTM is Rotterdam). AIS gives a ship's type but not its looks, so the drawings show a usual ship of that type. The radios popover shows how far the station has heard ships in each direction.

A passage ends after an hour of silence, and restarting the tool resumes the open ones. Events go to the Labs timeline: `vessel.seen`, `vessel.distress` (an AIS-SART, man overboard device or EPIRB) and `vessel.gone`. Ships are Logbook entries keyed by MMSI, the same as the ships the Receiver decodes, so both tools add to one entry.

## Sensors (rtl_433)

1. In Labs, press **R** and set **Used by → Sensors** on a radio with an antenna for the band (a quarter-wave vertical is about 17 cm at 433 MHz, 8.6 cm at 868 MHz). Any radio works: rtl_433 opens it through SoapySDR, like the other tools.
2. Under **Settings for Sensors**, **Frequencies** is where to listen: `433.92M` (the default; most of the world), `868.3M` (many European devices), `315M`, `345M` or `915M` (the Americas). Several (`433.92M,868.3M`) take turns, each for the **Hop interval** (600 s by default), so each is heard only part of the time.
3. **Sample rate**: `250k` by default on an RTL-SDR (rtl_433's own default), `1024k` for 868 and 915 MHz devices, `2M` on a HackRF (its lowest rate). Gain: `auto` (default), a value in dB, or per stage for a HackRF (`LNA=32,VGA=20,AMP=0`, the default). **Frequency correction** (ppm) and **Driver settings** (`biastee=true`) as for the other tools.

The page shows the devices heard in the last 30 minutes as cards, grouped by kind (weather, tyres, meters, remotes and alarms, other), each with its main value, the others, when it was last heard, how often it sends and its signal. A device repeats each message a few times in one burst: that counts as one transmission. A device is kept once heard twice, so a single stray decode is not; View → **Heard once** shows those too. Click a card for every value it reports, a chart of each measured value over 6 h to 30 days, and the changes of states such as buttons and doors. **Known** lists every device kept. Readings are stored at most once a minute per device, or whenever a state changes (`sensor_readings`, 90 days by default). Events go to the Labs timeline: `sensor.seen`, `sensor.reading` (at most every 15 minutes per device), `sensor.battery` (battery low) and `sensor.gone` (silent for 2 hours). Devices are Logbook entries keyed by model and id (`sensor/<model>/<id>`), the same as the sensors the Receiver decodes, so both tools add to one entry; the Logbook's **Readings** link opens a device in Sensors.

rtl_433 decodes devices that send OOK or FSK bursts in the clear. LoRa and LoRaWAN (chirp spread spectrum, and encrypted) are not among them; the Observatory shows them as activity on 868/915 MHz.

## Exposure (cellular field against the limits)

Exposure uses no radio: it reads the Observatory's sweeps through Labs (`/tools/observatory/api/bandpower`). It needs an Observatory radio that sweeps up to 2000 MHz, such as the HackRF on `24M-2000M`.

- **What it measures:** the base-station downlinks at 700, 800, 900, 1400 and 1800 MHz, and the phones' uplinks (which can be left out of the total). The bands above 2 GHz are not measured (2100 downlink, 2600, 3500 MHz 5G, Wi-Fi), so the total is a lower bound.
- **How:** in each band it adds up the power above the receiver's noise floor. The floor's level in dBm comes from the receiver's noise figure (typical values: HackRF 20 dB, or 11 dB with its amplifier on; RTL-SDR 8 dB). The power becomes a field through the antenna gain (0 dBi when unknown): E[dBµV/m] = P[dBm] + 107 + 20·log10(f/MHz) − 29.79 − G. Bands add in power.
- **The limits** (general public, all sources together):
  - Europe, EU recommendation 1999/519/EC (ICNIRP 1998): 1.375·√f V/m, so 41 V/m at 900 MHz and 58 V/m at 1800 MHz, over 6 minutes. ICNIRP 2020 has the same values over 30 minutes.
  - United States, FCC 47 CFR §1.1310: f/1500 mW/cm² up to 1500 MHz, then 1 mW/cm². That is 47.6 V/m at 900 MHz and 61 V/m above 1500 MHz, over 30 minutes.
  - China, GB 8702-2014: 12 V/m (0.4 W/m²) from 30 to 3000 MHz, over 6 minutes.

  Some countries set stricter national values. The page shows each limit at the band carrying the most power.
- **Uncertainty:** ±9 dB uncalibrated, mostly from the antenna's real gain and pattern and from the noise figure. A reading from a calibrated meter next to the antenna gives the **Correction** under **Calibration** and brings it to about ±4 dB. History is stored as noise-referenced power per band and minute (`exposure_samples`, 90 days by default), so it is redrawn with the current calibration.
- **Alerts:** `exposure.high` and `exposure.normal` when the chosen limit's average crosses the alert level (50 % of the field limit by default). `exposure.overload` when a band drives the radio within 12 dB of full scale, where cellular peaks start to clip and the estimate reads low.

## Drones (Remote ID)

1. In Labs, press **R** and set **Used by → Drones** on a HackRF with an antenna for 2.4 GHz (a Wi-Fi antenna works). An RTL-SDR does not reach 2.4 GHz.
2. Under **Settings for Drones**, enter the antenna location (`52.31,4.77`) for ranges and the map; `RECEIVER_LAT`/`RECEIVER_LON` set a default. **Channels** is `37` (2402 MHz) by default: drones send every advertisement on all three advertising channels, so one is enough; `37,38,39` takes turns, **Dwell** seconds each. **Sample rate** `4M` gives 4 samples per bit (`2M` for a slow computer). Gain `LNA=32,VGA=30,AMP=0` on a HackRF; `AMP=1` adds 14 dB for far drones.

The radio is tuned 1 MHz above the channel (away from its DC spike), the channel is filtered and FM-demodulated, and the advertising access address is searched at every sample. The header, PDU and CRC after it are sliced around the levels the access address showed, de-whitened, and kept only with a good CRC. Advertisements carrying service data 0xFFFA (application code 0x0D) hold one Remote ID message each: Basic ID, Location, System (with the pilot's position), Self-ID, Operator ID or Authentication. Over Bluetooth 4 they arrive one per advertisement, so the tool ties them together by the advertiser's address until the drone's ID comes, then by its ID, which also recognises a drone that changes its address.

The page shows the drones heard in the last 2 minutes, coloured by status (flying, on the ground, emergency), each with a 10-minute trail and its pilot joined by a dashed line, and rings at 0.5 to 3 km. The same drones and pilots appear on the Aircraft map (View → **Drones**, or **D**), read from this tool's live data; the Drones page is reached from there. Click one for its details and the track of its flight. **History** lists the flights of 6 h to 30 days. A flight ends after 5 minutes of silence, and restarting the tool resumes the open ones. Events go to the Labs timeline: `drone.seen` (a flight begins), `drone.emergency` (status emergency or an emergency Self-ID) and `drone.gone`. Drones are Logbook entries of the kind *drone*, keyed `rid/serial:<id>` (or `rid/reg:`, `rid/session:`, or `rid/ble:<address>` for a drone that never sent its ID); the Logbook's **Map** link opens one in Drones.

Not received yet: Remote ID over Wi-Fi (beacons and NAN, which many DJI drones use), Bluetooth 5 Long Range (the coded PHY) and DJI's own DroneID. Remote ID is a public broadcast, made to be received by anyone; the pilot positions stay on this server.

## Satellites (weather pictures, the ISS, amateur satellites)

1. In Labs, press **R**, set **Used by → Satellites** on a radio, and give its **Antenna location** under **Settings for Satellites** (`52.31,4.77,10`; `RECEIVER_LAT`/`RECEIVER_LON` set a default). The passes are predicted for that place.
2. **Satellites** says what the radio records: `weather` (the default: Meteor-M N2-3 and N2-4, LRPT at 80 kbit/s on 137.9 MHz), `weather-l` (Meteor HRPT on 1700 MHz and MetOp-B/C AHRPT on 1701.3 MHz: a dish or helix that follows the satellite, an LNA, and a HackRF, since an RTL-SDR is too narrow), `amateur` (the ISS on 145.800 and 145.825 MHz, SO-50 on 436.795 MHz), or satellites by name or number, separated by commas.
3. **Minimum elevation** (20° by default): lower passes are listed but not recorded. **Gain** (40 dB on an RTL-SDR), **Frequency correction**, **Driver settings** (`biastee=true` powers an LNA from an RTL-SDR Blog dongle) as for the other tools. **Sample rate** is chosen for each pass when left empty. **Rotator** is the `host:port` of hamlib's `rotctld` (port 4533): a dish or Yagi on it follows every pass. **Keep the recordings** keeps each pass's baseband after decoding, to decode it again.

For 137 MHz a V-dipole works well: two 53 cm rods at 120° to each other, lying flat, the opening pointing north or south, outdoors with a clear view of the sky. A QFH or turnstile is better still. Strong FM broadcast stations nearby can overload a radio: an FM band-stop filter helps.

**Planning.** Every pass of the next 36 hours, of every satellite a radio may record, is listed with what will happen to it: recorded (by which radio), too low, overlapping a higher pass, or skipped. A pass is recorded by one radio only. When two overlap on a radio the higher one wins, since it is longer and stronger; a pass at least 3° up is listed even when it is below the minimum. On the page, **Record** and **Skip** overrule the rules for a pass, for everyone (`satellite_choices`). The plan is redone every two minutes and whenever settings, the catalogue, the elements or a choice change.

**Recording.** Eight seconds before a pass rises, its radio runs `diphy-soapy satrec`. The radio is tuned beside the downlink at at least twice the recorded rate, so its DC spike stays outside the recorded band. The channel is cut out with an FFT filter bank (fast convolution: the work does not grow with the decimation, so a HackRF at 12 MS/s for AHRPT is handled in Python), and the Doppler shift the tool predicts for each second (±3.5 kHz at 137 MHz, ±40 kHz at 1.7 GHz) is taken out, so the signal stays centred. Weather downlinks are written as 16-bit I/Q for SatDump (1 MB a second for LRPT), voice and packet downlinks as FM audio. Every half second the recorder reports the signal's height above the noise and a spectrum of the channel, which the page shows as a waterfall. If the radio drops out (a radio host restarting), recording starts again and adds to the same file while the pass lasts.

**Decoding.** After the pass, SatDump runs the downlink's pipeline (`meteor_m2-x_lrpt_80k`, `meteor_hrpt`, `metop_ahrpt`, `noaa_apt` for the simulator) on the recording, one pass at a time. It is set never to fetch orbital elements (it would wait on an offline server) and is given the tool's own. Its pictures are kept with small previews; the one shown first is a colour composite if there is one. The soft symbols are deleted, and the recording too unless **Keep the recordings** is on. A pass gives *decoded* when there are picture lines, *nothing decoded* otherwise; audio passes are kept as WAV files to play on the page.

**Orbital elements.** Passes are predicted from each satellite's two-line element set (TLE). With internet the tool fetches CelesTrak's weather, amateur and space-station groups twice a day, and any catalogue satellite they lack by its number (`SATELLITES_TLE_URLS`; empty turns fetching off). Without, the page takes element sets pasted or uploaded as a file: copy them from celestrak.org on another computer about once a week. The image also carries a set fetched while it was built (`ELEMENTS_DATE=$(date +%F) docker compose build satellites` fetches fresh ones), and the newest set of each satellite wins. Elements older than two weeks are shown in red: by then a pass can be seconds off.

**The catalogue.** The satellites, their downlinks and the SatDump pipeline of each are a starting point (October 2026): satellites change frequencies (Meteor-M uses 137.9 MHz, sometimes 137.1 MHz). Under **Satellites** on the page, each entry can be edited, a downlink turned off, or a satellite added; an edited built-in entry is kept as edited (`satellite_catalog`) and can be given its built-in values back.

The page has four parts. **Sky**: the next pass with a countdown, or the pass on the air with its signal, Doppler shift and waterfall; the satellites on the sky dome and on a map with their paths and the area each can see; the latest pictures. **Passes**: the plan on a timeline per radio and as a list, with **Record** and **Skip**, and each pass's path and Doppler curve. **Pictures**: every recorded pass, each with its pictures (or recording), its signal through the pass, its track and SatDump's log. **Satellites**: the catalogue, the age of each satellite's elements, and where to paste new ones.

Events go to the Labs timeline: `satellite.pass` (a recording starts), `satellite.pictures` (decoded), `satellite.recording` (an audio pass kept) and `satellite.nosignal` (nothing decoded). Each satellite is a Logbook entry of the kind *satellite*, keyed `satellite/<NORAD number>`; the Logbook's **Passes** link opens its passes. Passes are kept a year (`SATELLITES_RETENTION_DAYS`) within 50 GB (`SATELLITES_MAX_GB`, the oldest go first), in the `satellites` volume.

Not received yet: geostationary weather satellites (GOES HRIT, Elektro-L, GK-2A, which SatDump decodes but need continuous reception, not passes), CubeSat telemetry, and decoding the ISS's SSTV pictures and APRS packets from its recordings.

## Science (meteors, hydrogen line, ionosphere)

In Labs, press **R**, set **Used by → Science** on a radio, and under **Settings for Science** pick its **Measurement**. One radio measures one thing; give Science more radios to measure more. The form shows the settings of the chosen measurement only.

- **Meteor echoes.** **Transmitter** is the distant carrier (`143.05M`, the GRAVES radar in France, heard all over Europe), **Threshold** how far above the noise an echo must rise (6 dB). The radio is tuned off the carrier, ±1.5 kHz around it is looked at ten times a second in 6 Hz steps, and an echo starts when the strongest point rises the threshold above where the noise usually peaks, the way [Echoes](https://sourceforge.net/projects/echoes/) detects them. Steady carriers near the transmitter are masked, nothing counts in the first 30 seconds, and anything lasting a minute is kept but not counted. Each echo is stored with its duration, strength, Doppler shift and a small picture (`science_echoes`). The page counts them per hour, and `api/meteors.csv` gives the hourly counts (UTC) for networks such as RMOB.
- **Hydrogen line.** It needs a dish or horn, a low-noise amplifier with a filter for 1420 MHz (`biastee=true` under **Driver settings** powers one from an RTL-SDR Blog dongle) and a radio. The radio switches between the line and 3 MHz away (**Switching offset**; `0` turns it off) several times a second; ON divided by OFF, with a straight baseline removed outside ±180 km/s, leaves the line in units of the system noise, as [Virgo](https://github.com/0xCoto/Virgo) does it. Each **Integration** (60 s) is one stored spectrum (`science_spectra`). With the **Antenna location** (`lat,lon[,height]`, or `RECEIVER_LAT`/`RECEIVER_LON`) and **Pointing** (`az,el`), astropy gives the Galactic coordinates and the velocity against the local standard of rest. A fixed dish scans the sky as the Earth turns; the page shows the spectra over time as a waterfall, and their average.
- **Ionosphere.** **Carriers** are time-signal stations (`10M`; WWV/WWVH 2.5–20 MHz, CHU 3.33, 7.85 and 14.67 MHz, BPM 5, 10 and 15 MHz). They must fit in the sample rate together (250 kHz on an RTL-SDR, with **Direct sampling (HF)** for the Q branch or an upconverter). Once a second, each carrier's frequency is measured to about a hundredth of a hertz from the last ten seconds, with its level; ten-second medians are stored (`science_doppler`), as HamSCI's [Grape](https://hamsci.org/grape) does for its space weather network. Without a GPS-locked radio, a **Reference carrier** (a local AM station heard by ground wave, within the sample rate) measures the radio's own clock drift, which is taken out of the others. `api/doppler.csv?freq=` gives a month of readings.
- **Gain** should be fixed (40 dB on an RTL-SDR by default): a gain that changes while measuring spoils the comparison. The sample rate is chosen by measurement when left empty (2.4 MS/s for the hydrogen line, 250 kS/s for carriers; 4 and 2 MS/s on a HackRF).

Events go to the Labs timeline: `meteor.count` (each hour), `meteor.long` (an echo of 8 s or more), `hydrogen.spectrum` (once an hour), `carrier.heard` and `carrier.lost` (above 10 dB for a minute, below 6 dB for five). Each meteor transmitter, carrier and the hydrogen line is a Logbook entry of the kind *measurement*, there from the first echo, the first integration or once the carrier is heard, and its last heard follows while it goes on. Measurements are kept a year (`SCIENCE_RETENTION_DAYS`), to compare a shower with last year's; a hydrogen radio stores about 3 MB a day.

## Wildlife (radio tags on animals)

1. In Labs, press **R** and set **Used by → Wildlife** on a radio with an antenna for 150 MHz (166 MHz in the Americas). Any radio works; an RTL-SDR at 250 kS/s is enough. Tags are faint, so the antenna matters most: an outdoor vertical hears all around, and a Yagi pointed along a coast or a flyway hears tags much farther. A filtered LNA at the antenna (`biastee=true` under **Driver settings** powers one from an RTL-SDR Blog dongle) helps against strong FM and paging transmitters nearby.
2. Under **Settings for Wildlife**, the **Motus frequency** is that of the region: 150.100 MHz (Europe and Africa, the default), 166.380 MHz (the Americas) or 151.500 MHz (Australia), or none. **Collar beacons** says where collars are expected: a range (`150.05M-150.2M`) or their frequencies (`150.123M,150.245M`). Everything watched must fit in the sample rate; it is chosen to fit when left empty (250k on an RTL-SDR holds the Motus frequency and a beacon range up to 200 kHz wide). **Threshold** (6 dB) is how far above the noise a pulse must stand. **Gain** is fixed (40 dB on an RTL-SDR): a gain that changes would spoil the pulses' levels.
3. Under **Registry** on the page, import the tag list of your Motus project, or add tags and collars by hand, so they are named with their species.

**Finding the pulses.** The radio is tuned so that its DC spike falls outside the watched bands. Each band is mixed down and narrowed, and cut into FFT frames of about 2 kHz bins every quarter of a millisecond. A pulse is where the power of a bin, averaged over 2.5 ms, stands the threshold above that bin's own noise, as in SensorGnome's `lotek-plugins`; a second average over 10 ms, 3 dB lower, finds the longer and weaker pulses of collars. The noise of a bin follows its median while nothing is on, so a pulse or a carrier does not raise it. A run longer than 200 ms is a carrier, not a pulse: it is reported, and pulses next to it are left out while it lasts. Each pulse's frequency is then measured from its own samples to within tens of hertz, and its centre is timed to a few hundredths of a millisecond. On noise alone this finds about one pulse a minute in a 140 kHz band.

**Coded tags.** A burst is four pulses within the same 0.5 kHz and 10 dB whose gaps match a tag's within 1.5 ms each. A tag is heard once a second burst follows after a whole number of its burst intervals, within 10 ms plus 1 ms for each burst missed; up to 60 may be missed. These are the defaults of Motus's tag finder (`find_tags`). Tags with the same code but different burst intervals are told apart by the interval, and a burst that fits no run waits as the first of one. Tags come from the registry, with the gaps and interval measured when each was registered with Motus. A tag that is not in it is learned: three bursts with the same gaps at a steady interval make a new tag, named by its frequency, gaps and interval (`coded/150.101/22.0-19.6-24.4/9.70`). It is known again whenever it comes back, and **Add to the registry** in its details takes its measured code.

**Collar beacons.** Pulses 6 ms or longer on one frequency (within 1.5 kHz) are a beacon once eight come at a steady rate, each a whole number of the interval apart (a missed pulse leaves a double gap). Its rate is followed from then on. When the rate leaves its usual one by more than a quarter for a minute, the tool says so (`wildlife.rate`); when the registry gives the collar's mortality rate and the rate is there, it is a mortality signal (`wildlife.mortality`).

**The page.** The **pulse scope** shows every pulse of the last minute (up to five) by frequency and time, in the colour of its SNR, each named once a tag or beacon took it. A shaded line is a carrier. **Live** lists what is heard now with its frequency, burst interval or rate, signal and its trend. Click one for its code, species and project, the signal of each burst through the detection, and its earlier detections. **History** lists the detections of 6 hours to a year; **Export CSV** saves every burst of the period with times to a tenth of a millisecond, Motus IDs, signal and radio. **Registry** holds the expected tags and collars.

A detection opens with a transmitter's first hit and ends after 10 minutes of silence for a coded tag (5 for a beacon); restarting the tool resumes the open ones. Each burst is stored; a beacon's pulses are stored as one hit per 10 seconds. Events go to the Labs timeline: `wildlife.seen` (a detection begins), `wildlife.gone` (it ends, with its bursts and when it was strongest), `wildlife.mortality` and `wildlife.rate`. Every tag and beacon is a Logbook entry of the kind *wildlife*, keyed `wildlife/motus/<Motus ID>`, `wildlife/tag/<registry id>` or by its learned key; the Logbook's **Detections** link opens it in Wildlife. Hits are kept a year (`WILDLIFE_RETENTION_DAYS`); detections and transmitters are kept for good.

Not received yet: CTT LifeTags and PowerTags on 434 MHz (FSK, a digital ID), sending detections to Motus directly, and Lotek's codeset (a coded tag that is not in the registry is learned, not named by its Lotek ID). Tag detections stay on this server.

## Aircraft trackers (Flightradar24)

The **Aircraft trackers** connector sends the aircraft Aircraft hears to [Flightradar24](https://www.flightradar24.com/share-your-data), so they show on its public map and the station gets Flightradar24's free Business account. It sits under **Connectors** on the home page and uses no radio. It runs Flightradar24's own feeder, fr24feed (closed source, amd64 and arm64). fr24feed's license lets a station use it but lets no one pass it on, so it is not in the image: when Flightradar24 is turned on, the connector downloads it from Flightradar24's package repository, checks it against the SHA-256 in the repository's index, and keeps it in its volume. FlightAware, ADSBexchange, OpenSky Network and airplanes.live come next, on the same stream.

Setting it up:
1. Make a free account at flightradar24.com and sign the station up once, from the station: `docker compose exec -it aircraft-feeds aircraft-feeds fr24feed --signup --config-file=/tmp/signup.ini` (this first downloads fr24feed, if the station does not have it yet). Give the account's email, the antenna's latitude, longitude and height (multilateration depends on them), and for the receiver **ModeS Beast (TCP)** with host `127.0.0.1` and port `30005`. At the end it shows the station's sharing key and emails it. Flightradar24 allows three stations per account.
2. In Labs, open **Aircraft trackers**, paste the sharing key, tick **Send the aircraft to Flightradar24** and save. **Take part in multilateration** is on by default: Flightradar24 then also places aircraft that send no position, from the times several stations heard them.
3. **Radio** chooses which of Aircraft's radios is sent, by default the first real one decoding. One radio per station is what Flightradar24 expects, because the times of two radios cannot be mixed for multilateration.

The page shows whether fr24feed is connected and under which radar id (T-XXXX123), how many aircraft it sends, the messages it has read and how multilateration is doing, and on the other side which radio is forwarded and how much. The launcher's card says the same in one line.

How it works: fr24feed connects to the connector's own port 30005 on 127.0.0.1, the address it expects from dump1090. For each connection the connector streams one radio's Beast messages from Aircraft (`GET /api/beast`), timestamps included. When Aircraft stops sending (its radio restarted or was taken away) the connection closes and fr24feed connects again. Simulated radios are never sent, whatever is chosen.

Without internet nothing is sent and nothing is lost on the station: Aircraft keeps every flight as always, and fr24feed connects again when the network is back. Flightradar24 takes only live data, so what was heard while offline is not sent later. The sharing key is kept in the database (`aircraftfeeds_settings`) and the page shows only its ends.

## Vessel trackers (MarineTraffic, VesselFinder, AISHub)

The **Vessel trackers** connector sends the vessels Vessels hears to [MarineTraffic](https://www.marinetraffic.com), [VesselFinder](https://www.vesselfinder.com) and [AISHub](https://www.aishub.net/join-us), so they show on their public maps. MarineTraffic is the most used of the three. MarineTraffic and VesselFinder give stations that feed them some paid features for free, and AISHub gives back the ships of every other station through its API. It sits under **Connectors** on the home page and uses no radio. It needs no program from the trackers: all three take the AIS sentences as received (NMEA `!AIVDM` lines) over UDP.

Setting it up:
1. Sign the station up with each tracker you want. MarineTraffic and VesselFinder each have a form for AIS stations: give the antenna position and say the station sends NMEA over UDP. AISHub has a join form. Each replies with a host and port that are this station's own (AISHub's is a port on `data.aishub.net`).
2. In Labs, open **Vessel trackers**, enter the host and port under that tracker, tick **Send the vessels to …** and save. Each tracker is turned on and off on its own.
3. **Radio** chooses which of Vessels' radios is sent, by default the first real one decoding. One radio per station is what the trackers count.

The page shows, for each tracker, whether it is sending, to which address, how many sentences and when the last one went, and on the other side which radio is forwarded. A failed name lookup or send shows there and is tried again after 30 seconds. The host is looked up again every 10 minutes, so a tracker that moves its server is followed.

How it works: while at least one tracker is on, the connector streams one radio's sentences from Vessels (`GET /api/nmea`), and sends each sentence in its own UDP datagram to every tracker that is on. When Vessels stops sending (its radio restarted or was taken away) the stream is opened again after 5 seconds. Simulated radios are never sent, whatever is chosen: AISHub bans made-up data, and the simulator's MMSIs are not real ships.

Without internet nothing is sent and nothing is lost on the station: Vessels keeps every passage as always. The trackers take only live data, so what was heard while offline is not sent later. The settings are kept in the database (`vesselfeeds_settings`).

## Assistant

The **Assistant** answers questions about using the station, such as how to give a radio to a tool or how to listen to a frequency, and about what it is doing, such as how many tasks there are or how many alerts came in the last 24 hours. It carries out commands such as `/listen 145.5`. It sits under **Connectors** on the home page and uses no radio.

**It works without a language model.** Each answer is built from what the station and the Handbook say, with the station's key figures shown as tiles beside it:
- a question about the station gets what Labs says now, word for word (the tasks and their alerts, what was heard, the tools, the radios);
- a name the Logbook knows gets that entry, with the Receiver tuned to it;
- favourites and the station's own tags ("which favourite was heard last?", "show the repeaters") get those Logbook entries, the one heard last first, with the Receiver tuned to it;
- anything else gets the lines of the best Handbook section that match the question, with the other pages that match under it;
- instructions and commands open what they name (below).

**A language model writes the answers more fully** when one is set up: the direct answer with the exact figures, then what they mean and what to check or do next, from the same sections only. The quick answer shows at once, muted, with who is writing; the model's answer takes its place as it comes, and if the model fails the quick answer stays. The figures and links show at once either way. The model runs on a model server, never in Labs: Ollama, LM Studio, llama.cpp's own server, vLLM, or anything else with the OpenAI chat API (`/v1/models` and `/v1/chat/completions`), on the station's computer or another one on the network.

1. Serve a model. With Ollama: `ollama pull qwen3.5:2b`, and on Linux let it listen beyond its own computer with `OLLAMA_HOST=0.0.0.0` in its service.
2. Open **Assistant**, then the model pill in the header. Give the server's address (at first `http://host.docker.internal:11434`, Ollama on the same computer; `MODEL_SERVER_URL` changes that) and its key if it wants one, **Connect**, and pick one of its models. The key is kept in the database (`assistant_settings`) and the page shows only its ends.
3. Turn on **Analysis by a language model**. When the server stops answering, the answers go on without the analysis.

Thinking is turned off (`reasoning_effort: none` for Ollama, `enable_thinking: false` for llama.cpp), and any `<think>` text a model still writes is left out.

**On any page, press ⌘K** (Ctrl+K off a Mac) to ask a quick question without leaving it, even while typing in a field. The same keys close it again. One field, rounded like a pill, opens over the page, and the answer comes in below it with the pages it used and their actions; the pages that match show at once. It knows which app it was opened on, so "what does this do?" gets that app's guide. The gear in the field opens the Assistant's settings. The conversation goes on in the Assistant's page for the rest of the tab's life. Esc closes it too. The Handbook's search is on **/**.

How it finds what answers: the page searches the Handbook for the question the way the Handbook's own search does: each app's guide in its parts, and each band's page, with frequencies matched to their band. It sends the best four sections with the question. For a question about the station itself the service also reads Labs' own read-only endpoints at that moment (`/api/labs/watches`, `/bookings`, `/summary`, `/tools`, `/devices` and `/hosts`) and adds what they say as "Station now" sections, linked to the Planner, the Logbook or the home page. It reads only those, chosen in code by the words of the question, never by the model, and gives counts and names only, never what a message said. Citations [1], [2] become links to the Handbook, and the actions those pages offer show under the answer. Neither the answer nor the model writes a link, so nothing can send anyone to a page that does not exist.

**Instructions** are answered at once by plain rules, without the model, with a link Labs builds:

| Say | It opens |
|---|---|
| `listen on 145.5`, `tune to 90.4 MHz FM`, `listen on 7074 kHz ssb` | the Receiver on that frequency, in the mode asked for or the band's usual one (FM is wide in the FM broadcast band, narrow elsewhere; SSB is LSB below 10 MHz, USB above), with the band's Handbook page |
| `decode FT8`, `decode APRS on 144.8`, `decode pagers` | the Receiver with that decoder, on its usual frequency when none is given |
| `open Aircraft`, `show me the ships`, `take me to the planner` | that tool or page |
| `find PI3UTR`, `search the logbook for klara` | the Logbook searched for it |
| `what was heard on 433.92 MHz?` | the Logbook on that channel |

**Slash commands** do the same with no doubt about what was meant. In the C field, typing `/` lists them and Tab completes the first; `/help` lists them anywhere.

| Command | It opens |
|---|---|
| `/listen 145.5 [am\|fm\|usb\|lsb\|cw]`, `/listen klara radio` | the Receiver tuned to a frequency, or to a Logbook entry by its name |
| `/decode ft8 [14.074]` | the Receiver with a decoder, on its usual frequency unless one is given |
| `/task 433.92`, `/task klara` | the Planner's form for a new task on that channel or entry, filled in for you to check and save (`/watch` too) |
| `/find PI3UTR`, `/find 433.92` | the Logbook searched for a name, a callsign or a frequency (`/logbook` too) |
| `/band 145.5` | the Handbook's page of the band holding a frequency |
| `/open aircraft` | a tool or page |

A command never goes to the model. One it does not know, or one missing what it needs, gets how to use it.

A number followed by m or cm is a band's name ("2 m"), not a frequency. In the C field, Enter on the empty field opens the instruction's link, so C, `listen 145.5`, Enter, Enter goes straight to the Receiver. Instructions and commands never need a model.

A question that names something the Logbook knows, such as "listen to Klara Radio", also gets that entry: what it is, its frequency and mode, and when it was last heard. Its actions are **Listen in the Receiver**, which opens the Receiver tuned to it with its mode and width, and **Open in the Logbook**. Labs builds both links from the entry. The model has no tools and cannot call anything or change anything; an analysis that starts repeating itself is cut off at the repeat. When nothing in the Handbook or the station answers a question, it says it doesn't know. Those questions are kept (`assistant_missed`, the last 500) and listed in the model pill, to show what the Handbook still lacks.

## Receiver

1. In Labs, set **Used by → Receiver** on a radio. Under **Settings for Receiver** you can set the start frequency and mode, sample rate (the width of the waterfall), gain, and antenna location.
2. **Tuning:**
   - Pick a band preset (FM broadcast, airband, 2 m and APRS, marine VHF, AIS, 70 cm, PMR446, ISM 433/868, CB, 20/40/80 m with FT8, medium wave), or click, drag or scroll on the waterfall.
   - Scroll on a digit of the frequency display to change that digit, or click it to type a frequency. A frequency outside the waterfall retunes the radio.
   - Choose the tuning step (Ctrl+←/→ change it). Zoom with ↑/↓, Ctrl+wheel or the zoom buttons; a zoomed view follows the channel.
   - Drag the passband's edges to resize it and its middle to move it, or type the edges.
   - `[` and `]` jump to the previous or next signal; PageUp and PageDown move the radio's centre.
   - Links open the Receiver tuned: `/tools/receiver/?f=121.5&mode=am` (MHz; add `&dec=bpsk31` for a decoder). The address bar follows as you tune, and **Copy link** copies it. The **Home** band is where the radio's Labs settings start it.
3. **Listening:** **Listen** starts the audio. Next to it are mute (Space), volume, squelch with **Auto** (A) and **Off** (D), noise reduction (N), and a recorder (R) that saves the audio as a WAV file (or keeps it in the Logbook, below). The S-meter shows the channel level, with the squelch marked in red.
4. **Waterfall** (in **View**): colours from the signal palette, floor and top levels (`,` `.` `<` `>`), auto now (Z) or continuously (X), and toggles for the spectrum (V) and the band plan and bookmarks (B).
5. **Decoders:** the list offers what this OpenWebRX+ build supports.
   - Output is shown per kind: FT8/FT4/JT65 and WSPR tables, APRS and packet, POCSAG and FLEX pages, ISM sensors (rtl_433), aircraft (ADS-B), and SSTV and weather fax pictures (click a picture to save it).
   - Text modes (RTTY, PSK31, CW, NAVTEX…) scroll as text. For them, the decoder's own waterfall of the channel appears; click it to pick the signal.
   - Station data shows under **Station**: RDS, DMR (both timeslots, with a timeslot filter), YSF, D-Star, NXDN, DRM, and DAB with a programme choice.
6. **Logbook:** **Save** puts the tuned frequency and its passband (the amber band), in the mode and decoder in use, in the Logbook as a *channel*, with the name you give it. While anyone is tuned inside a saved channel:
   - with **Log what the decoder reads**, every decoder message heard there goes on the channel's entry, the way a sensor's readings go on the sensor: FT8 and WSPR lines, APRS, AIS, pager messages, sensor readings, text decoders' lines (RTTY, CW, NAVTEX…, a line at a time), the start of SSTV and fax pictures, and anything else a decoder reports. The same message within a minute is logged once, and at most 30 a minute per channel. Stations, ships, pagers and sensors still get their own entries too.
   - with **Keep recordings in the Logbook**, a recording (R) started there is kept by the Receiver (`RECORDINGS_DIR`, a Docker volume; the oldest go beyond `RECORDINGS_MAX_MB`) instead of downloaded, and the channel's entry plays it.

   The switches take effect at once on a saved channel; **Update** saves a new name. The saved channels in view are listed under it, to tune to. A WAV recording is 24 kB/s (96 kB/s in wide FM), so over a slow uplink a long one takes a while to play from the Logbook.
7. **Bookmarks:** OpenWebRX+'s bookmarks and the band plan show on the axis. You can add your own (kept in your browser) and **Scan** (S) the bookmarks in view: the scan stops on a signal above the squelch and moves on 2 s after it ends. **H** lists every shortcut.
8. **Schedule:** opens the [Planner](#planner)'s form with what is tuned, passband included, to record and decode it at a set time. A red dot on it means such a task is on.

How it fits Labs: the tool writes OpenWebRX+'s settings (`settings.json`) from the radios Labs assigns, reached over SoapyRemote. It restarts OpenWebRX+ when the assignment changes, and releases a radio only once OpenWebRX+ has closed it. A task at a set time runs an OpenWebRX+ of its own on the radio it is lent, so the page's listeners are not interrupted unless it is their radio. OpenWebRX+ keeps the radio open as long as it is assigned to the Receiver, like the other tools do. Only OpenWebRX+'s receiver WebSocket is reachable, through the tool, which passes on only receiver commands: no chat, no transmit, and no radios other than the assigned ones. Its settings pages, admin and map are not exposed. Everyone on the page shares the radio's centre frequency; each listener tunes their own channel within it. OpenWebRX+ is AGPL-3.0 and runs unmodified from its Docker image (`slechev/openwebrxplus`, pinned).

## Maps

Aircraft, Vessels, Drones and Satellites share one base map, and it needs no internet. Labs serves it at `/map/`, and MapLibre GL draws it in the browser from [PMTiles](https://protomaps.com/docs/pmtiles) archives of OpenStreetMap data in Protomaps' schema. It stays bright in the Midnight theme too.

The Labs image carries a world map to zoom 6 (about 45 MB) and Oost-Vlaanderen to zoom 13 (about 41 MB), fetched from Protomaps' daily build when the image is built; neither is in the repository. The world map shows coasts, borders, roads between cities and place names, which is enough for range rings and ships at sea. To build the image with another default region, pass `MAP_REGION`, `MAP_REGION_BBOX` (west,south,east,north) and `MAP_REGION_MAXZOOM` as build arguments, or `MAP_REGION=""` for none. For streets, harbours and airfields elsewhere, add an extract of your region on a computer with internet, then copy the file into `maps/` on the station (a region there with the same name replaces the built-in one):

```bash
maps/region.sh benelux 2.5,49.4,7.3,53.6       # name, then west,south,east,north
maps/region.sh benelux 2.5,49.4,7.3,53.6 13    # stop at zoom 13 for a smaller file
```

A region draws over the world map from zoom 6. Outside it, the world map stays. You can keep several regions, and the maps pick up a new one the next time they load. To zoom 15, a city of 20 km is about 35 MB and a small country is 1 to 2 GB. Zoom 13 is much smaller and still shows the main streets.

`MAP_STYLE_URL` picks another MapLibre style, such as an online one for a station with internet. To use a raster tile server instead, set `MAP_TILES_URL` (a `{z}/{x}/{y}` template) and `MAP_TILES_ATTRIBUTION`. Such tiles are darkened in Midnight unless `MAP_TILES_DARK=1` says they are dark already. A browser without WebGL shows no base map, only what is on it.

## Moving between apps

In every app the name after **Diphy Labs /** in the header is a menu of all the apps (and the How-to guides): pick one to go there. **Diphy Labs** itself goes home.

## How-to guides

The **Handbook** at http://localhost:8080/handbook/ has two parts: how to operate Labs, with a page for every app, and a page for every band of the band plan (what it is for, what you will hear, how to listen, and the antenna and radio to use). It has a search field (press **/**) that also finds a band from a frequency, contents on the left, and previous and next links. Every app’s **Guide** button (the book in its header) opens its page in the Handbook in a tab of its own, so the app keeps running; **?** opens the same guide as a card over the app. The guides live in `ui/howto.js` and the band pages in `ui/handbook.js`, built on the band plan in `internal/core/bandplan` (served at `/api/labs/bands`). A new tool adds its guide to `ui/howto.js` and calls `Howto.button('<id>', mount)`. The old `/guide/` address redirects to the Handbook.

## Planner

The **Planner** (http://localhost:8080/planner/) holds every task, shared by everyone. A task looks for something so that nobody has to keep a tool open. There are two kinds, made with the same **New task** button:

- **All the time:** a set of Logbook filters. It alerts when something they let through comes on the air, is identified, changes, stays on the air or goes quiet. It looks at what every tool hears, and takes no radio.
- **At set times:** it gives a radio to a tool for a time, to record or decode one frequency (Receiver), watch a band (Observatory), record a satellite pass, or run any other tool that uses a radio. When it ends the radio goes back, or on to another tool, so a few radios can do many things in a day: record a concert on FM, then follow vessels.

**The timeline** is the main part of the page: one row for each radio, with the tasks at set times on it, and what it does the rest of the time (its **Default**, which you can change there). Beside it is the list of all the tasks: on now, coming up, all the time and paused. Under the list are the alerts, of every task or of the one selected.

**Two tasks on one radio at the same time.** A radio does one thing at a time. A new task takes a free radio when one suits it. When it overlaps another task on its radio, the form asks which of the two **goes first**: that one has the radio from a minute before its start until its end, and the other **gives way** and goes on with the time that is left before and after. A new task gives way unless you say otherwise, so it never takes the radio from one that is there. The form says when one of them would never have the radio. On the timeline the one that goes first is drawn over the other, which is hatched where it gives way; a recording that gives way comes in two files. A task that ends or is stopped early gives the radio back at once. One that never had the radio is listed as **Gave way to** the other, not as missed.

**Activity**, under the timeline, is each time a task was on, the latest first, with what it captured to play and look at there: the Receiver's recordings and pictures, the pictures of a satellite pass, and the Observatory's IQ recordings (played when the signal's modulation can be heard, and as SigMF to download). It is of every task or of the one selected. Click one for its details and all its files in a bar at the side, like an entry in the Logbook: J and K go to the next and previous one, Esc closes it, and its edge drags to make it wider. **Show the task** there selects the task. A task that looks all the time appears when it records IQ; recordings less than an hour apart are listed together. Files that were deleted to make room no longer appear.

**What hears a task.** Selecting a task that looks all the time shows which radios can hear it, now and at set times. When there is none it says **No radio listens here**, and **Schedule it** fills in a task at set times for it. Labs works this out from the frequencies or the tool in its filters and from where each radio's tool listens; a task on a name or a tag alone says neither, so nothing is shown. The Receiver counts only at set times, as it otherwise hears what someone tunes to. That a radio is on a frequency does not mean its antenna is good for it.

**Pausing** a task stops its alerts until it is resumed, and what happened meanwhile raises none. A paused task at set times also takes no radio: one that is on stops, and its radio is free for other tasks. It cannot be resumed while another task has its radio at one of its times.

**Tasks at set times:**

- **Make one:** drag across a radio's row, or press **New task**, and pick what it does.
- **When:** a start, and an end or how long it lasts (**Custom** takes any number of minutes), in your time or in UTC; once, every day, every week, or every so many minutes or hours (**Every…**, from 5 minutes to 7 days). Every day and every week keep their clock time in summer and winter; minutes and hours are counted from the first start, so every 6 hours moves by an hour on the clock when summer time begins or ends. A task must end before it starts again; in between, its radio is free or back with its tool. It repeats until you stop it, or until a set time (**Repeat until**): none starts from then on, and the form says how many there are and when the last one is. One on the Receiver lasts up to 4 hours, others up to 24.
- **Radio:** Labs picks one that reaches the frequencies, whose antenna is made for them (see [Antennas](#antennas)) and that no other task has then. Or pick it yourself. A radio never has two tasks at once; one can start as the other ends. A task at the same time on another radio is named, and you agree to it before yours is made.
- **And then the radio** goes back to the tool it had, stays with another tool, or is left free.
- **Record the whole band's IQ**, when it watches a band: all of the band at once for a moment (0.3 s of 10 MHz), when the task starts and as signals come on the air in it, as SigMF on the band's Logbook entry. A HackRF takes up to 14 MHz at once and an RTL-SDR 2 MHz; Labs picks a radio that is wide enough. The same is there for a task that looks all the time, under **Also record its IQ**, and once by hand with **Record IQ** (the dot) on a locked band in the Observatory.
- **Alert me** tells what it hears while it is on. For a satellite pass it says when the pictures are ready, or that nothing came of it.
- **Many times close together** are drawn as one block with a mark for each: click a mark for that time, or show fewer hours to see and move them one by one.
- **Change them** on the timeline: drag one to move it, onto another row for another radio, or by its edge to change its length. Click it for the rest: change it (while one that repeats is on: only its length, its end and what comes after), skip one time of a repeat, pause it, stop it, make it 30 minutes longer, schedule what comes after it, or delete it. Most of these can be undone.

What comes of one is under **Activity**, and in the Logbook, as when its tool has the radio all day.

**On the Receiver** they record, and decode while they do:

- **Record** the whole time, or only while there is a signal. For a signal, the Receiver first measures the noise beside the channel; a signal 10 dB over it starts a recording, with the 3 seconds before it, and half a minute of silence ends it.
- **The dial:** weather fax timetables give the middle of the signal, and the dial is 1.9 kHz lower, in USB; for NAVTEX, SITOR-B, DSC, RTTY and the Morse decoder it is 1.5 kHz lower, and for CW by ear 0.8 kHz. The form offers to take it off.
- The recordings, the fax and SSTV pictures (as PNG) and what the decoder reads go on the frequency's channel in the Logbook, which is made when there is none. 12 kHz sound takes 86 MB an hour, and the oldest recordings and pictures go beyond `RECORDINGS_MAX_MB`.

How it fits Labs: in the code and the API, a task at set times is a *booking*, and one that looks all the time a *watch*. The radio is lent up to a minute before the start, or as the one before it ends, and which tool it is assigned to does not change unless the booking says so. The tool gets it as it gets any radio, with the booking's settings. A booking goes on after Labs or the tool restarts, for what is left of its time. Stopping one gives the radio back at once and keeps what was recorded.

### Antennas

In the radios menu (R), **Antenna** says what each radio is connected to: a long wire, an active loop, a discone, a 1090 MHz antenna and so on. Each has the range it is made for; type another range if yours differs (`144M-148M, 430M-440M`). Labs picks a radio for a task by it, and a radio whose antenna works nowhere its tool listens says so. An RTL-SDR reaches below 24 MHz only as a Blog V4, which it does not report itself: tag it with its HF antenna and tasks use it there. A HackRF starts at 1 MHz, so NAVTEX (518 and 490 kHz) takes a Blog V4.

## Logbook

The Logbook is the station's memory and its signal inventory: everything any tool heard, kept 90 days, at http://localhost:8080/logbook/ (part of Labs, no service of its own). A team sorts it out with tags and notes.

- **Notes:** an entry gets what someone identified it as (*Identified as*, shown instead of the tool's name, and searchable) and a free-text **Note**. Every note and tag change goes in the entry's history under the account of whoever made it.
- **From the keyboard:** J/K next and previous, L and E to type the identification and note (Ctrl+Enter saves), T tags, N noise, F favorite, / the filter box. Typed notes are saved when moving on.
- **Also on this frequency** lists the other entries within the open one's width, to spot duplicates and systems; while the page is open it says when new entries arrive.
- **Export CSV** downloads what the filters show (identification, tags, times heard, notes, times).

- **Search** by name or callsign, or by frequency: `145.5` (MHz, within a channel's width), `433.92M`, or a range like `430-440`.
- **Views** down the left: All but noise (where it opens), New in the last 24 h, Nobody knows what it is, With notes, Favorites, Noise and Everything, each with its count, then the views the team saved (shared by everyone, in Labs).
- **Filters** under them, one section each: values are ticked to include (several at once), left out with −, or picked alone with *only*, each with its count under the other filters. Frequency and bandwidth are histograms on a log scale to drag a range across. The filter box above the list shows every filter as a chip and understands what is typed (`145.5`, `430-440`, `bw>200k`, `#tag`, `-broadcast`, an application, a name), suggesting matches as you type.
- **Filter** by what it is (signals, aircraft, stations, ships, pagers, sensors, channels), when it was heard (last hour to all time), application (the band plan's service: broadcast, aeronautical, amateur…), bandwidth (presets or a custom range in kHz; Observatory signals and channels), modulation family (AM, FM wide/narrow, SSB, FSK and data, OFDM, pulses), the tool that heard it, how many times it was heard, when it was first heard, whether it has a note or an identification, and tag. Each choice shows how many entries it would leave.
- **Sort** by any column (click its heading; again to reverse): name, frequency, bandwidth, application, times heard, first or last heard, tool.
- **Tags:** star an entry as a favorite, mark it **Noise** (left out unless asked for), or give it your own tags from the tag picker (T), which suggests the tags its neighbours on the frequency and the entries of the same name have. After tagging or identifying an entry, the Logbook offers to do the same to the others on its frequency (identifications only where there is none). Tags are renamed or deleted everywhere from the Tags filter. Tick several entries to tag them at once; in an open entry, F and N toggle Favorite and Noise. Tags and notes are kept in Labs (`entity_tags`, `entity_reviews`, `entity_history`), not by the tools, so a tool reporting an entry again never changes them.
- **Plan a task** (the calendar with a plus, on a row or on an open entry) opens the Planner's **New task** on that entry, with everything a task can do about it: alert you all the time, or take a radio at set times. What suits the entry comes first, filled in: its frequency and mode for the Receiver, its band for the Observatory, a satellite's next passes. The tasks that are on it already are listed there, and the calendar has a check when there is one. **Plan a task** for the ticked entries makes one task on all of them, and under Views one on what the filters show.
- **Remove** (on an open entry, or **Remove…** for the ticked ones) takes entries out of the Logbook: their tags, notes and history go, what was logged stays on the timeline. A removed Observatory signal stops being logged; anything else comes back as a new entry when its tool hears it again (mark it **Noise** to only hide it).
- **An entry** shows its facts, a grid of when it is heard (weekday × hour, in your time zone) and its latest 100 events. **Open in the Receiver** tunes the Receiver to it, in the mode and decoder that fit; aircraft open the map.
- The address bar keeps the search, filters, sort and the open entry, so a Logbook link can be shared.
- What fills it: the Aircraft tool's aircraft, what the Receiver decodes while someone has a decoder on (FT8/WSPR and APRS stations, ships (AIS), pager messages and sensors (rtl_433); the same thing heard again within a minute is logged once), the channels saved from the Receiver with their decodes and recordings (a recording plays in the entry), what the Receiver's tasks at set times record, decode and receive as pictures (shown in the entry), and the Observatory's signals someone logged.

