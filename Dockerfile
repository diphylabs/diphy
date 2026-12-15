# syntax=docker/dockerfile:1
#
# One Dockerfile, seventeen images (docker compose builds each by target):
#   db           the database: PostgreSQL 17 with TimescaleDB, one release of it
#   labs         Diphy Labs: shell, tool registry, radio hosts and assignments, events
#   observatory  the Observatory tool: sweeps, detection, identification, its page
#   aircraft     the Aircraft tool: dump1090-fa on its radios, live map, flight history
#   vessels      the Vessels tool: AIS-catcher on its radios, live map, passage history
#   sensors      the Sensors tool: rtl_433 on its radios, ISM devices and their readings
#   exposure     the Exposure tool: cellular field estimate from the Observatory's sweeps, against the limits
#   science      the Science tool: hydrogen line, meteor echoes and carrier Doppler, measured by diphy-soapy
#   drones       the Drones tool: Bluetooth LE Remote ID received by diphy-soapy, drones and pilots on a map
#   satellites   the Satellites tool: passes predicted, recorded by diphy-soapy, decoded by SatDump
#   wildlife     the Wildlife tool: pulses of animal radio tags found by diphy-soapy, Motus tags and collars
#   relay        the Relay: status, activity and alerts sent over Bluetooth LE to ESP32 displays (firmware/relay)
#   flight-feeds the Flight trackers connector: Aircraft's messages forwarded to Flightradar24 with fr24feed,
#                which the station downloads from Flightradar24 itself (its license allows no passing on)
#   ship-feeds   the Vessel trackers connector: Vessels' AIS sentences sent to MarineTraffic, VesselFinder and AISHub
#   assistant    the Assistant connector: answers from the Handbook and Labs, commands, a model server's analysis
#   receiver     the Receiver: OpenWebRX+ as receiver and decoder engine, behind its own Labs page
#   radios       a radio host: SoapySDRServer with RTL-SDR, HackRF and simulator modules
#                (only this one touches USB; tools reach radios over SoapyRemote)
#
# Each image carries the license texts of what it holds under /usr/share/doc: Labs' own and
# THIRD_PARTY_NOTICES.md in /usr/share/doc/diphy, with the licenses of the Go modules compiled into
# the binaries; each program built here in /usr/share/doc/<program>; Debian's packages their
# copyright files, as Debian ships them. A v* tag attaches the source of the GPL and AGPL programs,
# at the refs below, to its GitHub release (.github/scripts/release-sources.sh).

# ---- Labs' license and the notices for what it ships (in every image, at /usr/share/doc/diphy)
FROM scratch AS notices
COPY LICENSE THIRD_PARTY_NOTICES.md /

# ---- the database: PostgreSQL 17 with TimescaleDB 2.32.3 alone. Timescale's own image carries every
#      TimescaleDB release since 2.x for upgrades (about 1.3 GB) and some 90 extensions Labs does not
#      use. This takes the one release, the very files, onto the Postgres and Alpine that image is
#      built on, so a database made by either opens in the other. A newer TimescaleDB means new tags
#      on both lines; the update scripts from older releases come along, the downgrade ones do not.
#      Only TimescaleDB's Apache-2.0 part is taken, not timescaledb-tsl (the Timescale License, which
#      is not open source), so the database runs with timescaledb.license=apache: hypertables and
#      drop_chunks, which Labs uses to keep its tables to their retention (internal/core/db).
FROM timescale/timescaledb:2.32.3-pg17 AS timescaledb
# gosu, which the Postgres entrypoint uses to drop root, comes built with an old Go and a user
# parser open to a crafted /etc/passwd. This builds the same release with the Go Labs is built with.
FROM --platform=$BUILDPLATFORM golang:1.27 AS gosu
ARG TARGETOS TARGETARCH GOSU_REF=1.20
RUN git clone --depth 1 --branch "${GOSU_REF}" https://github.com/tianon/gosu /src \
    && cd /src && CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/gosu . \
    && mkdir -p /out/doc/gosu && cp LICENSE /out/doc/gosu/ \
    && GOOS=$TARGETOS GOARCH=$TARGETARCH go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . \
         | sort -u | while read -r mod dir; do \
             mkdir -p "/out/doc/gosu/go-modules/$mod" && find "$dir" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
               -exec cp {} "/out/doc/gosu/go-modules/$mod/" \; ; \
             [ -n "$(ls -A "/out/doc/gosu/go-modules/$mod")" ] || { echo "no license file in Go module $mod" >&2; exit 1; }; \
           done \
    && mkdir -p /out/doc/gosu/go-modules/go && cp "$(go env GOROOT)/LICENSE" /out/doc/gosu/go-modules/go/
FROM postgres:17.12-alpine3.24 AS db
# Alpine's security updates, which the published image lags behind (BASE_DATE as for runtime below)
ARG BASE_DATE=unset
RUN apk upgrade --no-cache && echo "base: Alpine updates ($BASE_DATE)"
COPY --from=gosu /out/gosu /usr/local/bin/gosu
COPY --from=timescaledb /usr/local/lib/postgresql/timescaledb.so /usr/local/lib/postgresql/timescaledb-2.32.3.so \
     /usr/local/lib/postgresql/
COPY --from=timescaledb /usr/local/share/postgresql/extension/timescaledb.control \
     /usr/local/share/postgresql/extension/timescaledb--*2.32.3.sql /usr/local/share/postgresql/extension/
# New databases get the settings too (docker-compose.yml also passes them, for databases made before).
RUN printf "\nshared_preload_libraries = 'timescaledb'\ntimescaledb.license = 'apache'\n" \
        >> /usr/local/share/postgresql/postgresql.conf.sample
ADD --checksum=sha256:0d542e0c8804e39aa7f37eb00da5a762149dc682d7829451287e11b938e94594 \
    https://raw.githubusercontent.com/timescale/timescaledb/2.32.3/LICENSE-APACHE /usr/share/doc/timescaledb/LICENSE-APACHE
ADD --checksum=sha256:662ab6f419fbb458ca8802ad8fc8da7b2a79d850f4d0b5194dab78accb581e04 \
    https://raw.githubusercontent.com/timescale/timescaledb/2.32.3/NOTICE /usr/share/doc/timescaledb/NOTICE
COPY --from=gosu /out/doc/ /usr/share/doc/
COPY --from=notices / /usr/share/doc/diphy/

# ---- rtl-sdr-blog driver (supports RTL-SDR Blog V4 / R828D as well as V3 and generic dongles).
#      A commit, not a tag: master is well ahead of the last tag (v1.3.6). The release's source
#      archive is made from this very commit.
FROM debian:trixie-slim AS rtlsdr
ARG RTLSDR_REF=81c394da3c97542734d16899d8b34c2fb62d76ba
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates git build-essential cmake pkg-config libusb-1.0-0-dev \
    && rm -rf /var/lib/apt/lists/*
RUN git init -q /src && git -C /src fetch -q --depth 1 https://github.com/rtlsdrblog/rtl-sdr-blog "${RTLSDR_REF}" \
    && git -C /src checkout -q FETCH_HEAD \
    && cmake -S /src -B /src/build -DCMAKE_BUILD_TYPE=Release -DINSTALL_UDEV_RULES=OFF -DDETACH_KERNEL_DRIVER=ON \
    && cmake --build /src/build -j"$(nproc)" \
    && DESTDIR=/out cmake --install /src/build \
    && mkdir -p /out/usr/local/share/doc/rtl-sdr-blog && cp /src/COPYING /out/usr/local/share/doc/rtl-sdr-blog/

# ---- simulated Soapy radio (three devices, sim-a, sim-b and sim-c) for trying Labs without hardware
FROM debian:trixie-slim AS simdevice
RUN apt-get update && apt-get install -y --no-install-recommends build-essential cmake libsoapysdr-dev \
    && rm -rf /var/lib/apt/lists/*
COPY radios/simdevice/ /src/
RUN cmake -S /src -B /build -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=/usr \
    && cmake --build /build -j"$(nproc)" && DESTDIR=/out cmake --install /build

# ---- SoapySDRServer, built here because:
#  - Debian's build exits when no Avahi (mDNS) daemon runs, which is always the case in a container;
#  - radios/soapyremote-client-gone.patch: without it, a client that dies mid-stream (crash, docker kill)
#    leaves the server spinning on the closed socket, and it stops answering everyone.
FROM debian:trixie-slim AS soapyremote
ARG SOAPYREMOTE_REF=soapy-remote-0.5.3
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git build-essential cmake libsoapysdr-dev \
    && rm -rf /var/lib/apt/lists/*
COPY radios/soapyremote-client-gone.patch /tmp/
RUN git clone --depth 1 --branch "${SOAPYREMOTE_REF}" https://github.com/pothosware/SoapyRemote /src \
    && git -C /src apply /tmp/soapyremote-client-gone.patch \
    && cmake -S /src -B /build -DCMAKE_BUILD_TYPE=Release -DCMAKE_INSTALL_PREFIX=/usr -DENABLE_AVAHI=OFF \
    && cmake --build /build -j"$(nproc)" && DESTDIR=/out cmake --install /build \
    && mkdir -p /out/usr/share/doc/soapyremote \
    && cp /src/LICENSE_1_0.txt /tmp/soapyremote-client-gone.patch /out/usr/share/doc/soapyremote/

# ---- dump1090-fa with SoapySDR input only (radios are reached over SoapyRemote),
#      and the aircraft database (registration and type by ICAO address) that ships with it
FROM debian:trixie-slim AS dump1090
ARG DUMP1090_REF=v11.1
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates git build-essential pkg-config libsoapysdr-dev libncurses-dev \
    && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "${DUMP1090_REF}" https://github.com/flightaware/dump1090 /src \
    && make -C /src -j"$(nproc)" RTLSDR=no BLADERF=no HACKRF=no LIMESDR=no SOAPYSDR=yes \
        DUMP1090_VERSION="${DUMP1090_REF}" dump1090 \
    && mkdir -p /out/doc && cp /src/dump1090 /out/dump1090-fa && cp -r /src/public_html/db /out/acdb \
    && cp /src/COPYING /src/LICENSE /out/doc/

# ---- what the aircraft database lacks, fetched while the image is built (the server may have no
#      internet), needing no account or key: Virtual Radar Server's airline list (CC0) for the operator
#      behind a callsign. An offline build leaves it out, and Aircraft shows no operators. ICAO's type
#      designators (Doc 8643), for full type names, are not shipped: the station fetches them itself.
FROM debian:trixie-slim AS aircraft-data
ARG AIRCRAFT_DATA_DATE=unset
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget && rm -rf /var/lib/apt/lists/*
RUN mkdir -p /out \
    && { wget -q -T 30 -O /tmp/airlines.csv \
             https://raw.githubusercontent.com/vradarserver/standing-data/main/airlines/schema-01/airlines.csv \
         && mv /tmp/airlines.csv /out/airlines.csv || true; } \
    && echo "aircraft data: airlines $(cat /out/airlines.csv 2>/dev/null | wc -l) ($AIRCRAFT_DATA_DATE)"

# ---- AIS-catcher with SoapySDR input only (radios are reached over SoapyRemote); no web
#      viewer, databases or other outputs: the Vessels tool reads its JSON on stdout
FROM debian:trixie-slim AS aiscatcher
ARG AISCATCHER_REF=v0.70
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates git build-essential cmake pkg-config libsoapysdr-dev \
    && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "${AISCATCHER_REF}" https://github.com/jvde-github/AIS-catcher /src \
    && cmake -S /src -B /build -DCMAKE_BUILD_TYPE=Release -DSOAPYSDR=ON \
        -DRTLSDR=OFF -DAIRSPY=OFF -DAIRSPYHF=OFF -DSDRPLAY=OFF -DHACKRF=OFF -DHYDRASDR=OFF -DZMQ=OFF \
        -DSOXR=OFF -DSAMPLERATE=OFF -DZLIB=OFF -DPSQL=OFF -DSQLITE=OFF -DOPENSSL=OFF -DNMEA2000=OFF -DWEBVIEWER=OFF \
    && cmake --build /build -j"$(nproc)" \
    && mkdir -p /out/doc && cp /build/AIS-catcher /out/AIS-catcher && cp /src/LICENSE /out/doc/

# ---- rtl_433 with SoapySDR input only (radios are reached over SoapyRemote, so any radio
#      with a SoapySDR module works, not only RTL-SDRs); the Sensors tool reads its JSON on stdout
FROM debian:trixie-slim AS rtl433
ARG RTL433_REF=25.12
RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates git build-essential cmake pkg-config libsoapysdr-dev \
    && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "${RTL433_REF}" https://github.com/merbanan/rtl_433 /src \
    && cmake -S /src -B /build -DCMAKE_BUILD_TYPE=Release -DENABLE_SOAPYSDR=ON -DENABLE_RTLSDR=OFF -DENABLE_OPENSSL=OFF \
        -DBUILD_TESTING=OFF \
    && cmake --build /build -j"$(nproc)" \
    && mkdir -p /out/doc && cp /build/src/rtl_433 /out/rtl_433 && cp /src/COPYING /out/doc/

# ---- Go modules, downloaded once and shared by every image with Go in it
FROM --platform=$BUILDPLATFORM golang:1.27 AS gomod
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

# ---- Go binaries (cross-compiled on the build machine for the target architecture).
#      BINS names the binaries to build: "all" (the default, as docker compose builds) or a
#      space-separated list of the names below. CI builds them all once, in one build of every
#      image, and each image copies its own.
FROM gomod AS build
ARG TARGETOS TARGETARCH VERSION=dev BINS=all
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY tools/ ./tools/
RUN set -e; \
    known="diphy:diphy observatory:observatory aircraft:aircraft vessels:vessels sensors:sensors \
           receiver:receiver exposure:exposure science:science drones:drones satellites:satellites \
           wildlife:wildlife relay:relay flight-feeds:flightfeeds ship-feeds:shipfeeds assistant:assistant"; \
    built=0; \
    for entry in $known; do \
        name=${entry%%:*} dir=${entry#*:}; \
        case " $BINS " in *" all "*|*" $name "*) ;; *) continue ;; esac; \
        flags="-s -w"; \
        case $name in diphy|observatory) flags="$flags -X main.version=${VERSION}" ;; esac; \
        CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="$flags" -o /out/$name ./cmd/$dir; \
        built=$((built + 1)); \
    done; \
    [ "$built" -gt 0 ] || { echo "BINS=$BINS names no known binary" >&2; exit 1; }

# ---- the same, with the license of every Go module compiled into Labs' binaries and of Go itself
#      (in every image with one of them). The build fails on a module without a license file.
FROM build AS licenses
ARG TARGETOS TARGETARCH
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/... \
         | sort -u | while read -r mod dir; do \
             mkdir -p "/licenses/go-modules/$mod" && find "$dir" -maxdepth 1 -type f \( -iname 'licen[cs]e*' -o -iname 'copying*' -o -iname 'notice*' \) \
               -exec cp {} "/licenses/go-modules/$mod/" \; ; \
             [ -n "$(ls -A "/licenses/go-modules/$mod")" ] || { echo "no license file in Go module $mod" >&2; exit 1; }; \
           done \
    && mkdir -p /licenses/go-modules/go && cp "$(go env GOROOT)/LICENSE" /licenses/go-modules/go/
COPY --from=notices / /licenses/

# ---- SoapySDR client runtime: SoapyRemote + the diphy-soapy helper (find / sweep / capture / fm)
# ---- the base of every Debian image that is shipped: trixie-slim with Debian's security updates,
#      which the published slim image lags behind. The layer is cached, so BASE_DATE=$(date +%F)
#      docker compose build fetches newer updates (CI passes the day). Build stages stay on plain
#      trixie-slim: nothing of theirs is shipped but what they compile.
FROM debian:trixie-slim AS runtime
ARG BASE_DATE=unset
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get upgrade -y \
    && rm -rf /var/lib/apt/lists/* && echo "base: Debian updates ($BASE_DATE)"

FROM runtime AS soapy-client
RUN apt-get update && apt-get install -y --no-install-recommends \
        python3-soapysdr python3-numpy soapysdr0.8-module-remote ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY radios/diphy-soapy /usr/local/bin/diphy-soapy
WORKDIR /app

# ---- the base map, fetched while the image is built (the server may have no internet): a world map
#      to zoom 6 from Protomaps' daily OpenStreetMap build (about 45 MB), a default region with street
#      detail (Oost-Vlaanderen to zoom 13, about 41 MB), its style, fonts and icons. Labs serves it at
#      /map/ to the map tools; more regions can be put in ./maps (docs/tools.md, Maps). The map files are
#      never in the repository, only in the image. MAP_DATE=$(date +%F) docker compose build labs
#      fetches fresh ones; an offline build leaves them out. MAP_REGION="" builds without a region,
#      and MAP_REGION, MAP_REGION_BBOX (west,south,east,north) and MAP_REGION_MAXZOOM pick another.
#      Runs on the build machine: what it makes is the same on any.
FROM --platform=$BUILDPLATFORM protomaps/go-pmtiles:v1.31.2 AS pmtiles
FROM --platform=$BUILDPLATFORM node:26-slim AS basemap
ARG PROTOMAPS_BASEMAPS=5.7.2 BASEMAPS_ASSETS=028c18f713baecad011301ff7a69acc39bcc2ae7
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget && rm -rf /var/lib/apt/lists/*
COPY --from=pmtiles /go-pmtiles /usr/local/bin/pmtiles
WORKDIR /build
# The style's layers (OpenStreetMap's data in Protomaps' schema, the light flavour, English names);
# Labs puts them in one style with the world map and each region as sources.
# Its npm package has no license file: the text from its repository (BSD-3-Clause, as package.json says).
ADD --checksum=sha256:74f975cfedd168098c43b5cfd6e587e40604684c4ffcec3e90d24b3b09c061b0 \
    https://raw.githubusercontent.com/protomaps/basemaps/f7bcb4869434030ba23271f43e9dbcf6bfc5d63f/LICENSE.md \
    /doc/protomaps-basemaps/LICENSE.md
RUN npm install --silent "@protomaps/basemaps@${PROTOMAPS_BASEMAPS}" \
    && mkdir -p /out && node --input-type=module -e 'import { layers, namedFlavor } from "@protomaps/basemaps"; \
        process.stdout.write(JSON.stringify(layers("protomaps", namedFlavor("light"), { lang: "en" })))' > /out/layers.json
RUN wget -q -O - "https://github.com/protomaps/basemaps-assets/archive/${BASEMAPS_ASSETS}.tar.gz" | tar xz \
    && mkdir -p /out/fonts /out/sprites /doc/protomaps-basemaps-assets && cp -r basemaps-assets-*/fonts/* /out/fonts/ \
    && cp basemaps-assets-*/README.md basemaps-assets-*/fonts/OFL.txt /doc/protomaps-basemaps-assets/ \
    && cp basemaps-assets-*/sprites/v4/light* /out/sprites/
ARG MAP_DATE=unset MAP_WORLD_MAXZOOM=6
ARG MAP_REGION=oost-vlaanderen MAP_REGION_BBOX=3.33,50.71,4.33,51.38 MAP_REGION_MAXZOOM=13
RUN build=$(wget -q -T 20 -O - https://build-metadata.protomaps.dev/builds.json | grep -o '[0-9]\{8\}\.pmtiles' | sort | tail -1) \
    && pmtiles extract "https://build.protomaps.com/$build" /out/world.pmtiles --maxzoom="$MAP_WORLD_MAXZOOM" \
    && echo "map: world to zoom $MAP_WORLD_MAXZOOM from $build ($MAP_DATE)" \
    || { rm -f /out/world.pmtiles; echo "map: no world map, the build had no internet ($MAP_DATE)"; }
RUN mkdir -p /out/builtin && [ -z "$MAP_REGION" ] && echo "map: no built-in region" || { \
      build=$(wget -q -T 20 -O - https://build-metadata.protomaps.dev/builds.json | grep -o '[0-9]\{8\}\.pmtiles' | sort | tail -1) \
      && pmtiles extract "https://build.protomaps.com/$build" "/out/builtin/$MAP_REGION.pmtiles" \
           --bbox="$MAP_REGION_BBOX" --maxzoom="$MAP_REGION_MAXZOOM" \
      && echo "map: $MAP_REGION ($MAP_REGION_BBOX) to zoom $MAP_REGION_MAXZOOM from $build ($MAP_DATE)" \
      || { rm -f "/out/builtin/$MAP_REGION.pmtiles"; echo "map: no $MAP_REGION, the build had no internet ($MAP_DATE)"; }; }

# ---- Diphy Labs
FROM soapy-client AS labs
COPY --from=build /out/diphy /usr/local/bin/diphy
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY shell/ /app/shell/
COPY ui/ /app/ui/
COPY --from=basemap /out/ /app/map/
COPY --from=basemap /doc/ /usr/share/doc/
ENV HTTP_ADDR=:8080 WEB_ROOT=/app
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/labs/health >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/diphy"]

# ---- the Observatory tool
FROM soapy-client AS observatory
COPY --from=build /out/observatory /usr/local/bin/observatory
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/observatory/web/ /app/web/
COPY ui/ /app/web/ui/
COPY config/ /app/config/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web SCANNERS_FILE=/app/config/scanners.yaml
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/health >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/observatory"]

# ---- the Aircraft tool
FROM runtime AS aircraft
RUN apt-get update && apt-get install -y --no-install-recommends \
        libsoapysdr0.8 libncurses6 ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
# SoapyRemote's client module from the 0.5.3 build, not Debian's 0.5.2: dump1090 reads CS16,
# and 0.5.2 widens the radios' CS8 samples without scaling them (48 dB too weak).
COPY --from=soapyremote /out/usr/lib/ /usr/lib/
COPY --from=soapyremote /out/usr/share/doc/ /usr/share/doc/
COPY --from=dump1090 /out/dump1090-fa /usr/local/bin/dump1090-fa
COPY --from=dump1090 /out/doc/ /usr/share/doc/dump1090-fa/
COPY --from=dump1090 /out/acdb/ /app/acdb/
COPY --from=aircraft-data /out/ /app/acdb/
COPY --from=build /out/aircraft /usr/local/bin/aircraft
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/aircraft/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web AIRCRAFT_DB=/app/acdb DUMP1090=/usr/local/bin/dump1090-fa \
    AIRCRAFT_TYPES=/var/lib/diphy-aircraft/doc8643.json
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/aircraft"]

# ---- the Vessels tool
FROM runtime AS vessels
RUN apt-get update && apt-get install -y --no-install-recommends \
        libsoapysdr0.8 ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
# SoapyRemote's client module from the 0.5.3 build, as for Aircraft.
COPY --from=soapyremote /out/usr/lib/ /usr/lib/
COPY --from=soapyremote /out/usr/share/doc/ /usr/share/doc/
COPY --from=aiscatcher /out/AIS-catcher /usr/local/bin/AIS-catcher
COPY --from=aiscatcher /out/doc/ /usr/share/doc/ais-catcher/
COPY --from=build /out/vessels /usr/local/bin/vessels
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/vessels/web/ /app/web/
# The map: the same MapLibre GL and Leaflet as the Aircraft tool.
COPY tools/aircraft/web/vendor/ /app/web/vendor/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web AIS_CATCHER=/usr/local/bin/AIS-catcher
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/vessels"]

# ---- the Sensors tool
FROM runtime AS sensors
RUN apt-get update && apt-get install -y --no-install-recommends \
        libsoapysdr0.8 ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
# SoapyRemote's client module from the 0.5.3 build, as for Aircraft: rtl_433 reads CS16 too.
COPY --from=soapyremote /out/usr/lib/ /usr/lib/
COPY --from=soapyremote /out/usr/share/doc/ /usr/share/doc/
COPY --from=rtl433 /out/rtl_433 /usr/local/bin/rtl_433
COPY --from=rtl433 /out/doc/ /usr/share/doc/rtl_433/
COPY --from=build /out/sensors /usr/local/bin/sensors
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/sensors/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web RTL_433=/usr/local/bin/rtl_433
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/sensors"]

# ---- the Exposure tool: no radio of its own; it reads the Observatory's sweeps (through Labs)
FROM runtime AS exposure
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/exposure /usr/local/bin/exposure
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/exposure/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/settings >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/exposure"]

# ---- the displays' firmware (firmware/relay), for the three Seeed XIAO ESP32 boards, built on the
#      build machine's own architecture (the images are the same either way); parts.py collects each
#      board's parts and where they go, for the Relay's page to write them over USB
FROM --platform=$BUILDPLATFORM python:3.15-slim AS relay-firmware
RUN apt-get update && apt-get install -y --no-install-recommends git && rm -rf /var/lib/apt/lists/* \
    && pip install --no-cache-dir platformio==6.2.0
COPY firmware/relay/ /fw/
RUN cd /fw && RELAY_DIST=/out pio run -e xiao_esp32s3 -e xiao_esp32c3 -e xiao_esp32c6

# ---- esptool-js (Apache-2.0), which writes the firmware from the browser: its one-file bundle
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS esptool-js
ADD --checksum=sha256:55f8ba42667bcf913d5f58a62cb0b19dda498e7a8bc280878f9e9aa39f08fae4 \
    https://registry.npmjs.org/esptool-js/-/esptool-js-0.6.1.tgz /tmp/esptool-js.tgz
RUN mkdir -p /out && tar xzf /tmp/esptool-js.tgz -C /tmp \
    && cp /tmp/package/bundle.js /out/esptool.js && cp /tmp/package/LICENSE /out/esptool-LICENSE

# ---- the Relay: reads Labs, writes to its displays over Bluetooth LE through the host's BlueZ
#      (the container gets the host's D-Bus system socket; see docker-compose.yml). No radio.
FROM runtime AS relay
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/relay /usr/local/bin/relay
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/relay/web/ /app/web/
COPY ui/ /app/web/ui/
COPY --from=esptool-js /out/ /app/web/vendor/
COPY --from=relay-firmware /out/ /app/firmware/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web FIRMWARE_DIR=/app/firmware
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/state >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/relay"]

# ---- the Flight trackers connector: no radio. It reads Aircraft's Beast stream and runs fr24feed
#      on it, once the operator turns Flightradar24 on in its page with the station's sharing key.
#      fr24feed (closed source, amd64 and arm64) is not in the image: its license lets a station use
#      it, not anyone pass it on. The connector downloads it from Flightradar24 into FR24_DIR then
#      (tools/flightfeeds/fr24/install.go), checked against the SHA-256 Flightradar24's index gives.
FROM runtime AS flight-feeds
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/flight-feeds /usr/local/bin/flight-feeds
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/flightfeeds/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web FR24_DIR=/var/lib/fr24feed
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/settings >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/flight-feeds"]

# ---- the Vessel trackers connector: no radio. It reads Vessels' AIS sentences and sends them over UDP
#      to the vessel trackers the operator turns on in its page. No program of the trackers is needed.
FROM runtime AS ship-feeds
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/ship-feeds /usr/local/bin/ship-feeds
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/shipfeeds/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/settings >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/ship-feeds"]

# ---- the Assistant connector: no radio. It answers from the Handbook and Labs with no language model; a model
#      server the station reaches (Ollama, LM Studio, llama.cpp, vLLM) can add its analysis. Nothing runs a model here.
FROM runtime AS assistant
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/assistant /usr/local/bin/assistant
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/assistant/web/ /app/web/
COPY ui/ /app/web/ui/
WORKDIR /app
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/settings >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/assistant"]

# ---- the Science tool: diphy-soapy (in soapy-client) measures on its radios; astropy (Debian's)
#      turns the hydrogen line's pointing into sky coordinates and velocities against the local
#      standard of rest. It never downloads anything (the server may be offline).
FROM soapy-client AS science
RUN apt-get update && apt-get install -y --no-install-recommends python3-astropy \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/science /usr/local/bin/science
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/science/web/ /app/web/
COPY ui/ /app/web/ui/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web DIPHY_SOAPY=/usr/local/bin/diphy-soapy
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/science"]

# ---- the Drones tool: diphy-soapy (in soapy-client) receives Bluetooth LE advertising over
#      SoapySDR and prints the Remote ID packets; the tool decodes them (ASTM F3411).
FROM soapy-client AS drones
COPY --from=build /out/drones /usr/local/bin/drones
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/drones/web/ /app/web/
# The map: the same MapLibre GL and Leaflet as the Aircraft tool.
COPY tools/aircraft/web/vendor/ /app/web/vendor/
COPY ui/ /app/web/ui/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web DIPHY_SOAPY=/usr/local/bin/diphy-soapy
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/drones"]

# ---- the Wildlife tool: diphy-soapy (in soapy-client) finds the pulses of animal radio tags over
#      SoapySDR; the tool works out which tag each came from (Motus coded tags, collar beacons).
FROM soapy-client AS wildlife
COPY --from=build /out/wildlife /usr/local/bin/wildlife
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/wildlife/web/ /app/web/
COPY ui/ /app/web/ui/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web DIPHY_SOAPY=/usr/local/bin/diphy-soapy
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/wildlife"]

# ---- orbital elements, fetched while the image is built (the server may have no internet): the
#      Satellites tool starts from these until it gets newer ones. An offline build leaves the file empty.
FROM debian:trixie-slim AS elements
ARG ELEMENTS_DATE=unset
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates wget && rm -rf /var/lib/apt/lists/*
RUN mkdir -p /out && touch /out/elements.tle && for g in weather amateur stations; do \
        wget -q -T 20 -O - "https://celestrak.org/NORAD/elements/gp.php?GROUP=$g&FORMAT=tle" >> /out/elements.tle || true; \
    done; echo "elements: $(grep -c '^1 ' /out/elements.tle) sets ($ELEMENTS_DATE)"

# ---- the Satellites tool: diphy-soapy (in soapy-client) records each pass over SoapySDR, the Doppler
#      shift taken out; SatDump (Debian's) decodes the weather satellites' pictures. Neither fetches anything.
FROM soapy-client AS satellites
RUN apt-get update && apt-get install -y --no-install-recommends satdump \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/satellites /usr/local/bin/satellites
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY --from=elements /out/elements.tle /app/elements.tle
COPY tools/satellites/web/ /app/web/
# The map: the same MapLibre GL and Leaflet as the Aircraft tool.
COPY tools/aircraft/web/vendor/ /app/web/vendor/
COPY ui/ /app/web/ui/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web DIPHY_SOAPY=/usr/local/bin/diphy-soapy SATDUMP=/usr/bin/satdump \
    SATELLITES_DIR=/var/lib/diphy-satellites SATELLITES_BUNDLED_TLE=/app/elements.tle
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/satellites"]

# ---- Receiver: the OpenWebRX+ image (receiver, demodulators, decoders), run by the tool, which
#      writes its settings from the Labs assignment and serves its own page; OpenWebRX+'s
#      web pages are not reachable (only its receiver WebSocket, through the tool's bridge).
#      Its Debian lags behind security updates (ImageMagick, apt), so they are taken here.
FROM slechev/openwebrxplus:1.2.133 AS receiver
RUN apt-get update && apt-get upgrade -y --no-install-recommends \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/receiver /usr/local/bin/receiver
COPY --from=licenses /licenses/ /usr/share/doc/diphy/
COPY tools/receiver/web/ /app/web/
COPY ui/ /app/web/ui/
ENV HTTP_ADDR=:8080 WEB_DIR=/app/web
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=5s --start-period=40s \
    CMD wget -qO- --header="Authorization: Bearer $LABS_TOKEN" http://127.0.0.1:8080/api/radios >/dev/null || exit 1
ENTRYPOINT ["/usr/local/bin/receiver"]

# ---- radio host: SoapySDRServer (Linux with USB radios; on macOS run SoapySDRServer natively)
FROM runtime AS radios
RUN apt-get update && apt-get install -y --no-install-recommends \
        soapysdr-tools soapysdr0.8-module-rtlsdr soapysdr0.8-module-hackrf \
        hackrf libusb-1.0-0 ca-certificates \
    && rm -rf /var/lib/apt/lists/*
# rtl-sdr-blog's librtlsdr goes first (Debian's multiarch copy would win otherwise),
# so SoapyRTLSDR drives RTL-SDR Blog V4 dongles too.
COPY --from=rtlsdr /out/usr/local/ /usr/local/
COPY --from=soapyremote /out/usr/bin/SoapySDRServer /usr/bin/SoapySDRServer
COPY --from=soapyremote /out/usr/share/doc/ /usr/share/doc/
COPY --from=notices / /usr/share/doc/diphy/
# The SoapyRemote client too, so setup.sh can list the radios of a radio host
# (SoapySDRUtil --find=driver=remote,...), the Mac's native server included.
COPY --from=soapyremote /out/usr/lib/ /usr/lib/
# The simulated radios load only with SOAPY_SDR_PLUGIN_PATH=/opt/diphy-sim (the radios-sim service).
COPY --from=simdevice /out/usr/lib/ /tmp/simlib/
RUN mkdir -p /opt/diphy-sim && find /tmp/simlib -name 'libdiphySim.so' -exec mv {} /opt/diphy-sim/ \; && rm -rf /tmp/simlib \
    && ldconfig
ENV LD_LIBRARY_PATH=/usr/local/lib
EXPOSE 55132
ENTRYPOINT ["SoapySDRServer", "--bind=0.0.0.0:55132"]
