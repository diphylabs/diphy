// SPDX-License-Identifier: AGPL-3.0-or-later
// The display's page on the LAN: what Labs sent over Bluetooth, read from /api/feed
// every few seconds. Everything is inline: the shack has no internet.
#pragma once

static const char PAGE[] = R"HTML(<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>Diphy Relay</title>
<style>
:root {
  --bg: #0b0f17; --panel: #111827; --raised: #172033; --line: #243049; --line-hi: #3b4a6b;
  --text: #d7deea; --soft: #c3cbe0; --strong: #fff; --muted: #8592a8; --heading: #aeb9cc;
  --amber: #ffb703; --amber-text: #ffd166; --cyan: #4cc9f0; --green: #06d6a0; --red: #ff6b6b; --off: #5a6478;
  --bar: #4cc9f0; --bar-hover: #9fe3f8;
  --font: "Red Hat Text", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  --display: "Red Hat Display", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
}
@media (prefers-color-scheme: light) {
  :root {
    --bg: #eef1f6; --panel: #fff; --raised: #f4f6fa; --line: #d9dfea; --line-hi: #b9c3d6;
    --text: #1f2635; --soft: #3a4357; --strong: #0b0f17; --muted: #5d6a80; --heading: #4a5670;
    --amber: #b86e00; --amber-text: #8a5200; --cyan: #0a78b5; --green: #0a8a66; --red: #c93636; --off: #9aa4b5;
    --bar: #0a78b5; --bar-hover: #075a88;
  }
}
* { box-sizing: border-box; }
html, body { margin: 0; background: var(--bg); color: var(--text); font: 13px/1.45 var(--font); }
header { display: flex; align-items: center; gap: 12px; flex-wrap: wrap; padding: 12px 16px;
  background: var(--panel); border-bottom: 1px solid var(--line); }
header .who { min-width: 0; }
header .kicker { font-size: 11px; font-weight: 600; letter-spacing: .6px; text-transform: uppercase; color: var(--muted); }
header h1 { margin: 0; font: 600 17px/1.2 var(--display); color: var(--strong); letter-spacing: .2px; }
.spacer { flex: 1; }
.pill { display: inline-flex; align-items: center; gap: 7px; padding: 4px 11px; border-radius: 999px;
  border: 1px solid var(--line-hi); background: var(--raised); font-size: 12px; white-space: nowrap; }
.dot { width: 8px; height: 8px; border-radius: 50%; background: var(--off); flex: none; }
.dot.working, .dot.on, .dot.ok { background: var(--green); }
.dot.problem, .dot.warn, .dot.watch { background: var(--amber); }
.dot.offline, .dot.alert { background: var(--red); }
.dot.info { background: var(--cyan); }
main { max-width: 1320px; margin: 0 auto; padding: 14px 16px 32px; display: grid; gap: 14px;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr)); align-items: start; }
.col { display: grid; gap: 14px; min-width: 0; }
.card { background: var(--panel); border: 1px solid var(--line); border-radius: 10px; padding: 14px; min-width: 0; }
.card h2 { margin: 0 0 10px; font-size: 11px; font-weight: 600; letter-spacing: .6px; text-transform: uppercase;
  color: var(--heading); display: flex; gap: 8px; align-items: baseline; }
.card h2 .r { margin-left: auto; text-transform: none; letter-spacing: 0; font-weight: 400; color: var(--muted); }
.empty { color: var(--muted); font-size: 12.5px; }
.num { font-variant-numeric: tabular-nums; }

.tiles { display: grid; grid-template-columns: repeat(4, 1fr); gap: 8px; }
.tile { background: var(--raised); border-radius: 8px; padding: 10px 10px 8px; min-width: 0; }
.tile b { display: block; font: 600 22px/1.15 var(--display); color: var(--strong); font-variant-numeric: tabular-nums; }
.tile span { color: var(--muted); font-size: 11.5px; }
@media (max-width: 400px) { .tiles { grid-template-columns: repeat(2, 1fr); } }

.chart { position: relative; margin-top: 14px; }
.chart svg { display: block; width: 100%; height: 96px; overflow: visible; }
.chart rect.b { fill: var(--bar); }
.chart rect.hit { fill: transparent; cursor: default; }
.chart g:hover rect.b { fill: var(--bar-hover); }
.chart line { stroke: var(--line); stroke-width: 1; }
.axis { display: flex; justify-content: space-between; color: var(--muted); font-size: 11px; margin-top: 4px; }
.tip { position: absolute; pointer-events: none; transform: translate(-50%, -100%); background: var(--raised);
  border: 1px solid var(--line-hi); border-radius: 6px; padding: 4px 8px; font-size: 12px; white-space: nowrap; display: none; }
.tip b { color: var(--strong); }
.bytool { margin-top: 12px; display: grid; gap: 5px; }
.bytool div { display: grid; grid-template-columns: 110px 1fr 48px; gap: 8px; align-items: center; }
.bytool i { display: block; height: 6px; border-radius: 0 3px 3px 0; background: var(--bar); min-width: 2px; }
.bytool span { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--soft); }
.bytool em { font-style: normal; text-align: right; color: var(--text); font-variant-numeric: tabular-nums; }

.rows { display: grid; }
.row { display: flex; gap: 10px; align-items: baseline; padding: 7px 0; border-top: 1px solid var(--line); min-width: 0; }
.row:first-child { border-top: 0; padding-top: 0; }
.row .dot { transform: translateY(-1px); }
.row .main { flex: 1; min-width: 0; }
.row .name { color: var(--strong); overflow: hidden; text-overflow: ellipsis; }
.row .sub { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.row .side { color: var(--muted); font-size: 12px; white-space: nowrap; font-variant-numeric: tabular-nums; text-align: right; }
.chips { display: flex; flex-wrap: wrap; gap: 6px; }
.chip { display: inline-flex; gap: 6px; align-items: center; padding: 3px 9px; border-radius: 5px; background: var(--raised);
  border: 1px solid var(--line); font-size: 12px; }
.chip.off { color: var(--muted); }

.item { padding: 9px 0 9px 12px; border-top: 1px solid var(--line); position: relative; }
.item:first-child { border-top: 0; }
.item::before { content: ""; position: absolute; left: 0; top: 10px; bottom: 10px; width: 3px; border-radius: 2px; background: var(--off); }
.item.alert::before { background: var(--red); }
.item.watch::before, .item.warn::before { background: var(--amber); }
.item.ok::before { background: var(--green); }
.item.info::before { background: var(--cyan); }
.item .top { display: flex; gap: 8px; align-items: baseline; }
.item .title { color: var(--strong); font-weight: 600; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.item .lv { font-size: 10.5px; font-weight: 600; letter-spacing: .5px; text-transform: uppercase; color: var(--muted); }
.item.alert .lv { color: var(--red); }
.item.watch .lv, .item.warn .lv { color: var(--amber-text); }
.item .when { margin-left: auto; color: var(--muted); font-size: 12px; white-space: nowrap; }
.item .text { color: var(--soft); overflow-wrap: anywhere; }
.item .src { color: var(--muted); font-size: 12px; }
footer { max-width: 1320px; margin: 0 auto; padding: 0 16px 24px; color: var(--muted); font-size: 11.5px; }
</style>
</head>
<body>
<header>
  <div class="who"><div class="kicker">Diphy Labs</div><h1 id="name">Relay</h1></div>
  <div class="spacer"></div>
  <span class="pill" id="link"><i class="dot"></i><span>Starting</span></span>
</header>
<main>
  <div class="col">
    <section class="card">
      <h2>Today <span class="r">last 24 hours</span></h2>
      <div class="tiles">
        <div class="tile"><b id="m-heard">0</b><span>heard</span></div>
        <div class="tile"><b id="m-new">0</b><span>new</span></div>
        <div class="tile"><b id="m-events">0</b><span>events</span></div>
        <div class="tile"><b id="m-alerts">0</b><span>alerts</span></div>
      </div>
      <div class="chart" id="chart" aria-label="Events every 10 minutes, the last six hours">
        <svg id="bars" preserveAspectRatio="none"></svg>
        <div class="axis"><span>6 hours ago</span><span>3 hours ago</span><span>now</span></div>
        <div class="tip" id="tip"></div>
      </div>
      <div class="bytool" id="hour"></div>
    </section>
    <section class="card"><h2>Radios <span class="r" id="radios-n"></span></h2><div class="rows" id="radios"></div></section>
    <section class="card"><h2>Tools</h2><div class="chips" id="tools"></div></section>
  </div>
  <div class="col">
    <section class="card"><h2>Alerts and changes <span class="r" id="items-n"></span></h2><div id="items"></div></section>
  </div>
  <div class="col">
    <section class="card"><h2>Heard just now</h2><div class="rows" id="activity"></div></section>
    <section class="card"><h2>Watchlist</h2><div class="rows" id="watches"></div></section>
    <section class="card"><h2>Favorites on the air</h2><div class="rows" id="favs"></div></section>
  </div>
</main>
<footer id="foot"></footer>
<script>
const $ = id => document.getElementById(id);
const esc = s => String(s == null ? "" : s).replace(/[&<>"]/g, c => ({"&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;"}[c]));
const fmtN = n => (n || 0).toLocaleString();
function fmtHz(hz) {
  if (!hz) return "";
  const [u, d] = hz >= 1e9 ? ["GHz", 1e9] : hz >= 1e6 ? ["MHz", 1e6] : hz >= 1e3 ? ["kHz", 1e3] : ["Hz", 1];
  return (Math.round(hz / d * 1e4) / 1e4) + " " + u;
}
let now = 0;
function ago(t) {
  if (!now || !t) return "";
  const s = Math.max(0, now - t);
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + " min ago";
  if (s < 86400) return Math.floor(s / 3600) + " h ago";
  return Math.floor(s / 86400) + " d ago";
}
const STATE = {working: "working", waiting: "waiting", problem: "problem", offline: "offline", free: "free"};
const LEVEL = {alert: "alert", watch: "watch", warn: "warning", ok: "back", info: "note"};

function linkPill(r) {
  let cls = "", text;
  if (r.auth === "bad") { cls = "alert"; text = "Labs uses another link code"; }
  else if (r.heard < 0) { text = "Waiting for Labs"; }
  else if (r.heard < 30) { cls = "ok"; text = "Live from Labs"; }
  else { cls = "warn"; text = "Labs last heard " + (r.heard < 120 ? r.heard + " s" : Math.floor(r.heard / 60) + " min") + " ago"; }
  $("link").innerHTML = '<i class="dot ' + cls + '"></i><span>' + esc(text) + "</span>";
}

function bars(hist) {
  const svg = $("bars"), n = hist.length || 36, W = 360, H = 96, gap = 2, w = W / n;
  const top = Math.max(1, ...hist);
  let out = '<line x1="0" x2="' + W + '" y1="' + (H - .5) + '" y2="' + (H - .5) + '"/>';
  hist.forEach((v, i) => {
    const h = v ? Math.max(2, (v / top) * (H - 6)) : 0, x = i * w + gap / 2, bw = w - gap, y = H - h;
    const r = Math.min(4, bw / 2, h);
    const path = h ? '<rect class="b" x="' + x + '" y="' + y + '" width="' + bw + '" height="' + h + '" rx="' + r + '"/>' +
      '<rect class="b" x="' + x + '" y="' + (y + r) + '" width="' + bw + '" height="' + (h - r) + '"/>' : "";
    out += '<g data-i="' + i + '" data-v="' + v + '">' + path + '<rect class="hit" x="' + (i * w) + '" y="0" width="' + w + '" height="' + H + '"/></g>';
  });
  svg.setAttribute("viewBox", "0 0 " + W + " " + H);
  svg.innerHTML = out;
}
$("bars").addEventListener("mousemove", e => {
  const g = e.target.closest("g"), tip = $("tip");
  if (!g) { tip.style.display = "none"; return; }
  const i = +g.dataset.i, v = +g.dataset.v, from = (36 - i) * 10, to = from - 10;
  const box = $("chart").getBoundingClientRect(), r = g.getBoundingClientRect();
  tip.innerHTML = "<b>" + fmtN(v) + "</b> events, " + (to ? from + " to " + to + " min ago" : "the last 10 min");
  tip.style.left = Math.min(Math.max(r.left + r.width / 2 - box.left, 60), box.width - 60) + "px";
  tip.style.top = "-4px";
  tip.style.display = "block";
});
$("bars").addEventListener("mouseleave", () => { $("tip").style.display = "none"; });

function rows(el, list, empty, f) {
  $(el).innerHTML = list && list.length ? list.map(f).join("") : '<div class="empty">' + esc(empty) + "</div>";
}

function render(d) {
  const r = d.relay, st = d.status || {}, m = st.metrics || {};
  now = d.now;
  $("name").textContent = r.name || "Relay";
  document.title = (r.name || "Relay") + " · Diphy Relay";
  linkPill(r);
  $("m-heard").textContent = fmtN(m.heard);
  $("m-new").textContent = fmtN(m.new);
  $("m-events").textContent = fmtN(m.events);
  $("m-alerts").textContent = fmtN(m.alerts);
  bars(m.hist || []);
  const hour = m.hour || [], top = Math.max(1, ...hour.map(h => h.n));
  $("hour").innerHTML = hour.length ? '<div class="empty" style="margin-bottom:2px">The last hour, by tool</div>' + hour.map(h =>
    "<div><span>" + esc(h.name) + '</span><i style="width:' + (h.n / top * 100) + '%"></i><em>' + fmtN(h.n) + "</em></div>").join("") : "";

  const radios = st.radios || [];
  $("radios-n").textContent = radios.length ? radios.filter(x => x.state === "working").length + " of " + radios.length + " working" : "";
  rows("radios", radios, "No radios yet.", x => '<div class="row"><i class="dot ' + esc(x.state) + '"></i><div class="main"><div class="name">' +
    esc(x.name) + '</div><div class="sub">' + esc([x.tool, x.note].filter(Boolean).join(", ")) + '</div></div><div class="side">' + esc(STATE[x.state] || x.state) + "</div></div>");
  const tools = st.tools || [];
  $("tools").innerHTML = tools.length ? tools.map(t => '<span class="chip' + (t.on ? "" : " off") + '"><i class="dot ' + (t.on ? "on" : "") + '"></i>' +
    esc(t.name) + (t.on ? "" : ", stopped") + "</span>").join("") : '<div class="empty">No tools yet.</div>';

  const items = d.items || [];
  $("items-n").textContent = items.length ? items.length + " kept here" : "";
  $("items").innerHTML = items.length ? items.map(it => '<div class="item ' + esc(it.lv) + '"><div class="top"><span class="title">' + esc(it.title) +
    '</span><span class="lv">' + esc(LEVEL[it.lv] || "") + '</span><span class="when">' + esc(ago(it.t)) + '</span></div><div class="text">' + esc(it.text) +
    '</div><div class="src">' + esc([it.src, fmtHz(it.f)].filter(Boolean).join(", ")) + "</div></div>").join("")
    : '<div class="empty">Nothing yet. Alerts from the Watchlist and the tools, radios and tools going up or down, and favorites coming on the air show up here.</div>';

  rows("activity", st.activity, "Nothing heard in the last few hours.", a => '<div class="row"><div class="main"><div class="name">' + esc(a.text) +
    '</div><div class="sub">' + esc([a.tool, fmtHz(a.f)].filter(Boolean).join(", ")) + '</div></div><div class="side">' + esc(ago(a.t)) + "</div></div>");
  rows("watches", st.watches, "No watches in the Watchlist.", w => '<div class="row"><i class="dot ' + (w.paused ? "" : w.on_air ? "watch" : "") +
    '"></i><div class="main"><div class="name">' + esc(w.name) + '</div><div class="sub">' + (w.paused ? "paused" : fmtN(w.on_air) + " on the air") +
    '</div></div><div class="side">' + fmtN(w.today) + " alerts today</div></div>");
  rows("favs", st.favs, "No favorites heard in the last 15 minutes.", f => '<div class="row"><i class="dot on"></i><div class="main"><div class="name">' +
    esc(f.name) + '</div><div class="sub">' + esc(fmtHz(f.f)) + '</div></div><div class="side">' + esc(ago(f.t)) + "</div></div>");
  $("foot").textContent = "This display, " + (r.name || "Relay") + " (" + r.id + "), at " + r.host + (r.ip ? " or " + r.ip : "") +
    ". It hears Labs over Bluetooth, firmware " + r.fw + ".";
}

async function tick() {
  try {
    const res = await fetch("/api/feed", {cache: "no-store"});
    const d = await res.json();
    render(d);
  } catch (e) {
    $("link").innerHTML = '<i class="dot alert"></i><span>This display does not answer</span>';
  }
  setTimeout(tick, 3000);
}
tick();
</script>
</body>
</html>
)HTML";
