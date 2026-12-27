// SPDX-License-Identifier: AGPL-3.0-or-later
// Plays a past day back on a Leaflet map: what moved, where it went, with a time bar
// under the map. Aircraft and Vessels use it. The tracks are drawn on two canvases:
// where things have been stays on one and only grows as time passes, and what is
// there now is drawn on the other for every frame, so a busy day still runs smoothly.
(function () {
  const PLAY = '<svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M4 2.2v11.6L13.5 8z"/></svg>';
  const PAUSE = '<svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M3.5 2.5h3v11h-3zM9.5 2.5h3v11h-3z"/></svg>';
  const BINS = 48, MARGIN = 0.3; // the canvases reach past the map's edges, so dragging it shows no gap

  // map, a Leaflet map. o: els {play, clock, scrub, hist}; color(value, item) of a point's fourth number;
  // icon(ctx, item, value, heading, picked) draws an item around 0, 0; label(item) -> lines;
  // counted ("in the air"); trail, seconds drawn bright behind each; seconds the day takes to play; onPick(id).
  function create(map, o) {
    const { els } = o;
    const pane = map.createPane('replay');
    pane.style.zIndex = 450;
    pane.style.pointerEvents = 'none';
    const [past, now] = [0, 1].map(() => pane.appendChild(Object.assign(document.createElement('canvas'), { className: 'leaflet-zoom-hide' })));
    const pc = past.getContext('2d'), nc = now.getContext('2d');
    let items = [], from = new Date(), length = 86400, until = 86400;
    let clock = 0, drawnTo = 0, picked = null, playing = false, shown = false, last = 0, size = { x: 0, y: 0 };
    const token = n => getComputedStyle(document.documentElement).getPropertyValue(n).trim();
    let look = {};

    const timeAt = s => new Date(+from + s * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });

    // Fits the canvases to the map and works out where every point falls on them.
    function reset() {
      if (!shown) return;
      const view = map.getSize(), dpr = window.devicePixelRatio || 1;
      size = { x: Math.round(view.x * (1 + 2 * MARGIN)), y: Math.round(view.y * (1 + 2 * MARGIN)) };
      const origin = map.containerPointToLayerPoint([-view.x * MARGIN, -view.y * MARGIN]).round();
      for (const c of [past, now]) {
        c.width = size.x * dpr; c.height = size.y * dpr;
        c.style.width = size.x + 'px'; c.style.height = size.y + 'px';
        c.getContext('2d').setTransform(dpr, 0, 0, dpr, 0, 0);
        L.DomUtil.setPosition(c, origin);
      }
      for (const it of items) {
        it.xy = new Float32Array(it.points.length * 2);
        it.points.forEach((p, i) => {
          const q = map.latLngToLayerPoint([p[1], p[2]]);
          it.xy[2 * i] = q.x - origin.x; it.xy[2 * i + 1] = q.y - origin.y;
        });
      }
      look = { primary: token('--primary'), bg: token('--cv-label-bg'), text: token('--cv-label-text'), font: getComputedStyle(document.body).fontFamily };
      drawnTo = 0;
      pc.clearRect(0, 0, size.x, size.y);
      draw();
    }

    // The index of the last point at or before t.
    function indexAt(it, t) {
      let lo = 0, hi = it.points.length - 1;
      while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (it.points[mid][0] <= t) lo = mid; else hi = mid - 1; }
      return lo;
    }
    function at(it, t) {
      const p = it.points, i = indexAt(it, t), n = Math.min(i + 1, p.length - 1), xy = it.xy;
      const f = n > i ? Math.max(0, Math.min(1, (t - p[i][0]) / (p[n][0] - p[i][0]))) : 0;
      return { i, x: xy[2 * i] + (xy[2 * n] - xy[2 * i]) * f, y: xy[2 * i + 1] + (xy[2 * n + 1] - xy[2 * i + 1]) * f, v: p[i][3] < 0 ? null : p[i][3] };
    }
    // Which way it goes: from the points around t, or the last way it went while it stands still.
    function heading(it, i) {
      const xy = it.xy;
      for (let k = Math.min(i, it.points.length - 2); k >= 0; k--) {
        const dx = xy[2 * k + 2] - xy[2 * k], dy = xy[2 * k + 3] - xy[2 * k + 1];
        if (dx * dx + dy * dy > 1) return Math.atan2(dx, -dy);
      }
      return null;
    }
    // The track between two times. One colour, or each stretch in its own.
    function trail(ctx, it, a, b, color) {
      const p = it.points;
      a = Math.max(a, p[0][0]); b = Math.min(b, p[p.length - 1][0]);
      if (!(b > a)) return;
      const s = at(it, a), e = at(it, b);
      let style = color || o.color(s.v, it);
      ctx.beginPath(); ctx.moveTo(s.x, s.y);
      for (let i = s.i + 1; i <= e.i; i++) {
        const x = it.xy[2 * i], y = it.xy[2 * i + 1], c = color || o.color(p[i][3] < 0 ? null : p[i][3], it);
        ctx.lineTo(x, y);
        if (c !== style) { ctx.strokeStyle = style; ctx.stroke(); ctx.beginPath(); ctx.moveTo(x, y); style = c; }
      }
      ctx.lineTo(e.x, e.y);
      ctx.strokeStyle = style; ctx.stroke();
    }

    function draw() {
      if (!shown) return;
      if (clock < drawnTo) { drawnTo = 0; pc.clearRect(0, 0, size.x, size.y); }
      pc.lineWidth = 1; pc.globalAlpha = .35;
      let up = 0;
      nc.clearRect(0, 0, size.x, size.y);
      nc.lineJoin = 'round';
      const here = [];
      for (const it of items) {
        const on = it.start <= clock && it.end >= clock;
        if (on) up++;
        if (!it.points.length) continue;
        if (it.points[0][0] <= clock && it.points[it.points.length - 1][0] > drawnTo) trail(pc, it, drawnTo, clock);
        if (on && it.points[0][0] <= clock) here.push(it);
      }
      drawnTo = clock;
      nc.lineWidth = 2; nc.globalAlpha = .85;
      for (const it of here) if (it.id !== picked) trail(nc, it, clock - o.trail, clock);
      const pick = items.find(it => it.id === picked && it.points.length);
      nc.globalAlpha = 1;
      if (pick) { nc.lineWidth = 3; trail(nc, pick, 0, length, look.primary); }
      for (const it of here) if (it !== pick) mark(it, false);
      if (pick) mark(pick, true);
      els.clock.innerHTML = `${timeAt(clock)}<small>${up} ${o.counted}</small>`;
      els.scrub.value = clock;
      els.scrub.setAttribute('aria-valuetext', timeAt(clock));
      els.hist.querySelector('.head')?.setAttribute('x', clock / length * 288 - .7);
    }
    function mark(it, hot) {
      const p = at(it, Math.max(clock, it.points[0][0]));
      it.x = p.x; it.y = p.y;
      nc.save(); nc.translate(p.x, p.y);
      o.icon(nc, it, p.v, heading(it, p.i), hot);
      nc.restore();
      if (!hot) return;
      const lines = o.label(it).filter(Boolean);
      nc.font = `600 11px ${look.font}`;
      const w = Math.max(...lines.map(l => nc.measureText(l).width)) + 12, h = lines.length * 14 + 5;
      nc.fillStyle = look.bg; nc.beginPath(); nc.roundRect(p.x + 16, p.y - h / 2, w, h, 4); nc.fill();
      nc.fillStyle = look.text; nc.textBaseline = 'middle';
      lines.forEach((l, i) => { nc.font = `${i ? 400 : 600} 11px ${look.font}`; nc.fillText(l, p.x + 22, p.y - h / 2 + 9.5 + i * 14); });
    }

    function histogram() {
      const b = Array(BINS).fill(0);
      for (const it of items) b[Math.max(0, Math.min(BINS - 1, Math.floor(it.start / length * BINS)))]++;
      const mx = Math.max(1, ...b), w = 288 / BINS;
      els.hist.innerHTML = b.map((v, i) => `<rect x="${i * w + .5}" y="${34 - v / mx * 32}" width="${w - 1}" height="${v / mx * 32}" rx=".8" style="fill:var(--accent2);opacity:.5"/>`).join('')
        + '<rect class="head" y="0" width="1.4" height="34" style="fill:var(--primary)"/>';
    }

    function play(on) {
      playing = !!on && items.length > 0;
      if (playing && clock >= until - 60) clock = 0;
      els.play.innerHTML = playing ? PAUSE : PLAY;
      els.play.setAttribute('aria-label', playing ? 'Pause' : 'Play the day');
      last = performance.now();
      if (playing) requestAnimationFrame(frame);
    }
    function frame(t) {
      if (!playing) return;
      if (t - last > 33) {
        clock = Math.min(until, clock + Math.min(200, t - last) / 1000 * length / o.seconds);
        last = t;
        draw();
        if (clock >= until) return play(false);
      }
      requestAnimationFrame(frame);
    }

    els.play.onclick = () => play(!playing);
    els.scrub.oninput = () => { clock = Math.min(until, +els.scrub.value); draw(); };
    map.on('moveend zoomend resize', reset);
    map.on('click', e => { // what is nearest to the click, if anything is near
      if (!shown) return;
      const view = map.getSize(), x = e.containerPoint.x + view.x * MARGIN, y = e.containerPoint.y + view.y * MARGIN;
      let best = null, d2 = 18 * 18;
      for (const it of items) {
        if (!it.points.length || it.start > clock || it.end < clock || it.x == null) continue;
        const d = (it.x - x) ** 2 + (it.y - y) ** 2;
        if (d < d2) { best = it; d2 = d; }
      }
      api.pick(best?.id ?? null);
      o.onPick(picked);
    });

    const api = {
      // items: {id, start, end, points: [[seconds, lat, lon, value], …]}, times in seconds from start.
      load(start, seconds, list, now = seconds) {
        play(false);
        from = start; length = seconds; items = list; until = Math.max(60, Math.min(seconds, now)); picked = null;
        for (const it of items) it.x = null;
        els.scrub.max = length;
        clock = 0;
        histogram(); reset();
      },
      show(on) { shown = on; pane.style.display = on ? '' : 'none'; if (on) reset(); else play(false); },
      pick(id) { picked = id; draw(); },
      seek(s) { play(false); clock = Math.max(0, Math.min(until, s)); draw(); },
      play, repaint: () => { histogram(); reset(); }, timeAt,
      get playing() { return playing; }, get clock() { return clock; }, get picked() { return picked; },
    };
    api.show(false); play(false);
    return api;
  }
  window.Replay = { create };
})();
