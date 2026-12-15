# Third-party notices

Diphy Labs is free software under the GNU Affero General Public License, version 3 or (at your option) any later version ([LICENSE](LICENSE), AGPL-3.0-or-later). Its container images also hold programs, libraries, fonts and data by others. Each keeps its own license, listed here.

In every image this file and Labs' license are in `/usr/share/doc/diphy/`. Images with a Labs binary also have the license of each Go module compiled into it there, under `go-modules/`. Every program built in the [Dockerfile](Dockerfile) has its license text in `/usr/share/doc/<program>/`. Debian's packages have their copyright files in `/usr/share/doc/<package>/copyright`, as Debian ships them.

**Source code.** Each GitHub release (a `v*` tag) has the source of every GPL and AGPL program the images hold attached to it, at the exact version listed below. The source of Labs itself is this repository at the release's tag. Debian's packages are built from the sources at [sources.debian.org](https://sources.debian.org/) and [snapshot.debian.org](https://snapshot.debian.org/), at the versions each image lists in `/var/lib/dpkg/status`.

## Programs built for the images

| Program | Version | License | Images | Source |
|---|---|---|---|---|
| rtl-sdr-blog (librtlsdr) | commit `81c394da3c97542734d16899d8b34c2fb62d76ba` | GPL-2.0-or-later | radios | [rtlsdrblog/rtl-sdr-blog](https://github.com/rtlsdrblog/rtl-sdr-blog) |
| dump1090-fa, with its aircraft database | v11.1 | GPL-2.0-or-later | aircraft | [flightaware/dump1090](https://github.com/flightaware/dump1090) |
| AIS-catcher | v0.70 | GPL-3.0-or-later | vessels | [jvde-github/AIS-catcher](https://github.com/jvde-github/AIS-catcher) |
| rtl_433 | 25.12 | GPL-2.0-or-later | sensors | [merbanan/rtl_433](https://github.com/merbanan/rtl_433) |
| SoapyRemote, with [radios/soapyremote-client-gone.patch](radios/soapyremote-client-gone.patch) | soapy-remote-0.5.3 | BSL-1.0 | aircraft, vessels, sensors, radios | [pothosware/SoapyRemote](https://github.com/pothosware/SoapyRemote) |
| gosu | 1.20 | Apache-2.0 | db | [tianon/gosu](https://github.com/tianon/gosu) |
| TimescaleDB, the Apache-2.0 part only (no `timescaledb-tsl`) | 2.32.3 | Apache-2.0 | db | [timescale/timescaledb](https://github.com/timescale/timescaledb) |

## Base images and packages

| Software | Version | License | Images | Source |
|---|---|---|---|---|
| Debian | trixie (slim) | each package its own (`/usr/share/doc/*/copyright`) | all but db | [debian.org](https://www.debian.org/) |
| SatDump (Debian's package) | Debian's | GPL-3.0-only | satellites | [sources.debian.org/src/satdump](https://sources.debian.org/src/satdump/) |
| SoapySDR, its RTL-SDR, HackRF and remote modules, HackRF tools, NumPy, Astropy (Debian's packages) | Debian's | their own (Boost, MIT, GPL-2.0, BSD-3-Clause) | radios, and the tools that use them | [sources.debian.org](https://sources.debian.org/) |
| PostgreSQL, on Alpine Linux (the official `postgres` image) | 17.12, Alpine 3.24 | PostgreSQL License; Alpine's packages their own | db | [postgresql.org](https://www.postgresql.org/), [docker-library/postgres](https://github.com/docker-library/postgres) |
| OpenWebRX+ (the `slechev/openwebrxplus` image) | 1.2.133 | AGPL-3.0; the decoders inside it their own | receiver | [luarvique/openwebrx](https://github.com/luarvique/openwebrx) |

## Libraries and fonts in the pages

| Software | Version | License | Where |
|---|---|---|---|
| MapLibre GL JS | 5.24.0 | BSD-3-Clause | `tools/aircraft/web/vendor/maplibre/` (Aircraft, Vessels, Drones, Satellites) |
| leaflet-maplibre-gl | | ISC | the same |
| Leaflet | 1.9.4 | BSD-2-Clause | `tools/aircraft/web/vendor/leaflet/` |
| PMTiles | 4.5.0 | BSD-3-Clause | `tools/aircraft/web/vendor/pmtiles/` |
| Protomaps basemaps (the map's style) | 5.7.2 | BSD-3-Clause | labs, `/usr/share/doc/protomaps-basemaps/` |
| Noto Sans (the map's labels, from protomaps/basemaps-assets) | | OFL-1.1 | labs, `/app/map/fonts/OFL.txt` |
| Red Hat Display and Red Hat Text | | OFL-1.1 | every page, `ui/fonts/OFL.txt` |
| esptool-js | 0.6.1 | Apache-2.0 | relay |

The license text of each sits next to it, as listed.

## Go modules compiled into Labs' binaries

Go's standard library (BSD-3-Clause) and:

| Module | License |
|---|---|
| github.com/godbus/dbus/v5 | BSD-2-Clause |
| github.com/gorilla/websocket | BSD-2-Clause |
| github.com/jackc/pgpassfile, pgservicefile, pgx/v5, puddle/v2 | MIT |
| github.com/jinzhu/inflection, now | MIT |
| golang.org/x/sync, golang.org/x/text | BSD-3-Clause |
| gopkg.in/yaml.v3 | MIT and Apache-2.0 |
| gorm.io/gorm, gorm.io/driver/postgres | MIT |
| tinygo.org/x/bluetooth | BSD-3-Clause |

The images build this list from go.mod and fail on a module without a license file, so their `go-modules/` directory is always complete. This table is a summary of it.

## Data

| Data | License | Where |
|---|---|---|
| Map data © [OpenStreetMap](https://www.openstreetmap.org/copyright) contributors, in Protomaps' build | ODbL-1.0 | labs (`/app/map/`), credited on every map |
| Airlines, from Virtual Radar Server's [standing-data](https://github.com/vradarserver/standing-data) | CC0-1.0 | aircraft |
| Orbital elements from [CelesTrak](https://celestrak.org/), fetched while the image is built | CelesTrak's terms | satellites |

## Not in the images

These are downloaded by the station itself, from their publisher, for its own use. Diphy does not pass them on.

- **fr24feed**, Flightradar24's feeder (closed source). The Flight trackers connector downloads it from Flightradar24 when the operator turns Flightradar24 on, and keeps its license texts next to it (`/var/lib/fr24feed/fr24feed-<version>/licences/`).
- **ICAO's aircraft type designators** (Doc 8643). Aircraft fetches them from ICAO for full type names (`AIRCRAFT_TYPES`).

## Relay firmware (not published)

The Relay image (a trial, not published) also holds firmware for its displays (`firmware/relay`), built with the Arduino core for the ESP32 (LGPL-2.1-or-later), ESP-IDF (Apache-2.0), NimBLE-Arduino 2.5.1 (Apache-2.0) and ArduinoJson 7.3.2 (MIT). Their license texts are not yet copied into that image; that is needed before it is published.
