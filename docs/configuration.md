# Configuration

**Radios** are configured in Labs (Radios menu): which tool uses each radio, and that tool's settings for it. For the Observatory, these are ranges, bin width, band plan, gain, direct sampling, detection threshold, settle time and IQ identification (see *Scan plan* in [Notes](notes.md)). For Aircraft, they are antenna location, gain, adaptive gain and driver settings. For Vessels, they are antenna location, gain, sample rate, frequency correction and driver settings. For Sensors, they are frequencies, hop interval, sample rate, gain, frequency correction and driver settings. For the Receiver, they are start frequency and mode, sample rate, gain and antenna location. For Wildlife, they are the Motus frequency, collar beacons, threshold, antenna location, sample rate, gain, frequency correction and driver settings. A radio that is gone (offline, and held by no tool) can be forgotten with its ✕. `config/scanners.yaml` now only holds the built-in simulator (`SIMULATOR=true`) and the USB scanners used by `observatory agent`.

**Environment** (set in `docker-compose.yml`):

| variable | default | meaning |
|---|---|---|
| `RADIO_HOSTS` (labs) | `This computer=host.docker.internal:55132` | radio hosts added at start-up, `name=host:port,...` |
| `DIPHY_TOOLS` (labs) | empty: all | the tools installed on this station, `observatory,aircraft,...` (`setup.sh` writes it). Labs leaves the others out of the home page and the Radios menu, unless one checks in anyway |
| `DISCOVERY_INTERVAL` (labs) | 20s | how often radio hosts are scanned |
| `LABS_URL`, `TOOL_URL` (observatory) | `http://labs:8080`, `http://observatory:8080` | where the Observatory finds Labs, and where Labs reaches it |
| `SIMULATOR` (observatory) | false | the built-in simulator scanner |
| `OBSERVATORY_SIGNALS` (observatory) | on | track, identify and store the signals detected (the `DETECT_*`, `IDENTIFY_INTERVAL`, `TRACK_RETAIN` and `OBSERVATION_INTERVAL` settings apply to it); only the ones someone logs go to the Logbook. Off, the Observatory is a spectrum analyser only |
| `RECORDINGS_DIR`, `RECORDINGS_MAX_MB` (receiver) | `/var/lib/diphy-receiver/recordings`, 2000 | where the Receiver keeps recordings made on saved channels and what bookings record (sound and pictures), and how much (in MB); the oldest go first |
| `RECORDINGS_DIR` (observatory), `IQ_RECORDINGS_MAX_MB` | `/var/lib/diphy-observatory/recordings`, 2000 | where the Observatory keeps the IQ it records of signals in the Logbook, as SigMF, and how much (in MB); the oldest go first |
| `RECEIVER_LAT`, `RECEIVER_LON` (aircraft, vessels, drones, science, wildlife, radios-sim) | — | default antenna location for Aircraft and Vessels radios; where the simulated aircraft fly and ships sail |
| `POSITIONS_RETENTION_DAYS` (aircraft, vessels, drones) | 14 | stored positions older than this are dropped (flights, passages, aircraft and vessels are kept) |
| `MAP_STYLE_URL` (aircraft, vessels, drones, satellites) | `/map/style.json` (the base map Labs serves) | the map's MapLibre GL style |
| `MAP_TILES_URL`, `MAP_TILES_ATTRIBUTION`, `MAP_TILES_DARK` (aircraft, vessels, drones, satellites) | unset | a raster tile server to use instead of the style |
| `MAP_REGIONS_DIR` (labs) | `/app/map/regions` (`./maps` in Compose) | the regional map extracts, one `.pmtiles` file each |
| `READINGS_RETENTION_DAYS` (sensors) | 90 | stored sensor readings older than this are dropped (the sensors are kept) |
| `RTL_433` (sensors) | `/usr/local/bin/rtl_433` | the decoder binary |
| `SCIENCE_RETENTION_DAYS` (science) | 365 | stored spectra, meteor echoes and carrier readings older than this are dropped |
| `WILDLIFE_RETENTION_DAYS` (wildlife) | 365 | stored tag hits older than this are dropped (detections and transmitters are kept) |
| `DIPHY_SOAPY` (science) | `/usr/local/bin/diphy-soapy` | what measures (`hline`, `meteors`, `doppler`) |
| `DIPHY_SOAPY` (drones) | `/usr/local/bin/diphy-soapy` | the Bluetooth LE receiver (`ble`) |
| `DIPHY_SOAPY` (wildlife) | `/usr/local/bin/diphy-soapy` | the pulse detector (`pulses`) |
| `DIPHY_SOAPY`, `SATDUMP` (satellites) | `/usr/local/bin/diphy-soapy`, `/usr/bin/satdump` | the recorder (`satrec`) and the decoder |
| `SATELLITES_DIR` (satellites) | `/var/lib/diphy-satellites` | where passes are kept (a Docker volume) |
| `SATELLITES_RETENTION_DAYS`, `SATELLITES_MAX_GB` (satellites) | 365, 50 | passes older than this, or beyond this size (the oldest first), are deleted |
| `SATELLITES_TLE_URLS` (satellites) | CelesTrak's weather, amateur and stations groups, and `CATNR={NORAD}` | where orbital elements are fetched, comma-separated; empty: never (paste or upload them) |
| `SATELLITES_BUNDLED_TLE` (satellites) | `/app/elements.tle` | the elements fetched when the image was built |
| `AIS_CATCHER` (vessels) | `/usr/local/bin/AIS-catcher` | the decoder binary |
| `DUMP1090`, `AIRCRAFT_DB` (aircraft) | `/usr/local/bin/dump1090-fa`, `/app/acdb` | the decoder binary and the aircraft database |
| `AIRCRAFT_TYPES`, `AIRCRAFT_TYPES_URL` (aircraft) | `/var/lib/diphy-aircraft/doc8643.json`, ICAO's | where ICAO's type designators (Doc 8643) are kept once fetched, and where they are fetched from; empty: never (type codes only) |
| `VESSELS_URL` (vessel-feeds) | `http://vessels:8080/` in Compose (Labs' proxy, `$LABS_URL/tools/vessels/`, when unset) | where the connector reads Vessels' radios and AIS sentences |
| `AIRCRAFT_URL` (aircraft-feeds) | `http://aircraft:8080/` in Compose (Labs' proxy, `$LABS_URL/tools/aircraft/`, when unset) | where the connector reads Aircraft's radios and Beast stream |
| `BEAST_LISTEN` (aircraft-feeds) | `127.0.0.1:30005` | where the feeders get the Beast stream |
| `FR24FEED`, `FR24_DIR`, `FR24_MONITOR` (aircraft-feeds) | unset, `/var/lib/fr24feed`, `/dev/shm/decoder.txt` | Flightradar24's feeder (unset: the one the connector downloads from Flightradar24 into `FR24_DIR`), where it and its configuration and log go, and the status file it writes |
| `MODEL_SERVER_URL` (assistant) | `http://host.docker.internal:11434` | the model server's address at first (Ollama on the host); changed in the page after that |
| `DETECT_THRESHOLD_DB` | 10 | dB above the estimated floor for a bin to count as occupied (each scanner can override it with `threshold_db`) |
| `DETECT_CONFIRM_HITS` | 2 | how many sweeps must see a signal before it is stored (filters noise spikes) |
| `DETECT_CONFIRM_WINDOW` | 10m | ...within this long of the first sighting, however many sweeps miss it in between (lets bursty signals through) |
| `DETECT_INACTIVE_AFTER`, `DETECT_INACTIVE_MIN` | 3, 15s | a signal is marked idle after this many missed sweeps **and** this long unseen |
| `DETECT_MIN_SNR_DB` | 15 | a new signal is only stored once it has reached this SNR |
| `DETECT_PFA` | 1e-9 | false-alarm target per bin and look: where the noise is rough (few FFTs averaged, e.g. `hackrf_sweep`), the threshold is raised until noise alone reaches it this rarely |
| `IDENTIFY_INTERVAL` | 60s | at most one automatic IQ capture per scanner per interval |
| `TRACK_RETAIN` | 168h | signals unseen for longer are no longer matched against (they stay in the database) |
| `OBSERVATION_INTERVAL` | 60s | minimum time between stored observations of one signal |
| `RETENTION_DAYS` | 14 | observations and sweep summaries older than this are purged (signals are kept) |
| `EVENTS_RETENTION_DAYS` | 90 | Labs events older than this are dropped (entities are kept) |
| `WEB_ROOT` (labs), `WEB_DIR` (observatory, aircraft, vessels) | `.`, `tools/<tool>/web` | where the pages are |
| `LIVE_WINDOW` | 1h | how recently a signal must have been seen to be streamed to the UI |
| `LABS_TOKEN` (labs, every tool, the agent) | — | the station's token, at least 32 characters. Labs and the tools send it to each other and the Observatory's agents send it to Labs. Nothing starts without it (`setup.sh` makes it) |

