<img src="ui/mark.png" alt="" width="72" height="72" />

# Diphy Labs

A bench of radio tools that share your SDRs, keep one record of what was heard, and look like one app. Run it on your own computer or a Raspberry Pi, with RTL-SDR, HackRF or any SoapySDR radio. It works offline.

![Architecture: radio hosts stream IQ over SoapyRemote to the tool containers; Labs hands out radios, collects events and serves every tool to the browser; everything is stored in TimescaleDB](docs/architecture.svg)

## What's in it

| Tool | What it does |
|---|---|
| **Observatory** | Sweeps 500 kHz–2 GHz, then detects, identifies and stores signals |
| **Aircraft** | ADS-B and Mode S on a live map, with flight history |
| **Vessels** | AIS ships on a live map, with every passage kept |
| **Drones** | Remote ID drones and their pilots over Bluetooth LE |
| **Sensors** | Weather stations, tyre sensors, meters and remotes (rtl_433) |
| **Satellites** | Predicts, records and decodes weather and amateur satellite passes |
| **Receiver** | A web receiver with decoders, powered by OpenWebRX+ |
| **Science** | Meteor echoes, the hydrogen line and ionospheric Doppler |
| **Wildlife** | Radio tags on birds, bats and insects (Motus) and tracking collars |
| **Exposure** | Estimates the cellular field and compares it with exposure limits |
| **Logbook** | Everything every tool heard, searchable, with tags, notes and watches |

Connectors send traffic on to Flightradar24, MarineTraffic, VesselFinder and AISHub. The **Assistant** (⌘K / Ctrl+K) answers questions about the station.

## Quick start

You need Docker with the Compose plugin.

```bash
./setup.sh
```

It finds your radios, asks which tools to run and where the antenna is, then builds and starts everything. Open http://localhost:8080, press **R** and pick a tool for each radio.

No radios? Try it with simulated ones:

```bash
RADIO_HOSTS="Simulator=radios-sim:55132" docker compose --profile all --profile sim up -d --build
```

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

## Development

```bash
go test ./...
```

## Contributing

Field reports from real radios, bug reports, docs and code are all welcome: see [CONTRIBUTING.md](CONTRIBUTING.md). Commits are signed off under the [DCO](https://developercertificate.org/), and everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

To report a vulnerability, see [SECURITY.md](SECURITY.md). Please don't open a public issue for it.

## License

Diphy Labs is free software: you can redistribute it and/or modify it under the terms of the [GNU Affero General Public License](LICENSE) as published by the Free Software Foundation, either version 3 of the License, or (at your option) any later version (AGPL-3.0-or-later).

It is distributed in the hope that it will be useful, but WITHOUT ANY WARRANTY; without even the implied warranty of MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the GNU Affero General Public License for more details.

The programs Labs runs in its containers (dump1090-fa, AIS-catcher, rtl_433, OpenWebRX+ and others) keep their own licenses: see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). Each release has their source attached.
