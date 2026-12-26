<p align="center">
  <a href="https://diphy.org"><img src="docs/banner.png" width="100%" alt="Where digital meets physical. Diphy Labs turns the invisible radio spectrum into searchable digital signals, from physical waves to lasting data. Below, a spectrum from 500 kHz to 2 GHz with MW, shortwave, FM, AIS, 70 cm, DVB-T and ADS-B marked."></a>
</p>

<p align="center">
  <a href="#quick-start"><img alt="Quick start" height="34" src="https://img.shields.io/badge/Quick_start-2f6feb?style=for-the-badge"></a>&nbsp;
  <a href="https://discord.gg/Tjb8PrbCw5"><img alt="Join the Discord" height="34" src="https://img.shields.io/badge/Discord-243049?style=for-the-badge&logo=discord&logoColor=white"></a>&nbsp;
  <a href="https://buymeacoffee.com/diphy"><img alt="Buy me a coffee" title="Buy me a coffee" height="34" src="https://img.shields.io/badge/-FFDD00?style=for-the-badge&logo=buymeacoffee&logoColor=black"></a>
</p>

<p align="center">
  <a href="https://github.com/diphylabs/diphy/actions/workflows/ci.yml"><img alt="CI status" src="https://img.shields.io/github/actions/workflow/status/diphylabs/diphy/ci.yml?event=push&style=flat-square&label=CI&labelColor=0b0f17"></a>&nbsp;
  <a href="https://github.com/diphylabs/diphy/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/diphylabs/diphy?style=flat-square&label=release&labelColor=0b0f17&color=243049"></a>&nbsp;
  <a href="docs/install.md"><img alt="SDR: HackRF | RTL-SDR" src="https://img.shields.io/badge/sdr-HackRF_%7C_RTL--SDR-2f6feb?style=flat-square&labelColor=0b0f17"></a>&nbsp;
  <a href="docs/install.md"><img alt="Platform: Linux | macOS" src="https://img.shields.io/badge/platform-Linux_%7C_macOS-243049?style=flat-square&labelColor=0b0f17"></a>&nbsp;
  <a href="LICENSE"><img alt="License: AGPL-3.0-or-later" src="https://img.shields.io/badge/license-AGPL--3.0-243049?style=flat-square&labelColor=0b0f17"></a>
</p>

---

<h3 align="center">A place where the radios are shared, and the waves that pass are not forgotten.</h3>

<p align="center"><img src="docs/images/home.png" width="100%" alt="The Diphy Labs home page with three radios connected. System cards for the Logbook (2,210 things on record), the Watchlist and the Radios; tool cards for the Observatory (24 MHz to 2 GHz swept), Aircraft (78 aircraft, nearest 19 km), Vessels (10 ships, nearest 3 km) and Exposure (3.2 mV/m), with the Receiver and Satellites waiting for a radio; and connectors sending to aircraft and vessel trackers, beside the Assistant"></p>

<p align="center"><em>The home page: every radio, tool and connector at a glance.</em></p>

| Feature | What it does | Built on | Status |
|---|---|---|---|
| **Radios** | Lend each radio to one tool at a time, move it between tools without restarting, or free it for SDR++, GQRX or rtl_433 | [SoapyRemote](https://github.com/pothosware/SoapyRemote) | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Observatory** | Sweeps the spectrum as far as your radios reach, up to 6 GHz on a HackRF, then detects, identifies and stores signals | Labs | <img alt="experimental" src="https://img.shields.io/badge/experimental-FFDD00?style=flat-square"> |
| **Logbook** | Everything every tool heard, searchable, with tags and notes | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Planner** | Plans tasks on a timeline of your radios: record or decode at set times, or get an alert when something in the Logbook appears, changes or goes quiet | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Receiver** | A web receiver with decoders | [OpenWebRX+](https://github.com/luarvique/openwebrx) | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Aircraft** | ADS-B and Mode S on a live map, with flight history | [dump1090&#8209;fa](https://github.com/flightaware/dump1090) | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Vessels** | AIS ships on a live map, with every passage kept | [AIS-catcher](https://github.com/jvde-github/AIS-catcher) | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Sensors** | Weather stations, tyre sensors, meters and remotes | [rtl_433](https://github.com/merbanan/rtl_433) | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Exposure** | Estimates the cellular field and compares it with exposure limits | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Connectors** | Send traffic on to Flightradar24, MarineTraffic, VesselFinder and AISHub | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Assistant** | Answers questions about the station, with or without a language model | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **MCP** | Lets an AI app you already use, such as Claude, read the Logbook and answer questions about it. Off until you turn it on | Labs | <img alt="stable" src="https://img.shields.io/badge/stable-brightgreen?style=flat-square"> |
| **Drones** | Remote ID drones and their pilots, over Bluetooth LE | Labs | <img alt="experimental" src="https://img.shields.io/badge/experimental-FFDD00?style=flat-square"> |
| **Satellites** | Predicts, records and decodes weather and amateur satellite passes | [SatDump](https://github.com/SatDump/SatDump) | <img alt="experimental" src="https://img.shields.io/badge/experimental-FFDD00?style=flat-square"> |
| **Science** | Meteor echoes, the hydrogen line and ionospheric Doppler | Labs | <img alt="experimental" src="https://img.shields.io/badge/experimental-FFDD00?style=flat-square"> |
| **Wildlife** | Radio tags on birds, bats and insects (Motus), and tracking collars | Labs | <img alt="experimental" src="https://img.shields.io/badge/experimental-FFDD00?style=flat-square"> |

**Experimental** tools are not yet tested on real signals, or, like the Observatory's identification, not yet measured against known ones, so they may miss or misread what they hear. Each loses the label after its first real test: if you run one, [tell us how it went](CONTRIBUTING.md).

Labs doesn't reinvent the decoders the community already trusts: it runs them, shares the radios between them over [SoapySDR](https://github.com/pothosware/SoapySDR) and [SoapyRemote](https://github.com/pothosware/SoapyRemote), and keeps what they hear in [TimescaleDB](https://github.com/timescale/timescaledb). Each keeps its own license, listed with versions in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), and each release has their source attached.

## Quick start

Runs entirely on your own hardware: no account, no cloud, and no internet needed once it's set up. You need Docker with the Compose plugin.

```bash
git clone https://github.com/diphylabs/diphy
cd diphy
./setup.sh
```

It finds your radios, asks which tools to run and where the antenna is, then pulls the release images and starts everything. Open http://localhost:8080, press **R** and pick a tool for each radio.

### No radio yet?

Try it with three simulated radios, carrying aircraft, ships, FM stations, sensors and more:

```bash
./setup.sh --mode sim
```

## How it works

![Architecture: radio hosts stream IQ over SoapyRemote to the Tools; Labs holds the System pages (Logbook, Planner, Radios), hands out radios, collects events and serves every tool and connector to the browser; Connectors link to outside services; everything is stored in TimescaleDB](docs/architecture.svg)

Labs has three parts, the same as on its home page:

- **System:** the Logbook, the Planner and the Radios, which are part of Labs itself.
- **Tools:** receive, decode and measure. Each runs in its own container.
- **Connectors:** link the station to services outside it, and use no radio. Each runs in its own container too.

Labs lends the radios, collects what the tools hear and serves everything as one app. More in [Architecture](docs/architecture.md).

## Checked in the open

- **Every change** is checked for signed-off commits (DCO), leaked secrets (gitleaks), code issues (Semgrep, CodeQL), vulnerable dependencies (Trivy, govulncheck), and vulnerabilities in every image it builds. The whole history and every image are scanned again each week.
- **Every release** publishes its images for amd64 and arm64 to GitHub's registry, with an SBOM for each and a build provenance attestation signed through Sigstore. Check that an image was built here, from the release's commit:

  ```bash
  gh attestation verify oci://ghcr.io/diphylabs/diphy/labs:latest -R diphylabs/diphy
  ```

- **Vulnerabilities:** see [SECURITY.md](SECURITY.md), and please don't open a public issue for one.

## Built with AI

Labs is built by one person with an AI coding assistant (Claude Code). It helps write the code, tests and docs, and run the project's admin. Commits it helped write carry a `Co-Authored-By: Claude` line.

- **A person answers for every change.** I read and run each change before it goes in, and it passes the same checks as any other. I've worked 11 years in application security and have a background in telecom engineering.
- **Proven tools do the decoding.** dump1090-fa, AIS-catcher, OpenWebRX+ and rtl_433 decode the signals. Labs shares the radios between them and keeps what they hear.
- **The Observatory's guesses are guesses.** I'm not a DSP engineer, and its detection and identification criteria were worked out with AI. They haven't been measured against known signals yet. If you know DSP, your help is very welcome.
- **The Assistant is something else.** It's a tool in Labs that can use a language model, but only one you run on your own model server. Labs runs no model itself.
- **Nothing goes to an AI company unless you connect one.** The MCP connector lets an AI app of yours read the Logbook. It is off at first, you choose what the app may read, and what it reads goes to whoever runs its model.

## Documentation

- [Running a station](docs/install.md): setup, sign-in, macOS, Linux, offline use, remote radio hosts
- [Tools](docs/tools.md): how each tool, connector and the Logbook works
- [Simulator](docs/simulator.md): what the simulated radios transmit
- [Configuration](docs/configuration.md): radio settings and environment variables
- [Architecture](docs/architecture.md): services and source layout
- [Data model](docs/data-model.md) and [API](docs/api.md)
- [Notes](docs/notes.md): detection, identification and known quirks

The **Handbook** inside the app (`/handbook/`) explains each tool and every band of the band plan.

## A word on the law

What you may receive and keep depends on where you are. Pager messages, private two-way radio and similar traffic are often protected, and some decodes are personal data under the GDPR. A station keeps what it hears, so what it may keep is up to whoever runs it. See [Notes](docs/notes.md).

## Community and contributing

Labs is young, so expect rough edges. Reports from real radios are the most useful thing you can send: what you ran it on, and what broke.

- **Questions, setups and catches:** [Discord](https://discord.gg/Tjb8PrbCw5)
- **Bugs and ideas:** [GitHub issues](https://github.com/diphylabs/diphy/issues)
- **Code and docs:** see [CONTRIBUTING.md](CONTRIBUTING.md). Run the tests with `go test ./...`. Commits are signed off under the [DCO](https://developercertificate.org/), and everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## License

Diphy Labs is free software under the [GNU Affero General Public License](LICENSE), version 3 or (at your option) any later version (AGPL-3.0-or-later). It comes with no warranty; see the license for details.
