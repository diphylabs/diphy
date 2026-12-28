# API

Every path below needs someone signed in, or the station's token from one of its services (see [Signing in](install.md#signing-in)).

Observatory, served by its own service and reached through Labs under `/tools/observatory/` (e.g. `/tools/observatory/api/signals`):

| | |
|---|---|
| `GET /api/signals?lo=&hi=&active=&service=&q=&since=1h&order=freq\|last\|first\|power&limit=` | stored signals |
| `GET/PATCH /api/signals/{id}` | one signal; PATCH `{"label": "...", "notes": "..."}` |
| `GET /api/signals/{id}/observations` | its history |
| `POST /api/signals/{id}/record` `{"lo", "hi"}` | record its IQ now for the band saved at lo–hi (Hz); the recording goes on the band's Logbook entry |
| `POST /api/bands/record` `{"lo", "hi", "name"}` | record the whole of a band now, all of it at once (Hz; up to 14 MHz wide on a HackRF, 2 MHz on an RTL-SDR). Answers with the recording once it is made (`name`, `seconds`, `rate_hz`, `bytes`), or `409` with why not. It goes on the band's Logbook entry, made if need be under `name` |
| `GET /api/recordings/{name}.sigmf`, `/api/recordings/{name}.wav?mode=wfm\|nfm\|am\|usb\|lsb` | a kept IQ recording as a SigMF archive, or demodulated to sound (16 bit mono WAV; wide FM de-emphasised 50 µs, as mono) |
| `GET /api/devices`, `POST /api/devices/{name}/start\|stop` | scanner status and control |
| `GET /api/hardware` | runs `hackrf_info` / `rtl_test` |
| `GET /api/sweeps`, `/api/coverage`, `/api/stats`, `/api/bands` | summaries and the band plan |
| `GET /ws` | live feed: the UI subscribes its display bins and gets live, noise and occupancy pooled onto them |
| `GET /api/ingest` | WebSocket for agents |

Aircraft, under `/tools/aircraft/`:

| | |
|---|---|
| `GET /api/live` | aircraft heard in the last minute (with the usual `route` of the callsign, and why one is `notable`), receivers, and stats (aircraft, with position, messages/s, max range, flights today) |
| `GET /api/aircraft/{hex}` | one aircraft: database row, live state, its last 25 flights, its flights by month, the track of the latest |
| `GET /api/aircraft?type=&operator=&q=` | the aircraft heard, most often heard first, and how many match |
| `GET /api/collection` | the types and operators heard, with their aircraft, flights, and when each was first and last heard |
| `GET /api/day?from=&to=` | the flights of a day (RFC 3339 times), each with its track thinned out for playing back |
| `GET /api/reach` | the farthest aircraft heard in each direction over the last day |
| `GET /api/flights?hours=24&q=&limit=` | flights that ended in the period, newest first, matching callsign, airline, hex, registration, type or type name |
| `GET /api/flights/{id}` | one flight with its aircraft and track |
| `GET /api/radios` | the radios assigned to Aircraft and their decoders (state, messages, command, errors, whether simulated) |
| `GET /api/beast?radio=` | one radio's Mode S messages in the Beast binary format, as dump1090 sends them, until its decoder stops: the named radio, or the first real one decoding. 404 when none is, 409 for a simulated radio |

Aircraft trackers, under `/tools/aircraft-feeds/`:

| | |
|---|---|
| `GET /api/status` | the settings (the sharing key masked), Aircraft's radios, the Beast bridge (feeders connected, radio, bytes, why it is not forwarding) and fr24feed (state, last log lines, the feed: status, radar id, aircraft sent, messages, multilateration) |
| `GET /api/settings`, `PUT /api/settings` | `{"radio", "fr24": {"enabled", "key", "mlat"}}`; an empty or masked key keeps the stored one |

Vessel trackers, under `/tools/vessel-feeds/`:

| | |
|---|---|
| `GET /api/status` | the settings, the trackers, Vessels' radios, the stream from Vessels (radio, sentences, last one, why it is not forwarding) and each tracker that is on (address, sentences sent, last sent, error) |
| `GET /api/settings`, `PUT /api/settings` | `{"radio", "networks": {"marinetraffic" \| "vesselfinder" \| "aishub": {"enabled", "host", "port"}}}` |

Vessels, under `/tools/vessels/`:

| | |
|---|---|
| `GET /api/live` | stations heard in the last 15 minutes (with the destination's `port`, and why one is `notable`), receivers, and stats (ships, moving, messages/min, max range, passages today) |
| `GET /api/vessels/{mmsi}` | one station: stored row, live state, its last 25 passages, its passages by month, the track of the latest |
| `GET /api/vessels?type=&country=&q=&sort=length` | the ships heard, most often heard first or longest first, and how many match |
| `GET /api/collection` | the types and flags heard, with their ships, passages, and when each was first and last heard |
| `GET /api/day?from=&to=` | the passages of a day (RFC 3339 times), each with its track thinned out for playing back |
| `GET /api/reach` | the farthest ship heard in each direction over the last day |
| `GET /api/passages?hours=24&q=&limit=` | passages that ended in the period, newest first, matching name, MMSI, call sign or destination |
| `GET /api/passages/{id}` | one passage with its vessel and track |
| `GET /api/radios` | the radios assigned to Vessels and their decoders (state, messages, sample rate, command, errors, whether simulated) |
| `GET /api/nmea?radio=` | one radio's AIS sentences as received (`!AIVDM` lines), until its decoder stops: the named radio, or the first real one decoding. 404 when none is, 409 for a simulated radio |

The Receiver, under `/tools/receiver/`:

| | |
|---|---|
| `GET /api/radios` | the radios assigned to the Receiver, their state and listeners, whether OpenWebRX+ is up, and the bookings on now |
| `GET /api/spacings` | `bands`: how channels are spaced in each band (`lo`, `hi`, `name`, `step`, `base`: one of the channels, 0 when they are multiples of the step, `view`: how much the page shows on arriving, all in Hz). `presets`: where each band preset starts (`id`, `name`, `start` in Hz, `mode`) |
| `GET /api/channels`, `POST /api/channels` | the channels saved to the Logbook; save or change one: `{"freq_hz", "lo_hz", "hi_hz", "mode", "decoder", "name", "log_decodes", "log_recordings"}` |
| `POST /api/channels/recording?key=&freq=&start=` | keep a WAV recording (the body) on a saved channel |
| `GET /api/recordings/{file}` | a kept recording (WAV), or a picture a booking received (PNG) |
| `GET /api/ws` | OpenWebRX+'s receiver protocol (bridged): the page sends `connectionproperties`, `dspcontrol`, `setsdr`, `selectprofile`, `setfrequency`; the server sends its config, modes, bookmarks, bands, metadata, decodes, and binary frames `1` (spectrum, float32 dB), `2` (audio, int16 at 12 kHz), `4` (wide-FM audio, int16 at 48 kHz) |

Drones, under `/tools/drones/`:

| | |
|---|---|
| `GET /api/live` | drones heard in the last 2 minutes, receivers, and stats (drones, airborne, with pilot, messages/min, max range, flights today) |
| `GET /api/drone?key=serial:…` | one drone: stored row, live state, its last 25 flights, the track of the latest |
| `GET /api/flights?hours=24&q=&limit=` | flights that ended in the period, newest first, matching ID, operator or description |
| `GET /api/flights/{id}` | one flight with its drone and track |
| `GET /api/radios` | the radios assigned to Drones and their receivers (state, channel, Bluetooth packets heard, Remote ID packets, command, errors) |

Wildlife, under `/tools/wildlife/`:

| | |
|---|---|
| `GET /api/live` | the tags and beacons heard now (name, species, frequency and offset, gaps and burst interval or rate, signal and its trend, mortality), the radios and their bands, and stats (tags, beacons, pulses a minute, detections today) |
| `GET /api/pulses?seconds=60` | the pulses of the last seconds (up to 300) for the scope: time, radio, frequency, width, SNR, and the tag or beacon each belongs to |
| `GET /api/transmitter?key=motus/…` | one tag or beacon: stored row, registry entry, live state, its last 50 detections and the hits of the latest |
| `GET /api/known?q=` | every tag and beacon heard, the latest first |
| `GET /api/detections?hours=24&kind=&q=` | detections of the period, newest first; `GET /api/detections/{id}` one with its hits |
| `GET /api/hits.csv?hours=24` | every hit of the period as CSV |
| `GET /api/tags`, `POST /api/tags`, `PUT /api/tags/{id}`, `DELETE /api/tags/{id}` | the registry; add, change or remove a tag |
| `POST /api/tags/import` | a CSV of tags: a Motus tag list (`tagID`, `mfgID`, `type`, `nomFreq`, `offsetFreq`, `param1` to `param3`, `period`, and species and project when present; `BEEPER` tags become beacons) or the registry's own columns |
| `GET /api/radios` | the radios assigned to Wildlife: state, bands, noise, pulses found, carriers, command, errors |

Satellites, under `/tools/satellites/`:

| | |
|---|---|
| `GET /api/live?since=` | the radios, the passes on the air (signal, Doppler, waterfall rows after `since`), the next passes to record, where every satellite is (seen from the first radio), the decoder's queue, the elements' status, today's counts and the latest pictures |
| `GET /api/sky` | the passes of the next 36 hours over the first radio, each with its downlinks and what happens to them, when it can be seen with the naked eye, and what makes it worth a look; and the nights |
| `GET /api/collection` | every satellite of the catalogue or received: how often, how many passes with pictures and recordings, first and last, its best pass; and the strongest, longest and lowest passes |
| `GET /api/plan?hours=36` | every pass of the period and what happens to it (`record`, `recording`, `low`, `overlap`, `skipped`, with the radio or why), the radios, and the downlinks no radio can receive |
| `POST /api/choices` | `{"key", "action"}`: record or skip a pass of the plan (`action` `""` leaves it to the plan again) |
| `GET /api/track?norad=&from=&to=&step=&freq=&radio=` | where a satellite goes (its next pass by default): azimuth, elevation, distance, the point under it, and the Doppler shift of `freq` |
| `GET /api/groundtracks?back=&ahead=` | every satellite's ground track, every 30 s |
| `GET /api/passes?days=30&norad=&show=pictures\|recordings\|empty&before=&limit=` | recorded passes, newest first (`before` a time, for older ones), and how many of each satellite |
| `GET /api/passes/{id}`, `DELETE /api/passes/{id}`, `POST /api/passes/{id}/decode` | one pass with its products, signal and track; delete it; decode a kept recording again |
| `GET /api/files/{id}/{path}` | a pass's picture, preview, audio or data file (`?download=1` to save it) |
| `GET /api/satellites`, `PUT /api/satellites/{norad}`, `DELETE /api/satellites/{norad}` | the catalogue with each satellite's elements and next passes; change or add one; give a built-in one its values back, or remove an added one |
| `GET /api/satellites/{norad}` | one satellite: how often it was received, by month, and its latest passes |
| `GET /api/elements`, `GET /api/elements.tle`, `POST /api/elements`, `POST /api/elements/fetch` | the elements' status; all of them as a file; add element sets (text, or a form's `file`); fetch now |
| `GET /api/radios` | the radios assigned to Satellites: waiting or recording, the pass, the next, settings problems |

Changes are taken only from the site's own pages.

Sensors, under `/tools/sensors/`:

| | |
|---|---|
| `GET /api/live` | the devices heard in the last 30 minutes with their values, how often they send and their signal; the radios decoding; counts |
| `GET /api/sensors?hours=24&q=&category=` | the devices kept, last heard first (`hours=0`: all of them); or `?key=` (repeated) for certain ones, however long ago they were heard |
| `GET /api/sensor?key=&hours=24` | one device, its readings over the period (at most 1500, evenly spread; `from` marks those of a sensor it replaces), the sensors it replaces (`before`) and the one that replaced it |
| `GET /api/trends?key=&hours=24&value=` | up to 60 devices (`key` repeated) over the period: the main value, or `value` (`humidity`), averaged over each `step` seconds, with its lowest, highest and average; the rain that fell; since when a contact is as it is, and when it was open (`open`: from, to) |
| `POST /api/link` | `{"key", "replaces"}`: a device is an earlier one under a new id (`replaces` `""` takes it back); same origin only |
| `GET /api/radios` | the radios assigned to Sensors and their state |

Science, under `/tools/science/`:

| | |
|---|---|
| `GET /api/live` | the radios and what each measures, the latest hydrogen spectrum per radio, meteors (this hour, last hour, today, the last 24 hours, recent echoes with pictures), and each carrier's last 15 minutes |
| `GET /api/radios` | the radios assigned to Science and their state |
| `GET /api/hydrogen?hours=24&radio=` | the spectra of the period: a list (peak, velocity, S/N, l, b), a waterfall on a −250…+250 km/s grid, and their average |
| `GET /api/meteors?hours=24&freq=` | the echoes of the period (without pictures) and the count per hour |
| `GET /api/meteors/echo?time=&freq=` | one echo with its picture |
| `GET /api/meteors.csv?from=&to=&freq=` | echoes per hour (UTC), this month by default |
| `GET /api/doppler?hours=24&freq=` | the carriers' ten-second readings of the period |
| `GET /api/doppler.csv?freq=&from=&to=` | one carrier's readings, this month by default |

Labs:

| | |
|---|---|
| `GET /login`, `POST /login` (form: `name`, `password`, `next`) | the sign-in page, and signing in: sets the `diphy_session` cookie and goes to `next` |
| `POST /logout` | ends the session |
| `GET /api/labs/session` | who is signed in: `{"name"}` |
| `GET /api/labs/tools` | the tool registry (available and planned) |
| `GET /api/labs/devices` | every radio: online, connected, assigned tool, lease, the tool's status report |
| `PATCH /api/labs/radios/{name}` `{"assigned_to","label","settings","antenna","antenna_ranges"}` | assign a radio to a tool (`""` = free for other apps), rename it, set the tool's settings for it, say which antenna it has (an id from `/api/labs/antennas`) and where that works if not its usual range (`144M-148M, 430M-440M`) |
| `GET /api/labs/antennas` | the antennas a radio can be tagged with, and the ranges they are made for (Hz) |
| `DELETE /api/labs/radios/{name}` | forget a radio that is gone (offline and held by no tool; `409` otherwise). If its host offers it again, it comes back as new |
| `GET/POST /api/labs/hosts`, `DELETE /api/labs/hosts/{id}`, `POST /api/labs/hosts/{id}/scan` | radio hosts (SoapySDRServer addresses) and discovery |
| `GET /api/labs/watches` | the watches (the Planner's tasks that alert), with how many of their entries are on the air (`on_air`) and their alerts of the last day (`alerts_24h`). `booking` is set on one that goes with a booking. With `?hearing=1`, `hearing` says for the others what can hear them: the `radios`, and the `bookings` that do at their times; both empty when nothing does, left out when that cannot be told |
| `PATCH /api/labs/watches/{id}`, `DELETE /api/labs/watches/{id}` | change, pause or delete a watch. For one that goes with a booking, its name, `paused` and deleting it apply to the booking too, and its `query` cannot change (`409`). Same origin only |
| `GET /api/labs/bookings` | the bookings, each with its time now or next (`next`, null when it is over), the watch that alerts on it, and how it is going or last went (`last`: `state` is waiting, listening, recording, done, failed, missed, skipped or yielded (another booking had its radio all the time), with a `note`, when it gave way (`gave`) and the counts of `recordings`, `pictures` and `decodes`). With `?from=&to=`, also `slots`: every time a booking is on in between, with its radio, its `run` once there is one, and when it gives its radio up to others (`gives`: `booking`, `name`, `start`, `end`). Of two bookings on one radio at the same time, the one with the lower `place` goes first |
| `POST /api/labs/bookings` `{"tool","name","settings","start","minutes","repeat","zone","radio","then","alert","accept","first"}` | book a radio for a tool: `settings` are that tool's radio settings for this time (those left out are the radio's own, or the defaults), `repeat` empty, `daily` or `weekly` on the clock of `zone` (`UTC`, `Europe/Brussels`), or minutes or hours from one start to the next (`90m`, `6h`; from `5m` to `168h`, and more than `minutes`), `until` when it stops repeating (RFC 3339: none starts from then on; left out = it goes on), `radio` empty to have one picked, `then` the tool the radio goes to afterwards (empty = back to the one it had, `free` = none), `alert` true for a watch on what it hears, `record` true (Observatory only) to record the whole of its bands' IQ at once, when it starts and as signals come on the air in them: only a radio that takes the whole band at once can have it. For `"tool":"receiver"` also `freq_hz` (the dial), `mode`, `decoder`, `low_hz` and `high_hz` (the passband from the dial, both 0 = the mode's own), `pick_hz` (where a text decoder listens in it) and `trigger` (`time` or `signal`). `first` says whether it goes first over the bookings it shares its radio with (left out = a new one gives way, and one that is changed keeps its place). `409` with the `plan` when no radio can take it, or while a booking on at the same time, on its radio or another, is not in `accept` (ids). Same origin only |
| `PUT /api/labs/bookings/{id}` | the same body, in place of the booking. While it is on, only its name, `minutes`, `until`, `then`, `alert`, `record` and `first` can change (`409` otherwise). Same origin only |
| `POST /api/labs/bookings/{id}/skip` `{"start","undo"}` | leave out the time that starts at `start`; one that is on stops, and what it recorded is kept. `undo` puts back one that was left out. When its radio is booked for something else by then, the answer is `200` with the `overlaps` and whether it goes `first`, else `204`. Same origin only |
| `POST /api/labs/bookings/plan` | the same body, without booking (`?change=<id>` for one that would replace a booking): the radio it would have, every radio with how its antenna suits (`fit`) why it cannot (`why`) and what else has it then (`busy`), the bookings on at the same time (`overlaps`; for one on its own radio, `shared` is true, `first` says whether the new one goes first, `both` is the time they share and `never` that it would then never have the radio), `never` when the new one would never have it, and for a repeat with an `until` how many `times` it is on and the `last` one |
| `PATCH /api/labs/bookings/{id}` `{"paused"}` | pause or resume a booking, and the watch that alerts on it. Paused, it takes no radio, and one that is on stops. When its radio is booked for something else by then, resuming answers `200` with the `overlaps` and whether it goes `first`, else `204`. Same origin only |
| `DELETE /api/labs/bookings/{id}` | delete a booking; one that is on stops, and what it recorded is kept (same origin only) |
| `POST /api/labs/runs/{id}` `{"state","note","recordings","pictures","decodes","file"}` | the Receiver says how a booking is going; the counts are added |
| `GET /api/labs/activity?limit=&booking=&watch=&task=&tool=&made=` | what the tasks did, the latest first (30, at most 200), of every one or of one booking or watch: each time a booking was on, with its `run`, and each stretch in which a watch had the Observatory record. `files` is what it captured (`kind` is recording, picture, iq or pass; `url`; for a pass the id to ask Satellites for), at most the latest 60 of `total`. `more` says there are earlier ones. `task` is in the task's name, `tool` is any of these tools, and `made` leaves the times that made any of these: `recording`, `picture`, `iq`, `data` (what was decoded or heard); `tool` and `made` are comma-separated |
| `POST /api/labs/tools/{id}/heartbeat` | a tool checks in (its page URL, radio settings it needs, radio statuses) and gets the radios assigned to it, or lent to it for a booking (with the booking's settings; `booking` holds the Receiver's job) |
| `POST /api/labs/devices/register` | a tool registers a device it attaches itself (simulator, agent scanners) |
| `POST /api/labs/events` | a tool sends events |
| `POST /api/labs/leases` `{"device","holder","mode"}`, `DELETE /api/labs/leases/{device}?holder=` | take or return a radio (`409` if someone else holds it) |
| `GET /api/labs/entities?ident=&note=&kind=&source=&app=&mod=&q=&lo=&hi=&bw_lo=&bw_hi=&min_heard=&tag=&hide=&since=&first_since=&sort=&dir=&limit=&offset=&counts=1` | entities with their tags and notes (kind, source, app, mod, tag and hide comma-separated, `!value` to leave one out, `none` for no app or modulation; ident = yes or no (identified by someone), note = yes or no (has a note); `q` also searches identifications and notes; `lo`/`hi` and `bw_lo`/`bw_hi` in Hz; `tag` = has any of these, `hide` = has none; `since` = heard since, `first_since` = first heard since; `sort` = last, first, freq, name, heard, bw, app, mod or source, `dir` = asc or desc; `counts=1` adds how often each was heard) |
| `GET /api/labs/entities/facets?…` | with the same filters: how many entities each identification, note, kind, application, modulation, tool and tag would leave, histograms of frequency and bandwidth (log scale), and every tag in use |
| `GET /api/labs/entities/{id}/band?since=24h&rows=&cols=&lo=&hi=` | for a band saved from the Observatory (or `lo`–`hi` in it, zoomed in on): which frequencies in it were on the air, and when. `cells` are `[row, col, minutes on the air, best SNR]` on a grid of `rows` stretches of `row_s` seconds from `from` by `cols` slices of `lo`–`hi`; `signals` are the frequencies seen (frequency, width, identity, minutes on the air, times it came on the air, best SNR, first and last heard) |
| `GET /api/labs/entities/{id}/suggest` | what its neighbours on the frequency and the entries of the same name are tagged and identified as, and the neighbours' ids |
| `GET`, `POST /api/labs/views`, `DELETE /api/labs/views/{id}` | the team's saved Logbook views: `{"name", "query", "by"}` (same origin only to change) |
| `POST /api/labs/tags/rename`, `/api/labs/tags/delete` | `{"from", "to", "by"}` renames a tag everywhere (merging); `{"tag", "by"}` deletes it; both noted in the history |
| `GET /api/labs/entities.csv?…` | with the same filters and order: the entities as a spreadsheet (at most 50,000) |
| `POST /api/labs/entities/tags` | `{"ids": [1, 2], "add": ["favorite"], "remove": ["unknown"], "by": "Sam"}`: tag entities, noted in their history (same origin only); answers with their tags |
| `POST /api/labs/entities/notes` | `{"ids": [1], "label": "Schiphol ATIS", "note": "…", "fill": false, "by": "Sam"}`: what entities are identified as and their note (fields left out stay; `fill` puts a label only where there is none), noted in their history (same origin only); answers with their notes |
| `GET /api/labs/entities/{id}?tz=` | one entity, how often it was heard, and when (weekday × hour in time zone `tz`), its tags, notes and history |
| `GET /api/labs/events?since=24h&kinds=signal.new,signal.identified&source=&entity=&lo=&hi=&watch=&task=&tool=&limit=` | the timeline, newest first (`!kind` in `kinds` leaves a kind out). For the Planner's alerts (`source=watch`): `watch` is one task's, `task` is in the task's name, `tool` is the tools that heard what they are about, comma-separated |
| `GET /api/labs/summary`, `/api/labs/health` | event counts for the last day, entities on record, first heard and heard in that day; database, TimescaleDB and uptime |

