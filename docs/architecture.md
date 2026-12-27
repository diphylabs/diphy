# Architecture

Each part runs as its own container. Tools reach the radios over **SoapyRemote** (TCP), so radios can be switched between tools from the Labs page without restarting anything.

![Diphy Labs architecture: radio hosts stream IQ over SoapyRemote to the Tools; Tools and Connectors check in with Labs, which holds the System pages (Logbook, Planner, Radios) and proxies every tool and connector to the browser; everything is stored in TimescaleDB](architecture.svg)

The home page and the apps menu sort everything into three sections, and so does the diagram:

- **System:** the Logbook, the Planner and the Radios. They are part of the `labs` service, with no container of their own.
- **Tools:** Observatory, Aircraft, Vessels, Sensors, Drones, Receiver, Satellites, Wildlife, Science and Exposure, each its own service. All but Exposure take radios. Drones shows under Aircraft on the home page.
- **Connectors:** Aircraft trackers, Vessel trackers and the Assistant, each its own service. They link the station to something outside it and use no radio.

| service | what | address |
|---|---|---|
| `labs` | home page, **Logbook**, **Planner**, **Radios** menu (radio hosts, which tool uses each radio, its settings), Handbook, tool registry, events, proxy for tool pages | http://localhost:8080 |
| `observatory` | the Observatory: sweeps the radios assigned to it, detects, identifies, stores | http://localhost:8080/tools/observatory/ |
| `aircraft` | Aircraft: dump1090-fa on the radios assigned to it, live map, collection, replay | http://localhost:8080/tools/aircraft/ |
| `vessels` | Vessels: AIS-catcher on the radios assigned to it, live map, collection, replay | http://localhost:8080/tools/vessels/ |
| `sensors` | Sensors: rtl_433 on the radios assigned to it, current values, reading history | http://localhost:8080/tools/sensors/ |
| `exposure` | Exposure: the cellular field estimated from the Observatory's sweeps, against the EU, US and Chinese limits, with history and alerts (no radio of its own) | http://localhost:8080/tools/exposure/ |
| `drones` | Drones: Bluetooth LE Remote ID received by `diphy-soapy ble` on the radios assigned to it, drones and pilots on a live map, flight history | http://localhost:8080/tools/drones/ |
| `satellites` | Satellites: passes predicted and planned, recorded by `diphy-soapy satrec` on the radios assigned to it, decoded by SatDump, pictures and recordings kept | http://localhost:8080/tools/satellites/ |
| `science` | Science: meteor echoes, the hydrogen line and carrier Doppler, measured by `diphy-soapy` on the radios assigned to it, kept over time | http://localhost:8080/tools/science/ |
| `wildlife` | Wildlife: the pulses of animal radio tags found by `diphy-soapy pulses` on the radios assigned to it, Motus coded tags and collar beacons told apart, every detection kept | http://localhost:8080/tools/wildlife/ |
| `receiver` | the Receiver: OpenWebRX+ (receiver, demodulators, decoders) run by the tool, behind its own page | http://localhost:8080/tools/receiver/ |
| `aircraft-feeds` | the Aircraft trackers connector: Aircraft's messages sent to Flightradar24 with fr24feed, off until turned on in its page (no radio of its own) | http://localhost:8080/tools/aircraft-feeds/ |
| `vessel-feeds` | the Vessel trackers connector: Vessels' AIS sentences sent over UDP to MarineTraffic, VesselFinder and AISHub, each off until turned on in its page (no radio of its own) | http://localhost:8080/tools/vessel-feeds/ |
| `assistant` | the Assistant connector: questions about the station answered from the Handbook and Labs' own pages, and commands such as `/listen 145.5`, with a language model's analysis when a model server such as Ollama is set up (no radio of its own) | http://localhost:8080/tools/assistant/ |
| `db` | TimescaleDB (PostgreSQL 17), database `observatory`, volume `pgdata` | localhost:5432 |
| `radios` | profile `radios` (Linux): SoapySDRServer with the USB radios, on the host network | :55132 |
| `radios-sim` | profile `sim`: a radio host with three simulated radios (sweepable signals, ADS-B traffic on 1090 MHz, AIS on 162 MHz, broadcast, APRS, pager, sensor and Morse signals for the Receiver, the hydrogen line, meteor echoes and an ionospheric carrier for Science, drones sending Remote ID on 2.4 GHz, three satellites sending APT on 137 MHz, and Motus coded tags and collar beacons near 150.1 MHz) | radios-sim:55132 |

## Layout

```
setup.sh                the installer: sets up a station with Docker alone (see install.md)
cmd/diphy/              Labs (the labs service)
cmd/observatory/        the Observatory service; also `agent`, `prune-noise` and `score`
cmd/aircraft/           the Aircraft service
cmd/vessels/            the Vessels service
cmd/sensors/            the Sensors service
cmd/receiver/           the Receiver service (runs OpenWebRX+)
cmd/science/            the Science service
cmd/drones/             the Drones service
cmd/satellites/         the Satellites service
cmd/wildlife/           the Wildlife service
cmd/aircraftfeeds/        the Aircraft trackers connector (the aircraft-feeds service)
cmd/vesselfeeds/          the Vessel trackers connector (the vessel-feeds service)
cmd/assistant/          the Assistant connector (the assistant service)
internal/core/          platform: config, db, models (devices, radio hosts), sdr runners, band plan, ident, iq,
                        broker (inventory, assignments, expiring leases), events, labs (API, discovery, proxy),
                        booking and antenna (radios booked for a time, and which antenna suits what),
                        reach (how far a station hears by direction),
                        labsclient (how a tool talks to Labs), ism (sensor keys shared by Sensors and the Receiver),
                        service (what every service's main does alike: settings, check-in, leases, background
                        work, serving and stopping), httpx (JSON answers), geo (locations, distances),
                        maptiles (the map tools' base map), text (truncating, durations)
tools/observatory/      the Observatory: detect, spectrum, scan, api, model (signals, observations, sweeps), web/
tools/aircraft/         Aircraft: decoder (runs dump1090-fa), receivers (assigned radios), track (live picture,
                        flights), acdb (aircraft database), api, model (aircraft, flights, positions), web/
tools/vessels/          Vessels: decoder (runs AIS-catcher), receivers (assigned radios), nmea (the sentences for vessel trackers), track (live picture,
                        passages, ship types), flag (MMSI → country), nmea (sentences for vessel trackers), api, model, web/
tools/sensors/          Sensors: decoder (runs rtl_433), receivers (assigned radios), track (live picture, bursts,
                        kinds, events), api, model (sensors, readings), web/
tools/drones/           Drones: decoder (runs diphy-soapy ble), odid (Remote ID messages), receivers (assigned radios),
                        track (live picture, flights, events), api, model (drones, flights, positions), web/
tools/satellites/       Satellites: orbit (SGP4/SDP4, frames, passes, the Sun), catalog (satellites, downlinks, SatDump pipelines,
                        the editable catalogue), elements (orbital elements: fetched, pasted, bundled), plan (which radio records
                        which pass), receivers (assigned radios, recordings, rotctld), record (passes, live picture, SatDump, events),
                        api, model (elements, catalogue, passes, choices), web/
tools/science/          Science: measure (runs diphy-soapy hline, meteors or doppler), receivers (assigned radios,
                        settings), record (live picture, storage, events), api, model (spectra, echoes, readings), web/
tools/wildlife/         Wildlife: decoder (runs diphy-soapy pulses), tags (bursts, burst intervals, learned tags, beacons and
                        their rates), receivers (assigned radios), track (live picture, detections, scope, events), api
                        (live, scope, detections, CSV export, registry and its import), model (registry, transmitters,
                        detections, hits), web/
tools/aircraftfeeds/      Aircraft trackers: bridge (Aircraft's Beast stream on 127.0.0.1:30005 for the feeders), fr24 (runs
                        fr24feed, its configuration and status file), api, model (settings), web/
tools/vesselfeeds/        Vessel trackers: relay (Vessels' AIS sentences sent over UDP to each tracker that is on), api,
                        model (settings), web/
tools/assistant/        the Assistant: actions (instructions and commands such as /listen 145.5, turned into links by
                        rules), station (what Labs shows now, for questions about the station), llm (the model server's
                        client: its models, the chat stream), api (settings, chat, answers without a model, the prompt),
                        model (settings, missed questions), web/
ui/ask.js               the C key's quick question on every page, and the Handbook search the Assistant uses
tools/receiver/         Receiver: owrx (OpenWebRX+ settings, band presets, process), manager (assigned radios), api
                        (bridge to OpenWebRX+'s receiver WebSocket), web/
radios/                 radio host: diphy-soapy helper (find, sweep, capture, settle, fm, hline, meteors, doppler, pulses, ble, satrec), SoapyRemote patch,
                        simulated radio module (with ADS-B, AIS, broadcast, APRS, pager, sensor and Morse signals for the Receiver,
                        the hydrogen line, meteor echoes and an ionospheric carrier for Science, drones for Drones, APT satellites
                        for Satellites, Motus tags and collars for Wildlife), macOS install
shell/                  the Labs home page → /
ui/replay.js            a day played back on a map (Aircraft and Vessels)
ui/reach.js             how far a station hears by direction, for the radios popover (Aircraft and Vessels)
ui/                     shared UI kit (diphy.css, diphy.js) → /ui/
maps/                   regional map extracts (region.sh makes them; not in git) → /map/regions/; the world map,
                        default region, style, fonts and icons are fetched into the Labs image → /map/
docs/                   the architecture diagram (architecture.svg)
```

**Events.** Tools write what they hear to one record: *entities* (a signal, an aircraft, later a station) and time-stamped *events* about them (`signal.new`, `signal.identified`, `signal.active`, `signal.idle`, `aircraft.seen`, `aircraft.emergency`, `aircraft.gone`, `vessel.seen`, `vessel.distress`, `vessel.gone`, `drone.seen`, `drone.emergency`, `drone.gone`, `satellite.pass`, `satellite.pictures`, `wildlife.seen`, `wildlife.mortality`, `wildlife.gone`). The tools send them to Labs (`POST /api/labs/events`). On TimescaleDB, `events` is a hypertable whose chunks older than `EVENTS_RETENTION_DAYS` Labs drops every hour. The tools keep their own hypertables the same way. Labs uses only TimescaleDB's Apache-2.0 part (`timescaledb.license=apache`): hypertables and `drop_chunks`, not the retention policies of the Timescale License part.

