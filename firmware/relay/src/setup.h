// SPDX-License-Identifier: AGPL-3.0-or-later
// The setup page, served on the display's own Wi-Fi ("Diphy Relay A1B2 setup")
// while it has no network, or after BOOT is held for three seconds. %KEYS% are
// filled in by main.cpp.
#pragma once

static const char SETUP_PAGE[] = R"HTML(<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>Set up Diphy Relay</title>
<style>
:root { --bg: #0b0f17; --panel: #111827; --raised: #172033; --line: #243049; --field: #5d6d90; --text: #d7deea; --strong: #fff;
  --muted: #8592a8; --amber-bg: #3a2f0b; --amber-line: #7a5b00; --amber-text: #ffd166;
  --font: ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif; }
@media (prefers-color-scheme: light) {
  :root { --bg: #eef1f6; --panel: #fff; --raised: #f4f6fa; --line: #d9dfea; --field: #9aa4b5; --text: #1f2635; --strong: #0b0f17;
    --muted: #5d6a80; --amber-bg: #fff3d6; --amber-line: #e0b552; --amber-text: #8a5200; }
}
* { box-sizing: border-box; }
html, body { margin: 0; background: var(--bg); color: var(--text); font: 14px/1.5 var(--font); }
main { max-width: 440px; margin: 0 auto; padding: 20px 16px 32px; }
h1 { font-size: 19px; color: var(--strong); margin: 0 0 4px; }
p { margin: 0 0 14px; color: var(--muted); }
.card { background: var(--panel); border: 1px solid var(--line); border-radius: 10px; padding: 16px; margin-bottom: 14px; }
.code { font: 600 26px/1.2 ui-monospace, Menlo, Consolas, monospace; letter-spacing: 2px; color: var(--strong); margin: 4px 0 6px; }
label { display: block; font-size: 12px; font-weight: 600; color: var(--muted); margin: 12px 0 4px; }
input, select { width: 100%; font: inherit; color: var(--text); background: var(--raised); border: 1px solid var(--field); border-radius: 6px; padding: 8px 10px; }
button { margin-top: 16px; width: 100%; font: inherit; font-weight: 600; padding: 9px; border-radius: 6px; cursor: pointer;
  background: var(--amber-bg); border: 1px solid var(--amber-line); color: var(--amber-text); }
.hint { font-size: 12px; color: var(--muted); margin-top: 4px; }
</style>
</head>
<body>
<main>
  <h1>Set up %NAME%</h1>
  <p>This display shows what Diphy Labs is doing, sent to it over Bluetooth. It needs your Wi-Fi to show it on the LAN.</p>
  <div class="card">
    <label style="margin-top:0">Link code</label>
    <div class="code">%CODE%</div>
    <div class="hint">In Labs, open Relay and link this display (%BLE%) with this code. Only a Labs with the code can send to it.</div>
  </div>
  <form class="card" method="post" action="/save">
    <label for="ssid">Wi-Fi network</label>
    <input id="ssid" name="ssid" list="nets" value="%SSID%" autocomplete="off" required maxlength="32">
    <datalist id="nets">%NETS%</datalist>
    <label for="pass">Password</label>
    <input id="pass" name="pass" type="password" maxlength="63" placeholder="%PASSHINT%">
    <label for="name">Name of this display</label>
    <input id="name" name="name" value="%NAME%" maxlength="40">
    <div class="hint">Its page will be at http://%HOST%.local/ once it is on the network.</div>
    %ANTENNA%
    <button type="submit">Save and restart</button>
  </form>
</main>
</body>
</html>
)HTML";

static const char SAVED_PAGE[] = R"HTML(<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Saved</title><style>body{margin:0;background:#0b0f17;color:#d7deea;font:14px/1.5 ui-sans-serif,system-ui,sans-serif}
main{max-width:440px;margin:0 auto;padding:24px 16px}h1{font-size:19px;color:#fff}</style></head>
<body><main><h1>Saved</h1><p>The display restarts and joins %SSID%. Its page will be at <b>http://%HOST%.local/</b>.
Join that network again to open it.</p></main></body></html>
)HTML";
