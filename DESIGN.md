---
name: Diphy Labs
description: A night bench of RF tools sharing radios, one record and one look.
colors:
  bench-black: "#0b0f17"
  panel-slate: "#111827"
  raised-slate: "#172033"
  hairline: "#243049"
  hairline-bright: "#3b4a6b"
  field-edge: "#5d6d90"
  readout-white: "#d7deea"
  soft-text: "#c3cbe0"
  strong-white: "#ffffff"
  muted-steel: "#8592a8"
  heading-steel: "#aeb9cc"
  diphy-blue: "#2f6feb"
  signal-amber: "#ffb703"
  trace-cyan: "#4cc9f0"
  carrier-green: "#06d6a0"
  fault-red: "#ff6b6b"
  fault-red-soft: "#ff8f8f"
  segment-on: "#2a3a5c"
  amber-wash: "#3a2f0b"
  amber-line: "#7a5b00"
  amber-text: "#ffd166"
  chip-slate: "#172036"
  key-cap: "#1d2740"
  dot-off: "#5a6478"
  floor-magenta: "#f72585"
  waterfall-black: "#070a10"
  daylight-bg: "#eef1f6"
  daylight-panel: "#ffffff"
  daylight-text: "#1f2635"
  daylight-amber: "#b86e00"
  daylight-cyan: "#0a78b5"
typography:
  title:
    fontFamily: "Red Hat Display, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 600
    letterSpacing: "0.2px"
  readout:
    fontFamily: "Red Hat Display, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "22px"
    fontWeight: 600
    fontFeature: "tnum"
  body:
    fontFamily: "Red Hat Text, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: 1.45
  label:
    fontFamily: "Red Hat Text, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "11px"
    fontWeight: 600
    letterSpacing: "0.6px"
  meta:
    fontFamily: "Red Hat Text, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "11.5px"
    fontWeight: 400
rounded:
  cell: "2px"
  tag: "5px"
  control: "6px"
  card: "8px"
  panel: "10px"
  ask: "26px"
  pill: "999px"
spacing:
  xs: "4px"
  sm: "8px"
  md: "14px"
  lg: "18px"
components:
  button:
    backgroundColor: "{colors.raised-slate}"
    textColor: "{colors.readout-white}"
    rounded: "{rounded.control}"
    padding: "4px 10px"
  button-primary:
    backgroundColor: "{colors.amber-wash}"
    textColor: "{colors.amber-text}"
    rounded: "{rounded.control}"
    padding: "4px 10px"
  segment-on:
    backgroundColor: "{colors.segment-on}"
    textColor: "{colors.readout-white}"
    padding: "4px 9px"
  input:
    backgroundColor: "{colors.raised-slate}"
    textColor: "{colors.readout-white}"
    rounded: "{rounded.tag}"
    padding: "2px 6px"
  panel:
    backgroundColor: "{colors.panel-slate}"
    rounded: "{rounded.panel}"
    padding: "14px"
  pill:
    backgroundColor: "{colors.chip-slate}"
    textColor: "{colors.muted-steel}"
    rounded: "10px"
    padding: "2px 9px"
---

# Design System: Diphy Labs

## Overview

**Creative North Star: "The Night Bench"**

Diphy Labs is a workbench lit by its instruments. The room is dark and quiet, and light comes only from what is live: a waterfall, an amber frequency readout, a green carrier dot. Every tool sits on the same bench, so Observatory, Aircraft and the Receiver share one header, one set of panels and one set of status lights. A visitor moving between them should feel they never left the room.

The density is that of an instrument. Controls are compact and flat, with 1px hairline borders. Numbers are tabular so readouts don't jitter, and small uppercase section labels keep a crowded panel organised. Precision is what makes it feel finished, not decoration. The canvases (waterfalls, spectra, maps, the spiral) are the content; the chrome around them stays dim and recedes.

Midnight is the default theme and the reason for most choices. Daylight is a complete second theme for bright rooms, with every token redefined, never a filter over Midnight.

**Key Characteristics:**
- Dark slate surfaces layered by tone, not by shadow.
- Signal Amber marks what is active, tuned or primary; Trace Cyan marks data and focus.
- Compact 11–13px system type, with tabular numbers in every readout.
- 1px hairline borders and modest radii (5–10px).
- Status is shown with small glowing dots: green live, amber starting, red fault, cyan leased.

## Colors

A near-black blue-slate bench, with two working accents and a strict set of status colours.

### Brand
- **Diphy Blue** (diphy-blue, `--brand`): the logo and the favicon, and nothing else. Flat, one value in both themes (4:1 on Bench Black and on the Daylight background).

### Primary
- **Signal Amber** (signal-amber): the tuned frequency and passband, the open action on a tool tile, peak traces, hovered links, and "starting / backoff" states. It is used freely for anything active or tuned.
- **Amber Wash / Amber Line / Amber Text** (amber-wash, amber-line, amber-text): the primary-button family and tool icons. They are a dim amber fill, a darker amber border and a light amber label, so the primary action glows without shouting.

### Secondary
- **Trace Cyan** (trace-cyan): the focus ring (2px outline), average traces, "new" events and leased radios. It is the data-and-attention colour.

### Tertiary
- **Carrier Green** (carrier-green): live, streaming, scanning and decoding. It always comes with a soft glow on its dot.
- **Fault Red** (fault-red, fault-red-soft): errors and offline. The soft variant is for error text on dark panels.
- **Floor Magenta** (floor-magenta): the noise-floor trace on canvases only.
- **Recording Red** (`--rec-bg`): a button that is recording. It is the one red that does not mean a fault, because every recorder's REC light is red.

### Neutral
- **Bench Black** (bench-black): the page background.
- **Panel Slate** (panel-slate): panels, the header and popovers.
- **Raised Slate** (raised-slate): buttons, inputs and hover fills.
- **Hairline / Hairline Bright** (hairline, hairline-bright): borders at rest, and borders on hover or in popovers.
- **Field Edge** (field-edge, `--field-line`): the border of text fields and selects, kept at 3:1 against the panel so a field reads as a field (WCAG 1.4.11).
- **Readout White / Soft Text / Strong White** (readout-white, soft-text, strong-white): body text, secondary prose, and names and readouts.
- **Muted Steel / Heading Steel** (muted-steel, heading-steel): labels, metadata, and the uppercase section labels.
- **Dot Off** (dot-off): a status dot that is not live (idle, unknown).
- **Key Cap** (key-cap, `--kbd`): the fill of keyboard keys in guides and help.
- **Waterfall Black** (waterfall-black): behind waterfalls, darker than the page so the signal pops.

### Series
- Where one chart holds several things of the same kind (the sensors of **Compare** in Sensors), each has a colour of its own from a fixed order of six, `--s0` to `--s5` in that page, with a step for each theme. The order is what keeps neighbours apart for colour-blind eyes. A thing keeps its colour when others leave the chart, a seventh never gets a made-up one, and its name and numbers stand beside the chart. A chart of one thing stays Trace Cyan.

### Named Rules
**The Lit-Instrument Rule.** Colour means state. Amber is active or tuned, green is live, red is a fault, cyan is data or focus. Never use a status colour as decoration.

**The One View Rule.** Visual settings live in View and nowhere else: no theme switches, colour pickers or display toggles scattered in toolbars. A setting that only one page has is a section of that page's View.

**The Two-Theme Rule.** Every colour comes from a token in `ui/diphy.css`, with both a Midnight and a Daylight value. Canvas drawing reads the `--cv-*` tokens (`--cv-passband` for a tuned channel, `--cv-band` for band-plan strips, `--cv-wf-bg` behind waterfalls and pictures), and redraws when the theme changes. No hard-coded hex values in tool pages. Waterfall colour maps are data, not theme: they stay the same in both themes. They come from the one signal palette (`Diphy.colormap()`), so the spiral, the Receiver's waterfall and the Logbook's heard-when grid always agree.

## Typography

**Display Font:** Red Hat Display (`--font-display`), 600–700: the header title and app menu, and the big readouts (the Receiver's frequency, Exposure's field).
**Body Font:** Red Hat Text (`--font`), 400–600, for everything else, including the small uppercase labels. The system UI stack is the fallback.
**Code and keys:** the system monospace (`--font-mono`).
**Numbers:** `font-variant-numeric: tabular-nums` (both Red Hat faces have tabular figures).

The fonts are the Diphy Labs site's own files (`diphy.gitlab.io`, themes/diphy-labs/static/fonts), with the same declarations, so the site and the apps set the same type. They ship with the UI kit (`ui/fonts/`, SIL OFL 1.1), never from a font CDN, because the station may have no internet. Only the Latin files load; the extended Latin set loads only where such a character appears. Canvas text names the family directly (`"Red Hat Text", …`), since `ctx.font` cannot read CSS variables, and redraws once `document.fonts.ready` resolves.

**Character:** open and technical, drawn for small interface sizes, so the readouts stay legible and carry the page.

### Hierarchy
- **Readout** (600, 22px, tabular): the tuned frequency and the main live values.
- **Title** (600, 15px, 0.2px tracking): the brand and tool names in the header.
- **Stat** (16px, tabular, Strong White): numbers in stat tiles.
- **Body** (400, 13px, 1.45): the base size for everything. Intro prose is capped at 70ch.
- **Meta** (400, 11.5px): hints, timestamps, pills and table metadata.
- **Label** (600, 11px, 0.6–0.7px tracking, uppercase, Heading Steel): panel and section headings.

### Named Rules
**The Steady Digits Rule.** Every changing number uses tabular figures, so live values never shift sideways.

## Layout

- **Header:** a sticky bar, 8px × 16px padding, with the brand, nav or crumbs on the left and pills, theme and status on the right.
- **Content:**
  - The Labs home is a 1440px max-width grid: a fluid main column and a 360px sidebar, 18px gap. Below 1000px it becomes one column.
  - Tool pages fill the viewport: the canvas takes the main area, beside a side panel of grouped controls.
  - The Receiver is the exception, after NovaSDR: a full-width **scope** panel (a head with VFO A/B, the frequency, Bands, Bookmarks, zoom and Copy link; then spectrum, waterfall rising from the bottom, tuner bar and scale), over a **deck** of four panels (Demodulation, Audio, Decoder, Logbook) that scroll inside themselves. Below 1100px wide or 680px tall the page scrolls instead, and the deck becomes two columns, then one.
- **Spacing:** steps of 4px, 8px, 14px and 18px; a 6–10px gap inside dense groups.
- **Phone:** below 640px the header wraps, nav goes to its own row, and there is never horizontal page scroll. The side gutter is 16px.

## Elevation & Depth

The bench is flat. Depth comes from tone: Bench Black, then Panel Slate, then Raised Slate. Shadows appear only on floating layers.

### Shadow Vocabulary
- **Popover** (`box-shadow: 0 12px 32px var(--shadow)`): dropdown panels from header pills.
- **Live glow** (`box-shadow: 0 0 6px var(--ok)`): status dots that are live.
- **Halo** (`box-shadow: 0 0 0 3px color-mix(in srgb, var(--ok) 22%, transparent)`): the connection dot in the header.

### Named Rules
**The Flat Bench Rule.** Panels and cards never cast shadows. Only something floating above the bench (popovers, tooltips, overlays) or something lit (live dots) gets one.

## Shapes

Modest, consistent radii:
- 2px for the cells of data grids (the Logbook's heard-when grid);
- 5px for tags and small inputs;
- 6px for buttons and segments;
- 8px for radio cards and stat tiles;
- 10px for panels, tool tiles and popovers;
- 26px for the Ask field (the C key), a pill while it is only the field, which keeps its round ends as the answer opens under it;
- fully round for dots, filter chips and badges.

Borders are 1px solid hairlines. Planned or unavailable items use a dashed border on a transparent fill.

## Components

### Buttons
- **Shape:** gently rounded (6px).
- **Default:** Raised Slate fill, Hairline border, body-size text, 4px × 10px padding. On hover the border goes to Hairline Bright.
- **Primary:** Amber Wash fill, Amber Line border, Amber Text label.
- **Small:** 1–2px × 7–8px padding at 11–11.5px, inside cards.
- **Link-ish:** no fill or border, Muted Steel and underlined.
- **Focus:** a 2px Trace Cyan outline, offset 2px (inset inside segmented controls, so the frame does not clip it).
- **Size:** at least 24px tall, small buttons included (WCAG 2.5.8).
- **Toggles** carry `aria-pressed` as well as the Segment On look.

### Segmented control
- A row of borderless buttons inside one 1px Hairline frame (6px radius). The pressed segment (`aria-pressed="true"`) gets the Segment On fill and full text colour. Used for theme, modes and view switches.

### Chips and pills
- **Pill:** Chip Slate, 10px radius, 11.5px Muted Steel text, led by a 7px status dot. It doubles as a button that opens a popover.
- **Filter chip:** fully round, transparent, Muted Steel; Segment On when pressed.
- **Badge:** fully round outline, tinted green or red by state.
- **Filter token:** a 5px-radius Chip Slate tag in the filter box, "Name value ×": the name in Muted Steel, the value in full text. A token that leaves things out says "not" in Fault Red Soft and has a red-tinted edge.
- **Suggestion:** a dashed Hairline Bright outline on no fill, which turns solid on hover. It is something the bench proposes (a tag or name that neighbouring signals have), so it never looks like something already applied.

### Filtering (the Logbook)
- **Facet rail:** 268px of Panel Slate at the left of the list. Views come first, then one collapsible section per question, each headed by an uppercase Label with a Segment On count of active values. It becomes a drawer below 1000px.
- **Facet value:** a 14px box (Trace Cyan with a check when included, a Fault Red Soft dash when left out, with the label struck through), the label, and a tabular count. *only* and *−* appear on hover or focus. A 2px Trace Cyan line under the label shows the value's share. It is a thin line rather than a fill, so it never reads as selection.
- **Histogram:** bars in Trace Cyan on a log-frequency axis, as square-root heights so small counts stay visible. Drag across to choose a range, shown as a Trace Cyan frame over a faint wash with the bars outside it dimmed. Typed from/to fields sit under it as the precise alternative for the keyboard.
- **Popover list** (filter suggestions, tag picker): a floating panel with grouped options under small uppercase labels; the active option takes Segment On. The footer names the keys.

### Cards and containers
- **Panel:** Panel Slate, 1px Hairline, 10px radius, 14px padding. Headed by an uppercase Label.
- **Radio card:** 8px radius, Hairline border, a status dot + bold name + driver tag + state line, then a facts grid and a coverage bar on a log-frequency axis.
- **Stat tile:** a Stat fill without a border, 8px radius; a 16px tabular value over an 11.5px label.

### Inputs and fields
- Raised Slate fill, Field Edge border, 5–6px radius, compact padding, inheriting the body font. Numeric inputs are right-aligned and tabular.

### Navigation
- **Title and apps menu** (built by `ui/diphy.js` on every page): the Diphy Blue mark, **Diphy Labs** (a link home), then “/ App”. The app's name is a quiet button with no arrow: it looks like the title until hovered (Raised Slate fill). It opens the apps menu, a popover card (560px) with the home page's sections, System, Tools and Connectors, each an uppercase Label over a grid of small tiles: the tool's icon in Signal Amber over its name (11.5px, two lines at most) on Raised Slate. A tile at work carries a small green live dot; one not running or without a radio is muted with a dashed Hairline Bright edge and says why on hover; the app open now takes Segment On. Arrow keys move across the grid, Esc closes. The home page and the Handbook are not repeated there: the title and the Guide button lead to them.
- **Header order**, the same everywhere: on the left the title and read-only information; on the right the page's own controls, the status pills, the Guide book, then View.
- Header links are Muted Steel. On hover they get a Raised Slate fill; the current page gets Segment On. Tool pages use breadcrumbs (`Labs / Tool`) with Muted Steel links that turn amber on hover.

### Toggle tile
- A whole-tile button (`aria-pressed`) holding a label and a small switch: a Chip Slate track with a muted knob, which slides right on Amber Wash with a Signal Amber knob when on. Used for the Receiver's Mute, Squelch and Noise cut. When its row is narrow the switch drops under the label.

### Tuner bar (Receiver)
- A 22px strip between the waterfall and the scale showing the passband as an amber trapezoid: a flat top across the passband and sloped sides that are the drag handles for its edges, over a Passband wash, with the tuned frequency as a full-height amber line. The scale under it hangs its ticks from the bar and ends with the band plan, one thin Trace Cyan line per band, named at its middle.

### Level meter
- A thin bar (8px) in Trace Cyan, because a level is data, on a Chip Slate track. A setting on the same scale, such as the squelch, is a 2px Signal Amber mark.

### View menu
- A header ends with the same three things on every page: the status pills (connection, radios or scanners), the Guide button, then View.
- Every page has exactly one **View** button, at the right of its header: just a swatch of the current signal palette and ▾, no word (its accessible name is “View: theme, colours and display”). It opens a popover (the shared pill-and-popover pattern) built by `Diphy.view()` in `ui/diphy.js`:
  1. the page's own display settings, as sections (the Observatory's spiral, the Receiver's waterfall levels, Aircraft's labels and trails);
  2. **Theme**: Midnight or Daylight;
  3. **Signal palette**: the colour map for signal levels, a 2-column grid of gradient swatches;
  4. the page's keyboard shortcuts, when it has any.
- Theme and palette are global: picking one applies on every page and in other open tabs.

### Ask (the Assistant)
- **C on any page** opens one field near the top over the dimmed page (`ui/ask.js`, loaded the first time): a 26px-radius pill on Panel Slate with a Hairline Bright edge and the popover shadow, a 15px field and a settings gear (Muted Steel, amber on hover) that opens the Assistant's settings. The answer opens under the field with the same round ends. Typing **/** lists the commands there. Esc or a click outside closes it.
- **An answer** is plain body text with its citations as small Trace Cyan numbers. A language model's analysis follows under a hairline, headed by an uppercase Label, "Analysis by" and the model's name; it is gone when the model added nothing. Under it, one quiet line per source: the number, where it comes from in Muted Steel, then what it opens in Soft Text (amber on hover). An instruction's link leads, in Strong White with →, since it is the point of the answer.
- **The Assistant's page** is the conversation alone: one 720px column, questions in Raised Slate bubbles on the right (commands in monospace), answers unboxed on the left, 30px between exchanges, and the question field docked at the bottom (Panel Slate, Field Edge, Trace Cyan when focused). The language model's switch, its model server (address, key, model) and the unanswered questions live in the header's model pill, never on the page.
- **Suggested questions** use the Suggestion style: a dashed Hairline Bright outline that turns solid on hover.

### How-to guide
- Every page has a **Guide** button (a book in Signal Amber, no word; named “How to use <App>, in the Handbook”) between its status pills and View. It opens the app's page in the Handbook (`/handbook/#/operate/<id>`) in one tab of its own, reused by every app, so the app keeps running.
- The **?** key opens the same guide as a card (760px) over the dimmed page: “How to use <App>”, a link to open it in the Handbook, and Close; Esc or a click outside closes it.
- On the first visit to an app its Guide button carries a small amber dot until that guide has been opened once (remembered in the browser).
- Every guide has the same six parts in this order: a one-paragraph *what it is for*, **Getting started** (numbered, at most four steps), **On the screen** (area → what it shows), **Things to try** (task → how), **Keyboard** (keys → action) and **If something’s wrong** (symptom → what to do). Plain words for a first-time visitor; controls named exactly as on screen, in bold.
- The Handbook (`/handbook/`) holds them all, with the band pages: contents on the left (Operating Diphy Labs, then the bands by range), one page at a time in the middle, the page's headings on the right on wide screens, previous and next at the bottom. Search sits in the header (**/**, or Ctrl or ⌘ K): every word must be on a page, titles count most, and a frequency finds its band. On a phone the contents open from a **Contents** button. `/guide/` redirects there.

### Walking tour
- A first visit to the home page starts a short tour (`ui/tour.js`): a welcome card in the middle of the dimmed page, then one stop per part of the page, in reading order: the radios pill, System, Tools, Connectors and the Guide button.
- At each stop the part is lit through the overlay, framed by a 10px Hairline Bright edge, and a 340px card sits beside it (below when there is room, else above, else at the bottom of the window). The card has the step count as an uppercase Label, a title, two short paragraphs at most, and its actions: **Skip the tour** as quiet text on the left, then **Back** and **Next** (primary). The last stop ends with **Done**.
- Esc, ← and → work; focus stays in the card, and the page's own keys wait until the tour is over. A part missing on this station (no connectors installed, say) is left out.
- Once finished or skipped it is remembered in the browser. `/#tour`, linked from the home page's guide, takes it again.

### Logo
- The mark is the one on the Diphy website (`diphy.gitlab.io`, `static/`): the hexagonal **d** in Diphy Blue. Copy it from there when it changes; do not redraw it.
- **Mark** (`ui/mark.png`, 96px) is the header logo (30px, beside “Diphy Labs”) and the README's.
- **Favicon** (`ui/favicon.png`, 64px, transparent) and **apple-touch-icon** (`ui/apple-touch-icon.png`, 180px, the mark on the page background) are the same d.
- Shown as is: no recolouring, outlines, shadows or tiles behind it.

### Signature: status dot
- An 8px circle whose colour is the state and whose glow means "live". It appears in cards, pills, events and coverage bars. It is the bench's pilot light.

## Do's and Don'ts

### Do:
- **Do** take every colour from the `ui/diphy.css` tokens, and draw canvases with the `--cv-*` tokens so both themes work.
- **Do** use tabular figures for frequencies, levels, counts and times.
- **Do** head every control group with an 11px uppercase Heading Steel label.
- **Do** show state with the status-dot vocabulary: green live, amber starting or tuned, red fault, cyan leased.
- **Do** use the shared UI kit pieces (pill and popover, radio card, coverage bar) rather than re-styling them per tool.

### Don't:
- **Don't** add shadows to panels or cards. Only floating layers get one.
- **Don't** use status colours for decoration.
- **Don't** show another product's interface or styling inside a tool, such as OpenWebRX+'s own UI.
- **Don't** load fonts from a CDN or add other families. Red Hat Display and Red Hat Text, the site's files served from `ui/fonts/`, are the only type.
- **Don't** let a phone layout scroll horizontally.
