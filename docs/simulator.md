# Simulator

Run a station with no radios:

```bash
RADIO_HOSTS="Simulator=radios-sim:55132" docker compose --profile all --profile sim up -d --build
```

The simulated radios also carry ADS-B. Six aircraft circle `RECEIVER_LAT`/`RECEIVER_LON` (Amsterdam if unset) at 18–120 km, sending real Mode S squitters with identification, position and velocity. Assign a simulated radio to **Aircraft** to try the map. Their ICAO addresses (F0D101–F0D106) come from an ICAO-reserved block, so they never match a real aircraft.

They carry AIS too: five class A ships (one moored), a class B yacht, a buoy and a base station around the same point, sending real GMSK/HDLC frames on both channels. Assign a simulated radio to **Vessels** to try its map. Their MMSIs use MID 200, which is not allocated to any country, so they never match a real ship (and show no flag).

And they carry signals for the **Receiver**, to watch on the waterfall, listen to and decode. There are three simulated radios (`sim-a`, `sim-b`, `sim-c`), so one can stay on the Receiver while the others are on Aircraft and Vessels:

| Signal | Where | In the Receiver |
|---|---|---|
| FM stations in stereo with RDS: *DIPHY FM* (pop), *SPECTRUM* (calm music) and *TESTCARD* (400 Hz left, 1 kHz right, then both; time pips on the minute) | 98.0, 97.2 and 98.9 MHz | wide FM (the **FM broadcast** preset, or where the Receiver starts). **Station** shows the RDS name, radio text, programme type and clock time |
| AM stations playing music | 648 and 1215 kHz | AM (**Medium wave**) |
| APRS: a home station, a car driving circles, a weather station and a digipeater, about once a minute each | 144.800 MHz | decoder **APRS / packet** (**2 m amateur**) |
| Pager messages (POCSAG 1200, text and numeric) every 30 s | 439.9875 MHz | decoder **Pagers** (**70 cm amateur**, at its top edge) |
| Two temperature and humidity sensors (Nexus-TH), every 45 and 50 s | 433.92 MHz (+14 and −21 kHz) | decoder **Sensors** (**ISM 433 MHz**), or assign the radio to the **Sensors** tool |
| A Morse beacon at 18 wpm, with the locator of the reference point | 14.040 MHz | CW, decoder **Morse (CW)** (**20 m amateur**) |

And for **Science**:

| Signal | Where | In Science |
|---|---|---|
| The hydrogen line: the noise rises a few percent in three clouds whose velocities and strengths follow sidereal time, as a fixed dish sees the Galaxy drift by | 1420.406 MHz | **Measurement → Hydrogen line** |
| Meteor echoes of a distant carrier: short pings and now and then a long one, about 20 an hour in the evening and 80 before dawn | 143.050 MHz | **Measurement → Meteor echoes** |
| A carrier whose frequency moves by a fraction of a hertz over the day, with 30 and 7 minute waves, and fades at night | 10 MHz | **Measurement → Ionosphere** |

And for **Drones**: three drones broadcast Remote ID over Bluetooth LE on all three advertising channels (2402, 2426 and 2480 MHz), as real packets (GFSK, whitened, with their CRC). One circles a roof about 1.5 km north-east of the reference point, one surveys a field 2.4 km west, and one flies out and back 1.6 km to the south-east; each sends its pilot's position. They fly for 10 to 25 minutes and are then switched off for 8 to 20, so flights come and go. Their IDs start with Q, which no manufacturer or authority uses. The simulated radios now tune up to 2.5 GHz.

And for **Satellites**: three made-up weather satellites, *DIPHY SIM-1*, *-2* and *-3* (catalogue numbers 99901–99903, which no real satellite has), circle the Earth in polar orbits about 820 km up, in three planes, and send APT as the NOAA satellites did until 2025: on 137.1, 137.62 and 137.9125 MHz, a 2400 Hz subcarrier carrying two picture channels on FM. The picture is a made-up Earth under the satellite (sea, land, ice, clouds that drift, dark at night in the visible channel). The simulator works out where they are with SGP4 on the same element sets the tool uses, so their passes, Doppler shift and strength follow what the tool predicts, and a simulated radio given to Satellites records them and SatDump decodes their pictures. A pass over the reference point comes every hour or two. Simulated radios record only these, and real radios never.

The music is made up as it plays, from chord progressions, so there are no audio files. Stations, sensors and pagers all follow the wall clock (weather and sensor readings follow the time of day), so every simulated radio hears the same thing at the same time. As with the ships, nothing can be mistaken for a real station. The callsigns (Q0SIM, Q1LAB, Q2WX, Q3DIG) start with Q, a prefix no country has. RDS PI codes use country code 0, which is not assigned. What the Receiver decodes from them goes to the Logbook like real traffic.
