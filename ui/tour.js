// SPDX-License-Identifier: AGPL-3.0-or-later
// Diphy Labs UI kit: a walking tour for a first visit. It dims the page, lights one part of it at
// a time and explains it in a small card beside it, with Back, Next and Skip. Seen once, it is
// remembered in this browser; /#tour starts it again (the page's guide links there).
//   Tour.start(id, steps)  starts it          Tour.first(id, steps)  starts it once per browser
// A step is { title, body (trusted HTML), at: a selector, or none for a card in the middle }.
// Steps whose part is missing or hidden on this station are left out.
(function () {
  const SEEN = 'diphy.tour.seen';
  const seenList = () => { try { return JSON.parse(localStorage.getItem(SEEN)) || []; } catch { return []; } };
  function seen(id) {
    const l = seenList();
    if (!l.includes(id)) { l.push(id); try { localStorage.setItem(SEEN, JSON.stringify(l)); } catch { /* not remembered */ } }
  }

  const still = matchMedia('(prefers-reduced-motion: reduce)');
  const shown = el => el && !el.closest('[hidden]') && el.getClientRects().length > 0;
  let cur = null; // { id, steps, i, root, hole, card, back, watch }

  function start(id, steps) {
    end(false);
    const list = steps.filter(s => !s.at || shown(document.querySelector(s.at)));
    if (!list.length) return;
    const root = document.createElement('div');
    root.className = 'tour';
    root.innerHTML = `<div class="tour-veil"></div><div class="tour-hole" hidden></div>
      <div class="tour-card" role="dialog" aria-modal="true" aria-labelledby="tour-title" aria-describedby="tour-body"></div>`;
    document.body.append(root);
    cur = { id, steps: list, i: 0, root, hole: root.querySelector('.tour-hole'), card: root.querySelector('.tour-card'), back: document.activeElement };
    // The veil takes the clicks, so nothing on the page changes under the tour.
    root.addEventListener('click', e => {
      const b = e.target.closest('[data-tour]');
      if (b) ({ next: () => go(cur.i + 1), back: () => go(cur.i - 1), skip: () => end(true), done: () => end(true) })[b.dataset.tour]();
    });
    root.addEventListener('keydown', key);
    root.addEventListener('mousedown', e => { if (!e.target.closest('.tour-card')) e.preventDefault(); }); // focus stays in the card
    const place = () => cur && position();
    addEventListener('resize', place);
    addEventListener('scroll', place, true);
    // The home page redraws its cards every few seconds, which can change a section's height.
    const ro = new ResizeObserver(place);
    ro.observe(document.body);
    cur.watch = () => { removeEventListener('resize', place); removeEventListener('scroll', place, true); ro.disconnect(); };
    go(0);
  }
  const first = (id, steps) => { if (!seenList().includes(id)) start(id, steps); };

  function key(e) {
    e.stopPropagation(); // the page's own keys (R, ?, ⌘K) wait until the tour is over
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); end(true); }
    else if (e.key === 'ArrowRight' && !e.target.closest('input, textarea')) { e.preventDefault(); go(cur.i + 1); }
    else if (e.key === 'ArrowLeft' && !e.target.closest('input, textarea')) { e.preventDefault(); go(cur.i - 1); }
    else if (e.key === 'Tab') { // keep focus inside the card
      const f = [...cur.card.querySelectorAll('a, button')];
      if (e.shiftKey && document.activeElement === f[0]) { e.preventDefault(); f.at(-1).focus(); }
      else if (!e.shiftKey && document.activeElement === f.at(-1)) { e.preventDefault(); f[0].focus(); }
    }
  }

  function go(i) {
    if (!cur) return;
    if (i >= cur.steps.length) { end(true); return; }
    cur.i = Math.max(0, i);
    const s = cur.steps[cur.i], last = cur.i === cur.steps.length - 1, welcome = !s.at;
    const stops = cur.steps.filter(x => x.at), stop = stops.indexOf(s) + 1;
    cur.card.innerHTML = `${welcome ? '' : `<p class="tour-count">${stop} of ${stops.length}</p>`}
      <h2 id="tour-title">${s.title}</h2><div id="tour-body" class="tour-body">${s.body}</div>
      <div class="tour-actions">${welcome
        ? `<span class="tour-quiet"><button type="button" data-tour="skip">Not now</button></span><button type="button" class="primary" data-tour="next">Show me around</button>`
        : `<span class="tour-quiet">${last ? '' : '<button type="button" data-tour="skip">Skip the tour</button>'}
           ${s.link ? `<a href="${s.link[1]}" target="${s.link[2] || '_self'}">${s.link[0]}</a>` : ''}</span>
           <button type="button" data-tour="back">Back</button>
           <button type="button" class="primary" data-tour="next">${last ? 'Done' : 'Next'}</button>`}</div>`;
    cur.card.classList.toggle('tour-welcome', welcome);
    const el = s.at && document.querySelector(s.at);
    if (el) bringIntoView(el);
    position();
    cur.card.querySelector('[data-tour="next"]').focus({ preventScroll: true });
  }

  // The part scrolls under the sticky header, with room for the card below it when it fits.
  function bringIntoView(el) {
    const head = document.querySelector('header.bar')?.getBoundingClientRect().bottom || 0;
    const r = el.getBoundingClientRect();
    if (r.top >= head + 8 && r.bottom <= innerHeight - 200) return; // already in sight
    if (el.closest('header.bar')) return;
    scrollTo({ top: scrollY + r.top - head - 16, behavior: still.matches ? 'auto' : 'smooth' });
  }

  // The lit part and the card beside it: below when there is room, above, or else at the bottom of the window.
  const PAD = 6, GAP = 12, EDGE = 16;
  function position() {
    const s = cur.steps[cur.i], el = s.at && document.querySelector(s.at), card = cur.card, hole = cur.hole;
    cur.root.classList.toggle('lit', !!el);
    hole.hidden = !el;
    card.style.left = card.style.top = '';
    if (!el) return; // the welcome card sits in the middle (CSS)
    const r = el.getBoundingClientRect();
    const top = Math.max(r.top - PAD, 0), bottom = Math.min(r.bottom + PAD, innerHeight);
    Object.assign(hole.style, { left: r.left - PAD + 'px', top: top + 'px', width: r.width + PAD * 2 + 'px', height: Math.max(bottom - top, 0) + 'px' });
    const w = card.offsetWidth, h = card.offsetHeight;
    const left = Math.min(Math.max(r.left, EDGE), innerWidth - w - EDGE);
    let y;
    if (bottom + GAP + h <= innerHeight - EDGE) y = bottom + GAP;
    else if (top - GAP - h >= EDGE) y = top - GAP - h;
    else y = innerHeight - h - EDGE;
    Object.assign(card.style, { left: Math.max(left, EDGE) + 'px', top: y + 'px' });
  }

  function end(remember) {
    if (!cur) return;
    if (remember) seen(cur.id);
    cur.watch();
    cur.root.remove();
    const back = cur.back;
    cur = null;
    back?.focus?.({ preventScroll: true });
  }

  window.Tour = { start, first, end };
})();
