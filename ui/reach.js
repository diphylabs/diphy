// SPDX-License-Identifier: AGPL-3.0-or-later
// Draws how far a station hears in each direction, seen from above with north up.
// Aircraft and Vessels show it in their radios popover.
(function () {
  const RAD = Math.PI / 180, C = 110, R = 92;
  const POINTS = ['north', 'north-east', 'east', 'south-east', 'south', 'south-west', 'west', 'north-west'];
  const SCALES = [10, 20, 40, 60, 80, 100, 150, 200, 250, 300, 400, 500, 700]; // km at the outer ring

  // reach: {hours, step, km: [from north, clockwise]}; gap says what an empty direction can mean.
  function draw(box, reach, gap) {
    const km = reach?.km || [], top = Math.max(0, ...km);
    box.hidden = !top;
    if (!top) return;
    const outer = SCALES.find(v => v >= top) || SCALES.at(-1), dir = i => (i + .5) * reach.step;
    const far = `${Math.round(top)} km, to the ${POINTS[Math.round(dir(km.indexOf(top)) / 45) % 8]}`;
    const pts = km.map((v, i) => `${(C + v / outer * R * Math.sin(dir(i) * RAD)).toFixed(1)},${(C - v / outer * R * Math.cos(dir(i) * RAD)).toFixed(1)}`).join(' ');
    const text = (x, y, s, more = '') => `<text x="${x}" y="${y}" style="fill:var(--muted);font-size:9px;${more}">${s}</text>`;
    box.innerHTML = `<h2>How far you hear, by direction</h2>
      <svg viewBox="0 0 220 220" style="display:block;width:210px;max-width:100%;margin:0 auto" role="img" aria-label="Range by direction in the last ${reach.hours} hours: up to ${far}">
      ${[outer / 2, outer].map(k => `<circle cx="${C}" cy="${C}" r="${k / outer * R}" style="fill:none;stroke:var(--line-hi);stroke-dasharray:2 4"/>${text(C + 3, C - k / outer * R + 10, k + ' km')}`).join('')}
      ${[['N', C, 9], ['E', 212, C + 3], ['S', C, 217], ['W', 8, C + 3]].map(([t, x, y]) => text(x, y, t, 'font-weight:600;text-anchor:middle')).join('')}
      <polygon points="${pts}" style="fill:var(--accent2);fill-opacity:.16;stroke:var(--accent2);stroke-width:1.5;stroke-linejoin:round"/><circle cx="${C}" cy="${C}" r="3" style="fill:var(--secondary)"/></svg>
      <p class="hint" style="padding:6px 0 0">Farthest in the last ${reach.hours} hours: ${far}. ${gap}</p>`;
  }
  window.Reach = { draw };
})();
