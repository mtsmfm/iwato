(() => {
  'use strict';

  const $ = (id) => document.getElementById(id);
  // The UI's strings (web/i18n.js; how to add one: AGENTS.md).
  const { t, bind, bindAttribute } = window.IwatoI18n;
  const grid = $('terminal-grid');
  const cards = new Map();
  const state = { csrf: '', authorized: false, authenticating: false, fake: false, refreshing: null, disposed: false, selected: '' };
  const statusKeys = { 'not-created': 'status.notCreated', running: 'status.running', stopped: 'status.stopped', stopping: 'status.stopping', error: 'status.error', starting: 'status.starting' };
  const theme = {
    background: '#111419', foreground: '#d2dbe5', cursor: '#a1ddba', cursorAccent: '#111419',
    selectionBackground: '#4d75616b', black: '#29343c', red: '#f58b95', green: '#9bdab1',
    yellow: '#e6c28c', blue: '#8eb6e2', magenta: '#c6a3df', cyan: '#86c6cf', white: '#d2dbe5',
    brightBlack: '#748597', brightRed: '#ffabb3', brightGreen: '#b8f1c8', brightYellow: '#f9d7a3',
    brightBlue: '#b1d0f2', brightMagenta: '#e1bfee', brightCyan: '#abe3e8', brightWhite: '#f1f5fa'
  };
  // Iwato Term (@font-face in styles.css) is Iwato Mono (derived from
  // Moralerspace Neon HW 2.0.0, renamed per SIL OFL-1.1 Condition 3;
  // web/vendor/fonts: the Japanese and Nerd Font glyphs eza and starship
  // print) made 1.25em high, the terminal's row. The terminal measures its
  // cells with the font it opens with, so a terminal opened before the font
  // loads starts on the fallback and switches afterwards.
  const terminalFont = {
    fallback: '"Iwato Emoji", "Cascadia Code", "SFMono-Regular", Consolas, "Liberation Mono", monospace',
    // Iwato Mono lacks Claude Code's spinner symbols (⏺ ✻ ✶ ✳ ✢); naming a
    // font that has them spares Chrome a search through every system font.
    family: '"Iwato Emoji", "Iwato Term", "Cascadia Code", "SFMono-Regular", Consolas, "Liberation Mono", "Segoe UI Symbol", monospace',
    ready: false, loading: Promise.resolve()
  };
  // Debug options (/debug.js turns them on in debug builds only).
  const debugParams = new URLSearchParams(window.IwatoDebug === true ? location.search : '');
  const connection = navigator.connection;
  const skipWebfont = connection?.saveData === true || connection?.effectiveType === '2g' || connection?.effectiveType === 'slow-2g';
  function coversASCII(ur) {
    if (!ur) return true;
    for (const part of ur.split(',')) {
      const m = part.trim().match(/^U\+([0-9a-f?]+)(?:-([0-9a-f]+))?$/i);
      if (!m) continue;
      const a = parseInt(m[1].replace(/\?/g, '0'), 16);
      const b = m[2] ? parseInt(m[2], 16) : parseInt(m[1].replace(/\?/g, 'f'), 16);
      if (a <= 0x41 && 0x41 <= b) return true;
    }
    return false;
  }
  // Detach all CSS Bold @font-face rules for "Iwato Term" so bold text
  // synthesizes from Regular (exact cell width, no 3s font-display:block FOIT
  // or wider fallback shift) until Bold loads on demand via FontFace.
  function detachBoldFaces() {
    if (typeof FontFace !== 'function' || !document.styleSheets) return [];
    const detached = [];
    for (const sheet of document.styleSheets) {
      let rules;
      try { rules = sheet.cssRules; } catch (_) { continue; }
      const fromSheet = [];
      for (let i = rules.length - 1; i >= 0; i--) {
        const rule = rules[i];
        if (!rule || rule.type !== 5 || !rule.style) continue;
        const family = rule.style.getPropertyValue('font-family').trim().replace(/^['"]|['"]$/g, '');
        const weight = rule.style.getPropertyValue('font-weight').trim();
        if (family !== 'Iwato Term' || (weight !== '700' && weight !== 'bold')) continue;
        const src = rule.style.getPropertyValue('src').trim();
        if (!src) continue;
        const desc = { weight: '700', style: rule.style.getPropertyValue('font-style').trim() || 'normal' };
        const ascent = rule.style.getPropertyValue('ascent-override').trim();
        const descent = rule.style.getPropertyValue('descent-override').trim();
        const unicodeRange = rule.style.getPropertyValue('unicode-range').trim();
        if (ascent) desc.ascentOverride = ascent;
        if (descent) desc.descentOverride = descent;
        if (unicodeRange) desc.unicodeRange = unicodeRange;
        try { sheet.deleteRule(i); } catch (_) { continue; }
        fromSheet.push({ src, desc });
      }
      // Preserve CSS declaration order so jis1 stays after cjk2 when re-added.
      fromSheet.reverse();
      detached.push(...fromSheet);
    }
    return detached;
  }
  let boldFaceRules = [];
  let boldLoading = false;
  function loadBoldFont() {
    if (boldLoading || !boldFaceRules.length) return;
    boldLoading = true;
    const rules = boldFaceRules;
    terminalFont.loading.then(() => {
      if (!terminalFont.ready || state.disposed) return;
      // Load the ASCII base subset before registering ANY weight-700 face: once
      // any 700 face exists in "Iwato Term", CSS font matching stops
      // synthesizing bold from 400 and falls through to the next family for
      // uncovered ASCII, shifting columns. Non-base subsets register lazily
      // with display:swap after base loads (fixed-width cells prevent shift).
      const base = rules.find((r) => coversASCII(r.desc.unicodeRange));
      if (!base) return;
      try {
        new FontFace('Iwato Term', base.src, base.desc).load().then((loaded) => {
          if (state.disposed) return;
          document.fonts.add(loaded);
          for (const rule of rules) {
            if (rule === base) continue;
            try {
              document.fonts.add(new FontFace('Iwato Term', rule.src, { ...rule.desc, display: 'swap' }));
            } catch (_) { /* skip invalid subset */ }
          }
          for (const card of cards.values()) card.scheduleFit();
        }, () => { /* keep synthesized bold */ });
      } catch (_) { /* keep synthesized bold */ }
    });
  }
  function maybeLoadBold(terminal) {
    if (boldLoading || !boldFaceRules.length || !terminal?.styles) return;
    for (const st of terminal.styles.values()) {
      if (st && (st.flags & 1)) { loadBoldFont(); return; }
    }
  }
  // /?font=fallback keeps the fallback fonts (to compare rendering cost).
  // Skip the webfont on Data-Saver or 2G; Bold loads on demand when used.
  if (debugParams.get('font') !== 'fallback' && !skipWebfont && typeof document.fonts?.load === 'function') {
    boldFaceRules = detachBoldFaces();
    terminalFont.loading = document.fonts.load('12px "Iwato Term"')
      .then((faces) => { terminalFont.ready = Array.isArray(faces) && faces.length > 0; }, () => { /* not served: the fallback stays */ });
  }

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }
  // Terminal sessions per sandbox: "main" (shown as 1) and numbered ones.
  const maxTerms = 8;
  // What a program reports of itself (OSC 7501); a block says what it waits for.
  const termStates = ['idle', 'working', 'background', 'blocked', 'done', 'error'], termKinds = ['permission', 'question', 'auth'];
  const termNamePattern = /^[a-z0-9][a-z0-9-]{0,31}$/;
  // The shown terminal is remembered per sandbox (not a secret: sign-in
  // stays in the HttpOnly cookie, never in storage scripts can read).

  function savedTerm(sandbox) {
    try {
      const name = localStorage.getItem('iwato-term:' + sandbox);
      return name && termNamePattern.test(name) ? name : 'main';
    } catch (_) { return 'main'; }
  }
  function saveTerm(sandbox, name) {
    try { localStorage.setItem('iwato-term:' + sandbox, name); } catch (_) { /* storage unavailable */ }
  }
  // The editor and the terminal side by side (wide cards only), per
  // browser: on or off, and the editor's share of the width.
  const splitMinWidth = 900;
  const splitMinPane = 320;
  function savedSplit() {
    try {
      const saved = JSON.parse(localStorage.getItem('iwato-split') || '{}');
      const at = Number(saved.at);
      return { on: saved.on === true, at: at > 0 && at < 1 ? at : 0.5 };
    } catch (_) { return { on: false, at: 0.5 }; }
  }
  function saveSplit(split) {
    try { localStorage.setItem('iwato-split', JSON.stringify(split)); } catch (_) { /* storage unavailable */ }
  }
  // On a touch screen, focusing the terminal opens the on-screen keyboard.
  const touchScreen = () => matchMedia('(pointer: coarse)').matches;
  // Images pasted into a terminal (paste.go): the types and size taken.
  const pasteImageTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'];
  const maxPasteImage = 20 << 20;
  // A path as one shell word, with backslashes as a local terminal pastes a
  // dropped file (Claude Code takes those away again; quotes it would not).
  const shellWord = (path) => path.replace(/[^A-Za-z0-9_\/.,:@%+=\-\u0080-\uffff]/g, '\\$&');
  function button(className, label, action) {
    const node = element('button', 'button ' + className, label);
    node.type = 'button';
    node.addEventListener('click', action);
    return node;
  }
  // keepCode gives holder[key], a YAML editor (web/editor.js mount) made once
  // per owner, so a re-render puts the same one back (cursor and undo
  // stay). A new owner replaces it; no owner destroys it.
  function keepCode(holder, key, owner, options) {
    const old = holder[key];
    if (old && old.owner === owner) return old;
    old?.destroy();
    holder[key] = null;
    if (!owner) return null;
    const made = window.IwatoCode.mount(null, { language: 'yaml', ...options() });
    made.owner = owner;
    return (holder[key] = made);
  }
  // Confirmation in the page instead of a browser dialog. Resolves true only
  // for the confirm button; cancel, Esc, the backdrop, or asking again while
  // one is open answer false. The text is set as text, never as HTML.
  let pendingConfirm = null;
  let typingCard = null;
  // Where the keyboard was when the question came up; it goes back there
  // (making the page inert took it away), or to the terminal that had it
  // when that was a menu item that is gone now.
  let confirmReturn = null;
  function answerConfirm(value) {
    const done = pendingConfirm;
    if (!done) return;
    pendingConfirm = null;
    $('confirm-panel').hidden = true;
    $('app-shell').inert = false;
    const back = confirmReturn;
    confirmReturn = null;
    // Hiding the dialog leaves the focus on its button until the browser notices.
    if ($('confirm-panel').contains(document.activeElement)) document.activeElement.blur();
    if (back && back !== document.body && back.isConnected && back.checkVisibility?.() !== false) back.focus({ preventScroll: true });
    else typingCard?.restoreFocus();
    done(value);
  }
  function askConfirm(text, { ok = t('confirm.ok'), danger = false, details = null } = {}) {
    // One question at a time; the page behind is inert until it is answered.
    if (pendingConfirm) return Promise.resolve(false);
    $('confirm-text').textContent = text;
    $('confirm-details').replaceChildren(...(details ? [details] : []));
    $('confirm-details').hidden = !details;
    $('confirm-ok').textContent = ok;
    $('confirm-ok').className = 'button ' + (danger ? 'button-disconnect' : 'button-primary');
    confirmReturn = document.activeElement;
    $('confirm-panel').hidden = false;
    $('app-shell').inert = true;
    // Cancel has the focus, so a stray Enter does not approve.
    $('confirm-cancel').focus();
    return new Promise((resolve) => { pendingConfirm = resolve; });
  }
  // The add and allow dialogs narrow an endpoint: an access preset, or
  // methods and paths.
  const scopeMethods = ['*', 'GET', 'HEAD', 'OPTIONS', 'POST', 'PUT', 'PATCH', 'DELETE'];
  function methodSelect(method) {
    const select = element('select');
    for (const m of scopeMethods) { const o = element('option', '', m === '*' ? t('policy.method.all') : m); o.value = m; select.append(o); }
    select.value = method;
    select.setAttribute('aria-label', t('policy.method'));
    return select;
  }
  function addScopeRule(method = '*', path = '') {
    const row = element('div', 'approve-rule');
    const select = methodSelect(method);
    const input = element('input', 'text-input');
    input.type = 'text';
    input.placeholder = '/path/** ';
    input.value = path;
    input.setAttribute('aria-label', t('policy.path'));
    const remove = button('button-subtle button-icon', '×', () => row.remove());
    remove.setAttribute('aria-label', t('policy.removeRow'));
    // The path's segments, to click into "*" and "**" (as in the approve dialog).
    const segs = element('div', 'approve-segs');
    let original = path;
    const renderSegs = (focus = -1) => {
      const value = String(input.value || '').trim();
      segs.replaceChildren();
      (value.startsWith('/') ? value.split('/').slice(1) : []).forEach((seg, k) => {
        if (!seg) return;
        const b = button('approve-seg', '/' + seg, () => {
          input.value = window.IwatoApprove.toggleSegment(String(input.value || '').trim(), original, k);
          renderSegs(k);
        });
        b.className = 'approve-seg';
        b.dataset.wild = String(seg === '*' || seg === '**');
        b.setAttribute('aria-label', t('approve.segment', { segment: seg }));
        segs.append(b);
        if (k === focus) b.focus();
      });
    };
    input.addEventListener('input', () => { original = String(input.value || '').trim(); renderSegs(); });
    renderSegs();
    row.append(select, input, remove, segs);
    $('approve-rules').append(row);
    return row;
  }
  const scopeRadios = ['all', 'read', 'readwrite', 'full', 'rules'].map((v) => $('approve-scope-' + v));
  let scopeSeed = [];
  function scopeChoice() { return scopeRadios.find((r) => r.checked)?.value || 'all'; }
  function showScopeRules() {
    const rules = scopeChoice() === 'rules';
    $('approve-rules').hidden = !rules;
    $('approve-add-rule').hidden = !rules;
    $('policy-audit').disabled = scopeChoice() === 'all';
    if (rules && !$('approve-rules').children.length) {
      // The methods and paths the audit log already names are the
      // starting point.
      if (scopeSeed.length) for (const r of scopeSeed) addScopeRule(r.method, r.path);
      else addScopeRule();
    }
  }
  for (const radio of scopeRadios) radio.addEventListener('change', showScopeRules);
  $('approve-add-rule').addEventListener('click', () => addScopeRule().querySelector?.('input')?.focus?.());
  // The narrowing serves two dialogs (data-mode): add (an endpoint, with
  // the access presets and audit) and allow (methods and paths only).
  // policyFormFor keeps an add's input for a retry after an error, until
  // another dialog opens.
  let policyFormFor = '';
  function resetScope(mode, choice = 'all', seed = []) {
    $('approve-scope').dataset.mode = mode;
    scopeSeed = seed;
    $('approve-rules').textContent = '';
    for (const radio of scopeRadios) radio.checked = radio.value === choice;
    $('policy-audit').checked = false;
    showScopeRules();
  }
  function scopeRules() {
    return [...$('approve-rules').children].map((row) => ({ method: row.children[0].value, path: String(row.children[1].value || '').trim() })).filter((r) => r.path);
  }

  const approveLogic = window.IwatoApprove;
  const pathLabel = approveLogic.pathLabel;
  const accessLabel = (access) => ({ 'read-only': t('policy.access.read'), 'read-write': t('policy.access.readwrite'), full: t('policy.access.full') })[access];
  // An endpoint for a new rule (every program, ADR 0022), or (rule given)
  // for an existing one, which keeps its programs. Resolves to the edit to
  // post, or null. prefill starts a new rule from requests an endpoint
  // denied: its host, ports, and methods and paths.
  async function askPolicyAdd(text, key, rule, prefill) {
    const form = $('policy-form');
    if (policyFormFor !== key) {
      for (const id of ['policy-rule', 'policy-host', 'policy-ports']) $(id).value = '';
      resetScope('add');
      if (prefill) {
        $('policy-host').value = prefill.host;
        $('policy-ports').value = prefill.ports.join(', ');
        resetScope('add', prefill.scope || 'rules', prefill.rules);
      }
    }
    policyFormFor = key;
    renderPolicyHostRisk();
    form.dataset.mode = rule ? 'endpoint' : 'rule';
    if (rule) $('policy-rule').value = rule;
    $('policy-rule').readOnly = Boolean(rule);
    form.hidden = false;
    $('approve-scope').hidden = false;
    const ok = await askConfirm(text, { ok: t('policy.add.ok') });
    form.hidden = true;
    $('approve-scope').hidden = true;
    if (!ok) return null;
    const edit = { rule: String($('policy-rule').value || '').trim(), host: String($('policy-host').value || '').trim(),
      ports: String($('policy-ports').value || '').split(/[\s,]+/).filter(Boolean).map(Number).filter((n) => Number.isInteger(n) && n >= 0) };
    if (!rule) edit.anyBinary = true;
    const choice = scopeChoice();
    const access = { read: 'read-only', readwrite: 'read-write', full: 'full' }[choice];
    if (access) edit.access = access;
    if (choice === 'rules') edit.rules = scopeRules();
    if (choice !== 'all' && $('policy-audit').checked) edit.audit = true;
    return edit;
  }
  function resetPolicyForm() { policyFormFor = ''; }
  // A host that reaches the host's loopback, or Iwato's own port (which
  // the server refuses), warned as the approve dialog does.
  function renderPolicyHostRisk() {
    const host = String($('policy-host').value || '').trim();
    const ports = String($('policy-ports').value || '').split(/[\s,]+/).filter(Boolean).map(Number);
    const risk = approveLogic.risks({ endpoints: [{ host, ports }], listenPort: policyGuard.listenPort, gateways: policyGuard.gateways });
    const box = $('policy-host-risk');
    box.replaceChildren(element('p', 'approve-writes-title', t('approve.risks.title')), ...risk.lines.map((w) => element('p', 'approve-writes-line', w)));
    box.hidden = !host || !risk.lines.length;
  }
  for (const id of ['policy-host', 'policy-ports']) $(id).addEventListener('input', renderPolicyHostRisk);
  // Methods and paths for an inspected endpoint; null when cancelled.
  async function askAllow(text, seed = [], okLabel = t('policy.add.ok')) {
    policyFormFor = '';
    resetScope('allow', 'rules', seed);
    $('approve-scope').hidden = false;
    const ok = await askConfirm(text, { ok: okLabel });
    $('approve-scope').hidden = true;
    return ok ? scopeRules() : null;
  }
  $('confirm-ok').addEventListener('click', () => answerConfirm(true));
  $('confirm-cancel').addEventListener('click', () => answerConfirm(false));
  // Only a click that both starts and ends on the backdrop closes: a text
  // selection dragged out of the dialog ends there too.
  let confirmPressed = null;
  $('confirm-panel').addEventListener('pointerdown', (event) => { confirmPressed = event.target; });
  $('confirm-panel').addEventListener('click', (event) => {
    const backdrop = $('confirm-panel');
    if (event.target === backdrop && confirmPressed === backdrop) answerConfirm(false);
    confirmPressed = null;
  });
  function showNotice(title, message) {
    // A script's title replaces the default's key.
    $('notice-title').removeAttribute('data-i18n');
    $('notice-title').textContent = title;
    $('notice-text').textContent = message;
    $('notice').hidden = false;
  }
  function clearNotice() { $('notice').hidden = true; }
  // The server's state in the sidebar: a key of web/i18n.js.
  function serverStatus(key, kind) {
    bind($('server-label'), key);
    $('server-state').dataset.state = kind;
  }
  // One sandbox is shown at a time; the sidebar (a chip row on phones) switches.
  // Ctrl+Tab goes back through `recent`, the most recently shown first.
  let recent = [];
  function selectCard(card) {
    state.selected = card ? card.sandbox.name : '';
    if (card) recent = [state.selected, ...recent.filter((name) => name !== state.selected)];
    for (const other of cards.values()) {
      other.root.classList.remove('selected');
      other.nav.classList.remove('active');
      other.renderTermTabs();
      other.showTerminal();
    }
    if (!card) return;
    card.root.classList.add('selected');
    card.nav.classList.add('active');
    card.nav.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
    card.armAutoConnect();
    if (card.policyShown) card.policy.refresh();
  }
  // On phones the global actions sit behind the ≡ button.
  function closeMenu() {
    $('sidebar').classList.remove('menu-open');
    $('menu-button').setAttribute('aria-expanded', 'false');
    $('sidebar').classList.remove('list-open');
    $('nav-current').setAttribute('aria-expanded', 'false');
  }
  // On phones the bar has the shown terminal, and how many others wait for
  // the owner (a question, or an agent's proposal); a tap opens the list.
  function renderNavCurrent() {
    const card = cards.get(state.selected);
    const title = card && !card.termTabs.hidden ? card.termTitleOf(card.termName) || t('term.name', { name: card.termLabel(card.termName) }) : '';
    $('nav-current').dataset.state = title ? card.termStates.get(card.termName)?.state || '' : '';
    $('nav-current-title').textContent = title || card?.sandbox.name || 'Iwato';
    const agent = title ? card.termAgent(card.termName) : '';
    $('nav-current-agent').hidden = !agent;
    $('nav-current-agent').replaceChildren(...(agent ? [window.IwatoAgents.mark(agent)] : []));
    $('nav-current').disabled = !cards.size;
    $('nav-current-sandbox').textContent = title ? card.sandbox.name : '';
    let waiting = 0;
    for (const other of cards.values()) {
      for (const [name, item] of other.termStates) if (item.state === 'blocked' && (other !== card || name !== card.termName)) waiting += 1;
      if (other !== card) waiting += other.policy?.waitingAgent?.length || 0;
    }
    $('nav-waiting').hidden = !waiting;
    $('nav-waiting').textContent = t('nav.waiting', { count: waiting });
  }

  // Running sandboxes first; the rest below a separator; each group in the
  // owner's order (the list's, `state.order`). The nav is rebuilt only when
  // the order changes, so a focused entry keeps its focus.
  const navSeparator = element('div', 'nav-separator');
  navSeparator.setAttribute('role', 'separator');
  state.order = [];
  // A list read while a new order is being saved still has the old one.
  // One save at a time, so the last order is the one kept.
  let orderEdits = 0;
  let orderSending = null;
  let orderQueued = false;
  function saveOrder() {
    if (orderSending) { orderQueued = true; return; }
    orderSending = api('/api/sandboxes', { method: 'PUT', body: JSON.stringify({ names: state.order }) })
      .catch((error) => showNotice(t('notice.orderFailed'), error.message))
      .finally(() => {
        orderSending = null;
        orderEdits++;
        resetSandboxCache();
        if (orderQueued) { orderQueued = false; saveOrder(); }
      });
  }
  const ordered = () => {
    const at = new Map(state.order.map((name, i) => [name, i]));
    const rank = (card) => at.has(card.sandbox.name) ? at.get(card.sandbox.name) : Infinity;
    return [...cards.values()].sort((a, b) => rank(a) - rank(b));
  };
  const navGroup = (card) => card.sandbox.status === 'running';
  // The sidebar's order: running first.
  const navOrder = () => {
    const all = ordered();
    return [...all.filter(navGroup), ...all.filter((card) => !navGroup(card))];
  };
  // `group` (cards of one group, in their new order) takes the places its
  // cards had; the other group's stay where they were.
  function reorder(group) {
    const names = new Set(group.map((card) => card.sandbox.name));
    const queue = group.map((card) => card.sandbox.name);
    state.order = ordered().map((card) => names.has(card.sandbox.name) ? queue.shift() : card.sandbox.name);
    orderEdits++;
    resetSandboxCache();
    orderNav();
    saveOrder();
  }
  function orderNav() {
    if (!cards.size || navDrag?.moved) return;
    const all = ordered();
    const running = all.filter(navGroup);
    const rest = all.filter((card) => !navGroup(card));
    navSeparator.hidden = !running.length || !rest.length;
    [...running, ...rest].forEach((card, i) => { card.nav.title = i < 9 ? 'Ctrl+' + (i + 1) : ''; });
    const entries = (card) => [card.nav, card.termTabs];
    const order = [...running.flatMap(entries), navSeparator, ...rest.flatMap(entries)];
    const nav = $('sandbox-nav');
    if (nav.children.length === order.length && order.every((node, i) => nav.children[i] === node)) return;
    nav.replaceChildren(...order);
    cards.get(state.selected)?.nav.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }

  // Dragging an entry within its group reorders it: a mouse once it moves,
  // a finger or pen after a long press (a quick swipe still scrolls the
  // phone's chip row). Alt+↑/↓ moves the focused entry.
  let navDrag = null;
  {
    const nav = $('sandbox-nav');
    const cardOf = (node) => [...cards.values()].find((card) => card.nav === node);
    const horizontal = () => getComputedStyle(nav).flexDirection === 'row';
    const end = (keep) => {
      const drag = navDrag;
      navDrag = null;
      clearTimeout(drag.timer);
      drag.card.nav.classList.remove('dragging');
      nav.classList.remove('dragging');
      if (!drag.moved) return;
      // The click that ends the drag does not open the sandbox.
      const swallow = (event) => { event.preventDefault(); event.stopPropagation(); };
      // A touch's click can come a little later than its pointerup.
      nav.addEventListener('click', swallow, { capture: true, once: true });
      setTimeout(() => nav.removeEventListener('click', swallow, { capture: true }), 400);
      const group = [...nav.children].map(cardOf).filter((card) => card && navGroup(card) === navGroup(drag.card));
      if (keep && group.some((card, i) => card !== drag.start[i])) reorder(group);
      else orderNav();
    };
    const start = () => {
      navDrag.moved = true;
      navDrag.card.nav.classList.add('dragging');
      nav.classList.add('dragging');
      try { nav.setPointerCapture(navDrag.pointer); } catch (_) { /* pointer gone */ }
    };
    nav.addEventListener('pointerdown', (event) => {
      const node = event.target.closest('.nav-sandbox');
      const card = node && cardOf(node);
      // A press whose release was lost (the window lost focus) ends here.
      if (navDrag) end(false);
      if (!card || event.button !== 0) return;
      const group = ordered().filter((c) => navGroup(c) === navGroup(card));
      if (group.length < 2) return;
      navDrag = { card, start: group, pointer: event.pointerId, x: event.clientX, y: event.clientY, mouse: event.pointerType === 'mouse', moved: false };
      if (!navDrag.mouse) navDrag.timer = setTimeout(() => { if (navDrag && !navDrag.moved) start(); }, 400);
    });
    nav.addEventListener('pointermove', (event) => {
      if (!navDrag || event.pointerId !== navDrag.pointer) return;
      const far = Math.hypot(event.clientX - navDrag.x, event.clientY - navDrag.y) > (navDrag.mouse ? 5 : 8);
      if (!navDrag.moved) {
        if (!far) return;
        if (!navDrag.mouse) { end(false); return; }
        start();
      }
      const across = horizontal();
      const at = across ? event.clientX : event.clientY;
      const box = nav.getBoundingClientRect();
      const edge = at - (across ? box.left : box.top);
      const size = across ? box.width : box.height;
      if (edge < 24) nav[across ? 'scrollLeft' : 'scrollTop'] -= 12;
      else if (edge > size - 24) nav[across ? 'scrollLeft' : 'scrollTop'] += 12;
      const dragged = navDrag.card.nav;
      const others = [...nav.children].map(cardOf).filter((card) => card && card !== navDrag.card && navGroup(card) === navGroup(navDrag.card));
      if (!others.length) return;
      // An entry moves with its terminals, past the middle of another's.
      const before = others.find(({ nav: entry, termTabs }) => {
        const from = entry.getBoundingClientRect(), to = (termTabs.hidden ? entry : termTabs).getBoundingClientRect();
        return at < (across ? from.left + to.right : from.top + to.bottom) / 2;
      });
      const target = before ? before.nav : others[others.length - 1].termTabs.nextSibling;
      const { termTabs } = navDrag.card;
      if (target !== dragged && termTabs.nextSibling !== target) { nav.insertBefore(dragged, target); nav.insertBefore(termTabs, target); }
    });
    nav.addEventListener('pointerup', (event) => { if (navDrag && event.pointerId === navDrag.pointer) end(true); });
    nav.addEventListener('pointercancel', (event) => { if (navDrag && event.pointerId === navDrag.pointer) end(false); });
    nav.addEventListener('lostpointercapture', (event) => { if (navDrag?.moved && event.pointerId === navDrag.pointer) end(false); });
    window.addEventListener('blur', () => { if (navDrag) end(false); });
    // A long press would open the context menu, and the finger would scroll.
    nav.addEventListener('contextmenu', (event) => { if (navDrag) event.preventDefault(); });
    nav.addEventListener('touchmove', (event) => { if (navDrag?.moved) event.preventDefault(); }, { passive: false });
    nav.addEventListener('keydown', (event) => {
      if (!event.altKey || event.ctrlKey || event.metaKey || event.shiftKey || !['ArrowUp', 'ArrowDown'].includes(event.key)) return;
      const card = cardOf(event.target);
      if (!card) return;
      event.preventDefault();
      const group = ordered().filter((c) => navGroup(c) === navGroup(card));
      const from = group.indexOf(card);
      const to = from + (event.key === 'ArrowUp' ? -1 : 1);
      if (to < 0 || to >= group.length) return;
      group.splice(from, 1);
      group.splice(to, 0, card);
      reorder(group);
      card.nav.focus();
    });
  }

  // The badges count only the agent's proposals: OpenShell drafts one from
  // every blocked connection (source 'auto'), which stay listed in the policy
  // tab but would keep the badges lit.
  function agentPending(snapshot) {
    return (snapshot?.pending || []).filter((p) => p.source === 'agent').length;
  }

  // The page title (and an installed app's badge) count the agent's
  // proposals waiting for the owner, as the pushes do (notifier.go).
  const baseTitle = document.title || 'Iwato';
  function renderPendingTotal() {
    const total = [...cards.values()].reduce((sum, card) => sum + (card.policy?.waitingAgent?.length || 0), 0);
    const title = (total ? '(' + total + ') ' : '') + baseTitle;
    if (document.title !== title) document.title = title;
    if (total === renderPendingTotal.last) return;
    renderPendingTotal.last = total;
    if (typeof navigator !== 'undefined' && typeof navigator.setAppBadge === 'function') {
      (total ? navigator.setAppBadge(total) : navigator.clearAppBadge()).catch(() => {});
    }
  }

  function summary() {
    renderNavCurrent();
    orderNav();
    renderPendingTotal();
    $('connection-count').textContent = String([...cards.values()].filter((card) => card.connection === 'connected').length);
  }

  const validConflicts = (value) => Array.isArray(value) ? value.filter((c) => c && typeof c.rule === 'string').slice(0, 20).map((c) => ({
          rule: text(c.rule, 200), host: text(c.host, 253), ports: (Array.isArray(c.ports) ? c.ports : []).filter(Number.isInteger).slice(0, 16), mode: text(c.mode, 32),
          provider: text(c.provider, 64), label: text(c.label, 100), profile: text(c.profile, 128), binaries: (Array.isArray(c.binaries) ? c.binaries : []).filter((b) => typeof b === 'string').slice(0, 16).map((b) => b.slice(0, 512))
        })) : null;
  const validAmbiguities = (value) => Array.isArray(value) ? value.filter((a) => a && typeof a.rule === 'string').slice(0, 20).map(validAmbiguity) : null;

  // What the page did lately (shown, probes, sockets, slow requests), kept
  // at the page's clock and sent to Iwato's log (POST /api/page-log) once a
  // socket opens after a timeout or slowly: a slow reconnect after a phone
  // wakes is otherwise invisible from Iwato.
  const pageLog = { events: [], trouble: false };
  function logEvent(e, d = '') {
    pageLog.events.push({ t: Date.now(), e, d: String(d).slice(0, 200) });
    if (pageLog.events.length > 50) pageLog.events.shift();
  }
  function sendPageLog() {
    pageLog.trouble = false;
    const events = pageLog.events.splice(0);
    api('/api/page-log', { method: 'POST', body: JSON.stringify({ page: presence.page, sent: Date.now(), events }), timeoutMs: 8000 }).catch((error) => {
      if (error.status) return;
      pageLog.events = events.concat(pageLog.events).slice(-50);
      pageLog.trouble = true;
    });
  }

  // xhrFetch is fetch through XMLHttpRequest, which reports the upload's
  // progress (fetch does not): onProgress(bytes sent).
  function xhrFetch(path, { method, headers, body, signal }, onProgress) {
    return new Promise((resolve, reject) => {
      const xhr = new XMLHttpRequest();
      xhr.open(method, path);
      for (const [k, v] of Object.entries(headers)) xhr.setRequestHeader(k, v);
      xhr.responseType = 'blob';
      xhr.upload.onprogress = (e) => onProgress(e.loaded);
      xhr.onload = () => resolve(new Response(xhr.response, { status: xhr.status }));
      xhr.onerror = () => reject(new TypeError('network'));
      xhr.onabort = () => reject(new DOMException('aborted', 'AbortError'));
      signal.addEventListener('abort', () => xhr.abort());
      xhr.send(body);
    });
  }

  // options: fetch's, plus timeoutMs, onUploadProgress (xhrFetch) and etag (conditional GET).
  async function api(path, options = {}) {
    const { timeoutMs = 20000, onUploadProgress, etag, ...requestOptions } = options;
    const started = Date.now();
    const logged = path !== '/api/page-log';
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    options.signal?.addEventListener('abort', () => controller.abort());
    try {
      const headers = { Accept: 'application/json', ...options.headers };
      if (etag) headers['If-None-Match'] = etag;
      if (['POST', 'PUT', 'DELETE'].includes(options.method)) {
        if (!headers['Content-Type']) headers['Content-Type'] = 'application/json';
        if (path !== '/api/session') headers['X-CSRF-Token'] = state.csrf;
      }
      const response = await (onUploadProgress
        ? xhrFetch(path, { ...requestOptions, headers, signal: controller.signal }, onUploadProgress)
        : fetch(path, {
          ...requestOptions, headers, credentials: 'same-origin', cache: 'no-store',
          redirect: 'error', signal: controller.signal
        }));
      if (etag !== undefined && response.status === 304) {
        const took = Date.now() - started;
        if (logged && took > 2000) logEvent('fetch-slow', `${options.method || 'GET'} ${path.split('?')[0]} ${took}ms`);
        return { notModified: true, etag: response.headers?.get?.('ETag') || etag };
      }
      const data = await response.json().catch(() => ({}));
      if (!response.ok) {
        // Details the page can act on (credential conflicts: the rules named).
        const conflicts = validConflicts(data.conflicts);
        // Endpoints OpenShell would find ambiguous (the rules named), and
        // the pairs of the gateway's own refusal.
        const ambiguities = validAmbiguities(data.ambiguities);
        const gateway = validGatewayAmbiguities(data.gatewayAmbiguities);
        const message = typeof data.error === 'string'
          ? window.IwatoRefusals.message(data.code, data.params, { conflicts, ambiguities, gateway }, data.error.slice(0, 1000))
          : t('app.httpError', { status: response.status });
        const error = new Error(message);
        error.status = response.status;
        if (typeof data.code === 'string') error.code = data.code.slice(0, 64);
        if (conflicts) error.conflicts = conflicts;
        if (ambiguities) error.ambiguities = ambiguities;
        if (typeof data.raw === 'string') error.raw = data.raw.slice(0, 4000);
        // The editor's save: the file changed since it was opened.
        if (data.changed === true) error.changed = true;
        // The rules a recreate could not put back.
        if (Array.isArray(data.failed)) error.failed = carryFailures(data.failed);
        throw error;
      }
      const took = Date.now() - started;
      if (logged && took > 2000) logEvent('fetch-slow', `${options.method || 'GET'} ${path.split('?')[0]} ${took}ms`);
      if (etag !== undefined) return { notModified: false, data, etag: response.headers?.get?.('ETag') || '' };
      return data;
    } catch (error) {
      if (logged && !error.status) logEvent('fetch-fail', `${options.method || 'GET'} ${path.split('?')[0]} ${error.name} after ${Date.now() - started}ms`);
      if (error.name === 'AbortError') throw new Error(t('app.timeout'));
      if (error instanceof TypeError) throw new Error(t('app.unreachable'));
      throw error;
    } finally {
      clearTimeout(timer);
    }
  }

  // An ambiguity as the server describes it (policy_prediction.go AmbiguityView).
  const ambiguityProvider = (p) => p && typeof p.name === 'string' ? { name: text(p.name, 100), label: text(p.label, 100), profile: text(p.profile, 128) } : null;
  const ambiguityDiffs = (v) => (Array.isArray(v) ? v : []).filter((d) => d && typeof d.field === 'string').slice(0, 10).map((d) => ({ field: text(d.field, 64), value: text(d.value, 300), withValue: text(d.withValue, 300) }));
  function validAmbiguity(a) {
    const strings = (v, max, len) => (Array.isArray(v) ? v : []).filter((x) => typeof x === 'string').slice(0, max).map((x) => x.slice(0, len));
    const provider = ambiguityProvider;
    return {
      rule: text(a.rule, 200), endpoint: text(a.endpoint, 600), provider: provider(a.provider), with: text(a.with, 200), withEndpoint: text(a.withEndpoint, 600), withProvider: provider(a.withProvider),
      diffs: ambiguityDiffs(a.diffs), details: strings(a.details, 10, 600), raw: text(a.raw, 2000), host: text(a.host, 253), endpointPorts: (Array.isArray(a.endpointPorts) ? a.endpointPorts : []).filter(Number.isInteger).slice(0, 16),
      binaries: strings(a.binaries, 16, 512), audited: a.audited === true, fix: a.fix === 'enforce' ? 'enforce' : '', access: text(a.access, 20),
      allows: (Array.isArray(a.allows) ? a.allows : []).filter((r) => r && typeof r.path === 'string').slice(0, 32).map((r) => ({ method: text(r.method, 10), path: text(r.path, 512) }))
    };
  }

  // The pairs of the gateway's ambiguity refusal (policy_prediction.go
  // GatewayAmbiguity); null when there are none.
  function validGatewayAmbiguities(list) {
    if (!Array.isArray(list)) return null;
    return list.filter((a) => a && typeof a.rule === 'string').slice(0, 20).map((a) => ({
      rule: text(a.rule, 200), provider: ambiguityProvider(a.provider), with: text(a.with, 200), withProvider: ambiguityProvider(a.withProvider), endpoint: text(a.endpoint, 600), diffs: ambiguityDiffs(a.diffs)
    }));
  }

  // An error with the gateway's own words folded away under it.
  function errorContent(node, message, raw) {
    node.textContent = message;
    if (!raw || !message) return;
    const details = element('details', 'error-raw');
    details.append(element('summary', '', t('app.rawMessage')), element('pre', '', raw));
    node.append(details);
  }

  function invalidateSession() {
    state.authorized = false;
    state.csrf = '';
    resetSandboxCache();
    resetTermCache();
    terminalsRead = false;
    for (const card of cards.values()) {
      card.disconnect(t('card.authRequired'));
      card.policy.clear(t('app.authRequired'));
    }
    $('pair-button').hidden = true;
    $('log-button').hidden = true;
    $('volume-button').hidden = true;
    $('volume-panel').hidden = true;
    $('provider-button').hidden = true;
    $('provider-panel').hidden = true;
    $('settings-button').hidden = true;
    $('settings-panel').hidden = true;
    $('tailscale-offer').hidden = true;
    tailscaleOffered = false;
    $('create-button').hidden = true;
    $('refresh-button').hidden = false;
    closePair();
    $('login-panel').hidden = false;
    serverStatus('server.authRequired', 'error');
    showNotice(t('notice.auth.title'), t('notice.auth.text'));
  }

  async function authenticate(manualToken = null) {
    if (state.authenticating || state.disposed) return;
    state.authenticating = true;
    $('refresh-button').disabled = true;
    let launch = manualToken ? { token: manualToken, invalid: false }
      : window.IwatoLaunch ? window.IwatoLaunch.consume() : { token: null, invalid: false };
    try {
      if (launch.invalid) throw new Error(t('login.badLaunch'));
      // A browser signed in already keeps its session and leaves the
      // token Iwato opened it with unused.
      const signedIn = launch.token && !manualToken ? await api('/api/session').catch(() => null) : null;
      const session = signedIn || (launch.token
        ? await api('/api/session', { method: 'POST', body: JSON.stringify({ token: launch.token }) })
        : await api('/api/session'));
      if (typeof session.csrf !== 'string' || !session.csrf || session.csrf.length > 1024) {
        throw new Error(t('app.sessionInvalid'));
      }
      launch.token = null;
      state.csrf = session.csrf;
      state.authorized = true;
      $('login-panel').hidden = true;
      clearNotice();
      serverStatus('server.connected', 'ready');
      ownerTools();
      reportPresence(true);
      await refreshSandboxes({ force: true });
      refreshUsage();
    } catch (error) {
      state.authorized = false;
      $('refresh-button').hidden = false;
      if (error.status === 401 || error.status === 403) $('login-panel').hidden = false;
      serverStatus('server.checkAuth', 'error');
      showNotice(t('login.cannotOpen'), error.status === 401 || error.status === 403
        ? (error.code === 'launch_token_invalid' ? error.message : t('login.authRequired'))
        : error.message);
      bind($('empty-title'), 'empty.waiting.title');
      bind($('empty-text'), 'empty.waiting.text');
      grid.setAttribute('aria-busy', 'false');
    } finally {
      launch.token = null;
      launch = null;
      state.authenticating = false;
      $('refresh-button').disabled = false;
    }
  }

  // One startup check (checks.go) in the page's words: its name, detail
  // and hint are keys with params.
  const checkLevels = ['ok', 'info', 'warn', 'fail'];
  function checkView(c) {
    if (!c || typeof c !== 'object') return null;
    const key = (v) => typeof v === 'string' && /^[a-z0-9_]{1,40}$/.test(v) ? v : '';
    const params = {};
    if (c.params && typeof c.params === 'object') {
      for (const [k, v] of Object.entries(c.params)) if (typeof v === 'string' || typeof v === 'number') params[k] = String(v).slice(0, 500);
    }
    const name = key(c.name), detail = key(c.detail), hint = key(c.hint);
    return {
      level: checkLevels.includes(c.level) ? c.level : 'info',
      name: name ? t('checks.name.' + name, params) : '',
      detail: detail ? t('checks.detail.' + detail, params) : '',
      hint: hint ? t('checks.hint.' + hint, params) : ''
    };
  }

  // The preparation's step or failure: the page's words for its code
  // (images.state.<code>), else the server's.
  function imagesMessage(images) {
    const fallback = typeof images.message === 'string' ? images.message.slice(0, 500) : '';
    const code = typeof images.code === 'string' ? images.code : '';
    if (!/^[a-z0-9_]{1,64}$/.test(code) || !window.IwatoI18n.has('images.state.' + code)) return fallback;
    const p = images.params && typeof images.params === 'object' ? images.params : {};
    const detail = typeof p.detail === 'string' ? window.IwatoI18n.serverError(images.detailCode, images.detailParams, p.detail.slice(0, 1000)) : '';
    const version = typeof p.version === 'string' ? p.version.slice(0, 40) : '';
    const seconds = Number.isInteger(p.seconds) && p.seconds >= 0 ? t('images.seconds', { seconds: p.seconds }) : '';
    return t('images.state.' + code, { detail, version }) + seconds;
  }

  // Images are prepared by serve in the background; starting a sandbox
  // waits until they are ready. Before that, while the engine is unusable,
  // the banner shows its failed check (engine) and checks again on request.
  function renderImages(images, engine) {
    const down = checkView(engine);
    const phase = down ? 'engine' : images && typeof images.phase === 'string' ? images.phase : 'ready';
    const ready = phase === 'ready';
    const changed = state.imagesReady !== ready, prepared = ready && state.imagesReady === false;
    state.imagesReady = ready;
    $('images-banner').hidden = ready;
    $('images-banner').classList.toggle('banner-error', !!down);
    $('images-banner').classList.toggle('banner-note', !down);
    $('images-recheck').hidden = !down;
    $('images-log').hidden = !!down;
    const asks = !down && phase === 'failed' && images.detailCode === 'takeover_confirm';
    $('images-takeover').hidden = !asks;
    if (down) {
      $('images-title').textContent = t('checks.blocked', { name: down.name });
      $('images-text').textContent = [down.detail, down.hint, t('checks.waiting')].filter(Boolean).join('\n');
      $('images-retry').hidden = true;
    } else if (asks) {
      $('images-title').textContent = t('images.takeover.title');
      $('images-text').textContent = t('images.takeover.text');
      $('images-retry').hidden = true;
    } else if (!ready) {
      const message = imagesMessage(images);
      const log = typeof images.log === 'string' ? images.log.slice(0, 500) : '';
      $('images-title').textContent = phase === 'failed' ? t('images.failed') : t('images.preparing');
      $('images-text').textContent = message + (log ? t('images.log', { log }) : '') + (phase === 'failed' ? '' : t('images.wait'));
      $('images-retry').hidden = phase !== 'failed';
    }
    if (changed) for (const card of cards.values()) card.updateButtons();
    // Once prepared, list the running sessions again, now with those a
    // restart would update.
    if (prepared) for (const card of cards.values()) card.loadTerms();
  }

  // The log view follows Iwato's log (/api/log) while it is open.
  const logView = { next: -1, timer: 0, lines: [] };
  function openLog() {
    $('log-panel').hidden = false;
    $('log-text').focus?.();
    pollLog();
  }
  function closeLog() {
    $('log-panel').hidden = true;
    clearTimeout(logView.timer);
  }
  async function pollLog() {
    clearTimeout(logView.timer);
    if ($('log-panel').hidden || !state.authorized) return;
    try {
      const data = await api('/api/log' + (logView.next >= 0 ? '?after=' + logView.next : ''));
      const lines = Array.isArray(data.lines) ? data.lines.filter((l) => typeof l === 'string') : [];
      if (typeof data.next === 'number') logView.next = data.next;
      if (lines.length) {
        const pre = $('log-text');
        const atBottom = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
        logView.lines = logView.lines.concat(lines).slice(-2000);
        pre.textContent = logView.lines.join('\n');
        if (atBottom) pre.scrollTop = pre.scrollHeight;
      }
    } catch (error) {
      if (error.status === 401 || error.status === 403) { invalidateSession(); return; }
    }
    if (!$('log-panel').hidden) logView.timer = setTimeout(pollLog, 2000);
  }

  // The persisted paths' volumes (/api/volumes), kept ones included, by
  // sandbox. A leftover one can be removed; one in use cannot.
  const volumeView = { list: [] };
  async function loadVolumes() {
    const data = await api('/api/volumes');
    volumeView.list = (Array.isArray(data.volumes) ? data.volumes : []).filter((v) => v && typeof v.name === 'string').slice(0, 500).map((v) => ({
      name: text(v.name, 255), sandbox: text(v.sandbox, 64), path: text(v.path, 4096), usedBy: text(v.usedBy, 64), createdAt: text(v.createdAt, 64),
      size: Number.isFinite(v.size?.total) && Number.isFinite(v.size?.at) ? { total: v.size.total, at: v.size.at } : null
    }));
    return text(data.error, 500);
  }
  function openVolumes() {
    $('volume-panel').hidden = false;
    refreshVolumes();
  }
  async function refreshVolumes() {
    $('volume-status').textContent = t('nav.loading');
    try {
      const error = await loadVolumes();
      $('volume-status').textContent = error ? t('common.listFailed', { message: error }) : '';
      renderVolumes();
    } catch (error) {
      $('volume-status').textContent = t('common.listFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  function renderVolumes() {
    const groups = new Map();
    for (const v of volumeView.list) {
      if (!groups.has(v.sandbox)) groups.set(v.sandbox, []);
      groups.get(v.sandbox).push(v);
    }
    const nodes = [];
    for (const [sandbox, list] of groups) {
      const group = element('section', 'volume-group');
      const head = element('h3', 'volume-sandbox', sandbox || t('volumes.unknownSandbox'));
      if (sandbox && !cards.has(sandbox)) head.append(element('span', 'panel-meta', t('volumes.deleted')));
      group.append(head);
      for (const v of list) {
        const row = element('div', 'volume-row');
        const info = element('div', 'volume-info');
        const created = Date.parse(v.createdAt);
        info.append(element('span', 'volume-path' + (v.path ? '' : ' volume-unknown'), v.path || t('volumes.unknownPath')),
          element('span', 'panel-meta', v.name + (Number.isFinite(created) ? ' · ' + t('volumes.created', { time: window.IwatoI18n.date(created, { dateStyle: 'short', timeStyle: 'short' }) }) : '')));
        const size = element('span', 'volume-size', v.size ? (v.size.total / 1024 ** 3).toFixed(1) + ' GB' : '—');
        size.title = v.size ? t('res.home.measured', { when: window.IwatoResources.measured(v.size.at) }) : t('volumes.sizeUnknown');
        row.append(info, v.usedBy ? element('span', 'volume-used', t('volumes.usedBy', { sandbox: v.usedBy })) : button('button-disconnect', t('common.delete'), () => removeVolume(v)), size);
        group.append(row);
      }
      nodes.push(group);
    }
    if (!nodes.length) nodes.push(element('p', 'panel-meta', t('volumes.none')));
    $('volume-list').replaceChildren(...nodes);
  }
  async function removeVolume(v) {
    if (!state.authorized) return;
    const what = (v.sandbox || t('volumes.unknownSandbox')) + ' ' + (v.path || t('volumes.unknownPath'));
    if (!await askConfirm(t('volumes.delete.confirm', { name: v.name, what }), { ok: t('common.delete'), danger: true })) return;
    $('volume-status').textContent = t('delete.deleting');
    try {
      await api('/api/volumes/' + encodeURIComponent(v.name) + '/delete', { method: 'POST', body: '{}', timeoutMs: 70000 });
      await refreshVolumes();
    } catch (error) {
      $('volume-status').textContent = t('delete.failed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  // OpenShell's providers (/api/providers): the profiles Iwato offers and
  // the providers, never their values. Values are typed into password
  // inputs, sent once and cleared.
  const providerView = { profiles: [], list: [], error: '' };
  const providerNamePattern = /^[a-z][a-z0-9-]{0,62}$/;
  async function loadProviders() {
    const data = await api('/api/providers');
    // Iwato's profiles come in Japanese; the dictionary has other
    // languages (profile.<id>.*). Custom ones show as written.
    const localized = (p, field, value) => p.custom === true ? value : window.IwatoI18n.localized('profile.' + text(p.id, 128) + '.' + field, value);
    providerView.profiles = (Array.isArray(data.profiles) ? data.profiles : []).filter((p) => p && typeof p.id === 'string').slice(0, 80).map((p) => ({
      id: text(p.id, 128), label: localized(p, 'label', text(p.label, 100)), group: text(p.group, 64), note: localized(p, 'note', text(p.note, 500)), hint: localized(p, 'hint', text(p.hint, 500)), oauth: p.oauth === true, oauthFlow: text(p.oauthFlow, 32),
      custom: p.custom === true, hosts: (Array.isArray(p.credentialHosts) ? p.credentialHosts : []).filter((h) => typeof h === 'string').slice(0, 16).map((h) => h.slice(0, 260)),
      defaultName: typeof p.defaultName === 'string' && /^[a-z][a-z0-9-]{0,40}$/.test(p.defaultName) ? p.defaultName : '',
      credentials: p.oauth === true ? [] : (Array.isArray(p.credentials) ? p.credentials : []).filter((c) => c && typeof c.name === 'string').slice(0, 8).map((c) => ({ name: text(c.name, 64), label: localized(p, 'credential.' + text(c.name, 64), text(c.label, 100)) }))
    }));
    providerView.list = (Array.isArray(data.providers) ? data.providers : []).filter((p) => p && typeof p.name === 'string' && providerNamePattern.test(p.name)).slice(0, 200).map((p) => ({
      name: p.name, profile: text(p.profile, 128), createdAt: text(p.createdAt, 64),
      // kind: the profile the page groups it under (one with its own
      // profile, made before ADR 0022, under the built-in one: legacy).
      kind: p.mcp ? 'iwato-mcp' : text(p.legacy || p.profile, 128), legacy: Boolean(p.legacy), retired: p.retired === true,
      // A server connected by its URL: the URL, the command, its tools.
      mcp: p.mcp && typeof p.mcp === 'object' ? mcpServerView(p.mcp) : null,
      keys: (Array.isArray(p.keys) ? p.keys : []).filter((k) => typeof k === 'string').slice(0, 16).map((k) => k.slice(0, 64)),
      attached: (Array.isArray(p.attached) ? p.attached : []).filter((s) => typeof s === 'string').slice(0, 64).map((s) => s.slice(0, 64)),
      applying: (Array.isArray(p.applying) ? p.applying : []).filter((a) => a && typeof a.sandbox === 'string').slice(0, 64).map((a) => ({ sandbox: a.sandbox.slice(0, 64), attach: a.attach === true, state: text(a.state, 32), reason: text(a.reason, 200) })),
      refresh: p.refresh && typeof p.refresh === 'object' ? {
        status: text(p.refresh.status, 64), recovery: text(p.refresh.recovery, 64), failureCode: text(p.refresh.failureCode, 64), error: text(p.refresh.error, 300),
        expiresAt: text(p.refresh.expiresAt, 64), nextRefreshAt: text(p.refresh.nextRefreshAt, 64), lastRefreshAt: text(p.refresh.lastRefreshAt, 64)
      } : null
    }));
    providerView.error = text(data.error, 500);
    return providerView.error;
  }
  const textList = (list, max) => (Array.isArray(list) ? list : []).filter((x) => typeof x === 'string').slice(0, max).map((x) => x.slice(0, 128));
  function mcpServerView(m) {
    return { url: text(m.url, 2000), guide: text(m.guide, 2500), readTools: textList(m.readTools, 2000), otherTools: textList(m.otherTools, 2000), allowedTools: textList(m.allowedTools, 2000), allowedMethods: textList(m.allowedMethods, 200), toolsError: text(m.toolsError, 300), scope: text(m.scope, 2000) };
  }
  // The name the server gives a provider of the profile when the owner
  // leaves the field empty (providers_names.go): its default, or with the
  // first free -2, -3, … . Another client can take it meanwhile; the
  // server then picks the next and answers with the name.
  function providerDefaultName(profile) {
    const base = profile?.defaultName;
    if (!base) return '';
    const taken = new Set(providerView.list.map((p) => p.name));
    for (let i = 1; i <= 100; i++) {
      const name = i === 1 ? base : base + '-' + i;
      if (!taken.has(name)) return name;
    }
    return '';
  }
  function profileLabel(id) {
    const p = providerView.profiles.find((x) => x.id === id);
    return p ? p.label : id;
  }
  function openProviders() {
    $('provider-panel').hidden = false;
    refreshProviders();
  }
  async function refreshProviders() {
    $('provider-status').textContent = t('nav.loading');
    try {
      const error = await loadProviders();
      $('provider-status').textContent = error ? t('common.listFailed', { message: error }) : '';
      renderProviders();
      renderProviderForm();
    } catch (error) {
      $('provider-status').textContent = t('common.listFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  // One password input per credential of the profile; none is ever filled in.
  function valueInputs(profile, holder) {
    const inputs = {};
    holder.replaceChildren(...(profile ? profile.credentials : []).map((c) => {
      const input = element('input', 'text-input');
      input.type = 'password';
      input.autocomplete = 'off';
      input.setAttribute('autocomplete', 'new-password');
      input.setAttribute('spellcheck', 'false');
      input.placeholder = c.label;
      input.setAttribute('aria-label', c.label);
      inputs[c.name] = input;
      return input;
    }));
    return inputs;
  }
  function collectValues(inputs) {
    const values = {};
    for (const [name, input] of Object.entries(inputs)) values[name] = String(input.value || '').trim();
    return values;
  }
  function clearValues(inputs) { for (const input of Object.values(inputs)) input.value = ''; }
  let providerFormInputs = {};
  function renderProviderForm() {
    const select = $('provider-profile');
    const current = select.value;
    // Under the server's headings (agents, source control, model hubs,
    // clouds): consecutive profiles of a group share an optgroup.
    const options = [];
    let group = null;
    for (const p of providerView.profiles) {
      const option = element('option', '', p.label);
      option.value = p.id;
      if (!p.group) { group = null; options.push(option); continue; }
      if (!group || group.dataset.group !== p.group) {
        group = element('optgroup');
        group.dataset.group = p.group;
        group.label = window.IwatoI18n.has('providers.group.' + p.group) ? t('providers.group.' + p.group) : p.group;
        options.push(group);
      }
      group.append(option);
    }
    select.replaceChildren(...options);
    if (providerView.profiles.some((p) => p.id === current)) select.value = current;
    // Preselect GitHub (a value to paste, not an OAuth sign-in).
    else if (providerView.profiles.length) select.value = (providerView.profiles.find((p) => p.id === 'iwato-github') || providerView.profiles.find((p) => !p.oauth) || providerView.profiles[0]).id;
    const profile = providerView.profiles.find((p) => p.id === select.value);
    $('provider-note').textContent = profile ? profile.note : '';
    $('provider-hint').textContent = profile ? profile.hint : '';
    $('provider-hint').hidden = !profile?.hint;
    providerFormInputs = valueInputs(profile, $('provider-values'));
    const generated = providerDefaultName(profile);
    if (generated) window.IwatoI18n.bindAttribute($('provider-name'), 'placeholder', 'providers.name.generated', { name: generated });
    else window.IwatoI18n.bindAttribute($('provider-name'), 'placeholder', 'providers.name.placeholder');
    // An MCP server is named by its URL, and has no profile until it connects.
    $('provider-url').hidden = profile?.oauthFlow !== 'mcp';
    $('provider-profile-yaml').hidden = profile?.oauthFlow === 'mcp';
    // OAuth profiles take no value: Iwato asks the server (or xAI) for one.
    window.IwatoI18n.bind($('provider-submit'), profile?.oauth ? connectKey(profile) : 'providers.add');
    window.IwatoI18n.bind($('provider-profile-yaml'), profile?.custom ? 'providers.yaml.edit' : 'providers.yaml.view');
  }
  const connectKey = (profile) => 'providers.connect.' + (['xai', 'codex', 'claude'].includes(profile?.oauthFlow) ? profile.oauthFlow : 'mcp');
  // The sign-ins with a pasted code (/api/oauth/KIND, code_flow.go).
  const codeFlows = ['claude'];
  // The gateway's refresh of an OAuth provider, in words.
  const shortTime = (iso) => { const t = Date.parse(iso); return Number.isFinite(t) ? window.IwatoI18n.date(t, { dateStyle: 'short', timeStyle: 'short' }) : ''; };
  function needsReauthorization(r) {
    return !!r && (r.status === 'reauthorization_required' || r.recovery === 'reauthorize' || r.status === 'not_configured');
  }
  function refreshText(r) {
    if (!r) return '';
    const code = r.failureCode ? ' (' + r.failureCode + ')' : '';
    if (needsReauthorization(r)) return t('providers.refresh.reauthorize', { code });
    const at = (key, iso) => shortTime(iso) ? t(key, { time: shortTime(iso) }) : '';
    switch (r.status) {
      case 'refreshed': case 'configured': return t('providers.refresh.ok') + at('providers.refresh.expires', r.expiresAt) + at('providers.refresh.next', r.nextRefreshAt);
      case 'error': return t('providers.refresh.error', { code }) + at('providers.refresh.expires', r.expiresAt);
      case 'configuration_required': return t('providers.refresh.configuration', { code }) + at('providers.refresh.expires', r.expiresAt);
      case 'investigation_required': return t('providers.refresh.investigation', { code }) + at('providers.refresh.expires', r.expiresAt);
      default: return t('providers.refresh.state', { status: r.status || t('providers.refresh.unknown') }) + (r.error ? ' (' + r.error + ')' : '');
    }
  }
  // An attach or detach a running sandbox has not applied yet (OpenShell's
  // supervisor picks it up on its next poll), or could not apply.
  function applyNote(a, withSandbox) {
    const what = (withSandbox ? a.sandbox + ': ' : '') + t(a.attach ? 'providers.change.attach' : 'providers.change.detach');
    const failed = a.state === 'failed' || a.state === 'withheld';
    const note = element('span', 'panel-meta provider-applying', failed
      ? t('providers.apply.failed', { what, detail: a.state + (a.reason ? ', ' + a.reason : '') })
      : t('providers.apply.pending', { what }));
    note.dataset.state = failed ? 'failed' : 'pending';
    return note;
  }
  // A command to copy (the sandbox-side guide).
  function guideBox(intro, command) {
    const box = element('div', 'provider-guide');
    const code = element('code', 'provider-guide-command', command);
    const copy = button('button-subtle', t('common.copy'), () => {
      if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(command).then(() => { copy.textContent = t('common.copied'); }, () => {});
    });
    box.append(element('p', 'panel-meta', intro), code, copy);
    return box;
  }

  // A profile as YAML in OpenShell's format (/api/provider-profiles/ID):
  // Iwato's file as shipped, or a profile the gateway holds (imported with
  // OpenShell's CLI) rendered by Iwato. Read-only, with a copy button.
  let profileYAMLRequest = 0;
  const profileCode = {};
  function closeProfileYAML() {
    profileYAMLRequest++;
    keepCode(profileCode, 'code', null);
    $('provider-yaml').hidden = true;
    $('provider-yaml').replaceChildren();
  }
  async function showProfileYAML(id) {
    const box = $('provider-yaml');
    const seq = ++profileYAMLRequest;
    const head = element('div', 'log-head');
    const title = element('strong', 'provider-yaml-title', t('providers.yaml.title', { id }));
    const tools = element('div', 'provider-yaml-tools');
    const close = button('button-subtle', t('common.close'), () => closeProfileYAML());
    tools.append(close);
    head.append(title, tools);
    const status = element('p', 'panel-meta', t('nav.loading'));
    keepCode(profileCode, 'code', null);
    box.replaceChildren(head, status);
    box.hidden = false;
    if (typeof box.scrollIntoView === 'function') box.scrollIntoView({ block: 'nearest' });
    try {
      const data = await api('/api/provider-profiles/' + encodeURIComponent(id));
      if (seq !== profileYAMLRequest) return;
      const yaml = typeof data.yaml === 'string' ? data.yaml.slice(0, 200000) : '';
      const source = ['iwato', 'custom'].includes(data.source) ? data.source : 'gateway';
      const tag = element('span', 'tag-source', t('providers.yaml.source.' + source));
      tag.dataset.source = source;
      title.append(tag);
      const view = keepCode(profileCode, 'code', {}, () => ({ value: yaml, readOnly: true, label: t('presets.files.yamlLabel', { file: id }), className: 'provider-yaml-view' }));
      const copy = button('button-subtle', t('common.copy'), () => {
        if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(yaml).then(() => { copy.textContent = t('common.copied'); }, () => { copy.textContent = t('common.copyFailed'); });
      });
      tools.replaceChildren(copy, close);
      box.replaceChildren(head, view.dom);
      view.refresh();
    } catch (error) {
      if (seq !== profileYAMLRequest) return;
      status.textContent = t('providers.yaml.failed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }

  // A profile in a YAML editor, in the YAML box: save checks it on
  // the server (Iwato's and OpenShell's checks) and shows the refusal here.
  function openYAMLEditor({ title, note, yaml, save, extra = [] }) {
    profileYAMLRequest++;
    const box = $('provider-yaml');
    const head = element('div', 'log-head');
    const tools = element('div', 'provider-yaml-tools');
    tools.append(button('button-subtle', t('common.close'), () => closeProfileYAML()));
    head.append(element('strong', 'provider-yaml-title', title), tools);
    const area = keepCode(profileCode, 'code', {}, () => ({ value: yaml, label: title, className: 'provider-yaml-editor' }));
    const status = element('p', 'panel-meta provider-yaml-status');
    status.setAttribute('role', 'status');
    const submit = button('button-primary provider-yaml-save', t('common.save'), async () => {
      if (!state.authorized) return;
      submit.disabled = true;
      status.textContent = t('providers.saving');
      try {
        await save(String(area.value || ''));
        closeProfileYAML();
      } catch (error) {
        status.textContent = t('providers.saveFailed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        submit.disabled = false;
      }
    });
    const actions = element('div', 'login-form');
    actions.append(submit, ...extra);
    box.replaceChildren(head, element('p', 'panel-meta', note), area.dom, actions, status);
    box.hidden = false;
    area.refresh();
    if (typeof box.scrollIntoView === 'function') box.scrollIntoView({ block: 'nearest' });
  }
  // Custom profiles (providers_custom.go): a whole profile as YAML, kept as
  // <config folder>/profiles/ID.yaml.
  const customProfileTemplate = () => [
    '# ' + t('providers.custom.template.comment'),
    'id: my-api',
    'display_name: My API',
    'description: ' + t('providers.custom.template.description'),
    'category: other',
    'credentials:',
    '  - name: api_key',
    '    description: ' + t('providers.custom.template.credential'),
    '    env_vars: [MY_API_KEY]',
    '    required: true',
    '    auth_style: bearer',
    '    header_name: authorization',
    'endpoints:',
    '  - host: api.example.com',
    '    port: 443',
    '    protocol: rest',
    '    access: read-only',
    '    enforcement: enforce',
    'binaries:',
    '  - /usr/bin/curl',
    ''
  ].join('\n');
  async function saveCustomProfile(yaml) {
    const result = await api('/api/provider-profiles', { method: 'POST', body: JSON.stringify({ yaml }), timeoutMs: 70000 });
    const id = typeof result?.id === 'string' ? result.id.slice(0, 128) : '';
    await refreshProviders();
    if (id && providerView.profiles.some((x) => x.id === id)) { $('provider-profile').value = id; renderProviderForm(); }
    $('provider-form-status').textContent = t('providers.custom.saved', { id }) + (result?.file ? ' (' + text(result.file, 300) + ')' : '');
  }
  function addCustomProfile() {
    openYAMLEditor({
      title: t('providers.custom.addTitle'),
      note: t('providers.custom.addNote'),
      yaml: customProfileTemplate(), save: saveCustomProfile
    });
  }
  async function editCustomProfile(id) {
    try {
      const data = await api('/api/provider-profiles/' + encodeURIComponent(id));
      const remove = button('button-disconnect provider-custom-delete', t('providers.custom.delete'), async () => {
        if (!state.authorized) return;
        if (!await askConfirm(t('providers.custom.delete.confirm', { id }), { ok: t('common.delete'), danger: true })) return;
        try {
          await api('/api/provider-profiles/' + encodeURIComponent(id) + '/delete', { method: 'POST', body: '{}' });
          closeProfileYAML();
          await refreshProviders();
          $('provider-form-status').textContent = t('providers.custom.deleted', { id });
        } catch (error) {
          $('provider-form-status').textContent = t('delete.failed', { message: error.message });
          if (error.status === 401 || error.status === 403) invalidateSession();
        }
      });
      openYAMLEditor({
        title: t('providers.yaml.title', { id }),
        note: t('providers.custom.idNote'),
        yaml: typeof data.yaml === 'string' ? data.yaml.slice(0, 200000) : '', save: saveCustomProfile, extra: [remove]
      });
    } catch (error) {
      $('provider-form-status').textContent = t('providers.yaml.failed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }

  // Connecting an MCP server by its URL (/api/oauth/mcp): the scopes, then
  // the authorization in the server's page, which comes back to Iwato's
  // own 127.0.0.1 listener or, from another device, as a pasted URL. The
  // page never sees a token; it polls the flow's state.
  const oauthFlow = { id: '', timer: 0, device: '', code: '', poll: 0 };
  // An MCP server's tools: in the list, their counts and a dialog where the
  // owner chooses them (a policy proposal cannot name an MCP tool).
  // mcpAllowNotes: the last save's result by provider, and openFolds the
  // list's open folds, kept as the list is drawn again.
  const mcpAllowNotes = {};
  const openFolds = new Set();
  function fold(key, summary, ...body) {
    const box = element('details', 'provider-fold');
    box.open = openFolds.has(key);
    box.addEventListener('toggle', () => { if (box.open) openFolds.add(key); else openFolds.delete(key); });
    box.append(element('summary', '', summary), ...body);
    return box;
  }
  function mcpToolsBox(m, provider) {
    const box = element('div', 'provider-mcp-tools');
    if (m.scope) box.append(element('p', 'panel-meta', t('providers.mcp.scope', { scope: m.scope })));
    if (m.toolsError) {
      box.append(element('p', 'panel-meta provider-warning', t('providers.mcp.toolsError', { error: m.toolsError })));
      // The row still offers the dialog: it takes methods without tools.
      if (!provider) return box;
    }
    const total = m.readTools.length + m.otherTools.length;
    const counts = element('p', 'panel-meta', t('providers.mcp.toolsSummary', { allowed: m.allowedTools.length, total }));
    if (!provider) {
      box.append(counts, element('p', 'panel-meta', t('providers.mcp.toolsWhere')));
      return box;
    }
    const allow = element('div', 'provider-mcp-allow');
    allow.append(counts);
    if (m.allowedMethods.length) allow.append(element('p', 'panel-meta provider-mcp-methods', t('providers.mcp.methodsSummary', { methods: m.allowedMethods.join(', ') })));
    const note = element('p', 'panel-meta provider-mcp-allow-note', mcpAllowNotes[provider] || '');
    note.hidden = !mcpAllowNotes[provider];
    // Without tools, the dialog still takes methods.
    const open = button('button-subtle', t('providers.mcp.allowOpen'), async () => {
      const choice = await chooseMCPTools(m, provider);
      if (!choice || !state.authorized) return;
      open.disabled = true;
      note.hidden = false;
      note.textContent = t('providers.mcp.allowSaving', { name: provider });
      allowMCPTools(provider, choice);
    });
    allow.append(open, note);
    box.append(allow);
    return box;
  }
  // The tools in a dialog, read ones and the rest, those allowed checked,
  // and the methods beyond the core, one per line. The choice ({tools,
  // methods}), or null when cancelled.
  async function chooseMCPTools(m, provider) {
    const body = element('div', 'provider-mcp-dialog');
    body.append(element('p', 'panel-meta', t('providers.mcp.allowTitle')));
    const inputs = [];
    for (const [head, names] of [[t('providers.mcp.readGroup'), m.readTools], [t('providers.mcp.otherGroup'), m.otherTools]]) {
      if (!names.length) continue;
      const list = element('div', 'provider-mcp-tool-list');
      for (const name of names) {
        const label = element('label', 'provider-scope');
        const input = element('input', '');
        input.type = 'checkbox';
        input.value = name;
        input.checked = m.allowedTools.includes(name);
        // OpenShell's strict_tool_names: the rule cannot name it.
        input.disabled = !/^[A-Za-z0-9_.-]{1,128}$/.test(name);
        label.append(input, element('span', '', name));
        list.append(label);
        inputs.push(input);
      }
      body.append(element('p', 'provider-mcp-tool-head', head), list);
    }
    const methods = element('textarea', 'text-input provider-mcp-methods-input');
    methods.rows = 3;
    methods.value = m.allowedMethods.join('\n');
    methods.placeholder = 'events/list';
    methods.setAttribute('aria-label', t('providers.mcp.methodsHead'));
    methods.setAttribute('autocapitalize', 'off');
    methods.setAttribute('spellcheck', 'false');
    body.append(element('p', 'provider-mcp-tool-head', t('providers.mcp.methodsHead')), element('p', 'panel-meta', t('providers.mcp.methodsNote')), methods);
    if (!await askConfirm(t('providers.mcp.toolsTitle', { name: provider }), { ok: t('providers.mcp.allowSave'), details: body })) return null;
    return { tools: inputs.filter((x) => x.checked).map((x) => x.value), methods: String(methods.value || '').split(/\s+/).filter(Boolean) };
  }
  const mcpHost = (url) => { try { return new URL(url).host; } catch { return url; } };
  function oauthBox(title) {
    const box = $('provider-oauth');
    box.hidden = false;
    const close = button('button-subtle', t('common.close'), () => endOAuth());
    const head = element('div', 'log-head');
    head.append(element('strong', '', title), close);
    box.replaceChildren(head);
    if (typeof box.scrollIntoView === 'function') box.scrollIntoView({ block: 'nearest' });
    return box;
  }
  function endOAuth() {
    if (oauthFlow.timer) clearTimeout(oauthFlow.timer);
    const id = oauthFlow.id;
    const base = '/api/oauth/' + (oauthFlow.device || oauthFlow.code || 'mcp');
    oauthFlow.id = ''; oauthFlow.timer = 0;
    $('provider-oauth').hidden = true;
    $('provider-oauth').replaceChildren();
    if (id && oauthFlow.waiting) api(base + '/flows/' + encodeURIComponent(id) + '/cancel', { method: 'POST', body: '{}' }).catch(() => {});
    oauthFlow.waiting = false;
    oauthFlow.device = '';
    oauthFlow.code = '';
  }
  async function beginOAuth(name, reconnect, url) {
    if (!state.authorized) return;
    endOAuth();
    const title = reconnect ? t('providers.oauth.reconnectTitle', { name }) : name ? t('providers.connect.mcpNamed', { name }) : t('providers.connect.mcp');
    let box = oauthBox(title);
    const status = element('p', 'panel-meta', t('providers.oauth.mcp.loading', { server: mcpHost(url) }));
    status.setAttribute('role', 'status');
    box.append(status);
    let data;
    try {
      data = await api('/api/oauth/mcp?url=' + encodeURIComponent(url), { timeoutMs: 40000 });
    } catch (error) {
      status.textContent = t('providers.oauth.startFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
      return;
    }
    const scopes = (Array.isArray(data.scopes) ? data.scopes : []).filter((x) => x && typeof x.name === 'string').slice(0, 200).map((x) => ({ name: text(x.name, 128), checked: x.default === true }));
    box = oauthBox(title);
    const form = element('form', 'stack-form provider-oauth-form');
    const list = element('div', 'provider-scopes');
    const inputs = scopes.map((x) => {
      const label = element('label', 'provider-scope');
      const input = element('input', '');
      input.type = 'checkbox';
      input.checked = x.checked;
      input.value = x.name;
      // The refresh needs offline_access.
      if (x.name === 'offline_access') input.disabled = true;
      label.append(input, element('span', '', x.name));
      list.append(label);
      return input;
    });
    const extra = element('input', 'text-input');
    extra.type = 'text';
    extra.placeholder = t('providers.oauth.extraScopes.placeholder');
    extra.setAttribute('aria-label', t('providers.oauth.extraScopes'));
    extra.setAttribute('autocapitalize', 'off');
    extra.setAttribute('spellcheck', 'false');
    const go = element('button', 'button button-primary', t('providers.oauth.request'));
    go.type = 'submit';
    const actions = element('div', 'login-form');
    actions.append(go);
    const status2 = element('p', 'panel-meta', '');
    status2.setAttribute('role', 'status');
    form.append(list, extra, actions, status2);
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      const chosen = inputs.filter((i) => i.checked).map((i) => i.value).concat(String(extra.value || '').split(/\s+/).filter(Boolean));
      go.disabled = true;
      status2.textContent = t('providers.oauth.registering');
      try {
        const flow = await api('/api/oauth/mcp/start', { method: 'POST', body: JSON.stringify({ name, scopes: chosen, reconnect, url }), timeoutMs: 60000 });
        oauthFlow.id = text(flow.id, 64);
        renderFlow(flow, title);
      } catch (error) {
        status2.textContent = t('providers.oauth.startFailed', { message: error.message });
        go.disabled = false;
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
    });
    box.append(form);
  }
  // A flow's message from the server, in the page's language when coded.
  // A terminal's close reason: "code=CODE TEXT" (closeReason in server.go)
  // shows the page's own text for CODE, as TEXT may be cut.
  const closeReasonText = (reason) => {
    const m = /^code=([a-z0-9_]{1,64}) ([\s\S]*)$/.exec(reason || '');
    return m ? window.IwatoI18n.serverError(m[1], null, m[2]) : reason || '';
  };
  const flowMessage = (flow) => window.IwatoI18n.serverError(flow.messageCode, flow.messageParams, text(flow.message, 300));
  // Only the server's https page (or the fake's own) is offered to open.
  function authorizeLink(url) {
    url = text(url, 8192);
    return /^https:\/\/[^\s]+$/.test(url) || (url.startsWith(location.origin + '/fake/mcp/') && !/\s/.test(url)) ? url : '';
  }
  // pollFlow asks for the flow again every 1.5 s while it waits or
  // exchanges, and redraws only when its status changes: a redraw would
  // clear what the owner is pasting.
  function pollFlow(base, status, message, render) {
    if (oauthFlow.timer) clearTimeout(oauthFlow.timer);
    oauthFlow.timer = 0;
    // A redraw while an answer is on its way ends that poll.
    const id = oauthFlow.id, poll = ++oauthFlow.poll;
    if (status !== 'waiting' && status !== 'exchanging') return;
    const tick = async () => {
      if (oauthFlow.id !== id || oauthFlow.poll !== poll) return;
      oauthFlow.timer = 0;
      try {
        const next = await api(base + encodeURIComponent(id));
        if (oauthFlow.id !== id || oauthFlow.poll !== poll) return;
        if (text(next.status, 32) === status) oauthFlow.timer = setTimeout(tick, 1500);
        else render(next);
      } catch (error) {
        message.textContent = t('providers.oauth.stateFailed', { message: error.message });
      }
    };
    oauthFlow.timer = setTimeout(tick, 1500);
  }
  function renderFlow(flow, title) {
    if (!oauthFlow.id || flow.id !== oauthFlow.id) return;
    const status = text(flow.status, 32);
    // A provider named by Iwato: the name is known once it is created.
    const named = typeof flow.name === 'string' && providerNamePattern.test(flow.name) ? flow.name : '';
    if (named && !flow.reconnect) title = t('providers.connect.mcpNamed', { name: named });
    oauthFlow.waiting = status === 'waiting';
    const box = oauthBox(title);
    const message = element('p', 'panel-meta provider-oauth-status', '');
    message.setAttribute('role', 'status');
    if (status === 'waiting') {
      const url = authorizeLink(flow.authorizeURL);
      const redirect = text(flow.redirectURI, 100);
      message.textContent = t('providers.oauth.mcp.waiting');
      const open = element('a', 'button button-primary provider-authorize', t('providers.oauth.mcp.open'));
      linkAnchor(open, url);
      const copy = button('button-subtle', t('providers.oauth.copyURL'), () => { if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(url).then(() => { copy.textContent = t('common.copied'); }, () => {}); });
      const links = element('div', 'login-form');
      links.append(open, copy);
      const paste = element('form', 'login-form provider-paste');
      const input = element('input', 'text-input');
      input.type = 'url';
      input.placeholder = redirect + '?code=…';
      input.setAttribute('aria-label', t('providers.oauth.redirect'));
      input.setAttribute('autocapitalize', 'off');
      input.setAttribute('spellcheck', 'false');
      const send = element('button', 'button button-subtle', t('providers.oauth.send'));
      send.type = 'submit';
      paste.append(input, send);
      paste.addEventListener('submit', async (event) => {
        event.preventDefault();
        const value = String(input.value || '').trim();
        input.value = '';
        if (!value) return;
        try {
          renderFlow(await api('/api/oauth/mcp/flows/' + encodeURIComponent(oauthFlow.id) + '/callback', { method: 'POST', body: JSON.stringify({ url: value }) }), title);
        } catch (error) {
          pasteStatus.textContent = t('providers.oauth.pasteFailed', { message: error.message });
        }
      });
      const pasteStatus = element('p', 'panel-meta', '');
      pasteStatus.setAttribute('role', 'status');
      const cancel = button('button-subtle', t('providers.oauth.cancel'), () => endOAuth());
      box.append(message, links, element('p', 'panel-meta', t('providers.oauth.pasteNote', { redirect })), paste, pasteStatus, cancel);
    } else if (status === 'exchanging') {
      message.textContent = t('providers.oauth.exchanging');
      box.append(message);
    } else if (status === 'done') {
      message.textContent = flowMessage(flow) + (flow.refresh ? refreshText({ status: text(flow.refresh.status, 64), recovery: text(flow.refresh.recovery, 64), failureCode: text(flow.refresh.failureCode, 64), expiresAt: text(flow.refresh.expiresAt, 64), nextRefreshAt: text(flow.refresh.nextRefreshAt, 64) }) : '');
      box.append(message);
      if (flow.warning) box.append(element('p', 'panel-meta provider-warning', window.IwatoI18n.serverError(flow.warningCode, flow.warningParams, text(flow.warning, 500))));
      if (flow.server && typeof flow.server === 'object') box.append(mcpToolsBox(mcpServerView(flow.server)));
      box.append(guideBox(t('providers.oauth.guideAfter'), text(flow.guide, 2500)));
      refreshProviders();
    } else {
      message.textContent = flowMessage(flow) || t('providers.oauth.ended');
      box.append(message);
    }
    pollFlow('/api/oauth/mcp/flows/', status, message, (next) => renderFlow(next, title));
  }
  // Signing in by device code (/api/oauth/xai for Grok Build,
  // /api/oauth/codex for Codex): Iwato asks the service for a device code;
  // the owner opens its page (on this or any device), enters or confirms
  // the code and approves, while Iwato polls. The page shows the code and
  // polls the flow's state, never a token.
  async function beginDevice(kind, name, reconnect) {
    if (!state.authorized) return;
    endOAuth();
    const title = reconnect ? t('providers.oauth.reconnectTitle', { name }) : name ? t('providers.connect.' + kind + 'Named', { name }) : t('providers.connect.' + kind);
    const box = oauthBox(title);
    const status = element('p', 'panel-meta', t('providers.oauth.' + kind + '.loading'));
    status.setAttribute('role', 'status');
    box.append(status);
    try {
      const flow = await api('/api/oauth/' + kind + '/start', { method: 'POST', body: JSON.stringify({ name, reconnect }), timeoutMs: 60000 });
      oauthFlow.id = text(flow.id, 64);
      oauthFlow.device = kind;
      renderDeviceFlow(kind, flow, title);
    } catch (error) {
      status.textContent = t('providers.oauth.startFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  // Only the service's https page (or the fake's own) is offered to open.
  function verificationLink(kind, url) {
    url = text(url, 2048);
    return /^https:\/\/[^\s]+$/.test(url) || (url.startsWith(location.origin + '/fake/' + kind + '/') && !/\s/.test(url)) ? url : '';
  }
  function renderDeviceFlow(kind, flow, title) {
    if (!oauthFlow.id || flow.id !== oauthFlow.id) return;
    const status = text(flow.status, 32);
    const named = typeof flow.name === 'string' && providerNamePattern.test(flow.name) ? flow.name : '';
    if (named && !flow.reconnect) title = t('providers.connect.' + kind + 'Named', { name: named });
    oauthFlow.waiting = status === 'waiting';
    const box = oauthBox(title);
    const message = element('p', 'panel-meta provider-oauth-status', '');
    message.setAttribute('role', 'status');
    if (status === 'waiting') {
      const code = /^[A-Za-z0-9-]{1,32}$/.test(String(flow.userCode || '')) ? flow.userCode : '';
      const url = verificationLink(kind, flow.verificationURIComplete) || verificationLink(kind, flow.verificationURI);
      message.textContent = t('providers.oauth.' + kind + '.waiting');
      const shown = element('p', 'provider-user-code', code);
      shown.setAttribute('aria-label', t('providers.oauth.xai.code'));
      const open = element('a', 'button button-primary provider-authorize', t('providers.oauth.' + kind + '.open'));
      linkAnchor(open, url);
      const copy = button('button-subtle', t('providers.oauth.xai.copyCode'), () => { if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(code).then(() => { copy.textContent = t('common.copied'); }, () => {}); });
      const links = element('div', 'login-form');
      links.append(open, copy);
      const where = verificationLink(kind, flow.verificationURI);
      const cancel = button('button-subtle', t('providers.oauth.cancel'), () => endOAuth());
      box.append(message, shown, links, element('p', 'panel-meta', (where ? t('providers.oauth.xai.where', { url: where }) : '') + t('providers.oauth.xai.expires', { time: shortTime(text(flow.expiresAt, 64)) || t('providers.oauth.xai.soon') })), cancel);
    } else if (status === 'exchanging') {
      message.textContent = t('providers.oauth.exchanging');
      box.append(message);
    } else if (status === 'done') {
      message.textContent = flowMessage(flow) + (flow.refresh ? refreshText({ status: text(flow.refresh.status, 64), recovery: text(flow.refresh.recovery, 64), failureCode: text(flow.refresh.failureCode, 64), expiresAt: text(flow.refresh.expiresAt, 64), nextRefreshAt: text(flow.refresh.nextRefreshAt, 64) }) : '');
      box.append(message);
      if (flow.warning) box.append(element('p', 'panel-meta provider-warning', window.IwatoI18n.serverError(flow.warningCode, flow.warningParams, text(flow.warning, 500))));
      const hint = providerView.profiles.find((p) => p.oauthFlow === kind)?.hint;
      if (hint) box.append(element('p', 'panel-meta', hint));
      refreshProviders();
    } else {
      message.textContent = flowMessage(flow) || t('providers.oauth.ended');
      box.append(message);
    }
    if (oauthFlow.timer) clearTimeout(oauthFlow.timer);
    oauthFlow.timer = 0;
    if (status === 'waiting' || status === 'exchanging') {
      const id = oauthFlow.id;
      oauthFlow.timer = setTimeout(async () => {
        oauthFlow.timer = 0;
        if (oauthFlow.id !== id) return;
        try {
          renderDeviceFlow(kind, await api('/api/oauth/' + kind + '/flows/' + encodeURIComponent(id)), title);
        } catch (error) {
          message.textContent = t('providers.oauth.stateFailed', { message: error.message });
        }
      }, 2000);
    }
  }
  // Signing in with an agent's own client (/api/oauth/KIND): the service's
  // page shows a code to paste here; Claude's first link instead comes
  // back to Iwato's loopback listener (the PC). The page polls the flow,
  // never a token.
  async function beginCode(kind, name, reconnect) {
    if (!state.authorized) return;
    endOAuth();
    const title = reconnect ? t('providers.oauth.reconnectTitle', { name }) : name ? t('providers.connect.' + kind + 'Named', { name }) : t('providers.connect.' + kind);
    const box = oauthBox(title);
    const status = element('p', 'panel-meta', t('providers.oauth.' + kind + '.loading'));
    status.setAttribute('role', 'status');
    box.append(status);
    try {
      const flow = await api('/api/oauth/' + kind + '/start', { method: 'POST', body: JSON.stringify({ name, reconnect }), timeoutMs: 60000 });
      oauthFlow.id = text(flow.id, 64);
      oauthFlow.code = kind;
      renderCodeFlow(kind, flow, title);
    } catch (error) {
      status.textContent = t('providers.oauth.startFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  // Only the services' https pages (or the fake's own) are offered to open.
  function codeLink(kind, url) {
    url = text(url, 4096);
    return /^https:\/\/[^\s]+$/.test(url) || (url.startsWith(location.origin + '/fake/' + kind + '/') && !/\s/.test(url)) ? url : '';
  }
  function renderCodeFlow(kind, flow, title) {
    if (!oauthFlow.id || flow.id !== oauthFlow.id) return;
    const status = text(flow.status, 32);
    const named = typeof flow.name === 'string' && providerNamePattern.test(flow.name) ? flow.name : '';
    if (named && !flow.reconnect) title = t('providers.connect.' + kind + 'Named', { name: named });
    oauthFlow.waiting = status === 'waiting';
    const box = oauthBox(title);
    const message = element('p', 'panel-meta provider-oauth-status', '');
    message.setAttribute('role', 'status');
    const link = (url, key, cls) => {
      const a = element('a', 'button ' + cls + ' provider-authorize', t(key));
      linkAnchor(a, url);
      return a;
    };
    if (status === 'waiting') {
      message.textContent = t('providers.oauth.' + kind + '.waiting');
      const links = element('div', 'login-form');
      if (kind === 'claude') links.append(link(codeLink(kind, flow.loopbackURL), 'providers.oauth.claude.open', 'button-primary'), link(codeLink(kind, flow.manualURL), 'providers.oauth.claude.openManual', 'button-subtle'));
      else links.append(link(codeLink(kind, flow.manualURL), 'providers.oauth.' + kind + '.open', 'button-primary'));
      const paste = element('form', 'login-form provider-paste');
      const input = element('input', 'text-input');
      input.type = 'text';
      input.placeholder = t('providers.oauth.' + kind + '.codePlaceholder');
      input.setAttribute('aria-label', t('providers.oauth.' + kind + '.code'));
      input.setAttribute('autocapitalize', 'off');
      input.setAttribute('autocomplete', 'off');
      input.setAttribute('spellcheck', 'false');
      const send = element('button', 'button button-subtle', t('providers.oauth.send'));
      send.type = 'submit';
      paste.append(input, send);
      const pasteStatus = element('p', 'panel-meta', '');
      pasteStatus.setAttribute('role', 'status');
      paste.addEventListener('submit', async (event) => {
        event.preventDefault();
        const value = String(input.value || '').trim();
        input.value = '';
        if (!value) return;
        try {
          renderCodeFlow(kind, await api('/api/oauth/' + kind + '/flows/' + encodeURIComponent(oauthFlow.id) + '/code', { method: 'POST', body: JSON.stringify({ code: value }) }), title);
        } catch (error) {
          pasteStatus.textContent = t('providers.oauth.pasteFailed', { message: error.message });
        }
      });
      const cancel = button('button-subtle', t('providers.oauth.cancel'), () => endOAuth());
      box.append(message, links);
      if (kind === 'claude') box.append(element('p', 'panel-meta', t('providers.oauth.claude.pasteNote')));
      box.append(paste, pasteStatus, cancel);
    } else if (status === 'exchanging') {
      message.textContent = t('providers.oauth.exchanging');
      box.append(message);
    } else if (status === 'done') {
      message.textContent = flowMessage(flow) + (flow.refresh ? refreshText({ status: text(flow.refresh.status, 64), recovery: text(flow.refresh.recovery, 64), failureCode: text(flow.refresh.failureCode, 64), expiresAt: text(flow.refresh.expiresAt, 64), nextRefreshAt: text(flow.refresh.nextRefreshAt, 64) }) : '');
      box.append(message);
      if (flow.warning) box.append(element('p', 'panel-meta provider-warning', window.IwatoI18n.serverError(flow.warningCode, flow.warningParams, text(flow.warning, 500))));
      const hint = providerView.profiles.find((p) => p.oauthFlow === kind)?.hint;
      if (hint) box.append(element('p', 'panel-meta', hint));
      refreshProviders();
    } else {
      message.textContent = flowMessage(flow) || t('providers.oauth.ended');
      box.append(message);
    }
    pollFlow('/api/oauth/' + kind + '/flows/', status, message, (next) => renderCodeFlow(kind, next, title));
  }
  function renderProviders() {
    const nodes = [];
    for (const profile of providerView.profiles.concat([{ id: '', label: t('providers.other') }])) {
      const list = providerView.list.filter((p) => profile.id ? p.kind === profile.id : !providerView.profiles.some((x) => x.id === p.kind));
      if (!list.length) continue;
      const group = element('section', 'volume-group');
      const head = element('h3', 'volume-sandbox', profile.label);
      group.append(head);
      for (const p of list) {
        // An MCP server's row is long: its buttons go under it.
        const row = element('div', 'volume-row provider-row' + (p.mcp ? ' provider-row-stacked' : ''));
        const info = element('div', 'volume-info');
        info.append(element('span', 'volume-path', p.name),
          element('span', 'panel-meta', (profile.id ? '' : p.profile + ' · ') + (p.keys.join(', ') || t('providers.noValues')) + ' · ' + (p.attached.length ? t('providers.attachedTo', { sandboxes: p.attached.join(', ') }) : t('providers.attachedNone'))));
        if (p.legacy) info.append(element('span', 'panel-meta provider-access-summary', t('providers.legacy')));
        if (p.retired) info.append(element('span', 'panel-meta provider-retired', t('providers.retired')));
        for (const a of p.applying) info.append(applyNote(a, true));
        if (p.mcp) info.append(element('span', 'panel-meta provider-mcp-url', p.mcp.url), mcpToolsBox(p.mcp, p.name));
        if (profile.oauth) {
          const r = element('span', 'panel-meta provider-refresh', refreshText(p.refresh));
          r.dataset.reauthorize = String(needsReauthorization(p.refresh));
          info.append(r);
        }
        const actions = element('div', 'provider-actions');
        if (profile.oauth) {
          if (!needsReauthorization(p.refresh)) actions.append(button('button-subtle', t('providers.rotate'), () => rotateProvider(p)));
          actions.append(button(needsReauthorization(p.refresh) ? 'button-primary' : 'button-subtle', t('nav.reconnect'), () => profile.oauthFlow === 'xai' || profile.oauthFlow === 'codex' ? beginDevice(profile.oauthFlow, p.name, true) : codeFlows.includes(profile.oauthFlow) ? beginCode(profile.oauthFlow, p.name, true) : beginOAuth(p.name, true, p.mcp?.url)));
        }
        const edit = element('form', 'login-form provider-edit');
        edit.hidden = true;
        const known = providerView.profiles.find((x) => x.id === p.kind);
        const inputs = valueInputs(known, edit);
        const save = element('button', 'button button-primary', t('common.save'));
        save.type = 'submit';
        edit.append(save);
        edit.addEventListener('submit', (event) => { event.preventDefault(); updateProvider(p, inputs, edit); });
        if (known && !known.oauth && !p.legacy) actions.append(button('button-subtle', t('providers.changeValue'), () => { edit.hidden = !edit.hidden; if (edit.hidden) clearValues(inputs); }));
        const remove = button('button-disconnect', t('common.delete'), () => deleteProvider(p));
        remove.disabled = p.attached.length > 0;
        if (remove.disabled) remove.title = t('providers.detachFirst');
        actions.append(remove);
        actions.append(button('button-subtle provider-yaml-button', t('providers.yaml.view'), () => showProfileYAML(p.profile)));
        row.append(info, actions);
        group.append(row, edit);
        if (p.mcp) group.append(fold('guide:' + p.name, t('providers.guideSummary'), guideBox(t('providers.guide'), p.mcp.guide)));
      }
      // What the proxy cannot narrow: the credential itself has to.
      if (window.IwatoI18n.has('providers.limit.' + profile.id)) group.append(element('p', 'panel-meta provider-limit', t('providers.limit.' + profile.id)));
      nodes.push(group);
    }
    if (!nodes.length) nodes.push(element('p', 'panel-meta', t('providers.none')));
    $('provider-list').replaceChildren(...nodes);
  }
  async function createProvider() {
    if (!state.authorized) return;
    const name = String($('provider-name').value || '').trim();
    // Empty: the server names it (providers_names.go).
    if (name && !providerNamePattern.test(name)) { $('provider-form-status').textContent = t('error.name_invalid', { max: 63 }); return; }
    const oauthProfile = providerView.profiles.find((p) => p.id === $('provider-profile').value);
    if (oauthProfile?.oauth) {
      if (name && providerView.list.some((p) => p.name === name)) { $('provider-form-status').textContent = t('providers.exists', { name }); return; }
      $('provider-form-status').textContent = '';
      $('provider-name').value = '';
      if (oauthProfile.oauthFlow === 'xai' || oauthProfile.oauthFlow === 'codex') beginDevice(oauthProfile.oauthFlow, name, false);
      else if (codeFlows.includes(oauthProfile.oauthFlow)) beginCode(oauthProfile.oauthFlow, name, false);
      else {
        const url = String($('provider-url').value || '').trim();
        if (!/^https:\/\/\S+$/.test(url)) { $('provider-form-status').textContent = t('error.mcp_url_invalid'); return; }
        $('provider-url').value = '';
        beginOAuth(name, false, url);
      }
      return;
    }
    const values = collectValues(providerFormInputs);
    clearValues(providerFormInputs);
    if (Object.values(values).some((v) => !v)) { $('provider-form-status').textContent = t('providers.valueMissing'); return; }
    $('provider-submit').disabled = true;
    $('provider-form-status').textContent = t('providers.adding');
    try {
      const result = await api('/api/providers', { method: 'POST', body: JSON.stringify({ name, profile: $('provider-profile').value, values }) });
      const created = typeof result?.name === 'string' && providerNamePattern.test(result.name) ? result.name : name;
      $('provider-name').value = '';
      $('provider-form-status').textContent = created ? t('providers.addedNamed', { name: created }) : t('policy.added');
      await refreshProviders();
    } catch (error) {
      $('provider-form-status').textContent = t('providers.addFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    } finally {
      $('provider-submit').disabled = false;
    }
  }
  async function updateProvider(p, inputs, form) {
    if (!state.authorized) return;
    const values = collectValues(inputs);
    clearValues(inputs);
    if (Object.values(values).some((v) => !v)) { $('provider-status').textContent = t('providers.valueMissing'); return; }
    $('provider-status').textContent = t('providers.changing');
    try {
      await api('/api/providers/' + encodeURIComponent(p.name) + '/update', { method: 'POST', body: JSON.stringify({ values }) });
      form.hidden = true;
      $('provider-status').textContent = t('providers.valueChanged', { name: p.name }) + (p.attached.length ? t('providers.valueChanged.running') : '');
    } catch (error) {
      $('provider-status').textContent = t('providers.changeFailed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  async function allowMCPTools(name, choice) {
    if (!state.authorized) return;
    try {
      const data = await api('/api/providers/' + encodeURIComponent(name) + '/tools', { method: 'POST', body: JSON.stringify(choice), timeoutMs: 90000 });
      const sandboxes = textList(data?.sandboxes, 64);
      mcpAllowNotes[name] = sandboxes.length ? t('providers.mcp.allowApplied', { name, sandboxes: sandboxes.join(', ') }) : t('providers.mcp.allowSaved', { name });
    } catch (error) {
      mcpAllowNotes[name] = t('providers.mcp.allowFailed', { name, message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
    await refreshProviders();
  }
  // The gateway refreshes now: checks the grant (and the server's rotation).
  async function rotateProvider(p) {
    if (!state.authorized) return;
    $('provider-status').textContent = t('providers.rotating', { name: p.name });
    try {
      await api('/api/providers/' + encodeURIComponent(p.name) + '/rotate', { method: 'POST', body: '{}', timeoutMs: 60000 });
      await refreshProviders();
      $('provider-status').textContent = t('providers.rotated', { name: p.name });
    } catch (error) {
      await refreshProviders();
      $('provider-status').textContent = t('providers.rotateFailed', { name: p.name, message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  async function deleteProvider(p) {
    if (!state.authorized) return;
    if (!await askConfirm(t('providers.delete.confirm', { name: p.name, profile: profileLabel(p.kind) }), { ok: t('common.delete'), danger: true })) return;
    $('provider-status').textContent = t('delete.deleting');
    try {
      await api('/api/providers/' + encodeURIComponent(p.name) + '/delete', { method: 'POST', body: '{}' });
      await refreshProviders();
    } catch (error) {
      $('provider-status').textContent = t('delete.failed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  // The create form's picker: per profile at most one provider (they set
  // the same variables), so a select each; one per MCP server.
  function renderCreateProviders() {
    const holder = $('create-providers');
    const groups = providerView.profiles.flatMap((profile) => {
      const list = providerView.list.filter((p) => p.kind === profile.id);
      return profile.id === 'iwato-mcp' ? list.map((p) => ({ profile, list: [p] })) : [{ profile, list }];
    }).filter((g) => g.list.length);
    holder.hidden = !groups.length;
    holder.replaceChildren(...(groups.length ? [element('p', 'panel-meta', t('create.providers'))] : []), ...groups.map(({ profile, list }) => {
      const label = element('label', 'create-provider');
      const select = element('select', 'text-input');
      select.dataset.profile = profile.id;
      select.setAttribute('aria-label', profile.label);
      const none = element('option', '', t('providers.none.option'));
      none.value = '';
      select.append(none, ...list.map((p) => { const o = element('option', '', p.name); o.value = p.name; return o; }));
      label.append(element('span', '', profile.label), select);
      return label;
    }));
  }
  // Network presets (presets.go): rule sets for the policy, Iwato's and
  // the owner's (YAML files in a folder next to iwato.json). The create
  // form puts them into the first policy; the policy tab into a sandbox's
  // later.
  let presetView = { presets: [], errors: [], folder: '' };
  // A new owner's preset starts from this.
  const presetTemplate = () => [
    'id: my-preset',
    'label: ' + t('presets.template.label'),
    'note: ' + t('presets.template.note'),
    'network_policies:',
    '  allow_example_com_443:',
    '    endpoints:',
    '      - { host: example.com, port: 443, protocol: rest, enforcement: enforce, access: read-only }',
    '    binaries: ["/**"]',
    ''].join('\n');
  const builtinText = (p, field, value) => p.source === 'user' ? value : window.IwatoI18n.localized('preset.' + text(p.id, 60) + '.' + field, value);
  // A sandbox's preset as the server names it ({id, label}).
  const presetName = (p) => p.id.startsWith('user:') ? p.label : window.IwatoI18n.localized('preset.' + p.id + '.label', p.label);
  async function loadPresets() {
    const data = await api('/api/presets');
    const list = (value, max) => Array.isArray(value) ? value.slice(0, max) : [];
    presetView = {
      presets: list(data?.presets, 100).filter((p) => p && typeof p.id === 'string' && p.id).map((p) => ({
        // Iwato's presets come in Japanese; the dictionary has other languages.
        id: text(p.id, 60), label: builtinText(p, 'label', text(p.label, 200)), note: builtinText(p, 'note', text(p.note, 2000)), source: p.source === 'user' ? 'user' : 'builtin', file: text(p.file, 200),
        hosts: list(p.hosts, 60).filter((h) => typeof h === 'string').map((h) => text(h, 253)),
        default: p.default === true,
        requires: list(p.requires, 20).filter((id) => typeof id === 'string').map((id) => text(id, 60)),
        allows: list(p.allows, 100).filter((a) => a && typeof a.target === 'string').map((a) => ({
          target: text(a.target, 300),
          rules: list(a.rules, 40).filter(Boolean).map((r) => ({ methods: list(r.methods, 12).map((m) => text(m, 16)), paths: list(r.paths, 40).map((x) => text(x, 300)) }))
        })),
        params: list(p.params, 4).filter((x) => x && typeof x.name === 'string').map((x) => ({ name: text(x.name, 20), label: text(x.label, 200), placeholder: text(x.placeholder, 100) }))
      })),
      errors: list(data?.errors, 50).filter((e) => e && typeof e.file === 'string').map((e) => ({ file: text(e.file, 300), error: text(e.error, 1000), code: e.code, params: e.params })),
      folder: text(data?.folder, 1000)
    };
  }
  // A preset's parameter inputs (one text box each).
  function presetParamInputs(preset) {
    return preset.params.map((x) => {
      const input = element('input', 'text-input preset-param');
      input.type = 'text';
      input.autocomplete = 'off';
      input.spellcheck = false;
      input.setAttribute('autocapitalize', 'off');
      input.maxLength = 200;
      input.placeholder = x.placeholder || x.label;
      input.setAttribute('aria-label', preset.label + ': ' + x.label);
      input.dataset.param = x.name;
      return input;
    });
  }
  // The preset with the values of its inputs: an ID, or {id, params}.
  function presetRef(preset, inputs) {
    if (!preset.params.length) return preset.id;
    const params = {};
    for (const input of inputs) params[input.dataset.param] = String(input.value || '').trim();
    return { id: preset.id, params };
  }
  // One line per preset; 「詳細」 opens the note and what its rules allow.
  function presetDetails(preset) {
    const box = element('div', 'create-preset-details');
    box.hidden = true;
    if (preset.note) box.append(element('p', 'panel-meta', preset.note));
    for (const a of preset.allows) {
      const row = element('div', 'preset-allow');
      row.append(element('div', 'preset-allow-target', a.target));
      for (const r of a.rules) row.append(element('div', 'preset-allow-rule', r.methods.join(' ') + ' ' + r.paths.join(' ')));
      box.append(row);
    }
    return box;
  }
  function renderCreatePresets() {
    const holder = $('create-presets');
    const list = presetView.presets;
    holder.hidden = !list.length;
    holder.choices = [];
    // A preset comes with what it requires, and goes with what it requires.
    const follow = (preset, on) => {
      for (const c of holder.choices) {
        if (c.box.checked === on || !(on ? preset.requires.includes(c.preset.id) : c.preset.requires.includes(preset.id))) continue;
        c.box.checked = on;
        follow(c.preset, on);
      }
    };
    const rows = list.map((preset) => {
      const row = element('div', 'create-preset');
      const line = element('div', 'create-preset-line');
      const label = element('label', 'create-preset-label');
      const box = document.createElement('input');
      box.type = 'checkbox';
      box.dataset.preset = preset.id;
      box.checked = preset.default;
      box.addEventListener('change', () => follow(preset, box.checked));
      label.append(box, element('span', '', preset.label + (preset.source === 'user' ? t('presets.mine') : '')));
      const details = presetDetails(preset);
      const more = button('button-subtle create-preset-more', t('create.presetDetails'), () => {
        details.hidden = !details.hidden;
        more.setAttribute('aria-expanded', String(!details.hidden));
      });
      more.setAttribute('aria-expanded', 'false');
      more.setAttribute('aria-label', preset.label + ': ' + t('create.presetDetails'));
      line.append(label, more);
      const inputs = presetParamInputs(preset);
      row.append(line, ...inputs, details);
      holder.choices.push({ box, preset, ref: () => presetRef(preset, inputs) });
      return row;
    });
    holder.replaceChildren(...(list.length ? [element('p', 'panel-meta', t('create.presets'))] : []), ...rows);
    for (const c of holder.choices) if (c.box.checked) follow(c.preset, true);
  }
  function createPresetChoice() {
    return ($('create-presets').choices || []).filter((c) => c.box.checked).map((c) => c.ref());
  }
  function createProviderChoice() {
    const out = [];
    const walk = (node) => { if (node.tagName === 'select' || node.tagName === 'SELECT') { if (node.value) out.push(node.value); } (node.children ? [...node.children] : []).forEach(walk); };
    walk($('create-providers'));
    return out;
  }

  // Creating a sandbox under a name that left data behind picks up its
  // home; its other volumes stay unused: say so.
  function createHint() {
    const name = String($('create-name').value || '').trim();
    const left = volumeView.list.filter((v) => name && v.sandbox === name && !v.usedBy);
    const home = left.some((v) => v.path === '/home/dev');
    const others = left.filter((v) => v.path && v.path !== '/home/dev').map((v) => v.path);
    const unknown = left.filter((v) => !v.path).length;
    if (unknown) others.push(t('create.unknownPaths', { count: unknown }));
    const parts = [];
    if (home) parts.push(t('create.keepsHome'));
    if (others.length) parts.push(t('create.leavesOthers', { paths: others.join(', ') }));
    $('create-volumes').textContent = parts.length ? t('create.leftData', { name, parts: parts.join('') }) : '';
  }

  // 「再確認」: the checks run again; once the engine passes, the
  // preparation starts and the banner follows it.
  async function recheckEngine() {
    $('images-recheck').disabled = true;
    try { await api('/api/checks'); await refreshSandboxes({ force: true }); } catch (error) {
      showNotice(t('notice.retryFailed'), error.message);
    } finally { $('images-recheck').disabled = false; }
  }

  async function confirmTakeOver() {
    const list = element('ul', 'takeover-list');
    for (const key of ['ends', 'gone', 'again', 'kept', 'back']) list.append(element('li', '', t('images.takeover.' + key)));
    if (!await askConfirm(t('images.takeover.ask'), { ok: t('images.takeover.ok'), danger: true, details: list })) return;
    $('images-takeover').disabled = true;
    try { await api('/api/takeover', { method: 'POST', body: '{}' }); await refreshSandboxes({ force: true }); } catch (error) {
      showNotice(t('notice.retryFailed'), error.message);
    } finally { $('images-takeover').disabled = false; }
  }

  async function retryImages() {
    $('images-retry').disabled = true;
    try { await api('/api/images/retry', { method: 'POST', body: '{}' }); await refreshSandboxes({ force: true }); } catch (error) {
      showNotice(t('notice.retryFailed'), error.message);
    } finally { $('images-retry').disabled = false; }
  }

  // Accepts a pasted launch/pairing URL or a bare token.
  function parseToken(value) {
    const match = String(value || '').trim().match(/(?:#token=|^)([a-fA-F0-9]{64})$/);
    return match ? match[1].toLowerCase() : '';
  }

  function ownerTools() {
    $('create-button').hidden = false;
    $('pair-button').hidden = false;
    $('pair-button').disabled = false;
    $('log-button').hidden = false;
    $('volume-button').hidden = false;
    $('provider-button').hidden = false;
    $('settings-button').hidden = false;
    offerTailscale();
    readAgentLogos();
    if (!state.pushChecked) {
      state.pushChecked = true;
      setupPush().catch(() => { $('push-button').hidden = true; });
    }
  }

  async function pairDevice() {
    if (!state.authorized) return;
    $('pair-button').disabled = true;
    try {
      const result = await api('/api/pair', { method: 'POST', body: '{}' });
      const url = typeof result.url === 'string' ? result.url.slice(0, 2048) : '';
      $('pair-url').textContent = url;
      // Only an inline PNG from our own server is shown (CSP: img-src data:).
      const qr = typeof result.qr === 'string' && /^data:image\/png;base64,[A-Za-z0-9+\/=]{1,200000}$/.test(result.qr) ? result.qr : '';
      if (qr) $('pair-qr').src = qr; else $('pair-qr').removeAttribute('src');
      $('pair-qr').hidden = !qr;
      $('pair-panel').hidden = !url;
    } catch (error) {
      showNotice(t('notice.pairFailed'), error.message);
      if (error.status === 401 || error.status === 403) invalidateSession();
    } finally {
      $('pair-button').disabled = false;
    }
  }

  function openCreate() {
    $('create-panel').hidden = false;
    $('create-status').textContent = '';
    $('create-name').focus?.();
    if (state.authorized) {
      loadVolumes().then(createHint, () => {});
      loadProviders().then(renderCreateProviders, () => {});
      loadPresets().then(renderCreatePresets, () => {});
    }
  }

  // 「GPU を使う」 only where a sandbox can get a GPU (not on a Docker
  // engine without an NVIDIA CDI device, such as macOS).
  function renderCreateGpu(available) {
    $('create-gpu-label').hidden = !available;
    if (!available) $('create-gpu').checked = false;
    renderCreateNote();
  }

  // A limit (kind: cpus or memory) is a slider from 1 to the engine's CPUs
  // or GiB (the list's cpus and memoryGiB), all of them meaning no limit;
  // hidden with nothing to choose. It starts at first.
  function renderCreateLimit(kind, max, first) {
    const input = $('create-' + kind);
    $('create-' + kind + '-label').hidden = !(max > 1);
    if (max > 1 && String(max) !== input.max) setLimit(kind, input, $('create-' + kind + '-value'), max, input.max ? limitChoice(input) : first);
    renderCreateNote();
  }
  // A new sandbox's memory starts at three quarters of the engine's: one
  // that fills it leaves the others room.
  function memoryDefault(max) { return Math.max(1, Math.floor(max * 3 / 4)); }
  // 「作り直す」で変えられます is about the GPU and the limits.
  function renderCreateNote() { $('create-recreate-note').hidden = $('create-gpu-label').hidden && $('create-cpus-label').hidden && $('create-memory-label').hidden; }
  function setLimit(kind, input, out, max, value) {
    input.max = String(max);
    input.value = String(value > 0 && value < max ? value : max);
    showLimit(kind, input, out);
  }
  function showLimit(kind, input, out) {
    const value = limitChoice(input);
    const [key, params] = value ? ['create.' + kind + '.of', { value, max: Number(input.max) }] : ['create.' + kind + '.none', {}];
    bind(out, key, params);
    bindAttribute(input, 'aria-valuetext', key, params);
  }
  // The slider's limit: 0 (none) at all of them.
  function limitChoice(input) { const n = Number(input.value); return n > 0 && n < Number(input.max) ? n : 0; }
  // The recreate dialog's slider (the create form's are in index.html).
  function limitRow(kind) {
    const row = element('label', 'limit-choice recreate-limit');
    const head = element('span', 'limit-head');
    const out = element('span', 'limit-value');
    out.setAttribute('aria-hidden', 'true');
    head.append(bind(element('span'), 'create.' + kind), out);
    const input = element('input');
    input.type = 'range';
    input.min = '1';
    input.step = '1';
    input.addEventListener('input', () => showLimit(kind, input, out));
    row.append(head, input);
    return [row, input, out];
  }

  async function createSandbox() {
    const name = String($('create-name').value || '').trim();
    if (!state.authorized) return;
    if (!/^[a-z][a-z0-9-]{0,31}$/.test(name)) { $('create-status').textContent = t('error.name_invalid', { max: 32 }); return; }
    $('create-submit').disabled = true;
    $('create-status').textContent = t('create.creating');
    try {
      const body = {
        name,
        image: String($('create-image').value || '').trim(),
        presets: createPresetChoice(),
        openNetwork: $('create-open-network').checked,
        providers: createProviderChoice(),
        gpu: !$('create-gpu-label').hidden && $('create-gpu').checked
      };
      const cpus = $('create-cpus-label').hidden ? 0 : limitChoice($('create-cpus'));
      if (cpus) body.cpus = cpus;
      const memory = $('create-memory-label').hidden ? 0 : limitChoice($('create-memory'));
      if (memory) body.memoryGiB = memory;
      await api('/api/sandboxes', { method: 'POST', body: JSON.stringify(body) });
      $('create-name').value = '';
      $('create-image').value = '';
      $('create-gpu').checked = false;
      $('create-open-network').checked = false;
      $('create-cpus').value = $('create-cpus').max;
      showLimit('cpus', $('create-cpus'), $('create-cpus-value'));
      $('create-memory').value = String(memoryDefault(Number($('create-memory').max)));
      showLimit('memory', $('create-memory'), $('create-memory-value'));
      $('create-providers').replaceChildren();
      $('create-providers').hidden = true;
      $('create-presets').replaceChildren();
      $('create-presets').hidden = true;
      $('create-volumes').textContent = '';
      $('create-panel').hidden = true;
      await refreshSandboxes({ force: true });
      // A new sandbox starts, and its terminal connects, right away.
      if (cards.has(name)) { selectCard(cards.get(name)); cards.get(name).start(); }
    } catch (error) {
      $('create-status').textContent = t('create.failed', { message: error.message });
      if (error.status === 401 || error.status === 403) invalidateSession();
    } finally {
      $('create-submit').disabled = false;
    }
  }

  function closePair() {
    $('pair-url').textContent = '';
    $('pair-qr').removeAttribute('src');
    $('pair-qr').hidden = true;
    $('pair-panel').hidden = true;
  }

  // Web Push needs a secure context, a service worker and PushManager. iOS
  // exposes PushManager only to web apps added to the home screen.
  function pushSupported() {
    return typeof navigator !== 'undefined' && navigator.serviceWorker && typeof window.PushManager !== 'undefined' &&
      typeof window.Notification !== 'undefined';
  }

  function vapidKey(base64url) {
    const padded = (base64url + '==='.slice((base64url.length + 3) % 4)).replace(/-/g, '+').replace(/_/g, '/');
    return Uint8Array.from(atob(padded), (c) => c.charCodeAt(0));
  }

  // Register on load on Android Firefox so it sees an active service worker
  // (with its empty fetch listener) and offers PWA installation before push
  // is set up.
  if (typeof navigator !== 'undefined' && navigator.serviceWorker &&
      /Android/.test(navigator.userAgent || '') && /Firefox\//.test(navigator.userAgent || '')) {
    navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {});
  }

  async function setupPush() {
    if (!pushSupported()) return;
    const info = await api('/api/push');
    if (!info.available || typeof info.publicKey !== 'string' || !/^[A-Za-z0-9_-]{80,100}$/.test(info.publicKey)) return;
    state.pushKey = info.publicKey;
    const registration = await navigator.serviceWorker.register('/sw.js', { scope: '/' });
    state.pushRegistration = registration;
    let existing = await registration.pushManager.getSubscription();
    // Made with another key (before a reset): every push to it is refused.
    const key = existing?.options?.applicationServerKey;
    if (key && String(new Uint8Array(key)) !== String(vapidKey(info.publicKey))) {
      await api('/api/push/unsubscribe', { method: 'POST', body: JSON.stringify({ endpoint: existing.endpoint }) });
      await existing.unsubscribe();
      existing = null;
    }
    // Once subscribed there is nothing left to do here; the server is told
    // again in case it lost the subscription.
    $('push-button').hidden = !!existing;
    if (existing) await saveSubscription(existing);
  }

  function saveSubscription(subscription) {
    const json = subscription.toJSON();
    return api('/api/push/subscribe', { method: 'POST', body: JSON.stringify({ endpoint: json.endpoint, keys: { p256dh: json.keys.p256dh, auth: json.keys.auth } }) });
  }

  async function pushAction() {
    const registration = state.pushRegistration;
    if (!registration || !state.authorized) return;
    $('push-button').disabled = true;
    try {
      let subscription = await registration.pushManager.getSubscription();
      if (!subscription) {
        if (await window.Notification.requestPermission() !== 'granted') throw new Error(t('push.denied'));
        subscription = await registration.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: vapidKey(state.pushKey) });
      }
      await saveSubscription(subscription);
      $('push-button').hidden = true;
    } catch (error) {
      showNotice(t('notice.pushFailed'), error.message);
    } finally {
      $('push-button').disabled = false;
    }
  }

  function validateSandboxes(data) {
    if (!data || typeof data.fake !== 'boolean' || !Array.isArray(data.sandboxes)) throw new Error(t('app.badList'));
    const seen = new Set();
    return data.sandboxes.map((item) => {
      if (!item || typeof item.name !== 'string' || !item.name || item.name.length > 128 || seen.has(item.name)) throw new Error(t('app.badName'));
      seen.add(item.name);
      return {
        name: item.name,
        status: typeof item.status === 'string' ? item.status : 'error',
        detail: typeof item.detail === 'string' ? item.detail : '',
        restartPending: item.restartPending === true,
        recreateToUpdate: item.recreateToUpdate === true,
        imageOutdated: item.imageOutdated === true,
        gpu: item.gpu === true,
        cpus: Number.isInteger(item.cpus) && item.cpus > 0 ? item.cpus : 0,
        memoryGiB: Number.isInteger(item.memoryGiB) && item.memoryGiB > 0 ? item.memoryGiB : 0,
        // When it stops after its terminals ended (autostop.go).
        autoStopAt: Number.isFinite(item.autoStopAt) ? item.autoStopAt : 0,
        // Terminals whose program reported an end (notifier.go): name → when.
        stopped: Object.fromEntries(Object.entries(item.stopped && typeof item.stopped === 'object' ? item.stopped : {})
          .filter(([name, at]) => termNamePattern.test(name) && Number.isFinite(at)).slice(0, 32)),
        // The agent's proposals waiting (a running sandbox's only; PolicyPanel.setWaiting).
        pending: Array.isArray(item.pending) ? item.pending.slice(0, 50) : null
      };
    });
  }

  // A notification click opens /?sandbox=NAME&term=TERM (or &tab=…): that sandbox
  // with the terminal session (attached) or tab shown. The service worker
  // sends the same to a page that is already open.
  function parseOpen(search) {
    const q = new URLSearchParams(search);
    const sandbox = q.get('sandbox') || '';
    if (!sandbox || sandbox.length > 128) return null;
    const term = q.get('term') || '';
    const tab = q.get('tab') || '';
    return { sandbox, term: termNamePattern.test(term) ? term : '', tab: tab === 'policy' ? tab : '' };
  }
  state.openRequest = parseOpen(location.search);
  if (state.openRequest || /[?&](sandbox|term|tab)=/.test(location.search)) {
    // Drop only the request; other options (?font) stay.
    const rest = new URLSearchParams(location.search);
    for (const key of ['sandbox', 'term', 'tab']) rest.delete(key);
    history.replaceState(null, '', location.pathname + (rest.toString() ? '?' + rest : ''));
  }
  // Applies the request once the sandboxes are listed; an unknown one is dropped.
  function applyOpen() {
    const want = state.openRequest;
    if (!want || !state.authorized) return;
    state.openRequest = null;
    const card = cards.get(want.sandbox);
    if (!card) return;
    closeMenu();
    selectCard(card);
    if (want.tab) card.selectTab(want.tab);
    else card.openTerm(want.term || card.termName);
  }
  if (typeof navigator !== 'undefined' && navigator.serviceWorker) {
    navigator.serviceWorker.addEventListener('message', (event) => {
      if (event.data?.type !== 'open' || typeof event.data.search !== 'string') return;
      state.openRequest = parseOpen(event.data.search);
      applyOpen();
    });
  }

  // Which server build this page talks to: version · commit · build time.
  function renderBuild(info) {
    if (!info || typeof info !== 'object') return;
    state.build = info;
    const version = typeof info.version === 'string' && /^[0-9A-Za-z.+-]{1,32}$/.test(info.version) ? info.version : '';
    const commit = typeof info.commit === 'string' && /^([0-9a-f]{7,40}(-dirty)?|unknown)$/.test(info.commit) ? info.commit : '';
    const built = typeof info.built === 'string' ? new Date(info.built) : null;
    const pad = (n) => String(n).padStart(2, '0');
    const when = built && !isNaN(built) ? built.getFullYear() + '-' + pad(built.getMonth() + 1) + '-' + pad(built.getDate()) + ' ' + pad(built.getHours()) + ':' + pad(built.getMinutes()) : '';
    const pr = Number.isInteger(info.pr) && info.pr > 0 ? 'PR #' + info.pr : '';
    const head = [pr, version && 'v' + version, commit].filter(Boolean).join(' · ');
    const tail = [when && t('build.built', { when }), info.debug === true && t('build.debug')].filter(Boolean).join(' · ');
    // Two lines in the narrow sidebar, one in the phone menu.
    for (const [id, text] of [['server-build', [head, tail].filter(Boolean).join('\n')], ['menu-build', [head, tail].filter(Boolean).join(' · ')]]) {
      if ($(id).textContent !== text) $(id).textContent = text;
      $(id).title = t('build.title');
    }
  }

  // Updating Iwato (web/update.js): the sidebar's button when there is a new build.
  const updateUI = window.IwatoUpdate.make({ element, button, api, onAuth: () => invalidateSession(), onCheck: () => refreshSandboxes({ force: true }).catch(() => {}) });
  const updateDialog = new updateUI.UpdateDialog();
  $('update-button').addEventListener('click', () => updateDialog.open());
  function renderUpdate(info) {
    const next = window.IwatoUpdate.build(info);
    $('update-button').hidden = !next;
    if (next) bindAttribute($('update-button'), 'title', 'update.badgeTitle', { build: window.IwatoUpdate.label(next) });
  }

  const sandboxPoll = { etag: '', gen: 0 };
  function resetSandboxCache() {
    sandboxPoll.etag = '';
    sandboxPoll.gen++;
  }

  async function refreshSandboxes({ force = false } = {}) {
    if (!state.authorized || state.disposed) return;
    if (force) resetSandboxCache();
    if (state.refreshing) {
      if (!force) return state.refreshing;
      await state.refreshing;
      if (!state.authorized || state.disposed) return;
      if (state.refreshing) return state.refreshing;
    }
    state.refreshing = (async () => {
      try {
        const edits = orderEdits;
        const gen = sandboxPoll.gen;
        const reqEtag = force ? '' : sandboxPoll.etag;
        const res = await api('/api/sandboxes', { etag: reqEtag });
        if (!state.authorized || state.disposed) return;
        if (res.notModified) {
          if (!orderSending && gen === sandboxPoll.gen && res.etag) sandboxPoll.etag = res.etag;
          applyOpen();
          for (const card of cards.values()) {
            const { status, autoStopAt } = card.sandbox;
            if (status === 'running' ? autoStopAt : card.terminal && !card.desired) card.update(card.sandbox);
            card.autoConnect();
          }
          if (!document.hidden) for (const card of cards.values()) card.pollProposals(card.sandbox.pending);
          clearNotice();
          return;
        }
        const data = res.data;
        const sandboxes = validateSandboxes(data);
        if (!orderSending && gen === sandboxPoll.gen) sandboxPoll.etag = res.etag || '';
        state.fake = data.fake;
        $('fake-banner').hidden = !state.fake;
        state.lastImages = data.images; state.lastEngine = data.engine;
        renderImages(data.images, data.engine);
        state.gpu = data.gpu !== false;
        renderCreateGpu(state.gpu);
        state.cpus = Number.isInteger(data.cpus) && data.cpus > 0 ? data.cpus : 0;
        renderCreateLimit('cpus', state.cpus, 0);
        state.memory = Number.isInteger(data.memoryGiB) && data.memoryGiB > 0 ? data.memoryGiB : 0;
        renderCreateLimit('memory', state.memory, memoryDefault(state.memory));
        renderBuild(data.server);
        renderUpdate(data.update);
        const names = new Set(sandboxes.map((item) => item.name));
        if (!orderSending && edits === orderEdits) state.order = sandboxes.map((item) => item.name);
        for (const [name, card] of cards) {
          if (!names.has(name)) { card.dispose(); cards.delete(name); }
        }
        recent = recent.filter((name) => cards.has(name));
        let added = false;
        for (const item of sandboxes) {
          if (!cards.has(item.name)) { cards.set(item.name, new SandboxCard(item)); added = true; }
          else { cards.get(item.name).update(item); cards.get(item.name).autoConnect(); }
        }
        if (added) resetTermCache();
        // A notification's sandbox is selected first, not connected after another.
        if (!cards.has(state.selected)) selectCard(cards.get(state.openRequest?.sandbox) || navOrder()[0] || null);
        applyOpen();
        if (!document.hidden) for (const item of sandboxes) cards.get(item.name)?.pollProposals(item.pending);
        $('empty-state').hidden = sandboxes.length > 0;
        if (!sandboxes.length) {
          bind($('empty-title'), 'empty.none.title');
          bind($('empty-text'), 'empty.none.text');
          if (!state.createShown) { state.createShown = true; openCreate(); }
        }
        const navEmpty = $('sandbox-nav').querySelector('.nav-empty');
        if (navEmpty) navEmpty.remove();
        summary();
        renderResources();
        if (!resStore.loaded) refreshResources();
        if (names.size && !terminalsRead) { terminalsRead = true; refreshTerminals(); }
        clearNotice();
        $('refresh-button').hidden = true;
        serverStatus(state.fake ? 'server.fake' : 'server.connected', 'ready');
      } catch (error) {
        resetSandboxCache();
        if (error.status === 401 || error.status === 403) invalidateSession();
        else {
          serverStatus('server.checkResponse', 'error');
          $('refresh-button').hidden = false;
          showNotice(t('notice.refreshFailed'), t('notice.refreshFailedKeep', { message: error.message }));
          if (!cards.size) {
            bind($('empty-title'), 'empty.failed.title');
            bind($('empty-text'), 'empty.failed.text');
          }
        }
      } finally {
        state.refreshing = null;
        grid.setAttribute('aria-busy', 'false');
      }
    })();
    return state.refreshing;
  }

  // On a PC a link opens with Ctrl+click (Cmd+click on a Mac), as in other
  // terminals, so a plain click stays a click; touch screens open on tap.
  const linkClick = (event) => !!(event && (event.ctrlKey || event.metaKey)) ||
    (typeof matchMedia === 'function' && matchMedia('(hover: none)').matches);

  const androidStandalone = () => /Android/.test(navigator.userAgent || '') &&
    typeof matchMedia === 'function' && matchMedia('(display-mode: standalone)').matches;
  // Android Firefox PWAs hand intent:// URIs off to Android's default browser
  // (a real tab); Chrome PWAs treat intent:// to themselves as internal and
  // open a Custom Tab (Chromium issue 40745354), so they keep the share sheet.
  const androidIntent = () => androidStandalone() && /Firefox\//.test(navigator.userAgent || '');
  const androidApp = () => androidStandalone() && !androidIntent() && typeof navigator.share === 'function';

  // The last link opened, so that a program's open of the same link right
  // after (OSC 6464 from a click it also saw) opens nothing more.
  let lastOpened = { url: '', at: 0 };
  function openLink(uri) {
    const url = window.IwatoLinks?.safeURL(uri);
    if (!url) return;
    lastOpened = { url, at: Date.now() };
    const open = () => window.open(url, '_blank', 'noopener,noreferrer');
    if (androidIntent()) {
      const intent = window.IwatoLinks.androidIntentURL(url);
      if (!intent) return open();
      // target="_blank" avoids triggering the connected terminal's beforeunload prompt.
      const a = document.createElement('a');
      a.href = intent;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      a.referrerPolicy = 'no-referrer';
      (document.body || document.documentElement)?.append(a);
      a.click();
      a.remove();
      return;
    }
    if (!androidApp()) return open();
    // Closing the sheet opens nothing; a sheet that cannot open falls back.
    navigator.share({ url }).catch((error) => { if (error?.name !== 'AbortError') open(); });
  }

  // A link element on the page opens the same way (share sheet on Android
  // Chrome only where the UI explains it, i.e. the Links panel).
  function linkAnchor(link, url, { share = false } = {}) {
    link.href = url;
    link.target = '_blank';
    link.rel = 'noopener noreferrer';
    link.referrerPolicy = 'no-referrer';
    link.addEventListener('click', (event) => {
      if ((androidIntent() || (share && androidApp())) && window.IwatoLinks?.safeURL(url)) {
        event.preventDefault();
        openLink(url);
      }
    });
  }

  // URLs ({url}) and file paths ({path}: IwatoLinks.findPaths) in the
  // terminal's history and screen, newest first. Detects URLs that span
  // rows, including ones wrapped by applications (real newlines) rather
  // than by the terminal, by reading neighbour rows.
  function bufferLinks(terminal) {
    const lines = terminal.textLines();
    const rows = lines.map((line) => ({ cells: Array.from(line, (c, x) => ({ c, x })), wrapped: false }));
    const width = Math.max(1, ...lines.map((line) => line.length));
    const seen = new Set();
    const links = [];
    for (const link of window.IwatoLinks.wrappedLinks(rows, width, 1).reverse()) {
      const path = window.IwatoLinks.pathOf(link.url);
      const url = path ? '' : window.IwatoLinks.safeURL(link.url);
      if ((!url && !path) || seen.has(link.url)) continue;
      seen.add(link.url);
      links.push(path ? { path, text: link.url.slice(link.url.indexOf(':') + 1) } : { url });
    }
    return links;
  }

  function bufferText(terminal) { return terminal.textLines().join('\n') + '\n'; }

  const text = (value, max) => typeof value === 'string' ? value.slice(0, max) : '';
  // An endpoint's allowed_ips, as openshell_proposals.go says it
  // (allowedIPsLabel): OpenShell refuses internal addresses by default; with
  // allowed_ips the host must resolve into the list, internal ones included,
  // and a host-less endpoint lets any host that resolves into it through.
  const allowedIPsLabel = (host, ips) => host
    ? t('policy.allowedIps.host', { ips: ips.join(', ') })
    : t('policy.allowedIps.any', { ips: ips.join(', ') });
  // What the approve dialog may show of a proposal, and what it warns of:
  // the server's limits, the names and addresses that reach the host's
  // loopback, and Iwato's own port (the proposals list sends them).
  const policyGuard = { limits: { binaries: 8, endpoints: 20, ports: 16, rules: 128, deny: 16, allowedIps: 32 }, gateways: [], listenPort: 0 };
  const allowedIPsList = (value) => (Array.isArray(value) ? value.slice(0, policyGuard.limits.allowedIps) : []).filter((x) => typeof x === 'string' && x).map((x) => text(x, 64));
  const formatTime = (seconds) => Number.isFinite(seconds) ? window.IwatoI18n.date(seconds * 1000) : '';
  // Short: the time today, the date before (with the time when asked).
  const clockTime = (seconds, withDate = false) => {
    if (!Number.isFinite(seconds) || seconds <= 0) return '';
    const d = new Date(seconds * 1000), now = new Date();
    const pad = (n) => String(n).padStart(2, '0');
    const time = pad(d.getHours()) + ':' + pad(d.getMinutes());
    if (d.toDateString() === now.toDateString()) return time;
    return pad(d.getMonth() + 1) + '/' + pad(d.getDate()) + (withDate ? ' ' + time : '');
  };

  // title: the text, or { key } of web/i18n.js (follows a change of language).
  function panelHeader(title, ...controls) {
    const header = element('div', 'panel-header');
    const actions = element('div', 'panel-actions');
    actions.append(...controls);
    const heading = element('h3', 'panel-title');
    if (title && typeof title === 'object') bind(heading, title.key, title.params); else heading.textContent = title;
    header.append(heading, actions);
    return header;
  }

  // The providers' credentials of an approved rule, as the server lists them.
  const credentialList = (value) => (Array.isArray(value) ? value.slice(0, 32) : []).filter((a) => a && typeof a.provider === 'string' && typeof a.host === 'string').map((a) => ({ provider: text(a.provider, 64), host: text(a.host, 253), path: text(a.path, 512), required: a.required === true }));

  // The sandbox's network policy as OpenShell keeps it, in three lists:
  // the proposals (OpenShell's draft chunks: the agent's, through Policy
  // Advisor, and OpenShell's own from blocked connections) waiting for the
  // owner; the effective policy, each rule with where it came from (a
  // provider, approved proposals, or by hand); and the rejected proposals.
  // Iwato keeps none of it.
  class PolicyPanel {
    constructor(sandbox) {
      this.sandbox = sandbox;
      this.snapshot = null;
      // The agent's proposals waiting, for the badges: from the last full
      // read or the sandbox list, whichever came last (null: none yet).
      this.waitingAgent = null;
      this.refreshing = null;
      this.mutating = false;
      // The proposals being approved: out of the list, the panel still in use.
      this.approving = new Set();
      // The proposals this page approved or rejected, by when they count
      // again: out of the list, the badges and the line until OpenShell no
      // longer lists them as waiting.
      this.decided = new Map();
      // The batch's checkboxes the owner touched, by proposal.
      this.picks = new Map();
      this.batchable = new WeakMap();
      this.disposed = false;
      this.generation = 0;
      // Rules opened on a phone (collapsed to a line there), and whether
      // the rejected list shows all.
      this.opened = new Set();
      this.allRejected = false;
      this.root = element('section', 'info-panel policy-panel');
      bindAttribute(this.root, 'aria-label', 'tab.policy');
      this.refreshButton = bind(button('button-subtle', '', () => this.refresh()), 'policy.refresh');
      this.status = element('p', 'panel-status', t('policy.checking'));
      this.status.setAttribute('role', 'status');
      this.pending = element('section', 'policy-sec policy-pending');
      this.error = element('div', 'panel-error');
      this.error.hidden = true;
      // What a decision did; an approval reaches the sandbox only at its
      // next settings poll (about every 10 seconds).
      this.done = element('p', 'panel-meta proposal-done');
      this.done.setAttribute('role', 'status');
      this.done.hidden = true;
      // The effective policy: its rules, editable piece by piece.
      this.current = element('section', 'policy-sec policy-current');
      // What the native runtime refused, and the rules it does not apply.
      this.blocked = element('section', 'policy-sec policy-blocked');
      this.blocked.hidden = true;
      this.dropped = element('section', 'policy-sec policy-dropped');
      this.dropped.hidden = true;
      // Narrows the effective policy's rules (applyFilter); in the header,
      // which is never rebuilt, so typing in it goes on through renders.
      this.filter = element('input', 'text-input policy-filter');
      this.filter.type = 'search';
      this.filter.autocomplete = 'off';
      this.filter.spellcheck = false;
      bindAttribute(this.filter, 'placeholder', 'policy.filter.placeholder');
      bindAttribute(this.filter, 'aria-label', 'policy.filter.label');
      this.filter.addEventListener('input', () => this.applyFilter());
      this.filterCount = element('span', 'panel-meta policy-filter-count');
      this.filterBox = element('div', 'policy-filter-row');
      this.filterBox.append(this.filter, this.filterCount);
      // The history and the presets open in a dialog (openDialog).
      this.dialog = null;
      // Its revisions (opened on demand), and one of them shown.
      this.history = element('div', 'policy-history');
      this.history.hidden = true;
      this.revisions = null;
      this.revision = null;
      // The network presets (opened on demand): the sandbox's, and the
      // ones to put in.
      this.presets = element('div', 'policy-presets');
      this.presets.hidden = true;
      this.presetData = null;
      this.presetEditor = null;
      // The network policy as YAML, the other view (its own renders only).
      // Its edits stay until applied or reloaded, whichever view shows.
      this.yamlBox = element('div', 'policy-yaml');
      this.yamlEd = null;
      this.rejected = element('section', 'policy-sec policy-rejected');
      // A change made outside Iwato (ADR 0022): import it, or put Iwato's back.
      this.drift = element('div', 'policy-drift');
      this.drift.setAttribute('role', 'status');
      this.drift.hidden = true;
      this.store = null;
      // The opened proposal, and the host checks of the proposals' hosts.
      this.selected = '';
      this.wanted = '';
      this.reviewing = null;
      // OpenShell's drafts, folded unless opened in this browser.
      this.draftSelected = '';
      this.draftReviewing = null;
      this.draftsOpen = false;
      try { this.draftsOpen = localStorage.getItem('iwato-policy-drafts') === 'open'; } catch (_) { /* storage unavailable */ }
      this.hostChecks = new Map();
      // The rejected proposal opened to approve it.
      this.rejectedId = '';
      this.rejectedReview = null;
      // The views, 一覧 (the lists) and YAML, switched in the header that
      // stays at the top while the lists scroll.
      this.openNetworkBox = element('section', 'policy-sec policy-open-network');
      this.openNetworkBox.hidden = true;
      this.list = element('div', 'policy-list');
      this.list.append(this.openNetworkBox, this.pending, this.blocked, this.dropped, this.current, this.rejected);
      const seg = (key) => {
        const b = button('policy-view-seg', '', () => this.showView(key));
        b.dataset.seg = key;
        b.mark = element('span', 'policy-view-mark');
        b.mark.hidden = true;
        b.append(bind(element('span'), key === 'list' ? 'policy.view.list' : 'policy.view.yaml'), b.mark);
        return b;
      };
      this.segments = { list: seg('list'), yaml: seg('yaml') };
      const group = element('div', 'policy-view-switch');
      group.setAttribute('role', 'group');
      bindAttribute(group, 'aria-label', 'policy.view.label');
      group.append(this.segments.list, this.segments.yaml);
      const row = element('div', 'policy-bar-row');
      row.append(group, this.filterBox, this.refreshButton);
      this.bar = element('div', 'policy-bar');
      this.bar.append(row, this.status, this.error, this.done, this.drift);
      this.root.append(this.bar, this.list, this.yamlBox);
      this.view = 'list';
      try { if (localStorage.getItem('iwato-policy-view') === 'yaml') this.view = 'yaml'; } catch (_) { /* storage unavailable */ }
      this.applyView();
      this.render();
    }

    // A proposal (pending, rejected or approved without its rule) as the
    // server sends it. Lists are cut at the server's limits (policyGuard);
    // one longer than that is marked unshown, which the server refuses
    // to approve as well.
    validateProposal(p) {
      const lim = policyGuard.limits;
      const unshown = Array.isArray(p.unshown) ? p.unshown.filter((x) => typeof x === 'string').slice(0, 20).map((x) => text(x, 100)) : [];
      const list = (value, max, name) => {
        if (!Array.isArray(value)) return [];
        if (value.length > max && !unshown.some((u) => u.startsWith(name + ' > '))) unshown.push(name + ' > ' + max);
        return value.slice(0, max);
      };
      const methodPaths = (value, max, name) => list(value, max, name).filter((r) => r && typeof r.path === 'string' && typeof r.method === 'string').map((r) => ({ method: text(r.method, 10), path: text(r.path, 512) }));
      return { id: p.id, digest: /^[0-9a-f]{64}$/.test(p.digest) ? p.digest : '', rejected: p.state === 'rejected', unshown, summary: text(p.summary, 600), createdAt: Number(p.createdAt), source: p.source === 'auto' ? 'auto' : 'agent', intent: text(p.intent, 600), notes: text(p.notes, 600), rule: text(p.rule, 200),
        hits: Number(p.hits) || 0, firstSeen: Number(p.firstSeen) || 0, lastSeen: Number(p.lastSeen) || 0,
        rules: methodPaths(p.rules, lim.rules, 'rules'),
        allowedIps: list(p.allowedIps, lim.endpoints, 'endpoints').filter((x) => x && typeof x.host === 'string').map((x) => ({ host: text(x.host, 253), ips: allowedIPsList(x.ips) })).filter((x) => x.ips.length),
        binaries: list(p.binaries, lim.binaries + 1, 'binaries').filter((b) => typeof b === 'string' && b).map((b) => text(b, 512)),
        endpoints: list(p.endpoints, lim.endpoints, 'endpoints').filter((e) => e && typeof e.host === 'string').map((e) => ({ host: text(e.host, 253), ports: list(e.ports, lim.ports, 'ports').map(Number).filter((n) => Number.isInteger(n) && n > 0 && n < 65536), protocol: text(e.protocol, 20), access: text(e.access, 20), enforcement: text(e.enforcement, 20),
          tls: text(e.tls, 20), path: text(e.path, 512), rules: methodPaths(e.rules, lim.rules, 'rules'), deny: methodPaths(e.deny, lim.deny, 'deny_rules'), allowedIps: allowedIPsList(e.allowedIps), credential: text(e.credential, 100),
          allowEncodedSlash: e.allowEncodedSlash === true, websocketCredentialRewrite: e.websocketCredentialRewrite === true, requestBodyCredentialRewrite: e.requestBodyCredentialRewrite === true, allowUninspectedCredentials: e.allowUninspectedCredentials === true })),
        decidedAt: Number(p.decidedAt) || 0, hitsAfter: Number.isInteger(p.hitsAfter) ? p.hitsAfter : -1, seenAfter: p.seenAfter === true,
        auto: ['superseded', 'covered'].includes(p.auto) ? p.auto : '', lost: p.lost === true, ruleExists: p.ruleExists === true, placeholder: p.placeholder === true,
        // The providers' credentials the approved endpoints carry by
        // default (attach) and can carry (offer): ADR 0022.
        attach: credentialList(p.attach), offer: credentialList(p.offer) };
    }

    validate(data) {
      if (!data || typeof data !== 'object') throw new Error(t('policy.badData'));
      const list = (value, max = 50) => Array.isArray(value) ? value.slice(0, max) : [];
      // What the approve dialog shows of a proposal and warns of (proposal_guard.go).
      const lim = data.limits && typeof data.limits === 'object' ? data.limits : {};
      for (const k of Object.keys(policyGuard.limits)) if (Number.isInteger(lim[k]) && lim[k] > 0 && lim[k] <= 256) policyGuard.limits[k] = lim[k];
      policyGuard.gateways = list(data.hostGateways, 50).filter((g) => typeof g === 'string' && g).map((g) => text(g, 253).toLowerCase());
      policyGuard.listenPort = Number.isInteger(data.listenPort) && data.listenPort > 0 && data.listenPort < 65536 ? data.listenPort : 0;
      const raw = (value) => Array.isArray(value) ? value : [];
      const proposals = (value, state, max) => list(value, max).filter((p) => p && /^[a-f0-9]{32}$/.test(p.id) && p.state === state).map((p) => this.validateProposal(p));
      return {
        available: data.available === true, error: text(data.error, 1000),
        notCreated: data.notCreated === true,
        openNetwork: data.openNetwork === true,
        // The agent's proposals first: OpenShell's drafts can number in the
        // hundreds and must not push them out of the list.
        pending: [...proposals(raw(data.pending).filter((p) => p?.source !== 'auto'), 'pending-approval', 50),
          ...proposals(raw(data.pending).filter((p) => p?.source === 'auto').slice(-50), 'pending-approval', 50)],
        rejected: proposals(data.rejected, 'rejected', 200),
        unlinked: proposals(data.unlinked, 'approved', 50),
        policy: this.validatePolicy(data.policy),
        blocked: list(data.blocked, 200).filter((b) => b && typeof b.host === 'string' && b.port > 0 && b.port < 65536).map((b) => ({ host: text(b.host, 253), port: Number(b.port),
          method: text(b.method, 32), path: text(b.path, 512), reason: text(b.reason, 512), count: Number(b.count) || 1, last: Number(b.last) || 0 })),
        dropped: list(data.dropped, 100).filter((d) => d && typeof d.rule === 'string').map((d) => ({ rule: text(d.rule, 200), host: text(d.host, 253), reason: text(d.reason, 512), blocked: d.blocked === true, programs: d.programs === true })),
        // Revisions approvals and edits made, until a while after the sandbox loaded them.
        changes: list(data.changes).filter((c) => c && Number(c.version) > 0).slice(0, 20)
          .map((c) => ({ version: Number(c.version), kind: c.kind === 'approve' ? 'approve' : 'edit', rule: text(c.rule, 200), summary: text(c.summary, 600) }))
      };
    }

    validatePolicy(policy) {
      if (!policy || typeof policy !== 'object') return null;
      const list = (value, max) => Array.isArray(value) ? value.slice(0, max) : [];
      const methodPaths = (value) => list(value, 32).filter((x) => x && typeof x.path === 'string').map((x) => ({ method: text(x.method, 10), path: text(x.path, 512) }));
      const strings = (value, max, len) => list(value, max).filter((b) => typeof b === 'string' && b).map((b) => text(b, len));
      return {
        version: Number(policy.version) || 0, active: Number(policy.active) || 0, loaded: policy.loaded === true, loadError: text(policy.loadError, 500),
        rules: list(policy.rules, 80).filter((r) => r && typeof r.name === 'string' && r.name).map((r) => ({
          name: text(r.name, 200),
          source: ['provider', 'proposal', 'hand', 'open-network'].includes(r.source) ? r.source : 'hand',
          provider: r.provider && typeof r.provider.name === 'string' ? { name: text(r.provider.name, 100), profile: text(r.provider.profile, 100), label: text(r.provider.label, 100) } : null,
          chunks: list(r.chunks, 20).filter((c) => c && /^[a-f0-9]{32}$/.test(c.id)).map((c) => ({ id: c.id, binary: text(c.binary, 512), binaries: strings(c.binaries, 8, 512),
            source: c.source === 'auto' ? 'auto' : 'agent', intent: text(c.intent, 600), decidedAt: Number(c.decidedAt) || 0,
            removesRule: c.removesRule === true, drops: strings(c.drops, 20, 300) })),
          presets: list(r.presets, 8).filter((x) => x && typeof x.id === 'string').map((x) => ({ id: text(x.id, 60), label: text(x.label, 400) })),
          binaries: list(r.binaries, 20).filter((b) => typeof b === 'string').map((b) => text(b, 300)),
          endpoints: list(r.endpoints, 20).filter((e) => e && typeof e.host === 'string').map((e) => ({
            host: text(e.host, 253), ports: list(e.ports, 16).map(Number).filter((n) => n > 0 && n < 65536), path: text(e.path, 512),
            inspect: text(e.inspect, 20), enforcement: text(e.enforcement, 20), access: text(e.access, 20), credential: text(e.credential, 64), offer: text(e.offer, 64),
            rules: methodPaths(e.rules), deny: methodPaths(e.deny), allowedIps: allowedIPsList(e.allowedIps),
            observed: list(e.observed, 50).filter((x) => x && typeof x.path === 'string').map((x) => ({ method: text(x.method, 10), path: text(x.path, 512), binary: text(x.binary, 512), count: Number(x.count) || 0, last: Number(x.last) || 0 })),
            denied: list(e.denied, 100).filter((x) => x && typeof x.path === 'string' && (x.kind === 'binary' ? typeof x.binary === 'string' && x.binary : x.path)).map((x) => ({ kind: x.kind === 'binary' ? 'binary' : 'request', method: text(x.method, 10), path: text(x.path, 512), binary: text(x.binary, 512), count: Number(x.count) || 0, last: Number(x.last) || 0, reason: text(x.reason, 300) }))
          }))
        }))
      };
    }

    // Where a change made in Iwato stands: the sandbox loads a new revision
    // at its settings poll (about every 10 seconds), a stopped one when it
    // starts.
    changeState(change, policy) {
      if (policy && policy.active >= change.version) return 'applied';
      if (policy && policy.loadError && policy.version >= change.version) return 'failed';
      if (this.sandbox.status !== 'running') return 'on-start';
      return 'pending';
    }

    // Whether a change waits for the sandbox to load it (the tab polls faster then).
    waiting() {
      const data = this.snapshot;
      return Boolean(data && data.changes.some((c) => this.changeState(c, data.policy) === 'pending'));
    }

    // Whether the tab follows closely: a change waits, or the owner acted
    // within the last half minute (what follows from it shows soon).
    following() {
      return this.waiting() || Date.now() - (this.actedAt || 0) < 30000;
    }

    changeBadge(change, policy) {
      const st = this.changeState(change, policy);
      const done = change.kind === 'approve' ? t('policy.change.approved') : t('policy.change.changed');
      const label = { pending: t('policy.change.pending', { done }), 'on-start': t('policy.change.onStart', { done }), applied: t('policy.change.applied'), failed: t('policy.change.failed', { error: policy?.loadError || '' }) }[st];
      const badge = element('span', 'apply-badge', label);
      badge.dataset.state = st;
      badge.title = t('policy.version', { version: change.version }) + ' · ' + label;
      if (st === 'applied') {
        // Shown green for a few seconds after this page saw it loaded, fading.
        this.appliedSeen = this.appliedSeen || new Map();
        if (!this.appliedSeen.has(change.version)) this.appliedSeen.set(change.version, Date.now());
        if (Date.now() - this.appliedSeen.get(change.version) > 9000) return null;
        badge.style.opacity = this.appliedOpacity(change.version);
        this.fading.push([badge, change.version]);
      }
      return badge;
    }

    appliedOpacity(version) {
      return String(Math.max(0.3, 1 - (Date.now() - (this.appliedSeen?.get(version) ?? Date.now())) / 9000));
    }

    render() {
      const data = this.snapshot;
      this.onChange?.();
      let label = t('policy.status.check');
      // The waiting state (and its colour) is for the agent's proposals,
      // as the badges (agentPending); OpenShell's automatic ones are noted.
      const agent = agentPending(data);
      const auto = (data?.pending.length || 0) - agent;
      if (data) {
        if (!data.available) label = data.error ? t('policy.status.unavailable') : t('policy.status.notReady');
        else if (agent) label = t('policy.status.waiting', { count: agent }) + (auto ? t('policy.status.alsoAuto', { count: auto }) : '');
        else if (auto) label = t('policy.status.onlyAuto', { count: auto });
        else label = t('policy.status.none');
        // Proposals come only from a running sandbox; the policy is kept
        // (and editable) while it is stopped, failed or being made.
        if (data.available && this.sandbox.status !== 'running') label += t('policy.status.stopped');
      }
      if (this.mutating || this.approving.size) label = t('policy.status.sending');
      if (this.status.textContent !== label) this.status.textContent = label;
      this.root.dataset.state = agent ? 'pending-approval' : data?.available ? 'ready' : 'unavailable';
      this.renderDrift();
      this.renderOpenNetwork(data);
      this.renderPending(data);
      this.renderBlocked(data?.blocked || []);
      this.renderDropped(data?.dropped || []);
      this.renderPolicy(data?.policy);
      this.renderRejected(data);
      if (this.focusing) {
        const node = [...this.current.querySelectorAll('.policy-rule')].find((n) => n.dataset.rule === this.focusing);
        if (node) {
          this.focusing = '';
          (node.querySelector('.policy-observed') || node).scrollIntoView({ block: 'center' });
        }
      }
      this.refreshButton.disabled = !state.authorized || this.mutating || this.disposed;
      if (this.view === 'yaml') this.renderYAML();
      this.renderSegments();
    }

    // 一覧 or YAML (remembered per browser). The YAML is read when first
    // shown; edits made earlier are kept.
    showView(view) {
      if (view !== 'list' && view !== 'yaml') return;
      if (view !== this.view) {
        this.view = view;
        try { localStorage.setItem('iwato-policy-view', view); } catch (_) { /* storage unavailable */ }
      }
      this.applyView();
      this.render();
    }

    applyView() {
      const yaml = this.view === 'yaml';
      this.root.dataset.policyView = this.view;
      this.list.hidden = yaml;
      this.yamlBox.hidden = !yaml;
      if (yaml && !this.yamlEd && !this.yamlLoading) this.loadYAML();
    }

    // The switch: which view shows, the agent's proposals waiting (on 一覧
    // while the YAML shows), and unsaved YAML edits.
    renderSegments() {
      const count = agentPending(this.snapshot);
      const dirty = this.yamlDirty();
      for (const [key, b] of Object.entries(this.segments)) {
        b.setAttribute('aria-pressed', String(this.view === key));
        const mark = b.mark;
        const label = key === 'list' ? (count && this.view === 'yaml' ? String(count) : '') : dirty ? t('policy.view.unsaved') : '';
        if (mark.textContent !== label) mark.textContent = label;
        mark.hidden = !label;
        mark.dataset.kind = key === 'list' ? 'count' : 'unsaved';
      }
      this.segments.list.title = count ? t('tab.policy.pending', { count }) : '';
    }

    yamlDirty() {
      const ed = this.yamlEd;
      return Boolean(ed && ed.version && ed.yaml !== ed.original);
    }

    // Where a proposal goes, in one line.
    proposalWhere(p) {
      return p.endpoints.map((e) => (e.host || t('policy.anyHost')) + (e.ports.length && !(e.ports.length === 1 && e.ports[0] === 443) ? ':' + e.ports.join(',') : '')).join(', ') || p.summary || p.rule;
    }

    // What a rejected proposal allowed, in one line: where, the methods and
    // paths seen, and the program that asked.
    proposalWhat(p) {
      const paths = p.rules.slice(0, 2).map((r) => (r.method === '*' ? t('policy.method.all') : r.method) + ' ' + r.path).join(', ') + (p.rules.length > 2 ? t('policy.more', { count: p.rules.length - 2 }) : '');
      const node = element('p', 'proposal-what');
      node.append(element('span', 'proposal-where', this.proposalWhere(p) + (paths ? ' ' + paths : '')));
      if (p.binaries.length) node.append(element('span', 'proposal-bin', ' ← ' + p.binaries.join(', ')));
      return node;
    }

    sourceTag(source) {
      const tag = element('span', 'policy-src', source === 'auto' ? t('policy.source.auto') : t('policy.source.agent'));
      tag.dataset.source = source;
      return tag;
    }

    // A rejected proposal, with its review when opened (review).
    proposalNode(p, review) {
      const row = element('div', 'proposal-item');
      row.dataset.kind = 'rejected';
      const meta = element('p', 'panel-meta proposal-meta');
      meta.append(this.sourceTag(p.source));
      let when = t('policy.rejectedAt', { time: clockTime(p.decidedAt, true) });
      if (p.auto) when += t('policy.autoRejected', { why: p.auto === 'covered' ? t('policy.autoRejected.covered') : t('policy.autoRejected.superseded') });
      if (p.hitsAfter > 0) when += t('policy.hitsAfter', { count: p.hitsAfter, time: clockTime(p.lastSeen) });
      else if (p.hitsAfter < 0 && p.seenAfter) when += t('policy.seenAfter', { time: clockTime(p.lastSeen) });
      const after = element('span', 'proposal-after', when);
      after.dataset.after = String(p.hitsAfter > 0 || p.seenAfter);
      meta.append(after);
      const approve = button('button-start', t('policy.approveRejected'), () => this.openRejected(p));
      approve.disabled = this.mutating || !state.authorized;
      const actions = element('div', 'panel-buttons');
      actions.append(approve);
      row.append(this.proposalWhat(p), meta);
      if (p.lost) {
        const lost = element('p', 'panel-meta proposal-after proposal-lost', t('policy.lost.item'));
        lost.dataset.after = 'true';
        row.append(lost);
      }
      if (review) {
        row.append(review);
        return row;
      }
      if (p.intent) row.append(element('p', 'proposal-intent', t('policy.quote', { text: p.intent })));
      if (p.notes) row.append(element('p', 'panel-meta proposal-notes', t('policy.notes', { notes: p.notes })));
      row.append(actions);
      return row;
    }

    // The proposals waiting: the agent's, and under them OpenShell's drafts
    // from blocked connections, folded (they come with every blocked
    // connection). Each is a list to pick from and the one opened beside it
    // (ADR 0022). Only the lists are rebuilt, so the opened one keeps the
    // keyboard (the reason being typed).
    renderPending(data) {
      if (!data?.available) {
        this.pending.replaceChildren();
        this.pendingParts = this.reviewing = this.draftReviewing = null;
        return;
      }
      if (!this.pendingParts) {
        const title = element('h4', 'policy-sec-title');
        const none = element('p', 'panel-meta');
        const lost = element('p', 'panel-meta proposal-after policy-lost');
        lost.dataset.after = 'true';
        const agent = this.pendingGroup('agent');
        const draftGroup = this.pendingGroup('auto');
        const toggle = button('policy-drafts-toggle', '', () => {
          this.draftsOpen = !this.draftsOpen;
          try { localStorage.setItem('iwato-policy-drafts', this.draftsOpen ? 'open' : 'closed'); } catch (_) { /* storage unavailable */ }
          this.render();
        });
        const note = element('p', 'panel-meta policy-drafts-note');
        const drafts = element('div', 'policy-drafts');
        drafts.append(toggle, note, draftGroup.layout);
        this.pending.append(title, lost, none, agent.layout, drafts);
        this.pendingParts = { title, lost, none, agent, draftGroup, toggle, note, drafts };
      }
      const parts = this.pendingParts;
      const lost = data.rejected.filter((p) => p.lost);
      parts.lost.hidden = !lost.length;
      parts.lost.textContent = lost.length ? t('policy.lost.notice', { count: lost.length, hosts: window.IwatoI18n.list(lost.map((p) => this.proposalWhere(p))) }) : '';
      const agent = data.pending.filter((p) => p.source === 'agent');
      const drafts = data.pending.filter((p) => p.source !== 'agent');
      // The list's poll can know a proposal before this snapshot does.
      if (agent.some((p) => p.id === this.wanted)) { this.selected = this.wanted; this.wanted = null; }
      if (drafts.some((p) => p.id === this.wanted)) { this.draftSelected = this.wanted; this.wanted = null; this.draftsOpen = true; }
      parts.title.textContent = t('policy.pending.title', { count: agent.length });
      parts.none.textContent = drafts.length ? t('policy.pending.noneAgent') : t('policy.pending.none');
      parts.none.hidden = agent.length > 0;
      parts.drafts.hidden = !drafts.length;
      parts.toggle.textContent = (this.draftsOpen ? '▾ ' : '▸ ') + t('policy.drafts.title', { count: drafts.length });
      parts.toggle.setAttribute('aria-expanded', String(this.draftsOpen));
      parts.note.textContent = t('policy.drafts.note');
      parts.note.hidden = !this.draftsOpen;
      this.renderGroup(parts.agent, agent, true);
      this.renderGroup(parts.draftGroup, drafts, this.draftsOpen);
    }

    // A list of proposals waiting, with its checkboxes and its own すべて選ぶ,
    // まとめて却下 and まとめて承認.
    pendingGroup(kind) {
      const g = { kind, items: [], slot: kind === 'auto' ? 'draftReviewing' : 'reviewing', sel: kind === 'auto' ? 'draftSelected' : 'selected' };
      g.list = element('div', 'review-list');
      g.list.setAttribute('role', 'list');
      g.all = button('button-disconnect review-reject-all', '', () => this.rejectAll(g.items, kind));
      g.many = button('button-start review-approve-many', '', () => this.approveMany(g.items));
      const foot = element('div', 'review-list-foot');
      foot.append(g.all, g.many);
      g.everything = document.createElement('input');
      g.everything.type = 'checkbox';
      g.everything.className = 'review-select-all';
      g.everything.addEventListener('change', () => this.pickAll(g.everything.checked, g.items));
      const head = element('label', 'review-list-head');
      g.headText = element('span');
      head.append(g.everything, g.headText);
      const side = element('div', 'review-side');
      side.append(head, g.list, foot);
      g.layout = element('div', 'review-layout');
      g.layout.dataset.group = kind;
      g.layout.append(side);
      return g;
    }

    renderGroup(g, items, shown) {
      g.items = items;
      g.layout.hidden = !items.length || !shown;
      if (!items.length) {
        this[g.slot]?.node.remove();
        this[g.slot] = null;
        return;
      }
      for (const p of items) this.checkHosts(p);
      if (!shown) return;
      if (!items.some((p) => p.id === this[g.sel])) this[g.sel] = items[0].id;
      let focusLater = null;
      const focused = g.list.contains(document.activeElement) ? document.activeElement : null;
      const refocus = focused?.dataset ? [focused.dataset.review, focused.dataset.pick] : [];
      g.list.replaceChildren(...items.map((p) => {
        const item = button('review-item', '', () => { this[g.sel] = p.id; this.wanted = null; this.render(); this[g.slot]?.node.scrollIntoView?.({ block: 'nearest' }); });
        item.className = 'review-item';
        item.dataset.review = p.id;
        item.setAttribute('aria-current', String(p.id === this[g.sel]));
        const chips = element('span', 'review-chips');
        chips.append(...this.reviewChips(p).map(([level, label]) => { const c = element('span', 'review-chip', label); c.dataset.level = level; return c; }));
        item.append(element('span', 'review-item-host', this.proposalWhere(p)), element('span', 'review-item-src', (p.source === 'auto' ? t('policy.source.auto') : t('policy.source.agent')) + ' · ' + t('policy.hits', { count: p.hits })), chips);
        const box = document.createElement('input');
        box.type = 'checkbox';
        box.dataset.pick = p.id;
        box.checked = this.picked(p);
        box.disabled = !this.approvable(p);
        box.setAttribute('aria-label', t('review.pick', { where: this.proposalWhere(p) }));
        box.addEventListener('change', () => { this.picks.set(p.id, { digest: p.digest, on: box.checked }); this.render(); });
        const pick = element('label', 'review-pick');
        pick.append(box);
        const row = element('div', 'review-row');
        row.setAttribute('role', 'listitem');
        row.append(pick, item);
        if (refocus[0] === p.id) focusLater = item;
        if (refocus[1] === p.id) focusLater = box;
        return row;
      }));
      focusLater?.focus();
      const ids = new Set(this.snapshot?.pending.map((p) => p.id));
      for (const id of this.picks.keys()) if (!ids.has(id)) this.picks.delete(id);
      const chosen = items.filter((p) => this.picked(p)).length;
      const open = items.filter((p) => this.approvable(p) && !this.dangerous(p));
      g.everything.checked = open.length > 0 && open.every((p) => this.picked(p));
      g.everything.indeterminate = chosen > 0 && !g.everything.checked;
      g.everything.disabled = !open.length;
      g.headText.textContent = t('review.selectAll');
      g.all.textContent = t('review.rejectAll');
      g.all.disabled = this.mutating || !state.authorized;
      g.many.textContent = this.batchChecking ? t('review.many.checking') : t('review.approveMany', { count: chosen });
      g.many.disabled = !chosen || this.batchChecking || this.mutating || !state.authorized;
      const old = this[g.slot]?.node;
      const node = this.reviewNode(g.slot, items.find((p) => p.id === this[g.sel]));
      if (node !== old || node.parentNode !== g.layout) {
        old?.remove();
        g.layout.append(node);
      }
    }

    // The list's marks: the host checks, uninspected, a credential.
    reviewChips(p) {
      const out = [];
      const checks = p.endpoints.map((e) => this.hostChecks.get(e.host)).filter(Boolean);
      if (checks.some((c) => c.exfil || c.filter === 'blocked')) out.push(['red', t('review.chip.danger')]);
      if (checks.some((c) => approveLogic.hostWarnings(c).some((w) => w.level === 'amber'))) out.push(['amber', t('review.chip.new')]);
      if (p.endpoints.some(approveLogic.uninspectedEndpoint)) out.push(['amber', t('review.chip.l4')]);
      if (p.attach.length || p.offer.length) out.push(['info', t('review.chip.token')]);
      return out;
    }

    // The host checks (host_check.go) of a proposal's hosts, once per page.
    checkHosts(p) {
      for (const e of p.endpoints) {
        const host = e.host;
        if (!host || this.hostChecks.has(host)) continue;
        this.hostChecks.set(host, null);
        api('/api/hostcheck?host=' + encodeURIComponent(host)).then((c) => ({
          host, domain: text(c?.domain, 253), exfil: text(c?.exfil, 100), filter: ['blocked', 'clean', 'unknown', 'skipped'].includes(c?.filter) ? c.filter : 'unknown',
          registered: Number.isInteger(c?.registered) && c.registered > 0 ? c.registered : 0, rdap: ['found', 'unknown', 'skipped'].includes(c?.rdap) ? c.rdap : 'unknown'
        }), () => ({ host, domain: '', exfil: '', filter: 'unknown', registered: 0, rdap: 'unknown' })).then((c) => {
          if (this.disposed) return;
          this.hostChecks.set(host, c);
          clearTimeout(this.checksTimer);
          this.checksTimer = setTimeout(() => this.render(), 30);
        });
      }
    }

    // The opened proposal, kept across renders (what was unchecked, the
    // token checkbox, the reason typed); rebuilt for another proposal or
    // version, or a change of language.
    reviewNode(slot, p) {
      const key = p.id + '\n' + p.digest + '\n' + window.IwatoI18n.language();
      if (this[slot]?.key !== key) this[slot] = this.buildReview(slot, p, key);
      this.updateReview(this[slot]);
      return this[slot].node;
    }

    buildReview(slot, p, key) {
      const r = { slot, key, p, rows: approveLogic.reviewRows(p), attach: null, preview: null, inputs: [] };
      const node = element('section', 'review-detail');
      node.setAttribute('aria-label', t('review.label', { where: this.proposalWhere(p) }));
      const title = element('div', 'review-title');
      title.append(element('h5', 'review-host', this.proposalWhere(p)), this.sourceTag(p.source));
      const why = element('p', 'review-why');
      why.append(element('span', 'review-label', t('review.why')), element('span', '', p.intent || (p.source === 'auto' ? t('review.why.auto') : p.summary)));
      node.append(title, why);
      if (p.notes) node.append(element('p', 'panel-meta proposal-notes', t('policy.notes', { notes: p.notes })));
      const meta = element('dl', 'review-meta');
      const fact = (label, value) => meta.append(element('dt', '', label), element('dd', '', value));
      fact(t('review.program'), (p.binaries.join(', ') || '-') + t('review.program.note'));
      fact(t('review.inspect'), p.endpoints.some((e) => e.protocol !== 'rest' || e.tls === 'skip') ? t('review.inspect.none') : t('review.inspect.rest'));
      fact(t('review.seen'), t('policy.hits', { count: p.hits }) + (p.firstSeen ? t('policy.firstSeen', { time: clockTime(p.firstSeen) }) : '') + (p.lastSeen ? t('policy.lastSeen', { time: clockTime(p.lastSeen) }) : ''));
      node.append(meta);
      // The rules to keep.
      const rules = element('div', 'review-sec');
      rules.append(element('h6', 'review-sec-title', t('review.rules')));
      const multi = new Set(p.endpoints.map((e) => e.host)).size > 1;
      const list = element('div', 'review-rules');
      for (const [i, row] of r.rows.entries()) {
        // A rejected proposal's rows are only shown: it goes as proposed.
        const label = element(p.rejected ? 'div' : 'label', 'review-rule');
        label.dataset.write = String(row.write);
        label.dataset.kind = row.kind;
        if (!p.rejected) {
          const input = document.createElement('input');
          input.type = 'checkbox';
          input.checked = row.checked;
          input.id = 'review-rule-' + p.id + '-' + i;
          input.addEventListener('change', () => { row.checked = input.checked; this.updateReview(r); });
          label.append(input);
          r.inputs.push({ input, label, row });
        }
        if (row.kind === 'l4') label.append(element('span', 'review-rule-text', t('review.l4', { host: row.label })));
        else if (row.kind === 'kept') label.append(element('span', 'review-rule-text', t('review.kept', { protocol: row.protocol, dest: row.label })));
        else label.append(element('span', 'review-method', row.method === '*' ? t('review.allMethods') : row.method), element('span', 'review-path', (multi ? row.host : '') + pathLabel(row.path)));
        list.append(label);
      }
      rules.append(list, element('p', 'panel-meta', t(p.rejected ? 'review.rules.rejected' : 'review.rules.hint')));
      r.warns = element('div', 'review-warns');
      r.warns.setAttribute('role', 'status');
      const warnSec = element('div', 'review-sec');
      warnSec.append(element('h6', 'review-sec-title', t('review.warnings')), r.warns);
      node.append(rules, warnSec);
      // A provider's credential: on where the approved endpoint takes
      // requests from a bound one (attach), and apart, off, where its host
      // is one the credential is meant for (offer; ADR 0022). The preview
      // says which, for the rule as narrowed.
      const grantBox = () => {
        const label = element('label', 'review-grant');
        const input = document.createElement('input');
        input.type = 'checkbox';
        input.checked = false;
        const words = element('span');
        label.append(input, words);
        node.append(label);
        return { label, input, words };
      };
      ({ label: r.grant, input: r.attachInput, words: r.grantText } = grantBox());
      r.attachInput.addEventListener('change', () => { r.attachTouched = true; this.updateReview(r); });
      ({ label: r.offerGrant, input: r.offerInput, words: r.offerText } = grantBox());
      r.offerInput.addEventListener('change', () => this.updateReview(r));
      const diff = element('details', 'review-diff');
      r.diff = element('pre', 'review-diff-body');
      diff.append(element('summary', '', t('review.diff')), r.diff);
      r.error = element('p', 'panel-error review-error');
      r.error.setAttribute('role', 'alert');
      const actions = element('div', 'review-actions');
      r.approve = button('button-start', t('policy.approve'), () => this.approveReview(r));
      if (p.rejected) actions.append(button('button-subtle', t('common.close'), () => this.closeRejected()), r.approve);
      else {
        r.reason = element('input', 'text-input review-reason');
        r.reason.type = 'text';
        r.reason.maxLength = 500;
        r.reason.placeholder = t('review.reason');
        r.reason.setAttribute('aria-label', t('review.reason'));
        r.reject = button('button-disconnect', t('review.reject'), () => this.rejectReview(r));
        actions.append(r.reason, r.reject, r.approve);
      }
      node.append(diff, r.error, actions);
      r.node = node;
      return r;
    }

    // The parts of the opened proposal that follow its checkboxes, the host
    // checks and the preview.
    updateReview(r) {
      const p = r.p;
      const skip = approveLogic.uninspectedHosts(p, r.rows);
      for (const { input, label, row } of r.inputs) {
        const covered = row.kind === 'rule' && skip.has(row.host);
        label.dataset.off = String(!row.checked || covered);
        input.disabled = this.mutating || covered;
      }
      const grants = r.preview?.grants || { attach: p.attach, offer: p.offer };
      const grantKey = JSON.stringify(grants) + window.IwatoI18n.language();
      if (r.grantKey !== grantKey) {
        r.grantKey = grantKey;
        const words = (list, note) => {
          const out = element('span', '', t('review.token', { provider: [...new Set(list.map((a) => a.provider))].join(', ') }));
          out.append(element('small', '', t(note, { where: list.map((a) => a.host + a.path).join(', ') })));
          return out;
        };
        // Declining an endpoint as broad as a bound one needs a narrower path.
        r.grantText.replaceChildren(words(grants.attach, grants.attach.some((a) => a.required) ? 'review.token.required' : 'review.token.note'));
        r.offerText.replaceChildren(words(grants.offer, 'review.token.offer'));
      }
      r.grant.hidden = !grants.attach.length;
      r.offerGrant.hidden = !grants.offer.length;
      if (!r.attachTouched) r.attachInput.checked = grants.attach.length > 0;
      const built = approveLogic.reviewScope(p, r.rows, { attach: grants.attach.length ? r.attachInput.checked : null, offer: grants.offer.length > 0 && r.offerInput.checked });
      r.built = built;
      const { warns, risk } = this.reviewWarnings(p, r.rows);
      const key = JSON.stringify(warns);
      if (r.warnKey !== key) {
        r.warnKey = key;
        r.warns.replaceChildren(...warns.map((w) => {
          const box = element('div', 'review-warn');
          box.dataset.level = w.level;
          const words = element('span', '', w.text);
          if (w.detail) words.append(element('small', '', w.detail));
          box.append(element('span', 'review-warn-icon', { red: '!', amber: '▲', ok: '✓', wait: '…' }[w.level]), words);
          return box;
        }));
      }
      this.previewReview(r);
      // A proposal the page cannot show whole is approved only narrowed.
      const unshown = p.unshown.length && built.scope && !built.scope.rules ? window.IwatoRefusals.unshown(p.unshown) : '';
      const error = built.error || unshown || risk.error || r.preview?.error || '';
      if (r.error.textContent !== error) errorContent(r.error, error, r.preview?.raw || '');
      r.error.hidden = !error;
      const off = this.mutating || !state.authorized;
      // Not before its first preview: the proposal that follows an approval
      // takes that one's place, so a double tap must not approve it unseen.
      r.approve.disabled = off || Boolean(error) || !r.preview;
      if (r.reject) r.reject.disabled = off;
      r.attachInput.disabled = r.offerInput.disabled = this.mutating;
    }

    // A proposal's warnings as its rows stand, red first, the facts last,
    // and the endpoints' risks.
    reviewWarnings(p, rows) {
      const risk = approveLogic.risks({ endpoints: p.endpoints, wide: rows.some((x) => x.kind === 'l4' && x.checked), listenPort: policyGuard.listenPort, gateways: policyGuard.gateways });
      const warns = [];
      for (const host of [...new Set(p.endpoints.map((e) => e.host).filter(Boolean))]) {
        const c = this.hostChecks.get(host);
        if (c) warns.push(...approveLogic.hostWarnings(c));
        else warns.push({ level: 'wait', text: t('review.checking', { host }), detail: '', host });
      }
      warns.push(...approveLogic.rowWarnings(rows));
      for (const x of p.allowedIps) warns.push({ level: 'amber', text: t('policy.approve.internal', { host: x.host || t('policy.anyHost'), ips: allowedIPsLabel(x.host, x.ips) }), detail: '' });
      for (const line of risk.lines) warns.push({ level: line === risk.error ? 'red' : 'amber', text: line, detail: '' });
      const order = { red: 0, amber: 1, wait: 2, ok: 3 };
      warns.sort((a, b) => order[a.level] - order[b.level]);
      return { warns, risk };
    }

    // The rule the approval writes, as policy.yaml will hold it, read from
    // the server once the checkboxes settle; it also says when OpenShell
    // would refuse it.
    previewReview(r) {
      if (!r.built?.scope || this.mutating || !state.authorized) return;
      const body = { requestId: r.p.id, digest: r.p.digest, scope: r.built.scope };
      const key = JSON.stringify(body);
      if (r.previewKey === key) return;
      r.previewKey = key;
      clearTimeout(r.previewTimer);
      r.previewTimer = setTimeout(async () => {
        let preview;
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/proposals/preview', { method: 'POST', body: JSON.stringify(body), timeoutMs: 30000 });
          preview = { yaml: text(data?.yaml, 100000), error: '', grants: { attach: credentialList(data?.attach), offer: credentialList(data?.offer) } };
        } catch (error) {
          preview = { yaml: '', error: error.message, raw: error.raw || '' };
        }
        if (this.disposed || this[r.slot] !== r || r.previewKey !== key) return;
        // A refusal keeps the credentials the last preview said.
        r.preview = preview.grants ? preview : { ...preview, grants: r.preview?.grants };
        const lines = preview.yaml ? ['network_policies:', ...preview.yaml.replace(/\n$/, '').split('\n').map((l) => '+   ' + l)] : [];
        r.diff.replaceChildren(...lines.map((l, i) => element('span', i ? 'diff-add' : 'diff-ctx', l + '\n')));
        this.updateReview(r);
      }, 250);
    }

    async approveReview(r) {
      if (!r.built?.scope || this.mutating || !state.authorized) return;
      const body = { requestId: r.p.id, digest: r.p.digest, scope: r.built.scope };
      if (r.p.rejected) await this.post('/proposals/approve', body, t('policy.approve.done'));
      else await this.sendApproval([r.p.id], '/proposals/approve', body, () => t('policy.approve.done'));
    }

    // An approval holds nothing back: the proposals sent leave the list at
    // once and the owner goes on with the others, now and while the sandbox
    // loads the change (nothing waits for that). The server's policy lock
    // takes the requests in turn. done words the answer.
    async sendApproval(ids, path, body, done) {
      if (this.disposed || !state.authorized) return;
      for (const id of ids) this.approving.add(id);
      this.decide(ids);
      this.generation += 1;
      this.showActionError('');
      this.dropApproving();
      this.render();
      try {
        // Longer than a batch ahead in the server's queue.
        const result = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + path, { method: 'POST', body: JSON.stringify(body), timeoutMs: 150000 });
        const note = done(result);
        this.done.textContent = note;
        this.done.hidden = !note;
        clearTimeout(this.doneTimer);
        this.doneTimer = setTimeout(() => { this.done.hidden = true; }, 30000);
      } catch (error) {
        this.showActionError(error.status === 400 || error.status === 409 ? error.message : t('policy.unknownResult', { message: error.message }), error.raw);
        if (error.status === 401 || error.status === 403) invalidateSession();
        if (error.status === 400 || error.status === 409) for (const id of ids) this.decided.delete(id);
      } finally {
        for (const id of ids) this.approving.delete(id);
        this.actedAt = Date.now();
        this.storeAt = -1;
        // A read begun before the answer may still list them as waiting.
        this.generation += 1;
        if (!this.disposed) {
          await this.refreshing;
          await this.refresh();
        }
      }
    }

    dropApproving() {
      if (this.snapshot) this.snapshot.pending = this.undecided(this.snapshot.pending);
    }

    undecided(list) {
      return list.filter((p) => !this.approving.has(p.id) && !this.decided.has(p.id));
    }

    // Proposals sent for a decision leave the badges and the line at once
    // (they stay listed as waiting until OpenShell has decided them).
    decide(ids) {
      const until = Date.now() + 120000;
      for (const id of ids) this.decided.set(id, until);
      if (this.waitingAgent) this.waitingAgent = this.undecided(this.waitingAgent);
      this.onChange?.();
    }

    // A refused decision: the proposal waits again.
    forgetDecided(ids) {
      for (const id of ids) this.decided.delete(id);
      if (!this.disposed) this.refresh();
    }

    // A decided proposal counts again once OpenShell stops listing it as
    // waiting (decided here or elsewhere) or after 2 minutes.
    settle(pending) {
      const listed = new Set(pending.map((p) => p.id));
      const now = Date.now();
      for (const [id, until] of this.decided) if (until < now || !listed.has(id)) this.decided.delete(id);
    }

    // A red warning is off unless the owner checked it.
    dangerous(p) {
      return p.endpoints.some((e) => { const c = this.hostChecks.get(e.host); return c && (c.exfil || c.filter === 'blocked'); });
    }

    // Whether a batch can take the proposal as its review starts.
    approvable(p) {
      if (!this.batchable.has(p)) {
        const d = approveLogic.defaults(p);
        const risk = approveLogic.risks({ endpoints: p.endpoints, listenPort: policyGuard.listenPort, gateways: policyGuard.gateways });
        this.batchable.set(p, !d.error && !risk.error && !(p.unshown.length && d.scope && !d.scope.rules));
      }
      return this.batchable.get(p);
    }

    picked(p) {
      const pick = this.picks.get(p.id);
      if (!this.approvable(p)) return false;
      return pick?.digest === p.digest ? pick.on : !this.dangerous(p);
    }

    // すべて選ぶ leaves red ones as they are: each is the owner's own check.
    pickAll(on, items) {
      for (const p of items) {
        if (!this.approvable(p) || (on && this.dangerous(p))) continue;
        this.picks.set(p.id, { digest: p.digest, on });
      }
      this.render();
    }

    // A proposal of the batch as its review starts: what the server would
    // add (a refusal in error) and the warnings.
    async batchEntry(p) {
      const d = approveLogic.defaults(p);
      const entry = { p, scope: d.scope, methods: d.methods, l4: d.l4, kept: d.kept, warns: this.reviewWarnings(p, d.rows).warns.flatMap((w) => w.level !== 'ok' ? [w] : w.note ? [{ level: 'note', text: w.note }] : []), attach: [], offer: [], error: '' };
      try {
        const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/proposals/preview', { method: 'POST', body: JSON.stringify({ requestId: p.id, digest: p.digest, scope: d.scope }), timeoutMs: 30000 });
        entry.attach = credentialList(data?.attach);
        entry.offer = credentialList(data?.offer);
      } catch (error) {
        entry.error = error.message;
      }
      return entry;
    }

    // What the batch's confirmation says of each proposal.
    batchNode(e) {
      const row = element('li', 'review-many-item');
      row.dataset.review = e.p.id;
      row.append(element('p', 'review-many-host', this.proposalWhere(e.p)));
      if (e.error) {
        row.dataset.level = 'red';
        row.append(element('p', 'review-many-line', t('review.many.excluded', { reason: e.error })));
        return row;
      }
      const allowed = [...e.methods, ...e.l4.map((host) => t('review.many.l4', { host })), ...e.kept.map((k) => t('review.many.kept', k))].join(', ');
      const providers = (list) => [...new Set(list.map((a) => a.provider))].join(', ');
      const token = e.attach.length ? t(e.attach.some((a) => a.required) ? 'review.many.tokenRequired' : 'review.many.token', { provider: providers(e.attach) })
        : e.offer.length ? t('review.many.tokenOffer', { provider: providers(e.offer) }) : t('review.many.noToken');
      row.append(element('p', 'review-many-line', t('review.many.allows', { what: allowed })), element('p', 'review-many-line', token));
      row.dataset.token = String(e.attach.length > 0);
      for (const w of e.warns) {
        const line = element('p', 'review-many-warn', w.level === 'wait' ? t('review.many.unknown', { host: w.host }) : w.text);
        line.dataset.level = w.level;
        row.append(line);
      }
      if (e.warns.some((w) => w.level === 'red')) row.dataset.level = 'red';
      return row;
    }

    // The checked proposals, each with its review's starting choices, after
    // a confirmation that lists what they allow.
    async approveMany(list) {
      const items = list.filter((p) => this.picked(p));
      if (!items.length || this.batchChecking || this.mutating || !state.authorized) return;
      this.batchChecking = true;
      this.render();
      const entries = [];
      for (let i = 0; i < items.length; i += 4) entries.push(...await Promise.all(items.slice(i, i + 4).map((p) => this.batchEntry(p))));
      this.batchChecking = false;
      this.render();
      if (this.disposed) return;
      const going = entries.filter((e) => !e.error);
      if (!going.length) {
        this.showActionError(entries.map((e) => this.proposalWhere(e.p) + ': ' + e.error).join('\n'));
        return;
      }
      const details = element('ul', 'review-many');
      details.append(...entries.map((e) => this.batchNode(e)));
      const ok = await askConfirm(t('review.approveMany.confirm', { count: going.length }), { ok: t('review.approveMany.ok'), danger: going.some((e) => e.warns.some((w) => w.level === 'red')), details });
      if (!ok || this.disposed) return;
      const refused = new Map(entries.filter((e) => e.error).map((e) => [e.p.id, this.proposalWhere(e.p) + ': ' + e.error]));
      const body = { approvals: going.map((e) => ({ id: e.p.id, digest: e.p.digest, scope: e.scope })) };
      await this.sendApproval(going.map((e) => e.p.id), '/proposals/approve-many', body, (result) => {
        const skipped = Array.isArray(result?.skipped) ? result.skipped.filter((x) => x && typeof x.id === 'string').slice(0, 50) : [];
        for (const x of skipped) {
          this.decided.delete(x.id);
          const item = items.find((p) => p.id === x.id);
          const parts = { conflicts: validConflicts(x.conflicts), ambiguities: validAmbiguities(x.ambiguities) };
          refused.set(x.id, (item ? this.proposalWhere(item) : x.id) + ': ' + window.IwatoRefusals.message(x.code, x.params, parts, text(x.error, 1000)));
        }
        if (refused.size) this.showActionError(t('review.approveMany.skipped', { count: refused.size }) + '\n' + [...refused.values()].join('\n'));
        const count = going.length - skipped.length;
        return count ? t('review.approveMany.done', { count }) : '';
      });
    }

    async rejectReview(r) {
      if (this.mutating || !state.authorized) return;
      const body = { requestId: r.p.id, digest: r.p.digest };
      const reason = String(r.reason.value || '').trim();
      if (reason) body.reason = reason;
      this.decide([r.p.id]);
      const failed = await this.post('/proposals/reject', body, t('policy.reject.done'));
      if (failed && (failed.status === 400 || failed.status === 409)) this.forgetDecided([r.p.id]);
    }

    // Every proposal of a list, rejected one by one after a confirmation.
    async rejectAll(items, kind) {
      if (this.mutating || !state.authorized || !items.length) return;
      if (!(await askConfirm(t(kind === 'auto' ? 'review.rejectAll.confirmDrafts' : 'review.rejectAll.confirm', { count: items.length, sandbox: JSON.stringify(this.sandbox.name) }), { ok: t('review.rejectAll'), danger: true }))) return;
      const path = '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/proposals/reject';
      const ids = items.map((p) => p.id);
      this.decide(ids);
      const failed = await this.post('', null, t('review.rejectAll.done', { count: items.length }), null, async () => {
        for (const p of items) await api(path, { method: 'POST', body: JSON.stringify({ requestId: p.id, digest: p.digest }), timeoutMs: 40000 });
      });
      if (failed && (failed.status === 400 || failed.status === 409)) this.forgetDecided(ids);
    }

    // The rejected list; the proposal opened in it stays through the
    // renders that change nothing (its keyboard focus, the diff opened).
    renderRejected(data) {
      const all = data?.available ? data.rejected : [];
      const shown = this.allRejected ? all : all.slice(0, 10);
      const open = shown.find((p) => p.id === this.rejectedId);
      if (!open) {
        if (data?.available) this.rejectedId = '';
        this.rejectedReview = null;
      }
      if (open) this.checkHosts(open);
      const review = open ? this.reviewNode('rejectedReview', open) : null;
      const key = JSON.stringify([all.length, shown, this.rejectedId, this.allRejected, this.mutating, state.authorized, window.IwatoI18n.language(), formatTime(0)]);
      if (key === this.rejectedKey) return;
      this.rejectedKey = key;
      const focused = review?.contains(document.activeElement) ? document.activeElement : null;
      this.rejected.replaceChildren();
      if (!all.length) return;
      this.rejected.append(element('h4', 'policy-sec-title', t('policy.rejected.title', { count: all.length })));
      for (const p of shown) this.rejected.append(this.proposalNode(p, p === open ? review : null));
      if (all.length > 10) {
        this.rejected.append(button('button-subtle policy-more-rejected', this.allRejected ? t('policy.rejected.fewer') : t('policy.rejected.more', { count: all.length - 10 }), () => { this.allRejected = !this.allRejected; this.render(); }));
      }
      focused?.focus();
    }

    openRejected(p) {
      if (this.mutating || !state.authorized) return;
      this.rejectedId = p.id;
      this.render();
      this.rejectedReview?.node.scrollIntoView?.({ block: 'nearest' });
    }

    closeRejected() {
      this.rejectedId = '';
      this.render();
    }

    renderOpenNetwork(data) {
      const show = Boolean(data && (data.available || data.notCreated));
      const on = Boolean(data?.openNetwork);
      const drifted = this.store?.state === 'drift';
      const key = show ? JSON.stringify([on, drifted, this.mutating, state.authorized, window.IwatoI18n.language()]) : '';
      if (key === this.openNetworkKey) return;
      this.openNetworkKey = key;
      this.openNetworkBox.hidden = !show;
      this.openNetworkBox.replaceChildren();
      if (!show) return;
      this.openNetworkBox.dataset.enabled = String(on);
      const head = element('div', 'policy-open-network-head');
      const title = element('h4', 'policy-sec-title', t('policy.openNetwork.title'));
      const badge = element('span', 'policy-src policy-open-network-state', t(on ? 'policy.openNetwork.on' : 'policy.openNetwork.off'));
      badge.dataset.source = on ? 'open-network' : 'hand';
      const toggle = button(on ? 'button-subtle' : 'button-start', t(on ? 'policy.openNetwork.disable' : 'policy.openNetwork.enable'), () => this.setOpenNetwork(!on));
      toggle.disabled = this.mutating || !state.authorized || drifted;
      head.append(title, badge, toggle);
      const note = element('p', 'panel-meta', t(on ? 'policy.openNetwork.noteOn' : 'policy.openNetwork.noteOff'));
      this.openNetworkBox.append(head, note);
    }

    async setOpenNetwork(enabled) {
      if (this.mutating || !state.authorized) return;
      const ok = await askConfirm(t(enabled ? 'policy.openNetwork.confirmOn' : 'policy.openNetwork.confirmOff', { sandbox: JSON.stringify(this.sandbox.name) }),
        { ok: t(enabled ? 'policy.openNetwork.enable' : 'policy.openNetwork.disable'), danger: !enabled });
      if (!ok) return;
      await this.post('/policy/open-network', { enabled }, t(enabled ? 'policy.openNetwork.doneOn' : 'policy.openNetwork.doneOff') + t('policy.applySoon'), (result) => {
        if (result?.onCreate) this.done.textContent = t(enabled ? 'policy.openNetwork.doneOnCreate' : 'policy.openNetwork.doneOffCreate');
      });
    }

    renderPolicy(policy) {
      this.filterBox.hidden = !policy?.rules.length && !this.snapshot?.unlinked?.length;
      // A large policy takes long to build, and the tab re-reads it every
      // few seconds: rebuilt only when what it shows changed.
      const changes = this.snapshot?.changes || [];
      const shown = changes.map((c) => {
        const st = this.changeState(c, policy);
        const seen = this.appliedSeen?.get(c.version);
        return st === 'applied' ? (seen === undefined || Date.now() - seen <= 9000 ? 'fading' : 'gone') : st;
      });
      const key = policy ? JSON.stringify([policy, changes, shown, this.snapshot?.unlinked, this.mutating, state.authorized, [...this.opened],
        this.sandbox.status, window.IwatoI18n.language(), formatTime(0)]) : '';
      if (key === this.policyKey) {
        for (const [b, version] of this.fading) b.style.opacity = this.appliedOpacity(version);
        return;
      }
      this.policyKey = key;
      this.fading = [];
      this.current.replaceChildren();
      if (!policy) return;
      const loadState = policy.loadError ? t('policy.load.failed', { error: policy.loadError }) : policy.loaded ? t('policy.load.loaded') : this.sandbox.status === 'running' ? t('policy.load.waiting') : t('policy.load.onStart');
      const head = element('div', 'policy-current-head');
      const add = button('button-subtle', t('policy.addRule'), () => this.addEndpoint(null));
      const history = button('button-subtle', t('policy.history'), () => this.openHistory());
      const presets = button('button-subtle', t('policy.presets'), () => this.openPresets());
      for (const b of [history, presets]) b.setAttribute('aria-haspopup', 'dialog');
      this.dialogOpeners = new Map([[this.history, history], [this.presets, presets]]);
      add.disabled = this.mutating || !state.authorized;
      const unlinked = this.snapshot?.unlinked || [];
      const title = element('h4', 'policy-sec-title policy-current-title', t('policy.current.title', { count: policy.rules.length }));
      head.append(title, add, presets, history);
      const meta = element('p', 'panel-meta', t('policy.version', { version: policy.version }) + ' · ' + loadState);
      // On a phone the rules fold to a line each: what waits, at a glance.
      const counts = element('p', 'panel-meta policy-counts');
      const waiting = (this.snapshot?.changes || []).filter((c) => ['pending', 'on-start'].includes(this.changeState(c, policy))).length;
      counts.textContent = [waiting && t('policy.counts.waiting', { count: waiting }), unlinked.length && t('policy.counts.unlinked', { count: unlinked.length })].filter(Boolean).join(' · ');
      counts.hidden = !counts.textContent;
      this.current.append(head, meta, counts);
      this.current.append(...this.ruleNodes(policy, true));
      for (const u of unlinked) this.current.append(this.unlinkedNode(u));
      this.applyFilter();
      // A change whose rule is gone (or unknown) shows on the header.
      const names = new Set(policy.rules.map((r) => r.name));
      for (const c of this.snapshot?.changes || []) {
        if (names.has(c.rule)) continue;
        const badge = this.changeBadge(c, policy);
        if (badge) meta.append(badge);
      }
    }

    // An approved proposal whose rule was taken out by hand: OpenShell
    // keeps it approved, so the same request is not proposed again.
    unlinkedNode(u) {
      const row = element('div', 'policy-rule policy-unlinked');
      const head = element('div', 'policy-current-head');
      head.append(element('p', 'policy-rule-name', u.rule + ' — ' + (u.ruleExists ? t('policy.unlinked.noBinary') : t('policy.unlinked.noRule'))));
      const restore = button('button-subtle', t('policy.unlinked.restore'), () => this.undo(u, null, true));
      restore.disabled = this.mutating || !state.authorized;
      head.append(restore);
      const what = (u.binaries[0] || '') + ' → ' + u.endpoints.map((e) => e.host + ':' + e.ports.join(',')).join(', ');
      row.searchText = (u.rule + '\n' + what).toLowerCase();
      row.append(head, element('p', 'panel-meta policy-unlinked-text', t('policy.unlinked.text', { what, time: clockTime(u.decidedAt, true) })));
      return row;
    }

    // The rules as rows; editable ones have buttons to take each piece out
    // (the last of a kind goes with its endpoint or rule) and to add more.
    // A provider's rule is read-only; one from approved proposals is
    // undone proposal by proposal, not taken out.
    ruleNodes(policy, editable) {
      if (!policy.rules.length) return [element('p', 'panel-meta', t('policy.rules.none'))];
      const off = this.mutating || !state.authorized;
      // removeLabel: the remove button's accessible name.
      const line = (className, label, remove, removeLabel) => {
        const row = element('div', 'policy-line ' + className);
        row.append(element('span', '', label));
        if (remove) {
          const x = button('button-subtle button-icon', '×', remove);
          x.setAttribute('aria-label', removeLabel);
          x.disabled = off;
          row.append(x);
        }
        return row;
      };
      const base = (path) => path === '/**' ? t('policy.allPrograms') : path.slice(path.lastIndexOf('/') + 1);
      return (policy.rules || []).map((r) => {
        const edits = editable && r.source !== 'provider';
        const chunks = r.chunks || [];
        const row = element('div', 'policy-rule');
        row.dataset.rule = r.name;
        row.dataset.source = r.source || 'hand';
        row.searchText = [r.name, r.provider?.name, ...r.presets.map(presetName), ...r.binaries, ...r.endpoints.flatMap((e) =>
          [e.host + ':' + e.ports.join(','), e.path, e.credential, ...e.rules.concat(e.deny).map((x) => x.method + ' ' + x.path)])].filter(Boolean).join('\n').toLowerCase();
        row.dataset.open = String(this.opened.has(r.name));
        const head = element('div', 'policy-current-head');
        // The name, where it came from, and the latest change made to it
        // (until a while after it is loaded).
        const title = element('div', 'policy-rule-title');
        title.append(element('p', 'policy-rule-name', r.name));
        if (r.source === 'open-network') {
          const tag = element('span', 'policy-src', t('policy.src.openNetwork'));
          tag.dataset.source = 'open-network';
          title.append(tag);
        } else if (r.source === 'provider') {
          const tag = element('span', 'policy-src', r.provider ? t('policy.src.providerNamed', { name: r.provider.name + (r.provider.label ? ' (' + r.provider.label + ')' : '') }) : t('policy.src.provider'));
          tag.dataset.source = 'provider';
          title.append(tag);
        } else if (r.presets.length) {
          const tag = element('span', 'policy-src', t('policy.src.preset', { name: window.IwatoI18n.list(r.presets.map(presetName)) }));
          tag.dataset.source = 'preset';
          title.append(tag);
        } else if (editable && !chunks.length) {
          const tag = element('span', 'policy-src', t('policy.src.hand'));
          tag.dataset.source = 'hand';
          title.append(tag);
        }
        // Endpoints that carry a provider's credential (credential_binding).
        const bound = r.endpoints.filter((e) => e.credential);
        for (const name of [...new Set(bound.map((e) => e.credential))]) {
          const tag = element('span', 'policy-src', t('policy.src.credential', { name }));
          tag.dataset.source = 'provider-host';
          tag.title = t('policy.src.credential.title', { name, hosts: [...new Set(bound.filter((e) => e.credential === name).map((e) => e.host + e.path))].join(', ') });
          title.append(tag);
        }
        const change = editable ? (this.snapshot?.changes || []).filter((c) => c.rule === r.name).at(-1) : null;
        const badge = change && this.changeBadge(change, policy);
        if (badge) title.append(badge);
        head.append(title);
        if (edits) {
          if (r.source !== 'open-network') {
            const addTo = button('button-subtle policy-addto', t('policy.addEndpoint'), () => this.addEndpoint(r));
            addTo.disabled = off;
            head.append(addTo);
          }
          if (!chunks.length) {
            const remove = button('button-subtle', t('policy.remove'), () => this.edit('remove', { rule: r.name }, t('policy.remove.rule.confirm', { rule: r.name }), t('policy.remove.rule.effect')));
            remove.disabled = off;
            remove.setAttribute('aria-label', t('policy.remove.rule', { rule: r.name }));
            head.append(remove);
          }
        }
        if (editable) {
          // Folded on a phone: open it, or undo its one proposal from here.
          const open = button('button-subtle policy-open', this.opened.has(r.name) ? t('common.close') : t('policy.open'), () => {
            if (this.opened.has(r.name)) this.opened.delete(r.name); else this.opened.add(r.name);
            this.render();
          });
          open.setAttribute('aria-label', t(this.opened.has(r.name) ? 'policy.close.rule' : 'policy.open.rule', { rule: r.name }));
          head.append(open);
          if (chunks.length === 1) {
            const quick = button('button-subtle policy-quick', t('policy.undo'), () => this.undo(chunks[0], r, false));
            quick.disabled = off;
            quick.setAttribute('aria-label', t('policy.undo.rule', { rule: r.name }));
            head.append(quick);
          }
        }
        row.append(head);
        // The folded line (a phone shows it instead of the body).
        const hosts = r.endpoints.map((e) => e.host || t('policy.anyHost'));
        const audited = r.endpoints.filter((e) => e.enforcement === 'audit').reduce((n, e) => n + e.observed.length, 0);
        const denied = r.endpoints.reduce((n, e) => n + e.denied.length, 0);
        const fold = (r.binaries.length ? r.binaries.map(base).join(', ') : t('policy.allPrograms')) + ' → ' + hosts[0] + (hosts.length > 1 ? t('policy.more', { count: hosts.length - 1 }) : '') +
          (r.endpoints.some((e) => e.enforcement === 'audit') ? t('policy.fold.audit', { count: audited }) : '') + (denied ? t('policy.fold.denied', { count: denied }) : '') + (chunks.length ? (chunks.length > 1 ? t('policy.fold.proposals', { count: chunks.length }) : t('policy.fold.proposal')) : '');
        if (editable) row.append(element('p', 'panel-meta policy-rule-fold', fold));
        const body = element('div', 'policy-rule-body');
        if (r.source === 'provider') body.append(element('p', 'panel-meta policy-provider-note', t('policy.provider.note')));
        for (const c of chunks) {
          const chunk = element('div', 'policy-chunk');
          // Approvals are for every program (ADR 0022): the proposing one is named.
          const what = c.binaries.includes('/**') ? c.binary : (c.binaries.join(', ') || c.binary);
          const from = element('span', 'policy-src', t('policy.src.proposal'));
          from.dataset.source = c.source;
          chunk.append(from, element('span', 'policy-chunk-text', what + (c.intent ? ' ' + t('policy.quote', { text: c.intent }) : '') + ' · ' + t('policy.chunk.approvedAt', { time: clockTime(c.decidedAt, true) })));
          if (edits) {
            const undo = button('button-subtle', t('policy.undo'), () => this.undo(c, r, false));
            undo.disabled = off;
            undo.setAttribute('aria-label', t('policy.undo.proposal', { binary: c.binary || c.binaries[0] || '' }));
            chunk.append(undo);
          }
          body.append(chunk);
        }
        // Programs from proposals show on their lines; the rest (by hand)
        // come out one by one.
        const claimed = new Set(chunks.flatMap((c) => [c.binary, ...c.binaries]).filter((b) => b !== '/**'));
        if (!r.binaries.length) body.append(line('policy-binary', t('policy.allPrograms')));
        for (const b of r.binaries) {
          if (claimed.has(b)) continue;
          body.append(line('policy-binary', b === '/**' ? t('policy.allPrograms') : b, edits && r.binaries.length > 1 && (() => this.edit('remove-binary', { rule: r.name, binary: b }, t('policy.remove.binary.confirm', { rule: r.name, binary: b }), t('policy.remove.binary.effect'))), t('policy.remove.binary', { binary: b })));
        }
        for (const e of r.endpoints) {
          const where = (e.host || t('policy.anyHost')) + (e.ports.length ? ':' + e.ports.join(',') : '') + (e.path ? ' ' + e.path : '');
          const target = { rule: r.name, host: e.host, ports: e.ports };
          const endpoint = element('div', 'policy-endpoint');
          endpoint.append(line('policy-host', where + (e.inspect ? t('policy.inspect', { mode: e.enforcement === 'audit' ? t('policy.inspect.audit') : t('policy.inspect.enforce') }) : t('policy.inspect.none')),
            edits && r.endpoints.length > 1 && (() => this.edit('remove-endpoint', target, t('policy.remove.endpoint.confirm', { rule: r.name, where }), t('policy.remove.endpoint.effect'))), t('policy.remove.endpoint', { where })));
          if (r.source === 'open-network') endpoint.append(line('policy-allowed-ips', t('policy.openNetwork.summary')));
          else if (e.allowedIps.length) endpoint.append(line('policy-allowed-ips', allowedIPsLabel(e.host, e.allowedIps)));
          if (e.access) endpoint.append(line('policy-allow', accessLabel(e.access) || e.access));
          for (const x of e.rules) {
            const label = (x.method === '*' ? t('policy.method.all') : x.method) + ' ' + pathLabel(x.path);
            endpoint.append(line('policy-allow', label, edits && (e.rules.length > 1 || e.access) && (() => this.edit('remove-allow', { ...target, rules: [x] }, t('policy.remove.allow.confirm', { where, label }), t('policy.remove.allow.effect'))), t('policy.remove.allow', { label })));
          }
          for (const x of e.deny) endpoint.append(line('policy-deny', t('policy.deny', { what: (x.method === '*' ? t('policy.method.all') : x.method) + ' ' + pathLabel(x.path) })));
          if (edits && e.inspect) {
            const more = button('button-subtle policy-more', t('policy.addAllow'), () => this.addAllow(r, e));
            more.disabled = off;
            endpoint.append(more);
          }
          // A provider's credential on this endpoint, or off it (ADR 0022).
          if (edits && (e.credential || e.offer)) {
            const provider = e.credential || e.offer;
            const toggle = button('button-subtle policy-binding', t(e.credential ? 'policy.binding.remove' : 'policy.binding.add', { provider }), () => this.setBinding(r, e, e.credential ? '' : provider));
            toggle.disabled = off;
            endpoint.append(toggle);
          }
          if (edits && e.enforcement === 'audit') endpoint.append(this.observedNode(r, e, off));
          if (editable && e.denied.length) endpoint.append(this.deniedNode(r, e, off));
          body.append(endpoint);
        }
        row.append(body);
        return row;
      });
    }

    // An audited endpoint lets everything through and only logs it: the
    // requests it logged, to enforce it with the chosen ones. They are
    // read from the sandbox's log through the gateway (its last 2000
    // lines), never kept.
    observedNode(rule, e, off) {
      const box = element('div', 'policy-observed');
      const where = e.host + ':' + e.ports.join(',');
      box.append(element('p', 'panel-meta', e.observed.length
        ? t('policy.observed') : t('policy.observed.none')));
      const picks = e.observed.map((x) => {
        const row = element('label', 'policy-observed-item');
        const check = document.createElement('input');
        check.type = 'checkbox';
        check.checked = true;
        check.disabled = off;
        row.append(check, element('span', '', x.method + ' ' + pathLabel(x.path)), element('span', 'panel-meta', '×' + x.count + (x.binary ? ' · ' + x.binary : '') + ' · ' + formatTime(Math.floor(x.last / 1000))));
        box.append(row);
        return { check, rule: { method: x.method, path: x.path } };
      });
      const enforce = button('button-start', t('policy.enforce'), async () => {
        if (this.mutating || !state.authorized) return;
        const seed = picks.filter((p) => p.check.checked).map((p) => p.rule);
        const rules = await askAllow(t('policy.enforce.confirm', { rule: rule.name, where }), seed, t('policy.enforce.ok'));
        if (rules?.length) this.send('enforce', { rule: rule.name, host: e.host, ports: e.ports, rules }, t('policy.enforce.done'));
      });
      enforce.disabled = off;
      box.append(enforce);
      return box;
    }

    // Requests the endpoint denied (and still would), and programs its rule
    // refused: OpenShell makes no proposal for a denied method or path
    // (the agent is to propose, and may not). Read from the sandbox's log
    // through the gateway (its last 2000 lines), never kept. A provider's
    // rule cannot change: a rule by hand for the same host takes them
    // instead.
    deniedNode(rule, e, off) {
      const box = element('div', 'policy-denied');
      const where = e.host + ':' + e.ports.join(',');
      const provider = rule.source === 'provider';
      box.append(element('p', 'panel-meta', t('policy.denied')));
      const reasonLabel = (reason) => {
        if (/ blocked by deny rule$/.test(reason)) return t('policy.denied.denyRule');
        if (/ not permitted by policy$/.test(reason)) return t('policy.denied.notAllowed');
        if (reason === 'no L7 endpoint path matched request') return t('policy.denied.outsidePath');
        return reason;
      };
      const picks = [];
      for (const x of e.denied) {
        const row = element('label', 'policy-denied-item');
        const what = element('div', 'policy-denied-what');
        if (x.kind === 'binary') {
          row.dataset.kind = 'binary';
          what.append(element('span', '', t('policy.program', { binary: x.binary })), element('span', 'panel-meta', '×' + x.count + ' · ' + formatTime(Math.floor(x.last / 1000))));
          what.append(element('span', 'panel-meta policy-denied-reason', t('policy.denied.binary')));
          row.append(what);
          box.append(row);
          continue;
        }
        const check = document.createElement('input');
        check.type = 'checkbox';
        const blocked = / blocked by deny rule$/.test(x.reason);
        check.disabled = off || blocked;
        what.append(element('span', '', x.method + ' ' + pathLabel(x.path)), element('span', 'panel-meta', '×' + x.count + (x.binary ? ' · ' + x.binary : '') + ' · ' + formatTime(Math.floor(x.last / 1000))));
        if (x.reason) what.append(element('span', 'panel-meta policy-denied-reason', reasonLabel(x.reason)));
        // Kept checked across the tab's re-reads.
        const key = [rule.name, e.host, e.ports.join(','), x.method, x.path, x.binary].join('\n');
        this.deniedPicked = this.deniedPicked || new Set();
        check.checked = !check.disabled && this.deniedPicked.has(key);
        check.addEventListener('change', () => { if (check.checked) this.deniedPicked.add(key); else this.deniedPicked.delete(key); });
        row.append(check, what);
        box.append(row);
        picks.push({ check, x });
      }
      if (!picks.length) return box;
      const chosen = () => picks.filter((p) => p.check.checked);
      const add = button('button-start', provider ? t('policy.addRule') : t('policy.denied.allow'), async () => {
        if (this.mutating || !state.authorized) return;
        const seed = chosen().map((p) => ({ method: p.x.method, path: p.x.path }));
        if (!seed.length) return;
        if (provider) {
          // The same host by hand: enforcing with methods and paths, as
          // the provider's rule does (OpenShell refuses two rules for one
          // host that inspect differently).
          const programs = [...new Set(chosen().map((p) => p.x.binary).filter(Boolean))];
          const edit = await askPolicyAdd(t('policy.denied.providerAdd', { rule: rule.name, where, sandbox: JSON.stringify(this.sandbox.name) }),
            this.sandbox.name + '\ndenied\n' + rule.name + '\n' + where + '\n' + seed.map((r) => r.method + ' ' + r.path).join('\n'), '',
            { host: e.host, ports: e.ports, binaries: programs.length ? programs : rule.binaries, rules: seed });
          if (edit) this.send('add', edit, t('policy.added'));
          return;
        }
        const preset = e.access ? t('policy.denied.preset', { access: accessLabel(e.access) || e.access, methods: ({ 'read-only': 'GET・HEAD・OPTIONS', 'read-write': 'GET・HEAD・OPTIONS・POST・PUT・PATCH', full: t('policy.access.full') }[e.access] || e.access) }) : '';
        const rules = await askAllow(t('policy.denied.allow.confirm', { rule: rule.name, where, preset }), seed);
        if (rules?.length) this.send('add-allow', { rule: rule.name, host: e.host, ports: e.ports, rules }, t('policy.added'));
      });
      if (provider) add.setAttribute('aria-label', t('policy.denied.addRule.label'));
      const sync = () => { add.disabled = off || !chosen().length; };
      for (const p of picks) p.check.addEventListener('change', sync);
      sync();
      box.append(add);
      return box;
    }

    // The connections and requests refused because no rule names their host,
    // by host and port, each with a way to allow it.
    renderBlocked(list) {
      const off = this.mutating || !state.authorized;
      const key = JSON.stringify([list, off, window.IwatoI18n.language(), formatTime(0)]);
      if (key === this.blockedKey) return;
      this.blockedKey = key;
      this.blocked.hidden = !list.length;
      this.blocked.replaceChildren();
      if (!list.length) return;
      const hosts = new Map();
      for (const b of list) hosts.set(b.host + ':' + b.port, [...(hosts.get(b.host + ':' + b.port) || []), b]);
      this.blocked.append(element('h4', 'policy-sec-title', t('policy.blocked.title', { count: hosts.size })), element('p', 'panel-meta', t('policy.blocked.note')));
      for (const [where, items] of hosts) {
        const box = element('div', 'policy-denied');
        box.append(element('p', 'policy-blocked-where', where));
        for (const b of items.slice(0, 10)) {
          const what = element('div', 'policy-denied-what');
          what.append(element('span', '', b.method ? b.method + ' ' + pathLabel(b.path) : t('policy.blocked.connection')), element('span', 'panel-meta', '×' + b.count + ' · ' + formatTime(Math.floor(b.last / 1000))));
          if (b.reason && b.reason !== 'no_matching_rule') what.append(element('span', 'panel-meta policy-denied-reason', b.reason));
          box.append(what);
        }
        if (items.length > 10) box.append(element('p', 'panel-meta', t('policy.more', { count: items.length - 10 })));
        // A rule changes nothing for these reasons; the form takes no IPv6.
        const curable = items.filter((b) => !b.host.includes(':') && !/^(blocked_ip|unsupported_rule|protected_iwato_port|invalid_)/.test(b.reason));
        if (curable.length) {
          const allow = button('button-start', t('policy.blocked.allow'), () => this.allowBlocked(curable));
          allow.setAttribute('aria-label', t('policy.blocked.allow.label', { where }));
          allow.disabled = off;
          box.append(allow);
        }
        this.blocked.append(box);
      }
    }

    async allowBlocked(items) {
      if (this.mutating || !state.authorized) return;
      const { host, port } = items[0], where = host + ':' + port;
      const rules = items.filter((b) => b.method).slice(0, 16).map((b) => ({ method: b.method, path: b.path }));
      const edit = await askPolicyAdd(t('policy.blocked.allow.confirm', { where, sandbox: JSON.stringify(this.sandbox.name) }), this.sandbox.name + '\nblocked\n' + where + '\n' + rules.map((r) => r.method + ' ' + r.path).join('\n'), '',
        { host, ports: [port], rules, scope: rules.length ? 'rules' : port === 443 || port === 80 ? 'read' : 'all' });
      if (edit) this.send('add', edit, t('policy.added'));
    }

    // The parts of the policy that do nothing, and why.
    renderDropped(list) {
      const off = this.mutating || !state.authorized;
      const key = JSON.stringify([list, off, window.IwatoI18n.language()]);
      if (key === this.droppedKey) return;
      this.droppedKey = key;
      this.dropped.hidden = !list.length;
      this.dropped.replaceChildren();
      if (!list.length) return;
      this.dropped.append(element('h4', 'policy-sec-title', t('policy.dropped.title', { count: list.length })), element('p', 'panel-meta', t('policy.dropped.note')));
      for (const d of list) {
        const box = element('div', 'policy-denied');
        box.append(element('p', 'policy-blocked-where', d.rule + (d.host ? ' · ' + d.host : '')),
          element('p', 'panel-meta policy-denied-reason', d.programs ? t('policy.dropped.programs') : (d.blocked ? t('policy.dropped.blocked') : t('policy.dropped.part')) + d.reason));
        if (d.programs) {
          const any = button('button-start', t('policy.dropped.anyProgram'), async () => {
            if (this.mutating || !state.authorized) return;
            if (await askConfirm(t('policy.dropped.anyProgram.confirm', { rule: d.rule, sandbox: JSON.stringify(this.sandbox.name) }), { ok: t('policy.add.ok') })) this.send('any-program', { rule: d.rule }, t('policy.dropped.done'));
          });
          any.disabled = off;
          box.append(any);
        }
        this.dropped.append(box);
      }
    }

    async addEndpoint(rule) {
      if (this.mutating || !state.authorized) return;
      const text = (rule ? t('policy.addEndpoint.confirm', { rule: rule.name }) : t('policy.addRule.confirm')) + '\n\n' + t('policy.sandboxLine', { name: JSON.stringify(this.sandbox.name) });
      const edit = await askPolicyAdd(text, this.sandbox.name + '\n' + (rule ? rule.name : ''), rule?.name);
      if (edit) this.send('add', edit, t('policy.added'));
    }

    async addAllow(rule, e) {
      if (this.mutating || !state.authorized) return;
      const where = e.host + ':' + e.ports.join(',');
      const rules = await askAllow(t('policy.addAllow.confirm', { rule: rule.name, where }));
      if (rules) this.send('add-allow', { rule: rule.name, host: e.host, ports: e.ports, rules }, t('policy.added'));
    }

    async setBinding(rule, e, provider) {
      if (this.mutating || !state.authorized) return;
      const where = e.host + ':' + e.ports.join(',') + (e.path ? ' ' + e.path : '');
      const question = provider ? t('policy.binding.add.confirm', { provider, where, rule: rule.name }) : t('policy.binding.remove.confirm', { provider: e.credential, where, rule: rule.name });
      if (!(await askConfirm(question, { ok: provider ? t('policy.binding.add.ok') : t('policy.binding.remove.ok'), danger: !provider }))) return;
      this.post('/policy/binding', { rule: rule.name, host: e.host, ports: e.ports, path: e.path, provider }, t('policy.binding.done') + t('policy.applySoon'));
    }

    async edit(op, body, question, effect) {
      if (this.mutating || !state.authorized) return;
      if (!(await askConfirm(question + '\n\n' + t('policy.sandboxLine', { name: JSON.stringify(this.sandbox.name) }) + '\n' + effect, { ok: t('policy.remove'), danger: true }))) return;
      this.send(op, body, t('policy.removed'));
    }

    // Undoing an approved proposal (chunk link c of rule r): its programs
    // go out of the rule and OpenShell puts it back to pending. With
    // restore (an unlinked proposal c), its rule goes back first, so that
    // the undo has it to take out.
    async undo(c, r, restore) {
      if (this.mutating || !state.authorized) return;
      let question;
      if (restore) {
        question = t('policy.restore.confirm', { proposal: (c.binaries[0] || '') + ' → ' + c.endpoints.map((e) => e.host + ':' + e.ports.join(',')).join(', '), rule: c.rule, sandbox: JSON.stringify(this.sandbox.name) });
      } else {
        question = t('policy.undo.confirm', { rule: r.name, binary: c.binary || c.binaries[0], sandbox: JSON.stringify(this.sandbox.name) });
        if (c.removesRule) question += t('policy.undo.removesRule', { rule: r.name });
        else question += t('policy.undo.programs', { binaries: c.binaries.concat(c.binary).filter((b, i, a) => b && a.indexOf(b) === i && r.binaries.includes(b)).join(', ') });
        if (c.removesRule && c.drops.length) question += t('policy.undo.drops', { endpoints: c.drops.join(', ') });
      }
      if (!(await askConfirm(question, { ok: restore ? t('policy.restore.ok') : t('policy.undo'), danger: !restore }))) return;
      this.post('/proposals/' + (restore ? 'restore' : 'undo'), { requestId: c.id }, restore ? t('policy.restore.done') : t('policy.undo.done'));
    }

    async send(op, body, doneText) {
      await this.post('/policy/' + op, body, doneText + t('policy.applySoon'), () => { if (op === 'add') resetPolicyForm(); });
    }

    // One owner action: the page waits for it, then reads the lists again.
    // Resolves to the error when the server refused (null otherwise).
    // run, when given, sends instead (several requests).
    async post(path, body, doneText, succeeded, run) {
      if (this.disposed || this.mutating || !state.authorized) return null;
      let failed = null;
      this.mutating = true;
      this.generation += 1;
      this.showActionError('');
      this.render();
      try {
        const result = run ? await run() : await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + path, { method: 'POST', body: JSON.stringify(body), timeoutMs: 40000 });
        this.done.textContent = doneText;
        succeeded?.(result);
        this.done.hidden = false;
        clearTimeout(this.doneTimer);
        this.doneTimer = setTimeout(() => { this.done.hidden = true; }, 30000);
      } catch (error) {
        failed = error;
        this.showActionError(error.status === 400 || error.status === 409 ? error.message : t('policy.unknownResult', { message: error.message }), error.raw);
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.mutating = false;
        this.actedAt = Date.now();
        // A drift shows (or goes) with what the action did.
        this.storeAt = -1;
        if (!this.disposed) { this.snapshot = null; this.render(); await this.refresh(); }
      }
      return failed;
    }

    // A dialog over the page for the history or the presets (body). The
    // tab's error and done lines move into it while it is open.
    openDialog(body, key) {
      if (this.dialog) return;
      const root = element('section', 'banner banner-pair confirm-panel policy-dialog');
      root.setAttribute('role', 'dialog');
      root.setAttribute('aria-modal', 'true');
      bindAttribute(root, 'aria-label', key);
      root.addEventListener('click', (event) => { if (event.target === root) this.closeDialog(); });
      const inner = element('div', 'login-body');
      const close = bind(button('button-subtle', '', () => this.closeDialog()), 'common.close');
      const main = element('div', 'policy-dialog-main');
      main.append(body);
      inner.append(panelHeader({ key }, close), this.error, this.done, main);
      root.append(inner);
      this.dialog = { root, body, opener: document.activeElement };
      body.hidden = false;
      $('app-shell').append(root);
      close.focus({ preventScroll: true });
    }

    closeDialog() {
      const d = this.dialog;
      if (!d) return;
      this.dialog = null;
      d.body.hidden = true;
      d.root.remove();
      this.status.after(this.error, this.done);
      // The header is rebuilt when the policy changes: its new button then.
      (d.opener?.isConnected ? d.opener : this.dialogOpeners?.get(d.body))?.focus({ preventScroll: true });
    }

    openPresets() {
      this.presetData = null;
      this.openDialog(this.presets, 'presets.title');
      this.renderPresets();
      this.loadPresets();
    }

    async loadPresets() {
      const epoch = this.generation;
      try {
        const [, mine] = await Promise.all([loadPresets(), api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/presets')]);
        if (this.disposed || epoch !== this.generation || this.presets.hidden) return;
        const list = Array.isArray(mine?.presets) ? mine.presets.slice(0, 50) : [];
        this.presetData = list.filter((p) => p && typeof p.id === 'string').map((p) => ({
          id: text(p.id, 60), label: presetName({ id: text(p.id, 60), label: text(p.label, 400) }), missing: p.missing === true,
          params: p.params && typeof p.params === 'object' ? Object.fromEntries(Object.entries(p.params).slice(0, 4).map(([k, v]) => [text(k, 20), text(v, 200)])) : null
        }));
      } catch (error) {
        if (this.disposed || this.presets.hidden) return;
        this.showActionError(t('presets.loadFailed', { message: error.message }));
      }
      this.renderPresets();
    }

    renderPresets() {
      this.presets.replaceChildren();
      if (this.presets.hidden) return;
      if (!this.presetData) { this.presets.append(element('p', 'panel-meta', t('common.loading'))); return; }
      const busy = this.mutating || !state.authorized;
      this.presets.append(element('h4', 'policy-sub-title', t('presets.applied')));
      if (this.presetData.length) {
        for (const p of this.presetData) {
          const row = element('div', 'policy-preset');
          const remove = button('button-subtle', t('policy.remove'), () => this.removePreset(p));
          remove.disabled = busy;
          row.append(element('span', '', p.label + (p.missing ? t('presets.missing') : '')), remove);
          this.presets.append(row);
        }
      } else {
        this.presets.append(element('p', 'panel-meta', t('presets.none')));
      }
      const applied = (preset) => this.presetData.some((p) => p.id === preset.id && !preset.params.length);
      this.presets.append(element('h4', 'policy-sub-title', t('presets.available')));
      for (const preset of presetView.presets) {
        if (applied(preset)) continue;
        const row = element('div', 'policy-preset policy-preset-choice');
        const inputs = presetParamInputs(preset);
        const apply = button('button-subtle', t('presets.apply'), () => this.applyPreset(preset, inputs));
        apply.disabled = busy;
        const what = element('div', 'policy-preset-what');
        what.append(element('span', '', preset.label + (preset.source === 'user' ? t('presets.mineFile', { file: preset.file }) : '')), element('span', 'panel-meta', preset.note), element('span', 'panel-meta', t('presets.hosts', { hosts: preset.hosts.join(', ') })));
        row.append(what, ...inputs, apply);
        this.presets.append(row);
      }
      for (const e of presetView.errors) this.presets.append(element('p', 'panel-meta preset-error', t('presets.unreadable', { file: e.file, error: window.IwatoI18n.serverError(e.code, e.params, e.error) })));
      this.renderPresetFiles();
    }

    // The owner's presets as YAML (files in the folder next to iwato.json).
    renderPresetFiles() {
      const ed = presetView.folder ? this.presetEditor : null;
      const area = keepCode(this, 'presetCode', ed, () => ({ value: ed.yaml, label: t('presets.files.yamlLabel', { file: ed.file || t('presets.files.new') }), className: 'preset-yaml-editor', onChange: (v) => { ed.yaml = v; } }));
      if (!presetView.folder) return;
      const box = element('div', 'preset-files');
      box.append(element('h5', 'policy-sub-title', t('presets.files.title')),
        element('p', 'panel-meta', t('presets.files.note', { folder: presetView.folder })));
      const files = [...new Set(presetView.presets.filter((p) => p.source === 'user').map((p) => p.file).concat(presetView.errors.map((e) => e.file)))].filter(Boolean);
      const busy = !state.authorized;
      for (const file of files) {
        const row = element('div', 'policy-preset');
        const edit = button('button-subtle', t('presets.files.edit'), () => this.openPresetFile(file));
        edit.setAttribute('aria-label', t('presets.files.editLabel', { file }));
        edit.disabled = busy;
        row.append(element('span', '', file), edit);
        box.append(row);
      }
      const add = button('button-subtle', t('presets.files.new'), () => { this.presetEditor = { file: '', yaml: presetTemplate(), error: '' }; this.renderPresets(); });
      add.disabled = busy;
      box.append(add);
      if (ed) {
        const form = element('div', 'preset-editor');
        const err = element('p', 'panel-meta preset-error', ed.error);
        err.setAttribute('role', 'alert');
        err.hidden = !ed.error;
        const actions = element('div', 'login-form');
        const save = button('button-primary', t('common.save'), () => this.savePresetFile());
        save.disabled = busy || ed.saving;
        actions.append(save);
        if (ed.file) actions.append(button('button-subtle', t('common.delete'), () => this.deletePresetFile(ed.file)));
        actions.append(button('button-subtle', t('common.close'), () => { this.presetEditor = null; this.renderPresets(); }));
        form.append(element('strong', '', ed.file || t('presets.files.new')), area.dom, err, actions);
        box.append(form);
      }
      this.presets.append(box);
      area?.refresh();
    }

    async openPresetFile(file) {
      try {
        const data = await api('/api/presets/user/' + encodeURIComponent(file));
        this.presetEditor = { file, yaml: text(data?.yaml, 300000), error: '' };
      } catch (error) {
        this.presetEditor = { file, yaml: '', error: t('presets.files.readFailed', { message: error.message }) };
      }
      this.renderPresets();
    }

    async savePresetFile() {
      const ed = this.presetEditor;
      if (!ed || ed.saving || !state.authorized) return;
      ed.saving = true;
      ed.error = '';
      this.renderPresets();
      try {
        await api('/api/presets/user' + (ed.file ? '/' + encodeURIComponent(ed.file) : ''), { method: ed.file ? 'PUT' : 'POST', body: JSON.stringify({ yaml: ed.yaml }) });
        this.presetEditor = null;
        await this.loadPresets();
        this.done.textContent = t('presets.files.saved');
        this.done.hidden = false;
        return;
      } catch (error) {
        ed.error = t('presets.files.saveFailed', { message: error.message });
      } finally {
        ed.saving = false;
      }
      this.renderPresets();
    }

    async deletePresetFile(file) {
      if (!state.authorized) return;
      if (!(await askConfirm(t('presets.files.delete.confirm', { file }), { ok: t('common.delete'), danger: true }))) return;
      try {
        await api('/api/presets/user/' + encodeURIComponent(file), { method: 'DELETE' });
        this.presetEditor = null;
      } catch (error) {
        if (this.presetEditor) this.presetEditor.error = t('presets.files.deleteFailed', { message: error.message });
      }
      await this.loadPresets();
    }

    async applyPreset(preset, inputs) {
      if (this.mutating || !state.authorized) return;
      const ref = presetRef(preset, inputs);
      const values = typeof ref === 'string' ? '' : ' (' + Object.values(ref.params).join(', ') + ')';
      const withRequired = [preset];
      for (const p of withRequired) {
        for (const id of p.requires) {
          const other = presetView.presets.find((x) => x.id === id);
          if (other && !withRequired.includes(other) && !this.presetData.some((x) => x.id === id)) withRequired.push(other);
        }
      }
      const hosts = [...new Set(withRequired.flatMap((p) => p.hosts))].join(', ');
      if (!(await askConfirm(t('presets.apply.confirm', { preset: preset.label + values, sandbox: JSON.stringify(this.sandbox.name), hosts }), { ok: t('presets.apply') }))) return;
      await this.post('/presets/apply', ref, t('presets.apply.done'));
      this.loadPresets();
    }

    async removePreset(p) {
      if (this.mutating || !state.authorized) return;
      if (!(await askConfirm(t('presets.remove.confirm', { preset: p.label, sandbox: JSON.stringify(this.sandbox.name) }), { ok: t('policy.remove'), danger: true }))) return;
      await this.post('/presets/remove', p.params ? { id: p.id, params: p.params } : p.id, t('presets.remove.done'), (result) => {
        if (result?.kept?.length) this.done.textContent = t('presets.remove.kept', { rules: result.kept.map((k) => text(k, 200)).join(', ') });
      });
      this.loadPresets();
    }

    // The latest revision's network_policies, to edit, and the rest read-only.
    async loadYAML() {
      const token = (this.yamlLoading = {});
      this.renderYAML();
      let ed;
      try {
        const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/policy/yaml');
        const yaml = text(data?.yaml, 300000);
        ed = { version: Number(data?.version) || 0, yaml, original: yaml, fixed: text(data?.fixed, 20000), error: '' };
      } catch (error) {
        ed = { version: 0, yaml: '', original: '', fixed: '', error: t('policy.yaml.loadFailed', { message: error.message }) };
      }
      if (this.disposed || this.yamlLoading !== token) return;
      this.yamlLoading = null;
      this.yamlEd = ed;
      this.renderYAML();
      this.renderSegments();
    }

    // Reads the YAML again, asking first when that drops edits.
    async reloadYAML() {
      if (this.yamlEd?.busy) return;
      if (this.yamlDirty() && !(await askConfirm(t('policy.yaml.reloadConfirm'), { ok: t('policy.yaml.reload') }))) return;
      this.yamlEd = null;
      this.loadYAML();
    }

    // The YAML view: its actions over the editor, the editor filling the
    // rest, the fixed settings folded under it. Built once per loaded YAML
    // (re-renders only update it, so the editor keeps the focus).
    renderYAML() {
      const ed = this.yamlEd;
      const area = keepCode(this, 'yamlCode', ed, () => ({ value: ed.yaml, readOnly: !ed.version, label: t('policy.yaml.label'), className: 'policy-yaml-editor', onChange: (v) => { ed.yaml = v; this.renderSegments(); this.renderYAMLState(); } }));
      const fixedCode = keepCode(this, 'yamlFixed', ed?.fixed ? ed : null, () => ({ value: ed.fixed, readOnly: true, label: t('policy.yaml.fixed') }));
      if (this.yamlBuilt !== (ed || this.yamlLoading)) {
        this.yamlBuilt = ed || this.yamlLoading;
        this.yamlBox.replaceChildren();
        this.yamlParts = null;
        if (!ed) {
          if (this.yamlLoading) this.yamlBox.append(element('p', 'panel-meta', t('common.loading')));
          return;
        }
        const head = element('div', 'policy-yaml-head');
        const title = element('h4', 'policy-current-title');
        const check = bind(button('button-primary', '', () => this.saveYAML()), 'policy.yaml.check');
        const reload = bind(button('button-subtle', '', () => this.reloadYAML()), 'policy.yaml.reload');
        head.append(title, check, reload);
        // 読み込み直す is right above it.
        const stale = element('p', 'panel-meta preset-error policy-yaml-stale');
        stale.setAttribute('role', 'alert');
        const staleText = stale;
        const err = element('p', 'panel-meta preset-error');
        err.setAttribute('role', 'alert');
        this.yamlBox.append(head, stale, err, area.dom);
        if (fixedCode) {
          const fixed = element('details', 'policy-yaml-fixed');
          fixed.append(bind(element('summary'), 'policy.yaml.fixed'), fixedCode.dom);
          // Measured once it shows.
          fixed.addEventListener('toggle', () => fixedCode.refresh());
          this.yamlBox.append(fixed);
        }
        this.yamlParts = { title, check, reload, stale, staleText, err };
      }
      this.renderYAMLState();
      if (!this.yamlBox.hidden && area && this.yamlCode === area) area.refresh();
    }

    renderYAMLState() {
      const ed = this.yamlEd;
      const parts = this.yamlParts;
      if (!ed || !parts) return;
      const title = ed.version ? t('policy.yaml.title', { version: ed.version }) : t('policy.yaml');
      if (parts.title.textContent !== title) parts.title.textContent = title;
      parts.check.disabled = !state.authorized || ed.busy || !ed.version;
      parts.reload.disabled = Boolean(ed.busy);
      if (parts.err.textContent !== ed.error) parts.err.textContent = ed.error;
      parts.err.hidden = !ed.error;
      // The policy moved on since it was read (an approval, another edit).
      const now = this.snapshot?.policy?.version || 0;
      const stale = Boolean(ed.version && now > ed.version && !ed.busy);
      if (stale && !this.yamlDirty() && this.yamlAutoFor !== now) { this.yamlAutoFor = now; this.yamlEd = null; this.loadYAML(); return; }
      const staleText = stale ? t('error.policy_yaml_stale', { loaded: ed.version, version: now }) : '';
      if (parts.staleText.textContent !== staleText) parts.staleText.textContent = staleText;
      parts.stale.hidden = !stale || ed.error === staleText;
    }

    // Checked first (the server says what changes), then applied once the
    // owner agrees; refused when the policy moved on since it was loaded.
    async saveYAML() {
      const ed = this.yamlEd;
      if (!ed || ed.busy || this.mutating || !state.authorized) return;
      const path = '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/policy/yaml';
      const send = (apply) => api(path, { method: 'POST', body: JSON.stringify({ version: ed.version, yaml: ed.yaml, apply }), timeoutMs: 40000 });
      ed.busy = true;
      ed.error = '';
      this.renderYAML();
      try {
        const res = await send(false);
        const rules = (list) => (Array.isArray(list) ? list.slice(0, 100) : []).map((r) => text(r?.name, 200) + (Array.isArray(r?.hosts) && r.hosts.length ? ' (' + r.hosts.slice(0, 8).map((h) => text(h, 270)).join(', ') + ')' : ''));
        const diff = res?.diff || {};
        const changes = [['added', diff.added], ['removed', diff.removed], ['changed', diff.changed]].filter(([, l]) => Array.isArray(l) && l.length)
          .map(([k, l]) => t('policy.yaml.' + k, { rules: rules(l).join(', ') })).join('\n');
        // Where a token starts and stops going.
        const bindings = (key, list) => (Array.isArray(list) ? list.slice(0, 50) : []).filter((b) => b && typeof b.rule === 'string')
          .map((b) => t(key, { rule: text(b.rule, 200), host: text(b.host, 270) + text(b.path, 512), provider: text(b.provider, 200) }));
        const tokens = [...bindings('policy.yaml.bound', diff.bound), ...bindings('policy.yaml.unbound', diff.unbound)].join('\n');
        // Rules that reach the host's loopback (proposal_guard.go).
        const gateways = (Array.isArray(res?.gateways) ? res.gateways.slice(0, 20) : []).filter((g) => g && typeof g.rule === 'string')
          .map((g) => t('policy.yaml.gateway', { rule: text(g.rule, 200), host: text(g.host, 253) || t('policy.anyHost'), gateway: text(g.gateway, 253) })).join('\n');
        if (!(await askConfirm(t('policy.yaml.confirm', { sandbox: JSON.stringify(this.sandbox.name), changes }) + (tokens ? '\n\n' + tokens : '') + (gateways ? '\n\n' + gateways : ''), { ok: t('policy.yaml.apply') }))) return;
        this.mutating = true;
        const applied = await send(true);
        // The applied YAML is read again (its new version).
        this.yamlEd = null;
        ed.busy = false;
        this.loadYAML();
        // A change made elsewhere during the save may have been replaced.
        this.done.textContent = applied?.warningCode ? window.IwatoI18n.serverError(applied.warningCode, applied.params, text(applied.warning, 600)) : t('policy.yaml.done');
        this.done.hidden = false;
        clearTimeout(this.doneTimer);
        this.doneTimer = setTimeout(() => { this.done.hidden = true; }, 30000);
        this.actedAt = Date.now();
      } catch (error) {
        ed.error = error.message;
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        ed.busy = false;
        if (this.mutating) {
          this.mutating = false;
          if (!this.disposed) { this.snapshot = null; this.render(); this.refresh(); }
        }
        this.renderYAML();
        this.renderSegments();
      }
    }

    openHistory() {
      this.commits = null;
      this.commitShown = null;
      this.historyAt = this.snapshot?.policy?.version;
      this.openDialog(this.history, 'history.title');
      this.renderHistory();
      this.loadHistory();
    }

    // The policy's history: the commits of its repository (policy_store.go).
    async loadHistory() {
      const epoch = this.generation;
      try {
        const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/policy/commits');
        if (this.disposed || epoch !== this.generation || this.history.hidden) return;
        this.commits = (Array.isArray(data?.commits) ? data.commits.slice(0, 200) : []).filter((c) => c && /^[0-9a-f]{40}$/.test(c.sha))
          .map((c) => ({ sha: c.sha, time: Number(c.time) || 0, subject: text(c.subject, 300), kind: text(c.kind, 20), root: c.root === true }));
      } catch (error) {
        if (this.disposed || this.history.hidden) return;
        this.showActionError(t('policy.history.failed', { message: error.message }));
      }
      this.renderHistory();
    }

    async showCommit(c) {
      if (this.commitShown?.sha === c.sha) { this.commitShown = null; this.renderHistory(); return; }
      this.commitShown = { sha: c.sha, diff: null };
      this.renderHistory();
      let diff;
      try {
        const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/policy/commits/' + c.sha);
        diff = text(data?.diff, 300000);
      } catch (error) {
        diff = t('policy.history.failed', { message: error.message });
      }
      if (this.commitShown?.sha !== c.sha) return;
      this.commitShown.diff = diff;
      this.renderHistory();
    }

    async revertCommit(c) {
      if (this.mutating || !state.authorized) return;
      if (!(await askConfirm(t('history.revert.confirm', { subject: c.subject, sandbox: JSON.stringify(this.sandbox.name) }), { ok: t('history.revert'), danger: true }))) return;
      this.post('/policy/commits/' + c.sha + '/revert', {}, t('history.revert.done'));
    }

    renderHistory() {
      this.history.replaceChildren();
      if (this.history.hidden) return;
      if (!this.commits) { this.history.append(element('p', 'panel-meta', t('common.loading'))); return; }
      if (!this.commits.length) this.history.append(element('p', 'panel-meta', t('history.none')));
      const off = this.mutating || !state.authorized;
      for (const c of this.commits) {
        const row = element('div', 'policy-commit');
        const shown = this.commitShown?.sha === c.sha;
        const view = button('button-subtle', shown ? t('common.close') : t('history.diff'), () => this.showCommit(c));
        view.setAttribute('aria-label', t(shown ? 'history.diff.close' : 'history.diff.label', { sha: c.sha.slice(0, 7) }));
        const actions = element('span', 'policy-commit-actions');
        actions.append(view);
        if (!c.root) {
          const revert = button('button-subtle', t('history.revert'), () => this.revertCommit(c));
          revert.setAttribute('aria-label', t('history.revert.label', { sha: c.sha.slice(0, 7) }));
          revert.disabled = off;
          actions.append(revert);
        }
        row.append(element('span', 'policy-commit-sha', c.sha.slice(0, 7)), element('span', 'policy-commit-what', c.subject), element('span', 'panel-meta policy-commit-time', formatTime(c.time)), actions);
        this.history.append(row);
        if (shown) {
          const pre = element('pre', 'policy-commit-diff');
          if (this.commitShown.diff === null) pre.textContent = t('common.loading');
          else pre.append(...this.commitShown.diff.split('\n').map((l) => element('span', /^\+(?!\+\+)/.test(l) ? 'diff-add' : /^-(?!--)/.test(l) ? 'diff-del' : 'diff-ctx', l + '\n')));
          this.history.append(pre);
        }
      }
    }

    // Whether OpenShell's policy was changed outside Iwato (policy/store),
    // read again when the policy's version changes.
    async loadStore() {
      try {
        const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/policy/store');
        if (this.disposed) return;
        const names = (l) => (Array.isArray(l) ? l : []).filter((n) => typeof n === 'string').slice(0, 200).map((n) => n.slice(0, 200));
        const d = data?.drift && typeof data.drift === 'object' ? data.drift : null;
        const drift = d && {
          openshellOnly: names(d.openshellOnly), iwatoOnly: names(d.iwatoOnly), changed: names(d.changed),
          revisions: (Array.isArray(d.revisions) ? d.revisions : []).filter((r) => r && typeof r === 'object').slice(0, 10).map((r) => ({
            version: Number(r.version) || 0, at: text(r.at, 40), commit: /^[0-9a-f]{40}$/.test(r.commit) ? r.commit : '', base: r.base === true, unknown: r.unknown === true,
            added: names(r.added), removed: names(r.removed), changed: names(r.changed)
          }))
        };
        this.store = { state: text(data?.state, 20), version: Number(data?.version) || 0, head: /^[0-9a-f]{40}$/.test(data?.head?.sha) ? data.head.sha : '', drift };
      } catch (_) {
        this.store = null;
      }
      this.renderDrift();
    }

    renderDrift() {
      const drift = this.store?.state === 'drift' && this.snapshot?.available;
      this.drift.hidden = !drift;
      if (!drift) return;
      const off = this.mutating || !state.authorized;
      const words = element('span', 'policy-drift-text');
      words.append(element('strong', '', t('drift.title')), element('span', '', ' ' + t('drift.text', { version: this.store.version, sha: this.store.head.slice(0, 7) })));
      // What each choice does, and OpenShell's versions since Iwato's last
      // one: who changed what, and when.
      const d = this.store.drift;
      const details = element('div', 'policy-drift-details');
      if (d) {
        for (const [key, rules] of [['drift.iwatoOnly', d.iwatoOnly], ['drift.openshellOnly', d.openshellOnly], ['drift.changed', d.changed]]) {
          if (rules.length) details.append(element('div', '', t(key, { rules: rules.join(', ') })));
        }
        if (d.revisions.length) {
          // Open as the owner left it: the panel draws again while it follows.
          const box = element('details', 'policy-drift-revisions');
          box.open = this.driftOpen === true;
          box.addEventListener('toggle', () => { this.driftOpen = box.open; });
          const list = element('ul');
          for (const r of d.revisions) {
            const what = r.unknown ? t('drift.revision.unknown') : [['drift.revision.added', r.added], ['drift.revision.removed', r.removed], ['drift.revision.changed', r.changed]]
              .filter(([, rules]) => rules.length).map(([key, rules]) => t(key, { rules: rules.join(', ') })).join(' / ') || t('drift.revision.same');
            const who = (r.commit ? t('drift.revision.iwato', { sha: r.commit.slice(0, 7) }) : t('drift.revision.other')) + (r.base ? t('drift.revision.base') : '');
            list.append(element('li', '', t('drift.revision', { version: r.version, time: shortTime(r.at), who, what })));
          }
          box.append(element('summary', '', t('drift.revisions')), list);
          details.append(box);
        }
      }
      const take = button('button-subtle', t('drift.import'), async () => {
        const lost = this.store?.drift?.iwatoOnly || [];
        if (lost.length && !(await askConfirm(t('drift.import.confirm', { sandbox: JSON.stringify(this.sandbox.name), rules: lost.join(', ') }), { ok: t('drift.import'), danger: true }))) return;
        this.post('/policy/store/import', {}, t('drift.import.done'));
      });
      const overwrite = button('button-subtle', t('drift.overwrite'), async () => {
        if (!(await askConfirm(t('drift.overwrite.confirm', { sandbox: JSON.stringify(this.sandbox.name) }), { ok: t('drift.overwrite'), danger: true }))) return;
        this.post('/policy/store/overwrite', {}, t('drift.overwrite.done'));
      });
      take.disabled = overwrite.disabled = off;
      this.drift.replaceChildren(words, take, overwrite, ...(details.children.length ? [details] : []));
    }

    // Status errors come with each refresh; an owner action's error stays
    // until the next action, or the refresh that follows it would erase it.
    showError(message) {
      this.statusError = message || '';
      this.paintError();
    }

    showActionError(message, raw = '') {
      this.actionError = message || '';
      this.actionRaw = message ? raw || '' : '';
      this.paintError();
    }

    // Shows the rules (and approved proposals without one) whose text has
    // every word of the filter.
    applyFilter() {
      const words = this.filter.value.toLowerCase().split(/\s+/).filter(Boolean);
      const rows = [...this.current.children].filter((n) => typeof n.searchText === 'string');
      for (const row of rows) row.hidden = !words.every((w) => row.searchText.includes(w));
      const count = rows.filter((row) => !row.hidden).length;
      this.filterCount.textContent = !words.length ? '' : count ? t('policy.filter.count', { count }) : t('policy.filter.none');
    }

    paintError() {
      const message = [this.actionError, this.statusError].filter(Boolean).join('\n');
      const key = message + '\0' + (this.actionRaw || '');
      if (this.errorKey !== key) {
        this.errorKey = key;
        errorContent(this.error, message, this.actionRaw);
      }
      this.error.hidden = !message;
    }

    clear(message = '') {
      this.generation += 1;
      this.snapshot = null;
      this.waitingAgent = null;
      this.showError(message);
      this.render();
    }

    async refresh() {
      if (this.disposed || !state.authorized || document.hidden || this.mutating) return;
      if (this.refreshing) return this.refreshing;
      const epoch = this.generation;
      this.refreshing = (async () => {
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/proposals');
          if (this.disposed || epoch !== this.generation) return;
          this.snapshot = this.validate(data);
          if (this.snapshot.available) this.settle(this.snapshot.pending);
          this.dropApproving();
          this.waitingAgent = this.snapshot.pending.filter((p) => p.source === 'agent');
          this.showError(this.snapshot.error);
          // An open history follows new revisions, and so does the drift.
          const version = this.snapshot.policy?.version;
          if (!this.history.hidden && version !== this.historyAt) { this.historyAt = version; this.loadHistory(); }
          // While approvals go, OpenShell's merges look like a drift.
          if (this.snapshot.available && version !== this.storeAt && !this.approving.size) { this.storeAt = version; this.loadStore(); }
        } catch (error) {
          if (this.disposed || epoch !== this.generation) return;
          this.clear(t('policy.loadFailed', { message: error.message }));
          if (error.status === 401 || error.status === 403) invalidateSession();
        } finally {
          this.refreshing = null;
          if (!this.disposed) this.render();
        }
      })();
      this.render();
      return this.refreshing;
    }

    // The sandbox list's pending proposals, while the tab is not shown.
    setWaiting(list) {
      if (this.disposed || this.mutating || this.refreshing || this.approving.size) return;
      const pending = list.filter((p) => p && /^[a-f0-9]{32}$/.test(p.id) && p.state === 'pending-approval').map((p) => this.validateProposal(p));
      this.settle(pending);
      this.waitingAgent = this.undecided(pending).filter((p) => p.source === 'agent');
      this.onChange?.();
    }

    // Opens a rule and brings it into view once listed (the provider panel
    // sends the owner here to enforce an audited endpoint).
    focusRule(name, note) {
      this.opened.add(name);
      this.focusing = name;
      this.filter.value = '';
      this.applyFilter();
      if (this.view !== 'list') { this.view = 'list'; this.applyView(); }
      this.done.textContent = note;
      this.done.hidden = !note;
      clearTimeout(this.doneTimer);
      this.render();
    }

    dispose() {
      this.disposed = true;
      this.closeDialog();
      this.clear();
      for (const key of ['yamlCode', 'yamlFixed', 'presetCode']) keepCode(this, key, null);
    }
  }

  // URLs and file paths printed in the terminal (its history), newest
  // first. Links open only on an explicit tap, in a new tab without opener
  // or referrer; paths that resolve to a file open in the editor (openPath).
  class LinksPanel {
    constructor(sandbox, terminalOf, openPath, resolvePath) {
      this.sandbox = sandbox;
      this.terminalOf = terminalOf;
      this.openPath = openPath;
      this.resolvePath = resolvePath;
      this.root = element('section', 'side-panel links-panel');
      bindAttribute(this.root, 'aria-label', 'links.label');
      this.root.hidden = true;
      this.refreshButton = bind(button('button-subtle', '', () => this.refresh()), 'common.reload');
      this.closeButton = bind(button('button-subtle', '', () => this.onClose()), 'common.close');
      this.list = element('ul', 'link-list');
      this.status = element('p', 'panel-meta', '');
      this.root.append(panelHeader({ key: 'links.title' }, this.refreshButton, this.closeButton), this.status, this.list);
    }

    show() { this.root.hidden = false; this.refresh(); }
    hide() { this.root.hidden = true; }

    async refresh() {
      const terminal = this.terminalOf();
      const seq = this.seq = (this.seq || 0) + 1;
      this.list.replaceChildren();
      if (!terminal) { this.status.textContent = t('links.disconnected'); return; }
      {
        const found = bufferLinks(terminal).slice(0, 30);
        const opens = await Promise.all(found.map((l) => l.path ? this.resolvePath(l.path.path) : true));
        if (seq !== this.seq) return;
        const links = found.filter((_, i) => opens[i]);
        for (const { url, path, text } of links) {
          const item = element('li');
          let link;
          if (path) {
            link = element('button', 'terminal-link terminal-path', text);
            link.type = 'button';
            link.addEventListener('click', () => this.openPath(path));
            link.title = t('links.pathTitle');
          } else {
            link = element('a', 'terminal-link', url);
            linkAnchor(link, url, { share: true });
          }
          item.append(link);
          this.list.append(item);
        }
        this.status.textContent = links.length ? (androidApp() ? t('links.share') : t('links.open')) : t('links.none');
      }
    }

    dispose() { this.root.remove(); }
  }

  // The files tab (web/files.js).
  const filesUI = window.IwatoFiles.make({ element, button, panelHeader, api, askConfirm, startTailscale: () => startTailscaleGuide() });
  const FilesPanel = filesUI.FilesPanel;
  // The editor tab (web/editor.js).
  const EditorPanel = window.IwatoEditor.panel({ element, button, panelHeader, api, askConfirm });

  // The standard image in the settings: where it comes from and since when,
  // and for a moving tag (edge) an update button (image_update.go). Iwato
  // pulls only a missing image by itself.
  const imagePhases = new Set(['pulling', 'updated', 'current', 'failed']);
  function imageView(d) {
    const u = d && typeof d.update === 'object' && d.update ? d.update : {};
    return {
      available: d?.available === true, image: text(d?.image, 300), moves: d?.moves === true, present: d?.present === true,
      created: shortTime(d?.created), at: shortTime(d?.at),
      update: { phase: imagePhases.has(u.phase) ? u.phase : '', message: text(u.message, 1000), detail: text(u.detail, 1000) }
    };
  }
  // pullImage starts a pull (or joins the one running) and waits for its
  // result, calling progress with the seconds so far.
  async function pullImage(progress) {
    await api('/api/images/update', { method: 'POST', body: '{}' });
    const started = Date.now();
    for (;;) {
      const info = imageView(await api('/api/images'));
      if (info.update.phase !== 'pulling') return info;
      progress?.(Math.round((Date.now() - started) / 1000));
      await new Promise((resolve) => setTimeout(resolve, 2000));
    }
  }
  // An update's result in the page's words (failed: with its cause).
  function imageUpdateText(u) {
    if (u.phase === 'failed') return u.detail ? t('settings.image.phase.failed', { detail: u.detail }) : u.message;
    return t('settings.image.phase.' + u.phase);
  }
  class ImageSettings {
    constructor() {
      this.root = element('div', 'image-settings');
      this.root.hidden = true;
      this.status = element('p', 'panel-meta');
      this.status.setAttribute('role', 'status');
    }

    async refresh() {
      try {
        this.data = imageView(await api('/api/images'));
        this.render();
        if (this.data.update.phase === 'pulling' && !this.busy) this.update();
      } catch (error) {
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
    }

    render() {
      const d = this.data;
      this.root.hidden = !d.available;
      if (!d.available) return;
      const source = d.moves ? t('settings.image.edge') : t('settings.image.release');
      const times = d.present ? [d.created && t('settings.image.created', { time: d.created }), d.at && t('settings.image.pulledAt', { time: d.at })].filter(Boolean).join(' · ') || t('settings.image.noTimes') : t('settings.image.missing');
      const nodes = [element('h4', 'files-head', t('settings.image.title')), element('p', 'panel-meta image-name', d.image), element('p', 'panel-meta', source), element('p', 'panel-meta image-times', times)];
      if (d.moves) {
        this.button = button('button-subtle', t('settings.image.update'), () => this.update());
        this.button.disabled = !!this.busy;
        nodes.push(element('div', 'login-form'));
        nodes.at(-1).append(this.button);
      } else nodes.push(element('p', 'panel-meta', t('settings.image.latest')));
      if (!this.busy) this.status.textContent = d.update.phase && d.update.phase !== 'pulling' ? imageUpdateText(d.update) : '';
      nodes.push(this.status);
      this.root.replaceChildren(...nodes);
    }

    async update() {
      if (this.busy || !state.authorized) return;
      this.busy = true;
      if (this.button) this.button.disabled = true;
      this.status.textContent = t('image.pulling');
      try {
        const info = await pullImage((s) => { this.status.textContent = t('image.pullingFor', { seconds: s }); });
        resetSandboxCache();
        this.busy = false;
        this.data = info;
        this.render();
      } catch (error) {
        this.status.textContent = t('settings.image.updateFailed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.busy = false;
        if (this.button) this.button.disabled = false;
      }
    }
  }

  // The startup checks in the settings (GET /api/checks runs them again).
  class CheckSettings {
    constructor() {
      this.root = element('div', 'check-settings');
      this.list = element('ul', 'check-list');
      this.status = element('p', 'panel-meta');
      this.status.setAttribute('role', 'status');
      this.button = button('button-subtle', '', () => this.refresh());
      bind(this.button, 'checks.recheck');
      const head = element('h4', 'files-head');
      bind(head, 'settings.checks.title');
      const actions = element('div', 'login-form');
      actions.append(this.button);
      this.root.append(head, this.list, this.status, actions);
    }

    async refresh() {
      if (this.busy) return;
      this.busy = true;
      this.button.disabled = true;
      this.status.textContent = t('settings.checks.running');
      try {
        const data = await api('/api/checks');
        this.checks = Array.isArray(data?.checks) ? data.checks.slice(0, 50) : [];
        this.status.textContent = '';
        this.render();
        // The engine may have come back (or gone): the banner follows.
        refreshSandboxes({ force: true }).catch(() => {});
      } catch (error) {
        this.status.textContent = t('settings.checks.failed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.busy = false;
        this.button.disabled = false;
      }
    }

    render() {
      const rows = [];
      for (const c of (this.checks || []).map(checkView).filter(Boolean)) {
        const row = element('li', 'check-row');
        row.dataset.level = c.level;
        const mark = element('span', 'check-mark', { ok: '✓', info: '·', warn: '!', fail: '✗' }[c.level]);
        mark.setAttribute('role', 'img');
        mark.setAttribute('aria-label', t('checks.level.' + c.level));
        const body = element('div', 'check-body');
        const line = element('p', 'check-line');
        line.append(element('strong', '', c.name), element('span', '', c.detail ? ': ' + c.detail : ''));
        body.append(line);
        if (c.hint) body.append(element('p', 'panel-meta check-hint', c.hint));
        row.append(mark, body);
        rows.push(row);
      }
      this.list.replaceChildren(...rows);
    }
  }

  // The sandboxes' time zone (/api/timezone): "" follows this PC's.
  class TimezoneSettings {
    constructor() {
      this.root = element('div', 'timezone-settings');
      this.title = element('h4', 'files-head');
      this.select = element('select', 'text-input timezone-select');
      this.select.id = 'timezone-select';
      this.status = element('p', 'panel-meta');
      this.status.setAttribute('role', 'status');
      this.select.addEventListener('change', () => this.save());
      this.root.append(this.title, this.select, this.status);
      this.data = { timezone: '', host: '' };
    }

    async refresh() {
      try {
        const d = await api('/api/timezone');
        this.data = { timezone: text(d?.timezone, 64), host: text(d?.host, 64) };
        this.render();
      } catch (error) {
        this.status.textContent = error.message;
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
    }

    render() {
      bind(this.title, 'settings.timezone.title');
      this.select.setAttribute('aria-label', t('settings.timezone.title'));
      const option = (value, label) => { const o = element('option', '', label); o.value = value; return o; };
      let zones = [];
      try { zones = Intl.supportedValuesOf('timeZone'); } catch (_) { /* older browsers: the specials only */ }
      zones = zones.filter((z) => z !== 'UTC' && z !== 'Etc/UTC');
      const current = this.data.timezone;
      if (current && current !== 'UTC' && !zones.includes(current)) zones.unshift(current);
      const group = element('optgroup');
      group.label = t('settings.timezone.other');
      group.append(...zones.map((z) => option(z, z)));
      this.select.replaceChildren(option('', t('settings.timezone.host', { zone: this.data.host || '?' })), option('UTC', 'UTC'), group);
      this.select.value = current;
      if (this.saved) this.status.textContent = t('settings.timezone.saved');
    }

    async save() {
      const timezone = this.select.value;
      this.select.disabled = true;
      this.status.textContent = '';
      this.saved = false;
      try {
        await api('/api/timezone', { method: 'POST', body: JSON.stringify({ timezone }) });
        this.data.timezone = timezone;
        this.saved = true;
        this.status.textContent = t('settings.timezone.saved');
      } catch (error) {
        this.status.textContent = t('settings.timezone.failed', { message: error.message });
        this.select.value = this.data.timezone;
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.select.disabled = false;
      }
    }
  }

  // Starting Iwato at sign-in (Windows only: hidden elsewhere).
  class AutostartSettings {
    constructor() {
      this.root = element('div', 'autostart-settings');
      this.root.hidden = true;
      this.title = element('h4', 'files-head');
      const label = element('label', 'scope-choice');
      this.box = element('input');
      this.box.type = 'checkbox';
      this.box.addEventListener('change', () => this.save());
      this.text = element('span');
      label.append(this.box, this.text);
      this.status = element('p', 'panel-meta');
      this.status.setAttribute('role', 'status');
      this.root.append(this.title, label, this.status);
      this.data = { supported: false, enabled: false };
    }

    async refresh() {
      try {
        const d = await api('/api/autostart');
        this.data = { supported: d?.supported === true, enabled: d?.enabled === true };
        this.render();
      } catch (error) {
        this.status.textContent = error.message;
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
    }

    render() {
      this.root.hidden = !this.data.supported;
      bind(this.title, 'settings.autostart.title');
      bind(this.text, 'settings.autostart.label');
      this.box.checked = this.data.enabled;
    }

    async save() {
      const enabled = this.box.checked;
      this.box.disabled = true;
      this.status.textContent = '';
      try {
        await api('/api/autostart', { method: 'POST', body: JSON.stringify({ enabled }) });
        this.data.enabled = enabled;
      } catch (error) {
        this.status.textContent = t('settings.autostart.failed', { message: error.message });
        this.box.checked = this.data.enabled;
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.box.disabled = false;
      }
    }
  }

  // The agents' logos, which Iwato does not ship: fetched when asked.
  function takeAgentLogos(result) {
    window.IwatoAgents.setLogos(result?.logos);
    for (const card of cards.values()) { card.termTabsKey = ''; card.renderTermTabs(); }
  }
  const readAgentLogos = () => api('/api/agent-logos').then(takeAgentLogos).catch(() => {});
  class AgentLogoSettings {
    constructor() {
      this.root = element('div', 'agent-logos-settings');
      this.title = element('h4', 'files-head');
      this.list = element('p', 'agent-logos-list');
      this.text = element('p', 'panel-meta');
      const row = element('div', 'panel-actions');
      this.fetch = button('button-subtle', '', () => this.send('POST'));
      this.clear = button('button-subtle', '', () => this.send('DELETE'));
      row.append(this.fetch, this.clear);
      this.status = element('p', 'panel-meta');
      this.status.setAttribute('role', 'status');
      this.root.append(this.title, this.list, this.text, row, this.status);
    }

    render() {
      const agents = window.IwatoAgents;
      bind(this.title, 'settings.agentLogos.title');
      bind(this.text, 'settings.agentLogos.text');
      bind(this.fetch, 'settings.agentLogos.fetch');
      bind(this.clear, 'settings.agentLogos.clear');
      this.clear.hidden = !agents.ids.some(agents.logoOf);
      this.list.replaceChildren(...agents.ids.map((id) => {
        const item = element('span');
        item.append(agents.mark(id), element('span', '', agents.nameOf(id)));
        return item;
      }));
    }

    async send(method) {
      this.fetch.disabled = this.clear.disabled = true;
      this.status.textContent = method === 'POST' ? t('settings.agentLogos.fetching') : '';
      try {
        const result = await api('/api/agent-logos', { method, timeoutMs: 30000 });
        takeAgentLogos(result);
        const failed = Object.keys(result.failed || {}).map(window.IwatoAgents.nameOf);
        this.status.textContent = failed.length ? t('settings.agentLogos.failed', { names: window.IwatoI18n.list(failed) }) : '';
      } catch (error) {
        this.status.textContent = error.message;
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.fetch.disabled = this.clear.disabled = false;
        this.render();
      }
    }
  }

  // Port exposure: the settings and the Ports tab (web/ingress.js).
  const ingressUI = window.IwatoIngress.make({ element, button, panelHeader, api, askConfirm, linkAnchor });

  // The offer to set up Tailscale with its guide: to the owner, until it is
  // set up or put off in this browser.
  let tailscaleOffered = false;
  async function offerTailscale() {
    let later = false;
    try { later = localStorage.getItem('iwato-ts-offer') === 'later'; } catch (_) { /* storage unavailable */ }
    if (later || tailscaleOffered) return;
    tailscaleOffered = true;
    try { $('tailscale-offer').hidden = (await api('/api/ingress'))?.provider === 'tailscale'; } catch (_) { /* no offer */ }
  }
  function startTailscaleGuide() {
    $('tailscale-offer').hidden = true;
    ingressUI.tailscaleGuide({
      onAuth: invalidateSession,
      onChange: () => { settingsPanel?.refresh(); for (const card of cards.values()) if (card.root.dataset.tab === 'ports') card.ports.refresh(); }
    }).catch((error) => showNotice(t('guide.failed'), error.message));
  }
  // The sandboxes' resources (web/resources.js): read every 4 seconds while
  // the page shows, something runs and the on-screen keyboard is closed;
  // the server reads the shown sandbox more often than the others.
  const resUI = window.IwatoResources.make({ element, button, panelHeader, api, onAuth: () => invalidateSession() });
  const resStore = new window.IwatoResources.Store();
  const resTotals = new resUI.Totals($('res-totals'));
  // The subscriptions' usage (usage.go reads it; the page shows the last).
  // Phones show it in the menu, where the sidebar's block is hidden.
  const usageTotals = [new resUI.Usage($('usage-totals')), new resUI.Usage($('menu-usage'))];
  let usageServices = [];
  async function refreshUsage() {
    if (!state.authorized || state.disposed || document.hidden) return;
    try {
      usageServices = window.IwatoResources.subscriptionView(await api('/api/usage'));
      for (const u of usageTotals) u.update(usageServices);
    } catch (error) {
      if (error.status === 401 || error.status === 403) invalidateSession();
    }
  }
  let resourceSettings = null;
  let keyboardOpen = false;
  const resPoll = { busy: false, at: 0 };
  // The terminals' titles and states, for the sidebar.
  const termPoll = { busy: false, at: 0, etag: '', gen: 0 };
  function resetTermCache(clearTime = true) {
    if (clearTime) termPoll.at = 0;
    termPoll.etag = '';
    termPoll.gen++;
  }
  let terminalsRead = false;
  async function refreshTerminals(force = false) {
    if (termPoll.busy || document.hidden || !state.authorized || state.disposed || !cards.size) return;
    // Sidebar and .nav-current are hidden while typing on a phone keyboard.
    if (!force && keyboardOpen) return;
    termPoll.busy = true;
    const gen = termPoll.gen;
    const reqEtag = force ? '' : termPoll.etag;
    try {
      const res = await api('/api/terminals', { etag: reqEtag });
      if (!state.authorized) return;
      if (res.notModified) {
        if (gen === termPoll.gen) {
          termPoll.at = Date.now();
          if (res.etag) termPoll.etag = res.etag;
        }
        return;
      }
      const { terminals } = res.data || {};
      if (!Array.isArray(terminals)) return;
      if (gen === termPoll.gen) {
        termPoll.at = Date.now();
        termPoll.etag = res.etag || '';
      }
      for (const card of cards.values()) card.setTermStates(terminals.filter((item) => item.sandbox === card.sandbox.name && termNamePattern.test(item.term)));
    } catch (_) { /* the next one */ } finally { termPoll.busy = false; }
  }

  async function refreshResources(force = false) {
    if (!state.authorized || state.disposed || document.hidden || resPoll.busy || !cards.size) return;
    // Header and sidebar are hidden while typing on a phone keyboard.
    if (!force && keyboardOpen) return;
    const running = [...cards.values()].some((card) => card.sandbox.status === 'running');
    // Hidden, or nothing running: only now and then (the settings, the homes).
    if (!force && resStore.loaded && (resStore.settings.hide || !running) && Date.now() - resPoll.at < 60000) return;
    resPoll.busy = true;
    resPoll.at = Date.now();
    try {
      resStore.update(await api('/api/resources' + (state.selected ? '?focus=' + encodeURIComponent(state.selected) : '')));
      renderResources();
    } catch (error) {
      if (error.status === 401 || error.status === 403) invalidateSession();
    } finally {
      resPoll.busy = false;
    }
  }
  function renderResources() {
    for (const card of cards.values()) card.renderResources();
    resTotals.update(resStore, [...cards.values()].filter((card) => card.sandbox.status === 'running').map((card) => card.sandbox.name));
  }
  let settingsPanel = null;
  let resetSection = null;
  let imageSettings = null;
  let checkSettings = null;
  let sessionSettings = null;
  let keysSettings = null;
  let updateSettings = null;
  let timezoneSettings = null;
  let autostartSettings = null;
  let agentLogoSettings = null;
  function openSettings() {
    if (!settingsPanel) {
      imageSettings = new ImageSettings();
      checkSettings = new CheckSettings();
      updateSettings = new updateUI.UpdateSection(updateDialog);
      timezoneSettings = new TimezoneSettings();
      autostartSettings = new AutostartSettings();
      agentLogoSettings = new AgentLogoSettings();
      resourceSettings = new resUI.Settings((s) => { resStore.settings = { ...resStore.settings, ...s }; renderResources(); refreshResources(true); });
      $('settings-body').append(window.IwatoI18n.languageSection(element), autostartSettings.root, timezoneSettings.root, resourceSettings.root, agentLogoSettings.root, updateSettings.root, checkSettings.root, imageSettings.root);
      settingsPanel = new ingressUI.SettingsPanel($('settings-body'));
      settingsPanel.onAuth = invalidateSession;
      settingsPanel.onChange = () => { for (const card of cards.values()) if (card.root.dataset.tab === 'ports') card.ports.refresh(); };
      // The files' credentials (web/files.js), every one with its revoke.
      keysSettings = new filesUI.KeysSection();
      $('settings-body').append(keysSettings.root);
      // The logins (web/sessions.js), then delete everything at the bottom (web/reset.js).
      sessionSettings = new (window.IwatoSessions.make({ element, button, api, askConfirm, onEnded: invalidateSession, onAuth: invalidateSession }).SessionSection)();
      $('settings-body').append(sessionSettings.root);
      resetSection = new (window.IwatoReset.make({ element, button, api, onEnded: invalidateSession, onAuth: invalidateSession }).ResetSection)();
      $('settings-body').append(resetSection.root);
    }
    $('settings-panel').hidden = false;
    updateSettings.refresh();
    timezoneSettings.refresh();
    autostartSettings.refresh();
    agentLogoSettings.render();
    resourceSettings.refresh();
    checkSettings.refresh();
    imageSettings.refresh();
    settingsPanel.refresh();
    keysSettings.refresh();
    sessionSettings.refresh();
    closeMenu();
    $('settings-panel').scrollIntoView?.({ block: 'nearest' });
  }

  // Terminal history as plain text: select with the OS (long-press on
  // phones) or copy everything. Only textContent is used.
  class TextPanel {
    constructor(sandbox, terminalOf) {
      this.sandbox = sandbox;
      this.terminalOf = terminalOf;
      this.root = element('section', 'side-panel text-panel');
      bindAttribute(this.root, 'aria-label', 'text.label');
      this.root.hidden = true;
      this.copyButton = bind(button('button-primary', '', () => this.copyAll()), 'text.copyAll');
      this.refreshButton = bind(button('button-subtle', '', () => this.refresh()), 'common.reload');
      this.closeButton = bind(button('button-subtle', '', () => this.onClose()), 'common.close');
      this.status = element('p', 'panel-meta', '');
      this.pre = element('pre', 'file-text terminal-text');
      this.root.append(panelHeader({ key: 'text.title' }, this.copyButton, this.refreshButton, this.closeButton), this.status, this.pre);
    }

    show() { this.root.hidden = false; this.refresh(); }
    hide() { this.root.hidden = true; this.pre.textContent = ''; }

    refresh() {
      const terminal = this.terminalOf();
      if (!terminal) { this.pre.textContent = ''; this.status.textContent = t('text.disconnected'); return; }
      this.pre.textContent = bufferText(terminal).slice(-1048576);
      this.status.textContent = t('text.status');
      this.pre.scrollTop = this.pre.scrollHeight;
    }

    async copyAll() {
      const text = this.pre.textContent;
      if (!text) return;
      try {
        await navigator.clipboard.writeText(text);
        this.status.textContent = t('text.copied', { count: text.length });
      } catch (_) {
        this.status.textContent = t('text.copyFailed');
      }
    }

    dispose() { this.root.remove(); }
  }

  // Removing a sandbox requires typing its name. Data volumes are kept unless
  // the owner explicitly opts in; the sandbox leaves the configuration.
  class DeletePanel {
    constructor(card) {
      this.card = card;
      this.root = element('section', 'side-panel delete-panel');
      bindAttribute(this.root, 'aria-label', 'delete.label');
      this.root.hidden = true;
      this.note = bind(element('p', 'panel-meta'), 'delete.note');
      const purgeLabel = element('label', 'delete-purge');
      this.purge = element('input');
      this.purge.type = 'checkbox';
      purgeLabel.append(this.purge, bind(element('span'), 'delete.purge'));
      this.form = element('form', 'login-form');
      this.input = element('input', 'text-input');
      this.input.type = 'text';
      this.input.setAttribute('autocapitalize', 'off');
      bindAttribute(this.input, 'aria-label', 'delete.confirmLabel');
      this.submit = bind(element('button', 'button button-disconnect'), 'delete.submit');
      this.submit.type = 'submit';
      this.form.append(this.input, this.submit);
      this.form.addEventListener('submit', (event) => { event.preventDefault(); this.run(); });
      this.status = element('p', 'panel-meta', '');
      this.closeButton = bind(button('button-subtle', '', () => { this.close(); this.card.restoreFocus(); }), 'common.close');
      this.root.append(panelHeader({ key: 'delete.title' }, this.closeButton), this.note, purgeLabel, this.form, this.status);
    }

    toggle() {
      if (this.root.hidden) {
        this.input.placeholder = t('delete.confirmPlaceholder', { name: this.card.sandbox.name });
        this.root.hidden = false;
        if (!touchScreen()) this.input.focus();
      } else this.close();
    }

    close() {
      this.root.hidden = true;
      this.input.value = '';
      this.purge.checked = false;
      this.status.textContent = '';
    }

    async run() {
      const name = this.card.sandbox.name;
      if (!state.authorized || this.busy) return;
      if (String(this.input.value || '').trim() !== name) { this.status.textContent = t('delete.mismatch'); return; }
      this.busy = true;
      this.submit.disabled = true;
      this.status.textContent = t('delete.deleting');
      // Deleting gives up a start in progress (the server cancels it).
      this.card.deleting = true;
      this.card.disconnect(t('card.deleting'));
      try {
        await api('/api/sandboxes/' + encodeURIComponent(name) + '/delete', { method: 'POST', body: JSON.stringify({ confirm: name, purge: !!this.purge.checked }), timeoutMs: 310000 });
        this.close();
        await refreshSandboxes({ force: true });
      } catch (error) {
        this.status.textContent = t('delete.failed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.busy = false;
        this.card.deleting = false;
        this.submit.disabled = false;
      }
    }

    dispose() { this.root.remove(); }
  }

  // The rules a recreate (or the start after one) could not put back.
  function carryFailures(list) {
    // The reason in the page's language when the server named it.
    return (Array.isArray(list) ? list : []).filter((f) => f && typeof f.rule === 'string').slice(0, 50).map((f) => ({
      rule: text(f.rule, 200),
      error: window.IwatoRefusals.message(f.code, f.params, {
        ambiguities: Array.isArray(f.ambiguities) ? f.ambiguities.filter((a) => a && typeof a.rule === 'string').slice(0, 20).map(validAmbiguity) : null,
        gateway: validGatewayAmbiguities(f.gatewayAmbiguities)
      }, text(f.error, 1000))
    }));
  }
  function carryMessage(failed) {
    return t('recreate.notCarried', { rules: failed.map((f) => f.rule + ' — ' + f.error).join(' / ') });
  }

  // Recreating a sandbox (作り直す): OpenShell deletes it and Iwato creates
  // it again under the same name from the current image, with its volumes,
  // providers, network rules and settings (recreate.go). It asks for the
  // name, as a delete does, and says what is kept and what is lost.
  class RecreatePanel {
    constructor(card) {
      this.card = card;
      this.root = element('section', 'side-panel recreate-panel');
      bindAttribute(this.root, 'aria-label', 'recreate.label');
      this.root.hidden = true;
      this.note = bind(element('p', 'panel-meta'), 'recreate.note');
      const list = (title, items) => {
        const box = element('div', 'recreate-list');
        const ul = element('ul');
        for (const item of items) ul.append(bind(element('li'), item));
        box.append(bind(element('strong'), title), ul);
        return box;
      };
      this.kept = list('recreate.kept', ['recreate.kept.volumes', 'recreate.kept.providers', 'recreate.kept.rules', 'recreate.kept.settings']);
      this.lost = list('recreate.lost', ['recreate.lost.files', 'recreate.lost.proposals']);
      // A moving standard image (edge) can be pulled first (image_update.go).
      this.pull = element('label', 'scope-choice recreate-pull');
      this.pullBox = element('input');
      this.pullBox.type = 'checkbox';
      this.pull.append(this.pullBox, bind(element('span'), 'recreate.pull'));
      this.pull.hidden = true;
      this.gpu = element('label', 'scope-choice recreate-gpu');
      this.gpuBox = element('input');
      this.gpuBox.type = 'checkbox';
      this.gpu.append(this.gpuBox, bind(element('span'), 'create.gpu'));
      [this.cpus, this.cpusInput, this.cpusValue] = limitRow('cpus');
      [this.memory, this.memoryInput, this.memoryValue] = limitRow('memory');
      this.form = element('form', 'login-form');
      this.input = element('input', 'text-input');
      this.input.type = 'text';
      this.input.setAttribute('autocapitalize', 'off');
      bindAttribute(this.input, 'aria-label', 'delete.confirmLabel');
      this.submit = bind(element('button', 'button button-disconnect'), 'recreate.submit');
      this.submit.type = 'submit';
      this.form.append(this.input, this.submit);
      this.form.addEventListener('submit', (event) => { event.preventDefault(); this.run(); });
      this.status = element('p', 'panel-meta', '');
      this.status.setAttribute('role', 'status');
      this.closeButton = bind(button('button-subtle', '', () => { this.close(); this.card.restoreFocus(); }), 'common.close');
      this.root.append(panelHeader({ key: 'recreate.title' }, this.closeButton), this.note, this.kept, this.lost, this.pull, this.gpu, this.cpus, this.memory, this.form, this.status);
    }

    toggle() {
      if (this.root.hidden) {
        this.input.placeholder = t('delete.confirmPlaceholder', { name: this.card.sandbox.name });
        // Shown without a GPU too while the sandbox has one, to turn it off.
        this.gpuBox.checked = this.card.sandbox.gpu === true;
        this.gpu.hidden = state.gpu === false && !this.gpuBox.checked;
        this.cpus.hidden = !(state.cpus > 1);
        if (!this.cpus.hidden) setLimit('cpus', this.cpusInput, this.cpusValue, state.cpus, this.card.sandbox.cpus);
        this.memory.hidden = !(state.memory > 1);
        if (!this.memory.hidden) setLimit('memory', this.memoryInput, this.memoryValue, state.memory, this.card.sandbox.memoryGiB);
        // Sent only when moved: a limit at or above the engine's memory (a
        // smaller VM now) shows as none.
        this.memoryShown = limitChoice(this.memoryInput);
        this.root.hidden = false;
        if (!touchScreen()) this.input.focus();
        api('/api/images').then((d) => { this.pull.hidden = !imageView(d).moves; }, () => {});
      } else this.close();
    }

    close() {
      if (this.busy) return;
      this.root.hidden = true;
      this.input.value = '';
      this.pullBox.checked = false;
      this.status.textContent = '';
    }

    async run() {
      const card = this.card;
      const name = card.sandbox.name;
      if (!state.authorized || this.busy) return;
      if (String(this.input.value || '').trim() !== name) { this.status.textContent = t('delete.mismatch'); return; }
      const body = { confirm: name };
      if (!this.gpu.hidden) body.gpu = this.gpuBox.checked;
      const cpus = limitChoice(this.cpusInput);
      if (!this.cpus.hidden && cpus !== (card.sandbox.cpus || 0)) body.cpus = cpus;
      const memory = limitChoice(this.memoryInput);
      if (!this.memory.hidden && memory !== this.memoryShown) body.memoryGiB = memory;
      this.busy = true;
      this.submit.disabled = true;
      // The pull comes first; when it fails, nothing is recreated.
      if (!this.pull.hidden && this.pullBox.checked) {
        this.status.textContent = t('image.pulling');
        try {
          const info = await pullImage((s) => { this.status.textContent = t('image.pullingFor', { seconds: s }); });
          if (info.update.phase === 'failed') throw new Error(info.update.message);
        } catch (error) {
          this.status.textContent = t('recreate.notRecreated', { message: error.message });
          if (error.status === 401 || error.status === 403) invalidateSession();
          this.busy = false;
          this.submit.disabled = false;
          return;
        }
      }
      this.status.textContent = t('recreate.recreating');
      // Like a delete, it gives up a start in progress (the server cancels it).
      card.recreating = true;
      card.message.hidden = true;
      card.disconnect(t('card.recreating'));
      card.update(card.sandbox);
      let failed = [];
      try {
        const result = await api('/api/sandboxes/' + encodeURIComponent(name) + '/recreate', { method: 'POST', body: JSON.stringify(body), timeoutMs: 610000 });
        if (result.ok !== true) throw new Error(t('recreate.unknownResult'));
        failed = carryFailures(result.failed);
        this.busy = false;
        if (failed.length) this.status.textContent = t('recreate.doneExcept', { failures: carryMessage(failed) });
        else this.close();
        card.autoArmed = true;
      } catch (error) {
        failed = error.failed || [];
        this.status.textContent = t('recreate.failed', { message: error.message }) + (failed.length ? ' ' + carryMessage(failed) : '');
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.busy = false;
        card.recreating = false;
        this.submit.disabled = false;
      }
      await refreshSandboxes({ force: true }).catch(() => {});
      if (!card.disposed) { card.update(card.sandbox); card.autoConnect(); }
    }

    dispose() { this.root.remove(); }
  }

  // A sandbox's providers: attach and detach. A change reaches the
  // processes started afterwards (OpenShell puts the variables into new
  // processes only), so after one on a running sandbox the panel offers to
  // restart it now; あとで leaves the card marked 再起動待ち.
  class ProviderPanel {
    constructor(card) {
      this.card = card;
      this.root = element('section', 'side-panel provider-panel');
      bindAttribute(this.root, 'aria-label', 'card.providers.label');
      this.root.hidden = true;
      this.note = bind(element('p', 'panel-meta'), 'card.providers.note');
      this.status = element('p', 'panel-meta', '');
      this.status.setAttribute('role', 'status');
      this.list = element('div', 'volume-list');
      this.restartBox = element('div', 'restart-choice');
      this.restartBox.setAttribute('role', 'group');
      this.restartBox.hidden = true;
      this.restartText = element('p', 'panel-meta', '');
      this.restartNow = bind(button('button-start', '', () => this.restart()), 'card.providers.restartNow');
      this.restartLater = bind(button('button-subtle', '', () => { this.restartBox.hidden = true; }), 'card.providers.later');
      const choice = element('div', 'login-form');
      choice.append(this.restartNow, this.restartLater);
      this.restartBox.append(this.restartText, choice);
      // A rule that would carry the provider's credential uninspected:
      // named, with the fix (remove those endpoints, then attach).
      this.conflictBox = element('div', 'conflict-choice');
      this.conflictBox.setAttribute('role', 'group');
      this.conflictBox.hidden = true;
      this.closeButton = bind(button('button-subtle', '', () => { this.close(); this.card.restoreFocus(); }), 'common.close');
      this.root.append(panelHeader({ key: 'nav.providers' }, this.closeButton), this.note, this.restartBox, this.conflictBox, this.status, this.list);
    }

    toggle() { if (this.root.hidden) this.open(); else this.close(); }

    async open() {
      this.root.hidden = false;
      this.restartBox.hidden = true;
      await this.refresh();
    }

    close() {
      this.root.hidden = true;
      this.restartBox.hidden = true;
      this.status.textContent = '';
      if (this.applyTimer) clearTimeout(this.applyTimer);
      this.applyTimer = 0;
    }

    async refresh(done = '') {
      this.status.textContent = t('nav.loading');
      try {
        const error = await loadProviders();
        this.status.textContent = error ? t('common.listFailed', { message: error }) : done;
        this.render();
      } catch (error) {
        this.status.textContent = t('common.listFailed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
    }

    render() {
      const name = this.card.sandbox.name;
      const attached = providerView.list.filter((p) => p.attached.includes(name));
      const nodes = [];
      // Providers of profiles Iwato does not ship (imported with
      // OpenShell's CLI, or of a profile Iwato no longer has) go under
      // その他, so that they can still be detached.
      for (const profile of providerView.profiles.concat([{ id: '', label: t('providers.other') }])) {
        const list = providerView.list.filter((p) => profile.id ? p.kind === profile.id : !providerView.profiles.some((x) => x.id === p.kind));
        if (!list.length) continue;
        const group = element('section', 'volume-group');
        const head = element('h3', 'volume-sandbox', profile.label);
        group.append(head);
        // One per profile: they set the same variables (the server checks
        // the other ones' variables). Each MCP server has its own.
        const holder = profile.id && profile.id !== 'iwato-mcp' ? attached.find((p) => p.kind === profile.id) : null;
        for (const p of list) {
          const row = element('div', 'volume-row provider-row');
          const on = p.attached.includes(name);
          row.dataset.attached = String(on);
          const info = element('div', 'volume-info');
          const head = element('span', 'volume-path', p.name);
          const applying = p.applying.find((a) => a.sandbox === name);
          if (applying && applying.state === 'pending') head.append(element('span', 'tag-applying', t('card.providers.applying')));
          info.append(head, element('span', 'panel-meta', on ? t('card.providers.attached') : holder ? t('card.providers.detachOther', { name: holder.name }) : (profile.id ? '' : p.profile + ' · ') + p.keys.join(', ')));
          if (applying && applying.state !== 'pending') info.append(applyNote(applying, false));
          if (profile.oauth && needsReauthorization(p.refresh)) info.append(element('span', 'panel-meta provider-refresh', t('card.providers.reauthorize')));
          if (!profile.oauth && profile.id && !p.keys.length) info.append(element('span', 'panel-meta provider-refresh', t('card.providers.noValues')));
          const action = on ? button('button-disconnect', t('policy.remove'), () => this.change(p, false)) : button('button-subtle', t('card.providers.attach'), () => this.change(p, true));
          action.disabled = !state.authorized || (!on && !!holder);
          row.append(info, action);
          group.append(row);
          if (on && p.mcp) group.append(guideBox(t('card.providers.guide'), p.mcp.guide));
        }
        nodes.push(group);
      }
      if (!nodes.length) nodes.push(element('p', 'panel-meta', t('card.providers.none')));
      this.list.replaceChildren(...nodes);
      // While the sandbox applies a change, look again (反映待ち goes away).
      if (this.applyTimer) clearTimeout(this.applyTimer);
      this.applyTimer = 0;
      if (!this.root.hidden && providerView.list.some((p) => p.applying.some((a) => a.sandbox === name && a.state === 'pending'))) {
        this.applyTimer = setTimeout(async () => {
          this.applyTimer = 0;
          if (this.root.hidden) return;
          try { await loadProviders(); this.render(); } catch (_) { /* the next open reads it again */ }
        }, 3000);
      }
    }

    // Why the provider cannot be attached yet, with the fixes: endpoints
    // that would carry its credential uninspected (removed), and endpoints
    // its rule would make ambiguous (an audited one switched to enforce,
    // here with the requests it allows now or in the policy tab from the
    // ones it logged; or removed).
    showConflicts(p, conflicts = [], ambiguities = []) {
      const list = element('ul', 'conflict-list');
      for (const c of conflicts) {
        list.append(element('li', '', t('card.providers.conflict', { rule: c.rule, where: c.host + ':' + c.ports.join(','), mode: c.mode }) + (c.binaries.length ? t('card.providers.conflict.binaries', { binaries: c.binaries.join(', ') }) : '')));
      }
      for (const a of ambiguities) {
        const allows = a.access ? (accessLabel(a.access) || a.access) : a.allows.map((r) => (r.method === '*' ? t('policy.method.all') : r.method) + ' ' + pathLabel(r.path)).join(', ');
        const item = element('li', 'conflict-ambiguity', t('card.providers.ambiguity', { rule: a.rule, endpoint: a.endpoint, details: window.IwatoI18n.list(window.IwatoRefusals.details(a)) }) + (allows ? t('card.providers.allows', { allows }) : ''));
        item.dataset.rule = a.rule;
        list.append(item);
      }
      const choice = element('div', 'login-form');
      const enforceable = ambiguities.length > 0 && ambiguities.every((a) => a.fix === 'enforce');
      if (enforceable) {
        choice.append(button('button-start', t('card.providers.fix.enforce'), () => this.fix(p, 'enforce')));
        const audited = ambiguities.find((a) => a.audited);
        if (audited) {
          choice.append(button('button-subtle', t('card.providers.fix.fromLog'), () => {
            this.conflictBox.hidden = true;
            this.close();
            this.card.showPolicyRule(audited.rule, t('card.providers.fix.fromLog.note', { rule: audited.rule, host: audited.host, provider: p.name }));
          }));
        }
      }
      choice.append(button(enforceable ? 'button-subtle' : 'button-start', t('card.providers.fix.remove'), () => this.fix(p, 'remove')));
      choice.append(button('button-subtle', t('providers.oauth.cancel'), () => { this.conflictBox.hidden = true; }));
      const intro = [];
      if (conflicts.length) intro.push(t('card.providers.conflicts.intro', { name: p.name }));
      if (ambiguities.length) intro.push(t('card.providers.ambiguities.intro', { name: p.name }) + t(enforceable ? 'card.providers.ambiguities.enforce' : 'card.providers.ambiguities.remove'));
      this.conflictBox.replaceChildren(element('p', 'panel-meta', intro.join('\n')), list, choice);
      this.conflictBox.hidden = false;
    }

    // A refused attach the panel offers fixes for: shown, true.
    showRefusal(p, error) {
      if (!error.conflicts?.length && !error.ambiguities?.length) return false;
      this.showConflicts(p, error.conflicts || [], error.ambiguities || []);
      this.status.textContent = t('card.providers.notYet', { name: p.name });
      return true;
    }

    async fix(p, mode = 'remove') {
      const name = this.card.sandbox.name;
      if (!state.authorized || this.busy) return;
      this.conflictBox.hidden = true;
      this.status.textContent = mode === 'enforce' ? t('card.providers.enforcing') : t('card.providers.removing');
      try {
        await api('/api/sandboxes/' + encodeURIComponent(name) + '/providers/fix', { method: 'POST', body: JSON.stringify({ provider: p.name, mode }), timeoutMs: 70000 });
      } catch (error) {
        this.status.textContent = t(mode === 'enforce' ? 'card.providers.enforceFailed' : 'card.providers.removeFailed', { message: error.message });
        if (error.status === 401 || error.status === 403) invalidateSession();
        return;
      }
      await this.change(p, true);
    }

    async change(p, attach) {
      const name = this.card.sandbox.name;
      if (!state.authorized || this.busy) return;
      this.busy = true;
      this.restartBox.hidden = true;
      this.conflictBox.hidden = true;
      this.status.textContent = t(attach ? 'card.providers.attaching' : 'card.providers.detaching', { name: p.name });
      try {
        const result = await api('/api/sandboxes/' + encodeURIComponent(name) + '/providers/' + (attach ? 'attach' : 'detach'), { method: 'POST', body: JSON.stringify({ provider: p.name }), timeoutMs: 70000 });
        const done = t(attach ? 'card.providers.attachedDone' : 'card.providers.detachedDone', { name: p.name }) + (result.restart === true || this.card.sandbox.status === 'running' ? '' : t('card.providers.nextStart'));
        if (result.restart === true) {
          this.restartText.textContent = t('card.providers.restartText');
          this.restartBox.hidden = false;
        }
        await refreshSandboxes({ force: true });
        await this.refresh(done);
      } catch (error) {
        try {
          if (attach && this.showRefusal(p, error)) return;
        } catch (_) { /* the error as it came, below */ }
        errorContent(this.status, t(attach ? 'card.providers.attachFailed' : 'card.providers.removeFailed', { message: error.message }), error.raw);
        if (error.status === 401 || error.status === 403) invalidateSession();
      } finally {
        this.busy = false;
      }
    }

    // The restart shows on the terminal, and a failure in the card.
    async restart() {
      this.close();
      this.card.selectTab('terminal');
      const failure = await this.card.restart();
      if (failure) this.card.showError(t('card.providers.restartFailed', { message: failure }));
    }

    dispose() { this.root.remove(); }
  }

  class SandboxCard {
    constructor(sandbox) {
      this.sandbox = sandbox;
      this.connection = 'disconnected';
      this.desired = false;
      this.ended = false; // the session exited or was refused (resume leaves it)
      this.disposed = false;
      this.starting = false;
      this.stopping = false;
      this.generation = 0;
      this.attempt = 0;
      this.socket = null;
      this.reconnectTimer = null;
      this.connectTimer = null;
      this.probeTimer = null;
      this.probeNonce = 0;
      this.resizeFrame = null;
      this.revealFrame = null;
      this.heldHeight = 0;
      this.terminal = null;
      this.size = null;
      this.lastSize = '';
      // Terminal sessions of the sandbox; one is shown (and attached) at a time.
      this.termNames = ['main'];
      // Terminals being closed: their tabs show it until the list comes back.
      this.closingTerms = new Set();
      this.termMulti = false;
      // Sessions started by an older version: restarting them gets its fixes.
      this.termOutdated = [];
      // Sessions from before a provider change (they lack it).
      this.providerOutdated = [];
      // Terminals that only a restart of the sandbox renews (an older
      // terminal daemon, or main in a sandbox without one).
      this.sandboxRestart = ['main'];
      this.termName = savedTerm(sandbox.name);
      this.resolved = new Map(); // terminal + '\n' + path → resolvePath's
      this.termNew = false;
      this.termStates = new Map(); // by name, of GET /api/terminals
      // 'terminal' or 'sandbox' while one restarts (setRestarting).
      this.restarting = '';
      // When each stopped terminal stopped, as last seen here (stoppedUnseen).
      this.seenStops = {};
      this.split = savedSplit();
      this.splitFits = false;
      this.createElements();
      this.update(sandbox);
      this.setConnection('disconnected', t('conn.none'));
      // Side by side, the size follows the divider and the window once they
      // rest, not on every step.
      this.observer = new ResizeObserver(() => {
        if (this.root.dataset.split !== 'true') { this.scheduleFit(); return; }
        clearTimeout(this.splitFitTimer);
        this.splitFitTimer = setTimeout(() => this.scheduleFit(), 150);
      });
      this.observer.observe(this.host);
      this.cardObserver = new ResizeObserver(() => this.checkSplitFits());
      this.cardObserver.observe(this.root);
    }

    createElements() {
      this.root = element('article', 'terminal-card');
      this.root.setAttribute('aria-label', t('card.label', { name: this.sandbox.name }));
      const header = element('div', 'card-header');
      const titleWrap = element('div', 'card-title-wrap');
      const icon = element('span', 'sandbox-icon', '›_');
      icon.setAttribute('aria-hidden', 'true');
      const titleText = element('div');
      titleText.style.minWidth = '0';
      this.title = element('h2', 'card-title');
      // The shown terminal's title, before the sandbox's name.
      this.termTitle = element('span', 'card-term-title');
      this.termTitle.hidden = true;
      titleText.append(this.title, this.termTitle);
      titleWrap.append(icon, titleText);
      this.badge = element('span', 'badge');
      // A provider changed while it ran: restarting gives every terminal the change.
      this.restartBadge = bind(element('span', 'badge badge-restart'), 'card.restartPending');
      bindAttribute(this.restartBadge, 'title', 'card.restartPending.title');
      this.restartBadge.hidden = true;
      // CPU, memory and the GPU (the home when stopped); opens the Resources tab.
      this.resRow = new resUI.Row(() => this.chooseTab('resources'));
      header.append(titleWrap, this.badge, this.restartBadge, this.resRow.root);
      this.detail = element('p', 'card-detail');
      const toolbar = element('div', 'card-toolbar');
      // Made with an older supervisor or sandbox image than new sandboxes get: recreating updates them.
      this.recreateBadge = bind(button('badge badge-recreate', '', () => { if (this.recreation.root.hidden) this.toggleSide(this.recreation); }), 'card.recreateToUpdate');
      bindAttribute(this.recreateBadge, 'title', 'card.recreateToUpdate.title');
      this.recreateBadge.hidden = true;
      this.restartBadge.after(this.recreateBadge);
      // Only the step the sandbox needs next stays in view; the rarer views
      // and actions sit in the ⋯ menu at the end of the tab row.
      const actions = element('div', 'card-actions');
      // An item that opens nothing in its place gives the keyboard back.
      const item = (label, run) => button('button-subtle card-menu-item', label, () => { this.closeActionMenu(); run(); this.restoreFocus(); });
      this.startButton = button('button-start', t('card.start'), () => this.start());
      this.stopButton = item(t('card.stop'), () => this.stop());
      this.connectButton = button('button-primary', t('card.connect'), () => this.connect());
      this.reconnectButton = bind(item('', () => this.connect()), 'card.reconnect');
      this.deleteButton = bind(item('', () => this.toggleSide(this.deletion)), 'card.delete');
      this.recreateButton = bind(item('', () => this.toggleSide(this.recreation)), 'card.recreate');
      this.providerButton = bind(item('', () => this.toggleSide(this.providers)), 'card.providers');
      this.moreButton = button('button-subtle button-icon', '⋯', () => { if (this.actionMenu.hidden) this.openActionMenu(); else { this.closeActionMenu(); this.restoreFocus(); } });
      bindAttribute(this.moreButton, 'aria-label', 'card.more');
      this.moreButton.setAttribute('aria-haspopup', 'menu');
      this.moreButton.setAttribute('aria-expanded', 'false');
      this.actionMenu = element('div', 'card-menu');
      this.actionMenu.setAttribute('role', 'menu');
      this.actionMenu.hidden = true;
      for (const [key, b] of Object.entries({ start: this.startButton, stop: this.stopButton, connect: this.connectButton, reconnect: this.reconnectButton, delete: this.deleteButton, recreate: this.recreateButton, providers: this.providerButton })) b.dataset.action = key;
      for (const b of [this.stopButton, this.reconnectButton, this.deleteButton, this.recreateButton, this.providerButton]) b.setAttribute('role', 'menuitem');
      // The rarer views open from the menu, first; the open one is marked
      // there and shows as the current tab.
      this.viewItems = {};
      for (const key of ['links', 'text', 'files', 'resources']) {
        const view = bind(button('button-subtle card-menu-item card-menu-view', '', () => {
          this.closeActionMenu();
          this.selectTab(key);
          if (!touchScreen()) this.viewTab.focus();
        }), 'tab.' + key);
        view.setAttribute('role', 'menuitem');
        view.dataset.view = key;
        this.viewItems[key] = view;
        this.actionMenu.append(view);
      }
      const separator = element('div', 'card-menu-sep');
      separator.setAttribute('role', 'separator');
      this.actionMenu.append(separator, this.reconnectButton, this.providerButton, this.stopButton, this.recreateButton, this.deleteButton);
      actions.append(this.startButton, this.connectButton);
      toolbar.append(actions);
      const surface = element('div', 'terminal-surface');
      this.surface = surface;
      this.host = element('div', 'terminal-host');
      this.placeholder = element('div', 'terminal-placeholder');
      const mark = element('div', 'placeholder-mark', '›_');
      mark.setAttribute('aria-hidden', 'true');
      this.placeholderTitle = element('strong', '', t('card.placeholder.running.title'));
      this.placeholderText = element('p', '', t('card.placeholder.running.text'));
      this.placeholder.append(mark, this.placeholderTitle, this.placeholderText);
      surface.append(this.host, this.placeholder);
      const footer = element('div', 'card-footer');
      this.connectionLabel = element('div', 'connection-label');
      this.connectionLabel.setAttribute('role', 'status');
      const connectionDot = element('span', 'small-dot');
      connectionDot.setAttribute('aria-hidden', 'true');
      this.connectionText = element('span', 'connection-text');
      this.connectionLabel.append(connectionDot, this.connectionText);
      // The size shows only for a moment after it changes.
      this.dimensions = element('span', 'dimensions', '— × —');
      this.dimensions.hidden = true;
      this.fullscreenButton = bind(item('', () => this.toggleFullscreen()), 'card.fullscreen');
      bindAttribute(this.fullscreenButton, 'title', 'card.fullscreen.title');
      // iPhone Safari cannot show an element fullscreen; do not offer a dead button.
      this.fullscreenButton.hidden = !document.fullscreenEnabled;
      this.footer = footer;
      // The connection's state (when not connected) and a new size show
      // over the terminal, so they never change its size.
      this.pasteStatus = element('span', 'paste-status');
      this.pasteStatus.setAttribute('role', 'status');
      this.pasteStatus.hidden = true;
      surface.append(this.connectionLabel, this.dimensions, this.pasteStatus);
      footer.append(this.createKeyBar());
      this.fullscreenButton.setAttribute('role', 'menuitem');
      this.actionMenu.append(this.fullscreenButton);
      // The text stays selectable (to copy it); only the button closes it.
      this.message = element('div', 'card-message');
      this.message.setAttribute('role', 'alert');
      this.message.hidden = true;
      this.messageText = element('span', 'card-message-text');
      const closeMessage = element('button', 'card-message-close', '×');
      closeMessage.type = 'button';
      bindAttribute(closeMessage, 'title', 'common.close');
      bindAttribute(closeMessage, 'aria-label', 'common.close');
      closeMessage.addEventListener('click', () => { this.message.hidden = true; });
      this.message.append(this.messageText, closeMessage);
      // The terminal is the main view. Everything else takes its place, so
      // the page never scrolls: the most used ones as tabs, the rest from
      // the ⋯ menu at the end of the row; approvals get a badge while they wait.
      this.tabs = element('div', 'card-tabs');
      this.tabList = element('div', 'card-tab-list');
      this.tabList.setAttribute('role', 'tablist');
      this.tabButtons = {};
      for (const key of ['terminal', 'policy', 'editor', 'ports']) {
        const tab = button('card-tab', t('tab.' + key), () => this.chooseTab(key));
        tab.className = 'card-tab';
        tab.setAttribute('role', 'tab');
        tab.badge = element('span', 'tab-badge');
        tab.badge.hidden = true;
        tab.append(tab.badge);
        this.tabButtons[key] = tab;
        this.tabList.append(tab);
      }
      // The view a menu item opened (choosing it again reloads it).
      this.viewTab = button('card-tab', '', () => this.selectTab(this.root.dataset.tab));
      this.viewTab.className = 'card-tab';
      this.viewTab.setAttribute('role', 'tab');
      this.viewTab.setAttribute('aria-selected', 'true');
      this.viewTab.hidden = true;
      this.tabList.append(this.viewTab);
      // The editor and the terminal side by side, offered on wide cards.
      this.splitButton = button('button-subtle button-icon split-toggle', '', () => this.toggleSplit());
      this.splitButton.append(element('span', 'split-icon'));
      bindAttribute(this.splitButton, 'aria-label', 'card.split');
      bindAttribute(this.splitButton, 'title', 'card.split');
      this.splitButton.setAttribute('aria-pressed', String(this.split.on));
      this.splitButton.hidden = true;
      this.tabs.append(this.tabList, this.splitButton, this.moreButton, this.actionMenu);
      this.divider = element('div', 'split-divider');
      this.divider.setAttribute('role', 'separator');
      this.divider.setAttribute('aria-orientation', 'vertical');
      this.divider.setAttribute('aria-valuemin', '0');
      this.divider.setAttribute('aria-valuemax', '100');
      bindAttribute(this.divider, 'aria-label', 'card.split.divider');
      this.divider.tabIndex = 0;
      this.root.addEventListener('focusin', (event) => {
        if (this.surface.contains(event.target)) this.lastPane = 'terminal';
        else if (this.editor?.root.contains(event.target)) this.lastPane = 'editor';
      });
      this.divider.addEventListener('pointerdown', (event) => this.dragSplit(event));
      this.divider.addEventListener('keydown', (event) => {
        const step = event.key === 'ArrowLeft' ? -0.05 : event.key === 'ArrowRight' ? 0.05 : 0;
        if (!step) return;
        event.preventDefault();
        this.setSplitAt(this.split.at + step);
        saveSplit(this.split);
      });
      // The agent's proposals waiting, over whatever view is open.
      this.proposalBar = element('div', 'proposal-bar');
      this.proposalBar.setAttribute('role', 'status');
      this.proposalBar.hidden = true;
      this.proposalText = element('span', 'proposal-bar-text');
      this.proposalReview = bind(button('button-start', '', () => this.reviewProposals()), 'proposalBar.review');
      this.proposalLater = bind(button('button-subtle', '', () => { this.proposalsLater = new Set(this.waitingProposals().map((p) => p.id)); this.renderProposalBar(); }), 'proposalBar.later');
      this.proposalBar.append(this.proposalText, this.proposalReview, this.proposalLater);
      this.proposalsLater = new Set();
      this.termTabs = element('div', 'term-tabs');
      this.termTabs.setAttribute('role', 'group');
      bindAttribute(this.termTabs, 'aria-label', 'tab.terminal');
      this.termTabs.hidden = true;
      this.termNotice = element('div', 'term-notice');
      this.termNotice.setAttribute('role', 'status');
      this.termNoticeText = element('span', 'term-notice-text');
      this.termRestartButton = button('button-start', t('term.restart'), () => this.termNoticeAction());
      this.termNotice.append(this.termNoticeText, this.termRestartButton);
      this.termNotice.hidden = true;
      this.root.append(header, this.detail, this.tabs, toolbar, surface, footer, this.message, this.termNotice, this.proposalBar, this.divider);
      this.setSplitAt(this.split.at);
      this.policy = new PolicyPanel(this.sandbox);
      this.policy.onChange = () => { this.renderTabs(); renderPendingTotal(); this.followPolicy(); };
      this.selectTab('terminal');
      this.links = new LinksPanel(this.sandbox, () => this.terminal, (found) => this.openPath(found), (path) => this.resolvePath(path).promise);
      this.deletion = new DeletePanel(this);
      this.recreation = new RecreatePanel(this);
      this.providers = new ProviderPanel(this);
      this.text = new TextPanel(this.sandbox, () => this.terminal);
      this.files = new FilesPanel(this.sandbox);
      this.editor = new EditorPanel(this.sandbox, () => state.selected === this.sandbox.name);
      this.ports = new ingressUI.PortsPanel(this.sandbox, openSettings);
      this.resources = new resUI.Panel(this.sandbox, resStore);
      for (const panel of [this.links, this.text, this.files, this.editor, this.ports, this.resources]) panel.onClose = () => this.selectTab('terminal');
      // Closing the editor side by side leaves the terminal alone.
      this.editor.onClose = () => { if (this.root.dataset.split === 'true') this.toggleSplit(false, 'terminal'); else this.selectTab('terminal'); };
      this.root.append(this.policy.root, this.links.root, this.deletion.root, this.text.root, this.providers.root, this.files.root, this.editor.root, this.ports.root, this.recreation.root, this.resources.root);
      grid.append(this.root);
      this.nav = button('nav-sandbox', '', () => this.open(!touchScreen()));
      this.nav.className = 'nav-sandbox';
      this.navDot = element('span', 'small-dot');
      this.navDot.setAttribute('aria-hidden', 'true');
      this.navTitle = element('span', 'nav-name');
      const arrow = element('span', 'nav-arrow', '›');
      arrow.setAttribute('aria-hidden', 'true');
      this.navStop = element('span', 'stopped-mark');
      bindAttribute(this.navStop, 'title', 'nav.stopped');
      this.navStop.hidden = true;
      this.navPending = element('span', 'tab-badge');
      this.navPending.hidden = true;
      this.nav.append(this.navDot, this.navTitle, this.navPending, this.navStop, arrow);
      $('sandbox-nav').append(this.nav, this.termTabs);
      this.navRecreate = element('span', 'recreate-mark', '↻');
      bindAttribute(this.navRecreate, 'title', 'card.recreateToUpdate.title');
      this.navRecreate.hidden = true;
      this.navStop.after(this.navRecreate);
    }

    // From the sidebar, or Ctrl+1–9 (a key: a keyboard, so focus on phones too).
    open(focus) {
      selectCard(this);
      this.loadTerms();
      this.selectTab('terminal');
      closeMenu();
      if (!focus) return;
      if (this.terminal) this.terminal.focus();
      else this.connectButton.disabled ? this.startButton.focus() : this.connectButton.focus();
    }

    openActionMenu() {
      this.actionMenu.hidden = false;
      this.moreButton.setAttribute('aria-expanded', 'true');
      // Closes on the next click elsewhere (Esc: escapeTarget).
      this.menuDismiss = (event) => {
        if (!this.actionMenu.contains(event.target) && !this.moreButton.contains(event.target)) this.closeActionMenu();
      };
      document.addEventListener('pointerdown', this.menuDismiss, true);
    }

    closeActionMenu() {
      this.actionMenu.hidden = true;
      this.moreButton.setAttribute('aria-expanded', 'false');
      if (!this.menuDismiss) return;
      document.removeEventListener('pointerdown', this.menuDismiss, true);
      this.menuDismiss = null;
    }

    // The policy tab with one rule open and in view, and a note on top.
    showPolicyRule(rule, note) {
      this.selectTab('policy');
      this.policy.focusRule(rule, note);
    }

    // Side by side: the editor on the left (its file tree at the card's
    // edge, as in the tab), the terminal on the right; while the terminal
    // or the editor tab is chosen. The other tabs and views take its place.
    termShown() { return this.root.dataset.tab === 'terminal' || this.root.dataset.split === 'true'; }

    showTerminal() {
      const selected = state.selected === this.sandbox.name;
      this.terminal?.setVisible(selected && this.termShown(), selected);
    }

    splitShown(key = this.root.dataset.tab) {
      return this.split.on && this.splitFits && this.sandbox.status !== 'not-created' && (key === 'terminal' || key === 'editor');
    }

    toggleSplit(on = !this.split.on, key) {
      this.split.on = on;
      saveSplit(this.split);
      this.splitButton.setAttribute('aria-pressed', String(on));
      const tab = this.root.dataset.tab;
      this.selectTab(key || (on && tab !== 'editor' ? 'terminal' : tab));
    }

    setSplitAt(at) {
      const width = this.root.clientWidth || 0;
      // Both panes keep a usable width (unknown before the card is laid out).
      const min = width > 2 * splitMinPane ? splitMinPane / width : 0.1;
      this.split.at = Math.min(1 - min, Math.max(min, at));
      this.root.style.setProperty('--split', (this.split.at * 100).toFixed(2) + '%');
      this.divider.setAttribute('aria-valuenow', String(Math.round(this.split.at * 100)));
    }

    dragSplit(event) {
      if (event.button !== 0) return;
      event.preventDefault();
      const divider = this.divider;
      divider.setPointerCapture?.(event.pointerId);
      this.root.classList.add('split-dragging');
      const move = (e) => {
        const box = this.root.getBoundingClientRect();
        if (box.width) this.setSplitAt((e.clientX - box.left) / box.width);
      };
      const end = () => {
        divider.removeEventListener('pointermove', move);
        divider.removeEventListener('pointerup', end);
        divider.removeEventListener('pointercancel', end);
        divider.removeEventListener('lostpointercapture', end);
        this.root.classList.remove('split-dragging');
        saveSplit(this.split);
      };
      divider.addEventListener('pointermove', move);
      divider.addEventListener('pointerup', end);
      divider.addEventListener('pointercancel', end);
      // Also when the divider goes away mid-drag (the card got narrow).
      divider.addEventListener('lostpointercapture', end);
    }

    // A card too narrow for both falls back to the tabs.
    checkSplitFits() {
      const fits = this.root.clientWidth >= splitMinWidth;
      if (fits) this.setSplitAt(this.split.at);
      if (fits === this.splitFits) return;
      this.splitFits = fits;
      this.splitButton.hidden = !fits;
      if (this.split.on) this.layoutTabs(this.root.dataset.tab);
    }

    // Shows what the chosen tab shows, without moving the keyboard.
    layoutTabs(key) {
      const split = this.splitShown(key);
      this.root.dataset.split = String(split);
      this.showTerminal();
      for (const [name, tab] of Object.entries(this.tabButtons)) tab.setAttribute('aria-selected', String(name === key || (split && (name === 'terminal' || name === 'editor'))));
      if (!this.editor) return split;
      if (split && this.editor.root.hidden) {
        // Shown beside the terminal, it does not take the keyboard.
        const active = document.activeElement;
        this.editor.show();
        if (document.activeElement !== active) {
          if (active && active !== document.body) active.focus();
          else document.activeElement?.blur?.();
        }
      } else if (!split && key !== 'editor' && !this.editor.root.hidden) this.editor.hide();
      if (split) this.scheduleFit();
      return split;
    }

    // A tab chosen by the owner. Side by side, its pane takes the keyboard
    // even from the other pane (a click does not focus a button in Safari
    // or Firefox on macOS, so the keyboard would stay where it was).
    chooseTab(key) {
      this.selectTab(key);
      if (!this.splitShown(key) || touchScreen()) return;
      if (key === 'editor') this.editor.focusTarget().focus();
      else if (this.terminal) this.terminal.focus();
    }

    // These panels share the body: one at a time. One that is working stays.
    toggleSide(panel) {
      const others = [this.deletion, this.recreation, this.providers].filter((p) => p !== panel && !p.root.hidden);
      if (others.some((p) => p.busy)) return;
      for (const p of others) p.close();
      panel.toggle();
    }

    selectTab(key) {
      const changed = this.root.dataset.tab !== key;
      this.root.dataset.tab = key;
      const split = this.layoutTabs(key);
      if (this.nav) this.renderTermTabs();
      for (const [name, view] of Object.entries(this.viewItems)) {
        if (name === key) view.setAttribute('aria-current', 'true');
        else view.removeAttribute('aria-current');
      }
      this.viewTab.hidden = !this.viewItems[key];
      if (this.viewItems[key]) this.viewTab.textContent = t('tab.' + key);
      if (this.proposalBar) this.renderProposalBar();
      const panels = { links: this.links, text: this.text, files: this.files, editor: this.editor, ports: this.ports, resources: this.resources };
      for (const [name, panel] of Object.entries(panels)) if (name !== key && !(split && name === 'editor') && panel && !panel.root.hidden) panel.hide();
      if (split && key === 'editor') {
        // The terminal stays; the editor gets the keyboard (as its tab does).
        if (!touchScreen()) this.editor.focusTarget().focus();
      } else if (key === 'terminal') {
        // Choosing the tab shown already gives the terminal the keyboard.
        if (!changed) { this.focusUnlessTouch(); return; }
        // The surface had no size while hidden; fit once it is laid out again.
        this.scheduleFit();
        this.focusUnlessTouch();
      } else if (panels[key]) {
        // Choosing the tab again reloads it (new terminal output).
        panels[key].show();
      } else if (changed) {
        this.policy.refresh();
      }
      this.policyShown = key === 'policy';
      this.followPolicy();
    }

    // The policy tab, while it shows on the selected card, reads the policy
    // with the sandbox list (every 10 s; each read makes the server read
    // the draft, the policy, the logs and the providers), and every 2 s
    // while a change waits for the sandbox to load it or the owner just
    // acted. Otherwise the list's pending proposals keep the badges; a
    // sandbox that is not running, which gets none, is read once.
    pollProposals(pending) {
      if (this.policyShown && state.selected === this.sandbox.name) this.policy.refresh();
      else if (pending) this.policy.setWaiting(pending);
      else if (!this.policy.waitingAgent) this.policy.refresh();
    }

    followPolicy() {
      const fast = Boolean(this.policyShown && this.policy.following());
      if (fast === Boolean(this.policyTimer)) return;
      clearInterval(this.policyTimer);
      this.policyTimer = null;
      if (!fast) return;
      this.policyTimer = setInterval(() => {
        if (!document.hidden) this.policy.refresh();
        // Following ends with no read to notice it.
        this.followPolicy();
      }, 2000);
    }

    // Terminals whose program reported an end (notifier.go) and that the owner has
    // not looked at since, here: the sandbox shown with that terminal, the
    // page visible. They are marked on the sidebar entry and their tabs.
    // While the owner uses some page no push tells it (presence.go).
    stoppedUnseen() {
      const stopped = this.sandbox.stopped || {};
      if (state.selected === this.sandbox.name && this.termShown() && !document.hidden && stopped[this.termName]) this.seenStops[this.termName] = stopped[this.termName];
      const unseen = Object.keys(stopped).filter((name) => this.seenStops[name] !== stopped[name]);
      this.navStop.hidden = !unseen.length;
      return unseen;
    }

    termList() {
      if (!this.desired && state.selected !== this.sandbox.name) return this.termNames;
      return this.termNames.includes(this.termName) ? this.termNames : [...this.termNames, this.termName];
    }

    // What the server says of this sandbox's terminals. One it does not know
    // yet, or one that went away, has the list read again.
    setTermStates(list) {
      const before = this.termStates;
      this.termStates = new Map(list.map((item) => [item.term, item]));
      const changed = list.some((item) => !this.termNames.includes(item.term)) || this.termNames.some((name) => before.has(name) && !this.termStates.has(name));
      // A 304 on the next poll would skip retrying loadTerms if it fails or is deferred.
      if (changed) resetTermCache(false);
      if (changed && !this.closingTerms.size && !this.readingTerms) {
        this.readingTerms = true;
        this.loadTerms().finally(() => { this.readingTerms = false; });
      }
      this.renderTermTabs();
    }

    // What the agent says it works on (iwato-topic), else the title the
    // terminal's program set, without its spinner or a shell's
    // user and host.
    termTitleOf(name) {
      const { topic, title: set = '' } = this.termStates.get(name) || {};
      if (topic) return topic;
      const title = window.IwatoAgents.titleOf(this.termAgent(name), set.replace(/^[^\p{L}\p{N}/~.]+/u, '').replace(/^[\w.-]+@[\w.-]+:\s*/, '').trim());
      return title === '~' ? '' : title;
    }

    // The agent in the terminal's foreground, '' for anything else.
    termAgent(name) {
      const { program, title } = this.termStates.get(name) || {};
      return window.IwatoAgents.agentOf(program, title);
    }

    // From the sidebar.
    showTerm(name) {
      const isNew = !name;
      if (isNew) name = this.addTerm();
      if (state.selected !== this.sandbox.name) {
        // Chosen first: selecting connects the card's terminal and counts it as seen.
        if (name !== this.termName) this.leaveFor(name);
        this.termNew = isNew;
        selectCard(this);
      }
      closeMenu();
      this.switchTerm(name, isNew);
      if (!this.desired) this.connect();
      if (!touchScreen()) this.terminal?.focus();
    }

    // How texts name a terminal: its title, else its number.
    termCalled(name) {
      const title = this.termTitleOf(name);
      return title ? t('term.titled', { title: title.length > 60 ? title.slice(0, 60) + '…' : title }) : t('term.name', { name: this.termLabel(name) });
    }

    // termLabel is a terminal's place in the list (the order it started),
    // not its name: closing one renumbers those after it, as Alt+N counts.
    termLabel(name) {
      const index = this.termList().indexOf(name);
      return index < 0 ? (name === 'main' ? '1' : name) : String(index + 1);
    }

    // The Nth terminal of the tabs, while they show.
    termAt(index) {
      return this.termTabs.hidden ? undefined : this.termList()[index];
    }

    renderTermTabs() {
      renderNavCurrent();
      const unseen = this.stoppedUnseen();
      const names = this.termList();
      this.termTabs.hidden = !this.termMulti || this.sandbox.status !== 'running';
      const shown = state.selected === this.sandbox.name ? this.termName : '';
      const title = shown && !this.termTabs.hidden ? this.termTitleOf(shown) : '';
      this.termTitle.hidden = !title;
      this.termTitle.textContent = title;
      const rows = names.map((name) => {
        const { state: at = '', kind = '', msg = '', background = [] } = this.termStates.get(name) || {};
        return { name, agent: this.termAgent(name), title: this.termTitleOf(name), at, kind, msg, background, shown: name === shown, outdated: !this.restarting && this.termOutdated.includes(name), provider: !this.restarting && this.providerOutdated.includes(name), unseen: unseen.includes(name), closing: this.closingTerms.has(name) };
      });
      const key = JSON.stringify([rows, state.authorized, window.IwatoI18n.language()]);
      if (key !== this.termTabsKey) {
        this.termTabsKey = key;
        this.drawTermTabs(rows);
      }
      // A provider change outweighs a version note: it changes what works.
      const providerStale = this.providerOutdated.includes(this.termName);
      const whole = this.sandboxRestart.includes(this.termName);
      this.termNotice.hidden = !!this.restarting || this.sandbox.status !== 'running' || (!this.termOutdated.includes(this.termName) && !providerStale);
      this.termNotice.dataset.kind = providerStale ? 'provider' : 'version';
      const label = this.termCalled(this.termName);
      this.termNoticeText.textContent = !providerStale
        ? t(whole ? 'term.notice.outdatedSandbox' : 'term.notice.outdated', { name: label })
        : t(whole ? 'term.notice.providerSandbox' : 'term.notice.provider', { name: label });
      this.termRestartButton.textContent = whole ? t('term.restartSandbox') : t('term.restart');
      this.termRestartButton.disabled = !state.authorized;
    }

    drawTermTabs(rows) {
      const nodes = rows.map((row, index) => {
        const { name, closing } = row;
        const tab = element('span', 'term-tab');
        tab.dataset.state = row.at;
        tab.setAttribute('aria-current', String(row.shown));
        const label = String(index + 1);
        const select = button('term-select', '', () => this.showTerm(name));
        if (row.agent) select.append(window.IwatoAgents.mark(row.agent));
        const title = element('span', 'term-title', row.title || t('term.name', { name: label }));
        const left = row.at === 'background' ? window.IwatoI18n.list(row.background) || row.msg : '';
        if (left) {
          const texts = element('span', 'term-texts');
          texts.append(title, element('span', 'term-background', t('term.background', { what: left })));
          select.append(texts);
        } else select.append(title);
        select.title = (row.title ? row.title + '\n' : '') + (row.agent ? window.IwatoAgents.nameOf(row.agent) + '\n' : '') + t('term.name', { name: label }) + (index < 9 ? ' (Alt+' + (index + 1) + ')' : '');
        if (row.outdated) {
          select.append(element('span', 'term-outdated', t('term.outdated')));
          select.title += t('term.outdated.title');
        }
        if (row.provider) {
          select.append(element('span', 'term-outdated term-provider', t('card.restartPending')));
          select.title += t('term.providerOutdated.title');
        }
        if (row.unseen) {
          select.append(element('span', 'stopped-mark'));
          select.title += t('term.stopped.title');
        }
        if (termStates.includes(row.at)) {
          const what = t('term.state.' + (row.at === 'blocked' && termKinds.includes(row.kind) ? row.kind : row.at));
          select.title += '\n' + what + (left || row.msg ? ': ' + (left || row.msg) : '');
        }
        const close = button('term-close', '×', () => this.killTerm(name));
        close.title = t(closing ? 'term.closing' : 'term.close', { name: this.termCalled(name) });
        close.setAttribute('aria-label', close.title);
        close.disabled = !state.authorized || closing;
        if (closing) {
          tab.classList.add('closing');
          tab.setAttribute('aria-busy', 'true');
          select.disabled = true;
          close.replaceChildren(element('span', 'term-spinner'));
        }
        tab.append(select, close);
        return tab;
      });
      const add = button('term-add', '＋', () => this.showTerm(''));
      add.title = t('term.new.in', { name: this.sandbox.name });
      add.setAttribute('aria-label', add.title);
      add.disabled = !state.authorized || rows.length >= maxTerms;
      const at = [...this.termTabs.children].findIndex((node) => document.activeElement && node.contains(document.activeElement));
      this.termTabs.replaceChildren(...nodes, add);
      if (at >= 0) (nodes[at]?.children[0] || add).focus({ preventScroll: true });
      const current = nodes.find((node, i) => rows[i].shown);
      // Its title can come later and make it wider.
      const shown = current ? this.termName + '\n' + this.termTitleOf(this.termName) : '';
      if (current && this.termTabsShown !== shown) current.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
      this.termTabsShown = shown;
    }

    // Lists the running sessions; false when that failed.
    async loadTerms() {
      if (!state.authorized || this.sandbox.status !== 'running') return false;
      try {
        const result = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/terminals');
        if (this.disposed || !Array.isArray(result.terminals)) return false;
        this.termNames = result.terminals.filter((name) => typeof name === 'string' && termNamePattern.test(name));
        this.termOutdated = Array.isArray(result.outdated) ? result.outdated.filter((name) => typeof name === 'string' && termNamePattern.test(name)) : [];
        this.providerOutdated = Array.isArray(result.providerOutdated) ? result.providerOutdated.filter((name) => typeof name === 'string' && termNamePattern.test(name)) : [];
        this.sandboxRestart = Array.isArray(result.restartSandbox) ? result.restartSandbox.filter((name) => typeof name === 'string' && termNamePattern.test(name)) : ['main'];
        this.termMulti = result.multi === true;
        this.renderTermTabs();
        return true;
      } catch (_) {
        return false;
      }
    }

    switchTerm(name, isNew = false) {
      this.termNew = isNew;
      if (name !== this.termName) {
        this.terminal?.clearResume?.();
        this.termName = name;
        if (name) saveTerm(this.sandbox.name, name);
        this.renderTermTabs();
        // Also after the shown session ended: the other one may be running.
        if (this.desired || this.ended) this.connect();
      }
      if (this.root.dataset.tab !== 'terminal') this.selectTab('terminal');
      else this.focusUnlessTouch();
    }

    // Shows a session and attaches it (a notification click asked for it).
    openTerm(name) {
      if (this.sandbox.status !== 'running') { this.selectTab('terminal'); return; }
      this.switchTerm(name);
      if (!this.desired) this.connect();
    }

    // The terminal to show once the card is selected.
    leaveFor(name) {
      this.disconnect();
      this.terminal?.clearResume?.();
      this.termNew = false;
      this.termName = name;
      saveTerm(this.sandbox.name, name);
    }

    addTerm() {
      // The smallest free number (1 is main, when it has ended).
      const used = new Set(this.termNames);
      let n = 2;
      while (used.has(String(n))) n += 1;
      const name = used.has('main') ? String(n) : 'main';
      this.termNames = [...this.termNames, name];
      return name;
    }

    async killTerm(name) {
      if (!state.authorized) return;
      if (!(await askConfirm(t('term.close.confirm', { name: this.termCalled(name) }), { ok: t('term.close.ok'), danger: true }))) return;
      if (this.closingTerms.has(name)) return;
      const current = name === this.termName;
      const index = this.termNames.indexOf(name);
      if (current) this.stopSocket();
      this.closingTerms.add(name);
      this.renderTermTabs();
      try {
        await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/terminals/' + encodeURIComponent(name) + '/kill', { method: 'POST', body: '{}' });
      } catch (error) {
        const text = t('term.close.failed', { message: error.message });
        if (state.selected === this.sandbox.name) this.showError(text); else showNotice(this.sandbox.name, text);
        if (error.status === 401 || error.status === 403) invalidateSession();
      }
      try {
        await this.loadTerms();
      } finally {
        this.closingTerms.delete(name);
      }
      if (!this.disposed) this.renderTermTabs();
      if (current && !this.disposed) this.showTermAfter(index);
    }

    // Ends the shown session and starts it again with the current version.
    async restartTerm() {
      const name = this.termName;
      if (!state.authorized) return;
      if (!(await askConfirm(t('term.restart.confirm', { name: this.termCalled(name) }), { ok: t('term.restart.ok'), danger: true }))) return;
      if (this.disposed || name !== this.termName) return;
      this.termOutdated = this.termOutdated.filter((n) => n !== name);
      this.providerOutdated = this.providerOutdated.filter((n) => n !== name);
      this.termNew = true;
      this.connect(false, true);
    }

    // After the shown session ended: show its neighbour, or main (which
    // attaching starts again).
    showTermAfter(index) {
      const rest = this.termNames.filter((name) => name !== this.termName);
      const next = rest[Math.min(Math.max(index - 1, 0), rest.length - 1)] || 'main';
      if (state.selected !== this.sandbox.name) { this.leaveFor(next); this.renderTermTabs(); return; }
      this.termName = '';
      this.switchTerm(next);
    }

    // The tabs' labels in the current language (each is the text before its badge).
    relabelTabs() {
      for (const [key, tab] of Object.entries(this.tabButtons)) {
        const label = tab.firstChild;
        if (label && label.nodeType === 3) label.nodeValue = t('tab.' + key);
      }
      if (this.viewItems[this.root.dataset.tab]) this.viewTab.textContent = t('tab.' + this.root.dataset.tab);
      this.renderProposalBar();
    }

    waitingProposals() {
      return this.policy?.waitingAgent || [];
    }

    // One line over the open view while the agent's proposals wait, until
    // あとで; a proposal that arrives after it brings the line back. Not on
    // the policy tab, which lists them.
    renderProposalBar() {
      const waiting = this.waitingProposals();
      const fresh = waiting.some((p) => !this.proposalsLater.has(p.id));
      this.proposalBar.hidden = !fresh || this.root.dataset.tab === 'policy';
      if (this.proposalBar.hidden) return;
      const p = this.nextProposal(waiting);
      const where = p.endpoints.map((e) => (e.host || t('policy.anyHost')) + (e.ports.length ? ':' + e.ports.join(',') : '')).join(', ') || p.summary || p.rule;
      const program = p.binaries[0] ? ' (' + p.binaries[0].split('/').pop() + (p.binaries.length > 1 ? t('policy.more', { count: p.binaries.length - 1 }) : '') + ')' : '';
      this.proposalText.textContent = t('proposalBar.text', { count: waiting.length, what: where + program });
      this.proposalText.title = this.proposalText.textContent;
      this.proposalReview.disabled = !state.authorized;
    }

    // The proposal the line names: the first not put off with あとで.
    nextProposal(waiting) {
      return waiting.find((p) => !this.proposalsLater.has(p.id)) || waiting[0];
    }

    // The policy tab, with the proposal the line names opened.
    reviewProposals() {
      const next = this.nextProposal(this.waitingProposals());
      if (next) this.policy.wanted = next.id;
      this.policy.showView('list');
      this.selectTab('policy');
    }

    // The policy tab's and the sidebar entry's badges count the agent's
    // proposals waiting for the owner (not OpenShell's automatic ones;
    // agentPending).
    renderTabs() {
      if (!this.policy) return;
      const count = this.policy.waitingAgent?.length || 0;
      const tab = this.tabButtons.policy;
      const value = count ? String(count) : '';
      for (const badge of [tab.badge, this.navPending]) {
        if (badge.textContent !== value) badge.textContent = value;
        badge.hidden = !count;
      }
      tab.title = count ? t('tab.policy.pending', { count }) : '';
      this.navPending.title = tab.title;
      this.renderProposalBar();
    }

    // Keys a phone keyboard lacks. Buttons keep focus on the terminal so the
    // on-screen keyboard stays open; Ctrl applies to the next typed key.
    createKeyBar() {
      const bar = element('div', 'key-bar');
      bindAttribute(bar, 'aria-label', 'keys.label');
      const keys = [['Esc', '\x1b'], ['Tab', '\t'], ['⇧Tab', '\x1b[Z'], ['Ctrl', null], ['↑', '\x1b[A'], ['↓', '\x1b[B'], ['←', '\x1b[D'], ['→', '\x1b[C'],
        ['^C', '\x03'], ['^B', '\x02'], [t('keys.paste'), 'paste'], [t('keys.image'), 'image'], ['|', '|'], ['/', '/'], ['~', '~'], ['-', '-']];
      // 画像 picks images to paste (a phone has no screenshot to paste).
      const picker = element('input');
      picker.type = 'file';
      picker.accept = 'image/*';
      picker.multiple = true;
      picker.hidden = true;
      picker.setAttribute('aria-hidden', 'true');
      picker.addEventListener('change', () => {
        const files = Array.from(picker.files || []);
        picker.value = '';
        if (files.length) this.pasteImages(files);
      });
      bar.append(picker);
      for (const [label, sequence] of keys) {
        const key = button('key', label, () => {
          if (sequence === 'paste') { this.pasteFromClipboard(); return; }
          if (sequence === 'image') { if (this.desired && this.connection === 'connected') picker.click(); return; }
          if (sequence === null) { this.ctrlArmed = !this.ctrlArmed; key.setAttribute('aria-pressed', String(this.ctrlArmed)); return; }
          // Arrows follow the application cursor mode, as typed ones (term.js).
          const data = this.terminal?.modes?.appCursor ? sequence.replace(/^\x1b\[([A-D])$/, '\x1bO$1') : sequence;
          if (this.desired && this.connection === 'connected') this.send({ type: 'input', data });
          if (this.terminal) { this.terminal.toBottom(); this.terminal.focus(); }
        });
        key.className = 'key';
        key.addEventListener('pointerdown', (event) => event.preventDefault());
        if (sequence === null) { this.ctrlKey = key; key.setAttribute('aria-pressed', 'false'); }
        if (sequence === 'paste' || sequence === 'image') bind(key, 'keys.' + sequence);
        bar.append(key);
      }
      return bar;
    }

    // Pastes the clipboard through the terminal (bracketed paste when the
    // shell asks for it). Where the page may not read the clipboard, a box takes a manual paste.
    async pasteFromClipboard() {
      if (!this.terminal || !this.desired || this.connection !== 'connected') return;
      try {
        const text = await navigator.clipboard.readText();
        if (text) { this.terminal.paste(text); this.terminal.focus(); return; }
      } catch (_) {}
      this.showPasteBox();
    }

    // Images pasted or dropped on the terminal, or picked with 画像, go into
    // the sandbox (POST .../paste-image); their paths are then pasted as
    // text, each followed by a space: Claude Code takes an image file's
    // path as the image. One batch at a time, in order.
    pasteImages(files) {
      this.pasteQueue = (this.pasteQueue || Promise.resolve()).then(() => this.uploadImages(Array.from(files).slice(0, 10)));
      return this.pasteQueue;
    }

    async uploadImages(files) {
      const live = () => !this.disposed && this.terminal && this.desired && this.connection === 'connected';
      if (!live()) return;
      const images = files.filter((f) => pasteImageTypes.includes(f.type));
      if (images.length < files.length) this.showError(t('error.paste_type'));
      for (const [i, file] of images.entries()) {
        if (file.size > maxPasteImage) { this.showError(t('error.paste_too_large', { max: maxPasteImage >> 20 })); continue; }
        this.pasteStatus.textContent = images.length > 1 ? t('paste.sendingOf', { n: i + 1, count: images.length }) : t('paste.sending');
        this.pasteStatus.hidden = false;
        try {
          const data = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/paste-image', { method: 'POST', headers: { 'Content-Type': file.type }, body: file, timeoutMs: 120000 });
          if (typeof data.path !== 'string' || !data.path.startsWith('/') || data.path.length > 4096 || /[\x00-\x1f\x7f]/.test(data.path)) throw new Error(t('app.badResponse'));
          if (!live()) return;
          this.terminal.paste(shellWord(data.path));
          this.send({ type: 'input', data: ' ' });
        } catch (error) {
          this.showError(t('paste.failed', { message: error.message }));
          if (error.status === 401 || error.status === 403) invalidateSession();
          return;
        } finally {
          this.pasteStatus.hidden = true;
        }
      }
      this.focusUnlessTouch();
    }

    showPasteBox() {
      if (!this.pasteBox) {
        this.pasteBox = element('div', 'paste-box');
        const input = element('textarea', 'paste-input');
        bindAttribute(input, 'placeholder', 'paste.placeholder');
        bindAttribute(input, 'aria-label', 'paste.label');
        input.rows = 3;
        const sendButton = bind(button('button-start', '', () => {
          if (input.value && this.terminal && this.connection === 'connected') this.terminal.paste(input.value);
          input.value = '';
          this.pasteBox.hidden = true;
          if (this.terminal) this.terminal.focus();
        }), 'paste.send');
        const close = bind(button('button-subtle', '', () => { input.value = ''; this.pasteBox.hidden = true; this.focusUnlessTouch(); }), 'common.close');
        const actions = element('div', 'panel-buttons');
        actions.append(sendButton, close);
        this.pasteBox.append(input, actions);
        this.pasteInput = input;
        this.footer.append(this.pasteBox);
      }
      this.pasteBox.hidden = false;
      this.pasteInput.focus();
    }

    // Browsers handle Ctrl+W/T/N before the page. In fullscreen, the Keyboard
    // Lock API (Chromium) hands them to the terminal; holding Esc exits.
    async toggleFullscreen() {
      const surface = this.host.parentElement;
      if (document.fullscreenElement) { await document.exitFullscreen?.().catch(() => {}); return; }
      if (!surface?.requestFullscreen) return;
      try {
        await surface.requestFullscreen({ navigationUI: 'hide' });
        await navigator.keyboard?.lock?.();
      } catch (_) {}
      this.scheduleFit();
      if (this.terminal) this.terminal.focus();
    }

    applyCtrl(data) {
      if (!this.ctrlArmed || data.length !== 1) return data;
      this.ctrlArmed = false;
      this.ctrlKey?.setAttribute('aria-pressed', 'false');
      const code = data.toUpperCase().charCodeAt(0);
      return code >= 64 && code <= 95 ? String.fromCharCode(code - 64) : data;
    }

    update(sandbox) {
      this.sandbox = sandbox;
      this.policy.sandbox = sandbox;
      this.links.sandbox = sandbox;
      this.text.sandbox = sandbox;
      this.files.sandbox = sandbox;
      this.editor.sandbox = sandbox;
      this.ports.sandbox = sandbox;
      this.resources.sandbox = sandbox;
      this.title.textContent = sandbox.name;
      this.title.title = sandbox.name;
      this.navTitle.textContent = sandbox.name;
      this.root.setAttribute('aria-label', t('card.label', { name: sandbox.name }));
      this.nav.setAttribute('aria-label', t('card.nav', { name: sandbox.name }));
      const currentStatus = this.starting ? 'starting' : this.stopping ? 'stopping' : sandbox.status;
      // A sandbox that is not running shows the start placeholder; once it
      // exists in OpenShell (stopped, failed, being made) its policy tab
      // stays, so a policy that keeps it from starting can be fixed.
      this.root.dataset.collapsed = String(sandbox.status !== 'running');
      this.root.dataset.created = String(sandbox.status !== 'not-created');
      if (this.editor && String(this.splitShown()) !== this.root.dataset.split) this.layoutTabs(this.root.dataset.tab);
      // The files tab stays too: a stopped sandbox's drive and credentials;
      // and the ports tab: what publishing does while stopped; and the
      // editor: its unsaved text.
      if (sandbox.status !== 'running' && (sandbox.status === 'not-created' || !['policy', 'files', 'editor', 'ports', 'resources'].includes(this.root.dataset.tab)) && this.root.dataset.tab !== 'terminal') this.selectTab('terminal');
      if (this.root.dataset.tab === 'files' && this.filesShown !== sandbox.status) this.files.refresh();
      if (this.root.dataset.tab === 'ports' && this.filesShown !== sandbox.status) this.ports.refresh();
      if (!this.editor.root.hidden && this.filesShown !== sandbox.status) this.editor.render();
      this.filesShown = sandbox.status;
      this.badge.textContent = statusKeys[currentStatus] ? t(statusKeys[currentStatus]) : currentStatus;
      this.badge.dataset.state = currentStatus;
      this.recreateBadge.hidden = this.navRecreate.hidden = !sandbox.recreateToUpdate && !sandbox.imageOutdated;
      const recreateTitle = !sandbox.imageOutdated ? 'card.recreateToUpdate.title' : sandbox.recreateToUpdate ? 'card.recreateToUpdate.both' : 'card.imageOutdated.title';
      bindAttribute(this.recreateBadge, 'title', recreateTitle);
      bindAttribute(this.navRecreate, 'title', recreateTitle);
      const pending = sandbox.status === 'running' && sandbox.restartPending === true;
      const shownPending = pending && !this.restarting;
      if (shownPending !== !this.restartBadge.hidden && sandbox.status === 'running') this.termsLoaded = false;
      this.restartBadge.hidden = !shownPending;
      this.renderResources();
      if (!pending) this.providerOutdated = [];
      this.navDot.style.background = sandbox.status === 'running' ? '#8ddeba' : sandbox.status === 'error' ? '#f39b9b' : '#778497';
      // The terminals ended: when it stops, unless one opens.
      const stopIn = sandbox.status === 'running' && sandbox.autoStopAt ? Math.max(0, Math.round(sandbox.autoStopAt - Date.now() / 1000)) : -1;
      this.detail.textContent = sandbox.detail || (stopIn >= 0 ? t('autostop.pending', { seconds: stopIn }) : '');
      this.detail.title = this.detail.textContent;
      this.detail.dataset.state = sandbox.status;
      if (sandbox.status !== 'running') {
        this.termNames = ['main'];
        this.termMulti = false;
        this.termsLoaded = false;
        // Its last screen would look live: the placeholder shows instead.
        if (this.terminal && !this.desired) {
          this.terminal.dispose();
          this.terminal = null;
          this.placeholder.hidden = false;
        }
      } else if (!this.termsLoaded) {
        this.termsLoaded = true;
        resetTermCache(false);
        this.loadTerms();
      }
      this.renderTermTabs();
      if (!this.terminal) {
        const key = 'card.placeholder.' + (['running', 'starting', 'error'].includes(sandbox.status) ? sandbox.status : 'stopped');
        this.placeholderTitle.textContent = t(key + '.title');
        this.placeholderText.textContent = t(key + '.text');
      }
      if (this.restarting) {
        this.placeholder.hidden = false;
        this.placeholderTitle.textContent = t('card.restarting.title');
        this.placeholderText.textContent = this.restarting === 'terminal'
          ? t('term.restarting.text', { name: this.termCalled(this.termName) })
          : t(currentStatus === 'stopping' ? 'card.restarting.stopping' : 'card.restarting.starting');
      } else if (this.terminal) this.placeholder.hidden = true;
      this.updateButtons();
    }

    renderResources() {
      const u = resStore.get(this.sandbox.name);
      // The list is newer than the last numbers when it just stopped or started.
      const shown = u && u.running === (this.sandbox.status === 'running') ? u : null;
      this.resRow.update(shown, resStore.settings);
      this.viewItems.resources.hidden = resStore.settings.hide;
      if (this.root.dataset.tab === 'resources') this.resources.render();
    }

    updateButtons() {
      const busy = this.connection === 'connecting';
      const working = this.starting || this.stopping || !!this.recreating;
      // A start in progress (this page's, or another's the server reports)
      // can be given up with 停止.
      const starting = this.starting || this.sandbox.status === 'starting';
      this.startButton.disabled = !state.authorized || working || starting || this.sandbox.status === 'running' || this.desired || state.imagesReady === false;
      this.startButton.textContent = starting ? t('card.starting') : t('card.start');
      this.connectButton.disabled = !state.authorized || working || busy || this.sandbox.status !== 'running';
      for (const key of ['links', 'text']) this.viewItems[key].disabled = !state.authorized || this.sandbox.status !== 'running';
      this.deleteButton.disabled = !state.authorized || this.stopping || !!this.recreating;
      this.recreateButton.disabled = !state.authorized || this.stopping || !!this.recreating || state.imagesReady === false;
      this.recreateButton.title = state.imagesReady === false ? t('card.waitImages') : t('card.recreate.title');
      this.stopButton.disabled = !state.authorized || this.stopping || (!starting && (this.starting || this.sandbox.status !== 'running'));
      this.stopButton.textContent = this.stopping ? t('card.stopping') : starting ? t('card.cancelStart') : t('card.stop');
      this.stopButton.title = starting ? t('card.cancelStart.title') : t('card.stop.title');
      this.connectButton.textContent = busy ? t('card.connecting') : this.connection === 'reconnecting' ? t('card.reconnectNow') : t('card.connect');
      // While connected, reconnecting is a menu item; the button is for getting connected.
      this.connectButton.hidden = this.connection === 'connected' || (this.sandbox.status !== 'running' && !this.desired);
      this.startButton.hidden = this.sandbox.status === 'running' && !this.starting;
      this.reconnectButton.hidden = this.connection !== 'connected';
      this.reconnectButton.disabled = this.connectButton.disabled;
      this.startButton.title = state.imagesReady === false ? t('card.waitImages') : this.sandbox.status === 'running' ? t('card.start.running') : t('card.start.title');
      this.connectButton.title = this.reconnectButton.title = t('card.connect.title');
    }

    setConnection(kind, label) {
      this.connection = kind;
      // Being connected is the normal state: only the others are shown.
      this.connectionLabel.hidden = kind === 'connected' || !!this.restarting;
      this.connectionLabel.dataset.state = kind;
      this.connectionText.textContent = label;
      this.connectionText.title = label;
      this.updateButtons();
      summary();
    }

    // A restart shows on the terminal until the new session's first output
    // (or the attach fails): the old screen and the connection's state hide.
    setRestarting(kind) {
      this.restarting = kind;
      this.surface.dataset.restarting = String(!!kind);
      this.connectionLabel.hidden = !!kind || this.connection === 'connected';
      this.update(this.sandbox);
    }

    showError(message) {
      this.messageText.textContent = message;
      this.message.hidden = false;
    }

    // The notice's button: the terminal starts again, or the sandbox does
    // when only that renews it (sandboxRestart).
    termNoticeAction() {
      if (this.sandboxRestart.includes(this.termName)) return this.restart({ ask: true });
      return this.restartTerm();
    }

    // Stop then start: every terminal gets the sandbox's current providers.
    // Resolves to '' once it runs again, else to why not (null: not confirmed).
    async restart({ ask = false } = {}) {
      if (ask && !(await askConfirm(t('card.restart.confirm', { name: this.sandbox.name }), { ok: t('term.restart.ok'), danger: true }))) return null;
      if (this.stopping || this.starting || this.recreating) return t('card.restart.busy');
      if (this.sandbox.status !== 'running') return t('card.restart.notRunning');
      this.opError = '';
      this.setRestarting('sandbox');
      try {
        if (!(await this.stop({ confirmed: true }))) return this.opError || t('card.restart.notStopped');
        // Stopped: start even when the list could not say so yet.
        await this.start({ force: true });
        return this.sandbox.status === 'running' ? '' : this.opError || t('card.restart.notStarted');
      } finally {
        // An attach in progress ends it (connect).
        if (!this.disposed && !this.desired) this.setRestarting('');
      }
    }

    // Stop the sandbox only; start resumes the sandbox.
    // While a start is in progress, stop gives it up (the server cancels it).
    async stop({ confirmed = false } = {}) {
      const starting = this.starting || this.sandbox.status === 'starting';
      if (this.stopping || this.disposed || !state.authorized || (!starting && this.sandbox.status !== 'running')) return false;
      if (!confirmed && !(await askConfirm(t(starting ? 'card.cancelStart.confirm' : 'card.stop.confirm', { name: this.sandbox.name }),
        { ok: starting ? t('card.cancelStart.ok') : t('card.stop.ok'), danger: true }))) return false;
      this.stopping = true;
      this.canceling = starting;
      this.message.hidden = true;
      this.disconnect(t('card.stoppingNow'));
      this.update(this.sandbox);
      try {
        const result = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/stop', { method: 'POST', body: '{}', timeoutMs: 310000 });
        if (result.ok !== true) throw new Error(t('card.stop.unknownResult'));
        if (this.disposed) return false;
        if (result.canceled === true) this.showError(typeof result.detail === 'string' ? window.IwatoI18n.serverError(result.code, null, result.detail.slice(0, 1000)) : t('card.startCanceled'));
        await refreshSandboxes({ force: true });
        return true;
      } catch (error) {
        this.opError = error.message;
        if (!this.disposed) this.showError(t('card.stop.failed', { message: error.message }));
        if (error.status === 401 || error.status === 403) invalidateSession();
        return false;
      } finally {
        this.stopping = false;
        this.canceling = false;
        if (!this.disposed) this.update(this.sandbox);
      }
    }

    async start({ force = false } = {}) {
      if (this.starting || this.stopping || this.disposed || !state.authorized || (!force && this.sandbox.status === 'running')) return;
      this.starting = true;
      this.message.hidden = true;
      this.update(this.sandbox);
      try {
        const result = await api('/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/start', { method: 'POST', body: '{}', timeoutMs: 310000 });
        if (result.ok !== true) throw new Error(t('card.start.unknownResult'));
        if (this.disposed) return;
        // The start after a recreate that stopped short put its rules back.
        const failed = carryFailures(result.failed);
        if (failed.length) this.showError(t('card.startedExcept', { failures: carryMessage(failed) }));
        if (state.refreshing) await state.refreshing;
        this.autoArmed = true;
        await refreshSandboxes({ force: true });
      } catch (error) {
        this.opError = error.message;
        // A start the owner gave up (停止 or 削除) is not an error to show.
        if (!this.disposed && !this.canceling && !this.deleting && !this.recreating) this.showError(t('card.start.failed', { message: error.message }));
        if (error.status === 401 || error.status === 403) invalidateSession();
        if (!this.disposed && !this.canceling) await refreshSandboxes({ force: true }).catch(() => {});
      } finally {
        this.starting = false;
        if (!this.disposed) { this.update(this.sandbox); this.autoConnect(); }
      }
    }

    // The session's screen drawn in the DOM (web/term.js, internal/termsync).
    ensureTerminal() {
      if (this.terminal) return;
      if (typeof window.IwatoTerminal !== 'function') throw new Error(t('term.scriptMissing'));
      let gesture = 0;
      const mark = () => { gesture = Date.now(); };
      this.host.addEventListener('pointerup', mark, true);
      this.host.addEventListener('keyup', mark, true);
      this.terminal = new window.IwatoTerminal(this.host, {
        theme, fontFamily: terminalFont.ready ? terminalFont.family : terminalFont.fallback, fontSize: 12,
        send: (bytes) => this.sendRaw(bytes),
        input: (text) => {
          if (text.includes('\r')) this.forgetRelativePaths();
          if (this.desired && this.connection === 'connected') this.send({ type: 'input', data: text });
        },
        mapInput: (text) => this.applyCtrl(text),
        onLink: (url, event) => {
          if (!linkClick(event)) return;
          const found = window.IwatoLinks?.pathOf(url);
          if (found) this.openPath(found); else openLink(url);
        },
        openable: (url) => {
          const found = window.IwatoLinks?.pathOf(url);
          if (!found) return true;
          const entry = this.resolvePath(found.path);
          return entry.value !== undefined ? entry.value !== null : entry.promise.then((rel) => rel !== null);
        },
        // OSC 52 may only write the clipboard right after the owner's own
        // input, and links from programs in the sandbox (OSC 6464) open only then,
        // in the shown sandbox: output alone changes nothing.
        onClipboard: (text) => {
          if (Date.now() - gesture > 2000 || !navigator.clipboard) return;
          navigator.clipboard.writeText(text).catch(() => {});
        },
        onOpen: (url) => {
          if (state.selected !== this.sandbox.name || Date.now() - gesture > 5000) return;
          gesture = 0;
          if (window.IwatoLinks?.safeURL(url) === lastOpened.url && Date.now() - lastOpened.at < 5000) return;
          openLink(url);
        },
        onCursor: () => this.scheduleReveal(),
        onFiles: (files) => this.pasteImages(files)
      });
      this.showTerminal();
      this.host.addEventListener('pointerdown', () => this.claimSize(), true);
      this.placeholder.hidden = !this.restarting;
      if (!terminalFont.ready) terminalFont.loading.then(() => {
        if (!terminalFont.ready || !this.terminal || this.disposed) return;
        this.terminal.setFont(terminalFont.family);
        this.fit();
      });
    }

    // A path printed in the terminal as {promise, value}: the file under
    // the editor's root, or null when it does not open there (value is
    // undefined until known). The server takes a relative path from the
    // terminal's working directory. Answers are kept a short while, a
    // relative one only until the next Enter (the directory may change).
    resolvePath(path) {
      const now = Date.now();
      const key = this.termName + '\n' + path;
      const hit = this.resolved.get(key);
      if (hit && now - hit.at < 15000) return hit;
      if (this.resolved.size > 200) this.resolved.clear();
      const entry = { at: now, value: undefined };
      const url = '/api/sandboxes/' + encodeURIComponent(this.sandbox.name) + '/editor/resolve?term=' + encodeURIComponent(this.termName) + '&path=' + encodeURIComponent(path);
      // A folder's path ends in a slash.
      entry.promise = api(url, { timeoutMs: 70000 }).then((data) => String(data.path) + (data.dir === true ? '/' : ''), (error) => {
        // Only "not a file there" is kept: a stopped sandbox or a network error may pass.
        if (!(error.status >= 400 && error.status < 500 && error.status !== 409) && this.resolved.get(key) === entry) this.resolved.delete(key);
        return null;
      }).then((rel) => { entry.value = rel; return rel; });
      this.resolved.set(key, entry);
      return entry;
    }

    forgetRelativePaths() {
      for (const key of this.resolved.keys()) if (!/^[/~]/.test(key.slice(key.indexOf('\n') + 1))) this.resolved.delete(key);
    }

    // Opens a path printed in the terminal (IwatoLinks.findPaths) in the
    // editor: beside the terminal when side by side, else in its tab. One
    // that does not open is plain text: a tap on it focuses the terminal.
    async openPath(found) {
      const rel = await this.resolvePath(found.path).promise;
      if (this.disposed) return;
      if (rel === null) { if (touchScreen()) this.terminal?.focus(); return; }
      try {
        if (this.root.dataset.split !== 'true') this.selectTab('editor');
        if (rel.endsWith('/')) this.editor.showDir(rel.slice(0, -1));
        else await this.editor.open(rel, found.line ? { line: found.line, col: found.col } : null);
      } catch (error) {
        if (!this.disposed) this.showError(t('term.path.failed', { path: found.path, message: error.message }));
      }
    }

    sendRaw(bytes) {
      if (!this.desired || !this.socket || this.socket.readyState !== WebSocket.OPEN) return;
      try { this.socket.send(bytes); } catch (_) { /* reconnecting */ }
    }

    // Automatic focus (tab switch, connect, reconnect) must not pop up the
    // on-screen keyboard; on touch screens the owner taps the terminal. Nor
    // take the keyboard from a field being typed in (the paste box, a
    // panel's) or from another part of the page (a reconnect while the
    // owner types a new sandbox's name).
    focusUnlessTouch() {
      if (!this.terminal || touchScreen()) return;
      const active = document.activeElement;
      if (active && active !== document.body && !this.surface.contains(active) && (!this.root.contains(active) || active.matches('input, textarea, select, [contenteditable]'))) return;
      this.terminal.focus();
    }

    // After a menu, panel or dialog of the card closed: the terminal gets
    // the keyboard back when it had it before (typingCard).
    restoreFocus() {
      if (this.disposed || pendingConfirm || !this.deletion.root.hidden || !this.recreation.root.hidden || !this.providers.root.hidden) return;
      // Side by side, the pane that had it.
      if (this.root.dataset.split === 'true' && this.lastPane === 'editor') { this.editor.focusText(); return; }
      if (typingCard !== this || !this.termShown()) return;
      this.focusUnlessTouch();
    }

    // Every browser on a sandbox shares one PTY, sized by whichever resized
    // last (internal/hostterm). The browser being used takes the size back
    // when it is touched or typed in (once until it loses focus): after the
    // phone set it, the PC would otherwise keep the phone's width. Not on mere
    // focus or showing the page: each width change makes Claude Code redraw
    // the screen at the new width while the scrollback keeps the old rows, so
    // glancing at the other device would repeat a screenful of the output.
    claimSize() {
      this.sizeClaimed = true;
      this.lastSize = '';
      this.scheduleFit();
    }

    releaseSize() {
      this.sizeClaimed = false;
    }

    // While the on-screen keyboard is open the terminal keeps its rows: the
    // host keeps the height it had and the surface shows the part with the
    // cursor. Every resize makes full-screen programs (Claude Code too)
    // redraw.
    holdRows(on) {
      if (on && !this.heldHeight && this.terminal && this.host.clientHeight >= 20) {
        this.heldHeight = this.host.getBoundingClientRect().height; // what fit() counts rows from
        this.host.style.height = this.heldHeight + 'px';
      } else if (!on && this.heldHeight) {
        this.heldHeight = 0;
        this.host.style.height = '';
        this.host.style.transform = '';
      }
      this.scheduleReveal();
    }

    scheduleReveal() {
      if (!this.heldHeight || this.revealFrame !== null || this.disposed) return;
      this.revealFrame = requestAnimationFrame(() => { this.revealFrame = null; this.revealCursor(); });
    }

    // Shows the rows below the cursor too when they fit (Claude Code's input
    // box and status lines), else puts the cursor row at the bottom.
    revealCursor() {
      if (!this.heldHeight || !this.terminal) return;
      const style = getComputedStyle(this.surface);
      const visible = this.surface.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom);
      const row = this.terminal.cursorRow();
      const cell = this.terminal.cellH;
      const max = Math.max(0, this.heldHeight - visible);
      const shift = row * cell >= max ? max : Math.max(0, (row + 1) * cell - visible);
      this.host.style.transform = shift ? 'translateY(' + -Math.round(shift) + 'px)' : '';
    }

    scheduleFit() {
      if (this.resizeFrame !== null || this.disposed) return;
      this.resizeFrame = requestAnimationFrame(() => { this.resizeFrame = null; this.fit(); });
    }

    fit() {
      if (!this.terminal || this.disposed || this.host.clientWidth < 20 || this.host.clientHeight < 20) return;
      this.size = this.terminal.fit();
      const { cols, rows } = this.termSize();
      const dims = cols + ' × ' + rows;
      if (this.dimensions.textContent !== dims) {
        const first = this.dimensions.textContent.startsWith('—');
        this.dimensions.textContent = dims;
        if (!first) {
          this.dimensions.hidden = false;
          clearTimeout(this.dimensionsTimer);
          this.dimensionsTimer = setTimeout(() => { this.dimensions.hidden = true; }, 1500);
        }
      }
      this.sendResize();
    }

    send(payload) {
      if (!this.desired || !this.socket || this.socket.readyState !== WebSocket.OPEN) return;
      if (payload.type === 'input' && !this.sizeClaimed) {
        // Typing without a touch first: take the size before the input.
        this.sizeClaimed = true;
        this.lastSize = '';
        this.sendResize();
      }
      try {
        if (this.socket.bufferedAmount > 1024 * 1024) {
          this.disconnect(t('conn.backlog'));
          this.showError(t('conn.backlog.error'));
          return;
        }
        // Terminal input and size go as termsync messages.
        if (payload.type === 'input') this.socket.send(window.IwatoTerminal.inputMessage(payload.data));
        else if (payload.type === 'resize') this.socket.send(this.terminal.resizeMessage(payload.cols, payload.rows));
      } catch (_) {
        this.showError(t('conn.inputFailed'));
      }
    }

    // The size the terminal shows (the size that fits; the server's frames
    // follow it).
    termSize() {
      return this.size || { cols: 0, rows: 0 };
    }

    // On a touch screen fewer rows at the same width wait until they last
    // (settled): the on-screen keyboard and the browser's bars change the
    // height for a moment, and each row change makes Claude Code redraw its
    // last rows while the rows a shrink pushed into the scrollback stay
    // there, so they would show twice in the history.
    sendResize(settled = false) {
      if (!this.terminal || this.connection !== 'connected') return;
      const { cols, rows } = this.termSize();
      if (!cols || !rows) return;
      const size = this.sizeKey({ cols, rows });
      clearTimeout(this.shrinkTimer);
      if (size === this.lastSize) return;
      const [lastCols, lastRows] = this.lastSize.split(':').map(Number);
      if (!settled && touchScreen() && cols === lastCols && rows < lastRows) {
        this.shrinkTimer = setTimeout(() => this.sendResize(true), 1500);
        return;
      }
      this.lastSize = size;
      this.send({ type: 'resize', cols, rows });
    }

    // A size as sent, the pixels too: programs that draw images size them
    // by those.
    sizeKey({ cols, rows }) { return [cols, rows, ...this.terminal.pixels(cols, rows)].join(':'); }

    stopSocket() {
      this.stopProbe();
      clearTimeout(this.reconnectTimer);
      clearTimeout(this.connectTimer);
      this.reconnectTimer = null;
      this.connectTimer = null;
      this.generation += 1;
      const old = this.socket;
      this.socket = null;
      if (old && (old.readyState === WebSocket.OPEN || old.readyState === WebSocket.CONNECTING)) old.close(1000, 'Browser detached');
    }

    // Showing a running sandbox that is not connected connects it, once per
    // time it is shown or started (a failed attach is not retried by polling).
    armAutoConnect() {
      this.autoArmed = true;
      this.autoConnect();
    }

    autoConnect() {
      if (!this.autoArmed) return;
      if (state.selected !== this.sandbox.name) { this.autoArmed = false; return; }
      if (this.disposed || !state.authorized || this.starting || this.stopping || this.sandbox.status !== 'running') return;
      this.autoArmed = false;
      if (!this.desired) this.connect();
    }

    // The page came back (shown, focused, online): the shown sandbox's
    // terminal, when it is not connected or connecting, connects now instead
    // of waiting out its backoff or for the owner to press 接続. Not after a
    // process that exited or a refused session.
    resume() {
      if (state.selected !== this.sandbox.name || this.ended || this.socket) return;
      if (this.disposed || !state.authorized || this.starting || this.stopping || this.sandbox.status !== 'running') return;
      logEvent('resume', `${this.sandbox.name}/${this.termName}`);
      this.attempt = 0;
      this.connect(true);
    }

    // A phone that slept or changed networks can leave the socket dead
    // without a close: a ping that gets no answer in time drops it, and the
    // terminal attaches again at once.
    probe() {
      const socket = this.socket;
      if (this.probeTimer || this.noProbe || this.connection !== 'connected' || !socket || socket.readyState !== WebSocket.OPEN) return;
      this.probeNonce = (this.probeNonce + 1) % 128;
      try { socket.send(window.IwatoTerminal.pingMessage(this.probeNonce)); } catch (_) { return; }
      this.probeSent = Date.now();
      logEvent('probe', `${this.sandbox.name}/${this.termName}`);
      this.probeTimer = setTimeout(() => {
        this.probeTimer = null;
        if (this.disposed || !this.desired || socket !== this.socket) return;
        logEvent('probe-timeout', `${this.sandbox.name}/${this.termName}`);
        pageLog.trouble = true;
        this.attempt = 0;
        this.connect(true);
      }, 2500);
    }

    stopProbe() {
      clearTimeout(this.probeTimer);
      this.probeTimer = null;
    }

    // restart: the attach ends the session and starts it again (restartTerm).
    connect(isRetry = false, restart = false) {
      if (!state.authorized || this.disposed || this.starting) return;
      this.ended = false;
      if (this.sandbox.status !== 'running') {
        this.disconnect(t('conn.needsStart'));
        return;
      }
      this.stopSocket();
      this.desired = true;
      if (!isRetry) { this.attempt = 0; this.selectTab('terminal'); }
      this.message.hidden = true;
      try { this.ensureTerminal(); } catch (error) {
        this.desired = false;
        this.setConnection('error', t('conn.initError'));
        this.showError(error.message);
        return;
      }
      if (!isRetry) this.terminal.clearResume?.();
      const epoch = this.generation;
      const url = new URL('/ws/' + encodeURIComponent(this.sandbox.name), location.href);
      url.protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
      url.searchParams.set('csrf', state.csrf);
      url.searchParams.set('term', this.termName);
      if (this.termNew) url.searchParams.set('new', '1');
      if (restart) url.searchParams.set('restart', '1');
      let socket;
      try { socket = new WebSocket(url); } catch (_) {
        this.desired = false;
        this.setConnection('error', t('conn.error'));
        this.showError(t('conn.socketFailed'));
        return;
      }
      socket.binaryType = 'arraybuffer';
      this.socket = socket;
      if (restart) this.setRestarting('terminal');
      const logName = `${this.sandbox.name}/${this.termName}`, opened = Date.now();
      logEvent('ws-connect', `${logName} retry=${!!isRetry} attempt=${this.attempt}`);
      this.setConnection('connecting', isRetry ? t('conn.reconnecting') : t('conn.connecting'));
      const current = () => !this.disposed && this.desired && epoch === this.generation && socket === this.socket;
      this.connectTimer = setTimeout(() => { if (current() && socket.readyState === WebSocket.CONNECTING) { logEvent('ws-timeout', logName); pageLog.trouble = true; socket.close(); } }, 12000);
      socket.onopen = () => {
        const took = Date.now() - opened;
        logEvent('ws-open', `${logName} ${took}ms`);
        if (pageLog.trouble || took > 5000) sendPageLog();
        if (!current()) { socket.close(1000, 'Stale connection'); return; }
        clearTimeout(this.connectTimer);
        this.connectTimer = null;
        this.attempt = 0;
        this.sizeClaimed = true; // the size is sent on connecting
        // Connected first: the reconnect button leaves the header, so the
        // terminal is measured at the height it keeps. Measured before it,
        // every reconnect on a phone gave the program a row less, then the
        // row back, and Claude Code redrew twice, once at the wrong height.
        this.setConnection('connected', state.fake ? t('conn.connectedFake') : t('conn.connected'));
        // The hello carries the size; the session is attached at it. A
        // terminal that is not laid out (the card on another tab, as when
        // a notification opens the policies) has no size and leaves the
        // session's: it sends its own once shown (fit).
        this.size = this.host.clientWidth < 20 || this.host.clientHeight < 20 ? null : this.terminal.fit();
        socket.send(this.terminal.hello(this.size));
        this.lastSize = this.size ? this.sizeKey(this.size) : '';
        this.listOnData = true;
        this.fit();
        this.focusUnlessTouch();
      };
      socket.onmessage = (event) => {
        if (!current()) return;
        // Only binary terminal data is accepted. No HTML, JSON rendering, or eval.
        if (!(event.data instanceof ArrayBuffer)) return;
        const data = new Uint8Array(event.data);
        if (this.probeTimer) logEvent('probe-ok', `${logName} ${Date.now() - this.probeSent}ms`);
        this.stopProbe();
        if (window.IwatoTerminal.isPong(data)) return;
        if (this.listOnData) {
          // The session runs now (attaching started it): list them all.
          this.listOnData = false;
          this.termNew = false;
          this.loadTerms();
        }
        try {
          this.terminal.receive(data);
          maybeLoadBold(this.terminal);
        } catch (error) {
          this.disconnect(t('conn.renderError'));
          this.showError(t('conn.renderError.error', { message: error.message }));
        }
        if (this.restarting) this.setRestarting('');
      };
      socket.onerror = () => {
        if (current()) this.showError(t('conn.unverified'));
      };
      socket.onclose = async (event) => {
        logEvent('ws-close', `${logName} code=${event.code} after ${Date.now() - opened}ms`);
        if (!current()) return;
        clearTimeout(this.connectTimer);
        this.connectTimer = null;
        this.socket = null;
        const restarting = this.restarting === 'terminal';
        if (this.restarting) this.setRestarting('');
        // A server older than the ping refuses it (1008): reconnect as usual.
        const probed = !!this.probeTimer && event.code === 1008;
        if (probed) this.noProbe = true;
        this.stopProbe();
        // A session other than main that ended (exit, closed elsewhere, or
        // could not be created) is not attached again: show another one.
        // Main too when the terminal daemon keeps it (it ends like the others).
        if (this.termName !== 'main' || !this.sandboxRestart.includes('main')) {
          const failedNew = this.termNew;
          const index = this.termNames.indexOf(this.termName);
          const listed = await this.loadTerms();
          if (this.disposed || !this.desired || epoch !== this.generation) return;
          if (listed && !this.termNames.includes(this.termName)) {
            if (failedNew) this.showError(t('term.tooMany', { max: maxTerms }));
            this.showTermAfter(index);
            return;
          }
        }
        // The server could not attach and says why (an old version
        // in the sandbox, a session that ended); retrying would not help.
        if (event.code === 4500) {
          this.desired = false;
          this.setConnection('error', t('conn.failed'));
          const reason = closeReasonText(event.reason) || t('conn.failed.unknown');
          this.showError(restarting ? t('term.restart.failed', { message: reason }) : t('conn.failed.error', { reason }));
          return;
        }
        if (!probed && [1000, 1008, 4401, 4403].includes(event.code)) {
          this.desired = false;
          // The process exited or the session was refused: coming back to
          // the page does not attach again (resume).
          this.ended = event.code !== 1008;
          this.setConnection(event.code === 1000 ? 'disconnected' : 'error', event.code === 1000 ? t('conn.closed') : t('conn.refused'));
          if (event.code !== 1000) this.showError(t('conn.refused.error'));
          refreshSandboxes();
          return;
        }
        this.attempt += 1;
        const delay = Math.min(30000, 1000 * 2 ** Math.min(this.attempt - 1, 5)) + Math.floor(Math.random() * 350);
        logEvent('ws-retry', `${logName} in ${delay}ms attempt=${this.attempt}`);
        this.setConnection('reconnecting', t('conn.lost', { seconds: Math.ceil(delay / 1000) }));
        this.reconnectTimer = setTimeout(() => {
          this.reconnectTimer = null;
          if (!this.disposed && this.desired && epoch === this.generation) this.connect(true);
        }, delay);
      };
    }

    disconnect(label = t('conn.disconnected')) {
      this.desired = false;
      this.stopSocket();
      this.setConnection('disconnected', label);
      this.message.hidden = true;
    }

    dispose() {
      this.policyShown = false;
      clearInterval(this.policyTimer);
      this.policyTimer = null;
      this.disposed = true;
      this.policy.dispose();
      this.links.dispose();
      this.deletion.dispose();
      this.recreation.dispose();
      this.text.dispose();
      this.files.dispose();
      this.editor.dispose();
      this.ports.dispose();
      this.disconnect();
      this.observer.disconnect();
      this.cardObserver.disconnect();
      clearTimeout(this.splitFitTimer);
      if (this.resizeFrame !== null) cancelAnimationFrame(this.resizeFrame);
      if (this.revealFrame !== null) cancelAnimationFrame(this.revealFrame);
      if (this.terminal) this.terminal.dispose();
      this.root.remove();
      this.closeActionMenu();
      this.nav.remove();
      this.termTabs.remove();
    }
  }

  $('refresh-button').addEventListener('click', () => state.authorized ? refreshSandboxes({ force: true }) : authenticate());
  $('login-form').addEventListener('submit', (event) => {
    event.preventDefault();
    const token = parseToken($('login-input').value);
    $('login-input').value = '';
    if (!token) { showNotice(t('login.failed'), t('login.badFormat')); return; }
    authenticate(token);
  });
  // From the settings: the settings close, so Esc then closes the panel.
  $('pair-button').addEventListener('click', () => { $('settings-panel').hidden = true; pairDevice(); });
  $('log-button').addEventListener('click', () => { $('settings-panel').hidden = true; openLog(); });
  $('images-log').addEventListener('click', openLog);
  $('log-close').addEventListener('click', closeLog);
  $('images-retry').addEventListener('click', retryImages);
  $('images-takeover').addEventListener('click', confirmTakeOver);
  $('images-recheck').addEventListener('click', recheckEngine);
  $('create-button').addEventListener('click', () => $('create-panel').hidden ? openCreate() : ($('create-panel').hidden = true));
  $('create-name').addEventListener('input', createHint);
  $('volume-button').addEventListener('click', () => $('volume-panel').hidden ? openVolumes() : ($('volume-panel').hidden = true));
  $('volume-close').addEventListener('click', () => { $('volume-panel').hidden = true; });
  $('provider-button').addEventListener('click', () => $('provider-panel').hidden ? openProviders() : ($('provider-panel').hidden = true));
  $('tailscale-offer-start').addEventListener('click', startTailscaleGuide);
  $('tailscale-offer-later').addEventListener('click', () => {
    $('tailscale-offer').hidden = true;
    try { localStorage.setItem('iwato-ts-offer', 'later'); } catch (_) { /* storage unavailable */ }
  });
  $('settings-button').addEventListener('click', () => $('settings-panel').hidden ? openSettings() : ($('settings-panel').hidden = true));
  $('settings-close').addEventListener('click', () => { $('settings-panel').hidden = true; });
  $('provider-close').addEventListener('click', () => { $('provider-panel').hidden = true; closeProfileYAML(); });
  $('provider-profile-yaml').addEventListener('click', () => {
    const id = $('provider-profile').value;
    if (!id) return;
    if (providerView.profiles.find((x) => x.id === id)?.custom) editCustomProfile(id);
    else showProfileYAML(id);
  });
  $('provider-custom-add').addEventListener('click', () => addCustomProfile());
  $('provider-profile').addEventListener('change', () => renderProviderForm());
  $('provider-form').addEventListener('submit', (event) => { event.preventDefault(); createProvider(); });
  $('create-close').addEventListener('click', () => { $('create-panel').hidden = true; });
  $('create-form').addEventListener('submit', (event) => { event.preventDefault(); createSandbox(); });
  $('create-cpus').addEventListener('input', () => showLimit('cpus', $('create-cpus'), $('create-cpus-value')));
  $('create-memory').addEventListener('input', () => showLimit('memory', $('create-memory'), $('create-memory-value')));
  $('pair-close').addEventListener('click', closePair);
  $('pair-copy').addEventListener('click', () => {
    const url = $('pair-url').textContent;
    if (url && typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(url).catch(() => {});
  });
  $('push-button').addEventListener('click', pushAction);
  $('nav-current').addEventListener('click', () => {
    const open = $('nav-current').getAttribute('aria-expanded') !== 'true';
    closeMenu();
    if (!open) return;
    $('sidebar').classList.add('list-open');
    $('nav-current').setAttribute('aria-expanded', 'true');
    $('sandbox-nav').querySelector('[aria-current=true]')?.scrollIntoView({ block: 'nearest' });
  });
  // A tap beside the open list closes it (a dialog over it keeps it).
  document.addEventListener('pointerdown', (event) => {
    if ($('nav-current').getAttribute('aria-expanded') === 'true' && $('app-shell').contains(event.target) && !$('sidebar').contains(event.target) && !shown($('confirm-panel'))) closeMenu();
  }, true);
  $('menu-button').addEventListener('click', () => {
    const open = $('menu-button').getAttribute('aria-expanded') !== 'true';
    closeMenu();
    if (open) $('sidebar').classList.add('menu-open'); else closeMenu();
    $('menu-button').setAttribute('aria-expanded', String(open));
  });
  // A tap on the usage switches its numbers (resources.js), and keeps the menu.
  $('sidebar-actions').addEventListener('click', (event) => { if (event.target !== $('sidebar-actions') && !(event.composedPath?.() || []).includes($('menu-usage'))) closeMenu(); });
  $('notice').addEventListener('click', clearNotice);
  // Esc does what the topmost open overlay's close or cancel button does.
  // Dialogs and menus come first wherever the keyboard is; a panel only
  // when the keyboard is not in a terminal or the editor (their programs
  // use Esc), the one holding the focus first. Keys the focused element
  // took (a terminal, CodeMirror's search, the quick open) are left alone.
  const shown = (node) => node && !node.hidden && node.isConnected !== false && node.checkVisibility?.() !== false;
  const pagePanels = ['create', 'pair', 'log', 'volume', 'provider', 'settings'];
  function escapeTarget(at) {
    const card = cards.get(state.selected);
    const first = [
      [$('confirm-panel'), () => answerConfirm(false)],
      [updateDialog.root, () => updateDialog.close()],
      [resetSection?.dialog, () => resetSection.close()],
      ...[...cards.values()].map((c) => [c.policy.dialog?.root, () => c.policy.closeDialog()]),
      ...[...cards.values()].map((c) => [c.actionMenu, () => { c.closeActionMenu(); c.restoreFocus(); }])
    ];
    if ($('menu-button').getAttribute('aria-expanded') === 'true') first.push([$('sidebar-actions'), closeMenu]);
    // A wider window shows the list beside the terminal instead.
    if ($('nav-current').getAttribute('aria-expanded') === 'true' && shown($('nav-current'))) first.push([$('sandbox-nav'), closeMenu]);
    const top = first.find(([node]) => shown(node));
    if (top) return top;
    if (at && [...cards.values()].some((c) => c.surface.contains(at) || c.editor.root.contains(at))) return null;
    const panels = [[$('provider-yaml'), closeProfileYAML], [$('provider-oauth'), endOAuth]];
    if (card) for (const panel of [card.deletion, card.recreation, card.providers, card.links, card.text]) panels.push([panel.root, () => panel.closeButton.click()]);
    for (const id of pagePanels) panels.push([$(id + '-panel'), () => $(id + '-close').click()]);
    const open = panels.filter(([node]) => shown(node));
    return open.find(([node]) => at && node.contains(at)) || open[0] || null;
  }
  // What Esc would close, less the card's views (links, text): the
  // shortcuts leave them like any other view.
  function dialogOpen() {
    const card = cards.get(state.selected);
    const [node] = escapeTarget(null) || [];
    if (!node) return false;
    if (!card || (node !== card.links.root && node !== card.text.root)) return true;
    return pagePanels.some((id) => shown($(id + '-panel')));
  }
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape' || event.isComposing || event.defaultPrevented) return;
    const at = document.activeElement;
    const [node, close] = escapeTarget(at) || [];
    if (!close) return;
    event.preventDefault();
    // As a click on the close button, which takes the focus out first.
    if (at && node.contains(at)) at.blur?.();
    close();
  });
  // Ctrl+1–9: the Nth sandbox of the sidebar. Ctrl+Tab: the previously shown
  // one; with Ctrl held, more Tabs (Shift: back) step through `recent` and
  // releasing Ctrl shows the choice, so the sandboxes on the way are not
  // attached. Ctrl on a Mac too (⌘ digits are the browser's). On the window
  // in the capture phase, so the terminal never gets them.
  let switcher = null;
  window.addEventListener('keydown', (event) => {
    if (switcher && (event.key === 'Control' || event.key === 'Shift')) return;
    if (switcher && (event.code !== 'Tab' || !event.ctrlKey)) {
      // Esc cancels; another key without Ctrl means its keyup was missed.
      event.preventDefault();
      event.stopPropagation();
      endSwitch(event.key !== 'Escape' && !event.ctrlKey);
      return;
    }
    const digit = /^Digit([1-9])$/.exec(event.code || '');
    if (digit && event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey && !event.isComposing && !dialogOpen()) {
      // Alt+1–9: the Nth terminal of the shown sandbox; without one, the
      // terminal gets the key.
      const card = cards.get(state.selected);
      const name = card?.termAt(digit[1] - 1);
      if (!name) return;
      event.preventDefault();
      event.stopPropagation();
      reportPresence(true);
      card.switchTerm(name);
      // A hardware keyboard on a phone too.
      card.terminal?.focus();
      return;
    }
    if (!event.ctrlKey || event.altKey || event.metaKey || event.isComposing || event.keyCode === 229) return;
    if (!(digit && !event.shiftKey) && event.code !== 'Tab') return;
    if (dialogOpen()) return;
    event.preventDefault();
    event.stopPropagation();
    reportPresence(true);
    if (digit) {
      const nav = [...$('sandbox-nav').children].filter((node) => node.className.includes('nav-sandbox'))[digit[1] - 1];
      const card = [...cards.values()].find((c) => c.nav === nav);
      if (card) showCard(card);
      return;
    }
    if (!switcher) {
      if (cards.size < 2) return;
      switcher = { names: [...new Set([...recent, ...navOrder().map((card) => card.sandbox.name)])], at: 0 };
    }
    const count = switcher.names.length;
    switcher.at = (switcher.at + (event.shiftKey ? count - 1 : 1)) % count;
    const toast = $('shortcut-toast');
    clearTimeout(toastTimer);
    toast.replaceChildren(...switcher.names.map((name, i) => element('div', i === switcher.at ? 'shortcut-item current' : 'shortcut-item', name)));
    toast.classList.add('shortcut-list');
    toast.hidden = false;
  }, true);
  window.addEventListener('keyup', (event) => { if (switcher && event.key === 'Control') endSwitch(true); }, true);
  function endSwitch(commit) {
    const card = commit && cards.get(switcher.names[switcher.at]);
    switcher = null;
    $('shortcut-toast').classList.remove('shortcut-list');
    $('shortcut-toast').hidden = true;
    if (card) showCard(card);
  }
  function showCard(card) {
    card.open(true);
    const name = card.sandbox.name;
    showToast(card.sandbox.status === 'running' ? t('shortcut.toast', { sandbox: name, terminal: card.termCalled(card.termName) }) : name);
  }
  let toastTimer = 0;
  function showToast(text) {
    const toast = $('shortcut-toast');
    toast.textContent = text;
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast.hidden = true; }, 1200);
  }
  // Pushes go out only while no page is open and in use (presence.go): the
  // page tells the server when the owner touches it (at most every 30 s),
  // when it is shown or focused and when it is hidden, loses the focus or is
  // closed: a page on screen beside the app being used is not in use.
  const presence = { page: Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join(''), active: false, sent: 0 };
  function reportPresence(active) {
    if (!state.authorized || state.disposed || (active && (document.hidden || !document.hasFocus()))) return;
    const now = Date.now();
    if (active === presence.active && (!active || now - presence.sent < 30000)) return;
    presence.active = active;
    presence.sent = now;
    api('/api/presence', { method: 'POST', body: JSON.stringify({ page: presence.page, active }), keepalive: !active }).catch(() => {});
  }
  for (const name of ['keydown', 'pointerdown', 'wheel', 'paste']) document.addEventListener(name, () => reportPresence(true), { capture: true, passive: true });
  // Back after a while (or online again), connected terminals check that
  // their socket still works (probe).
  let hiddenAt = 0, blurredAt = 0;
  const probeAll = () => { for (const card of cards.values()) card.probe(); };
  const away = (since) => since && Date.now() - since > 5000;
  document.addEventListener('visibilitychange', () => {
    refreshTerminals();
    logEvent(document.hidden ? 'hidden' : 'visible');
    reportPresence(!document.hidden);
    for (const card of cards.values()) card.renderTermTabs();
    if (document.hidden) { hiddenAt = Date.now(); for (const card of cards.values()) card.releaseSize(); }
    else {
      if (away(hiddenAt)) probeAll();
      hiddenAt = 0;
      cards.get(state.selected)?.resume(); refreshSandboxes();
    }
    // A page back from the background may render with other font data.
    if (!document.hidden) for (const card of cards.values()) card.scheduleFit();
  });
  // Fit measures the cell again: a font that loaded or came back later
  // (a phone may drop a web font's data in the background).
  document.fonts?.addEventListener?.('loadingdone', () => { for (const card of cards.values()) card.scheduleFit(); });
  window.addEventListener('focus', () => {
    logEvent('focus');
    reportPresence(true);
    if (away(blurredAt)) probeAll();
    blurredAt = 0;
    cards.get(state.selected)?.resume();
  });
  window.addEventListener('online', () => { logEvent('online'); probeAll(); cards.get(state.selected)?.resume(); });
  window.addEventListener('offline', () => logEvent('offline'));
  window.addEventListener('pageshow', (e) => logEvent('pageshow', `persisted=${e.persisted}`));
  window.addEventListener('pagehide', (e) => logEvent('pagehide', `persisted=${e.persisted}`));
  document.addEventListener('freeze', () => logEvent('freeze'));
  document.addEventListener('resume', () => logEvent('resume-page'));
  // The card whose terminal had the keyboard last. The card's own controls
  // on the way (a tab, the menu, a panel's field) and the dialog do not
  // change it; another part of the page does.
  document.addEventListener('focusin', (event) => {
    const target = event.target;
    if ($('confirm-panel').contains(target)) return;
    const card = [...cards.values()].find((c) => c.root.contains(target));
    if (card && card.surface.contains(target)) typingCard = card;
    else if (!card) typingCard = null;
  });
  window.addEventListener('blur', () => {
    blurredAt = Date.now();
    reportPresence(false);
    if (switcher) endSwitch(false);
    for (const card of cards.values()) card.releaseSize();
  });
  // A window left while the editor's preview (an iframe) has the focus
  // sends the page no blur: the poll finds it without the focus.
  const poll = setInterval(() => {
    if (!document.hasFocus()) reportPresence(false);
    if (!document.hidden) refreshSandboxes();
  }, 10000);
  setInterval(() => refreshResources(), 4000);
  setInterval(() => refreshTerminals(), 3000);
  setInterval(() => refreshUsage(), 60000);
  // Ctrl+W cannot be intercepted in a normal tab; ask before leaving while a
  // terminal is connected so an accidental close can be cancelled.
  window.addEventListener('beforeunload', (event) => {
    if (![...cards.values()].some((card) => card.connection === 'connected' || card.editor.unsaved())) return;
    event.preventDefault();
    event.returnValue = '';
  });
  // An on-screen keyboard covers the page instead of shrinking it, hiding the
  // prompt and the key bar. While typing in a terminal, the page fits the
  // visible area above the keyboard and shows only the terminal and its keys.
  // The keyboard is open when the visible area is much shorter than the
  // layout viewport (not merely pinch-zoomed).
  const updateKeyboardLayout = () => {
    const viewport = window.visualViewport;
    const open = viewport && viewport.scale < 1.05 && window.innerHeight - viewport.height > 120 ? viewport : null;
    const active = document.activeElement;
    const card = open && [...cards.values()].find((c) => c.surface.contains(active) || c.footer.contains(active)) || null;
    const wasOpen = keyboardOpen;
    keyboardOpen = Boolean(card);
    // Before the page shrinks: the terminal keeps the height it has now.
    for (const other of cards.values()) other.holdRows(other === card);
    const shell = $('app-shell');
    if (card) shell.classList.add('keyboard-open'); else shell.classList.remove('keyboard-open');
    if (wasOpen && !keyboardOpen) {
      const now = Date.now();
      if (!resStore.loaded || now - resPoll.at >= 4000) refreshResources();
      if (!termPoll.at || now - termPoll.at >= 3000) refreshTerminals();
    }
    const top = card ? Math.round(viewport.offsetTop || 0) + 'px' : '';
    const height = card ? Math.floor(viewport.height) + 'px' : '';
    if (shell.style.top === top && shell.style.height === height) return;
    shell.style.top = top;
    shell.style.height = height;
    // A fullscreen terminal is outside the page; size it the same way.
    for (const other of cards.values()) {
      other.surface.style.height = other === card && document.fullscreenElement === other.surface ? height : '';
      other.scheduleFit();
    }
  };
  window.visualViewport?.addEventListener('resize', updateKeyboardLayout);
  window.visualViewport?.addEventListener('scroll', updateKeyboardLayout);
  document.addEventListener('focusin', updateKeyboardLayout);
  document.addEventListener('focusout', () => setTimeout(updateKeyboardLayout, 0));
  document.addEventListener('fullscreenchange', () => {
    if (!document.fullscreenElement) navigator.keyboard?.unlock?.();
    for (const card of cards.values()) card.scheduleFit();
  });
  window.addEventListener('pagehide', () => {
    reportPresence(false);
    state.disposed = true;
    clearInterval(poll);
    for (const card of cards.values()) card.dispose();
  });
  window.addEventListener('pageshow', (event) => { if (event.persisted) location.reload(); });
  // A change of language (設定): the marked nodes change by themselves;
  // what the cards and the sidebar build from t() is drawn again here.
  window.IwatoI18n.onChange(() => {
    for (const card of cards.values()) { card.relabelTabs(); card.update(card.sandbox); card.renderTabs(); if (!card.providers.root.hidden) card.providers.render(); }
    renderBuild(state.build);
    if (state.lastImages !== undefined) renderImages(state.lastImages, state.lastEngine);
    checkSettings?.render();
    timezoneSettings?.render();
    autostartSettings?.render();
    if (!$('create-panel').hidden) createHint();
    if (!$('provider-panel').hidden) refreshProviders();
    if (!$('volume-panel').hidden) renderVolumes();
  });
  // The installed app focused again by its protocol handler (manifest's
  // launch_handler): a page not signed in loads the URL with its token.
  // The queue also brings the launch that loaded this page: skipped.
  if (window.launchQueue) {
    let loaded = performance.getEntriesByType('navigation')[0]?.name;
    window.launchQueue.setConsumer((params) => {
      if (params.targetURL === loaded) {
        loaded = null;
        return;
      }
      if (!state.authorized && !state.authenticating && params.targetURL) location.replace(params.targetURL);
    });
  }
  authenticate();
})();
