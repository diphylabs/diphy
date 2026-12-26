# Data model

PostgreSQL / TimescaleDB, migrated automatically.

The database is PostgreSQL 17 with TimescaleDB 2.32.3 (the `db` image: the files of `timescale/timescaledb:2.32.3-pg17` alone, on the same Postgres and Alpine, so about 120 MB to download in place of 570 MB). It keeps the name `observatory` and the `pgdata` volume, so existing data carries over.

Platform:

- **devices**: one row per radio (local or agent), with its configuration and the antenna it is tagged with.
- **bookings**: one row per booking: the tool it is for, its settings for that tool, name, start, length, repeat and the time zone it follows, the radio, the tool the radio goes to afterwards, the frequencies it covers, whether it is paused, and who made it. The Planner shows it as a task at set times. For the Receiver also the dial frequency, mode, decoder and passband, and what starts the recording (the time or a signal). A single one is deleted 14 days after it was on. A booking's alerts are a row in **watches** that points to it (`booking_id`).
- **booking_runs**: one row each time a booking is on: start and end, radio, state, a note when something went wrong, how many recordings, pictures and decodes it made, and the last file. Kept 90 days.
- **entities**: things tools report about, keyed like `observatory/signal/42`.
- **events**: what happened to them and when (hypertable when TimescaleDB is available).
- **labs_oauth_grants**: one row per app let in over MCP: who let it in, the app's name and where it returns to, what it may read, when it was let in and last used. Deleted when it is disconnected, when the user gets a new password or is removed, and when it goes unused for 30 days.
- **labs_oauth_tokens**: SHA-256 hashes of the apps' codes and tokens, never the tokens, with when each runs out and was used.
- **labs_settings**: Labs' own settings by name: whether MCP is turned on.

Observatory:

- **signals**: one row per tracked emitter. It holds centre frequency, occupied bandwidth (−26 dB), peak, average and last level, noise floor, SNR, duty cycle, hit and sweep counts, service, band, label, modulation, first and last seen, and analyst notes. Detections from different devices merge into the same signal by frequency.
- **observations**: rate-limited measurements of each signal over time.
- **sweeps**: per-minute summaries of each scanner segment (frame count, bins, median floor, detections).

Aircraft:

- **aircraft**: one row per ICAO address. It holds registration, type, type name and wake category from the aircraft database, the country of its address block, the last callsign and emitter category, first and last seen, and running totals: flights, messages, highest altitude, farthest range.
- **aircraft_flights**: one row per continuous stretch of reception. It holds callsign and the airline behind it, squawk, start and end, messages, positions, lowest and highest altitude, farthest range, strongest signal, the radios that heard it, any emergency, and whether it is still open.
- **aircraft_positions**: the track, at most one point per aircraft per 10 s unless it turns or climbs (hypertable when TimescaleDB is available, retention `POSITIONS_RETENTION_DAYS`).

Vessels:

- **vessels**: one row per MMSI. It holds the class (A, B, base station, aid to navigation), and the name, call sign, IMO number, ship type, size, draught and destination it last reported. It also keeps first and last seen, and running totals: passages, messages, farthest range.
- **vessel_passages**: one row per continuous stretch of reception. It holds name, destination, start and end, messages, positions, top speed, farthest range, strongest signal, the radios that heard it, and whether it is still open.
- **vessel_positions**: the track, at most one point per 30 s while moving (or on a turn) and per 10 minutes while still (hypertable when TimescaleDB is available, retention `POSITIONS_RETENTION_DAYS`).

Drones:

- **drones**: one row per drone, keyed by its ID (`serial:`, `reg:`, `utm:`, `session:`) or its Bluetooth address when it sent none. It holds the ID and its kind, the aircraft type, a registration it sends besides its serial, the operator ID, its last Self-ID description, its EU class, its last Bluetooth address, first and last seen, and running totals: flights, messages, highest, farthest.
- **drone_flights**: one row per continuous stretch of reception: ID, operator, description, start and end, messages, positions, highest above takeoff, highest altitude, top speed, farthest from the receiver and from its pilot, where its pilot was, the radios that heard it, any emergency, and whether it is still open.
- **drone_positions**: the track, with the pilot's position at each point: at most one point every 2 s while it moves and every 30 s while it hovers, or when its status changes (hypertable when TimescaleDB is available, retention `POSITIONS_RETENTION_DAYS`).

Satellites:

- **satellite_elements**: the newest element set of each satellite: its two lines, epoch, where it came from (celestrak, upload, bundled, simulator).
- **satellite_catalog**: the catalogue as edited: each satellite's downlinks (frequency, width, modulation, decoder, SatDump pipeline, recording rate), whether it was edited or added, and by whom.
- **satellite_passes**: one row per pass recorded: satellite, downlink, radio, rise, highest and set, highest elevation and directions, day or night, status (recording, decoding, done, empty, failed), the signal's peak and mean and its course through the pass, picture lines decoded, the products (pictures with their previews, audio, data files), whether the recording was kept, and SatDump's last lines.
- **satellite_choices**: the passes someone chose to record or skip.

Science:

- **science_spectra**: one row per hydrogen-line integration. It holds the radio, the end time and length, the channels (ON / OFF − 1 as float32), noise, peak and its frequency, S/N, line area, and where the antenna pointed (RA, Dec, l, b) with the correction to the local standard of rest.
- **science_echoes**: one row per meteor echo: transmitter, start, duration, strength, Doppler shift, whether it was cut as too long, and its picture.
- **science_doppler**: one row per carrier and ten seconds: the Doppler shift (after the reference), as measured, level and S/N.

All three are hypertables when TimescaleDB is available, kept `SCIENCE_RETENTION_DAYS`.

Wildlife:

- **wildlife_tags**: the registry. One row per tag or collar expected: kind (coded or beacon), Motus ID and the maker's ID, label, species, project, frequency, a coded tag's offset, three gaps and burst interval, a collar's usual and mortality rates, notes.
- **wildlife_transmitters**: one row per tag or beacon heard, keyed `motus/<id>`, `tag/<id>` or its learned key: frequency, gaps and burst interval or rate, first and last heard, and running totals: detections, hits, strongest signal.
- **wildlife_detections**: one row per continuous stretch of hearing one: start and end, hits, strongest signal and when, the lowest and highest beacon rates, whether it was in mortality mode, the radios that heard it, and whether it is still open.
- **wildlife_hits**: each burst of a coded tag, and a beacon's pulses ten seconds at a time: time, radio, SNR, level, frequency, rate (hypertable when TimescaleDB is available, retention `WILDLIFE_RETENTION_DAYS`).

