# Running a station

## Set it up

```bash
./setup.sh
```

It needs only Docker with the Compose plugin. It checks the computer, finds the radios, asks which tools to run, where the antenna is and who signs in, writes the answers to `.env`, then gets the images and starts the station. Run it again to change an answer: the earlier ones are the defaults. Every question also has a flag, so a station can be set up with nobody at the keyboard (`./setup.sh --help` lists them):

```bash
./setup.sh --mode linux --location JO22hh --yes
```

The images come from GitHub's registry by default: each release publishes every one but Relay to `ghcr.io/diphylabs/diphy/<service>` (amd64), which takes a few minutes in place of ten or more for a build. On Apple Silicon the Receiver comes as its own arm64 image (`receiver:latest-arm64`). Only Relay, a Linux trial that is off unless chosen, is still built here. The packages are private, so Docker needs a GitHub login that can read them first:

```bash
gh auth refresh -s read:packages
gh auth token | docker login ghcr.io -u YOUR_GITHUB_NAME --password-stdin
```

`--images build` (or the "build" answer) builds every image from this folder instead, for changing the code. The answer is kept in `.env` as `DIPHY_IMAGES`, so later `docker compose pull --ignore-pull-failures && docker compose up -d` updates a station to the latest release (the flag passes over the images built here, which no registry has; `./setup.sh --yes` does the same and rebuilds those).

The sections below do the same by hand.

## Signing in

Every page and every API of Labs and its tools needs someone signed in. Labs shows a sign-in page to anyone who is not. There is one role: whoever signs in may do everything. `setup.sh` makes the first account. More are added, given a new password or removed on the station:

```bash
docker compose exec labs diphy user set NAME       # add NAME, or give NAME a new password (asked twice)
docker compose exec labs diphy user remove NAME
docker compose exec labs diphy user list
```

A new password signs that person out everywhere. Passwords are kept as PBKDF2-SHA256 hashes, and a session lasts 30 days from its last use. After five wrong passwords from one address, that address waits before it may try again, longer each time.

Labs and the tools prove themselves to each other with the station's token, `LABS_TOKEN` in `.env`, which `setup.sh` makes. A tool answers only requests that carry it, so its own port is closed to everyone else, and neither Labs nor a tool starts without it. By hand, make one with `openssl rand -hex 24` and put it in `.env` as `LABS_TOKEN=...`.

Labs serves plain HTTP. To sign in over a network you do not trust, put a reverse proxy with TLS in front of it. The session cookie is then only sent over HTTPS when the proxy sets `X-Forwarded-Proto: https`.

## macOS (Docker Desktop cannot pass USB through)

The radios are served natively by SoapySDRServer; everything else runs in Docker.

```bash
radios/macos/install-soapyremote.sh                # once: Homebrew modules + patched SoapySDRServer
~/.diphy/soapy/bin/SoapySDRServer --bind=0.0.0.0:55132    # keep running (127.0.0.1 if only this Mac uses it)
docker compose -f docker-compose.yml -f docker-compose.mac.yml --profile all up -d --build
open http://localhost:8080
```

On Apple Silicon, `docker-compose.mac.yml` runs the Receiver natively (arm64, image `receiver:latest-arm64`, which each release publishes as well). Under Docker Desktop's Rosetta emulation, OpenWebRX+'s radio connector crashes (`signal: trace/breakpoint trap`, "mremap with old_size 0 is unsupported"), so no radio works in the Receiver. The other services stay `linux/amd64`. Add the same `-f` pair to the commands below.

Then, in Labs, open **Radios** (or press R). The host "This computer" (`host.docker.internal:55132`) lists the RTL-SDR and HackRF. Set **Used by → Observatory** on each one. Its defaults match the antennas here: the RTL-SDR sweeps 500 kHz–24 MHz at 1 kHz on the loop and identifies new signals from IQ, and the HackRF sweeps 24–2000 MHz at 100 kHz with LNA 32 / VGA 20. Change them under **Settings for Observatory**.

## Linux with the radios plugged in

```bash
docker compose --profile all --profile radios up -d --build   # adds the radios service (USB, host network :55132)
```

`--profile all` starts every tool. One tool alone is its own profile, such as `--profile aircraft`. `setup.sh` writes the tools you chose as `COMPOSE_PROFILES` in `.env`, so after it a plain `docker compose up -d` starts only those.

## Without internet

Diphy Labs runs on a station with no internet. Building the images needs it, running them does not. Everything the pages need comes from Labs: the fonts, the scripts and the maps (see [Maps](tools.md#maps)). The aircraft database ships with dump1090-fa. Building also fetches an airline list for Aircraft; without it Aircraft shows no airlines. Two things are not in the images, because their licenses let a station use them but not Diphy pass them on, so the station downloads them itself when it has internet: fr24feed, when Flightradar24 is turned on in the Flight trackers connector (which needs internet anyway), and ICAO's type designators, without which Aircraft shows type codes instead of full type names. Satellites starts from the orbital elements fetched during the build. With internet, Satellites also fetches newer elements twice a day. Without it, you can paste them on its page, and the rest works the same. Building with `MAP_DATE=$(date +%F) ELEMENTS_DATE=$(date +%F) AIRCRAFT_DATA_DATE=$(date +%F) docker compose build` makes it fetch a fresh world map, fresh elements and fresh aircraft data.

## Radio hosts on other machines

Any machine running SoapySDRServer can be a radio host: a Raspberry Pi next to the antenna (`docker compose --profile radios up -d radios`), or another Mac (the install script). Add it under **Radios → Radio hosts** as `address:55132`. Labs looks for radios every 20 s. A radio that moves to another host keeps its name, its settings and the tool it is assigned to.

## Switching a radio between tools

Under **Used by**, click another tool, or **Free** to leave the radio to other apps. Only the tools that drive radios are listed (not the Logbook or Exposure). The tool that has the radio stops and releases it within about 3 s, and the new one takes it. A free radio shows the SoapySDR device string to use it from SDR++, GQRX, rtl_433 (`-d`) or AIS-catcher. Streams must use TCP (`remote:prot=tcp`): with UDP, the server has to connect back to the client, which Docker's NAT blocks.

Leases last 20 s and are renewed every 5 s. If a tool crashes, its radios are free again within 20 s. The patched SoapySDRServer keeps working when a client dies mid-stream. The stock 0.5.2 and 0.5.3 servers lock up for every client in that case (see `radios/soapyremote-client-gone.patch`).

**Sweeping over SoapyRemote** uses `diphy-soapy`: it retunes, discards the samples queued from the previous frequency and those taken while the radio settles, then runs an FFT, and writes rows in `rtl_power` format. It retunes to the next hop as soon as a hop's samples are in, so the radio settles while the FFT runs, and averages at most 64 FFT frames per hop (`--max-frames`): more would steady a coarse bin very little, and the time goes to coming back sooner. This is still slower than `hackrf_sweep`'s firmware sweep. 24–2000 MHz on a HackRF takes ~130 hops of 15 MHz, so a full sweep takes seconds rather than a fraction of one.

The settle time is most of each hop, so it is worth measuring for each radio. On the radio host (or anywhere that reaches it), `diphy-soapy settle --args <the radio's device string>` retunes between 98 MHz (FM broadcast: pick `--a` with a strong signal where you are) and 1200 MHz, and prints how long the new frequency took to arrive, with a suggested value. Enter it as **Settle time (ms)** under **Settings for Observatory**. The defaults are 50 ms for an RTL-SDR, 30 ms for a HackRF and 2 ms for the simulator, which measures 0 ms. On the simulator, the cap and the measured settle time took a 24–2000 MHz pass from 34 s to under 5 s.

## Agents (still supported)

`observatory agent` drives USB radios directly with `rtl_power` / `hackrf_sweep` and streams to an Observatory. Build it with `go build -o observatory ./cmd/observatory` and run `LABS_TOKEN=... ./observatory agent -server http://localhost:8080/tools/observatory -config config/scanners.yaml -scanners rtl-0`, with the station's token from its `.env` (or `-token`).

