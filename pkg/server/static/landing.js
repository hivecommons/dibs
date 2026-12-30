/* Hero slot machine — the blank in "Let's make the best ____" spins through the
   CNCF landscape categories and lands on a random one every few seconds.
   Implementation notes:
   - The reel is a strip of rows; spinning = translateY with a decelerating
     cubic-bezier, so the browser animates it on the compositor (no rAF loop,
     no timer drift, cheap when backgrounded).
   - Rows are appended in randomized order each spin, so consecutive landings
     don't repeat and the sequence isn't predictable.
   - Pauses when the tab is hidden and when the user hovers/focuses the hero, so
     it never animates unseen or fights someone reading it.
   - prefers-reduced-motion: swaps text without motion. */
(function () {
  var CNCF_CATEGORIES = [
    'observability', 'service mesh', 'container runtime', 'CI/CD',
    'orchestration', 'API gateway', 'cloud native storage', 'serverless',
    'key management', 'database', 'streaming & messaging', 'service proxy',
    'scheduling & orchestration', 'chaos engineering', 'security & compliance',
    'application definition', 'automation & configuration', 'coordination & discovery',
    'remote procedure call', 'cloud native network', 'registry',
    'continuous optimization', 'feature flagging', 'developer platform'
  ];
  var SPIN_MS = 2600, HOLD_MS = 2600, ROWS = 14;

  var win = document.getElementById('slot-window');
  var reel = document.getElementById('slot-reel');
  if (!win || !reel) return;

  var reduced = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  var paused = false, timer = null;

  function shuffled() {
    var a = CNCF_CATEGORIES.slice();
    for (var i = a.length - 1; i > 0; i--) {
      var j = Math.floor(Math.random() * (i + 1)); var t = a[i]; a[i] = a[j]; a[j] = t;
    }
    return a;
  }
  function row(text) {
    var el = document.createElement('span');
    el.className = 'slot-item'; el.textContent = text; return el;
  }
  /* Width is set from the widest category so the underline doesn't jitter as
     rows pass; measured once against the real font. */
  function sizeWindow() {
    /* Measure INSIDE the window so the probe inherits the heading's real font
       size (the h1 uses clamp(), so body-level measurement is far too small).
       Pin an exact width, not a min-width: the line is centered, so a reel that
       resizes per category drags "Let's make the best" left and right on every
       spin. Fixed width == the lead text never moves. */
    var probe = document.createElement('span');
    probe.className = 'slot-item';
    probe.style.cssText = 'position:absolute;visibility:hidden;white-space:nowrap;left:-9999px;top:0';
    win.appendChild(probe);
    var max = 0;
    CNCF_CATEGORIES.forEach(function (c) {
      probe.textContent = c;
      max = Math.max(max, probe.getBoundingClientRect().width);
    });
    win.removeChild(probe);
    if (max) {
      var px = Math.ceil(max) + 2;
      win.style.width = px + 'px';
      win.style.minWidth = px + 'px';
      win.style.maxWidth = px + 'px';
    }
  }

  /* Re-measure when the viewport changes: the clamp() font size is vw-based. */
  var sizeTimer = null;
  window.addEventListener('resize', function () {
    clearTimeout(sizeTimer);
    sizeTimer = setTimeout(sizeWindow, 150);
  });

  var current = CNCF_CATEGORIES[Math.floor(Math.random() * CNCF_CATEGORIES.length)];

  function render(landing) {
    /* Strip of filler rows ending on the landing row; we translate to the last. */
    reel.className = 'slot-reel';
    reel.style.transform = 'translateY(0)';
    reel.innerHTML = '';
    reel.appendChild(row(current));
    var pool = shuffled().filter(function (c) { return c !== landing; });
    for (var i = 0; i < ROWS; i++) reel.appendChild(row(pool[i % pool.length]));
    reel.appendChild(row(landing));
  }

  function spin() {
    if (paused) return schedule();
    var landing = CNCF_CATEGORIES[Math.floor(Math.random() * CNCF_CATEGORIES.length)];
    if (landing === current && CNCF_CATEGORIES.length > 1) return spin();
    render(landing);
    var rowH = reel.firstChild ? reel.firstChild.offsetHeight : 0;
    var distance = rowH * (reel.childNodes.length - 1);
    if (reduced || !rowH) {
      reel.innerHTML = ''; reel.appendChild(row(landing));
      current = landing; win.setAttribute('aria-label', "Let's make the best " + landing);
      return schedule();
    }
    reel.style.setProperty('--slot-dur', SPIN_MS + 'ms');
    /* Force layout so the transition starts from translateY(0). */
    void reel.offsetHeight;
    reel.classList.add('spinning');
    reel.style.transform = 'translateY(-' + distance + 'px)';
    window.setTimeout(function () {
      current = landing;
      win.setAttribute('aria-label', "Let's make the best " + landing);
      win.classList.add('landed');
      window.setTimeout(function () { win.classList.remove('landed'); }, 450);
      schedule();
    }, SPIN_MS);
  }

  function schedule() { window.clearTimeout(timer); timer = window.setTimeout(spin, HOLD_MS); }

  function setPaused(p) { paused = p; if (!p) schedule(); }
  document.addEventListener('visibilitychange', function () { setPaused(document.hidden); });
  win.addEventListener('mouseenter', function () { setPaused(true); });
  win.addEventListener('mouseleave', function () { setPaused(false); });
  win.addEventListener('focusin', function () { setPaused(true); });
  win.addEventListener('focusout', function () { setPaused(false); });

  sizeWindow();
  if (document.fonts && document.fonts.ready && typeof document.fonts.ready.then === 'function') {
    document.fonts.ready.then(sizeWindow);
  }
  reel.appendChild(row(current));
  win.setAttribute('aria-label', "Let's make the best " + current);
  schedule();
})();

(function () {
  var STEPS = [
    { node: 0, pos: 0,   label: 'An idea gets listed. <b>Costs the ideator nothing</b> but the thought \u2014 no repo to start, no tokens to spend, no decade of maintenance signed up for.' },
    { node: 1, pos: 50,  label: 'It is matched to a repo that already lives in that problem space. <b>The issue is filed under the ideator\u2019s name.</b>' },
    { node: 2, pos: 100, label: 'A clanker with prepaid capacity picks it up. <b>Those tokens expire unused otherwise</b> \u2014 spending them on real work is pure recovered value.' },
    { node: -1, pos: 100, label: 'Ships. <b>The ideator spent no time or money, the repo gained a feature and a contributor, the clanker turned a sunk cost into something that exists.</b>' }
  ];
  var HOLD_MS = 3400;

  var packet = document.getElementById('flow-packet');
  var fill = document.getElementById('flow-fill');
  var caption = document.getElementById('flow-caption');
  var stepsEl = document.getElementById('flow-steps');
  var section = document.getElementById('flow');
  if (!packet || !fill || !caption || !stepsEl || !section) return;

  var nodes = [0, 1, 2].map(function (i) { return document.getElementById('flow-n' + i); });
  var idx = 0, timer = null, paused = false, seen = false;

  var dots = STEPS.map(function (_, i) {
    var b = document.createElement('button');
    b.className = 'flow-dot';
    b.type = 'button';
    b.setAttribute('role', 'tab');
    b.setAttribute('aria-label', 'Step ' + (i + 1) + ' of ' + STEPS.length);
    b.addEventListener('click', function () { show(i); restart(); });
    stepsEl.appendChild(b);
    return b;
  });

  function show(i) {
    idx = ((i % STEPS.length) + STEPS.length) % STEPS.length;
    var st = STEPS[idx];
    nodes.forEach(function (n, k) { if (n) n.classList.toggle('active', k === st.node); });
    packet.classList.toggle('on', st.node >= 0);
    packet.style.left = 'calc(8% + ' + st.pos + '% * 0.84)';
    fill.style.width = st.pos + '%';
    caption.innerHTML = st.label;
    dots.forEach(function (d, k) {
      d.classList.toggle('on', k === idx);
      d.setAttribute('aria-selected', k === idx ? 'true' : 'false');
    });
  }

  function tick() { if (!paused) show(idx + 1); timer = setTimeout(tick, HOLD_MS); }
  function restart() { clearTimeout(timer); timer = setTimeout(tick, HOLD_MS); }
  function setPaused(p) { paused = p; }

  section.addEventListener('mouseenter', function () { setPaused(true); });
  section.addEventListener('mouseleave', function () { setPaused(false); });
  section.addEventListener('focusin', function () { setPaused(true); });
  section.addEventListener('focusout', function () { setPaused(false); });
  document.addEventListener('visibilitychange', function () { setPaused(document.hidden); });

  show(0);

  // only start cycling once it is actually on screen
  if (typeof IntersectionObserver === 'function') {
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (e) {
        if (e.isIntersecting && !seen) { seen = true; restart(); io.disconnect(); }
      });
    }, { threshold: 0.25 });
    io.observe(section);
  } else {
    restart();
  }
})();
