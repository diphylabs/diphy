// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: the How-to guides. Every app has one, in the same six parts. Its header's
// Guide button (a book) opens the app's page in the Handbook (/handbook/, in its own tab, so the
// app keeps running); the ? key opens the same guide as a card over the app.
//   Howto.button(id, mount)  puts the Guide button for guide id where mount is
//   Howto.open(id)           opens the card    Howto.html(id)  its sections, for the Handbook
//   Howto.page(id)           the guide's address in the Handbook
(function () {
  const k = (...keys) => keys.map(x => `<kbd>${x}</kbd>`).join(' ');
  const ASK = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘K' : 'Ctrl+K'; // ask the Assistant (ui/diphy.js)

  // Each guide: what it is for, getting started (steps), on the screen (area → what it
  // shows), things to try (task → how), keyboard (keys → action), if something is wrong
  // (symptom → what to do).
  const GUIDES = {
    labs: {
      name: 'Diphy Labs', path: '/',
      for: 'The home of the station: which tools are working, the radios they share, and the latest of what was heard. Every tool here uses the same radios and adds to one record.',
      start: [
        'New here? <a href="/#tour">Take the tour</a> of the home page. It shows the radios, the System tools, the Tools, the connectors and the Handbook one at a time.',
        'Look at <b>Tools</b>: working tools come first; a grey card says what is missing, such as a radio.',
        'Open a tool from its card. The <b>Receiver</b> plays the air, <b>Aircraft</b> maps planes, the <b>Observatory</b> shows the whole spectrum, the <b>Logbook</b> searches what was heard.',
        'The <b>bell</b> in the header counts new alerts. Open it to see what happened in the last 24 hours.',
      ],
      screen: [
        ['Radios pill (next to the name)', 'How many radios are connected. Click it, or press <b>R</b> on any page, to see which tool uses each radio, change that, add radio hosts and see the server.'],
        ['System', 'Labs itself: the <b>Logbook</b>, the <b>Planner</b>, and <b>Radios</b> with how many are connected and in use (click it to open the radios menu).'],
        ['Tools', 'One card per tool, with what it sees right now (the spectrum Observatory sweeps, aircraft overhead, the frequency the Receiver is on).'],
        ['Connectors', 'What links the station to something outside it, with no radio: the flight, vessel, amateur, weather and science networks this station can feed, messaging for alerts, and the <b>Assistant</b>, which answers questions about the station from this Handbook.'],
        ['Available to install', 'Tools and connectors this station does not have yet. Hover one to see what it does. To add it, run <code>./setup.sh</code> again and tick it.'],
        ['Bell (in the header)', 'Alerts from the last 24 hours: aircraft and drone emergencies, vessels in distress, collars in mortality mode, exposure above the limits, and what the <b>Planner</b> saw. The number is what came since you last opened it, red when one is an emergency.'],
        ['View', 'Theme (Midnight, Daylight) and the signal colours, for every page.'],
      ],
      try: [
        ['Give a radio to a tool', 'Radios pill → the radio → <b>Used by</b> → pick the tool. It switches over in a few seconds; nothing restarts.'],
        ['Change what a radio does', 'Radios pill → the radio → <b>Settings for …</b> (ranges, gain, start frequency, location).'],
        ['Say which antenna a radio has', 'Radios pill → the radio → <b>Antenna</b>. Labs picks a radio for a task by it.'],
        ['Add a radio on another computer', 'Radios pill → <b>Radio hosts</b> → name and <code>host:55132</code> → Add.'],
        ['Put the tools in your order', 'The six-dot grip beside <b>Tools</b> → drag the cards, or focus one and use ← → (Home, End). <b>Done</b> keeps the order in this browser; <b>Reset order</b> goes back to working tools first.'],
        ['Get alerts while away from this page', 'Bell → <b>Notify me</b>. Everything the bell counts then also comes as a browser notification, in this browser, while any Labs page is open.'],
      ],
      keys: [[k('R'), 'Radios'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide'], [k('Esc'), 'Close a menu']],
      wrong: [
        ['A tool card is grey with “no radio”', 'Open the radios pill and set <b>Used by</b> on a radio to that tool.'],
        ['“radio offline”', 'The computer serving that radio (its radio host) is not reachable: check it is on and SoapySDRServer is running.'],
        ['“not running”', 'The tool’s service is stopped. With Docker: <code>docker compose up -d &lt;tool&gt;</code>.'],
      ],
    },

    observatory: {
      name: 'Observatory', path: '/tools/observatory/',
      for: 'A spectrum analyser for the whole range, 500 kHz to 2 GHz: it sweeps its radios over and over so you can see how the spectrum looks and how busy each part is. Inside the bands you lock it also tracks and identifies signals, and the ones you <b>log</b> go to the Logbook.',
      start: [
        'The big spiral is the spectrum: low frequencies in the centre, high ones outside. Each square (tile) holds a slice, and the coloured bars are signal levels.',
        'Click a tile to zoom into its band; scroll to zoom where the pointer is; right-click to go back.',
        'Lock a band you care about (<b>L</b>) to study it in the sidebar: its spectrum, waterfall and notes. Signals are tracked and identified inside locked bands, and in the bands, channels and signals saved in the Logbook.',
      ],
      screen: [
        ['Overview strip (top)', 'The whole 500 kHz – 2 GHz at once, with band colours. The bright window is what the spiral shows; drag it to move.'],
        ['Spiral', 'The view you are in, with the band plan’s allocations.'],
        ['Colour by', '<b>Level</b>: how strong each frequency is now. <b>Activity</b>: how often it was busy lately. <b>Hold peaks</b> keeps the highest level seen.'],
        ['Sidebar: Locked bands', 'The bands locked, shared by everyone, each with its own spectrum, waterfall and notes, exportable as JSON or CSV. Under its waterfall, the open band’s signals; a green seal marks the identified ones. The play button opens it in the Receiver. The book logs it: the Logbook keeps a record of when it is busy, without alerts. Pressed again, it takes the band out of the Logbook, with its record and any task on it. The calendar plans a task on it: the Planner opens with all it can do, such as alert you when a signal comes on the air in it (which logs it too), or have a radio watch it at set times. It has a check when a task is on it. Signals have the same book and calendar on their rows.'],
        ['Sidebar: Latest signals', 'The signals in all locked bands, newest first. On each row the padlock locks it, the fingerprint identifies it, and the book puts it in the Logbook, identified or not, and keeps it up to date (again to stop; what is logged stays).'],
        ['Header', 'Live status, the scanners (radios) and what they cover, pause, <b>All bands</b> to jump to a band, and <b>View</b> for the spiral’s settings and colours.'],
      ],
      try: [
        ['Find a band by name', '<b>All bands</b> (or <b>J</b>) → type “airband”, “PMR”, “2 m”… → Enter.'],
        ['See only busy places', 'Colour by <b>Activity</b> (<b>M</b>).'],
        ['Study a band over time', 'Zoom to it and press <b>L</b>: the sidebar shows its spectrum and waterfall.'],
        ['Log what you found', 'Press the book on the signal’s row. To listen and keep its decodes too, open the <b>Receiver</b> on it and save it there.'],
        ['Record a whole band', 'Lock it and press the dot beside its name. All of it is recorded at once for a moment, up to 14 MHz wide on a HackRF and 2 MHz on an RTL-SDR. Download it as SigMF there, or later from the band’s Logbook entry. To take a part of a wider band, drag across that part first.'],
        ['Hear when a band wakes up', 'Lock the band. Press the calendar beside it and pick <b>Alert me, all the time</b>: each signal coming on the air there raises an alert, identified or not, even while the band is busy.'],
        ['Fit more detail on the spiral', '<b>View</b> → Fibonacci tiles, or switch the frequency scale between Log and Linear.'],
      ],
      keys: [[k('Space'), 'Pause or resume'], [k('0'), 'Whole spectrum'], [k('⌫'), 'Back'], [k('←', '→'), 'Pan'], [k('+', '−'), 'Zoom'],
        [k('L'), 'Lock the current view'], [k('M'), 'Level or activity'], [k('\\'), 'Hide the sidebar'],
        [k('V'), 'View'], [k('S'), 'Scanners'], [k('R'), 'Radios'], [k('J') + ' ' + k('/'), 'Find a band'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['The spiral stays empty', 'No radio is sweeping: give one to the Observatory on the home page (radios pill → Used by).'],
        ['Part of the spectrum has no data', 'No radio covers it. A radio’s <b>Settings for Observatory → Ranges</b> sets what it sweeps.'],
        ['Everything looks the same colour', 'Try <b>Activity</b>, or another palette in <b>View</b>.'],
      ],
    },

    aircraft: {
      name: 'Aircraft', path: '/tools/aircraft/',
      for: 'Planes overhead on a live map, from the ADS-B and Mode S messages they send on 1090 MHz, and the drones nearby with their pilots, from the Remote ID they send. Every flight is kept so you can look back.',
      start: [
        '<b>Sky</b> shows the planes as they are heard. The panel says what is overhead or about to pass, where to look, and what is worth a look today.',
        'Click a plane (on the map or in the panel) for its card: where it flies from and to, how high it is, and how often you have seen it.',
        '<b>Collection</b> keeps every type, operator and aircraft this station has heard. <b>Replay</b> plays a past day back on the map.',
      ],
      screen: [
        ['Header', 'How many aircraft, how many have a position, messages per second, the furthest one heard and today’s flights.'],
        ['Map', 'Aircraft, their trails, the receiver and range rings. A ring marks what is worth a look. The altitude colours are in the corner. Drones show as quadcopters, joined to their pilot by a dashed line, when a radio is set to Drones.'],
        ['Overhead', 'The next plane to pass near you, seen as if you lay on your back: which way to look, how high in the sky, and when.'],
        ['Worth a look', 'Emergencies, military aircraft, aircraft circling, types rare here and, from the second week, types heard for the first time.'],
        ['Card', 'One aircraft: its usual route, altitude over time, your sightings by month, earlier flights and the technical details. <b>Tell me when it’s back</b> makes a task in the Planner.'],
        ['Collection', 'Types by family, with gaps for those not seen yet, then operators and single aircraft. Click a type or an operator for its aircraft.'],
        ['Replay', 'A day on the map, with its moments (the rarest, the farthest, the busiest hour) and all its flights.'],
        ['Radios', 'What each radio is doing, and the area it has heard aircraft in.'],
        ['View (the colour band)', '<b>Labels</b>, <b>Trails</b>, <b>Drones</b> and <b>Fit all</b> for the map, the theme and colours.'],
      ],
      try: [
        ['Find a flight', 'Press <b>/</b> and type a flight, registration, airline or type. In <b>Collection</b> it searches every aircraft ever heard.'],
        ['See all aircraft at once', 'View → <b>Fit all</b>, or press <b>F</b>.'],
        ['Look at yesterday', '<b>Replay</b> → press play, or click a moment. Click a plane to pick it out.'],
        ['Follow a drone', 'Click a drone or its pilot to open it in <b>Drones</b>, with its flights.'],
      ],
      keys: [[k('F'), 'Fit every aircraft'], [k('L'), 'Labels on or off'], [k('D'), 'Drones on or off'], [k('/'), 'Search'], [k('Space'), 'Play or pause (Replay)'], [k('R'), 'Radios'], [k('Esc'), 'Unselect or close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['The route looks wrong', 'Routes come from a list of callsigns kept by volunteers. Airlines change them, so one may be out of date; a route the plane is clearly not on is not shown.'],
        ['A day cannot be played', 'Positions are kept for 14 days unless the station is set otherwise. The flights themselves stay.'],
        ['No aircraft', 'The radio needs a 1090 MHz antenna with a clear view of the sky. Check the radios menu says “decoding”.'],
        ['Aircraft without a position', 'Normal at first: a position needs two messages. Setting the antenna location (radio settings) helps.'],
        ['Distances look wrong', 'Set the antenna location in <b>Settings for Aircraft</b> on the home page.'],
      ],
    },

    vessels: {
      name: 'Vessels', path: '/tools/vessels/',
      for: 'Ships nearby on a live map, from the AIS messages they send on 161.975 and 162.025 MHz: name, type, size, speed, course and where they are heading. Every passage is kept so you can look back.',
      start: [
        '<b>Water</b> shows the ships as they are heard, coloured by type. The panel says which one passes by next, where to look, and what is worth a look today.',
        'Click a ship (on the map or in the panel) for its card: where it is going, how big it is, how deep it sits, and how often it has been here.',
        '<b>Collection</b> keeps every type, flag and ship this station has heard. <b>Replay</b> plays a past day back on the map.',
      ],
      screen: [
        ['Header', 'How many ships, how many are moving, messages per minute, the furthest one heard and today’s passages.'],
        ['Map', 'Ships, their trails, buoys and base stations, the receiver and range rings. Zoomed in, a hull is as long and as wide as the ship says it is; an outline lies still. A ring marks what is worth a look. The type colours are in the corner.'],
        ['Passing by', 'The next ship to pass near you, drawn on the horizon as it looks from your antenna: which way to look, how far, and when it is closest.'],
        ['Worth a look', 'Distress beacons, ships in trouble, the biggest yet, military and cruise ships, tall ships, ships with a pilot alongside or in tow, types rare here and, from the second week, first visits of big ships.'],
        ['Card', 'One ship: its destination as the crew entered it, its size beside things you know, its visits by month, earlier passages and the technical details. <b>Tell me when it’s back</b> makes a task in the Planner.'],
        ['Collection', 'Types, with gaps for those not seen yet, then flags and single ships, which <b>Longest</b> draws to scale. Click a type or a flag for its ships.'],
        ['Replay', 'A day on the map, with its moments (the biggest, the fastest, the farthest, the busiest hour) and all its ships.'],
        ['Radios', 'What each radio is doing, and how far it has heard ships in each direction.'],
        ['View (the colour band)', '<b>Labels</b>, <b>Trails</b>, <b>Stations</b> and <b>Fit all</b> for the map, the theme and colours.'],
      ],
      try: [
        ['Find a ship', 'Press <b>/</b> and type a name, MMSI, call sign, type or destination. In <b>Collection</b> it searches every ship ever heard.'],
        ['Hide buoys and base stations', 'View → untick <b>Stations</b>.'],
        ['Look at yesterday', '<b>Replay</b> → press play, or click a moment. Click a ship to pick it out.'],
      ],
      keys: [[k('F'), 'Fit every ship'], [k('L'), 'Labels on or off'], [k('/'), 'Search'], [k('Space'), 'Play or pause (Replay)'], [k('R'), 'Radios'], [k('Esc'), 'Unselect or close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['The drawing does not look like the ship', 'AIS says what type a ship is, not what it looks like: each drawing shows a usual ship of that type.'],
        ['The destination or size is odd', 'The crew types them in, and not always with care.'],
        ['A day cannot be played', 'Positions are kept for 14 days unless the station is set otherwise. The passages themselves stay.'],
        ['No ships', 'AIS reaches about 40 km from a high antenna, less from a low one: the radio needs a 162 MHz antenna with a view of the water. Check the radios menu says “decoding”.'],
        ['A ship without a name', 'Normal at first: ships send their name every 6 minutes, their position every few seconds.'],
        ['Distances look wrong', 'Set the antenna location in <b>Settings for Vessels</b> on the home page.'],
      ],
    },

    sensors: {
      name: 'Sensors', path: '/tools/sensors/',
      for: 'The small radios around you: weather stations, tyre pressure sensors, energy and water meters, doorbells, remotes and alarm sensors on 433, 868 and 915 MHz, decoded by rtl_433. Each one shows what it reports now, and its readings are kept so you can see them over hours and weeks.',
      start: [
        'The page shows what is heard now, a card each: the value, where it is heading and the last 24 hours. The two buttons on the right turn the cards into a list.',
        'Give one a name with the pencil beside it (“Garden”, “Freezer”), and press its star to keep it at the top, under <b>Favorites</b>.',
        'Click a sensor for its charts.',
      ],
      screen: [
        ['Favorites', 'Those with a star. One that goes quiet stays, with how long it has not been heard. The star and the name are those of the Logbook, so a sensor is called the same in all of Labs.'],
        ['Compare', 'Your favorites in one chart: temperature, humidity, power and more, over 6 hours to 30 days. Hover to read them all at once. Click a name in the table to take its line out or put it back.'],
        ['The others', 'By kind. <b>Now</b> is the last 30 minutes; pick <b>24 h</b>, <b>7 d</b>, <b>30 d</b> or <b>All time</b> for everything heard since. The tyre sensors of passing cars share one line: click it to see them.'],
        ['Detail', 'A tile per value: pick one for its chart (6 h to 30 days; hover for the exact reading). Rain and meters are bars, how much in each hour or day. A door or window shows when it was open. The model, id, frequency and signal are under <b>Technical details</b>. Drag its left edge to resize it.'],
      ],
      try: [
        ['Compare your rooms', 'Star two or more temperature sensors, then <b>Compare</b> → <b>7 d</b>. The table under the chart has the lowest, highest and average of each.'],
        ['Find a sensor', 'Press <b>/</b> and type a name, model, id or channel, or pick a kind. Choose <b>All time</b> for one heard long ago.'],
        ['Tell two alike apart', 'Warm one in your hand or open its door, and see which value changes.'],
        ['Keep an eye on a freezer', 'Star its sensor: its card says when it goes quiet or its battery runs low.'],
      ],
      keys: [[k('/'), 'Filter'], [k('F'), 'Star the open sensor (again to take it off)'], [k('←') + ' ' + k('→'), 'Read a chart, when it is focused'], [k('R'), 'Radios'], [k('Esc'), 'Close the detail'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['No sensors', 'The radio needs an antenna for the band (a quarter wave is 17 cm at 433 MHz) and the right frequency in <b>Settings for Sensors</b>: 433.92M in Europe and most places, 868.3M for many European devices, 315M or 915M in the Americas. Check the radios menu says “decoding”.'],
        ['A sensor’s id changed', 'Many cheap sensors pick a new id when their batteries are changed. Open it, then <b>New battery, new id?</b> → <b>Link</b>: the new one takes over its name, its star and its earlier readings.'],
        ['A device that is not mine', 'Normal: weather stations and tyre sensors reach well beyond a house. Nothing here can be encrypted traffic: rtl_433 decodes only devices that send in the clear.'],
      ],
    },

    exposure: {
      name: 'Exposure', path: '/tools/exposure/',
      for: 'An estimate of the radio field from mobile networks around the antenna (700–2000 MHz), compared with the exposure limits for the public in Europe (EU 1999/519/EC), the United States (FCC) and China (GB 8702-2014). It shows how far below the limits you are and how that changes over the day. It is not a compliance measurement.',
      start: [
        'Give the <b>Observatory</b> a radio that sweeps up to 2000 MHz (a HackRF on <code>24M-2000M</code>). Exposure reads its sweeps and needs no radio of its own.',
        'Open <b>Calibration</b> (C) and choose the limit to compare with: Europe, the United States or China.',
        'If you know your antenna, enter its gain. With a reading from a calibrated meter next to it, enter the <b>Correction</b> and lower the uncertainty.',
      ],
      screen: [
        ['Cellular field here', 'The estimated field (V/m) over the last 6 minutes, the range it is likely in, and its share of the chosen limit with the worst case.'],
        ['Against each limit', 'Every limit at once, on a log scale: the dot is the estimate, the bar reaches the worst case, the tick is the limit.'],
        ['History', 'The share of the chosen limit over 6 hours to 30 days, with the alert level and the limit as dashed lines.'],
        ['Bands', 'Each cellular band: the field now, over 6 and 30 minutes, its share of the total, how close the radio is to overload, and how much of it was swept.'],
        ['Source and Calibration (header)', 'Which Observatory radio the data comes from, and the settings that turn its readings into a field.'],
      ],
      try: [
        ['See what dominates', 'The <b>Share</b> column: usually one or two base-station bands make most of the field.'],
        ['Check a phone call', 'Make a call next to the antenna and watch the <b>Phones (uplink)</b> rows rise.'],
        ['Get an alert', 'Calibration → <b>Alert at</b>: the Labs timeline gets <code>exposure.high</code> when the average over the limit’s own time (6 or 30 minutes) passes it.'],
      ],
      keys: [[k('K'), 'Calibration'], [k('R'), 'Radios'], [k('Esc'), 'Close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['“No Observatory radio sweeps the cellular bands”', 'In Labs, assign a HackRF to the Observatory and check its ranges reach 2000M.'],
        ['A band shows ⚠ in Radio input', 'A strong nearby transmitter is overloading the radio, so the estimate there reads low. Lower the Observatory radio’s gain (Settings for Observatory).'],
        ['The numbers look far too high or low', 'The antenna gain and noise figure are guesses until calibrated. Compare once with a calibrated meter and enter the difference as the Correction.'],
      ],
    },

    drones: {
      name: 'Drones', path: '/tools/drones/',
      for: 'Drones nearby on a live map, from the Remote ID they broadcast over Bluetooth by law in Europe and the United States: who the drone is, where and how high it flies, and where its pilot stands. Every flight is kept.',
      start: [
        'In Diphy Labs, press <b>R</b> and set <b>Used by → Drones</b> on a HackRF with an antenna for 2.4 GHz (a Wi-Fi antenna will do). An RTL-SDR does not reach 2.4 GHz.',
        'Under <b>Settings for Drones</b>, enter the antenna location so the map shows ranges.',
        'Drones appear as they are heard, with their pilot joined by a dashed line. Click one for its details and the track of its flight.',
      ],
      screen: [
        ['Map', 'Drones coloured by what they report (flying, on the ground, emergency), with a short trail; pilots as small figures; rings at 0.5 to 3 km from the receiver.'],
        ['Live', 'Every drone heard in the last 2 minutes: its ID, type, height, speed, how far it is from its pilot and from you.'],
        ['Details', 'Its ID, registration and operator, the class it declares, its height, altitude, speed and climb, and the pilot’s position. Earlier flights are listed under it.'],
        ['History', 'Flights of the last 6 hours to 30 days, searchable by ID, operator or description. Click one for its stored track and where its pilot stood.'],
        ['Radios (header)', 'Whether the radio hears Bluetooth at all (packets of any kind) and how many were Remote ID.'],
      ],
      try: [
        ['Find the pilot', 'Click a drone: the dashed line leads to its pilot. <b>Pilots</b> (P) hides or shows them.'],
        ['Look back at a flight', 'History → a flight: its track, its highest point and how far it went from its pilot.'],
        ['Check the radio hears Bluetooth', 'Open the radios menu: <b>Bluetooth heard</b> counts every Bluetooth advertisement received, from phones, watches and headphones too. If it stays at 0, check the antenna and the gain.'],
        ['Listen on all channels', 'Settings for Drones → <b>Channels</b> <code>37,38,39</code> takes turns; one is enough, since drones send on all three.'],
      ],
      keys: [[k('F'), 'Fit all'], [k('L'), 'Labels'], [k('P'), 'Pilots'], [k('/'), 'Filter'], [k('R'), 'Radios'], [k('Esc'), 'Close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['No drones', 'Bluetooth Remote ID carries a few hundred metres to a few kilometres. Many drones send Remote ID only over Wi-Fi, which is not received yet. Check <b>Bluetooth heard</b> rises in the radios menu.'],
        ['“an RTL-SDR does not reach 2.4 GHz”', 'Give Drones a HackRF, or another radio that tunes to 2.4 GHz.'],
        ['Drones far away are missed', 'Raise the gain (<code>AMP=1</code> adds 14 dB on a HackRF), or use an outdoor antenna.'],
      ],
    },

    science: {
      name: 'Science', path: '/tools/science/',
      for: 'Measurements of nature by radio, kept over days and years: meteors burning up in the upper atmosphere, the hydrogen of the Milky Way, and the ionosphere rising and falling. Each radio given to Science measures one of them.',
      start: [
        'In Diphy Labs, press <b>R</b>, set a radio’s <b>Used by → Science</b>, and pick its <b>Measurement</b> under <b>Settings for Science</b>.',
        '<b>Meteor echoes</b> need a 2 m antenna; in Europe they come from the GRAVES radar on 143.050 MHz. <b>Hydrogen line</b> needs a dish or horn and an amplifier for 1420 MHz. <b>Ionosphere</b> needs an HF wire and a radio that reaches 10 MHz.',
        'Open the tab for what you measure. Meteors show within minutes, the hydrogen line after the first integration (a minute), the ionosphere after a few seconds.',
      ],
      screen: [
        ['Meteors', 'Echoes this hour and today, the count per hour over a day to a month, and a picture of each recent echo: time across, frequency up, brighter is stronger.'],
        ['Hydrogen line', 'The latest spectrum against velocity, or the average of a period, and every spectrum over time as a waterfall. With location and pointing set, where in the Galaxy the antenna looks.'],
        ['Ionosphere', 'Each carrier’s Doppler shift in hertz and how far above the noise it is, live for 15 minutes, and stored over days.'],
        ['Radios (header)', 'Which radio measures what, its state, and any problem with its settings.'],
      ],
      try: [
        ['Watch a meteor shower', 'Meteors → <b>7 days</b> or <b>30 days</b> around the Perseids (12 August) or the Geminids (14 December): the hourly counts rise for a few nights.'],
        ['See the sky drift by', 'Point the dish south at about 60° up and leave it. Hydrogen line → <b>Over time</b> fills in as the Milky Way passes through the beam; the line is strongest where it crosses the Galactic plane.'],
        ['Steady a faint line', 'Hydrogen line → <b>Average of the period</b>: an hour averaged is eight times quieter than a minute.'],
        ['See dawn in the ionosphere', 'Ionosphere → <b>24 h</b>: the Doppler shift dips negative and then swings as the sun rises over the path to the station.'],
        ['Share the counts', 'Meteors → <b>CSV</b> gives the echoes per hour (UTC) of this month, for meteor networks such as RMOB.'],
      ],
      keys: [[k('1') + ' ' + k('2') + ' ' + k('3'), 'Meteors, hydrogen line, ionosphere'], [k('←', '→'), 'Previous or next tab (on the tabs)'], [k('R'), 'Radios'], [k('Esc'), 'Close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['No meteor echoes for an hour', 'Check the radio says “measuring” and the antenna is for 2 m. GRAVES is heard across Europe but not in the Americas: use another distant transmitter there.'],
        ['Hydrogen line “not seen”', 'The amplifier must be powered (<code>biastee=true</code> under Driver settings for an RTL-SDR Blog dongle) and the dish must point at the sky away from the Sun. Try a longer integration.'],
        ['The carrier wanders by hertz, not tenths', 'That is the radio’s crystal warming up. Give it time, or add a <b>Reference carrier</b> (a local AM station within the sample rate).'],
        ['“settings: …” in the radios menu', 'A setting is out of range: the message says which. Fix it under Settings for Science.'],
      ],
    },

    wildlife: {
      name: 'Wildlife', path: '/tools/wildlife/',
      for: 'Radio tags on animals that pass the antenna or live near it. Birds, bats and insects of the Motus network carry coded tags that send four short pulses every few seconds. Their gaps and the time between them say which tag it is. Tracking collars send one longer pulse at a steady rate, and many send faster when the animal has stopped moving. Every detection is kept, with how strong each burst was.',
      start: [
        'In Diphy Labs, press <b>R</b> and set <b>Used by → Wildlife</b> on a radio with an antenna for 150 MHz (166 MHz in the Americas). An outdoor vertical or a Yagi pointed along a flyway hears tags from kilometres away.',
        'Under <b>Settings for Wildlife</b>, pick the <b>Motus frequency</b> of your region. Enter <b>Collar beacons</b> if you expect collars, as a range or their frequencies.',
        'Import your Motus tag list in <b>Registry</b>, or add tags and collars there, so they are named with their species. Tags not in the registry are still found and learned from their own bursts.',
      ],
      screen: [
        ['Pulse scope', 'Every pulse heard in the last minute, by frequency and time, in the colour of its SNR. Pulses that make up a tag or a beacon are bright and named; the faint ones are noise or tags not heard well enough yet. A shaded line is a carrier, where pulses cannot be seen.'],
        ['Live', 'The tags and beacons heard in the last few minutes: their frequency, burst interval or rate, signal, and its trend over half an hour.'],
        ['Details', 'Click a tag for its code (the three gaps and the burst interval), species and project, the signal of each burst through the detection, and its earlier detections.'],
        ['History', 'Every detection of the last 6 hours to a year: when, how long, how many bursts and when it was strongest. <b>Export CSV</b> saves every burst of the period.'],
        ['Registry', 'The tags and collars you expect, with what they are on. A Motus tag list (CSV) imports in one go.'],
        ['Radios (header)', 'Each radio’s bands, their noise, the pulses found and any carriers in the way.'],
      ],
      try: [
        ['Watch a bird fly past', 'A passing tag rises out of the noise for a few minutes and fades again. Its details chart shows the curve; the strongest burst is when it was closest, or in the beam of a Yagi.'],
        ['Name a tag you learned', 'Click it in <b>Live</b> → <b>Add to the registry</b>: its gaps, interval and frequency are filled in. Add the species and a label.'],
        ['Hear a collar’s mortality signal', 'Add the collar with its usual rate and its mortality rate. When it switches, its row says <b>mortality</b> and the Labs timeline gets an alert.'],
        ['Send your detections on', 'History → <b>Export CSV</b> for the bursts of the period, with Motus IDs, times to a tenth of a millisecond, signal and radio.'],
        ['See only what was found', 'View → <b>Unmatched pulses</b> off (<b>N</b>) hides the noise on the scope.'],
      ],
      keys: [[k('Space'), 'Pause the scope'], [k('N'), 'Unmatched pulses'], [k('L'), 'Names'], [k('/'), 'Filter'], [k('R'), 'Radios'], [k('Esc'), 'Close'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['The scope stays empty', 'Check the radio is decoding in the radios menu. Raise the gain, or lower the <b>Threshold</b> to 5 dB. Tags are faint: an outdoor antenna and a filtered LNA make the most difference.'],
        ['A shaded carrier sits on the Motus frequency', 'Something transmits there all the time, often a computer or power supply near the antenna. Pulses under it cannot be heard. Move the antenna or find the source.'],
        ['A tag shows up twice, once learned and once registered', 'The learned one was heard before it was in the registry. New bursts go to the registered one.'],
        ['“the frequencies watched span …”', 'The Motus frequency and the beacon range do not fit in the sample rate. Set a higher one, or a narrower beacon range.'],
      ],
    },

    receiver: {
      name: 'Receiver', path: '/tools/receiver/',
      for: 'A radio you use in the browser: tune anywhere the radio reaches, listen in FM, AM, SSB and more, decode digital signals such as FT8, APRS, pagers, ships and sensors, and save channels to the Logbook with what is decoded and recorded on them.',
      start: [
        'Open the band menu above the waterfall (or press <b>J</b>) and pick one, or keep <b>Home</b> (the station’s favourite frequency).',
        'Press <b>Start listening</b> on the waterfall (or <b>Listen</b> under Audio). Your browser only plays sound after a click.',
        'Click a bright stripe on the waterfall to tune to it, or press <b>Next signal</b>. The highlighted band shows what you hear.',
      ],
      screen: [
        ['A / B and frequency', 'Two tuned frequencies to switch between (each keeps its mode and passband), and the one you hear. Scroll on a digit to change it, click to type a frequency. Beside it: the tuning step (<b>Auto</b> is the spacing of the channels in that band), <b>Next signal</b>, and what you are on: its name in the Logbook with how often it was heard, or the band and what is usually there; under it the mode and how wide the passband is.'],
        ['Bands, Saved', 'The band menu: search by name, by what is there (“aircraft”, “ships”) or by frequency; beside the list, what each band is for and where it starts. <b>Saved</b>: the channels in the Logbook, which everyone on the station sees, and the scanner.'],
        ['Schedule', 'Has a radio record or decode what is tuned at a set time: it opens the Planner’s form, filled in. A red dot means such a task is on.'],
        ['Spectrum and waterfall', 'Signal strength across the band: now (the spectrum on top) and over time (the waterfall, newest at the bottom, rising). Bright = strong. Click a signal to tune to its middle: the dashed line under the mouse shows where a click lands. Scroll to tune from channel to channel, faster the more you have in view (Shift: one channel at a time); past the edge the radio moves on to the next stretch. Drag to look around without tuning.'],
        ['Zoom', '<b>−</b> and <b>+</b>, with how much is in view between them (click it to see all the radio hears). A strip on top then shows everything the radio hears, with the part in view framed: drag in it to move.'],
        ['Tuner bar and scale', 'Under the waterfall, the passband you hear: drag its sloped sides to make it wider or narrower, its middle to move it. The scale shows frequencies in MHz, the names of saved channels and logged signals (click one to tune, in its mode and width) and the band plan.'],
        ['Demodulation', 'How to turn the signal into sound (FM, Wide FM, AM, USB, LSB, CW, more), the bandwidth in steps, and fine tuning in kHz (0 rounds to the nearest kHz).'],
        ['Audio', 'Listen, Rec (saves a WAV file), the signal meter (the coloured mark is the squelch), volume, and switches for Mute, Squelch (silence when nothing is there) and Noise cut.'],
        ['Decoder', 'A decoder for digital signals and what it decodes, with what the station sends with its sound (RDS, callsigns).'],
        ['Logbook, Receiver', 'Saves the tuned frequency and its passband as a channel in the Logbook. While you are tuned inside a saved channel, what the decoder reads is logged on it, and recordings go to it instead of a download (each switch can be turned off). Then the radio’s centre and data rate.'],
      ],
      try: [
        ['Hear FM radio', 'Bands → FM broadcast → Start listening → click a station.'],
        ['Listen to aircraft', 'Bands → Airband (AM). Switch <b>Squelch</b> on so it is quiet between calls; the slider sets how loud a call must be.'],
        ['Decode APRS or FT8', 'Bands → 2 m amateur (APRS 144.800) or 20 m amateur (FT8 14.074) → pick the decoder. Messages appear under Decoder.'],
        ['Look around while you listen', 'Drag the waterfall, or swipe sideways on a trackpad. <b>Back to…</b> returns to what you were on. Dragging past what the radio hears moves the radio, unless someone else is listening to it.'],
        ['Zoom in on a signal', 'Pinch, or Ctrl + scroll (⌘ on a Mac), with the pointer on it.'],
        ['Keep two frequencies at hand', 'Tune one on <b>A</b>, press <b>B</b> and tune another; <kbd>F</kbd> switches between them.'],
        ['Share what you hear', '<b>Copy link</b>: it opens the Receiver on the same frequency and mode.'],
        ['Adjust the passband', 'Drag the sloped sides of the highlighted shape on the tuner bar (or the edges on the waterfall), or its middle to move it. <b>Bandwidth</b> under Demodulation changes it in steps.'],
        ['Keep a channel', 'Set the passband over the signal, give it a name under <b>Logbook</b> and press <b>Save</b>. Pick a decoder to log what it reads; press <b>Rec</b> to add a recording.'],
        ['Record something later', 'Tune to it and press <b>Schedule</b>: set the start and the end, and press <b>Schedule it</b>. The recording, pictures and decodes are on that frequency’s entry in the Logbook.'],
        ['Receive a weather fax', '<b>Schedule</b> → the frequency from the timetable → <b>Weather fax pictures</b> → <b>Take off 1.9 kHz</b>. Set the clock above the timeline to <b>UTC</b>, as timetables do. It needs a radio and an antenna for shortwave.'],
      ],
      keys: [[k('←', '→'), 'One channel down / up (past the edge, on to the next stretch)'], [k('Ctrl') + '+' + k('←', '→'), 'Smaller / larger step'], [k('Shift') + '+' + k('←', '→'), 'Shift the passband'],
        [k('Shift') + '+' + k('↑', '↓'), 'Wider / narrower passband'], [k('↑', '↓'), 'Zoom'], [k('Ctrl') + '+' + k('↑', '↓'), 'Volume'],
        [k('PageUp', 'PageDown'), 'Move the radio’s centre'], [k('[', ']'), 'Previous / next signal'], [k('{', '}'), 'Squelch down / up'],
        [k('A') + ' / ' + k('D'), 'Squelch auto / open'], [k('1') + '…' + k('0'), 'Modes, in the order shown'], [k('Space'), 'Mute (starts the audio the first time)'],
        [k('N'), 'Noise cut'], [k('Shift') + '+' + k('R'), 'Record'], [k('R'), 'Radios'], [k('S'), 'Scan the saved channels'], [k('J') + ' / ' + k('/'), 'Find a band'], [k('Z') + ' / ' + k('X') + ' / ' + k('G'), 'Waterfall levels: set / keep adjusting / default'],
        [k(',', '.') + ' / ' + k('<', '>'), 'Waterfall floor / top'], [k('V') + ' / ' + k('B') + ' / ' + k('W'), 'Spectrum / band plan / bigger waterfall'], [k('F'), 'Switch VFO A / B'], [k(ASK), 'Ask the Assistant'], [k('H') + ' ' + k('?'), 'This guide']],
      wrong: [
        ['No sound', 'Press <b>Listen</b>; check Mute, the volume and that the squelch is not set too high (switch Squelch off, or D).'],
        ['Only noise', 'Nothing may be on that frequency right now: try another band, or a bright stripe on the waterfall.'],
        ['A decoder shows nothing', 'Decoders only work on their own frequencies: the Decoder section says where each is usually heard.'],
        ['“No radio is assigned to the Receiver”', 'On the home page, radios pill → set <b>Used by → Receiver</b> on a radio.'],
        ['“The radio is with the task…”', 'A task at a set time has it now. It comes back at the time shown; to have it sooner, press <b>Stop now</b> on that task in the Planner.'],
        ['A task finds no radio', 'The radio list in the form says why for each one. Tag the radios with their antennas (R): one whose antenna is not made for the frequency is used only when you pick it.'],
      ],
    },

    logbook: {
      name: 'Logbook', path: '/logbook/',
      for: 'The station’s inventory of everything any tool heard, kept 90 days. Work through it as a team: filter it down to what matters, say what each signal is, write notes, tag it, and let what you learn spread to the signals next to it.',
      start: [
        'Pick a view on the left, such as <b>Nobody knows what it is</b>. Narrow it with the filters under it, or type in the filter box: a name, <code>145.5</code>, <code>430-440</code>, <code>#tag</code>, <code>aero</code>, <code>bw&gt;200k</code>.',
        'Press <kbd>J</kbd> (or click a line) to open the first entry. Listen, look at its facts and its neighbours, type what it is under <b>Identified as</b> and what you found under <b>Note</b>.',
        'Tag it with <kbd>T</kbd> (or <kbd>F</kbd> for a favorite), then <kbd>J</kbd> for the next one: what you typed is saved on the way.',
      ],
      screen: [
        ['Views', 'Ready-made sets of filters with how many entries each holds: everything, what is new, what nobody knows, what has notes, favorites; then the views the team saved. <b>Save as view</b> keeps the filters now applied for everyone.'],
        ['Filters', 'One section per question. Tick values to see only those (several at once); <b>−</b> leaves a value out; <b>only</b> keeps just that one. The thin line under a value is its share. Frequency and bandwidth are histograms of what is on record: drag across one to pick a range, click a bar for just that bin, or type the limits. Each count says what the other filters would leave.'],
        ['Filter box', 'Every filter applied, as a chip: click one to find it on the left, × to drop it, <kbd>Backspace</kbd> drops the last. Type to get suggestions: what it reads as a frequency or bandwidth, matching values of every filter, entries to open, or the text to search. <kbd>-</kbd> in front leaves out; <kbd>#</kbd> looks only at tags.'],
        ['List', 'A star for favorites, what was heard with its identification, a note mark when it has a note (hover to read it) and its tags (click a tag to filter by it), frequency, bandwidth, application, times heard, first and last heard, the tool, and Receiver or Map. Click a heading to sort; again to reverse.'],
        ['Selection bar', 'Tick entries to mark them Favorite, or open <b>Tags…</b> to add and remove tags on all of them.'],
        ['Entry', 'Its place in the list with ‹ ›; the notes card (Identified as, with what others on the frequency were identified as, and Note); tags, with suggestions from its neighbours; facts; other entries on the same frequency; when it is heard; the history of notes and tags; and its latest events.'],
      ],
      try: [
        ['Go through the unknowns fast', 'Pick <b>Nobody knows what it is</b>, open the first entry with <kbd>J</kbd>, then for each: <kbd>L</kbd> to say what it is (it leaves the view), <kbd>J</kbd> for the next.'],
        ['Teach it once', 'Tag or identify one entry: when others are on the same frequency, the card offers to do the same to them (identifications only go where nobody has put one).'],
        ['Use what the team knows', 'An entry shows the tags its neighbours and namesakes have under <b>Suggested</b>, and what they were identified as under <b>Identified as</b>: one click takes it.'],
        ['Find a band', 'Drag across the <b>Frequency</b> histogram, or type <code>430-440</code> in the filter box.'],
        ['Leave things out', 'Type <code>-broadcast</code> or <code>-#noise</code>, or press <b>−</b> beside a value.'],
        ['Tidy the tags', 'In <b>Tags</b> on the left, the pencil beside a tag renames it everywhere (merging it into one of that name) or deletes it.'],
        ['Hand over a shift', 'The <b>With notes</b> view lists everything someone wrote about; the history says who and when.'],
        ['Report on it', 'Filter, sort, then <b>Export CSV</b>.'],
        ['Get an alert, or have a radio on it at set times', 'Press the calendar on a row for one entry, <b>Plan a task</b> for the ticked ones, or <b>Plan a task</b> under Views for what the filters show. The Planner opens with everything a task can do about it: <b>Alert me, all the time</b>, record or decode it, watch its band, catch its next pass. The calendar is green, with a check, when a task is on the entry already, and that task is listed there too. An alert says when it comes on the air, is identified, changes or goes quiet.'],
        ['See what has a task', 'Press <b>With a task</b> under Views, or use the <b>Task</b> filter in the rail to show the entries with a task on them, or those without one.'],
        ['Share a view', 'Save it for the team, or copy the address: it keeps the filters, sort and open entry.'],
      ],
      keys: [
        [`${k('J')} ${k('K')}`, 'Next, previous entry (opens the first when none is open)'],
        [k('L'), 'Type what it is identified as'], [k('E'), 'Type a note'], [`${k('Ctrl')} ${k('Enter')}`, 'In the card: save'],
        [k('T'), 'Tags of the open entry (or of the selected ones)'], [k('F'), 'Favorite (again to unmark)'], [k('X'), 'Select the open entry'],
        [k('/'), 'The filter box'], [`${k('Alt')} ${k('Enter')}`, 'In the filter box: leave the suggestion out'],
        [k('Esc'), 'Leave a field, then close the entry'], [k('R'), 'Radios'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide'],
      ],
      wrong: [
        ['Nothing found', 'The list offers to take away each filter; or pick <b>Everything</b>.'],
        ['Something I tagged disappeared', 'It left the view you are in: look under <b>Everything</b>.'],
        ['A bandwidth filter hides aircraft and stations', 'Only the Observatory measures bandwidth, so only its signals have one.'],
        ['The filters are gone', 'Press <b>Filters</b> above the list to show them again.'],
        ['Stations, ships or pagers are missing', 'The Receiver records them only while someone has its decoder on.'],
      ],
    },

    watch: {
      name: 'Planner', path: '/planner/',
      for: 'What to look for, so you don’t have to keep a tool open all night, and what each radio does and when. A task can look <b>all the time</b>, at everything the tools hear, and tell you when something comes on the air, changes or goes quiet. Or it takes a radio <b>at set times</b>, to record or decode a frequency, watch a band or catch a satellite, and gives it back afterwards. Everyone using Labs shares the same tasks.',
      start: [
        'Press <b>New task</b>. For alerts, pick <b>Alert me, all the time</b> and say what to look for: a kind, a name or callsign, a tag, a frequency range. The box under the fields shows how many entries in the Logbook are like this, so you can see it catches what you meant.',
        'Under <b>When to alert</b>, tick when to be told: <b>It comes on the air</b>, <b>It is identified</b>, <b>It changes</b>, <b>It stays on the air</b> (a reminder as often as you choose, from 30 seconds to a day) or <b>It goes quiet</b>, and how long unheard counts as off the air. Then press <b>Start the task</b>. It first tells you what is on the air now, once; after that, only what happens next raises an alert.',
        'To have a radio do something at a set time, drag across its row on the timeline, or press <b>New task</b> and pick what it does. Say when, on which radio, and what the radio does afterwards. Then press <b>Schedule it</b>.',
        'To get alerts as browser notifications while any Labs page is open, press the <b>bell</b> in the header, then <b>Notify me</b>.',
      ],
      screen: [
        ['The timeline', 'What every radio does, now and later: one row for each, with the tasks at set times on it. <b>Default</b> is what the radio does when no task has it. Tasks that look all the time take no radio, so they are not on it.'],
        ['The list, on the right', 'Every task: what is <b>On now</b>, what is <b>Coming up</b>, those that look <b>All the time</b> with their alerts today, and the <b>Paused</b> ones. A green dot means something it looks for is on the air. With many tasks, a search field finds one by name or by what it looks for.'],
        ['One task', 'Press it in the list or on the timeline: what it does, and buttons to change, pause or delete it. For one that looks all the time, the radios that can hear it stand out on the timeline.'],
        ['No radio listens here', 'Nothing is tuned to what this task waits for, so it stays silent. <b>Schedule it</b> fills in a task that has a radio listen there at a set time.'],
        ['Activity, under the timeline', 'Each time a task was on, the latest first, or only those of the task you picked, with what it captured: recordings to play, pictures to open, and files to download. A task that looks all the time is there when it records IQ. The oldest files are deleted when there is no more room, and then no longer appear.'],
        ['Alerts, in the same panel', 'Press <b>Alerts</b> next to <b>Activity</b>: what the tasks saw, newest first, or only what the one you picked saw: a green dot came on the air, a blue dot was identified, an orange dot changed, a grey dot went quiet. The chips above show one kind of alert at a time. Each alert links to the entry in the Logbook, and to the Receiver or the map when there is one.'],
      ],
      try: [
        ['Get alerts on one aircraft, ship or station', 'Find it in the Logbook, press the calendar on its row and pick <b>Alert me, all the time</b>. Tick several and press <b>Plan a task</b> for one task on all of them.'],
        ['Record something from the Logbook', 'Press the calendar on its row and pick <b>Record or decode</b>: its frequency and mode are filled in.'],
        ['Know when something new shows up in a band', 'In the Logbook, drag across the frequency histogram, press <b>Plan a task</b> under Views, then <b>Alert me, all the time</b>.'],
        ['Hear when a beacon or repeater stops', 'Make a task of it with <b>It goes quiet</b> ticked and a quiet time a little longer than the gap between its transmissions.'],
        ['Record a signal each time it comes on the air', 'Tick <b>Also record its IQ</b> on a task of Observatory signals, or of a band saved from the Observatory. The Observatory records a few seconds the moment each one comes on the air, up to the number an hour you set, and the recording goes on the entry as SigMF. <b>Export IQ</b> in the Logbook downloads them together.'],
        ['Record a whole band at once', 'When you plan a task that watches a band, tick <b>Record the whole band’s IQ</b>. For a task that looks all the time, tick <b>Also record its IQ</b> and pick <b>the whole band at once</b>. It takes everything between the edges for a moment, such as a whole LTE carrier. A HackRF takes up to 14 MHz, an RTL-SDR 2 MHz.'],
        ['Use one radio for several things', 'Set <b>And then the radio</b> to the tool it goes on to: record a concert on FM, then stay with Vessels. Or press <b>Schedule what comes after</b> on a task.'],
        ['Move a task', 'Drag it along the timeline, or onto another radio’s row. Drag its edge to change its length.'],
        ['Say which of two tasks goes first', 'When a task overlaps another on the same radio, its form asks: <b>Goes first</b> takes the radio for its whole time, <b>Gives way</b> has only what the other one leaves. The one that gives way goes on when the other is over; on the timeline it is hatched meanwhile. A recording that gives way comes in two files.'],
        ['Be told what a task at a set time hears', 'Tick <b>Alert me</b> in its form.'],
        ['Look through the pictures of a task', 'Press one to see it large. ' + k('←') + ' and ' + k('→') + ' go to the others.'],
        ['Find what one task made among many', 'Above the activity, type part of its name, pick its tool, or press <b>Recordings</b>, <b>Pictures</b>, <b>IQ</b> or <b>Data</b>. Times that made nothing are left out then. The name and the tool also work on the alerts.'],
        ['See only one task’s activity and alerts', 'Press it in the list. <b>Show all</b> goes back. The address keeps the task, so a reload or a shared link opens it again.'],
        ['Stop a task for a while', '<b>Pause</b> on the task. One that looks all the time raises no alerts until you resume it, and none for what happened meanwhile. One at set times also leaves its radio free. <b>Skip this one</b> leaves out one day of a repeat.'],
        ['Check what a task lets through', '<b>In the Logbook</b> opens the Logbook with its filters.'],
      ],
      keys: [[k('Esc'), 'Leave the task you are making or changing'], [k('R'), 'Radios'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['No alerts at all', 'A task only alerts on what happens after it starts. Check with <b>In the Logbook</b> that its filters let something through, and that it does not say <b>No radio listens here</b>.'],
        ['A task says “Gave way to…”', 'Another task that goes first had the radio at that time. Press <b>Change</b> on either one and pick <b>Goes first</b> or <b>Gives way</b>, or put one of them on another radio.'],
        ['Too many “went quiet” alerts', 'The quiet time is shorter than the gaps between transmissions: <b>Change</b> it to a longer one.'],
        ['The bell says <b>Notifications blocked</b> or <b>need https</b>', 'The browser does not let this address notify. Labs needs https or localhost, and the site must be allowed to notify.'],
        ['An alert seems late', 'Labs looks at the record every 15 seconds, and tools send what they heard every few seconds.'],
      ],
    },

    satellites: {
      name: 'Satellites', path: '/tools/satellites/',
      for: 'Pictures and recordings from satellites passing overhead. The tool works out when each one rises, records it with the radio while it crosses the sky, and decodes it afterwards: weather pictures from the Meteor-M satellites, and recordings from the ISS and amateur satellites. Everything is kept to look at later.',
      start: [
        'In Diphy Labs, press <b>R</b>, set a radio’s <b>Used by → Satellites</b>, and give its <b>Antenna location</b> under <b>Settings for Satellites</b> (or set RECEIVER_LAT and RECEIVER_LON).',
        '<b>Satellites</b> says what it records: <code>weather</code> (Meteor-M on 137 MHz, with a V-dipole or a QFH antenna), <code>weather-l</code> (1.7 GHz, with a dish), <code>amateur</code> (the ISS and FM satellites).',
        '<b>Sky</b> counts down to the next pass and says where to look for it. Recording starts by itself; the pictures come a minute or two after the satellite sets.',
        'If the server has no internet, open <b>Orbits</b> in the header and paste fresh elements from CelesTrak about once a week.',
      ],
      screen: [
        ['Sky', 'Where the satellites are, on the map, and the next hours along its bottom: every pass is a hill, as high as the satellite climbs. Beside it: the next pass to be recorded and its path across your sky, or the one on the air with its signal; the latest pictures; the passes <b>worth a look</b>; and those still to come.'],
        ['A card', 'Click a pass or a satellite. A pass says when it rises, where to look, whether it will be recorded and why not. A satellite says where it is now, when it comes next, and what it has sent you.'],
        ['Pictures', 'What the satellites sent, newest first: pictures, recordings to listen to, and the passes that gave nothing. Open one for all its pictures, its signal and its path.'],
        ['Collection', 'Every satellite this station has received, with its best picture, and the ones still missing.'],
        ['Orbits (header)', 'How old the orbital elements are, which every pass is predicted from, and where to update them.'],
        ['Radios (header)', 'Each radio, whether it is waiting for the next pass or recording, and any problem with its settings.'],
      ],
      try: [
        ['Get your first weather picture', 'Put up a 137 MHz V-dipole (two 53 cm rods at 120°, flat, pointing north–south) outdoors, give a radio <code>weather</code>, and wait for a Meteor pass above 30°. Daytime passes give the clearest pictures.'],
        ['See the ISS with your own eyes', 'Look under <b>Worth a look</b> for “You can see it with the naked eye”. Its card says when to look, and where.'],
        ['Record a pass the plan left out', 'Click it on the strip of hours or under <b>Not recorded</b>, then <b>Record it anyway</b>. It then wins over the rules, even if it is low or overlaps another. <b>Skip it</b> does the opposite.'],
        ['Hear the ISS', 'Give a radio <code>amateur</code>. During school contacts and SSTV events the recording on 145.800 MHz is worth a listen; the APRS digipeater is on 145.825 MHz.'],
        ['Be told when one is received', 'Click the satellite, then <b>Tell me when it’s received</b>: that makes a task in the Planner.'],
        ['Follow a changed frequency', 'Click the satellite, then <b>Technical details → Change its frequencies</b>. The plan uses it from the next pass.'],
      ],
      keys: [[k('1') + ' ' + k('2') + ' ' + k('3'), 'Sky, pictures, collection'], [k('F') + ' ' + k('W'), 'Map: your sky, the whole Earth'], [k('L'), 'Names on the map'], [k('←', '→'), 'Previous or next picture of a pass'],
        [k('R'), 'Radios'], [k('Esc'), 'Back'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['No passes are listed', 'The radio needs an antenna location, and the satellites their orbital elements: <b>Orbits</b> in the header shows how old they are.'],
        ['The header says “orbits out of date”', 'Passes drift by seconds after two weeks and by minutes after a few months. Paste fresh ones from celestrak.org (GP data, TLE format), or let the server fetch them.'],
        ['A pass recorded, but no pictures', 'Look at its signal: under about 6 dB the decoder cannot lock. Use an antenna made for 137 MHz, outdoors with a clear view of the sky, and an LNA with a filter if FM stations are strong. Check the satellite’s frequency has not changed.'],
        ['Meteor HRPT or MetOp are never recorded', 'They need 1.7 GHz, a dish that follows the satellite (or a rotator under <b>Rotator</b>) and a fast radio such as a HackRF: an RTL-SDR is too narrow for them.'],
      ],
    },
    assistant: {
      name: 'Assistant', path: '/tools/assistant/',
      for: 'Ask how to use the station, or what it is doing, in your own words. It answers from this Handbook and from what Labs shows now, and links the pages it used. Commands such as <b>/listen 145.5</b> open a tool where you want it. A language model on a model server can write the answers more fully; without one it answers all the same.',
      start: [
        'Type a question at the bottom, such as <i>how many alerts were there today?</i>, and press <kbd>Enter</kbd>.',
        'Click a figure’s page or an action under the answer, such as <b>Listen in the Receiver</b>.',
        `Type <kbd>/</kbd> for the commands, or press <kbd>${ASK}</kbd> on any page to ask from there.`,
        'For fuller answers, open the model pill in the header, connect a model server and turn on <b>Answers written by a language model</b>.',
      ],
      screen: [
        ['Answer', 'What the Handbook and the station say. While a model writes, the quick answer shows muted, with who is writing it.'],
        ['Figures', 'The station’s numbers, read when you asked: tasks, alerts, radios, what was heard, favourites.'],
        ['Sources', 'One line per page it used: its number, where it comes from, and what it opens.'],
        ['Model pill (header)', 'Whether a model writes the answers, its server and model, and the questions it could not answer.'],
      ],
      try: [
        ['Listen to a frequency', '<b>/listen 145.5</b>, or <b>/listen klara radio</b> for something in the Logbook.'],
        ['Find your favourites', '<i>Which favourite was heard last?</i> lists the starred Logbook entries, the latest first.'],
        ['Get alerts on a channel', '<b>/task 433.92</b> opens a new task, filled in for you to check and save.'],
        ['Ask about the station', '<i>Which radios are connected now?</i> or <i>how many alerts were there today?</i>'],
      ],
      keys: [[k('Enter'), 'Ask'], [k('Shift') + '+' + k('Enter'), 'A new line'], [k('/'), 'Commands (in the question field)'], [k(ASK), 'Ask the Assistant'], [k('?'), 'This guide']],
      wrong: [
        ['“I don’t know”', 'The Handbook has nothing on it yet. The question is kept in the model pill, to show what the Handbook lacks.'],
        ['“The model server does not answer”', 'Is it running, and listening beyond its own computer? For Ollama on Linux, set <code>OLLAMA_HOST=0.0.0.0</code>.'],
        ['The answers are short', 'No model writes them. Connect one in the model pill; the answers stay the same without it.'],
      ],
    },
  };

  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  // The six parts, the same for every guide (content is trusted HTML from this file).
  function html(id, level = 2) {
    const g = GUIDES[id], h = `h${level}`;
    const dl = rows => `<dl class="howto-dl">${rows.map(([a, b]) => `<dt>${a}</dt><dd>${b}</dd>`).join('')}</dl>`;
    return `<p class="howto-for">${g.for}</p>
      <${h}>Getting started</${h}><ol class="howto-steps">${g.start.map(s => `<li>${s}</li>`).join('')}</ol>
      <${h}>On the screen</${h}>${dl(g.screen)}
      <${h}>Things to try</${h}>${dl(g.try)}
      <${h}>Keyboard</${h}>${dl(g.keys)}
      <${h}>If something’s wrong</${h}>${dl(g.wrong)}`;
  }

  let dialog = null, back = null;
  function open(id) {
    const g = GUIDES[id];
    if (!g) return;
    if (!dialog) {
      dialog = document.createElement('div');
      dialog.className = 'howto';
      dialog.hidden = true;
      dialog.setAttribute('role', 'dialog');
      dialog.setAttribute('aria-modal', 'true');
      dialog.setAttribute('aria-labelledby', 'howto-title');
      document.body.append(dialog);
      dialog.addEventListener('click', e => { if (e.target === dialog || e.target.closest('[data-howto-close]')) close(); });
      dialog.addEventListener('keydown', e => {
        if (e.key === 'Escape') { e.stopPropagation(); close(); }
        if (e.key === 'Tab') { // keep focus inside the card
          const f = [...dialog.querySelectorAll('a, button')];
          if (e.shiftKey && document.activeElement === f[0]) { e.preventDefault(); f.at(-1).focus(); }
          else if (!e.shiftKey && document.activeElement === f.at(-1)) { e.preventDefault(); f[0].focus(); }
        }
      });
    }
    dialog.innerHTML = `<div class="howto-sheet"><div class="howto-head"><h2 id="howto-title">How to use ${esc(g.name)}</h2>
        <a href="${page(id)}" target="diphy-handbook">Open in the Handbook</a><button type="button" data-howto-close>Close</button></div>
      <div class="howto-body">${html(id, 3)}</div></div>`;
    back = document.activeElement;
    dialog.hidden = false;
    dialog.querySelector('[data-howto-close]').focus();
    seen(id);
  }
  function close() {
    if (!dialog || dialog.hidden) return;
    dialog.hidden = true;
    back?.focus?.();
  }
  const toggle = id => (dialog && !dialog.hidden ? close() : open(id));

  // A first visit to an app marks its Guide button until the guide was opened once.
  const SEEN = 'diphy.guide.seen';
  const seenList = () => { try { return JSON.parse(localStorage.getItem(SEEN)) || []; } catch { return []; } };
  function seen(id) {
    const l = seenList();
    if (!l.includes(id)) { l.push(id); try { localStorage.setItem(SEEN, JSON.stringify(l)); } catch { /* not remembered */ } }
    for (const b of document.querySelectorAll('.howto-btn')) b.classList.remove('new');
  }

  const page = id => `/handbook/#/operate/${id}`;
  // The Handbook opens in one tab of its own, reused by every app's Guide button.
  function handbook(id) {
    seen(id);
    const w = window.open(page(id), 'diphy-handbook');
    w?.focus?.();
  }

  // The Guide button (a book) for a page; the ? key opens and closes the card (outside text fields).
  const BOOK = '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 4.5h6a2 2 0 0 1 2 2V20a2 2 0 0 0-2-2H4zM20 4.5h-6a2 2 0 0 0-2 2V20a2 2 0 0 1 2-2h6z"/></svg>';
  function button(id, mount) {
    const b = document.createElement('button');
    b.type = 'button'; b.className = 'howto-btn' + (seenList().includes(id) ? '' : ' new');
    b.innerHTML = BOOK;
    b.title = `How to use ${GUIDES[id].name}, in the Handbook (? for a quick look here)`;
    b.setAttribute('aria-label', `How to use ${GUIDES[id].name}, in the Handbook`);
    b.addEventListener('click', () => handbook(id));
    mount.replaceWith(b);
    addEventListener('keydown', e => {
      if (e.key === '?' && !e.target.closest('input, textarea, select')) { e.preventDefault(); toggle(id); }
    });
    return b;
  }

  window.Howto = { GUIDES, html, open, close, button, page };
})();
