# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

People who run their own station. Each person installs Diphy Labs on their own computer or Raspberry Pi, with their own radios. There is no public station to visit. They are radio hobbyists, scanner listeners, amateur operators and the curious, and many start without knowing the tools, so each tool has to explain itself. Whoever installs a station is its operator: they assign radios to tools from the Labs **Radios** menu, and give an account to anyone they share it with, such as family or club members. Every page needs an account. People who have not installed it yet see Diphy Labs at Show & Tell events.

## Product Purpose

Diphy Labs is a bench of RF tools that share a set of radios, one record of what was heard, and one look. Today the tools are:

- **Observatory:** sweeps the spectrum as far as the radios reach (up to 6 GHz on a HackRF), detects and identifies signals, and stores them.
- **Aircraft:** ADS-B and Mode S decoding, with a live map and flight history.
- **Vessels:** AIS ship positions on a live map, with every passage kept.
- **Sensors:** weather stations, tyre sensors, meters and remotes (rtl_433, over SoapySDR on any radio), with their readings kept.
- **Drones:** Remote ID broadcasts (ASTM F3411) over Bluetooth LE: drone ID, position, height, the pilot's position, and every flight kept. It needs a HackRF; an RTL-SDR can't reach 2.4 GHz. It sits under Aircraft: its drones and pilots show on the Aircraft map, and its own page (reached from there) keeps the flights. It keeps its own service and radios.
- **Satellites:** passes of weather and amateur satellites predicted, planned across the radios and recorded with the Doppler shift taken out; Meteor-M LRPT (and HRPT and MetOp AHRPT with a dish) decoded into pictures with SatDump, the ISS and FM satellites kept as recordings. Every pass kept with its pictures, signal and track.
- **Receiver:** a receiver with demodulators and decoders, with OpenWebRX+ as its engine behind a Labs page. APRS is decoded here, and the stations it hears go in the Logbook.
- **Exposure:** estimated cellular field against the EU, US and Chinese exposure limits, from Observatory sweeps.
- **Science:** meteor echoes, the hydrogen line and the ionosphere (Doppler of time-signal carriers), measured over time, not decoded. Each radio measures one of them.
- **Wildlife:** radio tags on animals. The coded tags of the Motus network (Lotek NanoTags on 150.1, 166.38 and 151.5 MHz) on birds, bats and insects, told apart by their gaps and burst interval as Motus's tag finder does, and tracking collars by their pulse rate, with their mortality signal. Tags come from a registry (a Motus tag list imports as CSV) or are learned from their bursts. Every detection is kept with the signal of each burst.
- **Logbook:** everything heard by every tool, searchable over time.
- **Planner:** what each radio does and when, on a timeline, and alerts when something chosen with the Logbook's filters comes on the air, changes or goes quiet. Shown on its page, on the timeline, and behind the alerts bell in the header of every page, which can also show its alerts as browser notifications. Everyone shares the same tasks.
- **Aircraft trackers,** the first connector: the aircraft Aircraft hears sent to Flightradar24 with Flightradar24's own feeder (fr24feed), with the station's sharing key and multilateration. It forwards one real radio's Beast stream, never a simulated one, and is off until the operator turns it on.
- **Vessel trackers,** the second: the vessels Vessels hears sent to MarineTraffic, VesselFinder and AISHub, as the AIS sentences were received, over UDP to the address each tracker gave the station. Each tracker is off until the operator turns it on, and simulated radios are never sent.
- **Assistant,** a connector: answers people's questions from the Handbook, the how-to guides and the station's own pages, always links the section it used, and says it doesn't know when the docs don't cover the question. It guides people with a fixed set of actions, such as opening the Receiver on a frequency or a band's Handbook page, so it never sends anyone to a page that does not exist. It never decides anything about radios or settings. It answers without a language model too; a model server the station reaches (Ollama, LM Studio, llama.cpp, vLLM) adds its analysis under the answer. Labs runs no model itself.
- **MCP,** a connector: an AI app the operator already uses, such as Claude, reads the Logbook and the Planner and answers questions about them. Labs runs no model for it and holds no key. The operator lets each app in with OAuth, on a page that says what it will read, and can shut it out at any time. It can only read. Positions, the station's location and received messages are never shared; private aircraft and boats, sensors, amateur stations, drones and notes only when ticked. Off until the operator turns it on.
- **Installer:** a wizard in the terminal (`./setup.sh`) that sets up a station from start to finish, needing only Docker. It checks the machine, asks how the station runs (Linux with USB radios, macOS with SoapySDRServer, or the simulator), confirms the radios found, the tools to run, where the antenna is and the web port, writes `.env`, builds the images and starts the station. Run again, it offers the earlier answers as defaults, and every question has a flag, so it can also install with nobody at the keyboard.

Success means someone new to the station can find something on the air, listen to it or decode it, and understand what it is, without help.

## Positioning

Two things equally:

1. **One bench, shared radios.** The operator moves radios between tools from one place, without restarting anything. Every tool shares the same design and the same event timeline.
2. **Knowing the spectrum over time.** There is a lasting record of what is on the air, when, and what it probably is, built from sweeps, decodes and band plans. A WebSDR only shows the present moment.

OpenWebRX+, SDR++ and WebSDRs are each one receiver with one interface. Diphy combines several tools with a shared memory.

## Operating Context

- **Radios:** RTL-SDR and HackRF, served over SoapyRemote from a radio host. A simulator stands in when there is no hardware.
- **Deployment:** Docker Compose. Labs is the home page; every tool page is served under `/tools/<id>/`.
- **Network:** the station may have no internet. Images are built on a computer that has it and copied over.
- **When it's used:** long listening sessions, often at night in dim rooms.
- **Devices:** a desktop browser first; phones must still work.

## Capabilities and Constraints

- Tools run as separate containers. The Labs broker leases radios to tools.
- The Receiver uses OpenWebRX+ only as its engine. OpenWebRX+'s own pages and settings are never shown.
- Each tool page is a self-contained HTML file in its `web/` folder, served by the tool behind the Labs proxy.
- Terminology: *radio*, *radio host*, *tool*, *connector* (a tool that links the station to something outside it, with no radio), *Used by* (the tool a radio is assigned to), *band preset*, *decoder*.
- **Access:** every page and path needs someone signed in. Accounts have a name and a password, and there is one role: whoever signs in may do everything, with no groups. Labs and the tools prove themselves to each other with the station's token.

## Brand Commitments

- Name: **Diphy Labs**, with tool names *Observatory*, *Aircraft*, *Vessels*, *Sensors*, *Drones*, *Satellites*, *Receiver*, *Exposure*, *Science*, *Wildlife*, *Logbook* and *Planner*.
- All tools share one look. A tool never shows another product's interface (no OpenWebRX+ chrome).

## Evidence on Hand

- Real decodes come from the simulator: ADS-B for 6 aircraft, and an FM tone.
- There are no user testimonials, usage numbers or public deployments yet. Do not invent any.

## Product Principles

1. **Self-explanatory.** Every control and readout makes sense to someone using it for the first time.
2. **One bench.** Shared radios, shared timeline, shared look. A new tool joins the system rather than standing apart.
3. **What was heard matters.** Live views lead into the lasting record, and the record explains what each signal probably is.
4. **Comfortable in the dark.** Long night sessions come first.
5. **Works without internet.** Every tool runs on the station alone: maps, fonts, scripts and reference data ship with Labs. An online source such as fresh orbital elements may improve a tool, but nothing waits on it and nothing breaks without it.

## Accessibility & Inclusion

- WCAG 2.2 AA is the accessibility standard.
- Dark use is the primary context. Contrast must hold up on dark surfaces for long sessions.
