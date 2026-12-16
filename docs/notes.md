# Notes

- **Reception and the law.** Receiving is not the same everywhere. In Belgium, article 124 of the Electronic Communications Act (13 June 2005) forbids deliberately taking note of communications not meant for you, identifying the people in them, and storing, disclosing or using them, without the consent of everyone involved. Pager messages, two-way radio (PMR, business DMR), ACARS and recordings of them fall under it, and decoded tyre sensors and private aircraft or yacht tracks are personal data under the GDPR. Transmissions meant for anyone (broadcast, amateur radio, ADS-B, AIS, NAVTEX) are a different matter. A station keeps everything it hears, so what it may keep is left to whoever runs it. Retention (`EVENTS_RETENTION_DAYS`, `POSITIONS_RETENTION_DAYS`) limits how long it is kept. This is not legal advice.
- **Levels are uncalibrated dB.** `rtl_power` and `hackrf_sweep` report relative power that depends on gain and device. The UI colour scale adjusts to the data.
- **Detection.** For each sweep, the noise floor is estimated as a low percentile of nearby blocks, so wide OFDM carriers don't raise their own floor. Runs of bins above floor + threshold become detections, and dips of 12 dB or more split adjacent channels apart. The tracker associates detections across sweeps and devices.
- **Identification** (`internal/core/ident`) scores about 50 emission profiles: HF modes such as NAVTEX, FT8/FT4/WSPR, weather fax, time signals, DRM, AM, SSB, CW and HFDL, and VHF/UHF ones such as FM, DAB, DVB-T, LTE, GSM, TETRA, DMR-family, AIS, ACARS, VDL2 and ADS-B. Each signal's score uses:
  - where it sits (allocation, or an exact channel or dial frequency);
  - its −3/−20/−26 dB widths and spectral shape (carrier, flat OFDM top, rounded);
  - whether it is continuous or bursty, and whether it sits on the channel raster;
  - its IQ fingerprint, when one has been captured.

  The best profile names the signal when its score reaches 45. Otherwise it falls back to the allocation, or *Unidentified*. The UI badge shows the source: **IQ**, **≈** (spectrum) or **band**. Hover a label for the score, the candidates and the IQ result.
- **IQ fingerprinting** (`internal/core/iq`): **ID** in the study table, or `iq_identify: true` on a scanner for automatic captures of new or uncertain signals, pauses that scanner's sweep for ~1 s. It records the signal with `rtl_sdr` / `hackrf_transfer` and measures:
  - occupied bandwidth and carrier line;
  - envelope kurtosis and duty;
  - FM-discriminator FSK levels and shift;
  - symbol rate (cyclostationary lines);
  - PSK order (power-law lines), and QAM against QPSK from the spread of the symbol amplitudes (matched filter, noise taken out);
  - OFDM useful-symbol length (cyclic-prefix correlation);
  - chirps (one steady frequency sweep rate, as LoRa sends), with the spreading factor when the sweep fits LoRa's;
  - single sideband (speech leans towards its suppressed carrier: USB or LSB).

  Each result carries a confidence from how clearly its deciding test passed and how strong the signal is. Below 40 % the capture is called *Unknown*, with the class it would have been as a guess: unknown rather than wrong.

  With agents, the capture and analysis run on the agent machine. This is a clean implementation from the public standards.
- **IQ recordings.** When a capture is of a signal in the Logbook, the Observatory keeps its samples as SigMF (`RECORDINGS_DIR`, the `iq` Docker volume; the oldest go first beyond `IQ_RECORDINGS_MAX_MB`): 8 bit IQ as the radio gave it (`cu8` from an RTL-SDR, `ci8` from a HackRF or SoapySDR), with metadata on the radio, the tuning and the signal (its label and who gave it, service, modulation, SNR and the IQ fingerprint). The entry shows each one under *What happened* with a SigMF download, and **Record IQ** on the entry records it again while it is on the air. **Export IQ** in the Logbook downloads the recordings of the signals shown as one SigMF archive, with what the Logbook says of each: its *Identified as* label (which becomes `core:label`), the note and the tags. A watch with **Record its IQ** ticked records automatically: Labs tells the Observatory which signals and bands the watch covers (`/api/labs/recording-rules`, read every 15 s), and the Observatory queues a capture, ahead of its automatic ones, the moment one of those signals comes on the air, new or back after going quiet. A band the watch names brings every signal that comes on the air in it, logged or not; those recordings go on the band's entry, and Export IQ on a band brings them. Each watch records at most its number an hour (6 unless set, up to 60). With agents, the samples come back from the agent machine, only for signals in the Logbook.
- **Labels:** double-click a label to rename it. Your label is then never overwritten by automatic identification; clear it to hand the signal back.
- **Clean-up of noise signals** stored before the detection fixes: `observatory prune-noise` reports what it would delete, and `observatory prune-noise -apply` deletes it (in Docker: `docker compose exec observatory observatory prune-noise`). It removes signals whose average SNR is below 15 dB, unless you labelled or annotated them.
- **Scan plan (radios assigned in Labs).** One survey bin width does not suit every service: a 16 kHz FSK burst in a 78 kHz bin loses ~7 dB, and a full 24–2000 MHz sweep comes back to each frequency only every 5–10 s for a 10 ms look. So diphy-soapy runs a plan of layers in one process:
  - the **survey**: the radio's ranges at its bin width, swept continuously;
  - **band layers** you add to *Ranges* with their own bin width, such as `169M-170M:5k` (or `169M-170M:5k:10s`): each is swept at that width every 3 s (or as given), between the survey's hops, taking at most half the radio's time. The survey's bins inside a band layer are dropped, so each frequency has one owner;
  - **two detectors per look**: the mean of the FFT frames (continuous signals) and their maximum (short bursts, which the mean dilutes);
  - **two hop grids, half a hop apart, one picked at random for each pass.** DC residue, IQ images and hop-edge steps follow the grid; real signals do not. A new signal from a scan plan is only stored once seen on both grids, or on a **revisit**: as soon as a candidate appears, diphy-soapy is asked to look again from a hop centred elsewhere, which confirms a real signal within seconds.
- **Scoring detection changes**: list the emitters and spurs you know at your site in `config/groundtruth.yaml` and run `docker compose exec observatory observatory score -truth /app/config/groundtruth.yaml -since 24h`. It reports which emitters were found, which spurs were stored anyway, and how many other signals appeared.
- RTL-SDR hop edges and centre spurs can produce weak false detections. Keep `crop` at 20 % or more and adjust `threshold_db` if needed.
- **SoapyRemote client 0.5.3.** dump1090 reads 16-bit samples, and the radios send 8-bit ones. Debian's SoapyRemote 0.5.2 client widens them without scaling, so signals arrive 48 dB too weak. The Aircraft and Vessels images therefore use the 0.5.3 client built alongside the patched server.
- Tests: `go test ./...` from the repository root.
