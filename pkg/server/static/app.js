/* All URLs are RELATIVE so the app works at the root (dibs.hivecommons.dev)
   or behind any reverse-proxy prefix (DIBS_BASE_PATH). */
(function () {
  'use strict';
  // Test seam for pkg/server/uijs_test.go: its node harness defines
  // __dibsTestScope before loading this file, and receives an evaluator that
  // runs test code inside this closure (to stub a helper or set state, then
  // call the real function). Browsers never define it, so this is inert.
  if (typeof window.__dibsTestScope === 'function') {
    window.__dibsTestScope(function (src) { return eval(src); });
  }
  var editingId = null;
  var anon = false; // flipped when /api/me says we're not signed in
  var isAdmin = false;
  var reducedMotion = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  var FLY_MS = reducedMotion ? 0 : 260;

  function $(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, function (c) {
      return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c];
    });
  }
  function showErr(msg) {
    var e = $('err'); e.textContent = msg; e.style.display = msg ? 'block' : 'none';
  }
  function showOk(msg) {
    var e = $('ok'); e.innerHTML = msg; e.style.display = msg ? 'block' : 'none';
  }
  function parseResponse(r) {
    return r.text().then(function (text) {
      var j = null;
      if (text) { try { j = JSON.parse(text); } catch (e) { j = null; } }
      if (!r.ok) {
        var e = new Error(j && j.error ? j.error : ('HTTP ' + r.status));
        e.status = r.status;
        throw e;
      }
      if (j === null) throw new Error('HTTP ' + r.status + ': unexpected non-JSON response');
      return j;
    });
  }
  function api(method, path, body) {
    return fetch('api/' + path, {
      method: method,
      headers: body ? { 'Content-Type': 'application/json' } : {},
      body: body ? JSON.stringify(body) : undefined,
      credentials: 'same-origin'
    }).then(function (r) {
      if (r.status === 204) return null;
      return parseResponse(r);
    });
  }
  function apiForm(path, form) {
    return fetch('api/' + path, {
      method: 'POST',
      body: form,
      credentials: 'same-origin'
    }).then(function (r) {
      return parseResponse(r);
    });
  }
  function badgeChips(badges, mini) {
    return (badges || []).map(function (b) {
      return '<span class="badge-chip' + (mini ? ' mini' : '') + '" title="' + esc(b.desc) + '">' +
        esc(b.emoji) + ' ' + esc(b.name) + '</span>';
    }).join('');
  }
  var LIGHTBULB_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M9 18h6"/><path d="M10 22h4"/><path d="M8.5 14.5c-1.4-1.1-2.2-2.8-2.2-4.6a5.7 5.7 0 1 1 11.4 0c0 1.8-.8 3.5-2.2 4.6-.7.6-1 1.1-1 2H9.5c0-.9-.3-1.4-1-2Z"/></svg>';
  var PERSON_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8Zm7 8a7 7 0 0 0-14 0" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';
  var GITHUB_SVG = '<svg viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M8 0a8 8 0 0 0-2.53 15.59c.4.07.55-.17.55-.38v-1.33c-2.23.49-2.7-1.08-2.7-1.08-.37-.93-.9-1.18-.9-1.18-.73-.5.06-.49.06-.49.8.06 1.23.83 1.23.83.72 1.22 1.88.87 2.34.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .68-.21 2.2.82A7.6 7.6 0 0 1 8 3.88c.68 0 1.36.09 2 .27 1.53-1.03 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.28.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48v2.18c0 .21.15.45.55.38A8 8 0 0 0 8 0Z"/></svg>';
  var KEY_SVG = '<svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="M7 14a4 4 0 1 1 2.83-6.83A4 4 0 0 1 7 14Zm4-4h10v3h-3v3h-3v-3h-4" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>';
  // Idea-symbol chip — no dollar prefix; repo tickers use .tsym exclusively.
  function symChip(symbol) {
    return symbol ? '<span class="idea-chip">' + LIGHTBULB_SVG + esc(symbol) + '</span> ' : '';
  }

  /* ── navigation: ONE page. Old view names map to section anchors
     (smooth scroll) or modals — show()/data-goto stay compatible. ── */
  var authViews = { desk: 1, mine: 1, repos: 1, admin: 1, edit: 1, match: 1, feed: 1, launch: 1, idea: 1 };
  var SECTION_OF = { home: 'sec-market', desk: 'sec-desk', mine: 'sec-desk', admin: 'sec-admin', browse: 'sec-ideas', repos: 'sec-repos', credits: 'sec-board' };
  var MODAL_OF = { edit: 'modal-edit', idea: 'modal-idea', match: 'modal-match', launch: 'modal-launch', feed: 'modal-feed', donate: 'modal-donate' };

  /* modals: flows float over the one page */
  var openModalId = null, modalReturnFocus = null;
  function openModal(id) {
    if (openModalId && openModalId !== id) { $(openModalId).hidden = true; }
    else if (!openModalId) { modalReturnFocus = document.activeElement; }
    openModalId = id;
    var m = $(id);
    m.hidden = false;
    m.scrollTop = 0;
    document.body.classList.add('modal-open');
    var c = m.querySelector('.modal-close');
    if (c) c.focus();
  }
  function closeModal() {
    if (!openModalId) return;
    $(openModalId).hidden = true;
    openModalId = null;
    document.body.classList.remove('modal-open');
    activeDeck = null;
    if (modalReturnFocus && modalReturnFocus.focus) modalReturnFocus.focus();
    modalReturnFocus = null;
  }
  document.querySelectorAll('[data-close-modal]').forEach(function (b) {
    b.addEventListener('click', closeModal);
  });
  document.querySelectorAll('.modal').forEach(function (m) {
    m.addEventListener('click', function (ev) { if (ev.target === m) closeModal(); });
  });

  /* lazy per-section loading: sections fetch on first scroll-into-view.
     Observation starts once identity is known, so authed loaders never
     fire for anonymous visitors. */
  var sectionLoaded = {};
  var SECTION_LOADERS = {
    'sec-market': function () { loadTerminal(); if (!anon) loadDeskSummary(); },
    'sec-desk':   function () { loadDesk(); loadStats(); },
    'sec-admin':  function () { if (isAdmin) loadAdminIdeas(); },
    'sec-ideas':  function () { loadBoard(); if (!anon) loadBrowse(); },
    'sec-repos':  function () { loadRepos(); },
    'sec-board':  function () { loadCredits(); }
  };
  function ensureSection(id, force) {
    if (!force && sectionLoaded[id]) return;
    var el = document.getElementById(id);
    if (!el || (anon && el.hasAttribute('data-auth'))) return;
    sectionLoaded[id] = true;
    SECTION_LOADERS[id]();
  }
  var secIO = ('IntersectionObserver' in window) ?
    new IntersectionObserver(function (entries) {
      entries.forEach(function (e) { if (e.isIntersecting) ensureSection(e.target.id); });
    }, { rootMargin: '240px' }) : null;
  var chartPanelVisible = !('IntersectionObserver' in window);
  var activeSection = 'sec-market';
  function startSections() {
    sectionLoaded = {};
    document.querySelectorAll('main section.sheet').forEach(function (s) {
      if (secIO) { secIO.unobserve(s); secIO.observe(s); } // (re-)observe → initial intersection fires
      else ensureSection(s.id);
    });
  }

  function show(view) {
    if (anon && authViews[view]) view = 'home';
    if (view === 'admin' && !isAdmin) view = 'home';
    showErr(''); showOk('');
    if (MODAL_OF[view]) { openModal(MODAL_OF[view]); return; }
    closeModal();
    activeDeck = null;
    var sec = SECTION_OF[view] || 'sec-market';
    activeSection = sec;
    ensureSection(sec, true);
    var el = document.getElementById(sec);
    if (el) el.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth' });
    loadNotifs();
    if (!anon) loadGamebar();
  }
  document.querySelectorAll('[data-goto]').forEach(function (b) {
    b.addEventListener('click', function () { show(b.dataset.goto); });
  });

  /* ── jump menu: keyboard-first command palette. The nav gets out of the
     way — ⌘K / Ctrl-K / "/" opens it; type to filter; ↑↓ + Enter runs.
     Focus stays trapped on the input (combobox + aria-activedescendant),
     so the dialog is fully keyboard- and screen-reader-operable. ── */
  var JUMP_ITEMS = [
    { label: 'Market', kind: 'go', hint: 'Tape, chart, exchange stats', run: function () { show('home'); } },
    { label: 'My desk', kind: 'go', auth: true, hint: 'Positions, matches, activity', run: function () { show('desk'); } },
    { label: 'Idea board', kind: 'go', hint: 'Every public idea, live', run: function () { show('browse'); } },
    { label: 'Repos', kind: 'go', auth: true, hint: 'Opt in, set appetite', run: function () { show('repos'); } },
    { label: 'All ideas', kind: 'go', auth: true, admin: true, hint: 'Admin oversight, read only', run: function () { show('admin'); } },
    { label: 'Leaderboard', kind: 'go', hint: 'Rankings and credit wall', run: function () { show('credits'); } },
    { label: 'Donate tokens', kind: 'do', hint: 'Contribute spare AI capacity to a hive', run: function () { openDonate(); } },
    { label: 'List an idea', kind: 'do', hint: 'Guided 3-step listing', run: function () {
        if (anon) { $('signin-overlay').hidden = false; $('so-signin').focus(); } else openEdit(null);
      } },
    { label: 'Review matches', kind: 'do', auth: true, hint: 'Open your match queue', run: function () {
        show('desk'); selectDeskTab('matches');
      } }
  ];
  var jumpMatches = [], jumpActive = 0, jumpLastFocus = null;
  function jumpFilter() {
    var q = $('jump-input').value.trim().toLowerCase();
    jumpMatches = JUMP_ITEMS.filter(function (it) {
      if (it.auth && anon) return false;
      if (it.admin && !isAdmin) return false;
      return !q || (it.label + ' ' + it.hint).toLowerCase().indexOf(q) !== -1;
    });
    if (jumpActive >= jumpMatches.length) jumpActive = 0;
    var list = $('jump-list');
    if (!jumpMatches.length) {
      list.innerHTML = '<li class="jl-empty" role="option" aria-disabled="true" id="jump-opt-none">No match.</li>';
      $('jump-input').setAttribute('aria-activedescendant', '');
      return;
    }
    list.innerHTML = jumpMatches.map(function (it, i) {
      return '<li role="option" id="jump-opt-' + i + '" aria-selected="' + (i === jumpActive) + '">' +
        '<span class="jl-kind">' + (it.kind === 'do' ? 'ACTION' : 'GO') + '</span>' +
        '<span>' + esc(it.label) + '</span>' +
        '<span class="jl-hint">' + esc(it.hint) + '</span></li>';
    }).join('');
    $('jump-input').setAttribute('aria-activedescendant', 'jump-opt-' + jumpActive);
    list.querySelectorAll('li[role=option]').forEach(function (li, i) {
      li.addEventListener('click', function () { jumpRun(i); });
      li.addEventListener('mousemove', function () { if (jumpActive !== i) { jumpActive = i; jumpPaint(); } });
    });
  }
  function jumpPaint() {
    $('jump-list').querySelectorAll('li[role=option]').forEach(function (li, i) {
      li.setAttribute('aria-selected', String(i === jumpActive));
    });
    $('jump-input').setAttribute('aria-activedescendant', 'jump-opt-' + jumpActive);
    var el = document.getElementById('jump-opt-' + jumpActive);
    if (el && el.scrollIntoView) el.scrollIntoView({ block: 'nearest' });
  }
  function jumpRun(i) {
    var it = jumpMatches[i];
    if (!it) return;
    closeJump();
    it.run();
  }
  function openJump() {
    jumpLastFocus = document.activeElement;
    $('jump-input').value = '';
    jumpActive = 0;
    jumpFilter();
    $('jump-overlay').hidden = false;
    $('jump-input').focus();
  }
  function closeJump() {
    $('jump-overlay').hidden = true;
    if (jumpLastFocus && jumpLastFocus.focus) jumpLastFocus.focus();
  }
  $('jump-btn').addEventListener('click', openJump);
  $('jump-input').addEventListener('input', function () { jumpActive = 0; jumpFilter(); });
  $('jump-input').addEventListener('keydown', function (ev) {
    if (ev.key === 'ArrowDown') { ev.preventDefault(); if (jumpMatches.length) { jumpActive = (jumpActive + 1) % jumpMatches.length; jumpPaint(); } }
    else if (ev.key === 'ArrowUp') { ev.preventDefault(); if (jumpMatches.length) { jumpActive = (jumpActive - 1 + jumpMatches.length) % jumpMatches.length; jumpPaint(); } }
    else if (ev.key === 'Enter') { ev.preventDefault(); jumpRun(jumpActive); }
    else if (ev.key === 'Tab') { ev.preventDefault(); } // focus trap: the input IS the dialog's focus
  });
  $('jump-overlay').addEventListener('click', function (ev) {
    if (ev.target === $('jump-overlay')) closeJump();
  });
  document.addEventListener('keydown', function (ev) {
    if ((ev.metaKey || ev.ctrlKey) && !ev.altKey && !ev.shiftKey && (ev.key === 'k' || ev.key === 'K')) {
      ev.preventDefault();
      if ($('jump-overlay').hidden) openJump(); else closeJump();
      return;
    }
    if (!$('jump-overlay').hidden && ev.key === 'Escape') { ev.preventDefault(); closeJump(); return; }
    if (openModalId && ev.key === 'Escape') { ev.preventDefault(); closeModal(); return; }
    if (ev.key !== '/') return;
    var tag = (document.activeElement || {}).tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
    if (!$('jump-overlay').hidden || !$('match-overlay').hidden || !$('signin-overlay').hidden || openModalId) return;
    ev.preventDefault();
    openJump();
  });
  // ⌘K on Apple platforms, Ctrl K elsewhere.
  if (!/Mac|iPhone|iPad/.test(navigator.platform || '')) $('jump-kbd').textContent = 'Ctrl K';

  /* ── identity ── */
  function applyIdentity(me) {
    isAdmin = !!me.admin;
    document.body.classList.toggle('admin', isAdmin);
    var w = $('who');
    w.innerHTML = (me.avatar_url ? '<img src="' + esc(me.avatar_url) + '" alt="">' : '') +
      '<span>' + esc(me.display_name || me.username) + '</span>';
    loadGamebar();
    startSections(); // (re-)arm lazy sections now that auth state is known
  }
  api('GET', 'me').then(applyIdentity).catch(function () {
    // Not signed in: the terminal is still the page — authed nav and the
    // bell disappear; the pitch and sign-in CTAs appear.
    anon = true;
    document.body.classList.add('anon');
    startSections();
  });

  // Stale-tab SSO recovery (#20): a tab that decided "anonymous" at load
  // never learns the user signed in at the hub (in another tab, or via the
  // hub's cookie re-scoping). Recheck identity whenever this tab regains
  // focus while anonymous and upgrade in place — no reload required.
  function recheckIdentity() {
    if (!anon || document.hidden) return;
    api('GET', 'me').then(function (me) {
      anon = false;
      document.body.classList.remove('anon');
      $('signin-overlay').hidden = true;
      applyIdentity(me);
      show('home');
    }).catch(function () { /* still signed out — stay on the landing */ });
  }
  document.addEventListener('visibilitychange', recheckIdentity);
  window.addEventListener('focus', recheckIdentity);

  /* ── the market terminal (everyone's home): tape + chart + stats + board ── */
  var HUB_URL = document.getElementById('signin').getAttribute('href');
  var TICKER_EVENTS = {
    listed: { verb: 'listed', up: false },
    matched: { verb: 'listed on', up: true },
    shipped: { verb: 'shipped', up: true }
  };
  // Shown when the store has nothing to tick yet — clearly marked examples.
  var TAPE_EXAMPLES = [
    { symbol: 'DARKMODE', event: 'listed' },
    { symbol: 'AUTOSCALE', event: 'matched', repoID: 'org/repo' },
    { symbol: 'OFFLINESYNC', event: 'shipped', repoID: 'org/repo' }
  ];
  function tapeItemHTML(e, isExample) {
    var ev = TICKER_EVENTS[e.event] || TICKER_EVENTS.listed;
    return '<span class="tape-item">' +
      symChip(e.symbol) + esc(ev.verb) +
      (e.repoID ? ' <span class="venue">' + esc(e.repoID) + '</span>' : '') +
      (ev.up ? ' <span class="up">▲</span>' : '') +
      (isExample ? ' <span class="ex">(example)</span>' : '') + '</span>';
  }
  function loadTape(refresh) {
    api('GET', 'ticker').then(function (res) {
      var entries = res.ticker || [];
      var repos = res.repos || [];
      var isExample = !entries.length && !repos.length;
      if (isExample) entries = TAPE_EXAMPLES;
      // Repo tickers lead the tape (they're the listed securities), then
      // idea events.
      var html = repos.map(function (r) { return repoTapeHTML(r); })
        .concat(entries.map(function (e) { return tapeItemHTML(e, isExample); })).join('');
      var track = $('tape-track');
      // True infinite loop: pad the sequence until one copy is at least as
      // wide as the viewport (otherwise blank space scrolls by and the wrap
      // shows as a jump), then render it TWICE so translateX(0 → -50%) wraps
      // on a pixel-identical seam. The second copy is decoration only.
      var copy = document.createElement('span');
      copy.innerHTML = html;
      track.innerHTML = '';
      track.appendChild(copy);
      var vw = track.parentElement ? track.parentElement.offsetWidth : 0;
      var reps = 1;
      if (!reducedMotion) {
        while (html && copy.offsetWidth < vw && reps < 40) { copy.innerHTML += html; reps++; }
        var dup = copy.cloneNode(true);
        dup.setAttribute('aria-hidden', 'true');
        track.appendChild(dup);
      }
      // Constant scroll speed regardless of item count: duration scales with
      // one copy's pixel width (~30px/s). Fallback to item count if the tape
      // is not laid out yet (width 0).
      var w = copy.offsetWidth;
      track.style.setProperty('--tape-dur',
        (w ? Math.max(24, Math.round(w / 30)) : Math.max(24, (entries.length + repos.length) * 6)) + 's');
      initChart(repos, refresh);
    }).catch(function () { if (!refresh) { $('tape-track').innerHTML = ''; initChart([]); } });
  }
  function fmtDelta(delta) {
    var s = Math.abs(delta).toFixed(1);
    if (delta > 0) return { cls: 'up', text: '▲ +' + s };
    if (delta < 0) return { cls: 'down', text: '▼ −' + s };
    return { cls: 'flat', text: '· 0.0' };
  }
  function repoTapeHTML(r) {
    var d = fmtDelta(r.delta);
    return '<span class="tape-item">' +
      '<span class="tsym">$' + esc(r.symbol) + '</span>' +
      '<span class="venue">' + r.value.toFixed(1) + '</span> ' +
      '<span class="' + d.cls + '">' + d.text + '</span></span>';
  }

  /* ── the terminal: repo value-index chart ──
     Inline SVG, no libs. Series come from /api/repos/{org}/{repo}/index —
     a value index DERIVED from weighted issue, idea, and PR activity
     (weights documented server-side in pkg/indexformula). */
  var chartRepos = [];        // repo tickers, most active first
  var chartCache = {};        // repoID → index payload
  var repoNewsCache = {};     // repoID → news cards
  var repoNewsLoading = {};   // repoID → in-flight news fetch
  var chartCurrent = null;    // repoID being shown (null = example mode)
  var chartSelectedRepo = null;
  var chartLastData = null;    // payload last rendered, for responsive redraws
  var chartLastWidth = 0;
  var chartResizeQueued = false;
  var seriesOn = { issuesHuman: true, prsClanker: true };
  var CHART_ROTATE_MS = 45000;
  var CHART_RESUME_MS = 120000;
  var chartRotateTimer = null;
  var chartPausedUntil = 0;
  var CHART_EXAMPLE = (function () {
    // Deterministic fake series, clearly labeled — shown only when no
    // repos are listed yet.
    var points = [], bars = [], v = 100;
    for (var i = 0; i < 30; i++) {
      var bump = (i % 7 === 3) ? 6 : (i % 5 === 1) ? 2 : 0;
      v += bump;
      points.push({ t: 'day ' + (i + 1), value: v });
      bars.push({
        t: 'day ' + (i + 1),
        issuesHuman: i % 5 === 1 ? 1 : 0,
        prsClanker: i % 11 === 4 ? 1 : 0
      });
    }
    return { repoID: 'org/example-repo', symbol: 'EXAMPLE', points: points, bars: bars,
      current: v, delta: 0, example: true };
  })();
  var chartFilter = '';
  var watchlistSparkScheduled = false;
  var watchlistSparkLoading = {};
  function repoDisplayName(r) {
    return r.name || r.title || r.repo || r.repoID || r.symbol || '';
  }
  function findChartRepo(repoID) {
    for (var i = 0; i < chartRepos.length; i++) {
      if (chartRepos[i].repoID === repoID) return chartRepos[i];
    }
    return null;
  }
  function repoOrg(r) {
    var id = String((r && (r.repoID || r.repo)) || '');
    return (r && (r.org || r.owner)) || (id.indexOf('/') !== -1 ? id.split('/')[0] : '');
  }
  function repoQRPath(repo) {
    var id = String((repo && repo.repoID) || '');
    var parts = id.split('/');
    if (parts.length !== 2 || !parts[0] || !parts[1]) return '';
    return 'api/repos/' + encodeURIComponent(parts[0]) + '/' + encodeURIComponent(parts[1]) + '/qr.png';
  }
  function repoAvatarHTML(r) {
    var org = repoOrg(r);
    if (!org) return '';
    return '<img class="repo-avatar" src="https://github.com/' + esc(org) + '.png?size=48" alt="" loading="lazy" onerror="this.hidden=true">';
  }
  function repoMarkHTML(r) {
    var symbol = r && r.symbol ? '$' + esc(r.symbol) : '';
    return '<span class="repo-mark">' + repoAvatarHTML(r) + (symbol ? '<span class="ticker">' + symbol + '</span>' : '') + '</span>';
  }
  function updateChartActions(repo) {
    chartSelectedRepo = repo && !repo.example ? repo : null;
    var offer = $('chart-offer-btn'), contrib = $('chart-contribute-link'), qr = $('chart-qr-btn'), actions = $('chart-actions');
    if (!offer || !contrib || !qr || !actions) return;
    if (!chartSelectedRepo) { actions.hidden = true; return; }
    var symbol = chartSelectedRepo.symbol || 'REPO';
    actions.hidden = false;
    offer.textContent = 'Offer idea to $' + symbol;
    offer.setAttribute('aria-label', 'Offer idea to $' + symbol);
    contrib.textContent = 'Contribute to $' + symbol;
    contrib.setAttribute('aria-label', 'Contribute to $' + symbol);
    contrib.href = getContributeHref(chartSelectedRepo);
    qr.setAttribute('aria-label', 'Show QR code for $' + symbol);
    if (openModalId === 'modal-qr') renderQRModal(chartSelectedRepo);
  }
  function renderQRModal(repo) {
    if (!repo || !repo.repoID) return;
    var symbol = repo.symbol || 'REPO';
    $('qr-title').textContent = '$' + symbol;
    $('qr-meta').textContent = repo.repoID;
    $('qr-image').src = repoQRPath(repo);
    $('qr-image').alt = 'QR code for ' + repo.repoID + ' contribute page';
    $('qr-caption').textContent = 'Scan to contribute to $' + symbol;
  }
  function openQRModal() {
    if (!chartSelectedRepo) return;
    renderQRModal(chartSelectedRepo);
    openModal('modal-qr');
  }
  function filteredChartRepos() {
    var q = chartFilter.trim().toLowerCase();
    if (!q) return chartRepos;
    return chartRepos.filter(function (r) {
      return String(r.symbol || '').toLowerCase().indexOf(q) !== -1 ||
        repoDisplayName(r).toLowerCase().indexOf(q) !== -1 ||
        String(r.repoID || '').toLowerCase().indexOf(q) !== -1;
    });
  }
  function chartRows() {
    var list = $('chart-watchlist');
    return list ? Array.prototype.slice.call(list.querySelectorAll('.watch-row')) : [];
  }
  function initChart(repos, refresh) {
    chartRepos = repos;
    renderWatchlist();
    if (!repos.length) {
      chartCurrent = null;
      renderChart(CHART_EXAMPLE);
      renderRepoNews(null, []);
      scheduleChartRotation();
      return;
    }
    var hasCurrent = chartCurrent && repos.some(function (r) { return r.repoID === chartCurrent; });
    if (refresh && hasCurrent) {
      delete chartCache[chartCurrent];
      showChart(chartCurrent);
      scheduleChartRotation();
      return;
    }
    showChart((hasCurrent ? chartCurrent : repos[0].repoID));
    scheduleChartRotation();
  }
  function renderWatchlist() {
    var list = $('chart-watchlist');
    if (!list) return;
    var repos = filteredChartRepos();
    $('watchlist-count').textContent = repos.length ? repos.length + '/' + chartRepos.length : '0/' + chartRepos.length;
    if (!chartRepos.length) {
      list.innerHTML = '<div class="watch-empty">No repos listed yet.</div>';
      return;
    }
    if (!repos.length) {
      list.innerHTML = '<div class="watch-empty">No matches.</div>';
      return;
    }
    list.innerHTML = repos.map(function (r) {
      var d = fmtDelta(Number(r.delta) || 0);
      var current = Number(r.value || 0);
      return '<button type="button" class="watch-row" role="option" aria-selected="' +
        String(r.repoID === chartCurrent) + '" data-repo="' + esc(r.repoID) + '">' +
        '<span class="watch-meta"><span class="watch-symbol">' + repoMarkHTML(r) + '</span>' +
        '<span class="watch-name">' + esc(repoDisplayName(r)) + '</span></span>' +
        '<span class="watch-spark" aria-hidden="true"></span>' +
        '<span class="watch-price"><span class="watch-value">' + current.toFixed(1) + '</span>' +
        '<span class="watch-delta ' + d.cls + '">' + d.text + '</span></span></button>';
    }).join('');
    chartRows().forEach(function (row) {
      row.addEventListener('click', function (ev) {
        if (ev.isTrusted) noteChartInteraction();
        showChart(row.dataset.repo);
      });
    });
    /* passive: a re-render (spark/price refresh) is not a selection the user
       made, so it must never move the viewport. */
    syncWatchlistSelection(true);
    scheduleWatchlistSparks();
  }
  function syncWatchlistSelection(noScroll) {
    var target = null;
    chartRows().forEach(function (row) {
      var selected = row.dataset.repo === chartCurrent;
      row.setAttribute('aria-selected', String(selected));
      if (selected) target = row;
    });
    if (noScroll || !target) return;
    /* Scroll ONLY the watchlist panel. scrollIntoView walks up and scrolls the
       page too, which yanks the reader away from wherever they actually are. */
    var list = $('chart-watchlist');
    if (!list || !target.getBoundingClientRect || !list.getBoundingClientRect) return;
    var lr = list.getBoundingClientRect();
    var tr = target.getBoundingClientRect();
    if (tr.top < lr.top) {
      list.scrollTop -= (lr.top - tr.top);
    } else if (tr.bottom > lr.bottom) {
      list.scrollTop += (tr.bottom - lr.bottom);
    }
  }
  function scheduleWatchlistSparks() {
    if (watchlistSparkScheduled) return;
    watchlistSparkScheduled = true;
    var idle = window.requestIdleCallback || function (cb) { return setTimeout(function () { cb({ timeRemaining: function () { return 50; } }); }, 40); };
    idle(processWatchlistSparks);
  }
  function rowNearWatchlistViewport(row) {
    var list = $('chart-watchlist');
    if (!list || !row.getBoundingClientRect) return true;
    var lr = list.getBoundingClientRect(), rr = row.getBoundingClientRect(), pad = 48;
    return rr.bottom >= lr.top - pad && rr.top <= lr.bottom + pad &&
      rr.right >= lr.left - pad && rr.left <= lr.right + pad;
  }
  function processWatchlistSparks(deadline) {
    watchlistSparkScheduled = false;
    var rows = chartRows();
    for (var i = 0; i < rows.length; i++) {
      var repoID = rows[i].dataset.repo;
      if (rows[i].dataset.sparked === 'true' || !rowNearWatchlistViewport(rows[i])) continue;
      if (chartCache[repoID]) {
        renderWatchlistSpark(repoID);
      } else if (!watchlistSparkLoading[repoID]) {
        watchlistSparkLoading[repoID] = true;
        (function (id) {
          api('GET', 'repos/' + id + '/index').then(function (d) {
            chartCache[id] = d;
            renderWatchlistSpark(id);
            scheduleWatchlistSparks();
          }).catch(function () { scheduleWatchlistSparks(); });
        })(repoID);
        break;
      }
      if (deadline && deadline.timeRemaining && deadline.timeRemaining() < 8) break;
    }
    if (chartRows().some(function (row) {
      return row.dataset.sparked !== 'true' && rowNearWatchlistViewport(row) && !watchlistSparkLoading[row.dataset.repo];
    })) {
      scheduleWatchlistSparks();
    }
  }
  function renderWatchlistSpark(repoID) {
    chartRows().forEach(function (row) {
      if (row.dataset.repo !== repoID) return;
      var slot = row.querySelector('.watch-spark');
      if (!slot || !chartCache[repoID]) return;
      slot.innerHTML = sparkSVG(chartCache[repoID]);
      row.dataset.sparked = 'true';
    });
  }
  function sparkSVG(d) {
    var pts = (d.points || []).map(function (p) { return Number(p.value) || 0; });
    if (!pts.length) return '';
    var W = 70, H = 24, min = Math.min.apply(null, pts), max = Math.max.apply(null, pts);
    if (max - min < 1) { max += 0.5; min -= 0.5; }
    var trend = d.delta > 0 ? 'up' : d.delta < 0 ? 'down' : 'flat';
    function x(i) { return (W - 2) * (pts.length === 1 ? 0.5 : i / (pts.length - 1)) + 1; }
    function y(v) { return H - 2 - (H - 4) * ((v - min) / (max - min)); }
    var line = pts.map(function (v, i) { return (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + y(v).toFixed(1); }).join('');
    return '<svg viewBox="0 0 ' + W + ' ' + H + '" focusable="false">' +
      '<path d="' + line + '" fill="none" stroke="' + TREND_COLOR[trend] + '" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" opacity=".9"/>' +
      '</svg>';
  }
  function stopChartRotation() {
    if (chartRotateTimer) clearTimeout(chartRotateTimer);
    chartRotateTimer = null;
  }
  function chartCanRotate() {
    return chartRepos.length > 1 &&
      chartRows().length > 1 &&
      chartPanelVisible &&
      activeSection === 'sec-market' &&
      !document.hidden &&
      Date.now() >= chartPausedUntil;
  }
  function scheduleChartRotation() {
    stopChartRotation();
    if (chartRepos.length <= 1 || chartRows().length <= 1 || !chartPanelVisible || activeSection !== 'sec-market' || document.hidden) return;
    chartRotateTimer = setTimeout(rotateChart, Math.max(CHART_ROTATE_MS, chartPausedUntil - Date.now()));
  }
  function noteChartInteraction() {
    chartPausedUntil = Date.now() + CHART_RESUME_MS;
    scheduleChartRotation();
  }
  function rotateChart() {
    chartRotateTimer = null;
    if (chartCanRotate()) {
      var rows = chartRows();
      var current = rows.findIndex(function (row) { return row.getAttribute('aria-selected') === 'true'; });
      showChart(rows[(current + 1) % rows.length].dataset.repo, { passive: true });
    }
    scheduleChartRotation();
  }
  function showChart(repoID, opts) {
    opts = opts || {};
    chartCurrent = repoID;
    updateChartActions(findChartRepo(repoID));
    syncWatchlistSelection(opts.passive);
    ensureRepoNews(repoID);
    if (chartCache[repoID]) { renderChart(chartCache[repoID]); renderWatchlistSpark(repoID); ensureRepoNews(repoID); return; }
    chartLastData = null;
    chartLastWidth = 0;
    $('chart-stage').innerHTML = '<div class="chart-empty">Loading…</div>';
    api('GET', 'repos/' + repoID + '/index').then(function (d) {
      chartCache[repoID] = d;
      renderWatchlistSpark(repoID);
      if (chartCurrent === repoID) { renderChart(d); ensureRepoNews(repoID); }
    }).catch(function () {
      chartLastData = null;
      chartLastWidth = 0;
      $('chart-stage').innerHTML = '<div class="chart-empty">Chart unavailable.</div>';
    });
  }
  function ensureRepoNews(repoID) {
    if (!repoID || !chartPanelVisible) return;
    if (repoNewsCache[repoID]) {
      renderRepoNews(repoID, repoNewsCache[repoID]);
      return;
    }
    if (repoNewsLoading[repoID]) {
      if (chartCurrent === repoID) renderRepoNewsLoading();
      return;
    }
    repoNewsLoading[repoID] = true;
    renderRepoNewsLoading();
    api('GET', 'repos/' + repoID + '/news').then(function (items) {
      repoNewsCache[repoID] = items || [];
      if (chartCurrent === repoID) renderRepoNews(repoID, repoNewsCache[repoID]);
    }).catch(function () {
      if (chartCurrent === repoID) renderRepoNews(repoID, []);
    }).finally(function () {
      repoNewsLoading[repoID] = false;
    });
  }
  function renderRepoNewsLoading() {
    var list = $('repo-news-list');
    if (list) list.innerHTML = '<div class="repo-news-empty">Loading…</div>';
  }
  function renderRepoNews(repoID, items) {
    var list = $('repo-news-list');
    if (!list) return;
    items = items || [];
    if (!repoID || !items.length) {
      list.innerHTML = '<div class="repo-news-empty">No recent merges.</div>';
      return;
    }
    list.innerHTML = items.map(function (n) {
      var count = Number(n.prCount) || 0;
      return '<article class="news-card">' +
        '<span class="news-date">' + esc(n.date || '') + '</span>' +
        '<div class="news-tldr">' + esc(n.tldr || '') + '</div>' +
        '<div class="news-note">' + count + ' PR' + (count === 1 ? '' : 's') + ' merged</div>' +
        '</article>';
    }).join('');
  }
  var TREND_COLOR = { up: '#74df9a', down: '#ff7e7e', flat: '#f4c75f' };
  function chartStageWidth() {
    var stage = $('chart-stage');
    if (!stage || !stage.getBoundingClientRect) return 820;
    return Math.round(stage.getBoundingClientRect().width || stage.clientWidth || 820);
  }
  function renderChart(d) {
    chartLastData = d;
    var trend = d.delta > 0 ? 'up' : d.delta < 0 ? 'down' : 'flat';
    var chartRepo = findChartRepo(d.repoID) || d;
    updateChartActions(chartRepo);
    $('chart-sym').innerHTML = repoMarkHTML(chartRepo);
    $('chart-repo').textContent = d.repoID;
    var qd = fmtDelta(d.delta);
    $('chart-quote').innerHTML = d.current.toFixed(1) +
      '<span class="qd ' + qd.cls + '">' + qd.text + ' today</span>' +
      (d.example ? '<span class="ex">(example data)</span>' : '');
    $('chart-note').textContent = d.example
      ? 'Example data. Real charts appear when repos list.'
      : 'Index derived from weighted issue and PR activity.';

    var W = Math.max(620, chartStageWidth());
    var H = Math.max(300, Math.min(380, Math.round(W * 0.26))), L = 46, R = W - 14;
    chartLastWidth = W;
    var plotTop = 14, plotBot = Math.round(H * 0.64), barTop = plotBot + 18, barBot = H - 22;
    var pts = d.points, n = pts.length;
    var min = Infinity, max = -Infinity;
    pts.forEach(function (p) { if (p.value < min) min = p.value; if (p.value > max) max = p.value; });
    if (max - min < 4) { max += 2; min -= 2; } // keep flat lines mid-plot
    var pad = (max - min) * 0.08; min -= pad; max += pad;
    function x(i) { return L + (R - L) * (n === 1 ? 0.5 : i / (n - 1)); }
    function y(v) { return plotBot - (plotBot - plotTop) * ((v - min) / (max - min)); }

    var svg = '<svg viewBox="0 0 ' + W + ' ' + H + '" role="img" aria-label="' +
      esc('$' + d.symbol + ' value index: current ' + d.current.toFixed(1) + ', today ' + qd.text +
        (d.example ? ' (example data)' : '')) + '">';
    svg += '<defs><linearGradient id="cgrad" x1="0" y1="0" x2="0" y2="1">' +
      '<stop offset="0%" stop-color="' + TREND_COLOR[trend] + '" stop-opacity=".28"/>' +
      '<stop offset="100%" stop-color="' + TREND_COLOR[trend] + '" stop-opacity="0"/></linearGradient></defs>';

    // Horizontal gridlines + tabular y labels.
    for (var g = 0; g <= 4; g++) {
      var gv = min + (max - min) * g / 4, gy = y(gv);
      svg += '<line class="grid-line" x1="' + L + '" y1="' + gy + '" x2="' + R + '" y2="' + gy + '"/>' +
        '<text class="axis-label" x="' + (L - 6) + '" y="' + (gy + 3) + '" text-anchor="end">' + gv.toFixed(0) + '</text>';
    }
    // X labels: first, two mids, last.
    [0, Math.floor(n / 3), Math.floor(2 * n / 3), n - 1].forEach(function (i) {
      svg += '<text class="axis-label" x="' + x(i) + '" y="' + (H - 6) + '" text-anchor="middle">' + esc(shortDate(pts[i].t)) + '</text>';
    });

    // Area + line.
    var line = pts.map(function (p, i) { return (i ? 'L' : 'M') + x(i).toFixed(1) + ' ' + y(p.value).toFixed(1); }).join('');
    svg += '<path d="' + line + 'L' + R + ' ' + plotBot + 'L' + L + ' ' + plotBot + 'Z" fill="url(#cgrad)"/>' +
      '<path class="idx-line ' + trend + '" d="' + line + '"/>';

    // Sub-chart bars: real classified activity, stacked to stay readable at 30 days wide.
    var bmax = 1;
    d.bars.forEach(function (b) {
      var total = (seriesOn.issuesHuman ? (Number(b.issuesHuman) || 0) : 0) +
        (seriesOn.prsClanker ? (Number(b.prsClanker) || 0) : 0);
      bmax = Math.max(bmax, total);
    });
    var bw = Math.max(3, (R - L) / n - 5);
    d.bars.forEach(function (b, i) {
      var cx = x(i);
      var y0 = barBot, x0 = cx - bw / 2;
      [
        { on: seriesOn.issuesHuman, n: Number(b.issuesHuman) || 0, cls: 'bar-issues-human', label: 'issue(s) filed by humans — new innovation entering the market' },
        { on: seriesOn.prsClanker, n: Number(b.prsClanker) || 0, cls: 'bar-prs-clanker', label: 'PR(s) from donated AI capacity (ClankeR) implementing it' }
      ].forEach(function (seg) {
        if (!seg.on || seg.n <= 0) return;
        var h = (barBot - barTop) * seg.n / bmax;
        y0 -= h;
        svg += '<rect class="' + seg.cls + '" x="' + x0.toFixed(1) + '" y="' + y0.toFixed(1) + '" width="' + bw.toFixed(1) + '" height="' + h.toFixed(1) + '"><title>' + esc(b.t) + ': ' + seg.n + ' ' + esc(seg.label) + '</title></rect>';
      });
    });
    svg += '<line class="grid-line" x1="' + L + '" y1="' + barBot + '" x2="' + R + '" y2="' + barBot + '"/>';

    // Blinking live dot at the last point + floating quote label.
    var lx = x(n - 1), ly = y(pts[n - 1].value);
    svg += '<circle class="live-pulse ' + trend + '" cx="' + lx + '" cy="' + ly + '" r="7"/>' +
      '<circle class="live-dot ' + trend + '" cx="' + lx + '" cy="' + ly + '" r="4"/>';
    var label = d.current.toFixed(1), dtext = qd.text;
    var boxW = 12 + (label.length + dtext.length + 1) * 7.2;
    var bx = Math.min(lx + 12, R - boxW), by = Math.max(plotTop, ly - 26);
    svg += '<rect class="quote-box" x="' + bx + '" y="' + by + '" width="' + boxW + '" height="18" rx="4"/>' +
      '<text class="quote-text" x="' + (bx + 6) + '" y="' + (by + 13) + '">' + label +
      ' <tspan class="quote-delta ' + trend + '">' + dtext + '</tspan></text>';
    svg += '</svg>';
    $('chart-stage').innerHTML = svg;
  }
  function scheduleChartResizeRedraw() {
    if (chartResizeQueued) return;
    chartResizeQueued = true;
    requestAnimationFrame(function () {
      chartResizeQueued = false;
      if (!chartLastData) return;
      var w = Math.max(620, chartStageWidth());
      if (Math.abs(w - chartLastWidth) >= 12) renderChart(chartLastData);
    });
  }
  if ('ResizeObserver' in window) {
    new ResizeObserver(scheduleChartResizeRedraw).observe($('chart-stage'));
  } else {
    window.addEventListener('resize', scheduleChartResizeRedraw);
  }
  function shortDate(t) {
    var m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(t);
    if (!m) return t;
    var MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    return MON[+m[2] - 1] + ' ' + (+m[3]);
  }
  var watchlistFilter = $('watchlist-filter');
  if (watchlistFilter) {
    watchlistFilter.addEventListener('input', function (ev) {
      chartFilter = watchlistFilter.value;
      if (ev.isTrusted) noteChartInteraction();
      var visible = filteredChartRepos();
      renderWatchlist();
      if (visible.length && !visible.some(function (r) { return r.repoID === chartCurrent; })) {
        showChart(visible[0].repoID);
      }
      scheduleChartRotation();
    });
  }
  var watchlistList = $('chart-watchlist');
  if (watchlistList) {
    watchlistList.addEventListener('scroll', scheduleWatchlistSparks, { passive: true });
  }

  // Legend chips toggle each bar series and re-render from cache.
  $('chart-legend').querySelectorAll('.legend-chip').forEach(function (b) {
    b.addEventListener('click', function () {
      var s = b.dataset.series;
      seriesOn[s] = !seriesOn[s];
      b.classList.toggle('on', seriesOn[s]);
      b.setAttribute('aria-pressed', String(seriesOn[s]));
      var d = chartCurrent ? chartCache[chartCurrent] : CHART_EXAMPLE;
      if (d) renderChart(d);
    });
  });
  function wireChartRotation() {
    var panel = document.querySelector('.chart-panel');
    if (!panel) return;
    var interactionArea = document.querySelector('.market-layout') || panel;
    interactionArea.addEventListener('click', function (ev) { if (ev.isTrusted) noteChartInteraction(); }, true);
    interactionArea.addEventListener('pointerenter', function (ev) { if (ev.isTrusted) noteChartInteraction(); });
    interactionArea.addEventListener('pointermove', function (ev) { if (ev.isTrusted) noteChartInteraction(); });
    interactionArea.addEventListener('pointerleave', function (ev) { if (ev.isTrusted) noteChartInteraction(); });
    interactionArea.addEventListener('focusin', function (ev) { if (ev.isTrusted) noteChartInteraction(); });
    interactionArea.addEventListener('keydown', function (ev) { if (ev.isTrusted) noteChartInteraction(); });
    if ('IntersectionObserver' in window) {
      new IntersectionObserver(function (entries) {
        entries.forEach(function (e) {
          chartPanelVisible = e.isIntersecting;
          if (chartPanelVisible && chartCurrent) ensureRepoNews(chartCurrent);
          scheduleChartRotation();
        });
      }, { threshold: 0.01 }).observe(panel);
    }
  }
  wireChartRotation();
  document.addEventListener('visibilitychange', scheduleChartRotation);

  function loadMktStats() {
    api('GET', 'stats').then(function (s) {
      $('mkt-stats').innerHTML = [
        ['Ideas listed', s.listed], ['Matches made', s.matched],
        ['Ideas shipped', s.shipped], ['Ideators on the board', s.ideators]
      ].map(function (p) {
        return '<div class="cell"><div class="num">' + p[1] +
          (p[1] > 0 ? '<span class="up" aria-hidden="true">▲</span>' : '') +
          '</div><div class="lbl">' + p[0] + '</div></div>';
      }).join('');
    }).catch(function () { $('mkt-stats').innerHTML = ''; });
  }
  function boardRowHTML(r) {
    var label = r.symbol + ', ' + r.title + ', ' + r.phase + (r.repoID ? ', listed on ' + r.repoID : '') +
      (anon ? '. Sign in to trade.' : '. Open public ideas.');
    return '<a class="board-row" role="listitem" href="' + (anon ? esc(HUB_URL) : '#') + '"' +
      (anon ? '' : ' data-board-link') +
      ' aria-label="' + esc(label) + '">' +
      symChip(r.symbol) +
      '<span class="b-title">' + esc(r.title) + '</span>' +
      '<span class="phase ' + esc(r.phase) + '">' + esc(r.phase) + '</span>' +
      '<span class="b-venue">' + esc(r.repoID || '—') + '</span>' +
      '<span class="b-mom ' + (r.momentum ? 'up' : 'flat') + '" title="' + (r.momentum ? 'Recent activity' : 'Quiet') + '">' +
      (r.momentum ? '▲' : '·') + '</span></a>';
  }
  var BOARD_HEAD = '<div class="board-head"><span>Symbol</span><span>Idea</span>' +
    '<span>Phase</span><span class="bh-venue">Listed on</span><span class="bh-mom" style="text-align:right">Mom.</span></div>';
  function renderBoard(el, rows, emptyMsg) {
    el.innerHTML = rows.length
      ? BOARD_HEAD + rows.map(boardRowHTML).join('')
      : '<div class="board-empty">' + emptyMsg + '</div>';
    // Signed in, rows go to the public-ideas view instead of the sign-in hub.
    el.querySelectorAll('[data-board-link]').forEach(function (a) {
      a.addEventListener('click', function (ev) { ev.preventDefault(); show('browse'); });
    });
  }
  function loadBoard() {
    api('GET', 'board').then(function (res) {
      var rows = res.board || [];
      var trending = rows.filter(function (r) { return r.momentum; })
        .sort(function (a, b) { return new Date(b.updatedAt) - new Date(a.updatedAt); }).slice(0, 8);
      var fresh = rows.slice()
        .sort(function (a, b) { return new Date(b.createdAt) - new Date(a.createdAt); }).slice(0, 8);
      renderBoard($('board-trending'), trending, 'No recent activity.');
      renderBoard($('board-new'), fresh, 'No listings.');
    }).catch(function () {
      renderBoard($('board-trending'), [], 'Board unavailable.');
      renderBoard($('board-new'), [], 'Board unavailable.');
    });
  }
  function loadTerminal(refresh) { loadTape(refresh); loadMktStats(); }
  // Sticky terminal: the page is meant to be LEFT OPEN like a market
  // screen — tape, stats, board, and desk summary refresh on their own.
  setInterval(function () {
    if (document.hidden) return;
    if (!sectionLoaded['sec-market']) return; // identity not resolved yet
    loadTerminal(true);
    if (sectionLoaded['sec-ideas']) loadBoard();
    if (!anon) loadDeskSummary();
  }, 90000);

  /* ── slim desk summary on home (signed in): cheap counts only —
     no match scoring here (that stays on the desk, where it's wanted). ── */
  function loadDeskSummary() {
    Promise.all([
      api('GET', 'ideas').catch(function () { return []; }),
      api('GET', 'notifications').catch(function () { return { unread: 0 }; })
    ]).then(function (rs) {
      var open = rs[0].filter(function (i) { return i.status !== 'settled'; }).length;
      var settled = rs[0].length - open;
      $('ds-nums').innerHTML = '<b>' + open + '</b> open position' + (open === 1 ? '' : 's') +
        ' · <b>' + settled + '</b> settled' +
        (rs[1].unread > 0 ? ' · <b>' + rs[1].unread + '</b> unread' : '');
    }).catch(function () { $('ds-nums').textContent = ''; });
  }

  /* ── navbar score/level chip ── */
  function loadGamebar() {
    api('GET', 'me/stats').then(function (s) {
      var chip = $('level-chip');
      chip.style.display = 'inline-block';
      chip.innerHTML =
        '<span class="lc-top">' + esc(s.level.name) +
        ' <span class="pts">' + s.score + '</span></span>' +
        '<span class="lc-bar"><i style="width:' + Math.max(2, s.pct) + '%"></i></span>';
      chip.setAttribute('aria-label', s.level.name + ' level, ' + s.score + ' points' +
        (s.nextLevel ? ', ' + s.toNext + ' points to ' + s.nextLevel.name : ', top level') + '. Open profile.');
    }).catch(function () { /* chip is best-effort */ });
  }
  $('level-chip').addEventListener('click', function () { show('mine'); });

  /* ── celebration overlay ── */
  var COLORS = ['#f4c75f', '#74df9a', '#80bfff', '#c0a6f0', '#ff7e7e', '#f6f8fb'];
  function celebrate(text, title) {
    $('mo-title').textContent = title || 'Matched';
    $('mo-text').innerHTML = text;
    var burst = $('mo-burst'); burst.innerHTML = '';
    if (!reducedMotion) {
      for (var k = 0; k < 36; k++) {
        var sp = document.createElement('span');
        var ang = Math.random() * 2 * Math.PI, dist = 120 + Math.random() * 260;
        sp.style.setProperty('--dx', Math.cos(ang) * dist + 'px');
        sp.style.setProperty('--dy', Math.sin(ang) * dist + 'px');
        sp.style.setProperty('--rot', (Math.random() * 720 - 360) + 'deg');
        sp.style.setProperty('--c', COLORS[k % COLORS.length]);
        sp.style.animationDelay = (Math.random() * .15) + 's';
        burst.appendChild(sp);
      }
    }
    $('match-overlay').hidden = false;
    $('mo-close').focus();
  }
  function dismissOverlay() { $('match-overlay').hidden = true; $('mo-burst').innerHTML = ''; }
  $('mo-close').addEventListener('click', dismissOverlay);
  $('match-overlay').addEventListener('click', function (ev) {
    if (ev.target === $('match-overlay')) dismissOverlay();
  });
  document.addEventListener('keydown', function (ev) {
    if (ev.key === 'Escape' && !$('match-overlay').hidden) dismissOverlay();
    if (ev.key === 'Escape' && !$('signin-overlay').hidden) { $('signin-overlay').hidden = true; $('nav-list-cta').focus(); }
  });

  /* ── notifications ── */
  function loadNotifs() {
    if (anon) return;
    api('GET', 'notifications').then(function (res) {
      var badge = $('bell-badge');
      if (res.unread > 0) { badge.textContent = res.unread > 99 ? '99+' : res.unread; badge.style.display = 'block'; }
      else { badge.style.display = 'none'; }
      var list = $('np-list'); list.innerHTML = '';
      if (!res.notifications.length) { list.innerHTML = '<div class="np-empty">No notifications.</div>'; return; }
      res.notifications.forEach(function (n) {
        var d = document.createElement('div');
        d.className = 'np-item' + (n.read ? '' : ' unread');
        d.innerHTML = esc(n.message) + '<span class="np-time">' + new Date(n.createdAt).toLocaleString() + '</span>';
        list.appendChild(d);
      });
    }).catch(function () { /* bell is best-effort */ });
  }
  $('bell').addEventListener('click', function (ev) {
    ev.stopPropagation();
    $('notif-panel').classList.toggle('open');
  });
  document.addEventListener('click', function (ev) {
    if (!$('bell-wrap').contains(ev.target)) $('notif-panel').classList.remove('open');
  });
  $('np-readall').addEventListener('click', function () {
    api('POST', 'notifications/read', { all: true }).then(loadNotifs).catch(function (e) { showErr(e.message); });
  });
  loadNotifs();
  setInterval(loadNotifs, 60000);

  /* ── my ideas ── */
  var statusLabels = { issue_launched: 'issue launched' };
  var moderationLabels = { pending: 'awaiting review', flagged: 'flagged', rejected: 'rejected' };
  // moderationReason: the latest review reason for a flagged/rejected idea,
  // shown to its author so a rejection is actionable.
  function moderationReason(idea) {
    if (idea.moderationState !== 'flagged' && idea.moderationState !== 'rejected') return '';
    var rs = idea.reviews || [];
    for (var i = rs.length - 1; i >= 0; i--) {
      if (rs[i].to === idea.moderationState && rs[i].reason) return rs[i].reason;
    }
    return '';
  }
  // externalTarget: the idea is aimed at a non-hive repo — launchable
  // straight from "offered" (no repo owner on our side to accept).
  function externalTarget(idea) {
    if (idea.status !== 'offered' || !idea.targetRepo) return false;
    return (idea.offers || []).some(function (o) { return o.external && o.repoID === idea.targetRepo; });
  }
  function hasNewSuggestions(idea) {
    var count = (idea.matches || []).length + (idea.cncfMatches || []).length;
    if (!count || !idea.matchesUpdatedAt) return false;
    var updated = new Date(idea.matchesUpdatedAt).getTime();
    var seen = idea.suggestionsSeenAt ? new Date(idea.suggestionsSeenAt).getTime() : 0;
    return updated > seen;
  }
  function ideaCard(idea, mine) {
    // Matching is closed until moderation approves: a suppressed idea's
    // card keeps Edit/Delete (the revise and retreat paths) but not the
    // "Find repos" button, which would only 400.
    var matchable = (idea.status === 'draft' || idea.status === 'offered' || idea.status === 'declined') &&
      (!idea.moderationState || idea.moderationState === 'approved');
    var extTarget = externalTarget(idea);
    var launchable = idea.status === 'accepted' || idea.status === 'issue_launched' || extTarget;
    var newSuggestions = mine && hasNewSuggestions(idea);
    var d = document.createElement('div'); d.className = 'card' + (newSuggestions ? ' has-new-suggestions' : '');
    var modLabel = mine ? (moderationLabels[idea.moderationState] || '') : '';
    var modReason = mine ? moderationReason(idea) : '';
    d.innerHTML =
      '<div class="row">' + symChip(idea.symbol) + '<h4>' + esc(idea.title) + '</h4>' +
      '<span class="chip ' + esc(idea.status) + '">' + esc(statusLabels[idea.status] || idea.status) + '</span>' +
      (mine ? '<span class="chip ' + esc(idea.visibility) + '">' + (idea.visibility === 'private' ? 'private' : 'public') + '</span>' : '') +
      (modLabel ? '<span class="chip moderation ' + esc(idea.moderationState) + '">' + esc(modLabel) + '</span>' : '') +
      '</div>' +
      (modReason ? '<div class="meta">Moderation: ' + esc(modReason) + '</div>' : '') +
      (newSuggestions ? '<div class="new-suggestions">new suggestions</div>' : '') +
      (idea.tldr ? '<div class="body-preview" style="font-style:italic">' + esc(idea.tldr) + '</div>' : '') +
      '<div class="body-preview">' + esc(idea.body.length > 280 ? idea.body.slice(0, 280) + '…' : idea.body) + '</div>' +
      '<div class="meta">by ' + esc(idea.authorDisplay || idea.author) + ' · updated ' + new Date(idea.updatedAt).toLocaleString() + '</div>' +
      (idea.issueURL ? '<div class="meta">Settled: <a href="' + esc(idea.issueURL) + '" target="_blank" rel="noopener">' + esc(idea.issueURL) + '</a></div>' : '') +
      (mine && launchable ? '<div class="meta">' + (extTarget
        ? 'Aimed at ' + esc(idea.targetRepo) + ' (external). File the GitHub issue to settle (+100 points).'
        : esc(idea.targetRepo || '') + ' accepted. File the GitHub issue to settle (+100 points).') + '</div>' : '') +
      (mine ? '<div class="row" style="margin-top:10px">' +
        (launchable ? '<button class="pill small primary" data-act="launch">' +
          (idea.status === 'issue_launched' ? 'Confirm the issue link' : 'File the GitHub issue') + '</button>' : '') +
        (matchable ? '<button class="pill small primary" data-act="match">Find repos for this idea</button>' : '') +
        (matchable ? '<button class="pill small" data-act="edit">Edit</button>' : '') +
        '<button class="pill small danger" data-act="del">Delete</button></div>' : '');
    if (mine) {
      var l = d.querySelector('[data-act=launch]');
      if (l) l.addEventListener('click', function () { openLaunch(idea); });
      var m = d.querySelector('[data-act=match]');
      if (m) m.addEventListener('click', function () { openMatch(idea); });
      var e = d.querySelector('[data-act=edit]');
      if (e) e.addEventListener('click', function () { openEdit(idea); });
      d.querySelector('[data-act=del]').addEventListener('click', function () {
        if (!confirm('Delete "' + idea.title + '"?')) return;
        api('DELETE', 'ideas/' + idea.id).then(function () {
          if (openModalId) closeModal();
          loadDesk(); loadStats(); loadDeskSummary();
        }).catch(function (e) { showErr(e.message); });
      });
    }
    return d;
  }
  function renderList(el, ideas, mine, emptyMsg) {
    el.innerHTML = '';
    if (!ideas.length) { el.innerHTML = '<div class="empty">' + emptyMsg + '</div>'; return; }
    ideas.forEach(function (i) { el.appendChild(ideaCard(i, mine)); });
  }

  function authorCell(idea) {
    var raw = idea.author || '';
    var provider = idea.authorProvider || (raw.indexOf(':') > 0 ? raw.split(':')[0] : 'github');
    var login = provider !== 'github' && raw.indexOf(':') > 0 ? raw.slice(raw.indexOf(':') + 1) : raw;
    var display = idea.authorDisplay && idea.authorDisplay !== login && idea.authorDisplay !== raw ? idea.authorDisplay : '';
    var avatar = idea.authorAvatar ? '<img src="' + esc(idea.authorAvatar) + '" loading="lazy" alt="" onerror="this.hidden=true">'
      : (provider === 'github' ? '<img src="https://github.com/' + esc(login) + '.png?size=48" loading="lazy" alt="" onerror="this.hidden=true">'
        : '<span class="avatar-fallback">' + PERSON_SVG + '</span>');
    var name = provider === 'github'
      ? '<a href="https://github.com/' + esc(login) + '" target="_blank" rel="noopener">' + esc(login) + '</a>'
      : '<span class="login">' + esc(login) + '</span>';
    var icon = '<span class="provider-icon" title="' + esc(provider === 'github' ? 'GitHub' : provider + ' OIDC') + '">' +
      (provider === 'github' ? GITHUB_SVG : KEY_SVG) + '</span>';
    return '<span class="admin-author">' +
      avatar + icon + name +
      (display ? '<span class="display">' + esc(display) + '</span>' : '') + '</span>';
  }
  function scoreText(score) {
    return (Number(score) || 0).toFixed(1);
  }
  function adminMatchesHTML(matches) {
    matches = matches || {};
    var hive = matches.hive || [];
    var cncf = matches.cncf || [];
    if (!hive.length && !cncf.length) return '<div class="empty">No suggestions yet.</div>';
    hive = hive.slice(0, 3);
    cncf = cncf.slice(0, 2);
    var hiveHTML = hive.length ? '<h4>Hive-managed (' + hive.length + ')</h4><div class="admin-match-list">' + hive.map(function (m) {
      return '<div class="admin-match-item"><b>' + esc(m.repoID) + '</b> · score ' + scoreText(m.score) +
        (m.reason ? '<div class="why">' + esc(m.reason) + (m.byLLM ? ' · scored by LLM' : ' · keyword match') + '</div>' : '') + '</div>';
    }).join('') + '</div>' : '';
    var cncfHTML = cncf.length ? '<h4>CNCF suggestions (' + cncf.length + ')</h4><div class="admin-match-list">' + cncf.map(function (m) {
      return '<div class="admin-match-item"><b>' + esc(m.name || m.repoID) + '</b> · score ' + scoreText(m.score) +
        '<div class="why">' + esc(m.repoID || '') + (m.category ? ' · ' + esc(m.category) : '') + '</div>' +
        (m.reason ? '<div class="why">' + esc(m.reason) + (m.byLLM ? ' · scored by LLM' : ' · BM25 match') + '</div>' : '') + '</div>';
    }).join('') + '</div>' : '';
    return hiveHTML + cncfHTML;
  }
  function renderAdminOutput(row, res, applied) {
    var out = row.nextElementSibling && row.nextElementSibling.querySelector('.admin-output');
    if (!out) return;
    // On apply, show only the banner here; the saved matches are reflected
    // in the "current" block above so the results appear exactly once.
    out.innerHTML = applied
      ? '<div class="admin-applied">✓ Applied — suggestions saved to this idea</div>'
      : adminMatchesHTML((res && res.matches) || {});
    var detail = row.nextElementSibling;
    if (detail && applied) {
      // Reflect the persisted matches in the "current" block without
      // rebuilding the table (which would collapse this row).
      var cur = detail.querySelector('.admin-current');
      if (cur) cur.innerHTML = adminMatchesHTML((res && res.matches) || {});
    }
    if (detail && res && res.status === 'done') setApplyAvailable(detail, !!res.dry);
  }
  function progressLabel(phase) {
    return ({
      tldr_start: 'TLDR',
      tldr_done: 'TLDR',
      hive_start: 'Hive scoring',
      hive_score: 'Hive scoring',
      hive_rerank: 'Hive LLM rerank',
      cncf_bm25_start: 'CNCF BM25 shortlist',
      cncf_bm25: 'CNCF BM25 shortlist',
      cncf_score: 'CNCF rerank',
      final_selection: 'Final selection',
      done: 'Done'
    })[phase] || phase;
  }
  function ensureProgressLog(out) {
    var log = out.querySelector('.admin-progress-log');
    if (log) return log;
    out.innerHTML = '<div class="admin-progress"><div class="admin-spinner">Rematch running…</div><div class="admin-progress-bar" aria-hidden="true"><i></i></div><div class="admin-progress-text"></div><div class="admin-progress-log" aria-live="polite"></div></div>';
    return out.querySelector('.admin-progress-log');
  }
  function updateAdminProgress(out, ev) {
    if (!out || !ev || !ev.total) return;
    var text = out.querySelector('.admin-progress-text');
    var bar = out.querySelector('.admin-progress-bar i');
    var pct = Math.max(0, Math.min(100, Math.round((ev.done || 0) * 100 / ev.total)));
    var label = progressLabel(ev.phase) + ' ' + (ev.done || 0) + '/' + ev.total + ' (' + pct + '%)';
    if (ev.note && ev.phase === 'cncf_score') label += ' · ' + ev.note;
    if (text) text.textContent = label;
    if (bar) bar.style.width = pct + '%';
  }
  function appendAdminEvents(out, events) {
    if (!out || !events || !events.length) return;
    var log = ensureProgressLog(out);
    events.forEach(function (ev) {
      updateAdminProgress(out, ev);
      var label = progressLabel(ev.phase);
      if (label !== log.dataset.lastPhase) {
        var h = document.createElement('div');
        h.className = 'admin-progress-phase';
        h.textContent = label;
        log.appendChild(h);
        log.dataset.lastPhase = label;
      }
      if (ev.repoID || ev.note) {
        var d = document.createElement('div');
        d.className = 'admin-progress-row';
        var name = ev.repoID || ev.note || '';
        var symbol = ev.symbol ? ev.symbol + '/' : '';
        var score = ev.score ? ' · score ' + scoreText(ev.score) : '';
        var mode = (ev.phase === 'hive_score' || ev.phase === 'hive_rerank' || ev.phase === 'cncf_score') ? ' · ' + (ev.byLLM ? 'LLM' : 'fallback') : '';
        d.innerHTML = '<b>' + esc(symbol + name) + '</b>' + score + mode +
          (ev.note && ev.repoID ? '<div class="why">' + esc(ev.note) + '</div>' : '');
        log.appendChild(d);
      }
    });
    log.scrollTop = log.scrollHeight;
  }
  function setAdminButtons(detail, disabled) {
    detail.querySelectorAll('button').forEach(function (b) { b.disabled = disabled; });
  }
  function setApplyAvailable(detail, available) {
    var apply = detail && detail.querySelector('[data-admin-act=apply]');
    if (!apply) return;
    apply.textContent = 'Apply these results';
    apply.disabled = !available;
    apply.title = available ? '' : 'Run a dry run first';
  }
  function pollAdminRematch(id, row, since, jobID) {
    var path = 'admin/ideas/' + id + '/rematch?since=' + encodeURIComponent(String(since || 0));
    if (jobID) path += '&job=' + encodeURIComponent(jobID);
    api('GET', path).then(function (res) {
      var out = row.nextElementSibling && row.nextElementSibling.querySelector('.admin-output');
      appendAdminEvents(out, res.events || []);
      if (res.status === 'running') {
        if (out) ensureProgressLog(out);
        setTimeout(function () { pollAdminRematch(id, row, res.next || since || 0, jobID || res.jobID); }, 1000);
        return;
      }
      var detail = row.nextElementSibling;
      if (detail) setAdminButtons(detail, false);
      if (res.status === 'error') {
        if (detail) setApplyAvailable(detail, false);
        if (out) out.innerHTML = '<div class="empty">' + esc(res.error || 'Rematch failed.') + '</div>';
        return;
      }
      renderAdminOutput(row, res, !res.dry);
    }).catch(function (e) {
      var detail = row.nextElementSibling;
      if (detail) setAdminButtons(detail, false);
      if (detail) setApplyAvailable(detail, false);
      showErr(e.message);
    });
  }
  function runAdminRematch(id, dry, row) {
    var detail = row.nextElementSibling;
    if (!detail) return;
    var out = detail.querySelector('.admin-output');
    if (out) out.innerHTML = '<div class="admin-progress"><div class="admin-spinner">Starting rematch…</div><div class="admin-progress-bar" aria-hidden="true"><i></i></div><div class="admin-progress-text">Waiting for progress…</div><div class="admin-progress-log" aria-live="polite"></div></div>';
    setApplyAvailable(detail, false);
    setAdminButtons(detail, true);
    api('POST', 'admin/ideas/' + id + '/rematch' + (dry ? '?dry=1' : '')).then(function (res) {
      appendAdminEvents(out, res.events || []);
      if (res.status === 'running') {
        pollAdminRematch(id, row, res.next || 0, res.jobID);
      } else {
        renderAdminOutput(row, res, !dry);
        setAdminButtons(detail, false);
      }
    }).catch(function (e) {
      setAdminButtons(detail, false);
      showErr(e.message);
    });
  }
  function renderAdminIdeas(ideas) {
    var el = $('admin-ideas');
    if (!ideas.length) { el.innerHTML = '<div class="empty">No ideas on the exchange.</div>'; return; }
    el.innerHTML = '<div class="admin-table-wrap"><table class="admin-table">' +
      '<thead><tr><th>Author</th><th>Title</th><th>Status</th><th>Visibility</th><th>Created</th></tr></thead><tbody>' +
      ideas.map(function (idea) {
        var privateDraft = idea.visibility === 'private' && idea.status === 'draft';
        var vis = privateDraft ? 'private draft' : idea.visibility;
        return '<tr class="admin-row" data-id="' + esc(idea.id) + '">' +
          '<td>' + authorCell(idea) + '</td>' +
          '<td><div class="title">' + symChip(idea.symbol) + esc(idea.title) + '</div>' +
            (idea.tldr ? '<div class="tldr">' + esc(idea.tldr) + '</div>' : '') + '</td>' +
          '<td><span class="admin-chip">' + esc(idea.status || 'unknown') + '</span></td>' +
          '<td><span class="admin-chip' + (privateDraft ? ' amber' : '') + '">' + esc(vis || 'unknown') + '</span></td>' +
          '<td>' + new Date(idea.createdAt).toLocaleDateString() + '</td>' +
        '</tr><tr class="admin-detail-row" data-for="' + esc(idea.id) + '" hidden><td colspan="5"><div class="admin-detail">' +
          '<div class="admin-current">' + adminMatchesHTML(idea.matches) + '</div>' +
          '<div class="admin-actions"><button class="pill small" data-admin-act="dry">Dry run</button>' +
          '<button class="pill small primary" data-admin-act="apply" disabled title="Run a dry run first">Apply these results</button></div>' +
          '<div class="admin-output" aria-live="polite"></div></div></td></tr>';
      }).join('') + '</tbody></table></div>';
    el.querySelectorAll('.admin-row').forEach(function (row) {
      row.addEventListener('click', function (ev) {
        if (ev.target.closest('a,button')) return;
        var detail = row.nextElementSibling;
        var open = detail && !detail.hidden;
        if (detail) detail.hidden = open;
      });
    });
    el.querySelectorAll('[data-admin-act]').forEach(function (btn) {
      btn.addEventListener('click', function (ev) {
        ev.stopPropagation();
        var detail = btn.closest('.admin-detail-row');
        var row = detail && detail.previousElementSibling;
        if (row) runAdminRematch(row.dataset.id, btn.dataset.adminAct === 'dry', row);
      });
    });
  }
  function loadAdminIdeas() {
    api('GET', 'admin/ideas').then(renderAdminIdeas).catch(function (e) { showErr(e.message); });
  }

  function loadBrowse() {
    api('GET', 'ideas?scope=public').then(function (ideas) {
      renderList($('browse-list'), ideas, false, 'No public ideas.');
    }).catch(function (e) { showErr(e.message); });
  }

  /* ── ideator profile: level banner + funnel stats ── */
  function loadStats() {
    api('GET', 'me/stats').then(function (s) {
      var lb = $('level-banner');
      lb.style.display = 'flex';
      lb.innerHTML =
        '<div class="lb-main">' +
          '<div class="lb-name">' + esc(s.level.name) + ' · <span class="pts">' + s.score + ' pts</span></div>' +
          '<div class="lb-bar" role="progressbar" aria-label="Progress to next level" aria-valuemin="0" aria-valuemax="100" aria-valuenow="' + s.pct + '"><i style="width:' + Math.max(2, s.pct) + '%"></i></div>' +
          '<div class="lb-next">' + (s.nextLevel
            ? s.toNext + ' pts to ' + esc(s.nextLevel.name)
            : 'Top level') + '</div>' +
        '</div>' +
        '<div class="lb-badges">' + (s.badges && s.badges.length
          ? badgeChips(s.badges)
          : '<span style="color:var(--muted);font-size:.84rem">No badges.</span>') + '</div>';
      $('my-stats').innerHTML = [
        ['posted', s.posted], ['offered', s.offered], ['accepted', s.accepted], ['settled', s.settled]
      ].map(function (p) {
        return '<div class="stat"><div class="num">' + p[1] + '</div><div class="lbl">' + p[0] + '</div></div>';
      }).join('');
    }).catch(function () { $('my-stats').innerHTML = ''; $('level-banner').style.display = 'none'; });
  }

  /* ── leaderboard + credit wall (public) ── */
  function loadCredits() {
    api('GET', 'leaderboard').then(function (res) {
      var el = $('leaderboard-list'); el.innerHTML = '';
      if (!res.leaderboard.length) {
        el.innerHTML = '<div class="empty">No settled ideas.</div>';
        return;
      }
      res.leaderboard.forEach(function (e) {
        var d = document.createElement('div');
        d.className = 'lb-row' + (e.rank === 1 ? ' top1' : '');
        d.innerHTML =
          '<span class="rank">' + (e.rank === 1 ? '🥇' : e.rank === 2 ? '🥈' : e.rank === 3 ? '🥉' : '#' + e.rank) + '</span>' +
          '<img class="avatar" src="https://github.com/' + encodeURIComponent(e.author) + '.png?size=80" alt="" loading="lazy">' +
          '<span class="who"><span class="handle">' + esc(e.authorDisplay || e.author) + '</span>' +
          '<div class="lvl">' + esc(e.level.name) + '</div></span>' +
          '<span class="score-col"><div class="pts">' + e.score + ' pts</div>' +
          '<div class="settled-n">' + e.settled + ' settled</div></span>' +
          (e.badges && e.badges.length ? '<span class="lb-badge-list">' + badgeChips(e.badges, true) + '</span>' : '');
        var img = d.querySelector('img.avatar');
        img.addEventListener('error', function () { img.style.display = 'none'; });
        el.appendChild(d);
      });
    }).catch(function (e) { showErr(e.message); });
    api('GET', 'credits').then(function (res) {
      var el = $('credits-list'); el.innerHTML = '';
      if (!res.credits.length) {
        el.innerHTML = '<div class="empty">No settled ideas.</div>';
        return;
      }
      res.credits.forEach(function (c) {
        var d = document.createElement('div'); d.className = 'credit-row';
        d.innerHTML =
          '<span class="handle">' + esc(c.authorDisplay || c.author) + '</span>' +
          '<span class="what"><span class="t">' + symChip(c.symbol) + esc(c.title) + '</span>' +
          (c.tldr ? '<div class="tldr">' + esc(c.tldr) + '</div>' : '') + '</span>' +
          '<span class="where">' + esc(c.repoID) +
          (c.issueURL ? ' · <a href="' + esc(c.issueURL) + '" target="_blank" rel="noopener">issue</a>' : '') +
          ' · ' + new Date(c.settledAt).toLocaleDateString() + '</span>';
        el.appendChild(d);
      });
    }).catch(function (e) { showErr(e.message); });
  }

  /* ── guided listing wizard: ① Write → ② Refine → ③ Match ── */
  var wizIdea = null; // the saved idea once step ③ is reached
  var listingTargetRepo = null;
  function setVis(v) {
    document.querySelectorAll('#f-vis label.opt').forEach(function (l) {
      var input = l.querySelector('input');
      input.checked = input.value === v;
      l.classList.toggle('selected', input.value === v);
    });
  }
  document.querySelectorAll('#f-vis input').forEach(function (i) {
    i.addEventListener('change', function () {
      setVis(i.value);
      // In step ③ the idea is already saved — persist the choice live.
      if (wizIdea && !$('wiz-step-3').hidden) {
        api('PUT', 'ideas/' + wizIdea.id, { title: wizIdea.title, body: wizIdea.body, visibility: i.value })
          .then(function (idea) {
            wizIdea = idea;
            showOk(i.value === 'private'
              ? 'Private. Visible only to repos you offer it to.'
              : 'Public. Any opted-in repo can match it.');
          })
          .catch(function (e) { showErr(e.message); });
      }
    });
  });
  // Four segments: title, problem, beneficiaries, acceptance criteria.
  // Heuristic keyword checks — the meter is a nudge, not a gate.
  var METER_SEGS = [
    { label: 'a title', test: function (t, b) { return t.trim().length >= 8; } },
    { label: 'the problem', test: function (t, b) { return /problem|pain|broken|hard|slow|today|why|frustrat|missing/i.test(b); } },
    { label: 'who benefits', test: function (t, b) { return /who benefit|benefit|users?|operators?|developers?|maintainers?|teams?|audience|persona/i.test(b); } },
    { label: 'what \u201cdone\u201d looks like', test: function (t, b) { return /done|acceptance|criteri|success|should be able|when this ships|definition of/i.test(b); } }
  ];
  function updateMeter() {
    var t = $('f-title').value, b = $('f-body').value;
    var segs = $('idea-meter').querySelectorAll('i');
    var on = 0, missing = [];
    METER_SEGS.forEach(function (seg, k) {
      var ok = seg.test(t, b);
      segs[k].classList.toggle('on', ok);
      if (ok) on++; else missing.push(seg.label);
    });
    $('idea-meter').setAttribute('aria-valuenow', on);
    $('meter-hint').innerHTML = on === 4
      ? '4/4. Complete ideas match better.'
      : on + '/4. Add ' + esc(missing[0]) + ', or continue to Refine.';
  }
  $('f-title').addEventListener('input', updateMeter);
  $('f-body').addEventListener('input', updateMeter);
  // The suggested template behind the actionable-detail hint
  // (docs/idea-intake-trust.md). Optional: submitting without it is fine.
  var DETAIL_TEMPLATE = '## Problem\n\n\n## Proposed change\n\n';
  function addDetailTemplate() {
    var b = $('f-body');
    b.value = b.value.trim() ? b.value.replace(/\s+$/, '') + '\n\n' + DETAIL_TEMPLATE : DETAIL_TEMPLATE;
    updateMeter();
    b.focus();
  }
  $('btn-detail-template').addEventListener('click', addDetailTemplate);
  // detailNote: the author-facing text for an actionable-detail hint, or ''
  // when it is complete. A writing aid only — never a verdict.
  function detailNote(d) {
    if (!d || d.state !== 'needs_detail' || !(d.missing || []).length) return '';
    return 'Tip: your draft has no ' + d.missing.join(' / ') +
      ' yet. Adding it helps reviewers, but you can continue without it.';
  }
  var intakeConfigLoaded = false;
  var intakeAudio = false;
  var recorder = null;
  var recordStream = null;
  var recordChunks = [];
  var recordTimer = null;
  var recordStarted = 0;
  function setIntakeStatus(msg, kind) {
    var el = $('intake-status');
    el.textContent = msg || '';
    el.classList.toggle('err', kind === 'err');
    el.classList.toggle('warn', kind === 'warn');
  }
  function loadIntakeConfig() {
    if (intakeConfigLoaded) return;
    intakeConfigLoaded = true;
    api('GET', 'intake/config').then(function (cfg) {
      intakeAudio = !!(cfg && cfg.audio);
      $('btn-intake-record').hidden = !intakeAudio || !navigator.mediaDevices || !window.MediaRecorder;
      $('intake-note').hidden = $('btn-intake-record').hidden;
    }).catch(function () {
      intakeAudio = false;
      $('btn-intake-record').hidden = true;
    });
  }
  function appendIntakeText(text, truncated) {
    if (!text) {
      setIntakeStatus('No text was found.', 'warn');
      return;
    }
    var body = $('f-body');
    body.value = body.value.trim()
      ? body.value.replace(/\s+$/, '') + '\n\n---\n\n' + text
      : text;
    body.dispatchEvent(new Event('input', { bubbles: true }));
    setIntakeStatus(truncated ? 'Added extracted text. It was truncated; edit before submitting.' : 'Added extracted text. Edit before submitting.', truncated ? 'warn' : '');
  }
  function uploadIntakeFile(file, name) {
    var form = new FormData();
    form.append('file', file, name || file.name || 'idea.webm');
    setIntakeStatus('Reading...', '');
    $('btn-intake-file').disabled = true;
    $('btn-intake-record').disabled = true;
    return apiForm('intake', form).then(function (res) {
      appendIntakeText(res.text || '', !!res.truncated);
    }).catch(function (e) {
      setIntakeStatus(e.message, 'err');
    }).finally(function () {
      $('btn-intake-file').disabled = false;
      $('btn-intake-record').disabled = false;
      $('f-intake-file').value = '';
    });
  }
  $('btn-intake-file').addEventListener('click', function () { $('f-intake-file').click(); });
  $('f-intake-file').addEventListener('change', function () {
    var file = $('f-intake-file').files && $('f-intake-file').files[0];
    if (file) uploadIntakeFile(file);
  });
  /* Voice recorder: 10 s slices are uploaded in order as they are produced
     (api/intake/audio/...), so a long recording survives a flaky link and the
     final request only asks the server to transcribe. 32 kbps keeps 60 min near
     14 MB, well under the 25 MB intake cap (about 100 min). */
  var RECORD_SLICE_MS = 10000;
  var RECORD_BITS_PER_SECOND = 32000;
  var CHUNK_RETRIES = 3;
  var CHUNK_RETRY_MS = 1500;
  var recordMime = '';
  var recordSession = null;
  var recordBlobs = [];
  var recordUploadChain = null;
  var recordUploadFailed = false;
  var recordLimited = '';
  var recordPausedMs = 0;
  var recordPausedAt = 0;
  var recordWakeLock = null;
  var recordAudioCtx = null;
  var recordMeterFrame = 0;
  // Live mic level meter: analyser FFT size, the gain that maps speech RMS
  // (about 0.05 to 0.3) onto most of the meter (same as hive's Inbox
  // recorder), the redraw interval (~20 fps, or a calm 4 Hz numeric readout
  // under prefers-reduced-motion) and the number of bar segments.
  var RECORD_LEVEL_FFT_SIZE = 1024;
  var RECORD_LEVEL_GAIN = 3;
  var RECORD_LEVEL_BYTE_MID = 128;
  var RECORD_LEVEL_FRAME_MS = 50;
  var RECORD_LEVEL_REDUCED_FRAME_MS = 250;
  var RECORD_LEVEL_SEGMENTS = 5;
  var RECORD_LEVEL_PERCENT = 100;
  // recordLevel turns byte time-domain samples into a 0..1 RMS level.
  function recordLevel(samples) {
    var n = samples ? samples.length : 0;
    if (!n) return 0;
    var sum = 0;
    for (var i = 0; i < n; i++) { var v = (samples[i] - RECORD_LEVEL_BYTE_MID) / RECORD_LEVEL_BYTE_MID; sum += v * v; }
    return Math.min(1, Math.sqrt(sum / n) * RECORD_LEVEL_GAIN);
  }
  // recordLevelSegments maps a 0..1 level onto the lit bar count.
  function recordLevelSegments(level) {
    return Math.max(0, Math.min(RECORD_LEVEL_SEGMENTS, Math.round((Number(level) || 0) * RECORD_LEVEL_SEGMENTS)));
  }
  function drawLevel(level) {
    var lit = recordLevelSegments(level);
    var bars = $('intake-level').querySelectorAll('i');
    for (var i = 0; i < bars.length; i++) bars[i].classList.toggle('on', i < lit);
    $('intake-level-num').textContent = Math.round(level * RECORD_LEVEL_PERCENT) + '%';
  }
  function audioFileInfo(mime) {
    var base = String(mime || '').split(';')[0].trim().toLowerCase();
    if (base === 'audio/ogg' || base === 'application/ogg' || base === 'video/ogg') return { ext: 'ogg', type: 'audio/ogg' };
    if (base === 'audio/mp4' || base === 'audio/x-m4a' || base === 'audio/m4a' || base === 'audio/aac') return { ext: 'm4a', type: 'audio/mp4' };
    if (base === 'video/mp4') return { ext: 'mp4', type: 'video/mp4' };
    return { ext: 'webm', type: 'audio/webm' };
  }
  function pickRecorderMime() {
    var cands = ['audio/webm;codecs=opus', 'audio/webm', 'audio/ogg;codecs=opus', 'audio/mp4'];
    if (!window.MediaRecorder || !MediaRecorder.isTypeSupported) return '';
    for (var i = 0; i < cands.length; i++) if (MediaRecorder.isTypeSupported(cands[i])) return cands[i];
    return '';
  }
  function recordElapsedSeconds() {
    var end = recordPausedAt || Date.now();
    return Math.max(0, Math.floor((end - recordStarted - recordPausedMs) / 1000));
  }
  function recordClock() {
    var s = recordElapsedSeconds();
    return String(Math.floor(s / 60)).padStart(2, '0') + ':' + String(s % 60).padStart(2, '0');
  }
  function setRecordingUI(active) {
    var b = $('btn-intake-record');
    b.textContent = active ? 'Stop ' + recordClock() : 'Record';
    b.classList.toggle('recording', active);
    $('btn-intake-pause').hidden = !active;
    $('intake-level').hidden = !active;
    if (!active) $('btn-intake-pause').textContent = 'Pause';
  }
  function stopTracks() {
    if (recordStream) recordStream.getTracks().forEach(function (t) { t.stop(); });
    recordStream = null;
    if (recordMeterFrame) window.cancelAnimationFrame(recordMeterFrame);
    recordMeterFrame = 0;
    drawLevel(0);
    if (recordAudioCtx) { try { recordAudioCtx.close(); } catch (e) {} recordAudioCtx = null; }
    if (recordWakeLock) { try { recordWakeLock.release(); } catch (e) {} recordWakeLock = null; }
  }
  function requestWakeLock() {
    if (!navigator.wakeLock || !navigator.wakeLock.request) return;
    navigator.wakeLock.request('screen').then(function (l) { recordWakeLock = l; }).catch(function () {});
  }
  function startLevelMeter(stream) {
    var AC = window.AudioContext || window.webkitAudioContext;
    if (!AC) return;
    try {
      var ctx = new AC();
      recordAudioCtx = ctx;
      // Some browsers (Safari, iOS) create the context suspended; a frozen
      // meter looks like a dead mic, so resume it explicitly.
      if (ctx.state === 'suspended' && ctx.resume) ctx.resume().catch(function () {});
      var an = ctx.createAnalyser();
      an.fftSize = RECORD_LEVEL_FFT_SIZE;
      ctx.createMediaStreamSource(stream).connect(an);
      var buf = new Uint8Array(an.fftSize);
      var reduced = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      var frameMs = reduced ? RECORD_LEVEL_REDUCED_FRAME_MS : RECORD_LEVEL_FRAME_MS;
      var last = 0;
      var tick = function (now) {
        if (recordAudioCtx !== ctx) return;
        recordMeterFrame = window.requestAnimationFrame(tick);
        if (now - last < frameMs) return;
        last = now;
        an.getByteTimeDomainData(buf);
        drawLevel(recorder && recorder.state === 'recording' ? recordLevel(buf) : 0);
      };
      recordMeterFrame = window.requestAnimationFrame(tick);
    } catch (e) { recordAudioCtx = null; }
  }
  function startRecordTimer() {
    recordStarted = Date.now();
    recordPausedMs = 0;
    recordPausedAt = 0;
    recordTimer = window.setInterval(function () {
      if (!recordPausedAt) $('btn-intake-record').textContent = 'Stop ' + recordClock();
    }, 250);
  }
  function sendChunk(idx, blob, attempt) {
    return fetch('api/intake/audio/' + recordSession + '/chunks/' + idx, {
      method: 'PUT', body: blob, credentials: 'same-origin'
    }).then(function (r) {
      if (r.ok) return;
      if (r.status >= 500 && attempt < CHUNK_RETRIES) throw new Error('retry');
      var e = new Error('chunk ' + r.status); e.fatal = true; throw e;
    }).catch(function (e) {
      if (e.fatal || attempt >= CHUNK_RETRIES) throw e;
      return new Promise(function (res) { window.setTimeout(res, CHUNK_RETRY_MS * (attempt + 1)); }).then(function () {
        return sendChunk(idx, blob, attempt + 1);
      });
    });
  }
  function queueChunk(blob) {
    var idx = recordBlobs.length;
    recordBlobs.push(blob);
    recordUploadChain = recordUploadChain.then(function () {
      if (recordUploadFailed) return;
      return sendChunk(idx, blob, 0);
    }).catch(function () { recordUploadFailed = true; });
  }
  // offerRecording lets the user save a recording the server did not take: at
  // the intake limit a retry can be an hour or more away. The link stays until
  // another recording fails, so a refused new attempt does not remove it.
  function offerRecording(blobs, info) {
    var a = $('intake-save');
    if (a.href) URL.revokeObjectURL(a.href);
    a.href = URL.createObjectURL(new Blob(blobs, { type: info.type }));
    a.download = 'idea.' + info.ext;
    a.hidden = false;
  }
  function finishRecording() {
    var info = audioFileInfo(recordMime || (recordBlobs[0] && recordBlobs[0].type));
    var session = recordSession;
    setIntakeStatus('Reading...', '');
    $('btn-intake-file').disabled = true;
    $('btn-intake-record').disabled = true;
    recordUploadChain.then(function () {
      if (recordUploadFailed || !session) {
        // Chunked path broke (session lost, link down): fall back to one request.
        if (session) fetch('api/intake/audio/' + session, { method: 'DELETE', credentials: 'same-origin' }).catch(function () {});
        var form = new FormData();
        form.append('file', new Blob(recordBlobs, { type: info.type }), 'idea.' + info.ext);
        return apiForm('intake', form);
      }
      return api('POST', 'intake/audio/' + session + '/finish');
    }).then(function (res) {
      appendIntakeText(res.text || '', !!res.truncated);
    }).catch(function (e) {
      if (!recordBlobs.length) { setIntakeStatus(e.message, 'err'); return; }
      offerRecording(recordBlobs, info);
      setIntakeStatus(e.message + ' Save the recording, then use Attach file to try again.', 'err');
    }).finally(function () {
      $('btn-intake-file').disabled = false;
      $('btn-intake-record').disabled = false;
      recordSession = null;
      recordBlobs = [];
    });
  }
  $('btn-intake-pause').addEventListener('click', function () {
    if (!recorder) return;
    if (recorder.state === 'recording') {
      recorder.pause();
      recordPausedAt = Date.now();
      this.textContent = 'Resume';
      setIntakeStatus('Paused.', '');
    } else if (recorder.state === 'paused') {
      recorder.resume();
      recordPausedMs += Date.now() - recordPausedAt;
      recordPausedAt = 0;
      this.textContent = 'Pause';
      setIntakeStatus('Recording... keep this screen open.', '');
    }
  });
  $('btn-intake-record').addEventListener('click', function () {
    if (recorder && recorder.state !== 'inactive') {
      recorder.stop();
      return;
    }
    if (!intakeAudio) return;
    navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true } }).then(function (stream) {
      recordStream = stream;
      recordBlobs = [];
      recordSession = null;
      recordUploadFailed = false;
      recordLimited = '';
      recordMime = pickRecorderMime();
      var opts = { audioBitsPerSecond: RECORD_BITS_PER_SECOND };
      if (recordMime) opts.mimeType = recordMime;
      recorder = new MediaRecorder(stream, opts);
      recordMime = recorder.mimeType || recordMime;
      var info = audioFileInfo(recordMime);
      // Open the server session first; if that fails the recording still
      // works and is sent in one request at the end. A 429 is different:
      // that request would be refused too, so stop before the user talks on.
      recordUploadChain = api('POST', 'intake/audio', { mime_type: info.type }).then(function (res) {
        recordSession = res.id;
      }).catch(function (e) {
        recordUploadFailed = true;
        if (e.status === 429 && recorder && recorder.state !== 'inactive') {
          recordLimited = e.message;
          recorder.stop();
        }
      });
      recorder.addEventListener('dataavailable', function (ev) { if (ev.data && ev.data.size) queueChunk(ev.data); });
      recorder.addEventListener('stop', function () {
        window.clearInterval(recordTimer);
        setRecordingUI(false);
        stopTracks();
        if (recordLimited) { recordBlobs = []; setIntakeStatus(recordLimited, 'err'); return; }
        finishRecording();
      });
      recorder.start(RECORD_SLICE_MS);
      setRecordingUI(true);
      startRecordTimer();
      startLevelMeter(stream);
      requestWakeLock();
      setIntakeStatus('Recording... keep this screen open.', '');
    }).catch(function (e) {
      setIntakeStatus(e && e.message ? e.message : 'Could not start recording.', 'err');
      stopTracks();
      setRecordingUI(false);
    });
  });
  document.addEventListener('visibilitychange', function () {
    // The wake lock is released when the tab is hidden; take it again.
    if (document.visibilityState === 'visible' && recorder && recorder.state !== 'inactive') requestWakeLock();
  });
  function setWizStep(n) {
    [1, 2, 3].forEach(function (k) {
      var tab = $('step-tab-' + k);
      tab.classList.toggle('current', k === n);
      tab.classList.toggle('done', k < n);
      if (k === n) tab.setAttribute('aria-current', 'step');
      else tab.removeAttribute('aria-current');
    });
    $('idea-form').hidden = n !== 1;
    $('wiz-step-2').hidden = n !== 2;
    $('wiz-step-3').hidden = n !== 3;
  }
  function openEdit(idea, targetRepo) {
    editingId = idea ? idea.id : null;
    wizIdea = idea || null;
    listingTargetRepo = targetRepo && !idea ? targetRepo : null;
    $('edit-title').textContent = idea ? 'Edit idea' : (listingTargetRepo ? 'Offer idea to $' + (listingTargetRepo.symbol || 'REPO') : 'List an idea, spec, or requirement');
    $('f-title').value = idea ? idea.title : '';
    $('f-body').value = idea ? idea.body : '';
    setIntakeStatus('', '');
    loadIntakeConfig();
    setVis(idea ? idea.visibility : 'public');
    updateMeter();
    setWizStep(1);
    show('edit');
    $('f-title').focus();
  }
  function startListing(targetRepo) {
    if (!targetRepo || !targetRepo.repoID) targetRepo = null;
    if (anon) { $('signin-overlay').hidden = false; $('so-signin').focus(); }
    else openEdit(null, targetRepo);
  }
  var HIVE_DIRECTORY_URL = 'https://hive.hivecommons.dev/#hives';
  function getContributeURL(repo) {
    return repo && repo.contributeURL ? repo.contributeURL : '';
  }
  function getContributeHref(repo) {
    return getContributeURL(repo) || HIVE_DIRECTORY_URL;
  }
  function renderDonateHives(repos) {
    var el = $('donate-hives');
    if (!repos.length) {
      el.innerHTML = '<div class="empty">No public hives are listed yet. Check back soon.</div>';
      return;
    }
    el.innerHTML = '<div class="donate-hives">' + repos.map(function (repo) {
      var url = getContributeURL(repo);
      var href = getContributeHref(repo);
      var label = url ? 'Contribute' : 'Pick a hive';
      return '<div class="donate-hive">' +
        '<div><div class="name">' + repoMarkHTML(repo) + '<span class="repo-id">' + esc(repo.repoID) + '</span></div>' +
        '<div class="meta">hive: ' + esc(repo.hiveID || 'unknown') +
        (repo.owner ? ' · owner: ' + esc(repo.owner) : '') + '</div>' +
        (repo.description ? '<div class="meta">' + esc(repo.description) + '</div>' : '') +
        '</div>' +
        '<a class="pill small" href="' + esc(href) + '" target="_blank" rel="noopener">' + label + '</a>' +
        '</div>';
    }).join('') + '</div>';
  }
  function openDonate() {
    show('donate');
    $('donate-hives').innerHTML = '<div class="empty">Loading public hives…</div>';
    api('GET', 'repos?scope=all')
      .then(renderDonateHives)
      .catch(function () { renderDonateHives([]); });
  }
  $('btn-home-new').addEventListener('click', startListing);
  $('btn-hero-new').addEventListener('click', startListing);
  $('btn-desk-new').addEventListener('click', function () { openEdit(null); });
  $('btn-desk-donate').addEventListener('click', openDonate);
  $('btn-home-donate').addEventListener('click', openDonate);
  $('btn-hero-donate').addEventListener('click', openDonate);
  $('nav-donate-cta').addEventListener('click', openDonate);
  $('btn-cancel').addEventListener('click', function () { closeModal(); });
  // The ever-present navbar CTA — THE action of the site. Signed out, it
  // routes to a friendly sign-in interstitial instead of a dead end.
  $('nav-list-cta').addEventListener('click', startListing);
  $('chart-offer-btn').addEventListener('click', function () { startListing(chartSelectedRepo); });
  $('chart-qr-btn').addEventListener('click', openQRModal);
  $('so-close').addEventListener('click', function () {
    $('signin-overlay').hidden = true;
    $('nav-list-cta').focus();
  });
  $('signin-overlay').addEventListener('click', function (ev) {
    if (ev.target === $('signin-overlay')) $('signin-overlay').hidden = true;
  });
  function saveIdea() {
    var payload = {
      title: $('f-title').value,
      body: $('f-body').value,
      visibility: document.querySelector('#f-vis input:checked').value
    };
    var p = editingId ? api('PUT', 'ideas/' + editingId, payload) : api('POST', 'ideas', payload);
    return p.then(function (idea) { editingId = idea.id; wizIdea = idea; return idea; });
  }
  $('btn-save').addEventListener('click', function () {
    if (!$('idea-form').reportValidity()) return;
    saveIdea().then(function () { show('desk'); }).catch(function (e) { showErr(e.message); });
  });
  // Step ① → ② : advancing auto-runs the AI embellishment.
  $('idea-form').addEventListener('submit', function (ev) {
    ev.preventDefault();
    setWizStep(2);
    runRefine();
  });

  /* ── step ② Refine: POST /api/refine runs automatically; the
     result is ONLY a suggestion — side-by-side with the original, editable
     in place, and the user picks. LLM down → friendly skip. ── */
  var embellishSeq = 0;
  function runRefine() {
    var seq = ++embellishSeq;
    $('embellish-wait').hidden = false;
    $('embellish-compare').hidden = true;
    $('embellish-unavail').hidden = true;
    $('embellish-detail').hidden = true;
    $('embellish-actions').hidden = true;
    api('POST', 'refine', { title: $('f-title').value, body: $('f-body').value })
      .then(function (res) {
        if (seq !== embellishSeq) return;
        $('embellish-wait').hidden = true;
        $('embellish-actions').hidden = false;
        var note = detailNote(res.actionableDetail);
        $('embellish-detail').textContent = note;
        $('embellish-detail').hidden = !note;
        if (!res.refined) { embellishUnavailable(); return; }
        $('cmp-orig-title').textContent = $('f-title').value;
        $('cmp-orig-body').textContent = $('f-body').value;
        $('rf-title').value = res.title;
        $('rf-body').value = res.body;
        $('embellish-compare').hidden = false;
        $('btn-use-refined').style.display = '';
        $('btn-keep-mine').textContent = 'Keep mine → Match';
        $('btn-use-refined').focus();
      })
      .catch(function () {
        if (seq !== embellishSeq) return;
        $('embellish-wait').hidden = true;
        $('embellish-actions').hidden = false;
        embellishUnavailable();
      });
  }
  function embellishUnavailable() {
    $('embellish-unavail').hidden = false;
    $('btn-use-refined').style.display = 'none';
    $('btn-keep-mine').textContent = 'Continue → Match';
    $('btn-keep-mine').focus();
  }
  $('btn-use-refined').addEventListener('click', function () {
    $('f-title').value = $('rf-title').value;
    $('f-body').value = $('rf-body').value;
    updateMeter();
    goWizMatch();
  });
  $('btn-keep-mine').addEventListener('click', goWizMatch);
  $('btn-wiz-back2').addEventListener('click', function () { setWizStep(1); $('f-title').focus(); });
  $('btn-wiz-back3').addEventListener('click', function () {
    setWizStep(2);
    // Re-run only if the step never finished (no repeat LLM spend).
    if ($('embellish-actions').hidden) runRefine();
  });

  /* ── step ③ Match: save the idea, then fetch matches immediately.
     A moderation-suppressed idea (pending, flagged, rejected) can't be
     matched, offered, or launched yet — say that instead of firing the
     requests that would 400. ── */
  function goWizMatch() {
    setWizStep(3);
    $('wiz-saved-note').textContent = '';
    $('ext-result').textContent = '';
    $('wiz-matches').innerHTML = listingTargetRepo
      ? '<div class="empty">Preparing selected repo…</div>'
      : '<div class="empty">Scoring repos…</div>';
    saveIdea().then(function (idea) {
      if (idea.moderationState && idea.moderationState !== 'approved') {
        renderWizPending(idea);
        return;
      }
      $('wiz-external').hidden = false;
      $('wiz-saved-note').innerHTML = 'Saved ' + symChip(idea.symbol) + '<b>' + esc(idea.title) +
        '</b>. Offer it to a hive repo, or open a prefilled issue for a CNCF project.';
      return api('GET', 'ideas/' + idea.id + '/matches').then(function (res) {
        renderWizMatches(idea, res.matches || [], listingTargetRepo, res.cncf || []);
      });
    }).catch(function (e) { showErr(e.message); setWizStep(1); });
  }
  // renderWizPending: step ③ for an idea not yet cleared by moderation.
  // Every action this step normally offers (matches, hive offers, external
  // offers) is closed until an admin approves, so the wizard states the
  // review status and how to get out of it instead of erroring per action.
  function renderWizPending(idea) {
    $('wiz-external').hidden = true;
    var label = moderationLabels[idea.moderationState] || idea.moderationState;
    $('wiz-saved-note').innerHTML = 'Saved ' + symChip(idea.symbol) + '<b>' + esc(idea.title) +
      '</b> <span class="chip moderation ' + esc(idea.moderationState) + '">' + esc(label) + '</span>';
    var reason = moderationReason(idea);
    var msg = idea.moderationState === 'rejected'
      ? 'A reviewer rejected this idea' + (reason ? ': ' + reason : '.') +
        ' Go back and revise it to request a new review, or delete it from My ideas.'
      : 'Awaiting admin review: only you and admins can see it for now. Matching, offers and ' +
        'issue filing unlock once it is approved; editing it returns it to review.';
    var el = $('wiz-matches');
    el.innerHTML = '';
    var d = document.createElement('div');
    d.className = 'empty';
    d.textContent = msg;
    el.appendChild(d);
  }
  function renderWizMatches(idea, matches, targetRepo, cncf) {
    var el = $('wiz-matches');
    cncf = cncf || [];
    el.innerHTML = '';
    if (targetRepo) {
      renderTargetOffer(el, idea, targetRepo);
      matches = matches.filter(function (m) { return !m.repo || m.repo.repoID !== targetRepo.repoID; });
    }
    if (!matches.length && !targetRepo && !cncf.length) {
      el.innerHTML = '<div class="empty">No repos listed yet. Matches appear as repos join.</div>';
      return;
    }
    if (matches.length || targetRepo) {
      var hiveTitle = document.createElement('h3');
      hiveTitle.className = 'match-section-title';
      hiveTitle.textContent = 'Hive repos (agent capacity)';
      el.appendChild(hiveTitle);
    }
    matches.forEach(function (m) {
      var d = document.createElement('div'); d.className = 'card';
      d.innerHTML =
        '<div class="row"><h4>' + esc(m.repo.repoID) + '</h4>' +
        '<span class="badge-chip mini" title="Hive-managed: accepted ideas are implemented by AI agent swarms">hive-managed · agent capacity</span>' +
        scorePill(m.score) + '</div>' +
        (m.repo.description ? '<div class="body-preview">' + esc(m.repo.description) + '</div>' : '') +
        '<div class="topics">' + (m.repo.topics || []).map(function (t) { return '<span class="t">' + esc(t) + '</span>'; }).join('') + '</div>' +
        (m.repo.appetite ? '<div class="meta">appetite: ' + esc(m.repo.appetite) + '</div>' : '') +
        (m.reason ? '<div class="why">' + esc(m.reason) + (m.byLLM ? ' · scored by LLM' : ' · keyword match') + '</div>' : '') +
        '<div class="row" style="margin-top:10px"><button class="pill small primary" aria-label="Offer this idea to ' +
        esc(m.repo.repoID) + '">Offer this idea</button></div>';
      var b = d.querySelector('button');
      b.addEventListener('click', function () {
        b.disabled = true;
        api('POST', 'ideas/' + idea.id + '/offer', { repoID: m.repo.repoID })
          .then(function () {
            b.textContent = 'Offered ✓';
            showOk('Offered to ' + esc(m.repo.repoID) + '. +25 points.');
            loadGamebar();
          })
          .catch(function (e) { b.disabled = false; showErr(e.message); });
      });
      el.appendChild(d);
    });
    if (cncf.length) {
      renderCNCFMatches(el, idea, cncf);
    }
  }
  function maturityChip(maturity) {
    var m = String(maturity || '').toLowerCase();
    var cls = m === 'graduated' || m === 'incubating' || m === 'sandbox' ? m : 'sandbox';
    return '<span class="chip maturity-' + cls + '">' + esc(m || 'cncf') + '</span>';
  }
  function renderCNCFMatches(el, idea, cncf) {
    var title = document.createElement('h3');
    title.className = 'match-section-title';
    title.textContent = 'CNCF projects';
    el.appendChild(title);
    cncf.forEach(function (m) {
      var d = document.createElement('div'); d.className = 'card cncf-card';
      d.innerHTML =
        '<div class="row"><h4>' + esc(m.name || m.repoID) + '</h4>' +
        maturityChip(m.maturity) + scorePill(m.score) + '</div>' +
        '<div class="meta"><a href="' + esc(m.repoURL || ('https://github.com/' + m.repoID)) + '" target="_blank" rel="noopener">' + esc(m.repoID) + '</a>' +
        (m.category ? ' · ' + esc(m.category) : '') + '</div>' +
        (m.reason ? '<div class="why">' + esc(m.reason) + (m.byLLM ? ' · scored by LLM' : ' · BM25 match') + '</div>' : '') +
        '<div class="row" style="margin-top:10px"><button class="pill small primary">Open prefilled issue</button></div>';
      d.querySelector('button').addEventListener('click', function () { prefillExternalIssue(idea, m.repoID); });
      el.appendChild(d);
    });
  }
  function prefillExternalIssue(idea, repoID) {
    api('POST', 'ideas/' + idea.id + '/offer', { repoID: repoID })
      .then(function (updated) { openLaunch(updated); })
      .catch(function (e) { showErr(e.message); });
  }
  function renderTargetOffer(el, idea, repo) {
    var d = document.createElement('div'); d.className = 'card';
    var symbol = repo.symbol || 'REPO';
    d.innerHTML =
      '<div class="row"><h4>Selected repo: $' + esc(symbol) + '</h4>' +
      '<span class="badge-chip mini">' + esc(repo.repoID) + '</span></div>' +
      (repo.description ? '<div class="body-preview">' + esc(repo.description) + '</div>' : '') +
      '<div class="row" style="margin-top:10px"><button class="pill small primary" aria-label="Offer this idea to ' +
      esc(repo.repoID) + '">Offer to $' + esc(symbol) + '</button></div>';
    var b = d.querySelector('button');
    b.addEventListener('click', function () {
      b.disabled = true;
      api('POST', 'ideas/' + idea.id + '/offer', { repoID: repo.repoID })
        .then(function () {
          b.textContent = 'Offered';
          showOk('Offered to ' + esc(repo.repoID) + '. +25 points.');
          loadGamebar();
        })
        .catch(function (e) { b.disabled = false; showErr(e.message); });
    });
    el.appendChild(d);
  }
  $('btn-wiz-finish').addEventListener('click', function () {
    if (wizIdea) openIdeaDetail(wizIdea.id); else show('home');
  });

  /* ── external targets: any GitHub repo, hive-managed or not. No repo
     owner on our side → no acceptance step; the ideator launches the
     credited issue directly, and the issue body advertises hive. ── */
  var EXT_REPO_RE = /^[A-Za-z0-9][A-Za-z0-9-]{0,38}\/[A-Za-z0-9._-]{1,100}$/;
  $('ext-repo').addEventListener('keydown', function (ev) {
    if (ev.key === 'Enter') { ev.preventDefault(); $('btn-ext-offer').click(); }
  });
  $('btn-ext-offer').addEventListener('click', function () {
    if (!wizIdea) { showErr('Save the idea first.'); return; }
    var repoID = $('ext-repo').value.trim();
    if (!EXT_REPO_RE.test(repoID)) { showErr('Use org/repo format.'); return; }
    var b = $('btn-ext-offer');
    b.disabled = true;
    api('POST', 'ideas/' + wizIdea.id + '/offer', { repoID: repoID })
      .then(function (idea) {
        b.disabled = false;
        wizIdea = idea;
        $('ext-repo').value = '';
        $('ext-result').innerHTML = 'Aimed at <b>' + esc(repoID) + '</b>. No acceptance needed. ' +
          '<button type="button" class="pill small primary" id="btn-ext-launch">File the issue</button>';
        $('btn-ext-launch').addEventListener('click', function () { openLaunch(idea); });
        showOk('Aimed at ' + esc(repoID) + '. File the GitHub issue when ready.');
        loadGamebar();
      })
      .catch(function (e) { b.disabled = false; showErr(e.message); });
  });

  /* ── idea detail / status view: what happened, what's next ── */
  function nextStepHint(idea) {
    // Suppressed ideas say so first: the lifecycle hints below promise
    // offers and matching, which stay closed until moderation approves.
    if (idea.moderationState === 'rejected') return 'Rejected by moderation. Revise it to request a new review.';
    if (idea.moderationState === 'flagged') return 'Flagged by moderation and under review.';
    if (idea.moderationState === 'pending') return 'Awaiting admin review. Matching and offers unlock once it is approved.';
    switch (idea.status) {
      case 'draft': return 'Draft. Offer it to repos to enter matching.';
      case 'offered': return externalTarget(idea)
        ? 'Aimed at ' + idea.targetRepo + ' (external). File the GitHub issue; no acceptance needed.'
        : 'Offers out. Repos decide next.';
      case 'declined': return 'Declined. Revise or offer to more repos.';
      case 'accepted': return 'Accepted. File the GitHub issue to settle (+100 points).';
      case 'issue_launched': return 'Issue launched. Paste the GitHub link to settle (+100 points).';
      case 'settled': return 'Settled. The issue carries your name.';
      default: return '';
    }
  }
  function openIdeaDetail(id) {
    show('idea');
    $('idea-detail-card').innerHTML = '<div class="empty">Loading…</div>';
    api('GET', 'ideas/' + id).then(function (idea) {
      $('idea-detail-title').textContent = idea.title;
      $('idea-detail-sub').textContent = nextStepHint(idea);
      var el = $('idea-detail-card');
      el.innerHTML = '';
      el.appendChild(ideaCard(idea, true));
    }).catch(function (e) { showErr(e.message); });
  }

  /* ── launch: file the issue yourself via a prefilled GitHub URL.
     DIBS never calls the GitHub API here — the issue is created by YOU,
     under your account, so GitHub natively attributes it to you. ── */
  var launchIdea = null;
  var launchFullBody = '';
  function openLaunch(idea) {
    launchIdea = idea;
    launchFullBody = '';
    show('launch');
    $('launch-title').textContent = 'File “' + idea.title + '” on ' + (idea.targetRepo || '');
    $('l-title').value = idea.title;
    $('l-body').value = idea.body;
    $('l-issue-url').value = '';
    $('launch-trunc').style.display = 'none';
  }
  $('btn-expand').addEventListener('click', function () {
    if (!launchIdea) return;
    var btn = $('btn-expand');
    btn.disabled = true; btn.textContent = 'Expanding…';
    api('POST', 'refine', { title: $('l-title').value, body: $('l-body').value, repoID: launchIdea.targetRepo })
      .then(function (res) {
        btn.disabled = false; btn.textContent = 'Expand with AI for this repo';
        if (!res.refined) {
          showOk('Expansion unavailable. Edit the draft by hand.');
          return;
        }
        $('l-title').value = res.title;
        $('l-body').value = res.body;
        showOk('Expanded for ' + esc(launchIdea.targetRepo) + '. Edit, then open the GitHub form.');
      })
      .catch(function (e) {
        btn.disabled = false; btn.textContent = 'Expand with AI for this repo';
        showErr(e.message);
      });
  });
  $('launch-form').addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (!launchIdea) return;
    api('POST', 'ideas/' + launchIdea.id + '/launch', { title: $('l-title').value, body: $('l-body').value })
      .then(function (res) {
        launchFullBody = res.fullBody;
        $('launch-trunc').style.display = res.truncated ? 'block' : 'none';
        window.open(res.url, '_blank', 'noopener');
        showOk('GitHub opened in a new tab. Submit the issue, then paste its link below.');
      })
      .catch(function (e) { showErr(e.message); });
  });
  $('btn-copy-body').addEventListener('click', function () {
    var text = launchFullBody || $('l-body').value;
    navigator.clipboard.writeText(text).then(function () {
      showOk('Copied. Paste it over the truncated draft on GitHub.');
    }, function () { showErr('Copy failed. Select the body text manually.'); });
  });
  $('btn-confirm').addEventListener('click', function () {
    if (!launchIdea) return;
    var url = $('l-issue-url').value.trim();
    if (!url) { showErr('Paste the GitHub issue link first.'); return; }
    api('POST', 'ideas/' + launchIdea.id + '/confirm-issue', { issueURL: url })
      .then(function () {
        show('desk');
        celebrate('The issue is filed under your name. +100 points.', 'Settled');
      })
      .catch(function (e) { showErr(e.message); });
  });

  /* ── swipe deck (shared by every deck) ──
     Accessible + keyboard operable: the buttons carry aria-labels, and the
     active deck responds to ← (pass) / → (accept). */
  var activeDeck = null; // { stage, no: button, yes: button }
  document.addEventListener('keydown', function (ev) {
    if (ev.key !== 'ArrowLeft' && ev.key !== 'ArrowRight') return;
    var tag = (document.activeElement || {}).tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
    if (!$('match-overlay').hidden) return;
    if (!activeDeck || !document.body.contains(activeDeck.stage)) return;
    if (activeDeck.stage.offsetParent === null) return; // hidden zone / closed modal
    // A deck under an open modal must not react to the modal's keys.
    if (openModalId && !activeDeck.stage.closest('#' + openModalId)) return;
    if (activeDeck.stage.closest('[hidden]')) return; // e.g. a hidden desk zone
    var btn = ev.key === 'ArrowLeft' ? activeDeck.no : activeDeck.yes;
    if (btn && !btn.disabled) { ev.preventDefault(); btn.click(); }
  });
  function renderDeck(stage, items, renderCard, emptyMsg) {
    var i = 0;
    function draw() {
      stage.innerHTML = '';
      if (i >= items.length) {
        activeDeck = null;
        stage.innerHTML = '<div class="empty">' + emptyMsg + '</div>';
        var goHome = stage.querySelector('[data-goto]');
        if (goHome) goHome.addEventListener('click', function () { show(goHome.dataset.goto); });
        var newBtn = stage.querySelector('[data-new-idea]');
        if (newBtn) newBtn.addEventListener('click', function () { openEdit(null); });
        return;
      }
      var item = items[i];
      var card = document.createElement('div'); card.className = 'swipe-card';
      var actions = renderCard(card, item);
      stage.appendChild(card);
      var row = document.createElement('div'); row.className = 'swipe-actions';
      var deck = { stage: stage, no: null, yes: null };
      actions.forEach(function (a) {
        var b = document.createElement('button');
        b.className = 'round-btn ' + a.cls;
        b.innerHTML = a.icon + '<span aria-hidden="true">' + a.label + '</span>';
        b.setAttribute('aria-label', a.aria || a.label);
        b.title = a.label;
        b.addEventListener('click', function () {
          b.disabled = true;
          a.run(item).then(function () {
            card.classList.add(a.cls === 'no' ? 'fly-left' : 'fly-right');
            setTimeout(function () { i++; draw(); }, FLY_MS);
          }).catch(function (e) { b.disabled = false; showErr(e.message); });
        });
        deck[a.cls === 'no' ? 'no' : 'yes'] = b;
        row.appendChild(b);
      });
      stage.appendChild(row);
      activeDeck = deck;
      var prog = document.createElement('div'); prog.className = 'deck-progress';
      prog.textContent = (i + 1) + ' of ' + items.length;
      stage.appendChild(prog);
    }
    draw();
  }
  function scorePill(score) {
    var s = Math.round(score);
    return '<span class="score' + (s < 40 ? ' low' : '') + '">' + s + '% fit</span>';
  }

  /* ── the desk (its own view): three zones, badges, next steps ── */
  var deskTab = 'ideas';
  function selectDeskTab(name) {
    deskTab = name;
    ['ideas', 'matches', 'activity'].forEach(function (n) {
      $('tab-' + n).setAttribute('aria-selected', String(n === name));
      $('zone-' + n).hidden = n !== name;
    });
  }
  ['ideas', 'matches', 'activity'].forEach(function (n) {
    $('tab-' + n).addEventListener('click', function () { selectDeskTab(n); });
  });
  function wireNewIdeaButtons(el) {
    el.querySelectorAll('[data-new-idea]').forEach(function (b) {
      b.addEventListener('click', function () { openEdit(null); });
    });
  }
  function loadDesk() {
    selectDeskTab(deskTab);
    loadDeskIdeas();
    loadHomeDeck();
    loadActivity();
  }
  function loadDeskIdeas() {
    api('GET', 'ideas').then(function (ideas) {
      $('badge-ideas').textContent = ideas.length ? String(ideas.length) : '';
      renderList($('zone-ideas'), ideas, true,
        'No ideas listed.<br><button class="pill primary" data-new-idea>＋ List an idea</button>');
      wireNewIdeaButtons($('zone-ideas'));
    }).catch(function (e) { showErr(e.message); });
  }
  function loadActivity() {
    api('GET', 'notifications').then(function (res) {
      $('badge-activity').textContent = res.unread > 0 ? String(res.unread) : '';
      var el = $('zone-activity');
      el.innerHTML = '';
      if (!res.notifications.length) {
        el.innerHTML = '<div class="empty">No activity.</div>';
        wireNewIdeaButtons(el);
        return;
      }
      res.notifications.forEach(function (n) {
        var d = document.createElement('div');
        d.className = 'card';
        d.innerHTML = esc(n.message) +
          '<div class="meta">' + new Date(n.createdAt).toLocaleString() + '</div>';
        el.appendChild(d);
      });
    }).catch(function () { /* zone is best-effort */ });
  }

  /* ── desk match deck: everything you can swipe on, in one stack ──
     For ideators: matched repos for your open ideas (yes = offer).
     For repo owners: incoming offers first, then matched public ideas
     (yes = accept). */
  function loadHomeDeck() {
    var stage = $('home-stage');
    stage.innerHTML = '<div class="empty">Finding your matches…</div>';
    $('home-key-hint').style.display = 'none';
    Promise.all([
      api('GET', 'ideas').catch(function () { return []; }),
      api('GET', 'repos?scope=mine').catch(function () { return []; })
    ]).then(function (rs) {
      var ideas = rs[0], myRepos = rs[1];
      var matchable = ideas.filter(function (i) {
        return i.status === 'draft' || i.status === 'offered' || i.status === 'declined';
      }).slice(0, 3); // cap match fetches (LLM cost); results are cached server-side
      var accepting = myRepos.filter(function (r) { return r.acceptingIdeas; });
      var fetches = matchable.map(function (idea) {
        return api('GET', 'ideas/' + idea.id + '/matches')
          .then(function (res) { return { idea: idea, matches: res.matches }; })
          .catch(function () { return null; });
      }).concat(accepting.map(function (repo) {
        return api('GET', 'repos/' + repo.repoID + '/feed')
          .then(function (res) { return { repo: repo, feed: res }; })
          .catch(function () { return null; });
      }));
      return Promise.all(fetches).then(function (results) {
        var items = [];
        results.forEach(function (r) {
          if (!r) return;
          if (r.feed) {
            r.feed.offers.forEach(function (v) { items.push({ kind: 'idea', repo: r.repo, view: v, isOffer: true }); });
            r.feed.candidates.forEach(function (v) { items.push({ kind: 'idea', repo: r.repo, view: v, isOffer: false }); });
          } else {
            r.matches.forEach(function (m) { items.push({ kind: 'repo', idea: r.idea, m: m }); });
          }
        });
        // Hottest first: incoming offers, then everything by score.
        items.sort(function (a, b) {
          var ao = a.isOffer ? 1 : 0, bo = b.isOffer ? 1 : 0;
          if (ao !== bo) return bo - ao;
          var as = a.kind === 'repo' ? a.m.score : a.view.score;
          var bs = b.kind === 'repo' ? b.m.score : b.view.score;
          return bs - as;
        });
        var emptyMsg = ideas.length
          ? 'Nothing to review.'
          : 'No ideas listed.<br><button class="pill primary" data-new-idea>＋ List an idea</button>';
        $('badge-matches').textContent = items.length ? String(items.length) : '';
        $('home-key-hint').style.display = items.length ? 'block' : 'none';
        renderDeck(stage, items, function (card, item) {
          return item.kind === 'repo' ? repoMatchCard(card, item) : ideaMatchCard(card, item);
        }, emptyMsg);
      });
    }).catch(function (e) { stage.innerHTML = ''; showErr(e.message); });
  }
  // Ideator side: a repo that matches one of your ideas.
  function repoMatchCard(card, item) {
    var m = item.m, idea = item.idea;
    card.innerHTML =
      '<h3>' + esc(m.repo.repoID) + '</h3>' +
      '<div class="for-line">for your idea ' + symChip(idea.symbol) + '<b>' + esc(idea.title) + '</b></div>' +
      scorePill(m.score) +
      (m.repo.description ? '<p style="color:var(--muted);line-height:1.5">' + esc(m.repo.description) + '</p>' : '') +
      '<div class="topics">' + (m.repo.topics || []).map(function (t) { return '<span class="t">' + esc(t) + '</span>'; }).join('') + '</div>' +
      (m.repo.appetite ? '<div class="meta" style="margin-top:8px">appetite: ' + esc(m.repo.appetite) + '</div>' : '') +
      '<div class="why">' + esc(m.reason) + (m.byLLM ? ' · scored by LLM' : ' · keyword match') + '</div>' +
      (idea.visibility === 'private' ? '<div class="meta" style="margin-top:8px">Offering reveals this private idea to this repo\u2019s owner only.</div>' : '');
    return [
      { cls: 'no', icon: '✕', label: 'pass', aria: 'Pass on ' + m.repo.repoID,
        run: function () { return api('POST', 'ideas/' + idea.id + '/pass', { repoID: m.repo.repoID }); } },
      { cls: 'yes', icon: '✓', label: 'offer', aria: 'Offer this idea to ' + m.repo.repoID,
        run: function () {
          return api('POST', 'ideas/' + idea.id + '/offer', { repoID: m.repo.repoID }).then(function () {
            showOk('Offered to ' + esc(m.repo.repoID) + '. +25 points.');
            loadGamebar();
          });
        } }
    ];
  }
  // Repo-owner side: an idea (offer or matched candidate) for your repo.
  function ideaMatchCard(card, item) {
    var v = item.view, repo = item.repo;
    card.innerHTML =
      (item.isOffer ? '<div class="for-line"><b>offered to you</b> by the ideator</div>'
                    : '<div class="for-line">matched with <b>' + esc(repo.repoID) + '</b></div>') +
      feedIdeaHTML(v);
    return [
      { cls: 'no', icon: '✕', label: item.isOffer ? 'decline' : 'pass',
        aria: (item.isOffer ? 'Decline' : 'Pass on') + ' idea ' + v.idea.title,
        run: function () { return decide(repo.repoID, v.idea.id, item.isOffer ? 'decline' : 'pass'); } },
      { cls: 'yes', icon: '✓', label: 'accept', aria: 'Accept idea ' + v.idea.title,
        run: function () {
          return decide(repo.repoID, v.idea.id, 'accept').then(function (res) {
            celebrate('<b>' + esc(v.idea.title) + '</b> · <b>' + esc(repo.repoID) + '</b><br>' +
              esc(v.idea.authorDisplay || v.idea.author) +
              ' files the GitHub issue next.', 'Accepted');
            return res;
          });
        } }
    ];
  }

  /* ── ideator matching: swipe through repos for ONE idea ── */
  function openMatch(idea) {
    show('match');
    $('match-title').textContent = 'Matches for “' + idea.title + '”';
    $('match-tldr').innerHTML = 'Loading TLDR…';
    $('match-stage').innerHTML = '<div class="empty">Scoring repos…</div>';
    api('GET', 'ideas/' + idea.id + '/matches').then(function (res) {
      $('match-tldr').innerHTML = '<b>TLDR</b><br>' + esc(res.tldr || idea.body.slice(0, 200));
      renderDeck($('match-stage'), res.matches.map(function (m) { return { kind: 'repo', idea: idea, m: m }; }),
        repoMatchCard,
        'No more matches for this idea.<br><button class="pill" data-goto="desk">Your desk</button>');
      return api('POST', 'ideas/' + idea.id + '/matches/seen').then(function () { loadDesk(); }).catch(function () {});
    }).catch(function (e) { showErr(e.message); });
  }

  /* ── repo-side feed: offers + swipe through public candidates ── */
  function decide(repoID, ideaID, decision) {
    return api('POST', 'repos/' + repoID + '/decide', { ideaID: ideaID, decision: decision }).then(function (res) {
      if (res && res.issueURL) {
        showOk('Accepted and settled. Issue: <a href="' + esc(res.issueURL) + '" target="_blank" rel="noopener">' + esc(res.issueURL) + '</a>');
      } else if (res && res.warning) {
        showOk(esc(res.warning));
      } else if (res && res.result === 'accepted') {
        showOk('Accepted. The ideator files the GitHub issue next.');
      }
      return res;
    });
  }
  function feedIdeaHTML(v) {
    var idea = v.idea;
    return '<h3>' + symChip(idea.symbol) + esc(idea.title) + '</h3>' + scorePill(v.score) +
      (idea.visibility === 'private' ? ' <span class="chip private">offered privately</span>' : '') +
      (idea.tldr ? '<p style="color:var(--muted);line-height:1.5;font-style:italic">' + esc(idea.tldr) + '</p>' : '') +
      '<div class="body-preview">' + esc(idea.body.length > 400 ? idea.body.slice(0, 400) + '…' : idea.body) + '</div>' +
      '<div class="meta">by ' + esc(idea.authorDisplay || idea.author) + '</div>' +
      '<div class="why">' + esc(v.reason || '') + (v.byLLM ? ' · scored by LLM' : ' · keyword match') + '</div>';
  }
  function openFeed(repo) {
    show('feed');
    $('feed-title').textContent = repo.repoID;
    $('feed-offers').innerHTML = '<div class="empty">Loading…</div>';
    $('feed-stage').innerHTML = '<div class="empty">Scoring ideas…</div>';
    api('GET', 'repos/' + repo.repoID + '/feed').then(function (res) {
      var offers = $('feed-offers'); offers.innerHTML = '';
      if (!res.offers.length) offers.innerHTML = '<div class="empty">No offers.</div>';
      res.offers.forEach(function (v) {
        var d = document.createElement('div'); d.className = 'card';
        d.innerHTML = feedIdeaHTML(v) +
          '<div class="row" style="margin-top:10px">' +
          '<button class="pill small primary" data-act="accept" aria-label="Accept idea ' + esc(v.idea.title) + '">Accept idea</button>' +
          '<button class="pill small danger" data-act="decline" aria-label="Decline idea ' + esc(v.idea.title) + '">Decline</button></div>';
        d.querySelector('[data-act=accept]').addEventListener('click', function () {
          decide(repo.repoID, v.idea.id, 'accept').then(function () {
            celebrate('<b>' + esc(v.idea.title) + '</b> · <b>' + esc(repo.repoID) + '</b><br>' +
              esc(v.idea.authorDisplay || v.idea.author) + ' files the GitHub issue next.', 'Accepted');
            openFeed(repo);
          }).catch(function (e) { showErr(e.message); });
        });
        d.querySelector('[data-act=decline]').addEventListener('click', function () {
          decide(repo.repoID, v.idea.id, 'decline').then(function () { openFeed(repo); }).catch(function (e) { showErr(e.message); });
        });
        offers.appendChild(d);
      });
      renderDeck($('feed-stage'), res.candidates.map(function (v) { return { kind: 'idea', repo: repo, view: v, isOffer: false }; }),
        ideaMatchCard,
        'No matched public ideas.');
    }).catch(function (e) { showErr(e.message); });
  }

  /* ── repos ── */
  function repoCard(repo, editable) {
    var d = document.createElement('div'); d.className = 'card';
    d.innerHTML =
      '<div class="row"><h4>' + esc(repo.repoID) + '</h4>' +
      '<span class="chip ' + (repo.acceptingIdeas ? 'on' : 'off') + '">' + (repo.acceptingIdeas ? 'accepting ideas' : 'not accepting') + '</span>' +
      (editable ? '<label class="switch"><input type="checkbox" aria-label="Accepting ideas"' + (repo.acceptingIdeas ? ' checked' : '') + '><span class="track"></span></label>' : '') +
      '</div>' +
      (repo.description ? '<div class="body-preview">' + esc(repo.description) + '</div>' : '') +
      '<div class="topics">' + (repo.topics || []).map(function (t) { return '<span class="t">' + esc(t) + '</span>'; }).join('') + '</div>' +
      (repo.appetite ? '<div class="meta">appetite: ' + esc(repo.appetite) + '</div>' : '') +
      '<div class="meta">hive: ' + esc(repo.hiveID) + ' · owner: ' + esc(repo.owner) + '</div>';
    if (editable) {
      d.querySelector('.switch input').addEventListener('change', function (ev) {
        api('PUT', 'repos/' + repo.repoID, { acceptingIdeas: ev.target.checked })
          .then(loadRepos).catch(function (e) { showErr(e.message); loadRepos(); });
      });
      var feedRow = document.createElement('div'); feedRow.className = 'row'; feedRow.style.marginTop = '10px';
      feedRow.innerHTML = '<button class="pill small primary">Review ideas</button>';
      feedRow.querySelector('button').addEventListener('click', function () { openFeed(repo); });
      d.appendChild(feedRow);
      var editRow = document.createElement('div'); editRow.className = 'row'; editRow.style.marginTop = '10px';
      editRow.innerHTML =
        '<input type="text" placeholder="topics (comma-separated)" aria-label="Topics" value="' + esc((repo.topics || []).join(', ')) + '" style="flex:1">' +
        '<input type="text" placeholder="appetite: topics this repo wants" aria-label="Appetite" value="' + esc(repo.appetite || '') + '" style="flex:2">' +
        '<button class="pill small">Save</button>';
      editRow.querySelector('button').addEventListener('click', function () {
        var topics = editRow.querySelectorAll('input')[0].value.split(',').map(function (t) { return t.trim(); }).filter(Boolean);
        var appetite = editRow.querySelectorAll('input')[1].value;
        api('PUT', 'repos/' + repo.repoID, { topics: topics, appetite: appetite })
          .then(loadRepos).catch(function (e) { showErr(e.message); });
      });
      d.appendChild(editRow);
    }
    return d;
  }
  function loadRepos() {
    api('GET', 'repos?scope=mine').then(function (repos) {
      var el = $('myrepos-list'); el.innerHTML = '';
      if (!repos.length) { el.innerHTML = '<div class="empty">No hive-managed repos owned by you (yet).</div>'; return; }
      repos.forEach(function (r) { el.appendChild(repoCard(r, true)); });
    }).catch(function (e) { showErr(e.message); });
    api('GET', 'repos').then(function (repos) {
      var el = $('repos-list'); el.innerHTML = '';
      if (!repos.length) { el.innerHTML = '<div class="empty">No repos accepting ideas yet.</div>'; return; }
      repos.forEach(function (r) { el.appendChild(repoCard(r, false)); });
    }).catch(function (e) { showErr(e.message); });
  }

  // Rotating logo tagline — crossfade between stacked spans (in-place text
  // swaps left paint remnants in Safari).
  (function () {
    var el = $('logo-tag');
    if (!el) return;
    var spans = el.querySelectorAll('span');
    if (spans.length < 2) return;
    var i = 0;
    setInterval(function () {
      spans[i].classList.remove('on');
      i = (i + 1) % spans.length;
      spans[i].classList.add('on');
    }, 10000);
  })();
})();
