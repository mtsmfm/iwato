'use strict';
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const root = require('node:path').join(process.cwd(), 'web') + '/';
const source = fs.readFileSync(root + 'app.js', 'utf8');
const bootstrap = fs.readFileSync(root + 'bootstrap.js', 'utf8');
const linksSource = fs.readFileSync(root + 'links.js', 'utf8');
const approveSource = fs.readFileSync(root + 'approve.js', 'utf8');
const filesSource = fs.readFileSync(root + 'files.js', 'utf8');
const ingressSource = fs.readFileSync(root + 'ingress.js', 'utf8');
const editorSource = fs.readFileSync(root + 'editor.js', 'utf8');
const i18nSource = fs.readFileSync(root + 'i18n.js', 'utf8');
const resetSource = fs.readFileSync(root + 'reset.js', 'utf8');
const guideSource = fs.readFileSync(root + 'guide.js', 'utf8');
const sessionsSource = fs.readFileSync(root + 'sessions.js', 'utf8');
const updateSource = fs.readFileSync(root + 'update.js', 'utf8');
const agentsSource = fs.readFileSync(root + 'agents.js', 'utf8');
const refusalsSource = fs.readFileSync(root + 'refusals.js', 'utf8');
const resourcesSource = fs.readFileSync(root + 'resources.js', 'utf8');
class Element {
  constructor(tag = 'div') {
    Object.assign(this, {tagName: tag, ...(tag === 'input' && {value: ''}), children: [], hidden: false, disabled: false, className: '', dataset: {}, style: {setProperty(key, value) { this[key] = value; }}, attributes: {}, listeners: {}, textWrites: 0, clientWidth: 520, clientHeight: 320, offsetHeight: 60});
    this.classList = {
      add: c => { this.className += ' ' + c; },
      remove: c => { this.className = this.className.split(' ').filter(v => v !== c).join(' '); },
      toggle: c => { const add = !this.className.split(' ').includes(c); add ? this.classList.add(c) : this.classList.remove(c); return add; }
    };
  }
  get textContent() { return this.text || ''; }
  set textContent(value) { this.text = value; this.textWrites++; }
  // As in a browser, a node moves from where it was.
  append(...nodes) { for (const node of nodes) { node.remove(); node.parent = this; this.children.push(node); } }
  replaceChildren(...nodes) { for (const node of this.children) node.parent = null; this.children = []; this.append(...nodes); }
  after(...nodes) { for (const node of nodes) node.remove(); const list = this.parent.children; for (const node of nodes) node.parent = this.parent; list.splice(list.indexOf(this) + 1, 0, ...nodes); }
  // As in a browser, placeholder and title reflect their attributes.
  setAttribute(key, value) { this.attributes[key] = String(value); if (key === 'placeholder' || key === 'title') this[key] = String(value); }
  getAttribute(key) { return this.attributes[key] ?? null; }
  removeAttribute(key) { delete this.attributes[key]; }
  addEventListener(key, callback) { this.listeners[key] = callback; }
  getBoundingClientRect() { return {left: 0, top: 0, width: 800, height: 480}; }
  remove() { if (this.parent) this.parent.children = this.parent.children.filter(node => node !== this); }
  querySelector(selector) { return this.children.find(node => node.className.split(' ').includes(selector.slice(1))) || null; }
  focus() { this.focused = true; }
  setSelectionRange(start, end) { this.selectionStart = start; this.selectionEnd = end; }
  contains(node) { for (; node; node = node.parent) if (node === this) return true; return false; }
  closest(selector) { for (let node = this; node; node = node.parent) if (node.className.split(' ').includes(selector.slice(1))) return node; return null; }
  scrollIntoView() {}
  click() { const event = {prevented: false, preventDefault() { this.prevented = true; }}; if (!this.disabled) this.listeners.click?.(event); return event; }
  set innerHTML(_) { throw new Error('UNSAFE HTML WRITE'); }
}
// The first sandbox's terminals in the sidebar, and a row's name.
const termTabsOf = (env) => env.els['sandbox-nav'].children.find((n) => n.className === 'term-tabs');
const termName = (row) => row.children[0]?.children[0]?.textContent;
const flush = async () => { for (let i = 0; i < 8; i++) await new Promise(setImmediate); };
const deferred = () => { let resolve; const promise = new Promise(done => { resolve = done; }); return {promise, resolve}; };
const response = (data, status = 200, headers = {}) => {
  const map = new Map(Object.entries(headers).map(([k, v]) => [k.toLowerCase(), v]));
  return {ok: status >= 200 && status < 300, status, headers: {get: (k) => map.get(String(k).toLowerCase()) ?? null}, json: async () => data};
};
async function environment({touch = false, fullscreen = true, noSandboxes = false, token = true, fake = true, status = 'not-created', unauthorized = false, savedTerm = null, search = '', terms = null, push = false, subscriptionKey = null, androidApp = false, androidFirefox = false, languages = ['ja-JP'], signedIn = !token, fonts = null, connection = null, styleSheets = null, FontFace: MockFontFace = null} = {}) {
  const ids = ['terminal-grid', 'notice-title', 'notice-text', 'notice', 'server-label', 'server-state', 'connection-count', 'empty-title', 'empty-text', 'empty-state', 'refresh-button', 'fake-banner', 'sandbox-nav', 'nav-current', 'nav-current-agent', 'nav-current-title', 'nav-current-sandbox', 'nav-waiting', 'menu-button', 'sidebar', 'sidebar-actions', 'app-shell',
    'push-button', 'pair-button', 'login-panel', 'login-form', 'login-input', 'pair-panel', 'pair-url', 'pair-qr', 'pair-copy', 'pair-close',
    'confirm-details', 'create-button', 'create-panel', 'create-form', 'create-name', 'create-submit', 'create-close', 'create-status', 'create-image', 'create-persist-note', 'log-button', 'images-log', 'approve-scope', 'approve-scope-all', 'approve-scope-read', 'approve-scope-rules', 'approve-scope-readwrite', 'approve-scope-full', 'policy-form', 'policy-rule', 'policy-host', 'policy-ports', 'policy-audit', 'approve-rules', 'approve-add-rule', 'log-close', 'log-panel', 'log-text', 'images-banner', 'images-title', 'images-text', 'images-retry', 'images-recheck', 'tailscale-offer', 'tailscale-offer-start', 'tailscale-offer-later', 'server-build', 'menu-build', 'confirm-panel', 'confirm-text', 'confirm-ok', 'confirm-cancel', 'volume-button', 'volume-panel', 'volume-close', 'volume-status', 'volume-list', 'create-volumes',
    'provider-button', 'provider-panel', 'provider-close', 'provider-status', 'provider-list', 'provider-form', 'provider-profile', 'provider-note', 'provider-hint', 'provider-name', 'provider-url', 'provider-values', 'provider-submit', 'provider-form-status', 'create-providers', 'create-presets', 'create-open-network', 'create-open-network-label', 'create-open-network-note', 'create-gpu', 'create-gpu-label', 'create-recreate-note', 'create-cpus', 'create-cpus-label', 'create-cpus-value', 'create-memory', 'create-memory-label', 'create-memory-value', 'provider-oauth', 'provider-yaml', 'provider-profile-yaml', 'provider-custom-add',
    'settings-button', 'settings-panel', 'settings-body', 'settings-close', 'policy-host-risk', 'update-button', 'res-totals', 'usage-totals', 'menu-usage', 'shortcut-toast'];
  const els = Object.fromEntries(ids.map(id => [id, new Element()]));
  for (const id of ids) { const m = id.match(/^approve-scope-(\w+)$/); if (m) els[id].value = m[1]; }
  els['terminal-grid'].append(els['empty-state']); els.notice.hidden = true; els['fake-banner'].hidden = true;
  for (const id of ['push-button', 'pair-button', 'login-panel', 'pair-panel', 'create-button', 'create-panel', 'images-banner', 'images-retry', 'images-recheck', 'tailscale-offer', 'confirm-panel', 'volume-button', 'volume-panel', 'provider-button', 'provider-panel', 'create-providers', 'provider-oauth', 'provider-yaml', 'settings-button', 'settings-panel', 'create-presets', 'update-button', 'shortcut-toast']) els[id].hidden = true;
  const shared = []; let shareFailure = null;
  const clickedLinks = []; const swRegistrations = [];
  const requests = [], sockets = [], terminals = [], timeouts = new Map(), intervals = [], confirmations = [];
  let sequence = 0, confirmResult = false, confirmHandler = null, failStart = false, termHandler = terms ? () => response({terminals: terms, multi: true}) : null, termStatesHandler = null, sandboxHandler = null, pasteHandler = null, proposalHandler = null, startHandler = null, stopHandler = null, volumeHandler = null, providerHandler = null, filesHandler = null, ingressHandler = null, imagesHandler = null, resetHandler = null, updateHandler = null, resourcesHandler = null, hostHandler = null; const created = []; const copied = []; const swListeners = {};
  // The page asks in its own confirmation panel; answer it as the owner would.
  let confirmShown = false;
  Object.defineProperty(els['confirm-panel'], 'hidden', {get: () => !confirmShown, set: value => {
    const opened = !value && !confirmShown; confirmShown = !value;
    if (opened) queueMicrotask(() => { const text = els['confirm-text'].textContent; confirmations.push(text); const yes = confirmHandler ? confirmHandler(text) : confirmResult; els[yes ? 'confirm-ok' : 'confirm-cancel'].click(); });
  }});
  const sandbox = {name: 'api', status, detail: '<script>unsafe()</script>'};
  class Socket {
    static OPEN = 1; static CONNECTING = 0;
    constructor(url) { this.url = String(url); this.readyState = 0; this.bufferedAmount = 0; this.sent = []; sockets.push(this); }
    send(data) { this.sent.push(JSON.parse(data)); }
    close(code = 1006) { this.readyState = 3; this.onclose?.({code}); }
    open() { this.readyState = 1; this.onopen?.(); }
    receive(text) { const bytes = Buffer.from(text); this.onmessage?.({data: bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength)}); }
  }
  // Stands in for web/term.js. Its protocol messages are JSON here (the
  // page sends them as they are), so the tests read what the page sent.
  class IwatoTerminal {
    static inputMessage(data) { return JSON.stringify({type: 'input', data}); }
    static pingMessage(nonce) { return JSON.stringify({type: 'ping', nonce}); }
    static isPong(bytes) { return Buffer.from(bytes).toString() === 'pong'; }
    constructor(host, options) { this.host = host; this.options = options; this.cols = 80; this.rows = 24; this.output = ''; this.received = []; this.cellH = 16; terminals.push(this); }
    fit() { this.rows = win.fitRows?.(this.host) || 24; return {cols: this.cols, rows: this.rows}; }
    hello() { const {cols, rows} = this.fit(); return JSON.stringify({type: 'hello', cols, rows}); }
    clearResume() { this.resumeCleared = (this.resumeCleared || 0) + 1; }
    resizeMessage(cols, rows) { return JSON.stringify({type: 'resize', cols, rows}); }
    pixels(cols, rows) { return [cols * 8, rows * 16]; }
    // The server's frames; here the text the screen shows.
    receive(bytes) { this.received.push(bytes); this.output += Buffer.from(bytes).toString(); }
    textLines() { const lines = this.output.split(/\r?\n/); while (lines.length && lines.at(-1) === '') lines.pop(); return lines; }
    // Typing: the text goes through mapInput (Ctrl from the key bar), then to the page.
    input(text) { this.options.input(this.options.mapInput ? this.options.mapInput(text) : text); }
    paste(text) { this.options.input(text.replace(/\r?\n/g, '\r')); }
    cursorRow() { return this.cursorY ?? 0; }
    cursorMove() { this.options.onCursor?.(); }
    setFont(family) { this.options.fontFamily = family; }
    setVisible(on) { this.visible = on; }
    toBottom() { this.bottomed = (this.bottomed || 0) + 1; }
    focus() { this.focusCount = (this.focusCount || 0) + 1; } dispose() { this.disposed = true; }
  }
  const location = {hash: token ? '#token=' + 'a'.repeat(64) : '', pathname: '/', search, href: 'http://127.0.0.1:8765/', protocol: 'http:', reload() {}};
  const history = {replaceState(_a, _b, path) { location.hash = ''; location.search = path.includes('?') ? path.slice(path.indexOf('?')) : ''; location.href = 'http://127.0.0.1:8765' + path; }};
  // fitRows (set by a test) stands in for the layout: the rows that fit the terminal host.
  const win = {PushManager: push ? class {} : undefined, Notification: push ? class {} : undefined, IwatoTerminal, listeners: {}, opened: [], scrolled: [], innerHeight: 800, scrollBy(x, y) { this.scrolled.push(y); },
    visualViewport: {height: 800, scale: 1, offsetTop: 0, listeners: {}, addEventListener(n, fn) { this.listeners[n] = fn; }}, open(url) { this.opened.push(url); }, addEventListener(n, fn) { this.listeners[n] = fn; }, confirm() { throw Error('browser dialogs must not be used'); }, alert() { throw Error('browser dialogs must not be used'); }, prompt() { throw Error('browser dialogs must not be used'); }};
  const body = new Element('body');
  const document = {...(androidFirefox ? {body} : {}), getElementById: id => els[id], createElementNS: (_, tag) => document.createElement(tag), createElement: tag => {
    const el = new Element(tag);
    if (tag === 'a') {
      const baseClick = el.click.bind(el);
      el.click = () => {
        const ev = baseClick();
        if (!ev.prevented && el.href) clickedLinks.push({href: el.href, target: el.target, rel: el.rel, referrerPolicy: el.referrerPolicy, inBody: body.contains(el)});
        return ev;
      };
    }
    return el;
  }, hidden: false, focused: true, hasFocus() { return this.focused; }, fullscreenEnabled: fullscreen, ...(fonts ? {fonts} : {}), ...(styleSheets ? {styleSheets} : {}), listeners: {}, addEventListener(n, fn) { this.listeners[n] = this.listeners[n] || fn; this.allListeners = this.allListeners || {}; (this.allListeners[n] = this.allListeners[n] || []).push(fn); }, removeEventListener(n, fn) { if (this.allListeners?.[n]) this.allListeners[n] = this.allListeners[n].filter((f) => f !== fn); }};
  // Only the shown terminal may be stored; secrets never are.
  const stored = new Map(savedTerm ? [['iwato-term:api', savedTerm]] : []);
  const storage = {setItem(key, value) { if (!(/^iwato-term:[a-z0-9-]+$/.test(key) && /^[a-z0-9-]+$/.test(value) || key === 'iwato-lang' && /^(ja|en)$/.test(value) || key === 'iwato-policy-drafts' && /^(open|closed)$/.test(value) || key === 'iwato-ts-offer' && value === 'later')) throw Error('Browser storage must hold no secrets: ' + key); stored.set(key, String(value)); }, getItem: key => stored.has(key) ? stored.get(key) : null, removeItem: key => { stored.delete(key); }};
  const context = vm.createContext({
    // push: a browser with Web Push, already subscribed.
    // androidApp / androidFirefox: installed (standalone) on an Android phone; share() fails with shareFailure (an error name) when set.
    navigator: {languages, ...(connection ? {connection} : {}), userAgent: androidFirefox ? 'Mozilla/5.0 (Android 15; Mobile; rv:136.0) Gecko/136.0 Firefox/136.0' : androidApp ? 'Mozilla/5.0 (Linux; Android 15) Chrome/141' : 'Mozilla/5.0 (X11; Linux x86_64)', share: async (data) => { shared.push(data); if (shareFailure) throw Object.assign(new Error(shareFailure), {name: shareFailure}); }, serviceWorker: {addEventListener(n, fn) { swListeners[n] = fn; }, register: async (script, opts) => { swRegistrations.push({script, opts}); return {pushManager: {getSubscription: async () => ({endpoint: 'https://fcm.googleapis.com/fcm/send/x', options: {applicationServerKey: subscriptionKey}, unsubscribe: async () => { requests.push({path: 'browser-unsubscribe'}); return true; }, toJSON: () => ({endpoint: 'https://fcm.googleapis.com/fcm/send/x', keys: {p256dh: 'p', auth: 'a'}})})}}; }}, clipboard: {writeText: async (text) => { copied.push(text); }, readText: async () => { throw new Error('denied'); }}},
    window: win, document, location, history, URL, URLSearchParams, AbortController, ArrayBuffer, Uint8Array, Map, Set, Error, TypeError, console, localStorage: storage, sessionStorage: {getItem() { throw Error('sessionStorage must not be used'); }, setItem() { throw Error('sessionStorage must not be used'); }}, atob, TextDecoder, Blob, crypto: require('node:crypto').webcrypto, ...(MockFontFace ? {FontFace: MockFontFace} : {}),
    matchMedia: query => ({matches: (touch || androidApp || androidFirefox) && query.includes('coarse') || (androidApp || androidFirefox) && /hover: none|display-mode: standalone/.test(query)}), getComputedStyle: () => ({paddingTop: '12px', paddingBottom: '7px'}), ResizeObserver: class {observe() {} disconnect() {}}, WebSocket: Socket,
    setTimeout: (fn, ms) => { const id = ++sequence; timeouts.set(id, {fn, ms}); return id; }, clearTimeout: id => timeouts.delete(id),
    setInterval: (fn, ms) => { intervals.push({fn, ms}); return intervals.length; }, clearInterval: (id) => { if (intervals[id - 1]) intervals[id - 1].cleared = true; },
    requestAnimationFrame: fn => { queueMicrotask(fn); return 1; }, cancelAnimationFrame() {},
    fetch: async (path, opt) => {
      requests.push({path, ...opt});
      if (unauthorized) return response({error: 'no session'}, 401);
      if (path === '/api/session') {
        // Opened with a launch token: not signed in until it is used.
        if (opt?.method === 'POST') signedIn = true;
        else if (!signedIn) return response({error: 'no session', code: 'session_missing'}, 401);
        return response({csrf: 'csrf123'});
      }
      if (path === '/api/sandboxes' && opt?.method === 'POST') { created.push(JSON.parse(opt.body)); return response({ok: true}); }
      if (path === '/api/sandboxes') return sandboxHandler ? sandboxHandler(path, opt) : response({fake, sandboxes: noSandboxes ? created.map(w => ({name: w.name, status: w.status || 'not-created', detail: ''})) : [{...sandbox}], server: {version: '0.3.0', commit: '98cb328-dirty', built: '2026-10-04T03:04:00Z'}});
      if (path.endsWith('/paste-image')) return pasteHandler ? pasteHandler(path, opt) : response({path: '/home/dev/.cache/iwato/paste/20261010T000000Z-0123abcd.png'});
      if (path === '/api/presets') return response({presets: [{id: 'packages', label: 'パッケージのダウンロード', note: 'npm など', source: 'builtin', default: true, hosts: ['registry.npmjs.org'], allows: [{target: 'registry.npmjs.org:443', rules: [{methods: ['GET', 'HEAD'], paths: ['**']}]}], params: []}, {id: 'user:mirror', label: 'ミラーに書き込む', note: 'push', source: 'user', file: 'mirror.yaml', hosts: ['git.example.com'], params: [{name: 'repo', label: 'リポジトリ', placeholder: 'OWNER/REPO'}]}, {id: 'agents', label: 'エージェントの CLI', note: '', source: 'builtin', requires: ['packages'], hosts: ['x.ai'], params: []}], errors: [{file: 'bad.yaml', error: 'field x not found'}, {file: 'odd.yaml', error: 'server text', code: 'preset_param_unknown', params: {rule: 'r', name: 'x'}}], folder: 'C:\\iwato\\presets'});
      if (/\/api\/sandboxes\/[^/]+\/presets$/.test(path)) return response({presets: [{id: 'packages', label: 'パッケージのダウンロード'}]});
      if (/\/presets\/(apply|remove)$/.test(path)) return response({ok: true, kept: path.endsWith('remove') ? ['allow_x_443'] : undefined});
      if (path.includes('/proposals') || path.includes('/policy/')) return proposalHandler ? proposalHandler(path, opt) : response({available: false, pending: [], recent: []});
      if (path.startsWith('/api/ingress') || path.endsWith('/ports')) return ingressHandler ? ingressHandler(path, opt) : response(path.endsWith('/ports') ? {overall: {state: 'off'}, node: {state: 'off'}, running: false, ports: []} : {enabled: false, owners: [], secret: {set: false, storage: 'file'}, status: {state: 'off'}, nodes: []});
      if (path.startsWith('/api/files')) return filesHandler ? filesHandler(path, opt) : response({keys: [], publicOrigin: '', localOrigin: 'http://127.0.0.1:8765', available: true});
      if (path.startsWith('/api/volumes')) return volumeHandler ? volumeHandler(path, opt) : response({volumes: []});
      if (path.startsWith('/api/provider') || path.startsWith('/api/oauth/') || path.includes('/providers/')) return providerHandler ? providerHandler(path, opt) : response({profiles: [], providers: []});
      if (path.startsWith('/api/log')) return path.includes('after=') ? response({lines: ['gateway: <b>ready</b>'], next: 3}) : response({lines: ['WSLc のドライバを起動しています…', 'building iwato-sandbox'], next: 2});
      if (path === '/api/push') return response(push ? {available: true, publicKey: 'B'.repeat(87)} : {available: false});
      if (/^\/api\/push\/(un)?subscribe$/.test(path)) return response({ok: true});
      if (path === '/api/presence') return response({ok: true});
      if (path === '/api/page-log') return response({ok: true});
      if (path.startsWith('/api/hostcheck')) { const host = decodeURIComponent(path.split('host=')[1]); return response(hostHandler ? hostHandler(host) : {host, domain: host, filter: 'clean', rdap: 'found', registered: 1200000000}); }
      if (path.startsWith('/api/resources')) return resourcesHandler ? resourcesHandler(path, opt) : response({sandboxes: {}, host: {cpus: 16, memory: 32 * 2 ** 30}, settings: {}});
      if (path === '/api/pair') return response({url: 'http://127.0.0.1:8765/#token=' + 'b'.repeat(64), qr: 'data:image/png;base64,iVBORw0KGgo='});
      if (path === '/api/terminals' && termStatesHandler) return termStatesHandler(path, opt);
      if (path.includes('/terminals')) return termHandler ? termHandler(path, opt) : response({terminals: ['main'], multi: false});
      if (path.startsWith('/api/update')) return updateHandler ? updateHandler(path, opt) : response({enabled: false, current: {version: '0.3.0'}});
      if (path === '/api/reset') return resetHandler ? resetHandler(path, opt) : response({running: false});
      if (path === '/api/images' || path === '/api/images/update') return imagesHandler ? imagesHandler(path, opt) : response({available: false});
      if (path === '/api/checks') return response({checks: [{level: 'ok', name: 'docker', detail: 'docker_version_context', params: {version: '28.3.0', api: '1.51', context: 'colima'}}, {level: 'warn', name: 'engine_config', detail: 'docker_desktop', hint: 'host_networking'}, {level: 'ok', name: 'config', detail: 'config', params: {path: '/x/iwato.json', count: 1}}]});
      if (path.endsWith('/delete')) { sandbox.status = 'not-created'; return response({ok: true}); }
      if (path.endsWith('/recreate')) { sandbox.status = 'running'; return response({ok: true, failed: [{rule: 'allow_x_443', error: 'refused <b>'}]}); }
      if (path.endsWith('/stop')) { if (stopHandler) return stopHandler(path); sandbox.status = 'stopped'; return response({ok: true}); }
      if (path.endsWith('/start')) {
        const made = created.find((w) => path === '/api/sandboxes/' + w.name + '/start'); if (made) made.status = 'running';
        if (startHandler) return startHandler(path);
        if (failStart) return response({error: '<img src=x onerror=alert(2)> failed'}, 500);
        sandbox.status = 'running'; return response({ok: true});
      }
      throw Error('unexpected API ' + path);
    }
  });
  vm.runInContext(bootstrap, context); assert.equal(location.hash, ''); vm.runInContext(linksSource, context); vm.runInContext(approveSource, context); vm.runInContext(refusalsSource, context); vm.runInContext(agentsSource, context); vm.runInContext(filesSource, context); vm.runInContext(editorSource, context); vm.runInContext(guideSource, context); vm.runInContext(ingressSource, context); vm.runInContext(resetSource, context); vm.runInContext(sessionsSource, context); vm.runInContext(updateSource, context); vm.runInContext(resourcesSource, context); vm.runInContext(i18nSource, context); vm.runInContext(source, context); await flush();
  const card = () => els['terminal-grid'].children.find(node => node.className.split(' ').includes('terminal-card'));
  return {
    shared, clickedLinks, swRegistrations, els, requests, sockets, stored, swListeners, terminals, timeouts, intervals, confirmations, sandbox, context, win, location, document, card, copied,
    // The card's actions in a fixed order, wherever they sit (the rare ones are in the ⋯ menu).
    buttons: () => { const found = {}; const walk = (n) => { if (n.dataset?.action) found[n.dataset.action] = n; n.children.forEach(walk); }; walk(card()); return ['start', 'stop', 'connect', 'disconnect', 'delete', 'update', 'reconnect', 'recreate'].map((k) => found[k]); },
    setShareFailure: value => { shareFailure = value; }, setFailStart: value => { failStart = value; }, setTermHandler: handler => { termHandler = handler; }, setTermStatesHandler: handler => { termStatesHandler = handler; }, setConfirm: value => { confirmResult = value; }, setConfirmHandler: handler => { confirmHandler = handler; },
    setSandboxHandler: handler => { sandboxHandler = handler; }, setPasteHandler: handler => { pasteHandler = handler; }, setVolumeHandler: handler => { volumeHandler = handler; }, setProviderHandler: handler => { providerHandler = handler; }, setFilesHandler: handler => { filesHandler = handler; }, setIngressHandler: handler => { ingressHandler = handler; }, setImagesHandler: handler => { imagesHandler = handler; }, setResetHandler: handler => { resetHandler = handler; }, setUpdateHandler: handler => { updateHandler = handler; }, setResourcesHandler: handler => { resourcesHandler = handler; }, setHostHandler: handler => { hostHandler = handler; },
    setProposalHandler: handler => { proposalHandler = handler; }, setStartHandler: handler => { startHandler = handler; }, setStopHandler: handler => { stopHandler = handler; }, setUnauthorized: value => { unauthorized = value; },
    policy: () => card().children.find(node => node.className === 'info-panel policy-panel'),
    card: () => card(),
    side: name => card().children.find(node => node.className === 'side-panel ' + name),
    keys: () => card().children[5].children[0].children,
    tickPoll: async () => { intervals[0].fn(); await flush(); },
    tickReconnect: async () => { const entry = [...timeouts.entries()].find(([, timer]) => timer.ms < 31000); assert(entry, 'reconnect timer'); timeouts.delete(entry[0]); entry[1].fn(); await flush(); }
  };
}
const mutations = env => env.requests.filter(request => /\/proposals\/(approve|reject|scope)$/.test(request.path));
const proposalReads = env => env.requests.filter(request => request.path.endsWith('/proposals'));
// Esc pressed with the focus on target, as the browser delivers it (after the focused element's own handlers).
const escape = (env, target = null, prevented = false) => {
  const event = {type: 'keydown', key: 'Escape', defaultPrevented: prevented, preventDefault() { this.defaultPrevented = true; }};
  env.document.activeElement = target; for (const fn of [...env.document.allListeners.keydown]) fn(event); return event;
};
const findNode = (node, test) => test(node) ? node : node.children.map((child) => findNode(child, test)).find(Boolean) || null;
(async () => {
  let tests = 0; const ok = name => { tests++; console.log('PASS ' + name); };
  const env = await environment();
  assert.equal(env.requests[0].path, '/api/session'); assert.equal(env.requests[0].method, undefined, 'a signed-in browser keeps its session');
  assert.equal(env.requests[1].path, '/api/session'); assert.equal(env.requests[1].method, 'POST'); assert.equal(JSON.parse(env.requests[1].body).token, 'a'.repeat(64));
  assert.equal(env.context.window.IwatoLaunch, undefined); assert.equal(env.els['fake-banner'].hidden, false); assert.equal(env.sockets.length, 0); assert.equal(env.requests.filter(r => r.path.endsWith('/start')).length, 0);
  assert.equal(mutations(env).length, 0); assert.equal(env.policy().children[1].children[1].children.length, 0, 'no proposals to decide');
  assert.match(env.els['server-build'].textContent, /^v0\.3\.0 · 98cb328-dirty\n2026-10-0[34] \d\d:\d4 ビルド$/); assert.equal(env.els['menu-build'].textContent, env.els['server-build'].textContent.replaceAll('\n', ' · '));
  ok('fragment stripped; bootstrap consumed; no automatic start, attach or approval');
  assert.equal(env.card().children[0].children[0].children[1].children[0].textContent, 'api'); assert(env.card().children[1].textContent.includes('<script>'));
  ok('sandbox metadata remains literal text without HTML writes');
  let [start, , connect] = env.buttons(); assert.equal(connect.disabled, true); start.click(); await flush();
  assert.equal(env.requests.find(r => r.path.endsWith('/start')).headers['X-CSRF-Token'], 'csrf123'); assert.equal(start.disabled, true); assert.equal(mutations(env).length, 0);
  assert.equal(env.sockets.length, 1, 'the shown sandbox connects once it runs'); assert(env.sockets[0].url.includes('/ws/api?csrf=csrf123'));
  ok('explicit start sends CSRF and connects the shown sandbox; it approves nothing');
  env.sockets[0].open(); assert.deepEqual(env.sockets[0].sent[0], {type: 'hello', cols: 80, rows: 24}, 'the hello comes first and carries the size');
  assert.doesNotMatch(env.sockets[0].url, /[?&]v=/);
  env.sockets[0].receive('日本語 <script>alert(1)</script>\r\n'); assert.equal(env.terminals[0].output, '日本語 <script>alert(1)</script>\r\n');
  env.terminals[0].options.onClipboard('unasked'); await flush(); assert.equal(env.copied.length, 0); assert.equal(env.els['connection-count'].textContent, '1');
  ok('binary messages go only to the terminal; unprompted OSC52 ignored; connected count');
  { const [st, stop, conn, disc, del, , reconn] = env.buttons(); const menu = reconn.parent; const more = menu.parent.children.find((n) => n.attributes['aria-label'] === 'その他の操作');
    assert.equal(conn.hidden, true); assert.equal(st.hidden, true); assert.equal(reconn.hidden, false); assert.equal(disc, undefined, 'no disconnect item');
    assert.deepEqual([stop, del].map((b) => b.parent), [menu, menu]); assert.equal(menu.hidden, true);
    more.click(); assert.equal(menu.hidden, false); assert.equal(more.getAttribute('aria-expanded'), 'true');
    const focusBefore = env.terminals[0].focusCount || 0; assert.equal(escape(env, more).defaultPrevented, true); assert.equal(menu.hidden, true, 'Escape closes the menu'); assert.equal(more.getAttribute('aria-expanded'), 'false');
    assert.equal(env.terminals[0].focusCount || 0, focusBefore, 'the keyboard goes back only to a terminal that had it'); }
  ok('while connected only ⋯ stays in view; reconnect, stop and delete are in its menu');
  { const surface = findNode(env.card(), (n) => n.className === 'terminal-surface'); const panel = env.els['create-panel']; env.els['log-panel'].hidden = true;
    env.els['create-button'].hidden = false; env.els['create-button'].click(); await flush(); assert.equal(panel.hidden, false);
    assert.equal(escape(env, surface, true).defaultPrevented, true); assert.equal(panel.hidden, false, 'the terminal took Esc');
    assert.equal(escape(env, surface).defaultPrevented, false, 'Esc in a terminal is not the page\'s even when the terminal left it'); assert.equal(panel.hidden, false);
    env.els['volume-button'].click(); await flush(); panel.append(env.els['create-name']); const del = env.buttons()[4]; del.click(); const delPanel = env.side('delete-panel'); assert.equal(delPanel.hidden, false);
    assert.equal(escape(env, env.els['create-name']).defaultPrevented, true); assert.equal(panel.hidden, true, 'the panel holding the focus closes first'); assert.equal(delPanel.hidden, false); assert.equal(env.els['volume-panel'].hidden, false);
    escape(env, null); assert.equal(delPanel.hidden, true, 'then the card\'s panel'); assert.equal(env.els['volume-panel'].hidden, false, 'one at a time');
    escape(env, null); assert.equal(env.els['volume-panel'].hidden, true);
    assert.equal(escape(env, null).defaultPrevented, false, 'nothing open: Esc is left alone');
    env.els['volume-button'].click(); await flush(); let during = null;
    env.setConfirmHandler(() => { escape(env, env.els['confirm-cancel']); during = [env.els['confirm-panel'].hidden, env.els['volume-panel'].hidden]; return true; });
    const stops = () => env.requests.filter((r) => r.path.endsWith('/stop')).length; const stopsBefore = stops();
    env.buttons()[1].click(); await flush(); env.setConfirmHandler(null);
    assert.deepEqual(during, [true, false], 'Esc answers only the confirmation over a panel'); assert.equal(stops(), stopsBefore, 'as its cancel button'); assert.equal(env.els['volume-panel'].hidden, false);
    escape(env, null); assert.equal(env.els['volume-panel'].hidden, true); }
  ok('Esc closes the topmost overlay as its close button does, never from a terminal');
  const terminalSent = () => env.sockets[0].sent.filter((m) => m.type !== 'focus');
  env.terminals[0].input('echo 日本語\r'); assert.deepEqual(terminalSent(), [{type: 'hello', cols: 80, rows: 24}, {type: 'input', data: 'echo 日本語\r'}]);
  ok('the hello sizes the session; input follows as termsync messages');
  const sentBeforeFocus = terminalSent().length; env.win.listeners.blur(); env.win.listeners.focus(); await flush();
  env.document.hidden = false; env.document.listeners.visibilitychange(); await flush();
  assert.equal(terminalSent().length, sentBeforeFocus, 'focusing the window or showing the tab leaves the shared size alone (each width change repeats Claude Code\'s screen)');
  env.terminals[0].input('x'); env.terminals[0].input('y');
  assert.deepEqual(terminalSent().slice(sentBeforeFocus), [{type: 'resize', cols: 80, rows: 24}, {type: 'input', data: 'x'}, {type: 'input', data: 'y'}], 'typing after the window was left takes the size back first, once');
  ok('the browser being used takes the shared terminal size back');
  { const presence = () => env.requests.filter((r) => r.path === '/api/presence'); const reports = () => presence().map((r) => JSON.parse(r.body));
    const D = vm.runInContext('Date', env.context); const realNow = D.now; let clock = realNow.call(D); D.now = () => clock;
    const touch = (name) => env.document.allListeners[name].forEach((fn) => fn({type: name}));
    const [first] = reports(); const n = reports().length; assert.equal(first.active, true, 'a page shown at login is in use'); assert.equal(reports().at(-1).active, true, 'and again when focused'); assert.match(first.page, /^[0-9a-f]{32}$/);
    touch('pointerdown'); touch('keydown'); clock += 29000; touch('paste'); assert.equal(reports().length, n, 'touches within 30 s are not reported again');
    clock += 2000; touch('wheel'); assert.equal(reports().length, n + 1, 'a touch after 30 s is');
    env.document.hidden = true; env.document.listeners.visibilitychange(); assert.deepEqual(reports().at(-1), {page: first.page, active: false}, 'hidden: no longer in use, at once'); assert.equal(presence().at(-1).keepalive, true);
    env.document.listeners.visibilitychange(); touch('keydown'); assert.equal(reports().length, n + 2, 'reported once');
    env.document.hidden = false; env.document.listeners.visibilitychange(); await flush(); assert.deepEqual(reports().at(-1), {page: first.page, active: true}, 'shown again: in use at once');
    env.document.focused = false; env.win.listeners.blur(); assert.deepEqual(reports().at(-1), {page: first.page, active: false}, 'another window focused: no longer in use, at once');
    touch('wheel'); env.document.listeners.visibilitychange(); assert.equal(reports().length, n + 4, 'scrolled or shown without the focus: still not in use');
    env.document.focused = true; env.win.listeners.focus(); await flush(); assert.deepEqual(reports().at(-1), {page: first.page, active: true}, 'focused again: in use at once');
    env.win.listeners.blur(); assert.equal(reports().at(-1).active, false, 'the focus moving into the preview (an iframe) is a leave too');
    touch('wheel'); assert.equal(reports().at(-1).active, true, 'a scroll beside it is use');
    env.document.focused = false; await env.tickPoll(); assert.equal(reports().at(-1).active, false, 'the window left from the iframe (no blur heard): not in use at the next poll');
    env.document.focused = true; env.win.listeners.focus(); await flush();
    assert(presence().every((r) => r.method === 'POST' && r.headers['X-CSRF-Token'] === 'csrf123'));
    assert(env.sockets[0].sent.every((m) => m.type !== 'focus'), 'no per-terminal focus reports any more');
    D.now = realNow; }
  ok('the page reports whether the owner uses it (touched in 30 s steps, shown, hidden, focused, left), so pushes wait until nobody does');
  env.sockets[0].close(1006); assert(env.card().children[4].children[2].children[1].textContent.includes('再接続')); assert.equal(env.card().children[4].children[2].hidden, false); await env.tickReconnect(); assert.equal(env.sockets.length, 2);
  env.sockets[1].open(); assert.equal(env.els['connection-count'].textContent, '1');
  ok('abnormal close reconnects');
  { const exp = await environment({status: 'running'}); const stale = exp.sockets.at(-1); assert(stale); exp.setUnauthorized(true); await exp.tickPoll(); stale.open(); assert.equal(stale.readyState, 3); assert.equal([...exp.timeouts.values()].filter(t => t.ms < 31000).length, 0); }
  ok('a session that expires while connecting invalidates late callbacks and cancels reconnect');
  connect.click(); const policy = env.sockets.at(-1); policy.open(); policy.close(1008); await flush(); assert.equal([...env.timeouts.values()].filter(t => t.ms < 31000).length, 0); assert.equal(env.card().children[6].hidden, false);
  ok('policy close stops reconnect and displays useful error');
  const app = await environment({token: false, signedIn: false, search: '?launch=' + encodeURIComponent('web+iwato:' + 'b'.repeat(64))});
  assert.equal(app.location.search, ''); assert.equal(JSON.parse(app.requests.find(r => r.method === 'POST' && r.path === '/api/session').body).token, 'b'.repeat(64));
  const appSignedIn = await environment({token: false, signedIn: true, search: '?launch=' + encodeURIComponent('web+iwato:' + 'b'.repeat(64))});
  assert.equal(appSignedIn.location.search, ''); assert.equal(appSignedIn.requests.filter(r => r.path === '/api/session' && r.method === 'POST').length, 0);
  ok('the installed app opened by its protocol handler signs in with its token, or keeps its session');
  const reload = await environment({token: false, status: 'running', fake: false}); assert.equal(reload.requests[0].path, '/api/session'); assert.equal(reload.requests[0].method, undefined); assert.equal(reload.els['fake-banner'].hidden, true); assert(reload.requests.every(r => r.credentials === 'same-origin' && r.redirect === 'error' && r.cache === 'no-store'));
  ok('tokenless reload uses cookie session; all fetches same-origin without redirects or caching');
  const reject = await environment({unauthorized: true}); assert.equal(reject.sockets.length, 0); assert.equal(reject.els.notice.hidden, false); assert.equal(reject.els['server-state'].dataset.state, 'error');
  ok('unauthorized session shows recoverable state and never opens socket');
  const failed = await environment(); failed.setFailStart(true); failed.buttons()[0].click(); await flush(); assert.equal(failed.card().children[6].hidden, false); assert(failed.card().children[6].children[0].textContent.includes('<img src=x')); failed.card().children[6].children[1].listeners.click(); assert.equal(failed.card().children[6].hidden, true, 'the close button closes the error'); assert.equal(failed.buttons()[0].disabled, false);
  ok('start errors remain literal text; retry controls restored');

  const proposal = {id: 'a'.repeat(32), digest: 'd'.repeat(64), state: 'pending-approval', summary: '/usr/bin/git → github.com:443 <img src=x onerror=alert(1)>', createdAt: 1791036300, intent: 'push <b>it</b>', hits: 2,
    binaries: ['/usr/bin/git'], endpoints: [{host: 'github.com', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/o/r.git/info/refs'}, {method: 'POST', path: '/o/r.git/git-receive-pack'}]}]};
  const proposalItem = {available: true, pending: [proposal, {id: 'bad', state: 'pending-approval', summary: 'x'}], recent: [{decision: 'rejected', host: 'evil.example', summary: '/usr/bin/curl → evil.example:443 <b>x</b>', at: 1}, {decision: 'approved', host: 'pypi.org', summary: '', at: 2}]};
  const policyRefresh = (env) => env.policy().children[0].children[0].children[2];
  // The policy as the tab reads it (hidden, it follows the list's pending proposals only).
  const readPolicy = async (env) => { policyRefresh(env).click(); await flush(); };
  const nodes = (n) => [n, ...n.children.flatMap(nodes)];
  const texts = (n) => nodes(n).map((x) => x.textContent).filter(Boolean).join('\n');
  const find = (n, label) => nodes(n).find((x) => x.tagName === 'button' && (x.textContent === label || x.attributes['aria-label'] === label));
  // The panel: 0 the header (0 the switch and refresh, 1 status, 2 error, 3 done, 4 drift; error and done move into an open dialog), 1 the lists (0 open network, 1 waiting, 2 the policy, 3 rejected), 2 the YAML.
  // The history and the presets open in a dialog on app-shell.
  const policyDialog = (env) => env.els['app-shell'].children.find((n) => n.className.includes('policy-dialog'));
  const pendingSec = (env) => env.policy().children[1].children[1];
  const pendingItems = (env) => nodes(pendingSec(env)).filter((n) => n.className === 'review-item');
  const review = (env) => nodes(pendingSec(env)).find((n) => n.className === 'review-detail');
  const draftsToggle = (env) => nodes(pendingSec(env)).find((n) => n.className === 'button policy-drafts-toggle');
  const boxes = (env) => nodes(review(env)).filter((n) => n.type === 'checkbox');
  const ruleRows = (env) => nodes(review(env)).filter((n) => n.className === 'review-rule').map((r) => [r.children[0].checked, texts(r).replace(/\n/g, ' '), r.dataset.off]);
  const toggle = (box) => { box.checked = !box.checked; box.listeners.change(); };
  // The host checks and the preview wait on short timers.
  const approveFirst = async (env) => { await runTimers(env); find(review(env), '承認').click(); await flush(); if (env.rereads) await readPolicy(env); };
  const runTimers = async (env) => { for (let i = 0; i < 2; i++) { for (const [id, x] of [...env.timeouts]) if (x.ms === 30 || x.ms === 250) { env.timeouts.delete(id); x.fn(); } await flush(); } };
  const scopeOf = (env) => JSON.parse(mutations(env).at(-1).body);
  const eg = await environment({fake: false}); eg.setProposalHandler((path) => /\/(approve|reject)$/.test(path) ? response({ok: true}) : response(proposalItem)); await readPolicy(eg);
  assert.equal(pendingItems(eg).length, 1, 'malformed proposals are dropped'); assert.equal(pendingItems(eg)[0].attributes['aria-current'], 'true', 'the first opens');
  assert.match(texts(review(eg)), /push <b>it<\/b>/); assert.match(texts(review(eg)), /\/usr\/bin\/git \(参考。許可はプログラムを問いません\)/); assert.match(eg.policy().children[0].children[1].textContent, /ポリシーの提案が承認を待って/);
  assert.deepEqual(ruleRows(eg), [[true, 'GET /o/r.git/info/refs', 'false'], [true, 'POST /o/r.git/git-receive-pack', 'false']]);
  await approveFirst(eg);
  assert.equal(eg.confirmations.length, 0, 'approving the opened proposal needs no further question');
  assert.equal(mutations(eg).length, 1); const approveReq = mutations(eg)[0]; assert.equal(approveReq.path, '/api/sandboxes/api/proposals/approve'); assert.equal(approveReq.method, 'POST');
  assert.deepEqual(JSON.parse(approveReq.body), {requestId: 'a'.repeat(32), digest: 'd'.repeat(64), scope: {}}, 'as proposed: the request ID and the digest shown'); assert.equal(approveReq.headers['X-CSRF-Token'], 'csrf123');
  assert.equal(eg.policy().children[0].children[3].hidden, false); assert.match(eg.policy().children[0].children[3].textContent, /10 秒ほど/, 'an approval says it takes a moment to reach the sandbox');
  eg.card().children[2].children[0].children[1].click(); await flush(); assert(eg.intervals.some((i) => i.ms === 2000 && !i.cleared), 'the policy tab follows closely just after the owner acted');
  ok('the policy tab opens a proposal beside the list and approves it as proposed for every program, with its request ID and digest');

  // The read after a decision no longer lists the proposal (the page shows a
  // proposal it sent only once OpenShell has stopped listing it); the next
  // brings it back, so one page tries several approvals.
  const approveEnv = async (pending, more = {}) => { const env = await environment({fake: false}); let decided = false; env.setProposalHandler((path) => /\/(approve|reject)$/.test(path) ? (decided = true, response({ok: true})) : /\/preview$/.test(path) ? response({attach: pending.attach, offer: pending.offer, yaml: 'allow_x:\n  endpoints: []\n'}) : decided ? (decided = false, response({...proposalItem, pending: [], ...more})) : response({...proposalItem, pending: [pending], ...more})); await readPolicy(env); env.rereads = true; return env; };
  {
    // Narrowed: an unchecked rule leaves the approval; the rest go as rules.
    const narrow = await approveEnv(proposal);
    toggle(boxes(narrow)[1]);
    assert.deepEqual(ruleRows(narrow)[1], [false, 'POST /o/r.git/git-receive-pack', 'true']);
    await runTimers(narrow);
    const preview = narrow.requests.filter((r) => r.path.endsWith('/proposals/preview'));
    assert.deepEqual(JSON.parse(preview.at(-1).body).scope, {rules: [{method: 'GET', path: '/o/r.git/info/refs'}]}, 'the preview asks about the narrowed rule');
    assert.match(texts(review(narrow)), /\+ {3}allow_x:/, 'the diff shows the rule added');
    await approveFirst(narrow);
    assert.deepEqual(scopeOf(narrow).scope, {rules: [{method: 'GET', path: '/o/r.git/info/refs'}]});
    // Nothing checked: nothing to approve.
    const none = await approveEnv(proposal);
    for (const b of boxes(none)) toggle(b);
    assert.equal(find(review(none), '承認').disabled, true); assert.match(texts(review(none)), /1 つ以上チェック/);
    // OpenShell's L4 draft: GET and HEAD on every path, writes and L4 unchecked.
    const l4 = await approveEnv({...proposal, source: 'auto', intent: '', binaries: ['/usr/bin/node'], endpoints: [{host: 'cdn.example', ports: [443]}]});
    assert.equal(review(l4), undefined, 'OpenShell\'s drafts are folded'); assert.match(texts(pendingSec(l4)), /^承認待ち \(0\)\nエージェントの提案はありません。/);
    draftsToggle(l4).click(); await flush();
    assert.deepEqual(ruleRows(l4).map((r) => r[0] + ' ' + r[1]), ['true GET /** (すべて)', 'true HEAD /** (すべて)', 'false POST /** (すべて)', 'false PUT /** (すべて)', 'false PATCH /** (すべて)', 'false DELETE /** (すべて)', 'false 検査せずにすべての通信を通す (L4) — cdn.example']);
    assert.match(texts(review(l4)), /OpenShell が止めた接続から作った下書き/);
    await runTimers(l4);
    assert.match(texts(review(l4)), /提案は L4/);
    toggle(boxes(l4)[2]); await runTimers(l4);
    assert.match(texts(review(l4)), /書き込みをすべてのパスに許可します\nPOST cdn\.example\/\*\*/, 'a write on every path is warned');
    toggle(boxes(l4)[2]);
    await approveFirst(l4);
    assert.deepEqual(scopeOf(l4).scope, {rules: [{method: 'GET', path: '/**'}, {method: 'HEAD', path: '/**'}]});
    toggle(boxes(l4)[6]);
    assert.equal(boxes(l4)[0].disabled, true, 'L4 makes the methods moot'); assert.match(texts(review(l4)), /検査せずに許可します \(L4\)/);
    await approveFirst(l4);
    assert.deepEqual(scopeOf(l4).scope, {}, 'L4: as proposed');
    // Not a web port: L4 checked from the start.
    const ssh = await approveEnv({...proposal, endpoints: [{host: 'github.com', ports: [22]}]});
    assert.equal(ruleRows(ssh).at(-1)[0], true); assert.equal(ruleRows(ssh)[0][0], false);
    // Several hosts: each rule names its host.
    const two = await approveEnv({...proposal, endpoints: [{host: 'a.example', ports: [443], protocol: 'rest', access: 'read-only'}, {host: 'b.example', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: '*', path: '/x/**'}]}]});
    assert.deepEqual(ruleRows(two).map((r) => r[1]), ['GET a.example/** (すべて)', 'HEAD a.example/** (すべて)', 'OPTIONS a.example/** (すべて)', 'すべて b.example/x/**']);
    toggle(boxes(two)[1]); await approveFirst(two);
    assert.deepEqual(scopeOf(two).scope.rules, [{method: 'GET', path: '/**', host: 'a.example'}, {method: 'OPTIONS', path: '/**', host: 'a.example'}, {method: '*', path: '/x/**', host: 'b.example'}]);
  }
  ok('unchecked rules leave the approval; L4 drafts start with GET and HEAD, writes and L4 unchecked; the preview follows the checkboxes');
  {
    // A provider's credential: on where the approved endpoint takes
    // requests from a bound one, offered off where its host is one the
    // credential is meant for; the choice goes as scope.attach.
    const bound = {...proposal, attach: [{provider: 'gh', host: 'github.com', ports: [443], path: '/o/r.git/info/refs'}]};
    const boundEnv = await approveEnv(bound);
    const grant = nodes(review(boundEnv)).find((n) => n.className === 'review-grant');
    assert.match(texts(grant), /gh のトークンを付ける/); assert.equal(grant.children[0].checked, true);
    await approveFirst(boundEnv); assert.equal(scopeOf(boundEnv).scope.attach, true);
    // A required one says how to go without it.
    const required = await approveEnv({...proposal, attach: [{provider: 'gh', host: 'github.com', ports: [443], path: '/**', required: true}]});
    assert.match(texts(nodes(review(required)).find((n) => n.className === 'review-grant')), /パスをもっと狭く/);
    // An offer is a checkbox of its own, off: checking the inherited one
    // never binds it.
    const offerEnv = await approveEnv({...proposal, offer: [{provider: 'gh', host: 'github.com', path: ''}]});
    const grants = nodes(review(offerEnv)).filter((n) => n.className === 'review-grant');
    assert.equal(grants[0].hidden, true); assert.equal(grants[1].hidden, false); assert.equal(grants[1].children[0].checked, false);
    await approveFirst(offerEnv); assert.equal('attach' in scopeOf(offerEnv).scope, false); assert.equal('offer' in scopeOf(offerEnv).scope, false);
    toggle(nodes(review(offerEnv)).filter((n) => n.className === 'review-grant')[1].children[0]);
    await approveFirst(offerEnv); assert.equal(scopeOf(offerEnv).scope.offer, true);
    const both = await approveEnv({...bound, offer: [{provider: 'gh', host: 'github.com', path: ''}]});
    await approveFirst(both); assert.equal(scopeOf(both).scope.attach, true); assert.equal('offer' in scopeOf(both).scope, false);
    assert(nodes(pendingSec(offerEnv)).some((n) => n.className === 'review-chip' && n.textContent === 'トークン'), 'the list marks it');
    const plainEnv = await approveEnv(proposal); await approveFirst(plainEnv);
    assert.equal('attach' in scopeOf(plainEnv).scope, false, 'no credential, no attach');
  }
  ok('the token checkbox is on where the credential covers the endpoint and goes as scope.attach; an offer is its own checkbox, off, as scope.offer');
  {
    // The host checks: red and amber in the list and the opened proposal;
    // the facts when nothing is found.
    const env = await environment({fake: false});
    const now = Math.floor(Date.now() / 1000);
    env.setHostHandler((host) => host === 'bad.example' ? {host, domain: 'bad.example', filter: 'blocked', rdap: 'found', registered: now - 6 * 86400} : {host, domain: host, exfil: host === 'webhook.site' ? 'webhook.site' : '', filter: 'clean', rdap: 'found', registered: now - 3 * 365 * 86400});
    env.setProposalHandler(() => response({...proposalItem, pending: [{...proposal, endpoints: [{host: 'bad.example', ports: [443]}]}, {...proposal, id: 'c'.repeat(32), endpoints: [{host: 'webhook.site', ports: [443]}], allowedIps: [{host: 'webhook.site', ips: ['10.0.0.0/8']}]}, {...proposal, id: 'f'.repeat(32), endpoints: [{host: 'ok.example', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/a'}]}]}]}));
    await readPolicy(env); await runTimers(env);
    const chips = (i) => nodes(pendingItems(env)[i]).filter((n) => n.className === 'review-chip').map((n) => n.dataset.level + ' ' + n.textContent);
    assert.deepEqual(chips(0), ['red 危険ドメイン', 'amber 新しいドメイン', 'amber 検査なし']);
    const warns = () => nodes(review(env)).filter((n) => n.className === 'review-warn').map((n) => n.dataset.level + ' ' + texts(n).split('\n')[1]);
    assert.deepEqual(warns().slice(0, 2), ['red bad.example は危険なドメインです', 'amber bad.example は登録から 6 日のドメインです']);
    assert.equal(find(review(env), '承認').disabled, false, 'warnings never block');
    pendingItems(env)[1].click(); await runTimers(env);
    assert.equal(warns()[0], 'red webhook.site は外部送信サービスです', 'an exfiltration service');
    assert(warns().some((w) => w === 'amber webhook.site: 解決先 IP を 10.0.0.0/8 に限定 (内部アドレスも許可)'), 'internal addresses are warned');
    pendingItems(env)[2].click(); await runTimers(env);
    assert.deepEqual(warns(), ['ok 危険ドメインのチェック: 問題なし (ok.example)']);
    assert.match(texts(review(env)), /1\.1\.1\.2 の判定は問題なし。登録から 3 年/);
    assert.equal(env.requests.filter((r) => r.path.startsWith('/api/hostcheck')).length, 3, 'each host is checked once');
  }
  ok('the host checks show red and amber warnings in the list and the opened proposal, and the facts when nothing is found');
  {
    // Rejecting: the reason typed goes to the agent; まとめて却下 asks first.
    const env = await approveEnv(proposal, {pending: [proposal, {...proposal, id: 'c'.repeat(32), digest: 'e'.repeat(64)}]});
    nodes(review(env)).find((n) => n.className === 'text-input review-reason').value = ' 不要です ';
    find(review(env), '却下').click(); await flush();
    assert.equal(env.confirmations.length, 0, 'rejecting one needs no confirmation');
    assert.deepEqual(scopeOf(env), {requestId: 'a'.repeat(32), digest: 'd'.repeat(64), reason: '不要です'});
    const before = mutations(env).length;
    find(pendingSec(env), 'まとめて却下').click(); await flush();
    // The one rejected stays out while OpenShell still lists it as waiting.
    assert.match(env.confirmations.at(-1), /承認待ちの提案 1 件をすべて却下/); assert.equal(mutations(env).length, before, 'cancelled: nothing sent');
    env.setConfirm(true); find(pendingSec(env), 'まとめて却下').click(); await flush();
    assert.deepEqual(mutations(env).slice(before).map((r) => JSON.parse(r.body).digest), ['e'.repeat(64)]);
    assert.match(env.policy().children[0].children[3].textContent, /1 件を却下しました/);
  }
  ok('rejecting sends the reason typed; reject-all asks in the page, then rejects each');
  // A rejected proposal opens the same review, its rows read-only: the
  // host checks and the rule warnings, Iwato's port refused, the token
  // checkbox; it goes as proposed.
  {
    const rejectedProposal = {...proposal, id: 'b'.repeat(32), state: 'rejected', binaries: ['/**'], endpoints: [{host: 'host.docker.internal', ports: [17600]}]};
    const openRejected = async (item, more = {}, preview = {yaml: 'allow_x:\n  endpoints: []\n'}) => {
      const env = await environment({fake: false});
      env.setProposalHandler((path) => path.endsWith('/approve') ? response({ok: true}) : path.endsWith('/preview') ? response(preview) : response({...proposalItem, pending: [], rejected: [item], ...more}));
      if (more.host) env.setHostHandler(more.host);
      await readPolicy(env);
      find(env.policy().children[1].children[3], '承認する').click(); await flush(); await runTimers(env);
      return env;
    };
    const opened = (env) => nodes(env.policy().children[1].children[3]).find((n) => n.className === 'review-detail');
    const gw = await openRejected(rejectedProposal, {hostGateways: ['host.docker.internal'], listenPort: 17600});
    assert.match(texts(opened(gw)), /host\.docker\.internal は Iwato が動くマシンのループバックに届きます/);
    assert.match(texts(opened(gw)), /ポート 17600 は Iwato 自身のポートです/); assert.match(texts(opened(gw)), /検査せずに許可します \(L4\)/);
    assert.equal(find(opened(gw), '承認').disabled, true, 'Iwato\'s port cannot be approved');
    const fine = {...rejectedProposal, endpoints: [{host: 'x.example', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'POST', path: '/hook'}]}]};
    const red = await openRejected(fine, {host: (host) => ({host, domain: host, exfil: 'webhook', filter: 'clean', rdap: 'found', registered: 1200000000})});
    assert.match(texts(opened(red)), /x\.example は外部送信サービスです/, 'the red warning shows, read for this proposal alone');
    assert.equal(nodes(opened(red)).filter((n) => n.type === 'checkbox' && !n.parent.hidden).length, 0, 'the rules are read-only');
    assert.equal(find(opened(red), '却下'), undefined); assert(find(opened(red), '閉じる')); assert.match(texts(opened(red)), /提案どおりにしか承認できない/);
    assert.match(texts(nodes(opened(red)).find((n) => n.className === 'review-rules')), /^POST\n\/hook$/);
    const previewed = red.requests.filter((r) => r.path.endsWith('/proposals/preview'));
    assert.deepEqual(JSON.parse(previewed.at(-1).body), {requestId: 'b'.repeat(32), digest: 'd'.repeat(64), scope: {}}, 'the preview asks with the digest');
    find(opened(red), '承認').click(); await flush();
    assert.deepEqual(scopeOf(red), {requestId: 'b'.repeat(32), digest: 'd'.repeat(64), scope: {}}, 'as proposed, with the digest');
    // Closed: the list's button again, nothing sent.
    const closed = await openRejected(fine);
    find(opened(closed), '閉じる').click(); await flush();
    assert.equal(opened(closed), undefined); assert(find(closed.policy().children[1].children[3], '承認する')); assert.equal(mutations(closed).length, 0);
    // The credential it would carry is a checkbox, as for a pending one, and an endpoint left uninspected next to an inspected one still goes as proposed.
    const mixed = {...fine, endpoints: [fine.endpoints[0], {host: 'y.example', ports: [443]}]};
    const tok = await openRejected(mixed, {}, {yaml: 'allow_x:\n  endpoints: []\n', attach: [{provider: 'gh', host: 'x.example', path: '/a'}]});
    const box = nodes(opened(tok)).filter((n) => n.type === 'checkbox').find((n) => !n.parent.hidden);
    assert.equal(box.checked, true); assert.match(texts(opened(tok)), /gh のトークン/);
    toggle(box); find(opened(tok), '承認').click(); await flush();
    assert.deepEqual(scopeOf(tok).scope, {attach: false}, 'unchecked, the token stays out');
  }
  ok('a rejected proposal opens the same review: red host checks, rule warnings, Iwato\'s port refused, read-only rows, the token checkbox, approved as proposed with its digest');
  {
  // web/approve.js, with the page's dictionary (Japanese).
  const box = {window: {}, navigator: {languages: ['ja']}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(approveSource, box); const A = box.window.IwatoApprove;
  const plain = (x) => JSON.parse(JSON.stringify(x));
  assert.equal(A.pathLabel('/'), '/ (ルートだけ)'); assert.equal(A.pathLabel('/**'), '/** (すべて)'); assert.equal(A.pathLabel('**'), '** (すべて)'); assert.equal(A.pathLabel('/v1/**'), '/v1/**');
  assert.equal(A.toggleSegment('/a/b/c', '/a/b/c', 0), '/*/b/c'); assert.equal(A.toggleSegment('/*/b/c', '/a/b/c', 0), '/**'); assert.equal(A.toggleSegment('/**', '/a/b/c', 0), '/a/b/c');
  assert.equal(A.toggleSegment('/a/**', '/a/**', 1), '/a/*', 'a ** typed by hand turns into *');
  // The placeholder (a GET / nobody saw) lists the methods on every path, reads checked.
  const ws = {endpoints: [{host: 'api.example', ports: [443], protocol: 'websocket', access: 'read-only', enforcement: 'enforce', path: '/ws/**'}]};
  const wsRows = A.reviewRows(ws);
  assert.deepEqual(plain(wsRows.map((r) => [r.kind, r.protocol, r.label, r.checked])), [['kept', 'websocket', 'api.example/ws/** (read-only)', true]], 'a websocket endpoint is one row, not REST methods');
  assert.deepEqual(plain(A.reviewScope(ws, wsRows)), {scope: {}, error: ''}, 'a websocket endpoint is approved as proposed');
  assert.deepEqual(plain(A.rowWarnings(wsRows)), [], 'kept as proposed is not uninspected');
  assert.deepEqual([A.uninspectedEndpoint(ws.endpoints[0]), A.uninspectedEndpoint({host: 'h', ports: [22]}), A.uninspectedEndpoint({host: 'h', ports: [22], protocol: 'tcp'})], [false, true, true], 'websocket is inspected, no protocol and tcp are not');
  assert.deepEqual(plain(A.defaults(ws).kept), [{protocol: 'websocket', dest: 'api.example/ws/** (read-only)'}], 'a batch names what it keeps');
  wsRows[0].checked = false;
  assert.equal(A.reviewScope(ws, wsRows).scope, null, 'unchecked, nothing is left to approve');
  wsRows[0].checked = true;
  const wsRest = {endpoints: [{host: 'api.example', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/a'}, {method: 'POST', path: '/a'}]}, ws.endpoints[0]]};
  const wsRestRows = A.reviewRows(wsRest);
  wsRestRows.find((r) => r.method === 'POST').checked = false;
  assert.deepEqual(plain(A.reviewScope(wsRest, wsRestRows)).scope, {uninspected: [1], rules: [{method: 'GET', path: '/a'}]}, 'narrowing the REST endpoint keeps the websocket one as proposed');
  const ph = plain(A.reviewRows({placeholder: true, endpoints: [{host: 'api.github.com', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/'}]}]}));
  assert.deepEqual(ph.map((r) => r.checked + ' ' + r.method + ' ' + r.path), ['true GET /**', 'true HEAD /**', 'false POST /**', 'false PUT /**', 'false PATCH /**', 'false DELETE /**']);
  assert.deepEqual(plain(A.reviewScope({placeholder: true, endpoints: [{host: 'h', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/'}]}]}, ph)).scope.rules, [{method: 'GET', path: '/**'}, {method: 'HEAD', path: '/**'}], 'never exactly / unless proposed by the agent');
  // Audited as proposed: enforced with its rules.
  const audited = {endpoints: [{host: 'h', ports: [443], protocol: 'rest', enforcement: 'audit', rules: [{method: 'GET', path: '/a'}]}]};
  assert.deepEqual(plain(A.reviewScope(audited, A.reviewRows(audited))).scope, {rules: [{method: 'GET', path: '/a'}]});
  // One L4 row per uninspected endpoint; only the checked ones go uninspected.
  const twoL4 = {endpoints: [{host: 'a.example', ports: [443]}, {host: 'b.example', ports: [5432]}]};
  const l4Rows = A.reviewRows(twoL4);
  assert.deepEqual(plain(l4Rows.filter((r) => r.kind === 'l4').map((r) => r.checked + ' ' + r.ep + ' ' + r.label)), ['false 0 a.example', 'true 1 b.example:5432']);
  assert.deepEqual(plain(A.reviewScope(twoL4, l4Rows)).scope, {uninspected: [1], rules: [{method: 'GET', path: '/**', host: 'a.example'}, {method: 'HEAD', path: '/**', host: 'a.example'}]});
  assert.deepEqual(plain([...A.uninspectedHosts(twoL4, l4Rows)]), ['b.example']);
  for (const r of l4Rows) if (r.kind === 'l4') r.checked = true;
  assert.deepEqual(plain(A.reviewScope(twoL4, l4Rows)).scope, {}, 'every endpoint uninspected: as proposed');
  const many = {endpoints: [{host: 'h', ports: [443], protocol: 'rest', enforcement: 'enforce', rules: Array.from({length: 20}, (_, i) => ({method: 'GET', path: '/p' + i}))}]};
  const manyRows = A.reviewRows(many);
  assert.deepEqual(plain(A.reviewScope(many, manyRows)), {scope: {}, error: ''}, 'over 16, all kept: as proposed');
  manyRows[0].checked = false;
  assert.match(A.reviewScope(many, manyRows).error, /16 個までです \(いま 19 個\)/);
  const day = 86400, now = Date.UTC(2026, 9, 31) / 1000;
  const warn = (c) => plain(A.hostWarnings({host: 'x.example', domain: 'x.example', exfil: '', filter: 'clean', rdap: 'found', ...c}, now * 1000)).map((w) => w.level + ' ' + w.text + ' / ' + w.detail);
  assert.deepEqual(warn({registered: now - 29 * day}), ['amber x.example は登録から 29 日のドメインです / RDAP の登録日: 2026-10-02。', 'ok 危険ドメインのチェック: 問題なし (x.example) / 1.1.1.2 の判定は問題なし。外部送信サービスの一覧に該当なし']);
  assert.deepEqual(warn({registered: now - 30 * day, filter: 'unknown'}), ['ok 危険ドメインのチェック: 問題なし (x.example) / 1.1.1.2 では確認できず。登録から 30 日 (2026-10-01)。外部送信サービスの一覧に該当なし']);
  assert.match(warn({domain: 'example'})[0], /^ok 危険ドメインのチェック: 問題なし \(example\) \/ x\.example 自体は調べていません。/, 'the domain checked is said, not the host');
  assert.deepEqual(warn({rdap: 'unknown', filter: 'blocked'}).map((w) => w.split(' / ')[0]), ['red x.example は危険なドメインです'], 'red: no facts line');
  assert.deepEqual(plain(A.broadWrites([{kind: 'rule', host: '*.example.com', method: 'POST', path: '/a', checked: true, write: true}, {kind: 'rule', host: 'h', method: 'PUT', path: '/a', checked: true, write: true}, {kind: 'rule', host: 'h', method: '*', path: '**', checked: true, write: true}])), ['POST *.example.com/a', 'すべて h**'], 'a wildcard host or every path');
  ok('approve.js: the rows, the scope (as proposed when nothing was narrowed, the 16 limit), the host warnings, broad writes');
  }
  const withPolicy = {...proposalItem, policy: {version: 3, loaded: false, rules: [{name: 'git', binaries: ['/usr/bin/git'], endpoints: [{host: 'github.com', ports: [443], inspect: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '/o/r.git/**'}, {method: '*', path: '/o/r.git/info/**'}], deny: [{method: 'DELETE', path: '/**'}], allowedIps: ['100.64.0.0/10', 42, '']}]},
    {name: 'api', presets: [{id: 'packages', label: 'パッケージ'}], binaries: ['/usr/bin/curl', '/usr/bin/wget'], endpoints: [{host: 'api.example.com', ports: [443, 8443], inspect: 'rest', enforcement: 'audit', access: 'read-only', rules: []}, {host: 'example.com', ports: [80], inspect: '', rules: []}]}]}};
  const pol = await environment({fake: false, status: 'running'}); const shaA = '1'.repeat(40), shaB = '2'.repeat(40);
  let drifted = false, driftDetails;
  pol.setProposalHandler((path) => path.endsWith('/policy/commits') ? response({commits: [{sha: shaA, time: 9, subject: 'Approve proposal x <b>', kind: 'approve'}, {sha: shaB, time: 8, subject: 'Start from the presets packages', kind: 'import', root: true}, {sha: 'bad'}]})
    : path.endsWith('/policy/commits/' + shaA) ? response({commit: {sha: shaA}, diff: '--- a/policy.yaml\n+++ b/policy.yaml\n@@ -1 +1,2 @@\n network_policies:\n+  x: {}\n-  y: {}'})
    : path.endsWith('/policy/store') ? response(drifted ? {state: 'drift', version: 7, head: {sha: shaA}, drift: driftDetails} : {state: 'synced', version: 3})
    : /\/policy\/[a-z-]+$/.test(path) || path.endsWith('/revert') || path.endsWith('/import') || path.endsWith('/overwrite') ? response({ok: true}) : response(drifted ? {...withPolicy, policy: {...withPolicy.policy, version: 7}} : withPolicy));
  await readPolicy(pol);
  const current = pol.policy().children[1].children[2];
  const listed = texts(current);
  for (const want of ['版 3 · サンドボックスへの反映待ち', 'git', '/usr/bin/git', 'github.com:443 · 検査 (遮断)', 'GET /o/r.git/**', 'すべて /o/r.git/info/**', '拒否: DELETE /** (すべて)', '解決先 IP を 100.64.0.0/10 に限定 (内部アドレスも許可)', 'api.example.com:443,8443 · 検査 (監査 · すべて通す)', '読み取りだけ', 'example.com:80 · すべてのメソッドとパス']) assert(listed.split('\n').includes(want), want + ' in\n' + listed);
  // The last of a kind goes with its endpoint or rule: no × for it.
  assert.equal(find(current, 'プログラム /usr/bin/git を外す'), undefined); assert.equal(find(current, '宛先 github.com:443 を外す'), undefined);
  assert(find(current, 'プログラム /usr/bin/curl を外す') && find(current, '宛先 example.com:80 を外す'));
  const srcOf = (rule) => nodes(current.children.find((n) => n.dataset.rule === rule)).filter((n) => n.className === 'policy-src').map((n) => n.textContent);
  assert.deepEqual(srcOf('git'), ['手で追加']); assert.deepEqual(srcOf('api'), ['プリセット: パッケージ'], 'a preset\'s rule names the preset');
  {
    // The filter hides the rules without every word, across renders.
    const header = pol.policy().children[0];
    const filter = nodes(header).find((n) => n.className === 'text-input policy-filter'); assert.equal(filter.parent.hidden, false, 'shown with rules');
    const shownRules = () => pol.policy().children[1].children[2].children.filter((n) => n.dataset.rule && !n.hidden).map((n) => n.dataset.rule);
    const count = () => nodes(header).find((n) => n.className === 'panel-meta policy-filter-count').textContent;
    filter.value = 'EXAMPLE.com:80'; filter.listeners.input(); assert.deepEqual(shownRules(), ['api']); assert.equal(count(), '1 件');
    filter.value = 'github delete'; filter.listeners.input(); assert.deepEqual(shownRules(), ['git'], 'a deny rule and the host');
    filter.value = 'パッケージ'; filter.listeners.input(); assert.deepEqual(shownRules(), ['api'], 'the preset\'s name');
    filter.value = 'zzz'; filter.listeners.input(); assert.deepEqual(shownRules(), []); assert.equal(count(), '合う規則はありません');
    const gitRow = () => pol.policy().children[1].children[2].children.find((n) => n.dataset.rule === 'git'); const row = gitRow();
    drifted = true; await readPolicy(pol); drifted = false; await readPolicy(pol);
    assert.notEqual(gitRow(), row, 'rendered again'); assert.deepEqual(shownRules(), [], 'kept by a render');
    assert(nodes(pol.policy().children[0]).includes(filter), 'the filter stays in the header: typing goes on');
    filter.value = ''; filter.listeners.input(); assert.deepEqual(shownRules(), ['git', 'api']); assert.equal(count(), '');
  }
  ok('a preset\'s rule names it, and the filter narrows the rules by name, host, path and preset');
  const posted = (op) => pol.requests.filter((r) => r.path === '/api/sandboxes/api/policy/' + op);
  find(current, '規則「git」を外す').click(); await flush(); assert.equal(posted('remove').length, 0, 'removing asks first');
  pol.setConfirm(true); find(pol.policy().children[1].children[2], '規則「git」を外す').click(); await flush();
  assert.deepEqual(JSON.parse(posted('remove')[0].body), {rule: 'git'}); assert.equal(posted('remove')[0].headers['X-CSRF-Token'], 'csrf123');
  find(pol.policy().children[1].children[2], 'GET /o/r.git/** を外す').click(); await flush();
  assert.deepEqual(JSON.parse(posted('remove-allow')[0].body), {rule: 'git', host: 'github.com', ports: [443], rules: [{method: 'GET', path: '/o/r.git/**'}]});
  find(pol.policy().children[1].children[2], '宛先 api.example.com:443,8443 を外す').click(); await flush();
  assert.deepEqual(JSON.parse(posted('remove-endpoint')[0].body), {rule: 'api', host: 'api.example.com', ports: [443, 8443]});
  find(pol.policy().children[1].children[2], 'プログラム /usr/bin/wget を外す').click(); await flush();
  assert.deepEqual(JSON.parse(posted('remove-binary')[0].body), {rule: 'api', binary: '/usr/bin/wget'});
  assert.match(pol.policy().children[0].children[3].textContent, /外しました。.*10 秒ほど/);
  ok('the policy tab lists the rules piece by piece and takes out a rule, a program, an endpoint, or a method and path after a confirmation');
  // Adding: the endpoint form, then the approve dialog's narrowing.
  pol.setConfirmHandler((question) => {
    if (!/規則を追加します/.test(question)) return true;
    assert.equal(pol.els['policy-form'].hidden, false); assert.equal(pol.els['approve-scope'].dataset.mode, 'add'); assert.equal(pol.els['policy-form'].dataset.mode, 'rule');
    pol.els['policy-host'].value = ' api.example.org '; pol.els['policy-ports'].value = '443, 8443';
    pol.els['approve-scope-all'].checked = false; pol.els['approve-scope-readwrite'].checked = true; pol.els['policy-audit'].checked = true;
    return true;
  });
  find(pol.policy().children[1].children[2], '規則を追加').click(); await flush();
  assert.deepEqual(JSON.parse(posted('add')[0].body), {rule: '', host: 'api.example.org', ports: [443, 8443], anyBinary: true, access: 'read-write', audit: true});
  assert.equal(pol.els['policy-form'].hidden, true); assert.equal(pol.els['approve-scope'].hidden, true);
  pol.setConfirmHandler((question) => {
    assert.match(question, /規則「git」に宛先を追加します/); assert.equal(pol.els['policy-form'].dataset.mode, 'endpoint'); assert.equal(pol.els['policy-rule'].value, 'git');
    pol.els['policy-host'].value = 'cdn.example.org'; pol.els['policy-ports'].value = '443';
    pol.els['approve-scope-all'].checked = false; pol.els['approve-scope-rules'].checked = true; pol.els['approve-scope-rules'].listeners.change();
    const row = pol.els['approve-rules'].children[0]; row.children[0].value = 'GET'; row.children[1].value = '/assets/**';
    return true;
  });
  find(pol.policy().children[1].children[2], '宛先を追加').click(); await flush();
  assert.deepEqual(JSON.parse(posted('add')[1].body), {rule: 'git', host: 'cdn.example.org', ports: [443], rules: [{method: 'GET', path: '/assets/**'}]}, 'an existing rule keeps its programs');
  pol.setConfirmHandler((question) => {
    assert.match(question, /github\.com:443 に、許可するメソッドとパスを追加/); assert.equal(pol.els['approve-scope'].dataset.mode, 'allow'); assert.equal(pol.els['policy-form'].hidden, true);
    const row = pol.els['approve-rules'].children[0]; row.children[0].value = 'POST'; row.children[1].value = ' /o/r.git/git-receive-pack ';
    return true;
  });
  find(pol.policy().children[1].children[2], 'メソッドとパスを追加').click(); await flush();
  assert.deepEqual(JSON.parse(posted('add-allow')[0].body), {rule: 'git', host: 'github.com', ports: [443], rules: [{method: 'POST', path: '/o/r.git/git-receive-pack'}]});
  ok('adding a rule, an endpoint of a rule, or methods and paths posts what the dialog says');
  {
  // Requests an inspected endpoint denied (no proposal comes of them):
  // picked ones go into the allow dialog; a provider's rule takes a rule
  // by hand for the same host instead.
  const denied = {...proposalItem, policy: {version: 4, loaded: true, active: 4, rules: [
    {name: 'ci', source: 'hand', binaries: ['/usr/bin/curl'], endpoints: [{host: 'ci.example', ports: [443], inspect: 'rest', enforcement: 'enforce', access: 'read-only', rules: [], denied: [
      {method: 'POST', path: '/api/builds', binary: '/usr/bin/curl', count: 3, last: 1700000000000, reason: 'POST /api/builds not permitted by policy'},
      {method: 'DELETE', path: '/api/x', count: 1, last: 1700000000000, reason: 'DELETE /api/x blocked by deny rule'},
      {kind: 'binary', method: '', path: '', binary: '/usr/bin/wget', count: 2, last: 1700000000000, reason: "binary '/usr/bin/wget' not allowed in policy 'ci'"},
      {method: 'GET', path: 7}, 'bad']}]},
    {name: '_provider_github', source: 'provider', binaries: ['/usr/bin/gh', '/usr/bin/git'], endpoints: [{host: 'api.github.com', ports: [443], inspect: 'rest', enforcement: 'enforce', access: 'read-only', rules: [], denied: [
      {method: 'POST', path: '/repos/o/r/releases', binary: '/usr/bin/gh', count: 1, last: 1700000000000, reason: 'POST /repos/o/r/releases not permitted by policy'}]}]}]}};
  const den = await environment({fake: false, status: 'running'});
  den.setProposalHandler((path) => /\/policy\/[a-z-]+$/.test(path) ? response({ok: true}) : response(denied));
  await readPolicy(den);
  const cur = () => den.policy().children[1].children[2];
  const shown = texts(cur());
  for (const want of ['止められたリクエスト:', 'POST /api/builds', '×3 · /usr/bin/curl · ', '許可にないメソッドとパスです', '拒否の規則に当たりました (許可を足しても通りません)', 'プログラム /usr/bin/wget', 'POST /repos/o/r/releases']) assert(shown.includes(want), want + ' in\n' + shown);
  const items = nodes(cur()).filter((x) => x.className === 'policy-denied-item');
  assert.equal(items.length, 4, 'malformed entries are dropped');
  const boxes = items.map((x) => x.children.find((c) => c.type === 'checkbox'));
  assert.equal(boxes[1].disabled, true, 'a deny rule wins: no allow helps'); assert.equal(boxes[2], undefined, 'a program refused has no checkbox');
  const addBtn = find(cur(), '選んだものを許可に追加'); assert.equal(addBtn.disabled, true, 'nothing picked yet');
  boxes[0].checked = true; boxes[0].listeners.change(); assert.equal(addBtn.disabled, false);
  let seeded;
  den.setConfirmHandler((question) => {
    assert.match(question, /規則「ci」の宛先 ci\.example:443 に、止められたメソッドとパスを許可として追加/);
    assert.match(question, /「読み取りだけ」を同じ意味の規則 \(すべてのパスへの GET・HEAD・OPTIONS\) に置き換えてから足します/);
    assert.equal(den.els['approve-scope'].dataset.mode, 'allow');
    const row = den.els['approve-rules'].children[0];
    seeded = [row.children[0].value, row.children[1].value];
    // The segments click into * and **.
    const segs = row.children[3].children.map((b) => b.textContent);
    assert.deepEqual(segs, ['/api', '/builds']);
    row.children[3].children[1].click(); assert.equal(row.children[1].value, '/api/*');
    return true;
  });
  addBtn.click(); await flush();
  assert.deepEqual(seeded, ['POST', '/api/builds']);
  const postedTo = (op) => den.requests.filter((r) => r.path === '/api/sandboxes/api/policy/' + op);
  assert.deepEqual(JSON.parse(postedTo('add-allow')[0].body), {rule: 'ci', host: 'ci.example', ports: [443], rules: [{method: 'POST', path: '/api/*'}]});
  // The provider's: a new rule by hand, enforcing with the methods and paths.
  const provBoxes = nodes(cur()).filter((x) => x.className === 'policy-denied-item').map((x) => x.children.find((c) => c.type === 'checkbox'));
  provBoxes[3].checked = true; provBoxes[3].listeners.change();
  assert.equal(find(cur(), '選んだものを許可に追加').disabled, true, 'the hand rule\'s button follows its own picks');
  den.setConfirmHandler((question) => {
    assert.match(question, /プロバイダーの規則「_provider_github」は変えられないので、同じ宛先 api\.github\.com:443 に規則を追加します/);
    assert.match(question, /遮断モードでメソッドとパスを指定/);
    assert.equal(den.els['policy-form'].dataset.mode, 'rule'); assert.equal(den.els['policy-host'].value, 'api.github.com'); assert.equal(den.els['policy-ports'].value, '443');
    assert.equal(den.els['approve-scope-rules'].checked, true); assert.equal(den.els['policy-audit'].checked, false);
    return true;
  });
  den.els['approve-rules'].children = []; // the stand-in's textContent = '' keeps children
  const provAdd = find(cur(), '止められたリクエストから規則を追加'); assert.equal(provAdd.textContent, '規則を追加');
  provAdd.click(); await flush();
  assert.deepEqual(JSON.parse(postedTo('add').at(-1).body), {rule: '', host: 'api.github.com', ports: [443], anyBinary: true, rules: [{method: 'POST', path: '/repos/o/r/releases'}]});
  ok('denied requests list under their endpoint; picked ones go into add-allow, a provider\'s into a new rule by hand');
  }
  find(pol.policy().children[1].children[2], '履歴').click(); await flush();
  const hist = nodes(policyDialog(pol)).find((n) => n.className === 'policy-history'); assert.equal(hist.hidden, false);
  assert.equal(policyDialog(pol).attributes['aria-modal'], 'true'); assert.equal(pol.policy().children[0].children.length, 3, 'the error and done lines moved into the dialog');
  assert.equal(pol.requests.at(-1).path, '/api/sandboxes/api/policy/commits');
  assert.match(texts(hist), /1111111\nApprove proposal x <b>/); assert.equal(nodes(hist).filter((x) => x.className === 'policy-commit').length, 2, 'malformed commits are dropped');
  assert.equal(find(hist, '2222222 を取り消す'), undefined, 'the first commit cannot be reverted');
  find(hist, '1111111 の差分を見る').click(); await flush();
  assert.deepEqual(nodes(hist).filter((x) => /^diff-/.test(x.className)).map((x) => x.className), ['diff-ctx', 'diff-ctx', 'diff-ctx', 'diff-ctx', 'diff-add', 'diff-del'], 'the diff, coloured by line');
  pol.setConfirmHandler(null); pol.setConfirm(false);
  find(hist, '1111111 を取り消す').click(); await flush();
  assert.match(pol.confirmations.at(-1), /「Approve proposal x <b>」を取り消しますか/); assert.equal(pol.requests.filter((r) => r.path.endsWith('/revert')).length, 0, 'cancelled: nothing sent');
  pol.setConfirm(true); find(hist, '1111111 を取り消す').click(); await flush();
  assert.equal(pol.requests.filter((r) => r.path === '/api/sandboxes/api/policy/commits/' + shaA + '/revert').length, 1);
  assert.match(texts(policyDialog(pol)), /取り消しました。/, 'what it did shows in the dialog');
  find(policyDialog(pol), '閉じる').click();
  assert.equal(policyDialog(pol), undefined); assert.equal(hist.hidden, true); assert.match(pol.policy().children[0].children[3].textContent, /取り消しました。/, 'the done line went back');
  ok('the history opens in a dialog, lists the commits, shows a diff and reverts one after a question');
  {
    // A change made outside Iwato: the banner, import, overwrite after a question.
    drifted = true; await readPolicy(pol); await flush();
    const banner = pol.policy().children[0].children[4];
    assert.equal(banner.hidden, false); assert.match(texts(banner), /Iwato の外でポリシーが変更されました。/); assert.match(texts(banner), /版 \(7\) が、Iwato が最後に入れた版 \(1111111\)/);
    find(banner, '取り込む').click(); await flush();
    assert.equal(pol.requests.filter((r) => r.path.endsWith('/policy/store/import') && r.method === 'POST').length, 1);
    pol.setConfirm(false); find(pol.policy().children[0].children[4], 'Iwato の版で上書き').click(); await flush();
    assert.match(pol.confirmations.at(-1), /Iwato の外での変更は消えます/); assert.equal(pol.requests.filter((r) => r.path.endsWith('/overwrite')).length, 0);
    pol.setConfirm(true); find(pol.policy().children[0].children[4], 'Iwato の版で上書き').click(); await flush();
    assert.equal(pol.requests.filter((r) => r.path.endsWith('/policy/store/overwrite')).length, 1);
    // What each choice does and OpenShell's versions since Iwato's; an
    // import that removes rules asks first, naming them.
    driftDetails = {iwatoOnly: ['agy', 'git_push'], openshellOnly: ['outside'], changed: ['git'], revisions: [
      {version: 7, at: '2026-12-16T10:00:00Z', added: ['outside'], removed: ['agy', 'git_push'], changed: ['git']},
      {version: 6, at: '2026-12-16T09:00:00Z', added: [], removed: [], changed: []},
      {version: 5, at: '2026-12-16T08:00:00Z', unknown: true, added: [], removed: [], changed: []},
      {version: 4, at: '2026-12-16T07:00:00Z', commit: shaA, base: true, added: ['agy'], removed: [], changed: []}]};
    drifted = false; await readPolicy(pol); await flush(); drifted = true; await readPolicy(pol); await flush();
    const shown = texts(pol.policy().children[0].children[4]);
    for (const want of ['取り込むと消え、上書きすると戻る規則: agy, git_push', '取り込むと加わり、上書きすると消える規則: outside', '中身が違う規則 (取り込むと OpenShell の、上書きすると Iwato の中身になります): git',
      'Iwato の版と同じ規則だった版以降の OpenShell の版 (新しい順)', 'Iwato 以外): 追加 outside / 削除 agy, git_push / 変更 git', 'Iwato 以外): ネットワークの規則は前の版と同じ', 'Iwato 以外): 前の版と比べられません',
      'Iwato の版 1111111・Iwato の版と同じ規則): 追加 agy']) {
      assert.ok(shown.includes(want), want + ' in ' + shown);
    }
    pol.setConfirm(false); find(pol.policy().children[0].children[4], '取り込む').click(); await flush();
    assert.match(pol.confirmations.at(-1), /規則 agy, git_push が消えます/); assert.equal(pol.requests.filter((r) => r.path.endsWith('/policy/store/import')).length, 1);
    pol.setConfirm(true); find(pol.policy().children[0].children[4], '取り込む').click(); await flush();
    assert.equal(pol.requests.filter((r) => r.path.endsWith('/policy/store/import')).length, 2);
    drifted = false; await readPolicy(pol); await flush();
    assert.equal(pol.policy().children[0].children[4].hidden, true, 'synced: no banner');
  }
  ok('a drift shows a banner with what import and overwrite do, OpenShell\'s versions since Iwato\'s, and asks before an import removes rules');
  find(pol.policy().children[1].children[2], 'プリセット').click(); await flush(); await flush();
  const presetBox = () => nodes(policyDialog(pol)).find((x) => x.className === 'policy-presets');
  assert.match(texts(presetBox()), /パッケージのダウンロード/); assert.match(texts(presetBox()), /読めないプリセット bad\.yaml: field x not found/); assert.match(texts(presetBox()), /読めないプリセット odd\.yaml: 規則 r: \$\{x\} という params はありません/, 'a coded file error is worded by the page');
  assert.equal(nodes(presetBox()).filter((x) => x.textContent === '入れる').length, 2, 'a preset without parameters that is in is not offered again');
  pol.setConfirmHandler(null); pol.setConfirm(true);
  nodes(presetBox()).find((x) => x.dataset?.param === 'repo').value = ' mtsmfm/iwato ';
  find(presetBox(), '入れる').click(); await flush(); await flush();
  assert.deepEqual(JSON.parse(pol.requests.find((r) => r.path === '/api/sandboxes/api/presets/apply').body), {id: 'user:mirror', params: {repo: 'mtsmfm/iwato'}});
  find(presetBox(), '外す').click(); await flush(); await flush();
  assert.deepEqual(JSON.parse(pol.requests.find((r) => r.path === '/api/sandboxes/api/presets/remove').body), 'packages');
  assert.match(texts(policyDialog(pol)), /allow_x_443 は残しました/);
  find(policyDialog(pol), '閉じる').click(); assert.equal(policyDialog(pol), undefined);
  ok('the presets dialog puts a preset in with its parameters and takes one out, naming the rules it left');
  const staleEg = await environment({fake: false}); staleEg.setConfirm(true); staleEg.setProposalHandler((path) => path.endsWith('/approve') ? response({error: 'この依頼は決定済みです'}, 409) : response(proposalItem)); await readPolicy(staleEg);
  await approveFirst(staleEg);
  assert.equal(mutations(staleEg).length, 1); assert.equal(staleEg.policy().children[0].children[2].hidden, false); assert.match(staleEg.policy().children[0].children[2].textContent, /決定済み/);
  await staleEg.tickPoll(); assert.match(staleEg.policy().children[0].children[2].textContent, /決定済み/, 'the error stays across refreshes'); assert.equal(mutations(staleEg).length, 1, 'nothing is resent');
  ok('a refused decision shows the server\'s reason, keeps it across refreshes and is not resent');
  const pendingRead = deferred(); const guarded = await environment({fake: false}); guarded.setProposalHandler(() => pendingRead.promise);
  const guardedBefore = proposalReads(guarded).length; policyRefresh(guarded).click(); policyRefresh(guarded).click(); await guarded.tickPoll(); assert.equal(proposalReads(guarded).length, guardedBefore + 1);
  pendingRead.resolve(response(proposalItem)); await flush(); assert.equal(pendingItems(guarded).length, 1);
  ok('concurrent proposal reads coalesce');
  const mutationWait = deferred(); const busy = await environment({fake: false}); busy.setConfirm(true); busy.setProposalHandler((path) => path.endsWith('/reject') ? mutationWait.promise : /\/preview$/.test(path) ? response({yaml: 'x: 1\n'}) : response(proposalItem)); await readPolicy(busy); await runTimers(busy);
  find(review(busy), '却下').click(); await flush(); const busyReads = proposalReads(busy).length;
  assert.equal(find(review(busy), '却下').disabled, true); find(review(busy), '却下').click(); policyRefresh(busy).click(); await busy.tickPoll();
  assert.equal(proposalReads(busy).length, busyReads, 'no reads while a decision is in flight'); assert.equal(mutations(busy).length, 1);
  mutationWait.resolve(response({ok: true})); await flush(); assert(proposalReads(busy).length > busyReads);
  ok('an in-flight decision blocks repeated decisions and polling reads until it completes');
  {
    // An approval leaves the list at once and holds nothing back: the next
    // one goes while it is under way, once its own preview answered.
    const wait = deferred(); const second = {...proposal, id: 'b'.repeat(32), digest: 'e'.repeat(64), endpoints: [{...proposal.endpoints[0], host: 'pypi.org'}]};
    const going = await environment({fake: false}); going.setConfirm(true);
    going.setProposalHandler((path) => path.endsWith('/approve') ? wait.promise : /\/preview$/.test(path) ? response({yaml: 'x: 1\n'}) : response({...proposalItem, pending: [proposal, second]})); await readPolicy(going);
    await approveFirst(going);
    assert.equal(pendingItems(going).length, 1, 'the approved one left the list');
    assert.equal(find(review(going), '承認').disabled, true, 'not before the next one\'s preview: a double tap does not approve it');
    await going.tickPoll(); await runTimers(going);
    assert.equal(pendingItems(going).length, 1, 'a read does not bring it back while it is sent');
    assert.equal(find(review(going), '承認').disabled, false, 'the next one can go while the first is under way');
    find(review(going), '承認').click(); await flush();
    assert.equal(mutations(going).length, 2); assert.equal(JSON.parse(mutations(going)[1].body).requestId, 'b'.repeat(32));
    wait.resolve(response({ok: true})); await flush();
    ok('an approval leaves the list at once and the next one can go while it is sent');
  }
  {
    // The line and the badges leave out what this page sent for approval,
    // while it is sent and until OpenShell stops listing it as waiting.
    const waits = [deferred(), deferred()]; let sent = 0; const second = {...proposal, id: 'b'.repeat(32), digest: 'e'.repeat(64), endpoints: [{...proposal.endpoints[0], host: 'pypi.org'}]};
    const env = await environment({fake: false, status: 'running'}); env.setConfirm(true);
    env.setProposalHandler((path) => path.endsWith('/approve') ? waits[sent++].promise : /\/preview$/.test(path) ? response({yaml: 'x: 1\n'}) : response({...proposalItem, pending: [proposal, second]})); await readPolicy(env);
    env.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'running', detail: '', pending: [proposal, second]}]}));
    const bar = env.card().children.find((n) => n.className === 'proposal-bar'); const badge = () => env.card().children[2].children[0].children[1].children[0];
    assert.equal(bar.hidden, false); assert.match(bar.children[0].textContent, /^提案 2 件: github\.com:443 /);
    await approveFirst(env);
    assert.match(bar.children[0].textContent, /^提案 1 件: pypi\.org:443 /, 'the line names the one not sent'); assert.equal(bar.children[1].disabled, false); assert.equal(badge().textContent, '1'); assert.equal(env.document.title, '(1) Iwato');
    waits[0].resolve(response({ok: true})); await flush(); await env.tickPoll(); await runTimers(env);
    assert.match(bar.children[0].textContent, /^提案 1 件: pypi\.org:443 /, 'still listed as waiting after the answer, it stays out');
    find(review(env), '承認').click(); await flush();
    assert.equal(bar.hidden, true, 'every waiting one sent: no line'); assert.equal(badge().hidden, true); assert.equal(env.document.title, 'Iwato');
    waits[1].resolve(response({ok: true})); await flush(); await env.tickPoll();
    assert.equal(bar.hidden, true); assert.equal(badge().hidden, true); assert.match(texts(pendingSec(env)), /^承認待ち \(0\)\n/);
    env.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'running', detail: '', pending: []}]})); await env.tickPoll();
    env.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'running', detail: '', pending: [second]}]})); await env.tickPoll();
    assert.equal(bar.hidden, false, 'once OpenShell stopped listing it, it counts again'); assert.equal(badge().textContent, '1');
    ok('the line, the badge and the title leave out the proposals sent for approval until OpenShell has decided them');
  }
  {
    // A batch's starting choices are the opened proposal's.
    const box = {window: {}, navigator: {languages: ['ja']}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(approveSource, box); const {defaults} = box.window.IwatoApprove;
    const plain = (x) => JSON.parse(JSON.stringify(x));
    const l4 = defaults({endpoints: [{host: 'x.example', ports: [443], protocol: '', rules: []}]});
    assert.deepEqual(plain([l4.scope, l4.methods, l4.l4]), [{rules: [{method: 'GET', path: '/**'}, {method: 'HEAD', path: '/**'}]}, ['GET', 'HEAD'], []]);
    const ssh = defaults({endpoints: [{host: 'x.example', ports: [22], protocol: '', rules: []}]});
    assert.deepEqual(plain([ssh.scope, ssh.methods, ssh.l4]), [{}, [], ['x.example:22']]);
    ok('a batch approves with what the opened proposal starts with: L4 drafts narrowed to GET and HEAD');
  }
  const hidden = await environment({fake: false}); assert.equal(hidden.intervals[0].ms, 10000); const visibleRequests = hidden.requests.length; hidden.document.hidden = true; await hidden.tickPoll(); policyRefresh(hidden).click(); await flush(); assert.equal(hidden.requests.length, visibleRequests); hidden.document.hidden = false; hidden.document.listeners.visibilitychange(); await flush(); assert(hidden.requests.length > visibleRequests); assert.equal(mutations(hidden).length, 0);
  ok('10-second polling and manual status reads pause while hidden; visibility recovery remains read-only');
  const errors = await environment({fake: false}); errors.setProposalHandler(() => response({error: '<script>bad status</script>'}, 503)); await readPolicy(errors); const errorNode = errors.policy().children[0].children[2];
  assert(errorNode.textContent.includes('<script>')); const writes = errorNode.textWrites; await errors.tickPoll(); await errors.tickPoll(); assert.equal(errorNode.textWrites, writes); assert.equal(mutations(errors).length, 0);
  ok('repeated status failures remain literal text and are not re-announced');
  const authLost = await environment({fake: false}); authLost.setProposalHandler(() => response({error: 'expired session'}, 401)); policyRefresh(authLost).click(); await flush(); assert.equal(policyRefresh(authLost).disabled, true); assert.equal(authLost.els['server-state'].dataset.state, 'error');
  ok('session invalidation disables owner actions');
  const lateRead = deferred(); const gone = await environment({fake: false}); gone.setProposalHandler(() => lateRead.promise); policyRefresh(gone).click(); const goneRoot = gone.policy(); gone.win.listeners.pagehide(); lateRead.resolve(response(proposalItem)); await flush(); assert.equal(goneRoot.children[1].children[1].children.length, 0);
  ok('a late status response after page disposal shows nothing to approve');
  const listWait = deferred(); const listGuard = await environment(); const readsBefore = listGuard.requests.filter(r => r.path === '/api/sandboxes').length; listGuard.setSandboxHandler(() => listWait.promise); listGuard.els['refresh-button'].click(); await listGuard.tickPoll(); await listGuard.tickPoll(); assert.equal(listGuard.requests.filter(r => r.path === '/api/sandboxes').length, readsBefore + 1); listWait.resolve(response({fake: true, sandboxes: [{...listGuard.sandbox}]})); await flush();
  ok('sandbox refresh guard prevents overlapping global refreshes');
  const retry = await environment(); assert.equal(retry.els['refresh-button'].hidden, true, 'no retry button while the list loads fine');
  retry.setSandboxHandler(() => response({error: 'down'}, 500)); await retry.tickPoll(); assert.equal(retry.els['refresh-button'].hidden, false);
  retry.setSandboxHandler(() => response({fake: true, sandboxes: [{...retry.sandbox}]})); retry.els['refresh-button'].click(); await flush(); assert.equal(retry.els['refresh-button'].hidden, true);
  ok('the retry button appears only after the list or session fails');

  const login = await environment({token: false, unauthorized: true}); assert.equal(login.els['login-panel'].hidden, false);
  login.setUnauthorized(false); login.els['login-input'].value = '  https://pc.example.ts.net/#token=' + 'C'.repeat(64) + ' ';
  login.els['login-form'].listeners.submit({preventDefault() {}}); await flush();
  const manual = login.requests.filter(r => r.path === '/api/session' && r.method === 'POST');
  assert.equal(manual.length, 1); assert.equal(JSON.parse(manual[0].body).token, 'c'.repeat(64)); assert.equal(login.els['login-panel'].hidden, true); assert.equal(login.els['login-input'].value, '');
  login.els['login-input'].value = 'not a token'; login.els['login-form'].listeners.submit({preventDefault() {}}); await flush(); assert.equal(login.requests.filter(r => r.path === '/api/session' && r.method === 'POST').length, 1);
  ok('phone login accepts a pasted pairing URL and rejects malformed tokens without a request');
  const pair = await environment(); assert.equal(pair.els['pair-button'].hidden, false); pair.els['settings-panel'].hidden = false; pair.els['pair-button'].click(); await flush(); assert.equal(pair.els['settings-panel'].hidden, true, 'opening it from the settings closes them');
  const pairReq = pair.requests.find(r => r.path === '/api/pair'); assert.equal(pairReq.method, 'POST'); assert.equal(pairReq.headers['X-CSRF-Token'], 'csrf123');
  assert.match(pair.els['pair-url'].textContent, /#token=b{64}$/); assert.equal(pair.els['pair-panel'].hidden, false); assert.equal(pair.els['pair-qr'].src, 'data:image/png;base64,iVBORw0KGgo='); assert.equal(pair.els['pair-qr'].hidden, false); pair.els['pair-close'].click(); assert.equal(pair.els['pair-qr'].hidden, true); assert.equal(pair.els['pair-url'].textContent, ''); assert.equal(pair.els['pair-panel'].hidden, true);
  ok('pairing issues a link only through an authenticated CSRF POST and can be dismissed');
  const tabbed = await environment({fake: false, status: 'stopped'}); tabbed.setProposalHandler(() => response({...proposalItem, pending: [{...proposal, id: 'c'.repeat(32), source: 'auto', summary: '/usr/bin/curl → auto.example:443', endpoints: []}, ...proposalItem.pending]})); await readPolicy(tabbed);
  const [termTab, policyTab, , portsTab, viewTab] = tabbed.card().children[2].children[0].children; assert.deepEqual(tabbed.card().children[2].children[0].children.map((t) => t.textContent), ['ターミナル', 'ポリシー', 'ファイル', 'ポート', '']); assert.equal(viewTab.hidden, true);
  { const views = nodes(tabbed.card()).filter((n) => n.dataset?.view); assert.deepEqual(views.map((n) => [n.textContent, n.getAttribute('role'), n.parent.className]), [['リンク', 'menuitem', 'card-menu'], ['テキスト', 'menuitem', 'card-menu'], ['ネットワークドライブ', 'menuitem', 'card-menu'], ['リソース', 'menuitem', 'card-menu']], 'the rarer views are in the ⋯ menu');
    views[2].click(); assert.equal(tabbed.card().dataset.tab, 'files'); assert.equal(viewTab.hidden, false); assert.equal(viewTab.textContent, 'ネットワークドライブ', 'the open one shows as the current tab'); assert.equal(views[2].getAttribute('aria-current'), 'true'); assert.equal(termTab.getAttribute('aria-selected'), 'false');
    termTab.click(); assert.equal(viewTab.hidden, true); assert.equal(views[2].getAttribute('aria-current'), null);
    portsTab.click(); assert.equal(tabbed.card().dataset.tab, 'ports'); assert.equal(portsTab.getAttribute('aria-selected'), 'true'); assert.equal(viewTab.hidden, true, 'a tab of the row is not repeated as the view tab');
    termTab.click(); }
  { const bar = tabbed.card().children.find((n) => n.className === 'proposal-bar'); assert.equal(bar.hidden, false); assert.equal(bar.attributes.role, 'status'); assert.equal(bar.children[0].textContent, '提案 1 件: github.com:443 (git)');
    bar.children[2].click(); assert.equal(bar.hidden, true, 'あとで hides it'); await tabbed.tickPoll(); assert.equal(bar.hidden, true, 'until a new proposal arrives'); }
  ok('the tab row has the terminal, the policy, the editor and the ports; the other views open from the ⋯ menu; a line tells about waiting proposals');
  assert.equal(tabbed.card().dataset.tab, 'terminal'); assert.equal(termTab.getAttribute('aria-selected'), 'true');
  assert.equal(policyTab.children[0].hidden, false); assert.equal(policyTab.children[0].textContent, '1', 'OpenShell\'s automatic proposals are not counted'); assert.equal(tabbed.document.title, '(1) Iwato');
  { const navBadge = tabbed.els['sandbox-nav'].children.find((n) => n.className.includes('nav-sandbox')).children[2]; assert.equal(navBadge.className, 'tab-badge'); assert.equal(navBadge.hidden, false); assert.equal(navBadge.textContent, '1', 'the sidebar entry shows which sandbox waits'); assert.equal(navBadge.title, 'エージェントの提案が承認待ち: 1 件'); }
  assert.deepEqual(pendingItems(tabbed).map((n) => n.children[1].textContent), ['エージェントの提案 · 2 回'], 'OpenShell\'s drafts are folded under the agent\'s proposals'); assert.equal(draftsToggle(tabbed).textContent, '▸ OpenShell が自動で作った下書き (1)'); assert.equal(draftsToggle(tabbed).attributes['aria-expanded'], 'false');
  assert.match(tabbed.policy().children[0].children[1].textContent, /^ポリシーの提案が承認を待っています \(1\) · ほかに OpenShell の下書き 1 件/);
  draftsToggle(tabbed).click(); await flush();
  { const groups = nodes(pendingSec(tabbed)).filter((n) => n.className === 'review-layout'); const of = (g) => nodes(g).filter((n) => n.className === 'review-item').map((n) => n.children[1].textContent);
    assert.deepEqual(groups.map(of), [['エージェントの提案 · 2 回'], ['OpenShell の自動提案 · 2 回']], 'opened, the drafts are a list of their own'); assert.match(texts(groups[1]), /auto\.example/);
    assert.equal(groups.filter((g) => nodes(g).some((n) => n.className === 'review-detail')).length, 2, 'each list opens one'); }
  draftsToggle(tabbed).click(); await flush();
  const readsBeforeTab = proposalReads(tabbed).length; policyTab.click(); await flush(); assert.equal(tabbed.card().dataset.tab, 'policy'); assert.equal(policyTab.getAttribute('aria-selected'), 'true'); assert.equal(termTab.getAttribute('aria-selected'), 'false'); assert(proposalReads(tabbed).length > readsBeforeTab);
  assert.equal(tabbed.intervals.filter((i) => !i.cleared && i.ms !== 3000 && i.ms !== 4000 && i.ms !== 60000).length, 1, 'the policy tab follows proposals with the sandbox list (every 10 seconds) while nothing waits');
  const readsFollowing = proposalReads(tabbed).length; await tabbed.tickPoll(); assert(proposalReads(tabbed).length > readsFollowing);
  termTab.click(); assert.equal(tabbed.card().dataset.tab, 'terminal');
  tabbed.setProposalHandler(() => response({...proposalItem, pending: [{...proposal, source: 'auto'}]})); await readPolicy(tabbed); assert.equal(policyTab.children[0].hidden, true); assert.notEqual(tabbed.policy().dataset.state, 'pending-approval', 'only automatic proposals are not the waiting state'); assert.match(tabbed.policy().children[0].children[1].textContent, /^エージェントの提案はありません · OpenShell の下書き 1 件/);
  { // Hidden, the tab follows the list's pending proposals, without reading the whole policy.
    const listWith = (pending) => () => response({fake: false, sandboxes: [{name: 'api', status: 'running', detail: '', pending}]});
    const bar = tabbed.card().children.find((n) => n.className === 'proposal-bar'); let reads = proposalReads(tabbed).length;
    tabbed.setSandboxHandler(listWith([...proposalItem.pending, {...proposal, id: 'e'.repeat(32)}, {...proposal, id: 'f'.repeat(32), source: 'auto'}])); await tabbed.tickPoll();
    assert.equal(policyTab.children[0].textContent, '2'); assert.equal(tabbed.document.title, '(2) Iwato'); assert.equal(bar.hidden, false, 'a new proposal brings the line back'); assert.equal(proposalReads(tabbed).length, reads);
    // 確認 opens the proposal the line names, which the tab's last read does not have yet.
    tabbed.setProposalHandler(() => response({...proposalItem, pending: [...proposalItem.pending, {...proposal, id: 'e'.repeat(32)}]}));
    assert.match(bar.children[0].textContent, /./); bar.children[1].click(); await flush(); await flush();
    assert.equal(nodes(tabbed.card()).find((n) => n.dataset?.review && n.getAttribute?.('aria-current') === 'true')?.dataset.review, 'e'.repeat(32), '確認 opens the new proposal');
    tabbed.setProposalHandler(() => response(proposalItem)); termTab.click(); await flush(); reads = proposalReads(tabbed).length;
    tabbed.setSandboxHandler(listWith([])); await tabbed.tickPoll(); assert.equal(policyTab.children[0].hidden, true); assert.equal(tabbed.document.title, 'Iwato');
    tabbed.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'stopped', detail: ''}]})); await tabbed.tickPoll(); assert.equal(proposalReads(tabbed).length, reads, 'a stopped sandbox keeps what was read'); }
  ok('proposals live in the card\'s policy tab; its badge and the page title count the agent\'s ones waiting for the owner');
  const side = await environment({fake: false, status: 'running'}); side.sockets.at(-1).open(); const tab = (name) => nodes(side.card()).find((t) => t.dataset?.view && t.textContent.startsWith(name)); tab('リンク').click(); await flush();
  const links = side.side('links-panel'); assert.equal(links.hidden, false); assert.match(links.children[1].textContent, /見つかりません/); assert.equal(links.children[2].children.length, 0);
  assert.equal(side.card().dataset.tab, 'links', 'a panel takes the place of the terminal'); side.buttons()[6].click(); await flush(); side.sockets.at(-1).open(); assert.equal(side.card().dataset.tab, 'terminal', 'reconnecting shows the terminal'); assert.equal(links.hidden, true);
  side.terminals.at(-1).receive(Buffer.from('old https://example.com/old\r\nsee https://example.com/a javascript:alert(1)\r\nhttps://user:pw@example.com/ https://example.com/old (dup)\r\nline1\r\n<script>x</script>\r\n'));
  tab('リンク').click(); await flush(); const anchors = links.children[2].children.map(li => li.children[0]);
  assert.deepEqual(anchors.map(a => a.href), ['https://example.com/old', 'https://example.com/a']); assert.equal(anchors[0].rel, 'noopener noreferrer'); assert.equal(anchors[0].target, '_blank');
  ok('link list comes from the terminal history: newest first, unique, only http(s) without credentials, new tab without opener');
  tab('テキスト').click(); await flush(); assert.equal(links.hidden, true, 'one panel at a time'); const textPanel = side.side('text-panel'); assert.equal(textPanel.hidden, false); assert.match(textPanel.children[2].textContent, /\nline1\n<script>x<\/script>\n$/);
  ok('terminal text view shows the terminal history as literal text');
  side.buttons()[2].click(); await flush(); side.sockets.at(-1).open();
  const keys = side.keys(); const label = k => keys.find(b => b.textContent === k);
  label('Esc').click(); label('Ctrl').click(); assert.equal(label('Ctrl').getAttribute('aria-pressed'), 'true'); side.terminals.at(-1).input('c');
  const inputs = side.sockets.at(-1).sent.filter(m => m.type === 'input').map(m => m.data); assert.deepEqual(inputs, ['\x1b', '\x03']); assert.equal(label('Ctrl').getAttribute('aria-pressed'), 'false');
  ok('phone key bar sends escape sequences and applies Ctrl to the next key only');
  label('↑').click(); side.terminals.at(-1).modes = { appCursor: true }; label('↑').click(); label('Tab').click();
  assert.deepEqual(side.sockets.at(-1).sent.filter(m => m.type === 'input').map(m => m.data).slice(2), ['\x1b[A', '\x1bOA', '\t']);
  ok('phone key bar arrows follow the application cursor mode (less, vim)');
  const pasteTerm = side.terminals.at(-1);
  const findClass = (node, name) => node.className?.split?.(' ').includes(name) ? node : (node.children || []).map(c => findClass(c, name)).find(Boolean);
  const copiedBefore = side.copied.length; pasteTerm.options.onClipboard('unasked'); await flush(); assert.equal(side.copied.length, copiedBefore, 'OSC 52 without the owner\'s input writes nothing');
  findClass(side.card(), 'terminal-host').listeners.keyup(); pasteTerm.options.onClipboard('日本語 copy'); await flush(); assert.deepEqual(side.copied.slice(copiedBefore), ['日本語 copy']);
  label('貼付').click(); await flush(); const pasteBox = findClass(side.card(), 'paste-box'); assert(pasteBox && !pasteBox.hidden, 'paste box shown when the clipboard cannot be read');
  pasteBox.children[0].value = 'a\nb'; pasteBox.children[1].children[0].click(); assert.equal(side.sockets.at(-1).sent.filter(m => m.type === 'input').at(-1).data, 'a\rb'); assert.equal(pasteBox.hidden, true);
  ok('OSC 52 copies only right after the owner\'s input; the paste key falls back to a manual paste box');
  { const lastInputs = (n) => side.sockets.at(-1).sent.filter(m => m.type === 'input').slice(-n).map(m => m.data);
    const uploads = () => side.requests.filter(r => r.path.endsWith('/paste-image'));
    const errorText = () => findClass(side.card(), 'card-message-text').textContent;
    const png = {type: 'image/png', size: 2048, name: 'shot.png'};
    await pasteTerm.options.onFiles([png, {type: 'application/pdf', size: 10, name: 'a.pdf'}]); await flush();
    assert.equal(uploads().length, 1, 'only the image is uploaded'); const up = uploads()[0];
    assert.equal(up.path, '/api/sandboxes/api/paste-image'); assert.equal(up.method, 'POST'); assert.equal(up.body, png); assert.equal(up.headers['Content-Type'], 'image/png'); assert.equal(up.headers['X-CSRF-Token'], 'csrf123');
    assert.deepEqual(lastInputs(2), ['/home/dev/.cache/iwato/paste/20261010T000000Z-0123abcd.png', ' '], 'the path is pasted, then a space');
    assert.match(errorText(), /画像だけ/);
    side.setPasteHandler(() => response({path: "/sandbox/my pics/it's$(x).png"})); await pasteTerm.options.onFiles([png]); await flush();
    assert.deepEqual(lastInputs(2), ["/sandbox/my\\ pics/it\\'s\\$\\(x\\).png", ' '], 'a path with spaces or quotes is one shell word');
    side.setPasteHandler(() => response({path: 'relative\x1b[201~.png'})); const sentBefore = lastInputs(99).length; await pasteTerm.options.onFiles([png]); await flush();
    assert.equal(lastInputs(99).length, sentBefore, 'a path that is not absolute plain text is not pasted'); assert.match(errorText(), /正しくありません/);
    side.setPasteHandler(() => response({error: '画像が大きすぎます (20 MB まで)'}, 413)); await pasteTerm.options.onFiles([png]); await flush(); assert.match(errorText(), /画像を貼り付けられませんでした: 画像が大きすぎます/);
    const count = uploads().length; await pasteTerm.options.onFiles([{type: 'image/gif', size: 30 << 20, name: 'big.gif'}]); await flush();
    assert.equal(uploads().length, count, 'a too large image is not sent'); assert.match(errorText(), /大きすぎます/);
    side.setPasteHandler(null);
    const picker = keys.find(n => n.tagName === 'input'); assert.equal(picker.type, 'file'); assert.equal(picker.accept, 'image/*'); assert.equal(picker.hidden, true);
    label('画像').click(); picker.files = [png]; picker.value = 'C:\\fakepath\\shot.png'; picker.listeners.change(); await flush();
    assert.equal(uploads().length, count + 1, '画像 picks images to paste'); assert.equal(picker.value, '', 'the same image can be picked again');
    assert.deepEqual(lastInputs(2), ['/home/dev/.cache/iwato/paste/20261010T000000Z-0123abcd.png', ' ']); }
  ok('an image pasted, dropped or picked (画像) is uploaded and its path pasted as one shell word with a space; wrong types, sizes and answers show an error');
  const {wrappedLinks, safeURL} = side.win.IwatoLinks;
  const row2 = (t, wrapped = false) => { const cells = []; let x = 0; for (const ch of t) { cells.push({c: ch, x}); x += /[\u3000-\u9fff]/.test(ch) ? 2 : 1; } return {cells, wrapped}; };
  const long = 'https://example.com/aaaaaaaaaa/bbbbbbbbbb/cccccccccc?x=1';
  const found = wrappedLinks([row2('日本語 ' + long.slice(0, 23)), row2('  ' + long.slice(23, 51)), row2('  ' + long.slice(51) + ' done')], 30, 10);
  assert.equal(found.length, 1); assert.equal(found[0].url, long); assert.deepEqual(JSON.parse(JSON.stringify(found[0].start)), {x: 8, y: 10}); assert.deepEqual(JSON.parse(JSON.stringify(found[0].end)), {x: 7, y: 12});
  assert.equal(wrappedLinks([row2('see https://a.example/x.'), row2('next')], 30, 1)[0].url, 'https://a.example/x');
  assert.equal(wrappedLinks([row2('見て https://a.example/#/ds/261?tag=ほげ=A です')], 80, 1)[0].url, 'https://a.example/#/ds/261?tag=ほげ=A', 'letters beyond ASCII');
  assert.equal(wrappedLinks([row2('「https://a.example/q?x=日本」、次')], 80, 1)[0].url, 'https://a.example/q?x=日本', 'Japanese punctuation ends it');
  const urls = (t) => Array.from(side.win.IwatoLinks.findURLs(t), (m) => m.url);
  assert.deepEqual(urls('https://x.example/eval?step=1500&st=1&vs=1500|0.8 x'), ['https://x.example/eval?step=1500&st=1&vs=1500|0.8']);
  assert.deepEqual(urls('https://a.example/x、次へ'), ['https://a.example/x'], 'CJK punctuation ends it even before text');
  assert.deepEqual(urls('GET https://api.example/api/oauth/usage（anthropic-beta: oauth を付けて）'), ['https://api.example/api/oauth/usage'], 'a full-width bracket ends it');
  assert.deepEqual(urls('【https://a.example/y】と https://a.example/z［注］：次'), ['https://a.example/y', 'https://a.example/z'], 'CJK and full-width brackets and colons end it');
  assert.deepEqual(urls('(see https://a.example/a_(b))'), ['https://a.example/a_(b)']);
  assert.deepEqual(urls('see https://a.example/x. or https://a.example/y! or https://a.example/z?a=1? ok'), ['https://a.example/x', 'https://a.example/y', 'https://a.example/z?a=1']);
  assert.deepEqual(urls('see https://a.example/x? ok https://a.example/?! https://a.example/y?a https://a.example/z?='), ['https://a.example/x', 'https://a.example/', 'https://a.example/y?a', 'https://a.example/z?='], 'a ? at the end is left out, unlike in UTS #58');
  assert.deepEqual(urls('run `https://a.example/c` or `https://a.example/d?`.'), ['https://a.example/c', 'https://a.example/d'], 'a backtick ends it, unlike in UTS #58');
  assert.deepEqual(urls('│ https://a.example/y │'), ['https://a.example/y']);
  const linked = (rows, cols) => Array.from(wrappedLinks(rows, cols, 1), (l) => l.url);
  const fit = (t) => linked([row2(t)], [...t].length);
  assert.deepEqual(fit('| https://a.example/y|'), ['https://a.example/y'], 'a | at the right edge is a border');
  assert.deepEqual(fit('| https://a.example/y|z |'), ['https://a.example/y|z']);
  assert.deepEqual(linked([row2('| https://a.example/aaaaaaa |'), row2('| bbb rest                  |')], 29), ['https://a.example/aaaaaaabbb'], 'app-wrapped inside | frames');
  assert.deepEqual(linked([row2('https://x.example/eval?vs=1500|'), row2('0.8 x', true)], 31), ['https://x.example/eval?vs=1500|0.8'], 'a | where the terminal wraps is not a border');
  { // Claude Code may break a URL inside its scheme, indenting the next row.
    const cc = wrappedLinks([row2('⏺ 顔の一覧を作り直して、レポートの一番上に並べました: https:/'), row2('  /iwato-afp-2.tail9610ad.ts.net:8150/report/faces/index.html')], 61, 1);
    assert.deepEqual(JSON.parse(JSON.stringify(cc)), [{url: 'https://iwato-afp-2.tail9610ad.ts.net:8150/report/faces/index.html', start: {x: 55, y: 1}, end: {x: 61, y: 2}}]);
    const u = 'https://a.example/x';
    for (const at of [1, 4, 6, 8]) assert.deepEqual(linked([row2('see ' + u.slice(0, at)), row2('  ' + u.slice(at) + ' done')], 4 + at), [u], 'broken after ' + u.slice(0, at));
    assert.deepEqual(linked([row2('│ see https:/ │'), row2('│ /a.example/x │')], 15), [u], 'in a frame');
    assert.deepEqual(linked([row2('see watch'), row2('  https://b.example/')], 9), ['https://b.example/']);
    assert.deepEqual(linked([row2('go h'), row2('  ttp is old')], 4), [], 'not glued to unrelated text');
    assert.deepEqual(linked([row2('docs say http'), row2('  is old, https://b.example/')], 13), ['https://b.example/']); }
  { // Claude Code's tables: a cell wraps inside its column.
    const table = (...rows) => linked(rows.map((r) => row2(r)), 60);
    const afp = 'https://iwato-afp-2.tail9610ad.ts.net:8150/report/faces/index.html';
    const rows = ['│        │ https://iwato-afp-2.tail9610 │', '│ report │ ad.ts.net:8150/report/faces/ │', '│        │ index.html                   │'];
    assert.deepEqual(table(...rows), [afp], 'three rows in the last column');
    assert.deepEqual(JSON.parse(JSON.stringify(side.win.IwatoLinks.screenLines((y) => rows[y] && row2(rows[y]), 3, 60, null, new Set()))), [{start: 0, end: 3, pieces: [0, 1, 2].map((y) => [y, [{from: 11, to: y === 2 ? 20 : 38, url: afp}]])}], 'only the column\'s cells');
    assert.deepEqual(table('⏺ コードブロックの表:', '', '  │ report │ https://iwato-afp-2.tail9610 │', '  │        │ ad.ts.net:8150/report/faces/ │', '  │        │ index.html                   │', '', '> '), [afp], 'rows in a code block, indented by the message');
    assert.deepEqual(table('│ 1 │ https://a.example/iw │ 中央 │', '│   │ ato/middle           │      │'), ['https://a.example/iwato/middle'], 'a middle column');
    assert.deepEqual(table('│ 表 │ 開く https:/ │', '│    │ /a.example/x │', '│    │ /scheme      │'), ['https://a.example/x/scheme'], 'broken inside the scheme');
    assert.deepEqual(table('│ https://a.example/ │ https://b.example/ │', '│ left               │ right              │'), ['https://a.example/left', 'https://b.example/right'], 'two columns');
    assert.deepEqual(table('│ https://a.example/aaaa │ x   │', '│                        │ bbb │'), ['https://a.example/aaaa'], 'not glued to another column');
    assert.deepEqual(table('│ https://a.example/x   │ x │', '│ see more              │ y │'), ['https://a.example/x'], 'not glued when short of the edge');
    assert.deepEqual(table('│ https://a.example/xyz │ x │', '│ 、次                  │ y │'), ['https://a.example/xyz'], 'not glued to what ends a URL');
    assert.deepEqual(table('│ https://a.example/xyz │ x │', '├───────────────────────┼───┤', '│ more                  │ y │'), ['https://a.example/xyz'], 'not across a rule');
    assert.deepEqual(table('| https://a.example/ | x |', '| ascii              | y |'), ['https://a.example/ascii'], 'ASCII borders'); }
  ok('a URL wrapped inside a table column is one link; other columns, short rows and rules are not joined');
  // UTS #58's LinkDetectionTest.txt: the lines with http(s):// links, and the
  // scheme-less links given https://; emails are not detected here.
  { const differs = new Map([
      ['See http://.foo.example.com/αβγ on…', 'hosts are not validated'], ['See http://foo..example.com/αβγ on…', ''], ['See http://-foo.example-.com. on…', ''],
      ['http://john.smith@example.com', 'userinfo is linked (safeURL refuses to open it)'], ['http://john.smith@example.com/foo/bar', ''], ['http://john..smith@example.com', ''], ['http://john..smith@example.com/foo/bar', ''],
      ['Lorem ipsum ⸠https://普遍适用测试。我爱你⸡ dolor sit amet', '。 ends a URL']]);
    let checked = 0; const seen = [];
    for (const line of fs.readFileSync(require('node:path').join(__dirname, 'testdata', 'LinkDetectionTest.txt'), 'utf8').split('\n')) {
      if (!line.trim() || line.startsWith('#')) continue;
      const want = line.replace(/⸠(.*?)⸡/g, (_, u) => /^https?:\/\//.test(u) ? '⸠' + u + '⸡' : /@|^mailto:/.test(u) ? u : '⸠https://' + u + '⸡');
      const text = want.replace(/[⸠⸡]/g, '');
      if (!/https?:\/\//.test(text)) continue;
      let got = '', at = 0;
      for (const m of side.win.IwatoLinks.findURLs(text)) { got += text.slice(at, m.index) + '⸠' + m.url + '⸡'; at = m.index + m.url.length; }
      got += text.slice(at);
      checked++;
      if (differs.has(want)) { assert.notEqual(got, want, 'expected to differ: ' + want); seen.push(want); } else assert.equal(got, want);
    }
    assert.deepEqual(seen, [...differs.keys()]); assert(checked > 300, 'test lines: ' + checked); }
  ok('URLs end as UTS #58 says, except at CJK punctuation, box drawing, backticks and a trailing ?; | belongs to a URL unless it is a right border');
  { const paths = (t) => Array.from(side.win.IwatoLinks.findPaths(t), (p) => [p.path, p.line, p.col, t.slice(p.index, p.index + p.length)]);
    assert.deepEqual(paths('web/editor.js:12:3: error'), [['web/editor.js', 12, 3, 'web/editor.js:12:3']], 'line and column');
    assert.deepEqual(paths('src/Makefile:7: x and ./run, ~/.bashrc, ../up/y.'), [['src/Makefile', 7, 0, 'src/Makefile:7'], ['./run', 0, 0, './run'], ['~/.bashrc', 0, 0, '~/.bashrc'], ['../up/y', 0, 0, '../up/y']]);
    assert.deepEqual(paths('「/home/dev/work/a.go:5」を見て、web/editor.jsを開く'), [['/home/dev/work/a.go', 5, 0, '/home/dev/work/a.go:5'], ['web/editor.js', 0, 0, 'web/editor.js']], 'Japanese around a path');
    assert.deepEqual(paths('and/or 1/2 3.4/5.6 2026/10/23 TCP/IP /tmp v1.2/3 @web/a.js host:a/b.js a//b.js dir/ https://x.example/a/b.js?f=c/d.js'), [], 'no false positives');
    assert.deepEqual(paths('in ~/work/iwato/ and ./web/, not a.b/ or /tmp/'), [['~/work/iwato', 0, 0, '~/work/iwato'], ['./web', 0, 0, './web']], 'folders ending in a slash');
    assert.deepEqual(JSON.parse(JSON.stringify(side.win.IwatoLinks.pathOf(wrappedLinks([row2('see https://a.example/x and web/app.js:2')], 80, 1)[1].url))), {path: 'web/app.js', line: 2, col: 0, index: 0, length: 12});
    assert.deepEqual(Array.from(wrappedLinks([row2('see https://a.example/x and web/app.js:2'), row2('~/work/a.go')], 80, 1, false), (l) => l.url), ['https://a.example/x'], 'URLs only'); }
  ok('file paths: absolute, ~/, relative with a slash, with :LINE[:COL]; not ratios, dates, words or parts of URLs; left out on request');
  { const {hyperlinkTarget, pathOf} = side.win.IwatoLinks;
    assert.equal(pathOf(hyperlinkTarget('file:///home/dev/a%20b/%E6%97%A5%E6%9C%AC.png')).path, '/home/dev/a b/日本.png', 'spaces and non-ASCII');
    assert.equal(hyperlinkTarget('file:///'), 'file:///');
    assert.equal(pathOf(hyperlinkTarget('file:///home/dev/.gemini/brain/1-2/scratch/x.png')).path, '/home/dev/.gemini/brain/1-2/scratch/x.png');
    assert.equal(pathOf(hyperlinkTarget('file://host/home/dev/x.go')).path, '/home/dev/x.go');
    assert.equal(hyperlinkTarget('https://a.example/x.png'), 'https://a.example/x.png'); }
  ok('an OSC 8 hyperlink to a file:// URL opens as its path');
  { // Scanning only the lines with a changed row (and after scrolling up or OpMoveRows) finds what a full scan finds.
    const {screenLines, shiftLines, moveLines} = side.win.IwatoLinks;
    let seed = 7; const rand = (n) => { seed = (seed * 1103515245 + 12345) % 2147483648; return seed % n; };
    const words = ['https://a.example/', 'https:/', 'http', 'h', '/x/y', 'aaaa', 'b?q=1', ' ', '  ', '│ ', ' │', '|', '日本', '、', 'see ', '─'];
    // A table row: the screen's borders, each column filled with words.
    let xs = [];
    const tableRow = (cols) => {
      let t = '';
      for (const x of xs) {
        let cell = rand(3) ? '' : ' https://a.example/';
        if (rand(3)) while ([...cell].length < x - [...t].length) cell += words[rand(7)];
        t += [...cell].slice(0, x - [...t].length).join('').padEnd(x - [...t].length) + '│';
      }
      return row2(t);
    };
    const randomRow = (cols) => {
      if (xs.length && rand(7) < 4) return tableRow(cols);
      if (!rand(6)) return row2('');
      let t = ''; const want = cols - rand(4);
      while ([...t].length < want) t += words[rand(words.length)];
      const r = row2(t, !rand(3)); r.cells = r.cells.filter((c) => c.x < cols); return r;
    };
    const flat = (lines) => JSON.stringify(Array.from(lines, (l) => Array.from(l.pieces, ([y, list]) => [y, Array.from(list, (p) => ({...p}))])).flat());
    let joined = 0, tables = 0, scrolled = 0, movedUp = 0, movedDown = 0, movedDisjoint = 0;
    for (let screen = 0; screen < 80; screen++) {
      const cols = 8 + rand(30), n = 3 + rand(20);
      xs = [];
      if (rand(7) < 4) for (let x = rand(3); x < cols; x += 4 + rand(16)) xs.push(x);
      const rows = Array.from({length: n}, () => randomRow(cols));
      const row = (y) => rows[y];
      let lines = screenLines(row, n, cols, null, new Set());
      for (let frame = 0; frame < 30; frame++) {
        const dirty = new Set();
        const mode = rand(3);
        if (mode === 0) {
          const shift = 1 + rand(n);
          rows.splice(0, shift);
          for (let i = 0; i < shift; i++) rows.push(randomRow(cols));
          lines = shiftLines(lines, shift);
          for (let y = n - shift; y < n; y++) dirty.add(y);
          scrolled++;
        } else if (mode === 1) {
          // One or two OpMoveRows (scroll up, scroll down, partial region, or disjoint).
          const ops = 1 + (rand(3) === 0 ? 1 : 0);
          for (let op = 0; op < ops; op++) {
            const count = 1 + rand(n - 1);
            const src = rand(n - count + 1);
            let dst = rand(n - count);
            if (dst >= src) dst++;
            const delta = dst - src;
            const k = Math.min(count, Math.abs(delta));
            const vacStart = dst < src ? src + count - k : src;
            const moved = rows.slice(src, src + count);
            for (let i = 0; i < count; i++) rows[dst + i] = moved[i];
            for (let i = 0; i < k; i++) rows[vacStart + i] = row2('');
            const nextDirty = new Set();
            for (const y of dirty) {
              if (y >= src && y < src + count) nextDirty.add(y + delta);
              else if (y < dst || y >= dst + count) nextDirty.add(y);
            }
            for (let i = 0; i < k; i++) nextDirty.add(vacStart + i);
            dirty.clear();
            for (const y of nextDirty) dirty.add(y);
            lines = moveLines(lines, src, dst, count);
            // Verify moveLines preserves ascending, non-overlapping starts.
            for (let j = 1; j < lines.length; j++) assert(lines[j - 1].end <= lines[j].start, `moveLines overlap at screen ${screen} frame ${frame}`);
            if (dst < src) movedUp++; else movedDown++;
            if (Math.abs(delta) >= count) movedDisjoint++;
          }
        }
        for (let k = rand(4); k > 0; k--) { const y = rand(n); rows[y] = randomRow(cols); dirty.add(y); }
        if (!rand(5)) dirty.add(rand(n));
        lines = screenLines(row, n, cols, lines, dirty);
        const full = screenLines(row, n, cols, null, new Set());
        assert.equal(flat(lines), flat(full), `screen ${screen} frame ${frame}`);
        const gotPieces = Array.from(full, (l) => Array.from(l.pieces, ([y, list]) => Array.from(list, (p) => y + ' ' + p.url))).flat(2).sort();
        const links = wrappedLinks(rows, cols, 0, false);
        const wantPieces = Array.from(links, (l) => {
          const out = [];
          for (let y = l.start.y; y <= l.end.y; y++) out.push(y + ' ' + l.url);
          return out;
        }).flat().sort();
        assert.deepEqual(gotPieces, wantPieces, `pieces screen ${screen} frame ${frame}`);
        joined += full.filter((l) => l.end - l.start > 1 && l.pieces.length > 1).length;
        tables += links.filter((l) => l.end.y > l.start.y && l.end.x <= cols - 3).length;
      }
    }
    assert(scrolled > 400, 'scrolled frames: ' + scrolled);
    assert(movedUp > 200 && movedDown > 200 && movedDisjoint > 100, `moveLines ops: up=${movedUp} down=${movedDown} disjoint=${movedDisjoint}`);
    assert(joined > 100, 'URLs over several rows: ' + joined);
    assert(tables > 20, 'URLs over rows of a table column: ' + tables); }
  ok('screenLines rescans only the lines with a changed row (including shiftLines and moveLines) and keeps a full scan\'s result');
  assert.equal(safeURL('javascript:alert(1)'), ''); assert.equal(safeURL('https://u:p@x.example/'), ''); assert.equal(safeURL('https://x.example/a b'), '');
  ok('wrapped link detection maps wide characters and app-wrapped rows to cell ranges');
  const lk = await environment({fake: false, status: 'running'}); lk.buttons()[2].click(); await flush(); lk.sockets.at(-1).open(); const lkTerm = lk.terminals.at(-1);
  lkTerm.options.onLink('https://a.example/plain', {ctrlKey: false}); assert.equal(lk.win.opened.length, 0);
  lkTerm.options.onLink('https://a.example/ctrl', {ctrlKey: true}); assert.equal(lk.win.opened.at(-1), 'https://a.example/ctrl');
  lkTerm.options.onLink('javascript:alert(1)', {ctrlKey: true}); assert.equal(lk.win.opened.length, 1, 'only http(s)');
  ok('on a PC links open with Ctrl+click');
  const lkHost = findClass(lk.card(), 'terminal-host');
  { const before = lk.win.opened.length; const appOpens = (url) => lkTerm.options.onOpen(url);
    appOpens('https://a.example/codex'); assert.equal(lk.win.opened.length, before, 'output alone opens nothing');
    lkHost.listeners.pointerup({}); appOpens('javascript:alert(1)'); assert.equal(lk.win.opened.length, before, 'only http(s)');
    lkHost.listeners.pointerup({}); appOpens('https://a.example/codex'); assert.equal(lk.win.opened.at(-1), 'https://a.example/codex');
    appOpens('https://a.example/again'); assert.equal(lk.win.opened.length, before + 1, 'one click opens one link'); }
  ok('a link a program in dev opens (Codex on a click, BROWSER) opens in a new tab right after the owner\'s own input');
  {
  const app = await environment({fake: false, status: 'running', androidApp: true}); app.sockets.at(-1).open(); const appTerm = app.terminals.at(-1);
  assert.equal(app.swRegistrations.length, 0, 'Chrome does not eagerly register sw.js without push');
  appTerm.options.onLink('https://a.example/tap', {}); await flush();
  assert.deepEqual(JSON.parse(JSON.stringify(app.shared)), [{url: 'https://a.example/tap'}], 'the installed app on Android offers the share sheet (its links would open in an in-app browser)'); assert.equal(app.win.opened.length, 0);
  app.setShareFailure('AbortError'); appTerm.options.onLink('https://a.example/cancel', {}); await flush();
  assert.equal(app.win.opened.length, 0, 'closing the sheet opens nothing');
  app.setShareFailure('NotAllowedError'); appTerm.options.onLink('https://a.example/fail', {}); await flush();
  assert.deepEqual(app.win.opened, ['https://a.example/fail'], 'a sheet that cannot open falls back to opening the link');
  appTerm.options.onLink('javascript:alert(1)', {}); await flush(); assert.equal(app.shared.length, 3, 'unsafe links are not shared either');
  assert.equal(lk.shared.length, 0, 'a PC never shows the share sheet');
  // Chrome PWA keeps direct 1-tap navigation for Ports links (no surprise share sheet).
  app.setIngressHandler((p) => p.endsWith('/ports') ? response({provider: 'tailscale', overall: {state: 'on'}, node: {state: 'connected', dnsName: 'iwato-api.tail0000.ts.net'}, hostname: 'iwato-api', running: true, ports: [{port: 5173, addresses: ['0.0.0.0'], url: 'https://iwato-api.tail0000.ts.net:5173/'}]}) : response({}));
  nodes(app.card()).find((n) => n.className === 'card-tab' && n.textContent === 'ポート').click(); await flush();
  const chromePortLink = nodes(app.side('ports-panel')).find((n) => n.className === 'port-link');
  assert.equal(chromePortLink.click().prevented, false, 'Chrome PWA does not hijack Ports links into the share sheet');
  ok('the installed app on Android opens links through the share sheet, where the owner picks a browser');
  }
  {
  const fx = await environment({fake: false, status: 'running', androidFirefox: true}); fx.sockets.at(-1).open(); const fxTerm = fx.terminals.at(-1);
  assert.deepEqual(JSON.parse(JSON.stringify(fx.swRegistrations)), [{script: '/sw.js', opts: {scope: '/'}}], 'service worker registers on load for Firefox PWA installability');
  assert.match(fs.readFileSync(root + 'sw.js', 'utf8'), /Android[\s\S]*Firefox[\s\S]*addEventListener\(['"]fetch['"]/, 'sw.js registers a fetch listener only on Android Firefox');
  const { androidIntentURL } = fx.context.window.IwatoLinks;
  assert.equal(androidIntentURL('https://example.com/a?x=1#frag'), 'intent://example.com/a?x=1#frag#Intent;scheme=https;action=android.intent.action.VIEW;category=android.intent.category.BROWSABLE;S.browser_fallback_url=' + encodeURIComponent('https://example.com/a?x=1#frag') + ';end');
  assert.equal(androidIntentURL('http://example.com:8080/'), 'intent://example.com:8080/#Intent;scheme=http;action=android.intent.action.VIEW;category=android.intent.category.BROWSABLE;S.browser_fallback_url=' + encodeURIComponent('http://example.com:8080/') + ';end');
  const injected = androidIntentURL('https://evil.example/#Intent;package=com.evil;end');
  assert.equal(injected.lastIndexOf('#Intent;'), injected.indexOf('#Intent;scheme=https;'), 'injected #Intent; stays before the real #Intent;');
  assert.equal(androidIntentURL('javascript:alert(1)'), '');
  assert.equal(androidIntentURL('intent://example.com/#Intent;end'), '');
  assert.equal(androidIntentURL('https://user:pass@example.com/'), '');
  fxTerm.options.onLink('https://a.example/tap?q=1#sec', {}); await flush();
  assert.equal(fx.shared.length, 0, 'Firefox PWA does not use the share sheet');
  assert.equal(fx.win.opened.length, 0, 'Firefox PWA does not use window.open');
  assert.deepEqual(fx.clickedLinks, [{href: androidIntentURL('https://a.example/tap?q=1#sec'), target: '_blank', rel: 'noopener noreferrer', referrerPolicy: 'no-referrer', inBody: true}]);
  assert.equal(fx.document.body.children.length, 0, 'temporary intent anchor is removed after click');
  fxTerm.options.onLink('javascript:alert(1)', {}); await flush();
  assert.equal(fx.clickedLinks.length, 1, 'unsafe links are ignored');
  fxTerm.receive('visit https://b.example/from-panel\n');
  nodes(fx.card()).find((t) => t.dataset?.view && t.textContent.startsWith('リンク')).click(); await flush();
  const panel = fx.side('links-panel');
  assert.equal(panel.children[1].textContent, '新しい順 · タップで新しいタブに開きます');
  const panelLink = panel.children[2].children[0].children[0];
  assert.equal(panelLink.href, 'https://b.example/from-panel', 'anchor keeps clean https href');
  const ev = panelLink.click(); assert.equal(ev.prevented, true);
  assert.equal(fx.clickedLinks.at(-1).href, androidIntentURL('https://b.example/from-panel'));
  // Ports tab links also use linkAnchor on Android Firefox PWA.
  fx.setIngressHandler((p) => p.endsWith('/ports') ? response({provider: 'tailscale', overall: {state: 'on'}, node: {state: 'connected', dnsName: 'iwato-api.tail0000.ts.net'}, hostname: 'iwato-api', running: true, ports: [{port: 5173, addresses: ['0.0.0.0'], url: 'https://iwato-api.tail0000.ts.net:5173/'}]}) : response({}));
  nodes(fx.card()).find((n) => n.className === 'card-tab' && n.textContent === 'ポート').click(); await flush();
  const portLink = nodes(fx.side('ports-panel')).find((n) => n.className === 'port-link');
  assert.ok(portLink, 'ports tab renders the published URL');
  assert.equal(portLink.click().prevented, true);
  assert.equal(fx.clickedLinks.at(-1).href, androidIntentURL('https://iwato-api.tail0000.ts.net:5173/'));
  // Overlong (>4096) OAuth authorize URLs fall back to default anchor navigation rather than a dead click.
  const longAuth = 'https://mcp.example/authorize?scope=' + 'a'.repeat(5000);
  const mcpFlow = {id: 'f'.repeat(32), status: 'waiting', authorizeURL: longAuth, redirectURI: 'http://127.0.0.1/cb'};
  fx.setProviderHandler((p) => p === '/api/oauth/mcp/start' || p.startsWith('/api/oauth/mcp/flows/') ? response(mcpFlow) : p.startsWith('/api/oauth/mcp?') ? response({scopes: []}) : response({profiles: [{id: 'iwato-mcp', label: 'MCP', note: '', oauth: true, oauthFlow: 'mcp', credentials: []}], providers: []}));
  fx.els['provider-button'].click(); await flush();
  fx.els['provider-profile'].value = 'iwato-mcp'; fx.els['provider-profile'].listeners.change();
  fx.els['provider-name'].value = 'mcp-long';
  fx.els['provider-url'].value = 'https://mcp.example/mcp';
  fx.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  fx.els['provider-oauth'].children[1].listeners.submit({preventDefault() {}}); await flush();
  const authLink = nodes(fx.els['provider-oauth']).find((n) => n.tagName === 'a' && n.href === longAuth);
  assert.ok(authLink, 'long authorize link is rendered');
  assert.equal(authLink.click().prevented, false, 'overlong URL falls through to normal anchor navigation');
  ok('the installed app on Android Firefox opens links via an Android intent:// anchor in _blank');
  }
  { const before = lk.terminals.length; lk.sockets.at(-1).close(1006); await lk.tickReconnect(); lk.sockets.at(-1).open();
    assert.equal(lk.terminals.length, before, 'the terminal is kept'); assert.equal(lk.sockets.at(-1).sent[0].type, 'hello', 'and attached again with a hello'); }
  ok('reconnecting attaches the same terminal again');


  const del = await environment({fake: false, status: 'running'}); const delButton = del.buttons()[4]; assert.equal(delButton.textContent, '削除'); delButton.click();
  const delPanel = del.side('delete-panel'); assert.equal(delPanel.hidden, false); const [, , purgeLabel, delForm, delStatus] = delPanel.children; const [delInput] = delForm.children;
  delInput.value = 'wrong'; delForm.listeners.submit({preventDefault() {}}); await flush(); assert.equal(del.requests.filter(r => r.path.endsWith('/delete')).length, 0); assert.match(delStatus.textContent, /一致しません/);
  purgeLabel.children[0].checked = true; delInput.value = 'api'; delForm.listeners.submit({preventDefault() {}}); await flush();
  const delReq = del.requests.find(r => r.path === '/api/sandboxes/api/delete'); assert.deepEqual(JSON.parse(delReq.body), {confirm: 'api', purge: true}); assert.equal(delReq.headers['X-CSRF-Token'], 'csrf123');
  assert.equal(delPanel.hidden, true); assert.equal(del.card().children[0].children[1].textContent, '未作成');
  ok('sandbox deletion requires typing the name, sends purge only when chosen, and refreshes the list');
  const rec = await environment({fake: false, status: 'running'}); const recButton = rec.buttons()[7]; assert.equal(recButton.textContent, '作り直す'); assert.equal(recButton.disabled, false); recButton.click();
  const recPanel = rec.side('recreate-panel'); assert.equal(recPanel.hidden, false); const [, , kept, lost, recPull, recGpu, , , recForm, recStatus] = recPanel.children; assert.equal(recPull.hidden, true, 'no pull option for a tag that does not move'); assert.equal(recGpu.hidden, false); assert.equal(recGpu.children[1].textContent, 'GPU を使う'); assert.equal(recGpu.children[0].checked, false); recGpu.children[0].checked = true; const [recInput] = recForm.children;
  const items = box => box.children[1].children.map(li => li.textContent).join(' ');
  assert.match(items(kept), /ボリューム.*\/home\/dev/); assert.match(items(kept), /プロバイダー/); assert.match(items(kept), /ポリシーの規則/); assert.match(items(kept), /作成時の設定: イメージ・通信のプリセット/); assert.match(items(kept), /ホームの外のパスは引き継がず/); assert.match(items(lost), /ボリューム以外/); assert.match(items(lost), /承認待ちと却下した提案/);
  recInput.value = 'wrong'; recForm.listeners.submit({preventDefault() {}}); await flush(); assert.equal(rec.requests.filter(r => r.path.endsWith('/recreate')).length, 0); assert.match(recStatus.textContent, /一致しません/);
  recInput.value = 'api'; recForm.listeners.submit({preventDefault() {}}); await flush();
  const recReq = rec.requests.find(r => r.path === '/api/sandboxes/api/recreate'); assert.deepEqual(JSON.parse(recReq.body), {confirm: 'api', gpu: true}); assert.equal(recReq.headers['X-CSRF-Token'], 'csrf123');
  assert.equal(recPanel.hidden, false, 'the panel stays open to show the rules not carried over'); assert.match(recStatus.textContent, /作り直しました。.*allow_x_443 — refused <b>/);
  ok('recreating a sandbox requires typing the name, says what is kept and lost, and reports the rules not carried over');
  for (const gpu of [false, true]) {
    const rg = await environment({fake: false, status: 'running'}); rg.setSandboxHandler(() => response({fake: false, sandboxes: [{...rg.sandbox, gpu}], gpu: false})); await rg.tickPoll();
    rg.buttons()[7].click(); await flush(); const [, , , , , gpuLabel, , , gpuForm] = rg.side('recreate-panel').children;
    assert.equal(gpuLabel.hidden, !gpu); assert.equal(gpuLabel.children[0].checked, gpu);
    if (gpu) gpuLabel.children[0].checked = false;
    gpuForm.children[0].value = 'api'; gpuForm.listeners.submit({preventDefault() {}}); await flush();
    assert.deepEqual(JSON.parse(rg.requests.find(r => r.path.endsWith('/recreate')).body), gpu ? {confirm: 'api', gpu: false} : {confirm: 'api'});
  }
  ok('without a GPU, recreate shows the GPU choice only to turn it off');
  {
    const rc = await environment({fake: false, status: 'running'}); rc.setSandboxHandler(() => response({fake: false, sandboxes: [{...rc.sandbox, cpus: 4}], gpu: false, cpus: 16, memoryGiB: 32})); await rc.tickPoll();
    rc.buttons()[7].click(); await flush(); const [, , , , , , cpusRow, memoryRow, cpusForm] = rc.side('recreate-panel').children;
    const [cpusHead, cpus] = cpusRow.children; const shownCpus = () => cpusHead.children[1].textContent;
    assert.equal(cpusRow.hidden, false); assert.equal(cpus.type, 'range'); assert.equal(cpus.max, '16', 'up to the engine\'s CPUs'); assert.equal(cpus.value, '4'); assert.equal(shownCpus(), '4 / 16 コア');
    const recreates = () => rc.requests.filter(r => r.path.endsWith('/recreate')).map(r => JSON.parse(r.body));
    cpusForm.children[0].value = 'api'; cpusForm.listeners.submit({preventDefault() {}}); await flush();
    assert.deepEqual(recreates(), [{confirm: 'api'}], 'an untouched limit is not sent');
    cpus.value = '16'; cpus.listeners.input(); assert.equal(shownCpus(), '制限なし'); assert.equal(cpus.getAttribute('aria-valuetext'), '制限なし');
    cpusForm.listeners.submit({preventDefault() {}}); await flush();
    assert.deepEqual(recreates()[1], {confirm: 'api', cpus: 0}, 'all the CPUs is no limit');
    const [memoryHead, memory] = memoryRow.children;
    assert.equal(memoryRow.hidden, false); assert.equal(memory.max, '32'); assert.equal(memory.value, '32', 'a sandbox made without a limit keeps none'); assert.equal(memoryHead.children[1].textContent, '制限なし');
    memory.value = '24'; memory.listeners.input(); assert.equal(memoryHead.children[1].textContent, '24 / 32 GB');
    cpusForm.listeners.submit({preventDefault() {}}); await flush();
    assert.deepEqual(recreates()[2], {confirm: 'api', cpus: 0, memoryGiB: 24});
  }
  ok('recreate shows the CPU and memory limits on sliders up to the engine\'s, all of it being none, and sends them only when changed');
  {
    const rm = await environment({fake: false, status: 'running'}); rm.setSandboxHandler(() => response({fake: false, sandboxes: [{...rm.sandbox, memoryGiB: 16}], gpu: false, cpus: 16, memoryGiB: 15})); await rm.tickPoll();
    rm.buttons()[7].click(); await flush(); const [, , , , , , , , rmForm] = rm.side('recreate-panel').children;
    rmForm.children[0].value = 'api'; rmForm.listeners.submit({preventDefault() {}}); await flush();
    assert.deepEqual(JSON.parse(rm.requests.find(r => r.path.endsWith('/recreate')).body), {confirm: 'api'});
  }
  ok('recreate keeps a memory limit the slider cannot show (the engine\'s memory shrank) unless it is moved');
  {
  // 最新のイメージを取得してから作り直す: the pull goes first; a failed one recreates nothing.
  const rp = await environment({fake: false, status: 'running'}); let phase = 'updated'; const order = [];
  rp.setImagesHandler((path, opt) => { if (opt?.method === 'POST') { order.push('pull'); return response({ok: true}); } return response({available: true, image: 'ghcr.io/mtsmfm/iwato-sandbox:edge', moves: true, present: true, update: order.length ? {phase, message: phase === 'failed' ? 'pull <b>failed</b>' : '新しいイメージを取得しました'} : {}}); });
  rp.buttons()[7].click(); await flush();
  const rpPanel = rp.side('recreate-panel'); const [, , , , pullLabel, , , , rpForm, rpStatus] = rpPanel.children;
  assert.equal(pullLabel.hidden, false); assert.equal(pullLabel.children[1].textContent, '最新のイメージを取得してから作り直す');
  phase = 'failed'; pullLabel.children[0].checked = true; rpForm.children[0].value = 'api'; rpForm.listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(order, ['pull']); assert.equal(rp.requests.filter(r => r.path.endsWith('/recreate')).length, 0, 'a failed pull recreates nothing'); assert.match(rpStatus.textContent, /作り直していません。pull <b>failed<\/b>/);
  phase = 'updated'; rpForm.listeners.submit({preventDefault() {}}); await flush();
  const pullAt = rp.requests.findLastIndex(r => r.path === '/api/images/update'); const recAt = rp.requests.findIndex(r => r.path.endsWith('/recreate'));
  assert(pullAt >= 0 && recAt > pullAt, 'pulled before recreating'); assert.equal(rp.requests[pullAt].headers['X-CSRF-Token'], 'csrf123');
  ok('recreate can pull the latest image first, and stops when the pull fails');
  }
  const st = await environment({fake: false, status: 'running'}); const stopReqs = () => st.requests.filter(r => r.path.endsWith('/stop'));
  assert.equal(st.buttons()[1].textContent, '停止'); assert.equal(st.buttons()[1].disabled, false); st.buttons()[1].click(); await flush(); assert.equal(stopReqs().length, 0); assert.match(st.confirmations.at(-1), /起動」で再開/);
  st.setConfirm(true); st.buttons()[1].click(); st.buttons()[1].click(); await flush(); assert.equal(stopReqs().length, 1); assert.equal(stopReqs()[0].method, 'POST'); assert.equal(stopReqs()[0].headers['X-CSRF-Token'], 'csrf123');
  assert.equal(st.card().children[0].children[1].textContent, '停止中'); assert.equal(st.buttons()[1].disabled, true); assert.equal(st.buttons()[0].disabled, false);
  ok('stop asks for confirmation, sends one CSRF POST, and leaves the sandbox startable');
  const fold = await environment({fake: false}); assert.equal(fold.card().dataset.collapsed, 'true'); fold.setConfirm(true); fold.buttons()[0].click(); await flush(); assert.equal(fold.card().dataset.collapsed, 'false');
  ok('a sandbox that is not running folds to its toolbar and unfolds once started');

  const fresh = await environment({noSandboxes: true}); assert.equal(fresh.els['create-panel'].hidden, false); assert.match(fresh.els['empty-text'].textContent, /サンドボックスを作成/);
  fresh.els['create-name'].value = 'Bad ID'; fresh.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(fresh.requests.filter(r => r.path === '/api/sandboxes' && r.method === 'POST').length, 0); assert.match(fresh.els['create-status'].textContent, /英小文字/);
  fresh.els['create-name'].value = ' web '; fresh.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  const createReq = fresh.requests.find(r => r.path === '/api/sandboxes' && r.method === 'POST'); assert.deepEqual(JSON.parse(createReq.body), {name: 'web', image: '', presets: ['packages'], providers: []}); assert.equal(createReq.headers['X-CSRF-Token'], 'csrf123');
  assert.equal(fresh.els['create-panel'].hidden, true); assert.equal(fresh.els['empty-state'].hidden, true); assert.equal(fresh.card().children[0].children[0].children[1].children[0].textContent, 'web');
  assert(fresh.requests.some((r) => r.path === '/api/sandboxes/web/start' && r.method === 'POST'), 'a new sandbox starts right away'); assert(fresh.sockets.some((ws) => /\/ws\/web/.test(ws.url)), 'and its terminal connects');
  ok('first sandbox is created explicitly from the UI with name validation and CSRF');
  fresh.els['create-name'].value = 'app'; fresh.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  const shown = fresh.els['terminal-grid'].children.filter((n) => n.className.split(' ').includes('selected'));
  assert.equal(shown.length, 1); assert.equal(shown[0].children[0].children[0].children[1].children[0].textContent, 'app');
  ok('a newly created sandbox is the one shown');

  const logs = await environment({fake: false}); assert.equal(logs.els['log-button'].hidden, false); logs.els['log-panel'].hidden = true;
  logs.els['log-button'].listeners.click(); await flush();
  assert.equal(logs.els['log-panel'].hidden, false); assert.equal(logs.els['log-text'].textContent, 'WSLc のドライバを起動しています…\nbuilding iwato-sandbox');
  const follow = [...logs.timeouts.values()].find((t) => t.ms === 2000); assert(follow, 'the open log view follows the log'); follow.fn(); await flush();
  assert(logs.requests.some((r) => r.path === '/api/log?after=2')); assert.match(logs.els['log-text'].textContent, /gateway: <b>ready<\/b>$/, 'log lines stay literal text');
  logs.els['log-close'].listeners.click(); assert.equal(logs.els['log-panel'].hidden, true);
  ok('the log view shows what Iwato logs and follows it while open');

  {
  const vol = await environment({fake: false}); assert.equal(vol.els['volume-button'].hidden, false);
  let vols = [{name: 'iwato-personal-api-persist-aaaaaaaa', sandbox: 'api', path: '/sandbox/work', usedBy: 'api', createdAt: '2026-10-01T02:03:04Z'},
    {name: 'iwato-personal-old-persist-bbbbbbbb', sandbox: 'old', path: '/sandbox/<b>data</b>', createdAt: '2026-09-01T00:00:00Z'},
    {name: 'iwato-personal-old-persist-cccccccc', sandbox: 'old', path: ''}];
  const removed = [];
  vol.setVolumeHandler((path, opt) => {
    if (opt?.method === 'POST') { const name = decodeURIComponent(path.split('/')[3]); removed.push({name, csrf: opt.headers['X-CSRF-Token']}); vols = vols.filter((v) => v.name !== name); return response({ok: true}); }
    return response({volumes: vols});
  });
  vol.els['volume-button'].listeners.click(); await flush();
  assert.equal(vol.els['volume-panel'].hidden, false); assert.equal(vol.els['volume-status'].textContent, '');
  const groups = vol.els['volume-list'].children; assert.equal(groups.length, 2, 'grouped by sandbox');
  const [api, old] = groups;
  assert.equal(api.children[0].textContent, 'api'); assert.equal(api.children[0].children.length, 0, 'a configured sandbox is not marked deleted');
  assert.equal(api.children[1].children[1].textContent, '使用中: api', 'a volume in use has no remove button');
  assert.match(api.children[1].children[0].children[1].textContent, /^iwato-personal-api-persist-aaaaaaaa · .*作成$/);
  assert.equal(old.children[0].children[0].textContent, '削除済み');
  assert.equal(old.children[1].children[0].children[0].textContent, '/sandbox/<b>data</b>', 'paths stay literal text');
  assert.equal(old.children[2].children[0].children[0].textContent, 'パス不明'); assert.match(old.children[2].children[0].children[0].className, /volume-unknown/);
  vol.setConfirm(false); old.children[2].children[1].click(); await flush();
  assert.equal(removed.length, 0, 'cancel removes nothing');
  assert.match(vol.confirmations.at(-1), /iwato-personal-old-persist-cccccccc \(old パス不明\).*元に戻せません/); assert.match(vol.els['confirm-ok'].className, /button-disconnect/);
  vol.setConfirm(true); old.children[1].children[1].click(); await flush();
  assert.deepEqual(removed, [{name: 'iwato-personal-old-persist-bbbbbbbb', csrf: 'csrf123'}]);
  assert.equal(vol.els['volume-list'].children[1].children.length, 2, 'the list is read again');
  vol.setVolumeHandler((path, opt) => opt?.method === 'POST' ? response({error: 'サンドボックス old が使っています。先にサンドボックスを削除してください'}, 409) : response({volumes: vols}));
  vol.els['volume-list'].children[1].children[1].children[1].click(); await flush();
  assert.match(vol.els['volume-status'].textContent, /^削除できませんでした: サンドボックス old が使っています/);
  vol.els['volume-close'].listeners.click(); assert.equal(vol.els['volume-panel'].hidden, true);
  ok('the volume panel lists by sandbox and removes a leftover one after a warning, with CSRF');

  vol.setVolumeHandler(() => response({volumes: vols.concat([{name: 'iwato-personal-old-persist-dddddddd', sandbox: 'old', path: '/sandbox/data'}])}));
  vol.els['create-button'].listeners.click(); await flush();
  vol.els['create-name'].value = 'old'; vol.els['create-name'].listeners.input(); 
  assert.equal(vol.els['create-volumes'].textContent, '「old」の残っているデータ: ホームの外のデータ (/sandbox/data, パス不明 1 件) は引き継がれず、ボリュームに残ります。');
  vol.els['create-name'].value = 'api'; vol.els['create-name'].listeners.input();
  assert.equal(vol.els['create-volumes'].textContent, '', 'volumes in use are not leftovers');
  ok('creating under a name with leftover volumes names their paths');
  }

  const sandbox = await environment({noSandboxes: true});
  sandbox.setSandboxHandler(() => response({fake: true, sandboxes: [], cpus: 8, memoryGiB: 15})); await sandbox.tickPoll();
  const createCpus = sandbox.els['create-cpus'];
  assert.equal(sandbox.els['create-cpus-label'].hidden, false); assert.equal(createCpus.max, '8'); assert.equal(createCpus.value, '8'); assert.equal(sandbox.els['create-cpus-value'].textContent, '制限なし');
  createCpus.value = '2'; createCpus.listeners.input(); assert.equal(sandbox.els['create-cpus-value'].textContent, '2 / 8 コア');
  const createMemory = sandbox.els['create-memory'];
  assert.equal(sandbox.els['create-memory-label'].hidden, false); assert.equal(createMemory.max, '15'); assert.equal(createMemory.value, '11', 'three quarters of the engine\'s memory'); assert.equal(sandbox.els['create-memory-value'].textContent, '11 / 15 GB');
  sandbox.els['create-name'].value = 'box'; sandbox.els['create-image'].value = ' ubuntu:24.04 ';
  sandbox.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  const sandboxReq = sandbox.requests.find(r => r.path === '/api/sandboxes' && r.method === 'POST');
  assert.deepEqual(JSON.parse(sandboxReq.body), {name: 'box', image: 'ubuntu:24.04', presets: ['packages'], providers: [], cpus: 2, memoryGiB: 11});
  assert.equal(sandbox.els['create-image'].value, ''); assert.equal(createCpus.value, '8', 'the next one starts without a CPU limit'); assert.equal(sandbox.els['create-cpus-value'].textContent, '制限なし');
  createMemory.value = '15'; createMemory.listeners.input(); assert.equal(sandbox.els['create-memory-value'].textContent, '制限なし');
  sandbox.els['create-name'].value = 'box2'; sandbox.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(JSON.parse(sandbox.requests.filter(r => r.path === '/api/sandboxes' && r.method === 'POST')[1].body).memoryGiB, undefined, 'all the memory is no limit');
  assert.equal(createMemory.value, '11', 'the next one starts at the default again');
  ok('a sandbox is created with its image and limits, the memory\'s at three quarters of the engine\'s (no paths to persist: only the home does)');

  const noGpu = await environment({noSandboxes: true});
  noGpu.setSandboxHandler(() => response({fake: true, sandboxes: [], gpu: false})); await noGpu.tickPoll();
  assert.equal(noGpu.els['create-gpu-label'].hidden, true); assert.equal(noGpu.els['create-cpus-label'].hidden, true, 'no CPU count, no slider'); assert.equal(noGpu.els['create-memory-label'].hidden, true, 'no memory size, no slider'); assert.equal(noGpu.els['create-recreate-note'].hidden, true);
  noGpu.setSandboxHandler(() => response({fake: true, sandboxes: [], gpu: false, cpus: 8})); await noGpu.tickPoll();
  assert.equal(noGpu.els['create-cpus-label'].hidden, false); assert.equal(noGpu.els['create-recreate-note'].hidden, false, 'the note is about the CPU limit too');
  noGpu.els['create-gpu'].checked = true; noGpu.els['create-name'].value = 'box'; noGpu.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(JSON.parse(noGpu.requests.find(r => r.path === '/api/sandboxes' && r.method === 'POST').body).gpu, false);
  ok('the GPU choice is hidden, and not sent, where no GPU is available');

  const img = await environment({status: 'not-created'}); let imageState = {phase: 'building', current: 'dev', message: 'イメージをビルドしています (dev)…', log: 'C:\\iwato\\image-build.log'};
  img.setSandboxHandler(() => response({fake: false, sandboxes: [{...img.sandbox}], images: imageState})); await img.tickPoll();
  assert.equal(img.els['images-banner'].hidden, false); assert.match(img.els['images-text'].textContent, /dev/); assert.equal(img.buttons()[0].disabled, true); assert.equal(img.els['images-retry'].hidden, true);
  imageState = {phase: 'failed', message: 'build failed'}; await img.tickPoll(); assert.equal(img.els['images-retry'].hidden, false); assert.match(img.els['images-title'].textContent, /できませんでした/);
  imageState = {phase: 'ready'}; await img.tickPoll(); assert.equal(img.els['images-banner'].hidden, true); assert.equal(img.buttons()[0].disabled, false);
  ok('image preparation banner blocks start until ready and offers retry on failure');

  const eng = await environment({status: 'not-created'}); let engineCheck = {level: 'fail', name: 'docker', detail: 'docker_down_error', hint: 'docker_start', params: {error: 'Cannot connect <b>'}};
  eng.setSandboxHandler(() => response({fake: false, sandboxes: [{...eng.sandbox}], images: {phase: 'engine'}, engine: engineCheck})); await eng.tickPoll();
  assert.equal(eng.els['images-banner'].hidden, false); assert.equal(eng.els['images-title'].textContent, 'Docker を使えません');
  assert.equal(eng.els['images-text'].textContent, 'エンジンが動いていません: Cannot connect <b>\nColima なら `colima start`、Docker Desktop・OrbStack ならアプリを起動します。別のエンジンを使うときは `docker context use` で選びます\n使えるようになると、そのまま準備を始めます。');
  assert.equal(eng.els['images-recheck'].hidden, false); assert.equal(eng.els['images-retry'].hidden, true); assert.equal(eng.buttons()[0].disabled, true, 'no start without the engine');
  engineCheck = undefined; eng.els['images-recheck'].listeners.click(); await flush();
  assert(eng.requests.some(r => r.path === '/api/checks'), 'checks again on request');
  assert.match(eng.els['images-title'].textContent, /準備しています/); assert.equal(eng.els['images-recheck'].hidden, true);
  ok('without the engine the banner names the failed check with its hint and checks again on request');


  const leave = await environment({status: 'running'}); leave.buttons()[2].click(); await flush();
  const idle = {prevented: false, preventDefault() { this.prevented = true; }}; leave.win.listeners.beforeunload(idle); assert.equal(idle.prevented, false);
  leave.sockets.at(-1).open(); const connectedLeave = {prevented: false, preventDefault() { this.prevented = true; }}; leave.win.listeners.beforeunload(connectedLeave); assert.equal(connectedLeave.prevented, true);
  ok('closing the tab (e.g. Ctrl+W) asks for confirmation only while a terminal is connected');

  const kb = await environment({status: 'running'}); kb.buttons()[2].click(); await flush(); kb.sockets.at(-1).open();
  const kbSurface = kb.card().children[4], kbViewport = kb.win.visualViewport, shell = kb.els['app-shell'];
  assert(kbSurface.className.includes('terminal-surface'));
  kb.document.activeElement = kbSurface.children[0]; kbViewport.height = 450; kbViewport.offsetTop = 100; kbViewport.listeners.resize();
  assert.equal(shell.style.height, '450px'); assert.equal(shell.style.top, '100px'); assert(shell.className.includes('keyboard-open'));
  kbViewport.offsetTop = 40; kbViewport.listeners.scroll(); assert.equal(shell.style.top, '40px', 'follows the visible area as it pans');
  kbViewport.scale = 2; kbViewport.listeners.resize(); assert.equal(shell.style.height, '', 'pinch zoom is not a keyboard'); assert(!shell.className.includes('keyboard-open'));
  kbViewport.scale = 1; kb.document.activeElement = kb.els['refresh-button']; kbViewport.listeners.resize(); assert.equal(shell.style.height, '', 'only while typing in the terminal');
  kb.document.activeElement = kbSurface.children[0]; kbViewport.listeners.resize(); assert.equal(shell.style.height, '450px');
  kbViewport.height = 800; kbViewport.offsetTop = 0; kbViewport.listeners.resize(); assert.equal(shell.style.height, ''); assert.equal(shell.style.top, '');
  ok('the on-screen keyboard fits the page to the visible area and shows only the terminal and its keys, then restores');

  {
  // A phone: the terminal host is 640px high (40 rows of 16px) until the
  // keyboard leaves 300px for the terminal surface (12px + 7px padding).
  const rows = await environment({status: 'running'}); const surface = rows.card().children[4], host = surface.children[0], viewport = rows.win.visualViewport, shell = rows.els['app-shell'];
  Object.defineProperty(surface, 'clientHeight', {get: () => shell.style.height ? 300 : 659});
  Object.defineProperty(host, 'clientHeight', {get: () => parseFloat(host.style.height) || surface.clientHeight - 19});
  host.getBoundingClientRect = () => ({left: 0, top: 0, width: 800, height: host.clientHeight});
  rows.win.fitRows = (h) => Math.floor(h.clientHeight / 16);
  rows.buttons()[2].click(); await flush(); const socket = rows.sockets.at(-1); socket.open(); await flush();
  const term = rows.terminals.at(-1); const resizes = () => socket.sent.filter((m) => m.type === 'resize' || m.type === 'hello');
  // Sizes sent to the PTY (the same size again changes nothing there).
  const sizes = () => [...new Set(resizes().map((m) => m.cols + 'x' + m.rows))];
  assert.deepEqual(resizes(), [{type: 'hello', cols: 80, rows: 40}]);
  // Claude Code: the cursor is in the input box, above its status lines.
  term.cursorY = 33;
  rows.document.activeElement = host; viewport.height = 450; viewport.offsetTop = 100; viewport.listeners.resize(); await flush();
  assert.equal(shell.style.height, '450px');
  assert.equal(term.rows, 40, 'the keyboard keeps the rows'); assert.deepEqual(sizes(), ['80x40'], 'no resize reaches the PTY: Claude Code would redraw and leave duplicated rows in the scrollback');
  assert.equal(host.style.height, '640px');
  assert.equal(host.style.transform, 'translateY(-359px)', 'the bottom rows (input box and status lines) show above the keyboard');
  rows.win.listeners.focus(); host.listeners.pointerdown?.(); await flush();
  assert.deepEqual(sizes(), ['80x40'], 'taking the size back while the keyboard is open keeps the rows too');
  term.cursorY = 20; term.cursorMove(); await flush();
  assert.equal(host.style.transform, 'translateY(-55px)', 'a cursor higher up stays visible: its row at the bottom');
  term.cursorY = 2; term.cursorMove(); await flush();
  assert.equal(host.style.transform, '', 'a cursor near the top: the top rows');
  viewport.height = 800; viewport.offsetTop = 0; viewport.listeners.resize(); await flush();
  assert.equal(host.style.height, ''); assert.equal(host.style.transform, '');
  assert.equal(term.rows, 40); assert.deepEqual(sizes(), ['80x40'], 'closing the keyboard sends no resize either');
  term.cursorMove(); await flush(); assert.equal(host.style.transform, '', 'without the keyboard the terminal is not moved');
  rows.win.fitRows = () => 30; host.listeners.pointerdown(); await flush();
  assert.deepEqual(resizes().at(-1), {type: 'resize', cols: 80, rows: 30}, 'other size changes still resize the PTY');
  ok('the on-screen keyboard keeps the terminal rows (no duplicated rows from a Claude Code redraw) and shows the cursor above it');
  }

  {
  // A phone whose host loses 4 rows for a moment (the keyboard or the
  // browser's bars moving): the PTY keeps its rows unless the change lasts.
  const brief = await environment({status: 'running', touch: true, fullscreen: false}); brief.win.fitRows = () => 37;
  brief.buttons()[2].click(); await flush(); const socket = brief.sockets.at(-1); socket.open(); await flush();
  const sizes = () => socket.sent.filter((m) => m.type === 'resize' || m.type === 'hello').map((m) => m.cols + 'x' + m.rows);
  const relayout = async (rows) => { brief.win.fitRows = () => rows; brief.document.listeners.fullscreenchange(); await flush(); };
  const waiting = () => [...brief.timeouts.entries()].filter(([, t]) => String(t.fn).includes('sendResize'));
  const settle = () => { const [entry] = waiting(); assert(entry, 'waits for the rows to last'); brief.timeouts.delete(entry[0]); entry[1].fn(); };
  await relayout(33); await relayout(37);
  assert.deepEqual(sizes(), ['80x37'], 'fewer rows for a moment do not reach the PTY');
  assert.equal(waiting().length, 0);
  await relayout(33); settle();
  assert.deepEqual(sizes(), ['80x37', '80x33'], 'fewer rows that last do');
  await relayout(37); assert.deepEqual(sizes(), ['80x37', '80x33', '80x37'], 'more rows go at once');
  ok('a touch screen sends fewer rows only once they last (a moment of fewer rows would duplicate rows in the scrollback)');
  }

  const two = await environment({fake: false, status: 'running'});
  two.setSandboxHandler(() => response({fake: false, sandboxes: ['api', 'web'].map((id) => ({name: id, status: 'running', detail: ''}))})); await two.tickPoll();
  const twoCards = () => two.els['terminal-grid'].children.filter((n) => n.className.split(' ').includes('terminal-card')); const isSelected = (n) => n.className.split(' ').includes('selected');
  assert.equal(twoCards().length, 2); assert.deepEqual(twoCards().map(isSelected), [true, false], 'one sandbox is shown at a time');
  const navItems = () => two.els['sandbox-nav'].children.filter((n) => n.className !== 'term-tabs').map((n) => n.className === 'nav-separator' ? (n.hidden ? null : '|') : n.children[1].textContent).filter(Boolean);
  assert.deepEqual(navItems(), ['api', 'web'], 'no separator while every sandbox runs');
  two.els['sandbox-nav'].children.at(-3).click(); assert.deepEqual(twoCards().map(isSelected), [false, true], 'the sidebar switches it');
  two.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'stopped', detail: ''}, {name: 'web', status: 'running', detail: ''}]})); await two.tickPoll();
  assert.deepEqual(navItems(), ['web', '|', 'api'], 'running sandboxes first, the stopped one below a separator');
  two.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: 'running', detail: ''}]})); await two.tickPoll(); assert.deepEqual(twoCards().map(isSelected), [true], 'a removed selection falls back to the first');
  two.els['menu-button'].click(); assert(two.els.sidebar.className.includes('menu-open')); assert.equal(two.els['menu-button'].getAttribute('aria-expanded'), 'true');
  two.els['sidebar-actions'].listeners.click({target: two.els['volume-button']}); assert(!two.els.sidebar.className.includes('menu-open'), 'choosing an action closes the menu');
  ok('one sandbox at a time: the sidebar switches, a removed one falls back, and the phone menu closes after an action');
  const auto = await environment({fake: false, status: 'running'});
  auto.setSandboxHandler(() => response({fake: false, sandboxes: ['api', 'web'].map((id) => ({name: id, status: 'running', detail: ''}))})); await auto.tickPoll();
  const autoNav = (id) => auto.els['sandbox-nav'].children.find((n) => n.children[1]?.textContent === id);
  const wsOf = (socket) => socket.url.match(/\/ws\/(\w+)/)[1];
  assert.deepEqual(auto.sockets.map(wsOf), ['api'], 'the running sandbox shown at load connects');
  autoNav('web').click(); await flush(); assert.deepEqual(auto.sockets.map(wsOf), ['api', 'web'], 'showing another running one connects it');
  auto.sockets[1].close(1000); await flush(); await auto.tickPoll(); await auto.tickPoll(); assert.equal(auto.sockets.length, 2, 'a closed session is not reopened by polling');
  autoNav('api').click(); await flush(); assert.equal(auto.sockets.length, 2, 'an already connected sandbox is left as it is');
  autoNav('web').click(); await flush(); assert.equal(auto.sockets.length, 3, 'web reconnects when shown again');
  ok('showing a running sandbox connects it, once per showing');
  { const back = await environment({fake: false, status: 'running'}); const pending = () => [...back.timeouts.values()].filter((t) => t.ms > 1000 && t.ms < 31000 && t.ms !== 12000); // not the connect timeout
    const come = () => { back.document.hidden = false; back.document.listeners.visibilitychange(); back.win.listeners.focus(); back.win.listeners.online(); };
    back.sockets[0].open(); come(); await flush(); assert.equal(back.sockets.length, 1, 'a connected terminal is left as it is');
    for (let i = 0; i < 4; i++) { back.sockets.at(-1).close(1006); await back.tickReconnect(); } back.sockets.at(-1).close(1013);
    assert.equal(back.sockets.length, 5); assert(pending()[0].ms >= 16000, 'backing off');
    come(); await flush(); assert.equal(back.sockets.length, 6, 'coming back connects now, once for the burst of events'); assert.equal(pending().length, 0, 'and cancels the backoff');
    back.sockets.at(-1).close(1006); assert(pending()[0].ms < 1400, 'the next backoff starts over');
    come(); await flush(); back.sockets.at(-1).close(4500); come(); await flush(); assert.equal(back.sockets.length, 8, 'an attach that failed is tried again');
    back.sockets.at(-1).close(1000); come(); await flush(); assert.equal(back.sockets.length, 8, 'not after the process exited'); }
  ok('coming back to the page (shown, focused, online) connects the shown terminal now, but not after an exit');
  { const live = await environment({fake: false, status: 'running'}); live.sockets[0].open();
    const D = vm.runInContext('Date', live.context); const realNow = D.now; let clock = realNow.call(D); D.now = () => clock;
    const pings = () => live.sockets.at(-1).sent.filter((m) => m.type === 'ping');
    const probeTimers = () => [...live.timeouts.entries()].filter(([, t]) => t.ms === 2500);
    const hide = (ms) => { live.document.hidden = true; live.document.listeners.visibilitychange(); clock += ms; live.document.hidden = false; live.document.listeners.visibilitychange(); };
    hide(2000); await flush(); assert.equal(pings().length, 0, 'hidden briefly: no probe');
    hide(6000); await flush(); assert.equal(pings().length, 1, 'hidden for a while: a probe');
    live.win.listeners.online(); live.win.listeners.blur(); clock += 6000; live.win.listeners.focus(); hide(6000); await flush();
    assert.equal(pings().length, 1, 'one probe at a time'); assert.equal(probeTimers().length, 1);
    live.sockets[0].receive('pong'); assert.equal(probeTimers().length, 0, 'the pong ends the probe'); assert.equal(live.terminals.at(-1).received.length, 0, 'and is not drawn');
    assert.equal(live.sockets.length, 1, 'a reply keeps the socket');
    live.win.listeners.online(); await flush(); assert.equal(pings().length, 2, 'online probes');
    live.sockets[0].receive('frame'); assert.equal(probeTimers().length, 0, 'any message answers it');
    live.win.listeners.blur(); clock += 6000; live.win.listeners.focus(); await flush(); assert.equal(pings().length, 3, 'focus after a long blur probes');
    const [id, timer] = probeTimers()[0]; live.timeouts.delete(id); timer.fn(); await flush();
    assert.equal(live.sockets[0].readyState, 3, 'no answer: the socket is dropped'); assert.equal(live.sockets.length, 2, 'and the terminal attaches again at once');
    assert.equal(live.card().children[4].children[2].dataset.state, 'connecting', 'shown as reconnecting');
    live.sockets[1].open(); await flush();
    assert.equal(live.terminals[0].resumeCleared, 1, 'probe-timeout reconnect preserves the resume token (only initial connect cleared)');
    const logs = live.requests.filter((r) => r.path === '/api/page-log').map((r) => JSON.parse(r.body).events.map((e) => e.e));
    assert.equal(logs.length, 1, 'the socket opening after a timeout sends the page log'); assert.deepEqual(logs[0].slice(-4), ['probe-timeout', 'ws-close', 'ws-connect', 'ws-open']);
    live.sockets[1].close(1006); assert(live.timeouts.size && [...live.timeouts.values()].some((t) => t.ms < 1400), 'the backoff starts over');
    await live.tickReconnect(); live.sockets[2].open();
    // A server older than the ping closes with 1008: that is a reconnect, and no more probes.
    live.win.listeners.online(); live.sockets[2].close(1008); await flush(); await live.tickReconnect(); assert.equal(live.sockets.length, 4, 'an old server refusing the ping reconnects');
    live.sockets[3].open(); live.win.listeners.online(); await flush(); assert.equal(pings().length, 0, 'and is not probed again');
    live.sockets[3].close(1008); await flush(); assert.equal([...live.timeouts.values()].filter((t) => t.ms < 31000).length, 0, 'a refusal without a probe still stops');
    D.now = realNow; }
  ok('coming back after a while or online, connected terminals ping their socket and reconnect at once without an answer');

  const desk = await environment({status: 'running'}); desk.buttons()[2].click(); await flush(); desk.sockets.at(-1).open();
  assert.equal(desk.terminals.at(-1).focusCount, 1, 'a mouse/keyboard device focuses the terminal on connect');
  const phone = await environment({status: 'running', touch: true, fullscreen: false}); phone.buttons()[2].click(); await flush(); phone.sockets.at(-1).open();
  assert.equal(phone.terminals.at(-1).focusCount, undefined, 'connecting must not pop up the on-screen keyboard');
  const fullscreenItem = (env) => { let found; const walk = (n) => { if (n.textContent === '全画面' && n.className?.includes('card-menu-item')) found = n; n.children.forEach(walk); }; walk(env.card().children[2]); return found; };
  assert.equal(fullscreenItem(phone).hidden, true, 'no fullscreen where the browser cannot'); assert.equal(fullscreenItem(desk).hidden, false, 'fullscreen sits in the ⋯ menu');
  assert.equal(phone.card().children[4].children[2].hidden, true, 'being connected needs no label'); assert.equal(phone.card().children[4].children[3].hidden, true, 'nor the size');
  phone.keys().find(b => b.textContent === '⇧Tab').click(); assert.deepEqual(phone.sockets.at(-1).sent.filter(m => m.type === 'input').map(m => m.data), ['\x1b[Z']);
  ok('touch screens: no automatic terminal focus, Shift+Tab key, and no fullscreen button where unsupported');

  {
  const old = await environment({status: 'running'}); await flush();
  assert.equal(termTabsOf(old).hidden, true, 'no terminal tabs where the image has only main');
  let names = ['main', '2'];
  const multi = await environment(); multi.setTermHandler((path, opt) => {
    if (opt?.method === 'POST') { names = names.filter(n => !path.endsWith('/terminals/' + n + '/kill')); return response({ok: true}); }
    return response({terminals: names, multi: true});
  });
  multi.buttons()[0].click(); await flush();
  const termTabs = termTabsOf(multi); const tabs = () => termTabs.children; const tab = label => tabs().find(t => termName(t) === 'ターミナル ' + label);
  assert.equal(termTabs.hidden, false); assert.deepEqual(tabs().map(t => termName(t) || t.textContent), ['ターミナル 1', 'ターミナル 2', '＋']);
  assert.equal(tab('1').attributes['aria-current'], 'true');
  multi.buttons()[2].click(); await flush(); assert.match(multi.sockets.at(-1).url, /[?&]term=main(&|$)/); assert.doesNotMatch(multi.sockets.at(-1).url, /new=/);
  multi.sockets.at(-1).open();
  tab('2').children[0].click(); await flush(); assert.equal(multi.sockets.at(-2).readyState, 3, 'the other session is detached'); assert.match(multi.sockets.at(-1).url, /term=2(&|$)/); assert.doesNotMatch(multi.sockets.at(-1).url, /new=/);
  assert(multi.terminals[0].resumeCleared >= 1, 'switching terminal tabs clears the resume token');
  tabs().at(-1).click(); await flush(); const created = multi.sockets.at(-1); assert.match(created.url, /term=3&new=1$/); assert.deepEqual(tabs().map(termName), ['ターミナル 1', 'ターミナル 2', 'ターミナル 3', undefined]);
  names = ['main', '2', '3']; created.open(); created.receive('$ '); await flush(); assert.deepEqual(tabs().map(termName), ['ターミナル 1', 'ターミナル 2', 'ターミナル 3', undefined]);
  created.close(1006); await flush(); await multi.tickReconnect(); assert.doesNotMatch(multi.sockets.at(-1).url, /new=/, 'a dropped connection does not start an ended session again');
  multi.sockets.at(-1).open();
  names = ['main', '2']; multi.sockets.at(-1).close(1000); await flush();
  assert.match(multi.sockets.at(-1).url, /term=2(&|$)/, 'after exit the neighbouring session is shown'); assert.equal(tab('2').attributes['aria-current'], 'true'); assert.equal(tab('3'), undefined);
  multi.sockets.at(-1).open(); multi.setConfirm(true); tab('2').children[1].click(); await flush();
  const kill = multi.requests.find(r => r.path === '/api/sandboxes/api/terminals/2/kill'); assert.equal(kill.method, 'POST'); assert.equal(kill.headers['X-CSRF-Token'], 'csrf123');
  assert.match(multi.confirmations.at(-1), /ターミナル 2 を終了/); assert.match(multi.sockets.at(-1).url, /term=main(&|$)/); assert.deepEqual(tabs().map(termName), ['ターミナル 1', undefined]);
  assert.deepEqual([...multi.stored.entries()], [['iwato-term:api', 'main']], 'only the shown terminal is stored');
  const opened = await environment({status: 'running', search: '?term=2&sandbox=api', terms: ['main', '2']}); await flush();
  assert.match(opened.sockets.at(-1)?.url || '', /term=2(&|$)/, 'a notification click opens and attaches its terminal'); assert.equal(opened.location.search, '', 'the request leaves the URL');
  opened.swListeners.message({data: {type: 'open', search: '?term=main&sandbox=api'}}); await flush(); assert.match(opened.sockets.at(-1).url, /term=main(&|$)/, 'an open page switches when the notification is clicked');
  opened.swListeners.message({data: {type: 'open', search: '?tab=policy&sandbox=api'}}); await flush(); assert.equal(opened.card().dataset.tab, 'policy');
  const debug = await environment({status: 'running', search: '?font=fallback&term=2&sandbox=api', terms: ['main', '2']}); await flush(); assert.equal(debug.location.search, '?font=fallback', 'debug options stay in the URL');
  const unknown = await environment({status: 'running', search: '?term=2&sandbox=other'}); await flush(); assert.equal(unknown.sockets.length, 1); assert.match(unknown.sockets[0].url, /\/ws\/api\?.*term=main/, 'an unknown sandbox attaches nothing; the shown one connects its own session');
  const again = await environment({savedTerm: '3'}); again.setTermHandler(() => response({terminals: ['main', '3'], multi: true}));
  again.buttons()[0].click(); await flush(); again.buttons()[2].click(); await flush();
  assert.match(again.sockets.at(-1).url, /term=3(&|$)/, 'reopening the page shows the terminal shown last');
  ok('terminal tabs: switch attaches another session, + creates one, exit and × end it and show a neighbour');
  {
  let names = ['main', '2'], outdated = ['2'];
  const up = await environment({savedTerm: '2'}); up.setTermHandler((path, opt) => {
    return response({terminals: names, outdated, multi: true});
  });
  up.buttons()[0].click(); await flush(); up.buttons()[2].click(); await flush();
  const notice = up.card().children[7], termTabs = termTabsOf(up); const tab = label => termTabs.children.find(t => termName(t) === 'ターミナル ' + label);
  assert.equal(notice.hidden, false, 'the shown session runs an older version'); assert.match(notice.children[0].textContent, /ターミナル 2 は古いバージョン/);
  assert.equal(tab('2').children[0].children.at(-1).textContent, '更新'); assert.equal(tab('1').children[0].children.length, 1);
  const before = up.sockets.at(-1); before.open();
  notice.children[1].click(); await flush(); assert.match(up.confirmations.at(-1), /ターミナル 2 を再起動/); assert.equal(up.requests.filter(r => r.path.endsWith('/kill')).length, 0, 'declined: nothing ends');
  up.setConfirm(true); notice.children[1].click(); await flush();
  assert.equal(up.requests.filter(r => r.path.endsWith('/kill')).length, 0, 'the attach itself restarts it');
  assert.equal(before.readyState, 3); assert.match(up.sockets.at(-1).url, /term=2&new=1&restart=1$/, 'the session starts again'); assert.equal(notice.hidden, true);
  const surface = up.card().children.find(c => c.className === 'terminal-surface');
  assert.equal(surface.dataset.restarting, 'true', 'the old screen hides'); assert.equal(surface.children[1].hidden, false); assert.equal(surface.children[1].children[1].textContent, '再起動しています…');
  names = ['main', '2']; outdated = []; up.sockets.at(-1).open(); up.sockets.at(-1).receive('$ '); await flush(); assert.equal(notice.hidden, true); assert.equal(tab('2').children[0].children.length, 1);
  assert.equal(surface.dataset.restarting, 'false', 'its first output shows'); assert.equal(surface.children[1].hidden, true);
  tab('1').children[0].click(); await flush(); assert.equal(notice.hidden, true, 'an up-to-date session shows no notice');
  }
  {
  const prep = await environment({status: 'running', terms: ['main']}); let imageState = {phase: 'checking', current: 'runtime', message: 'イメージを確認しています…'};
  prep.setSandboxHandler(() => response({fake: false, sandboxes: [{...prep.sandbox}], images: imageState})); await prep.tickPoll();
  prep.setTermHandler(() => response({terminals: ['main'], outdated: ['main'], multi: true})); assert.equal(prep.card().children[7].hidden, true);
  imageState = {phase: 'ready'}; await prep.tickPoll(); await flush();
  assert.equal(prep.card().children[7].hidden, false, 'sessions are listed again once the images are ready');
  }
  ok('a session running an older version is marked, and its notice restarts it after a confirmation');
  }

  {
  // web/term.js's keydown. With a Japanese IME on, Windows reports the
  // arrows and Ctrl+letter as keyCode 229 ("Process") outside a composition.
  const sandbox = {window: {}, navigator: {platform: 'Win32'}, TextDecoder, TextEncoder};
  vm.runInNewContext(fs.readFileSync(root + 'term.js', 'utf8'), sandbox);
  const Term = sandbox.window.IwatoTerminal;
  const press = (init, {appCursor = false, composing = false} = {}) => {
    const sent = [];
    const term = Object.assign(Object.create(Term.prototype), {modes: {appCursor}, composing, typed: (text) => sent.push(text)});
    const event = {keyCode: 0, key: '', code: '', isComposing: false, shiftKey: false, altKey: false, ctrlKey: false, metaKey: false, prevented: false, preventDefault() { this.prevented = true; }, ...init};
    term.keydown(event);
    return {sent: sent.join(''), prevented: event.prevented};
  };
  const process = (code, more) => ({keyCode: 229, key: 'Process', code, ...more});
  assert.deepEqual(press({keyCode: 38, key: 'ArrowUp', code: 'ArrowUp'}), {sent: '\x1b[A', prevented: true});
  assert.deepEqual(press(process('ArrowUp')), {sent: '\x1b[A', prevented: true}, 'an arrow reported as 229 goes to the session');
  assert.deepEqual(press(process('ArrowDown')), {sent: '\x1b[B', prevented: true});
  assert.equal(press(process('ArrowUp'), {appCursor: true}).sent, '\x1bOA', 'in application cursor mode');
  assert.equal(press(process('ArrowLeft', {shiftKey: true})).sent, '\x1b[1;2D', 'with a modifier');
  assert.equal(press(process('KeyP', {ctrlKey: true})).sent, '\x10');
  assert.equal(press(process('KeyN', {ctrlKey: true})).sent, '\x0e');
  assert.deepEqual(press(process('KeyA')), {sent: '', prevented: false}, 'a letter starts a composition');
  assert.deepEqual(press(process('Enter')), {sent: '', prevented: false}, 'Enter may commit one');
  assert.deepEqual(press(process('ArrowDown', {isComposing: true})), {sent: '', prevented: false}, 'while composing the arrows choose candidates');
  assert.deepEqual(press(process('ArrowDown'), {composing: true}), {sent: '', prevented: false});
  ok('the arrows and Ctrl+letter go to the session when the IME reports them as keyCode 229');

  { // Pasting and dropping: text wins; files go to onFiles.
    const listening = () => ({listeners: {}, addEventListener(n, fn) { this.listeners[n] = fn; }});
    const pasted = [], filed = [];
    const term = Object.assign(Object.create(Term.prototype), {input: listening(), root: listening(), options: {onFiles: (f) => filed.push([...f].map(x => x.name))}, paste: (t) => pasted.push(t)});
    term.attachInput();
    const event = (init) => ({prevented: false, preventDefault() { this.prevented = true; }, ...init});
    const file = (name, type) => ({kind: 'file', getAsFile: () => ({name, type})});
    const office = event({clipboardData: {getData: (t) => t === 'text/plain' ? 'A1\tB1' : '', items: [file('cells.png', 'image/png')], files: []}});
    term.input.listeners.paste(office); assert.deepEqual(pasted, ['A1\tB1']); assert.equal(filed.length, 0, 'text and a picture of it: the text'); assert(office.prevented);
    const shot = event({clipboardData: {getData: () => '', items: [{kind: 'string'}, file('image.png', 'image/png')], files: []}});
    term.input.listeners.paste(shot); assert.deepEqual(filed, [['image.png']]); assert(shot.prevented);
    const nothing = event({clipboardData: {getData: () => '', items: [], files: []}}); term.input.listeners.paste(nothing); assert.equal(nothing.prevented, false);
    const over = event({dataTransfer: {types: ['Files'], dropEffect: 'none'}}); term.root.listeners.dragover(over); assert(over.prevented); assert.equal(over.dataTransfer.dropEffect, 'copy');
    const textDrag = event({dataTransfer: {types: ['text/plain']}}); term.root.listeners.dragover(textDrag); assert.equal(textDrag.prevented, false, 'dragged text is left to the browser');
    term.root.listeners.drop(event({dataTransfer: {types: ['Files'], items: [], files: [{name: 'a.png', type: 'image/png'}, {name: 'b.jpg', type: 'image/jpeg'}]}}));
    assert.deepEqual(filed.at(-1), ['a.png', 'b.jpg']); }
  ok('a paste with text sends the text; one with only files (a screenshot) and a drop of files give them to the page');

  // The text an IME is composing wraps like terminal output: it continues at
  // column 0 of the next row, a wide character never straddles the edge, and
  // the lines move up when they would fall below the screen.
  // Plain arrays: the ones from the vm context have another prototype.
  const flat = (lines) => [...lines].map((l) => [l.row, l.col, [...l.chars].map((c) => c.t).join('')]);
  const layout = Term.preeditLayout;
  assert.deepEqual(flat(layout('abc', 2, 0, 10, 5)), [[0, 2, 'abc']], 'fits in the row');
  assert.deepEqual(flat(layout('abcdef', 7, 1, 10, 5)), [[1, 7, 'abc'], [2, 0, 'def']], 'wraps at the edge');
  assert.deepEqual(flat(layout('あいう', 7, 0, 10, 5)), [[0, 7, 'あ'], [1, 0, 'いう']], 'a wide character wraps whole');
  assert.deepEqual(flat(layout('あ', 8, 0, 10, 5)), [[0, 8, 'あ']], 'a wide character fills the last two cells');
  assert.deepEqual(flat(layout('あ', 9, 0, 10, 5)), [[1, 0, 'あ']], 'and moves on when one cell is left');
  assert.deepEqual(flat(layout('あいうえお', 0, 0, 4, 5)), [[0, 0, 'あい'], [1, 0, 'うえ'], [2, 0, 'お']], 'many rows');
  assert.deepEqual(flat(layout('abcdef', 7, 4, 10, 5)), [[3, 7, 'abc'], [4, 0, 'def']], 'moved up from below the screen');
  assert.deepEqual(flat(layout('éx', 0, 0, 10, 5)), [[0, 0, 'éx']], 'a combining mark joins its character');
  assert.equal(JSON.stringify(layout('あa', 0, 0, 10, 5)[0].chars), '[{"t":"あ","w":2},{"t":"a","w":1}]', 'cells of a wide and a narrow character');
  assert.equal(layout('', 3, 3, 10, 5).length, 0, 'nothing to draw');
  ok('composing text wraps at the end of the row like terminal output');

  { // moveRows, shiftScreen and LIS syncRowOrder: minimal DOM moves, exact order,
    // zero DOM mutations until syncRowOrder, and hotDropped kept across blankGrid.
    const makeTerm = (rows) => {
      const children = [];
      let moves = 0;
      const cursorEl = {id: 'cursor', get nextSibling() { return children[children.indexOf(this) + 1] || null; }};
      const screen = {
        style: {},
        get firstChild() { return children[0] || null; },
        insertBefore(el, ref) {
          moves++;
          const old = children.indexOf(el);
          if (old >= 0) children.splice(old, 1);
          const at = ref ? children.indexOf(ref) : children.length;
          children.splice(at < 0 ? children.length : at, 0, el);
        },
      };
      const rowEls = Array.from({length: rows}, (_, i) => ({
        id: i,
        remove() { const idx = children.indexOf(this); if (idx >= 0) children.splice(idx, 1); },
        get nextSibling() { return children[children.indexOf(this) + 1] || null; },
      }));
      children.push(...rowEls, cursorEl);
      const grid = Array.from({length: rows}, (_, i) => ({cells: [{t: String(i), w: 1, s: 0}], cont: false}));
      const term = Object.assign(Object.create(Term.prototype), {
        cols: 1, rows, grid, rowEls, screen, cursorEl,
        dirty: new Set(), rowsReordered: false, hotDropped: false,
        screenLinks: new Map(), linkLines: null, under: new Map(),
      });
      return {term, getMoves: () => moves, resetMoves: () => { moves = 0; }, domOrder: () => children.slice(0, rows).map((e) => e.id)};
    };

    // Fixed footer on primary screen: OpScroll(1) + OpMoveRows(src=6, dst=7, count=3).
    // Only the recycled row e0 moves (1 insertBefore); body and footer rows stay attached.
    const f = makeTerm(10);
    f.term.shiftScreen(1);
    f.term.moveRows(6, 7, 3);
    assert.equal(f.getMoves(), 0, 'shiftScreen and moveRows do not mutate DOM');
    f.term.syncRowOrder();
    assert.equal(f.getMoves(), 1, 'OpScroll + fixed-footer OpMoveRows = 1 DOM move');
    assert.deepEqual(f.domOrder(), [1, 2, 3, 4, 5, 6, 0, 7, 8, 9]);

    // 1-row scroll-up, 1-row scroll-down, and opposite-direction split panes.
    const u = makeTerm(10);
    u.term.moveRows(1, 0, 9);
    u.term.syncRowOrder();
    assert.equal(u.getMoves(), 1, '1-row scroll-up = 1 DOM move');
    assert.deepEqual(u.domOrder(), [1, 2, 3, 4, 5, 6, 7, 8, 9, 0]);
    u.resetMoves();
    u.term.moveRows(0, 1, 9);
    u.term.syncRowOrder();
    assert.equal(u.getMoves(), 1, '1-row scroll-down = 1 DOM move');
    assert.deepEqual(u.domOrder(), [0, 1, 2, 3, 4, 5, 6, 7, 8, 9]);
    u.resetMoves();
    u.term.moveRows(1, 0, 4);
    u.term.moveRows(5, 6, 4);
    u.term.syncRowOrder();
    assert.equal(u.getMoves(), 2, 'two opposite-direction panes = 2 DOM moves');
    assert.deepEqual(u.domOrder(), [1, 2, 3, 4, 0, 9, 5, 6, 7, 8]);

    // Randomized multi-op permutations: exact order and provably minimal moves (n - LIS).
    const lisLen = (arr) => {
      const t = [];
      for (const x of arr) {
        let lo = 0, hi = t.length;
        while (lo < hi) { const m = (lo + hi) >> 1; if (t[m] < x) lo = m + 1; else hi = m; }
        t[lo] = x;
      }
      return t.length;
    };
    let s = 42;
    const rnd = (n) => { s = (s * 1103515245 + 12345) % 2147483648; return (s >>> 16) % n; };
    for (let trial = 0; trial < 50; trial++) {
      const n = 4 + rnd(15);
      const t = makeTerm(n);
      const ops = 1 + rnd(4);
      for (let k = 0; k < ops; k++) {
        if (rnd(4) === 0) t.term.shiftScreen(1 + rnd(n));
        else {
          const count = 1 + rnd(n - 1);
          const src = rnd(n - count + 1);
          let dst = rnd(n - count);
          if (dst >= src) dst++;
          t.term.moveRows(src, dst, count);
        }
      }
      assert.equal(t.getMoves(), 0, 'zero DOM mutations before syncRowOrder');
      const beforePos = new Map(t.domOrder().map((id, idx) => [id, idx]));
      const wantIds = t.term.rowEls.map((e) => e.id);
      const minMoves = n - lisLen(wantIds.map((id) => beforePos.get(id)));
      t.term.syncRowOrder();
      assert.deepEqual(t.domOrder(), wantIds, `trial ${trial}: DOM matches rowEls`);
      assert.equal(t.getMoves(), minMoves, `trial ${trial}: minimal DOM moves`);
    }

    // hotDropped survives blankGrid (e.g. OpScroll/OpMoveRows followed by OpResize before render).
    const h = makeTerm(5);
    h.term.hotRow = h.term.rowEls[0];
    h.term.hotGroup = 'Uhttps://a.example/';
    h.term.moveRows(1, 0, 4);
    assert.equal(h.term.hotDropped, true);
    assert.equal(h.term.hotRow, null);
    sandbox.document = {createElement: () => ({className: '', remove() {}})};
    h.term.cellW = 8;
    h.term.blankGrid();
    assert.equal(h.term.hotDropped, true, 'blankGrid keeps hotDropped so render clears stale history highlights');
    delete sandbox.document;

    // Invalid bounds throw.
    const b = makeTerm(5);
    for (const args of [[0, 1, 0], [2, 2, 2], [3, 0, 3], [0, 3, 3], [0, 1, 6]]) {
      assert.throws(() => b.term.moveRows(...args), /invalid move rows/);
    }
  }
  ok('moveRows and syncRowOrder keep minimal DOM moves (LIS), defer mutations to render, and preserve hotDropped across blankGrid');

  { // Iwato Term symbol sizing: .iw-hw toggle and .iw-sym-* classes in renderCells.
    const makeNode = () => {
      const classes = new Set();
      const node = {
        nodeType: 1, dataset: {}, style: {setProperty() {}}, children: [],
        get className() { return [...classes].join(' '); },
        set className(v) { classes.clear(); for (const c of String(v).split(/\s+/)) if (c) classes.add(c); },
        classList: {
          add(c) { classes.add(c); },
          remove(c) { classes.delete(c); },
          toggle(c, on) { if (on === undefined ? !classes.has(c) : on) classes.add(c); else classes.delete(c); },
          contains(c) { return classes.has(c); },
        },
        append(...items) { this.children.push(...items); },
        appendChild(c) { this.children.push(c); return c; },
        replaceChildren(...items) { this.children = [...items]; },
        remove() {},
        get childElementCount() { return this.children.filter((c) => typeof c !== 'string').length; },
        get lastChild() { return this.children.at(-1) ?? null; },
        get lastElementChild() { for (let i = this.children.length - 1; i >= 0; i--) if (typeof this.children[i] !== 'string') return this.children[i]; return null; },
        getBoundingClientRect() { return {width: 700, height: 15}; },
        get textContent() { return this._text ?? this.children.map((c) => typeof c === 'string' ? c : c.textContent).join(''); },
        set textContent(v) { this._text = String(v); },
      };
      return node;
    };
    const boxes = (node) => {
      const out = [];
      for (const c of node.children) {
        if (typeof c === 'string') continue;
        if (c.className.includes('iw-c')) out.push(c);
        else out.push(...boxes(c));
      }
      return out;
    };
    sandbox.document = {createElement: makeNode, createDocumentFragment: makeNode};
    try {
      // .iw-hw toggles strictly with "Iwato Term" in fontFamily, even when metrics do not change.
      const term = Object.assign(Object.create(Term.prototype), {
        root: makeNode(), screen: makeNode(), histEl: makeNode(), styles: new Map(), cols: 10,
        hist: {first: 0, next: 0, from: 0, requested: -1, segs: new Map(), gaps: 0}, urlLines: new Set(),
        options: {fontFamily: '"Iwato Emoji", "Cascadia Code", monospace', fontSize: 12, theme: {foreground: '#fff', background: '#000'}},
        placeCursor() {}, drawSelection() {},
      });
      term.measure();
      assert.equal(term.root.classList.contains('iw-hw'), false, 'fallback font leaves .iw-hw off');
      term.setFont('"Iwato Emoji", "Iwato Term", "Cascadia Code", monospace');
      assert.equal(term.root.classList.contains('iw-hw'), true, 'Iwato Term turns .iw-hw on even with unchanged metrics');
      term.setFont('"Cascadia Code", monospace');
      assert.equal(term.root.classList.contains('iw-hw'), false, 'switching back to fallback removes .iw-hw');

      const render = (cells, grid = true, hide = null) => {
        const parent = makeNode();
        term.renderCells(cells, parent, grid, hide);
        return {parent, boxes: boxes(parent), text: parent.textContent};
      };
      const cell = (t, s = 0, w = 1) => ({t, w, s});

      // ① followed by same-style space gets iw-sym-w and keeps the space in DOM textContent.
      const r1 = render([cell('①'), cell(' '), cell('A')]);
      assert.equal(r1.boxes[0].className, 'iw-c1 iw-sym-w');
      assert.equal(r1.text, '① A', 'copy/paste space is preserved in DOM');

      // ① followed by trailing plain space on grid also gets iw-sym-w.
      assert.equal(render([cell('①'), cell(' '), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-w');

      // ① followed by text, different-style space, hidden preedit space, or at right edge gets iw-sym-t.
      assert.equal(render([cell('①'), cell('A')]).boxes[0].className, 'iw-c1 iw-sym-t');
      assert.equal(render([cell('①', 1), cell(' ', 0)]).boxes[0].className, 'iw-c1 iw-sym-t');
      assert.equal(render([cell('①', 0), cell(' ', 1)]).boxes[0].className, 'iw-c1 iw-sym-t');
      assert.equal(render([cell('①', 1), cell(' ', 1)]).boxes[0].className, 'iw-c1 iw-sym-w', 'same non-zero style blank allows overflow');
      assert.equal(render([cell('①')]).boxes[0].className, 'iw-c1 iw-sym-t', 'screen right edge does not overflow');
      assert.equal(render([cell('①'), cell(' '), cell('A')], true, [1, 2]).boxes[0].className, 'iw-c1 iw-sym-t', 'preedit-hidden cell is not blank');

      // Consecutive symbols stay uniform in size even before a space (e.g. ↑↓ to navigate, ★★☆ , ①② , ⑩⑪ ).
      assert.deepEqual(render([cell('↑'), cell('↓'), cell(' ')]).boxes.map((b) => b.className), ['iw-c1 iw-sym-t', 'iw-c1 iw-sym-t']);
      assert.deepEqual(render([cell('★'), cell('★'), cell('☆'), cell(' ')]).boxes.map((b) => b.className), ['iw-c1 iw-sym-t', 'iw-c1 iw-sym-t', 'iw-c1 iw-sym-t']);
      assert.deepEqual(render([cell('①'), cell('②'), cell(' ')]).boxes.map((b) => b.className), ['iw-c1 iw-sym-t', 'iw-c1 iw-sym-t']);
      assert.deepEqual(render([cell('⑩'), cell('⑪'), cell(' ')]).boxes.map((b) => b.className), ['iw-c1 iw-sym-f', 'iw-c1 iw-sym-f']);

      // ⑩ and ※: iw-sym-f when tight, iw-sym-fw when followed by same-style space.
      assert.equal(render([cell('⑩'), cell('A')]).boxes[0].className, 'iw-c1 iw-sym-f');
      const r10 = render([cell('⑩'), cell(' '), cell('A')]);
      assert.equal(r10.boxes[0].className, 'iw-c1 iw-sym-fw');
      assert.equal(r10.text, '⑩ A');
      assert.equal(render([cell('※'), cell('A')]).boxes[0].className, 'iw-c1 iw-sym-f');
      assert.equal(render([cell('※'), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-fw');
      assert.equal(render([cell('⑩')]).boxes[0].className, 'iw-c1 iw-sym-f', 'wide symbol at right edge stays tight');

      // Styles with underline, OSC 8 link, strikethrough, or overline skip symbol scaling so lines stay flat.
      term.styles.set(2, {fg: 0, bg: 0, ul: 0, flags: 0, underline: 1, link: 0});
      term.styles.set(3, {fg: 0, bg: 0, ul: 0, flags: 0, underline: 0, link: 1});
      term.styles.set(4, {fg: 0, bg: 0, ul: 0, flags: 64, underline: 0, link: 0});
      term.styles.set(5, {fg: 0, bg: 0, ul: 0, flags: 128, underline: 0, link: 0});
      for (const s of [2, 3, 4, 5]) {
        assert.equal(render([cell('①', s), cell(' ', s)]).boxes[0].className, 'iw-c1', `lined style ${s} skips sizing`);
        assert.equal(render([cell('⑩', s), cell('A', s)]).boxes[0].className, 'iw-c1', `lined style ${s} skips wide sizing`);
      }

      // History lines (grid=false): trimmed-end symbol with default style gets wide class; styled or right-edge end stays tight.
      assert.equal(render([cell('①')], false).boxes[0].className, 'iw-c1 iw-sym-w');
      assert.equal(render([cell('⑩')], false).boxes[0].className, 'iw-c1 iw-sym-fw');
      assert.equal(render([cell('①', 1)], false).boxes[0].className, 'iw-c1 iw-sym-t');
      assert.equal(render([...Array.from({length: 9}, () => cell('a')), cell('①')], false).boxes[0].className, 'iw-c1 iw-sym-t', 'history right edge stays tight');
      assert.equal(render([...Array.from({length: 9}, () => cell('a')), cell('⑩')], false).boxes[0].className, 'iw-c1 iw-sym-f', 'history right edge wide symbol stays tight');

      // Wrapped history lines (cont=true on following segment) tighten a trailing symbol at the segment boundary.
      term.appendLine(0, false, [cell('①')]);
      const seg0 = term.hist.segs.get(0);
      assert.equal(boxes(seg0)[0].className, 'iw-c1 iw-sym-w');
      term.appendLine(1, true, [cell('A')]);
      assert.equal(boxes(seg0)[0].className, 'iw-c1 iw-sym-t', 'continuation tightens previous segment end');
      const frag = term.block([{id: 2, cont: false, cells: [cell('⑩')]}, {id: 3, cont: true, cells: [cell('B')]}]);
      assert.equal(boxes(frag.children[0].children[0])[0].className, 'iw-c1 iw-sym-f', 'block continuation tightens wide symbol end');
      // A non-trailing symbol inside a wrapped segment keeps its wide class.
      const fragMid = term.block([{id: 4, cont: false, cells: [cell('①'), cell(' '), cell('X')]}, {id: 5, cont: true, cells: [cell('Y')]}]);
      assert.equal(boxes(fragMid.children[0].children[0])[0].className, 'iw-c1 iw-sym-w');

      // Range boundaries (⑨/⑩, ⑳/⑴), other HW symbols, block elements, VS16 sequences, and 2-cell chars.
      assert.equal(render([cell('⑨'), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-w');
      assert.equal(render([cell('⑩'), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-fw');
      assert.equal(render([cell('⑳'), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-fw');
      assert.equal(render([cell('\u2474'), cell(' ')]).boxes[0].className, 'iw-c1', 'U+2474 outside range');
      assert.equal(render([cell('★'), cell(' ')]).boxes[0].className, 'iw-c1 iw-sym-w');
      assert.equal(render([cell('→'), cell('A')]).boxes[0].className, 'iw-c1 iw-sym-t');
      assert.equal(render([cell('█'), cell(' ')]).boxes[0].className, 'iw-c1 iw-blk');
      assert.equal(render([cell('★\ufe0f'), cell(' ')]).boxes[0].className, 'iw-c1');
      assert.equal(render([cell('①', 0, 2), cell('', 0, 0), cell(' ')]).boxes[0].className, 'iw-c2');
    } finally {
      delete sandbox.document;
    }
  }
  ok('Iwato Term symbol sizing toggles .iw-hw and assigns .iw-sym-* classes safely');

  { // Diff resume protocol in web/term.js: OpSession (full 64-bit token),
    // ackedSeq tracking, 7-uvarint hello trailer (normal and 0x0), pending
    // history/image reset on reconnect, OpReset fallback, and clearResume().
    const uvar = (...vals) => {
      const out = [];
      for (let v of vals) {
        if (typeof v === 'bigint') {
          while (v >= 0x80n) { out.push(Number(v & 0x7fn) | 0x80); v >>= 7n; }
          out.push(Number(v));
          continue;
        }
        while (v >= 0x80) { out.push((v % 128) | 0x80); v = Math.floor(v / 128); }
        out.push(v);
      }
      return out;
    };
    const readU64s = (bytes) => {
      const vals = [];
      let i = 0;
      while (i < bytes.length) {
        let v = 0n, shift = 0n;
        for (;;) {
          const c = bytes[i++];
          v |= BigInt(c & 0x7f) << shift;
          if (c < 0x80) break;
          shift += 7n;
        }
        vals.push(v);
      }
      return vals;
    };
    const sent = [];
    const rules = [];
    const revoked = [];
    sandbox.URL = {revokeObjectURL(u) { revoked.push(u); }};
    sandbox.window.devicePixelRatio = 2;
    sandbox.document = {
      hidden: false,
      createElement: () => ({className: '', style: {}, dataset: {}, remove() {}, replaceChildren() {}}),
    };
    const term = Object.assign(Object.create(Term.prototype), {
      options: {send: (b) => sent.push(b), theme: {}},
      cellW: 8, cellH: 16, cols: 0, rows: 0, alt: false,
      visible: false, live: true,
      styles: new Map(), links: new Map(), places: new Map(), histImg: new Map(), images: new Map(),
      asked: 0, toAsk: [], grid: [], rowEls: [], dirty: new Set(),
      hist: {first: 0, next: 0, from: 0, requested: -1, segs: new Map(), gaps: 0},
      root: {classList: {toggle() {}}},
      screen: {style: {}, insertBefore() {}},
      histEl: {replaceChildren() {}},
      styleSheet: {sheet: {cssRules: rules, deleteRule(i) { rules.splice(i, 1); }}},
      ackDue: 0, sessionToken: 0n, lastSeq: 0, ackedSeq: 0,
      schedule() {},
    });

    // Fresh hello carries 5 uvarints (no resume trailer).
    const h0 = term.hello({cols: 80, rows: 24});
    assert.equal(h0[0], 0x76);
    assert.deepEqual(readU64s(h0.subarray(1)), [1n, 80n, 24n, 1280n, 768n]);

    // Frame 1: OpReset + OpSession with a full 64-bit token (> 2^53).
    const tok1 = 0xfedcba9876543211n;
    const frame1 = new Uint8Array([0x46, ...uvar(1), 1, ...uvar(80, 24, 0, 0, 0), 23, ...uvar(tok1)]);
    term.visible = true; // drawn()=true so ack waits for render()
    term.receive(frame1);
    assert.equal(term.sessionToken, tok1);
    assert.equal(term.lastSeq, 1);
    assert.equal(term.ackedSeq, 0);
    assert.equal(term.ackDue, 1);

    // Before ack() runs, hello() sends NO resume trailer and clears ackDue so a
    // late render() cannot send a stale KindAck on the new socket.
    const hUnacked = term.hello({cols: 80, rows: 24});
    assert.deepEqual(readU64s(hUnacked.subarray(1)), [1n, 80n, 24n, 1280n, 768n]);
    assert.equal(term.ackDue, 0);
    term.ack();
    assert.equal(sent.length, 0, 'cleared ackDue sends no stale ack');

    // Receive frame 2 while hidden+live -> acks immediately, enabling resume.
    term.visible = false;
    term.receive(new Uint8Array([0x46, ...uvar(2), 23, ...uvar(tok1)]));
    assert.equal(term.lastSeq, 2);
    assert.equal(term.ackedSeq, 2);
    assert.equal(sent.length, 1);
    assert.equal(sent[0][0], 0x61); // KindAck

    // Simulate in-flight history request and partial image before reconnect.
    term.hist.requested = 50;
    term.images.set(7, {url: null, buf: new Uint8Array(10), got: 4});
    term.images.set(8, {url: 'blob:loaded', buf: null, got: 0});
    term.asked = 1;

    // Reconnect hello carries 7 uvarints with full 64-bit token and ackedSeq,
    // resets hist.requested, and queues only still-loading image 7 (not before hello).
    sent.length = 0;
    const hResume = term.hello({cols: 80, rows: 24});
    assert.deepEqual(readU64s(hResume.subarray(1)), [1n, 80n, 24n, 1280n, 768n, tok1, 2n]);
    assert.equal(term.hist.requested, -1);
    assert.equal(term.asked, 0);
    assert.deepEqual([...term.toAsk], [7]);
    assert.equal(term.images.get(7).buf, null);
    assert.equal(sent.length, 0, 'images are not requested before hello is sent');

    // 0x0 hello with resume still encodes 7 uvarints (px=0,0).
    const hZero = term.hello(null);
    assert.deepEqual(readU64s(hZero.subarray(1)), [1n, 0n, 0n, 0n, 0n, tok1, 2n]);

    // Resumed diff frame (OpSession(tok2), no OpReset) rotates token, keeps rowEls,
    // and re-requests pending image 7.
    const origRows = term.rowEls;
    const tok2 = 0x123456789abcdef1n;
    term.receive(new Uint8Array([0x46, ...uvar(3), 23, ...uvar(tok2)]));
    assert.equal(term.rowEls, origRows, 'resumed diff frame does not rebuild rowEls');
    assert.equal(term.sessionToken, tok2);
    assert.equal(term.ackedSeq, 3);
    assert(sent.some((m) => m[0] === 0x69 && readU64s(m.subarray(1))[0] === 7n), 'pending image re-requested on resumed frame');

    // OpReset fallback without OpSession clears token; with OpSession adopts new token.
    term.receive(new Uint8Array([0x46, ...uvar(1), 1, ...uvar(80, 24, 0, 0, 0)]));
    assert.equal(term.sessionToken, 0n);
    assert.deepEqual(revoked, ['blob:loaded']);
    const tok3 = 0x9999999999999999n;
    term.receive(new Uint8Array([0x46, ...uvar(1), 1, ...uvar(80, 24, 0, 0, 0), 23, ...uvar(tok3)]));
    assert.equal(term.sessionToken, tok3);
    assert.equal(term.ackedSeq, 1);

    // clearResume() forces a fresh 5-uvarint hello.
    term.clearResume();
    const hFresh = term.hello({cols: 80, rows: 24});
    assert.deepEqual(readU64s(hFresh.subarray(1)), [1n, 80n, 24n, 1280n, 768n]);
    delete sandbox.document;
    delete sandbox.URL;
  }
  ok('term.js tracks 64-bit OpSession token and ackedSeq, resumes via 7-uvarint hello, and resets in-flight requests safely');

  { // Per-frame render fast paths (empty no-op/clear, plain ASCII text node reuse,
    // URL span replacement/re-decoration, DocumentFragment batching) and maybeFetch/updateMore.
    const counts = {createElement: 0, createTextNode: 0, createFragment: 0, replaceChildren: 0, textWrites: 0, nodeValueWrites: 0, rectReads: 0, queryAll: 0, moreHidden: 0, moreText: 0};
    const resetCounts = () => { for (const k of Object.keys(counts)) counts[k] = 0; };
    class TextNode {
      constructor(v) { this.nodeType = 3; this._v = String(v); this.parentNode = null; counts.createTextNode++; }
      get nodeValue() { return this._v; }
      set nodeValue(v) { this._v = String(v); counts.nodeValueWrites++; }
      get data() { return this._v; }
      set data(v) { this._v = String(v); counts.nodeValueWrites++; }
      get textContent() { return this._v; }
      get length() { return this._v.length; }
      get isConnected() { return !!(this.parentNode && this.parentNode.isConnected); }
      remove() { if (!this.parentNode) return; const a = this.parentNode.childNodes; const i = a.indexOf(this); if (i >= 0) a.splice(i, 1); this.parentNode = null; }
      splitText(off) {
        const rest = new TextNode(this._v.slice(off));
        this._v = this._v.slice(0, off);
        if (this.parentNode) { const a = this.parentNode.childNodes; a.splice(a.indexOf(this) + 1, 0, rest); rest.parentNode = this.parentNode; }
        return rest;
      }
      replaceWith(...items) {
        const p = this.parentNode; if (!p) return;
        const a = p.childNodes; const i = a.indexOf(this); const ns = toNodes(items);
        for (const n of ns) { n.remove(); n.parentNode = p; }
        a.splice(i, 1, ...ns); this.parentNode = null;
      }
    }
    const toNodes = (items) => {
      const out = [];
      for (const it of items) {
        if (it == null) continue;
        if (typeof it === 'string') out.push(new TextNode(it));
        else if (it.nodeType === 11) { const moved = it.childNodes.splice(0); for (const c of moved) { c.parentNode = null; out.push(c); } }
        else out.push(it);
      }
      return out;
    };
    const matchSel = (el, sel) => {
      sel = sel.trim(); if (sel.startsWith(':scope > ')) sel = sel.slice(9).trim();
      if (sel.startsWith('.')) return el.classList.contains(sel.slice(1));
      if (sel === '[data-link]') return el.dataset.link !== undefined;
      return false;
    };
    class DomNode {
      constructor(tag, nodeType = 1) {
        this.tagName = tag; this.nodeType = nodeType; this.childNodes = []; this.parentNode = null;
        this.dataset = {}; this._hidden = false; this._classes = new Set(); this._root = false;
        this.style = {setProperty(k, v) { this[k] = v; }}; this.scrollTop = 0; this.scrollHeight = 384; this.clientHeight = 384; this.clientWidth = 640;
        this.sheet = {cssRules: [], insertRule(r, i) { this.cssRules.splice(i, 0, r); }, deleteRule(i) { this.cssRules.splice(i, 1); }};
        this.classList = {
          add: (...cs) => { for (const c of cs) if (c) this._classes.add(c); },
          remove: (...cs) => { for (const c of cs) this._classes.delete(c); },
          toggle: (c, on) => { const add = on === undefined ? !this._classes.has(c) : !!on; if (add) this._classes.add(c); else this._classes.delete(c); return add; },
          contains: (c) => this._classes.has(c),
        };
      }
      get hidden() { return this._hidden; }
      set hidden(v) { if (this._isMore) counts.moreHidden++; this._hidden = !!v; }
      get className() { return [...this._classes].join(' '); }
      set className(v) { this._classes.clear(); for (const c of String(v).split(/\s+/)) if (c) this._classes.add(c); }
      get isConnected() { return this._root || !!(this.parentNode && this.parentNode.isConnected); }
      get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
      get firstChild() { return this.childNodes[0] || null; }
      get lastChild() { return this.childNodes.at(-1) || null; }
      get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
      get firstElementChild() { return this.childNodes.find((c) => c.nodeType === 1) || null; }
      get lastElementChild() { for (let i = this.childNodes.length - 1; i >= 0; i--) if (this.childNodes[i].nodeType === 1) return this.childNodes[i]; return null; }
      get childElementCount() { return this.children.length; }
      get nextSibling() { if (!this.parentNode) return null; const a = this.parentNode.childNodes; return a[a.indexOf(this) + 1] || null; }
      get nextElementSibling() { if (!this.parentNode) return null; const a = this.parentNode.childNodes; for (let i = a.indexOf(this) + 1; i < a.length; i++) if (a[i].nodeType === 1) return a[i]; return null; }
      get textContent() { return this.childNodes.map((c) => c.textContent).join(''); }
      set textContent(v) {
        if (this._isMore) counts.moreText++;
        counts.textWrites++;
        for (const c of this.childNodes) c.parentNode = null;
        this.childNodes.length = 0;
        const s = String(v);
        if (s.length) { const tn = new TextNode(s); tn.parentNode = this; this.childNodes.push(tn); }
      }
      append(...items) { const ns = toNodes(items); for (const n of ns) { n.remove(); n.parentNode = this; this.childNodes.push(n); } }
      appendChild(n) { this.append(n); return n; }
      prepend(...items) { const ns = toNodes(items); for (const n of ns) { n.remove(); n.parentNode = this; } this.childNodes.unshift(...ns); }
      insertBefore(n, ref) { n.remove(); n.parentNode = this; const i = ref ? this.childNodes.indexOf(ref) : -1; if (i < 0) this.childNodes.push(n); else this.childNodes.splice(i, 0, n); return n; }
      replaceChildren(...items) {
        counts.replaceChildren++;
        for (const c of this.childNodes) c.parentNode = null;
        this.childNodes.length = 0;
        const ns = toNodes(items);
        for (const n of ns) { n.remove(); n.parentNode = this; this.childNodes.push(n); }
      }
      after(...items) { const p = this.parentNode; if (!p) return; const ns = toNodes(items); for (const n of ns) { n.remove(); n.parentNode = p; } p.childNodes.splice(p.childNodes.indexOf(this) + 1, 0, ...ns); }
      remove() { if (!this.parentNode) return; const a = this.parentNode.childNodes; const i = a.indexOf(this); if (i >= 0) a.splice(i, 1); this.parentNode = null; }
      replaceWith(...items) { const p = this.parentNode; if (!p) return; const a = p.childNodes; const i = a.indexOf(this); const ns = toNodes(items); for (const n of ns) { n.remove(); n.parentNode = p; } a.splice(i, 1, ...ns); this.parentNode = null; }
      normalize() {
        for (let i = 0; i < this.childNodes.length; i++) {
          const c = this.childNodes[i];
          if (c.nodeType === 3) {
            if (c._v === '') { c.remove(); i--; continue; }
            while (i + 1 < this.childNodes.length && this.childNodes[i + 1].nodeType === 3) { c._v += this.childNodes[i + 1]._v; this.childNodes[i + 1].remove(); }
          } else if (c.nodeType === 1) c.normalize();
        }
      }
      querySelectorAll(sel) {
        counts.queryAll++;
        const parts = sel.split(',').map((s) => s.trim());
        const direct = parts.length === 1 && parts[0].startsWith(':scope > ');
        const out = [];
        const walk = (n) => { for (const c of n.childNodes) { if (c.nodeType !== 1) continue; if (parts.some((p) => matchSel(c, p))) out.push(c); if (!direct) walk(c); } };
        walk(this);
        return out;
      }
      closest(sel) { for (let n = this; n && n.nodeType === 1; n = n.parentNode) if (matchSel(n, sel)) return n; return null; }
      setAttribute(k, v) { this[k] = v; }
      addEventListener() {}
      removeEventListener() {}
      getBoundingClientRect() { counts.rectReads++; return {left: 0, top: 0, width: 800, height: 384, bottom: 384, right: 800}; }
    }
    let loadingLabel = '読み込み中…';
    let allowFragment = true;
    const doc = {
      hidden: false,
      createElement(tag) { counts.createElement++; return new DomNode(tag, 1); },
      get createDocumentFragment() { return allowFragment ? () => { counts.createFragment++; return new DomNode('#frag', 11); } : undefined; },
      createTreeWalker(el) {
        const list = [];
        const walk = (n) => { for (const c of n.childNodes) { if (c.nodeType === 3) list.push(c); else if (c.nodeType === 1) walk(c); } };
        walk(el);
        let idx = -1;
        return {get currentNode() { return idx < 0 ? el : list[idx] || null; }, nextNode() { idx++; return idx < list.length ? list[idx] : null; }};
      },
      addEventListener() {},
      removeEventListener() {},
    };
    const sent = [];
    const ctx = vm.createContext({
      window: {devicePixelRatio: 1, addEventListener() {}, removeEventListener() {}, getSelection: () => null, IwatoI18n: {t: (k) => k === 'term.loadingHistory' ? loadingLabel : k}},
      document: doc, navigator: {platform: 'Linux'}, NodeFilter: {SHOW_TEXT: 4},
      TextDecoder, TextEncoder, requestAnimationFrame: () => 1, cancelAnimationFrame() {}, setTimeout, clearTimeout, URL, Blob,
    });
    vm.runInContext(linksSource, ctx);
    vm.runInContext(fs.readFileSync(root + 'term.js', 'utf8'), ctx);
    const host = new DomNode('div'); host._root = true;
    const term = new ctx.window.IwatoTerminal(host, {
      theme: {foreground: '#fff', background: '#000'}, fontFamily: '"Iwato Term", monospace', fontSize: 13,
      send: (b) => sent.push(b), input() {},
    });
    term.more._isMore = true;
    term.cols = 40; term.rows = 4; term.blankGrid();
    const cell = (t, s = 0, w = 1) => ({t, w, s});
    const makeRow = (text) => {
      const cells = [...text].map((ch) => cell(ch));
      while (cells.length < term.cols) cells.push(cell(' '));
      return {cells, cont: false};
    };

    // 1. Empty row fast path: no-op when already empty, clears without replaceChildren/createElement.
    resetCounts();
    term.dirty = new Set([0, 1]);
    term.render();
    assert.equal(counts.createElement, 0); assert.equal(counts.replaceChildren, 0);
    assert.equal(counts.textWrites, 0); assert.equal(counts.rectReads, 0); assert.equal(counts.queryAll, 0);
    assert.equal(counts.moreHidden, 0); assert.equal(counts.moreText, 0);

    // 2. Plain ASCII row: creates 1 text node once, then reuses it via nodeValue (zero allocations).
    term.grid[0] = makeRow('hello world');
    term.dirty = new Set([0]);
    resetCounts();
    term.render();
    const tn = term.rowEls[0].firstChild;
    assert.equal(tn.nodeType, 3); assert.equal(tn.nodeValue, 'hello world');
    assert.equal(counts.createElement, 0); assert.equal(counts.replaceChildren, 0); assert.equal(counts.createTextNode, 1);

    term.grid[0] = makeRow('spinner | 1');
    term.dirty = new Set([0]);
    resetCounts();
    term.render();
    assert.equal(term.rowEls[0].firstChild, tn, 'existing text node is reused');
    assert.equal(tn.nodeValue, 'spinner | 1');
    assert.equal(counts.createElement, 0); assert.equal(counts.createTextNode, 0);
    assert.equal(counts.replaceChildren, 0); assert.equal(counts.textWrites, 0); assert.equal(counts.nodeValueWrites, 1);

    // Same plain ASCII text again: zero mutations.
    term.dirty = new Set([0]);
    resetCounts();
    term.render();
    assert.equal(counts.nodeValueWrites, 0); assert.equal(counts.textWrites, 0); assert.equal(counts.replaceChildren, 0);

    // Clearing a non-empty row back to empty: clears via textContent='', zero replaceChildren/createElement.
    term.grid[0] = makeRow('');
    term.dirty = new Set([0]);
    resetCounts();
    term.render();
    assert.equal(term.rowEls[0].firstChild, null); assert.equal(counts.textWrites, 1); assert.equal(counts.replaceChildren, 0);

    // 3. Plain ASCII replacing styled spans and URL spans, and re-decorating URLs.
    term.styles.set(1, {fg: 0, bg: 0, ul: 0, flags: 1, underline: 0, link: 7});
    term.links.set(7, 'https://osc8.example/');
    term.grid[1] = {cells: [cell('A', 1), cell('B', 1), ...Array.from({length: 38}, () => cell(' '))], cont: false};
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].firstElementChild.className, 'iw-s1');
    term.grid[1] = makeRow('plain now');
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].firstElementChild, null); assert.equal(term.rowEls[1].textContent, 'plain now');

    term.grid[1] = makeRow('see https://a.example/x ok');
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].querySelectorAll('.iw-url').length, 1);
    // Re-rendering the same dirty URL row resets the span and re-decorates cleanly.
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].querySelectorAll('.iw-url').length, 1);
    assert.equal(term.rowEls[1].textContent, 'see https://a.example/x ok');
    // URL-only row (single Element child, nodeType 1): dirty plain ASCII re-decorates too.
    term.grid[1] = makeRow('https://only.example/');
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].firstChild.nodeType, 1);
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].querySelectorAll('.iw-url').length, 1);
    // Replacing URL row with plain text removes .iw-url cleanly.
    term.grid[1] = makeRow('clean text');
    term.dirty = new Set([1]); term.render();
    assert.equal(term.rowEls[1].firstElementChild, null); assert.equal(term.rowEls[1].textContent, 'clean text');

    // URL rows shifted/recycled via shiftScreen and moveRows leave no stale .iw-url spans.
    term.grid[0] = makeRow('https://top.example/');
    term.grid[1] = makeRow('https://mid.example/');
    term.grid[2] = makeRow('plain');
    term.dirty = new Set([0, 1, 2]); term.render();
    assert.equal(term.rowEls[0].querySelectorAll('.iw-url').length, 1);
    assert.equal(term.rowEls[1].querySelectorAll('.iw-url').length, 1);
    term.grid.splice(0, 1); term.grid.push(makeRow('recycled'));
    term.shiftScreen(1); term.render();
    assert.equal(term.rowEls[0].querySelectorAll('.iw-url').length, 1, 'shifted URL row keeps .iw-url');
    assert.equal(term.rowEls[3].querySelectorAll('.iw-url').length, 0, 'recycled row clears old .iw-url');
    assert.equal(term.rowEls[3].textContent, 'recycled');
    term.moveRows(1, 0, 2); term.render();
    assert.equal(term.rowEls[0].querySelectorAll('.iw-url').length, 0, 'moved plain row has no .iw-url');
    assert.equal(term.rowEls[2].querySelectorAll('.iw-url').length, 0, 'vacated recycled row clears old .iw-url');

    // 4. Complex styled/non-ASCII/hidden/image row batches into a DocumentFragment with identical DOM.
    term.places.set(1, {image: 9, imageW: 10, imageH: 10, x: 0, offX: 0, offY: 0, w: 1000, h: 1000, srcX: 0, srcY: 0, srcW: 10, srcH: 10, z: 0});
    const complexRow = {
      cells: [cell('L', 1), cell('H', 0), cell('█', 0), cell('①', 0), cell(' ', 0), cell('あ', 0, 2), cell('', 0, 0), ...Array.from({length: 33}, () => cell(' '))],
      cont: false,
      img: [{p: 1, y: 0}],
    };
    term.grid[2] = complexRow;
    term.under = new Map([[2, [1, 2]]]);
    term.dirty = new Set([2]);
    resetCounts();
    term.render();
    assert.equal(counts.createFragment, 1, 'complex row builds inside one DocumentFragment');
    assert.equal(counts.replaceChildren, 1, 'complex row commits once via replaceChildren(frag)');
    const describeRow = (el) => el.childNodes.map((n) => n.nodeType === 3 ? '#text:' + n.nodeValue : `${n.className}[link=${n.dataset.link || ''},blk=${n.style.cssText ? '1' : '0'}](${n.textContent})`);
    const fragDom = describeRow(term.rowEls[2]);
    assert.deepEqual(fragDom, [
      'iw-imgs[link=,blk=0]()',
      'iw-s1[link=7,blk=0](L)',
      'iw-hide[link=,blk=0](H)',
      'iw-c1 iw-blk[link=,blk=1](█)',
      'iw-c1 iw-sym-w[link=,blk=0](①)',
      '#text: ',
      'iw-c2[link=,blk=0](あ)',
    ]);
    // Fallback without createDocumentFragment produces exact same DOM.
    allowFragment = false;
    term.under = new Map([[2, [1, 2]]]);
    term.dirty = new Set([2]);
    term.render();
    assert.deepEqual(describeRow(term.rowEls[2]), fragDom);
    allowFragment = true;
    term.under = new Map();

    // 5. maybeFetch() and updateMore(): zero layout/DOM reads when h.from <= h.first && h.gaps === 0,
    // no redundant .iw-more writes, dynamic i18n update, and exact hist.gaps lifecycle.
    const uvar = (...vals) => { const out = []; for (let v of vals) { while (v >= 0x80) { out.push((v % 128) | 0x80); v = Math.floor(v / 128); } out.push(v); } return out; };
    const pageOf = (first, count) => {
      const out = [16, ...uvar(first, count)];
      for (let i = 0; i < count; i++) out.push(0, 0); // cont=0, empty cells
      return new Uint8Array([0x50, ...out]);
    };
    term.hist.first = 0; term.hist.next = 0; term.clearHistory();
    assert.equal(term.hist.gaps, 0);
    resetCounts(); sent.length = 0;
    term.maybeFetch(); term.maybeFetch();
    assert.equal(counts.rectReads, 0); assert.equal(counts.queryAll, 0);
    assert.equal(counts.moreHidden, 0); assert.equal(counts.moreText, 0); assert.equal(sent.length, 0);

    // updateMore() writes once on transition and updates on i18n change while visible.
    term.hist.from = 10; term.hist.first = 0;
    resetCounts();
    term.updateMore();
    assert.equal(term.more.hidden, false); assert.equal(term.more.textContent, '読み込み中…');
    assert.equal(counts.moreHidden, 1); assert.equal(counts.moreText, 1);
    term.updateMore();
    assert.equal(counts.moreHidden, 1); assert.equal(counts.moreText, 1, 'unchanged visible state skips DOM writes');
    loadingLabel = 'Loading…';
    term.updateMore();
    assert.equal(term.more.textContent, 'Loading…'); assert.equal(counts.moreText, 2, 'language change updates visible label');
    term.updateMore();
    assert.equal(counts.moreText, 2);
    term.hist.from = 0; term.updateMore();
    assert.equal(term.more.hidden, true); assert.equal(counts.moreHidden, 2);

    // Gap tracking through appendGap (merge + distinct), lines (split/suffix/prefix/full), cutHistory, dropBefore, trimHistory, clearHistory.
    term.hist.first = 10; term.hist.next = 30; term.clearHistory();
    term.appendGap(10, 20);
    assert.equal(term.hist.gaps, 1);
    term.appendGap(20, 30); // merges with [10, 20)
    assert.equal(term.hist.gaps, 1);
    assert.equal(term.hist.from, 10, 'merging a gap keeps hist.from at the start of the gap');
    resetCounts(); sent.length = 0;
    term.maybeFetch();
    assert.equal(counts.rectReads > 0, true, 'maybeFetch checks layout when gaps > 0');
    assert.equal(sent.length, 1, 'maybeFetch requests history for visible gap');
    // Middle fill [15, 20) splits [10, 30) into two gaps [10, 15) and [20, 30).
    term.receive(pageOf(15, 5));
    assert.equal(term.hist.gaps, 2);
    // Suffix fill [20, 30) removes the second gap.
    term.receive(pageOf(20, 10));
    assert.equal(term.hist.gaps, 1);
    // Prefix fill [10, 12) keeps [12, 15).
    term.receive(pageOf(10, 2));
    assert.equal(term.hist.gaps, 1);
    // Full fill [12, 15) removes the last gap -> back to 0 gaps and zero layout reads.
    term.receive(pageOf(12, 3));
    assert.equal(term.hist.gaps, 0);
    resetCounts(); sent.length = 0;
    term.maybeFetch();
    assert.equal(counts.rectReads, 0, 'zero layout reads once all gaps are filled');
    assert.equal(counts.queryAll, 0); assert.equal(sent.length, 0);

    // cutHistory shrinking then removing a gap.
    term.appendGap(30, 40);
    assert.equal(term.hist.gaps, 1);
    term.cutHistory(35);
    assert.equal(term.hist.gaps, 1);
    term.cutHistory(30);
    assert.equal(term.hist.gaps, 0);

    // dropBefore shrinking then removing a gap.
    term.appendGap(30, 40);
    assert.equal(term.hist.gaps, 1);
    term.dropBefore(35);
    assert.equal(term.hist.gaps, 1, 'dropBefore inside a gap shrinks it without dropping');
    assert.equal(term.hist.from, 35);
    term.dropBefore(40);
    assert.equal(term.hist.gaps, 0);

    // OpScroll with n > rows creates a gap through scroll() and tracks hist.gaps.
    term.hist.first = 0; term.hist.next = 0; term.clearHistory();
    term.receive(new Uint8Array([0x46, ...uvar(1), 6, ...uvar(10, 0)])); // OP.SCROLL n=10, m=0 on 4-row screen
    assert.equal(term.hist.gaps, 1, 'scroll with n > rows increments hist.gaps');

    // trimHistory removing a top gap once segs exceed MAX_LINES.
    term.hist.first = 0; term.hist.next = 0; term.clearHistory();
    term.appendGap(0, 5);
    assert.equal(term.hist.gaps, 1);
    for (let id = 5; id < 5006; id++) term.appendLine(id, false, [cell('x')]);
    term.trimHistory();
    assert.equal(term.hist.gaps, 0, 'trimHistory decrements hist.gaps when dropping a top .iw-gap');
    // clearHistory resets gaps.
    term.appendGap(6000, 6010);
    assert.equal(term.hist.gaps, 1);
    term.clearHistory();
    assert.equal(term.hist.gaps, 0);
  }
  ok('term.js renderRow fast paths, DocumentFragment batching, updateMore and maybeFetch gap tracking avoid redundant DOM/layout work');
  }

  {
  // Providers made before ADR 0022 (a profile of their own) are listed under their type and marked; GitHub's group says what the proxy cannot narrow; custom profiles.
  const find = (node, pred) => { if (pred(node)) return node; for (const c of node.children) { const f = find(c, pred); if (f) return f; } return null; };
  const byText = (node, t) => find(node, (n) => n.tagName === 'button' && n.textContent === t);
  const profiles = [{id: 'iwato-github', label: 'GitHub', group: 'ソース管理', credentials: [{name: 'token', label: 'トークン'}]},
    {id: 'my-api', label: 'My API', group: 'カスタム', custom: true, credentials: [{name: 'api_key', label: 'API キー'}]}];
  const posts = [];
  let reply = null;
  const handler = (path, opt) => {
    if (opt?.method === 'POST') {
      posts.push({path, body: JSON.parse(opt.body)});
      if (reply) { const r = reply; reply = null; return r; }
      return response({ok: true, id: 'my-api'});
    }
    if (path.startsWith('/api/provider-profiles/')) return response({id: 'my-api', source: 'custom', yaml: 'id: my-api\n'});
    return response({profiles, providers: [{name: 'github-personal', profile: 'iwato-github', keys: ['GH_TOKEN'], attached: []},
      {name: 'github-work', profile: 'iwato-github-for-github-work', legacy: 'iwato-github', keys: ['GH_TOKEN'], attached: ['api'], applying: [{sandbox: 'api', attach: true, state: 'pending'}]}]});
  };
  const pv = await environment({fake: false, status: 'running'}); pv.setProviderHandler(handler);
  pv.els['provider-button'].listeners.click(); await flush();
  const group = pv.els['provider-list'].children[0];
  const [, personal, , work] = group.children;
  const limit = group.children.at(-1);
  assert.match(limit.textContent, /GraphQL の引数と push するブランチを絞れません/);
  assert.equal(personal.children[0].children.length, 2, 'a current provider has no mark');
  assert.match(work.children[0].children[2].textContent, /追加し直してください/);
  assert.match(work.children[0].children[3].textContent, /api: .*反映待ち/);
  assert.ok(byText(personal, '値を変更')); assert.equal(byText(work, '値を変更'), null, 'a provider made before keeps its values');
  ok('a provider made before ADR 0022 is marked, under its type; GitHub notes what the proxy cannot narrow');
  const box = pv.els['provider-yaml'];

  // Custom profiles: added as YAML (refusals inline), edited from the selector.
  pv.els['provider-custom-add'].listeners.click();
  assert.match(box.children[2].children[0].value, /^id: my-api$/m); assert.doesNotMatch(box.children[2].children[0].value, /resolve:env/);
  reply = response({error: 'iwato- で始まる id は'}, 400);
  byText(box, '保存').click(); await flush();
  assert.match(box.children.at(-1).textContent, /保存できませんでした: iwato- で始まる/);
  byText(box, '保存').click(); await flush();
  assert.equal(posts.at(-1).path, '/api/provider-profiles'); assert.match(posts.at(-1).body.yaml, /display_name: My API/);
  assert.equal(pv.els['provider-profile'].value, 'my-api', 'the saved profile is selected');
  assert.equal(pv.els['provider-profile-yaml'].textContent, 'プロファイルを YAML で編集');
  pv.els['provider-profile-yaml'].listeners.click(); await flush();
  assert.equal(box.hidden, false); assert.ok(byText(box, 'プロファイルを削除'));
  ok('custom profiles are added and edited as YAML, refusals shown in the editor');
  }

  {
  // Providers: the global panel, the create form's picker, a card's attach/detach and the restart marks.
  const profiles = [{id: 'iwato-github', label: 'GitHub', group: 'ソース管理', note: 'GH_TOKEN と GITHUB_TOKEN', credentials: [{name: 'token', label: 'トークン'}]},
    {id: 'iwato-claude', label: 'Claude Code', group: 'エージェント・推論', note: 'メモ: <b>x</b>', credentials: [{name: 'oauth_token', label: 'トークン'}]},
    {id: 'iwato-huggingface', label: 'Hugging Face', group: 'モデル配布', note: 'HF_TOKEN', hint: 'hf auth whoami <i>', credentials: [{name: 'token', label: 'アクセストークン'}]},
    {id: 'iwato-civitai', label: 'Civitai', group: 'モデル配布', note: 'CIVITAI_TOKEN', credentials: [{name: 'api_key', label: 'API キー'}]},
    {id: 'other-type', label: 'Other', note: '', credentials: []}];
  let provs = [{name: 'github-personal', profile: 'iwato-github', keys: ['GH_TOKEN', 'GITHUB_TOKEN'], attached: ['api']}, {name: 'github-work', profile: 'iwato-github', keys: ['GH_TOKEN', 'GITHUB_TOKEN'], attached: []},
    {name: 'claude', profile: 'iwato-claude', keys: ['CLAUDE_CODE_OAUTH_TOKEN'], attached: []}];
  const posts = [];
  let changeResult = {ok: true, restart: true};
  const handler = (path, opt) => {
    if (opt?.method === 'POST') {
      posts.push({path, body: JSON.parse(opt.body), csrf: opt.headers['X-CSRF-Token']});
      if (path.endsWith('/providers/attach')) { const n = JSON.parse(opt.body).provider; provs = provs.map((p) => p.name === n ? {...p, attached: [...p.attached, 'api']} : p); return response(changeResult); }
      if (path.endsWith('/providers/detach')) { const n = JSON.parse(opt.body).provider; provs = provs.map((p) => p.name === n ? {...p, attached: p.attached.filter((s) => s !== 'api')} : p); return response(changeResult); }
      if (path.endsWith('/delete')) { provs = provs.filter((p) => '/api/providers/' + p.name + '/delete' !== path); return response({ok: true}); }
      if (path === '/api/providers') { const b = JSON.parse(opt.body); provs = provs.concat([{name: b.name, profile: b.profile, keys: ['GH_TOKEN', 'GITHUB_TOKEN'], attached: []}]); }
      return response({ok: true});
    }
    return response({profiles, providers: provs});
  };
  const pv = await environment({fake: false, status: 'running'}); pv.setProviderHandler(handler);
  pv.setTermHandler(() => response({terminals: ['main', '2', '3'], multi: true, outdated: [], providerOutdated: pv.sandbox.restartPending ? ['main', '2'] : []}));
  assert.equal(pv.els['provider-button'].hidden, false);
  pv.els['provider-button'].listeners.click(); await flush();
  assert.equal(pv.els['provider-panel'].hidden, false); assert.equal(pv.els['provider-status'].textContent, '');
  const [ghGroup, clGroup] = pv.els['provider-list'].children;
  assert.equal(ghGroup.children[0].textContent, 'GitHub'); assert.equal(clGroup.children[0].children.length, 0, 'no marks on the profile');
  const personal = ghGroup.children[1];
  assert.equal(personal.children[0].children[0].textContent, 'github-personal'); assert.match(personal.children[0].children[1].textContent, /GH_TOKEN, GITHUB_TOKEN · 付けているサンドボックス: api/);
  assert.equal(personal.children[1].children[1].disabled, true, 'a provider in use cannot be deleted');
  // Create: one password input per credential; the value is sent once and cleared.
  assert.equal(pv.els['provider-profile'].value, 'iwato-github'); const valueInput = pv.els['provider-values'].children[0];
  assert.equal(valueInput.type, 'password'); assert.equal(valueInput.placeholder, 'トークン');
  pv.els['provider-name'].value = 'Bad'; pv.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(posts.length, 0); assert.match(pv.els['provider-form-status'].textContent, /英小文字/);
  pv.els['provider-name'].value = 'github-new'; valueInput.value = ' ghp_SECRET ';
  pv.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts[0], {path: '/api/providers', body: {name: 'github-new', profile: 'iwato-github', values: {token: 'ghp_SECRET'}}, csrf: 'csrf123'});
  assert.equal(valueInput.value, '', 'the value is cleared'); assert.equal(pv.els['provider-name'].value, '');
  assert.equal(pv.els['provider-list'].children[0].children.length, 1 + 3 * 2 + 1, 'the list is read again (rows and their hidden edit forms, and the note)');
  // The type selector: the server's groups as optgroups, in its order.
  const kinds = pv.els['provider-profile'].children.map((g) => g.tagName === 'optgroup' ? g.label + ':' + g.children.map((o) => o.value).join('+') : g.value);
  assert.deepEqual(kinds, ['ソース管理:iwato-github', 'エージェント・推論:iwato-claude', 'モデル配布:iwato-huggingface+iwato-civitai', 'other-type']);
  assert.equal(pv.els['provider-profile'].children[1].children[0].textContent, 'Claude Code');
  assert.equal(pv.els['provider-hint'].hidden, true, 'no hint for GitHub');
  pv.els['provider-profile'].value = 'iwato-huggingface'; pv.els['provider-profile'].listeners.change();
  assert.equal(pv.els['provider-hint'].hidden, false); assert.equal(pv.els['provider-hint'].textContent, 'hf auth whoami <i>', 'hints stay literal text');
  assert.equal(pv.els['provider-values'].children[0].placeholder, 'アクセストークン');
  pv.els['provider-profile'].value = 'iwato-github'; pv.els['provider-profile'].listeners.change();
  pv.els['provider-profile'].value = 'iwato-claude'; pv.els['provider-profile'].listeners.change();
  assert.equal(pv.els['provider-note'].textContent, 'メモ: <b>x</b>', 'notes stay literal text');
  // Update: only the values.
  const work = pv.els['provider-list'].children[0].children[3], workEdit = pv.els['provider-list'].children[0].children[4];
  assert.equal(work.children[0].children[0].textContent, 'github-work'); assert.equal(workEdit.hidden, true);
  work.children[1].children[0].click(); assert.equal(workEdit.hidden, false);
  workEdit.children[0].value = 'ghp_OTHER'; workEdit.listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts[1], {path: '/api/providers/github-work/update', body: {values: {token: 'ghp_OTHER'}}, csrf: 'csrf123'});
  assert.equal(workEdit.children[0].value, ''); assert.equal(workEdit.hidden, true); assert.match(pv.els['provider-status'].textContent, /github-work の値を変更しました/);
  pv.setConfirm(true); work.children[1].children[1].click(); await flush();
  assert.match(pv.confirmations.at(-1), /github-work \(GitHub\) を削除します/); assert.equal(posts[2].path, '/api/providers/github-work/delete');
  pv.els['provider-close'].listeners.click(); assert.equal(pv.els['provider-panel'].hidden, true);
  ok('the provider panel lists without values, adds with a password input, changes values and deletes');

  // The create form: one select per profile.
  pv.els['create-button'].listeners.click(); await flush();
  const presetsBox = pv.els['create-presets'], presetBoxes = presetsBox.choices.map((c) => c.box);
  const [pkgBox, , agentBox] = presetBoxes;
  assert.equal(pkgBox.checked, true); assert.equal(agentBox.checked, false, 'only the default presets start checked');
  agentBox.checked = true; pkgBox.checked = false; agentBox.listeners.change(); assert.equal(pkgBox.checked, true, 'a preset comes with what it requires');
  pkgBox.checked = false; pkgBox.listeners.change(); assert.equal(agentBox.checked, false, 'and goes with what it requires');
  pkgBox.checked = true;
  const presetRow = presetsBox.children[1], details = presetRow.children.at(-1), more = presetRow.children[0].children[1];
  assert.equal(details.hidden, true); assert.match(details.children[1].children[0].textContent, /registry\.npmjs\.org:443/); assert.match(details.children[1].children[1].textContent, /GET HEAD \*\*/);
  more.click(); assert.equal(details.hidden, false); assert.equal(more.getAttribute('aria-expanded'), 'true');
  ok('the create form: presets with defaults, what they require, and their rules behind 詳細');
  const picker = pv.els['create-providers']; assert.equal(picker.hidden, false);
  const selects = picker.children.slice(1).map((label) => label.children[1]);
  assert.deepEqual(selects.map((s) => s.dataset.profile), ['iwato-github', 'iwato-claude']);
  assert.deepEqual(selects[0].children.map((o) => o.value), ['', 'github-personal', 'github-new'], 'at most one GitHub provider: a select');
  selects[0].value = 'github-new'; selects[1].value = 'claude';
  pv.els['create-name'].value = 'box'; pv.els['create-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(pv.requests.filter((r) => r.path === '/api/sandboxes' && r.method === 'POST').map((r) => JSON.parse(r.body).providers), [['github-new', 'claude']]);
  ok('the create form picks at most one provider per profile');

  // A card: attach, then restart now or later.
  const menuItem = (card, key) => { let found; const walk = (n) => { if (n.dataset?.action === key) found = n; n.children.forEach(walk); }; walk(card); return found; };
  menuItem(pv.card(), 'providers').click(); await flush();
  const panel = pv.side('provider-panel'); assert.equal(panel.hidden, false);
  const [, note, restartBox, , status, list] = panel.children;
  assert.match(note.textContent, /再起動します/);
  const ghRows = list.children[0].children.slice(1);
  assert.equal(ghRows[0].dataset.attached, 'true'); assert.equal(ghRows[0].children[1].textContent, '外す');
  assert.equal(ghRows[1].children[1].textContent, '付ける'); assert.equal(ghRows[1].children[1].disabled, true, 'a second GitHub provider cannot be attached');
  assert.match(ghRows[1].children[0].children[1].textContent, /github-personal を外すと付けられます/);
  pv.sandbox.restartPending = true;
  list.children[1].children[1].children[1].click(); await flush();
  assert.deepEqual(posts.at(-1), {path: '/api/sandboxes/api/providers/attach', body: {provider: 'claude'}, csrf: 'csrf123'});
  assert.equal(restartBox.hidden, false, 'a change on a running sandbox offers a restart'); assert.match(status.textContent, /claude を付けました/);
  assert.equal(pv.card().children[0].children[2].hidden, false, 'the card shows 再起動待ち'); assert.equal(pv.card().children[0].children[2].textContent, '再起動待ち');
  restartBox.children[1].children[1].click(); assert.equal(restartBox.hidden, true, 'あとで keeps the mark only');
  assert.equal(pv.card().children[0].children[2].hidden, false);
  assert.equal(pv.requests.filter((r) => /\/(stop|start)$/.test(r.path)).length, 0, 'nothing restarted');
  ok('attaching on a running sandbox offers a restart; あとで leaves the card marked 再起動待ち');

  // Terminals from before the change are marked; main's notice restarts the sandbox.
  const tabs = termTabsOf(pv).children;
  assert.deepEqual(tabs.slice(0, 3).map((t) => t.children[0].children.slice(1).map((c) => c.textContent)), [['再起動待ち'], ['再起動待ち'], []]);
  const notice = pv.card().children[7]; assert.equal(notice.hidden, false); assert.equal(notice.dataset.kind, 'provider');
  assert.match(notice.children[0].textContent, /サンドボックスを再起動すると反映/); assert.equal(notice.children[1].textContent, 'サンドボックスを再起動');
  pv.setConfirm(true); notice.children[1].click(); await flush();
  assert.match(pv.confirmations.at(-1), /「api」を再起動しますか/);
  const lifecycle = pv.requests.filter((r) => /\/(stop|start)$/.test(r.path)).map((r) => r.path);
  assert.deepEqual(lifecycle, ['/api/sandboxes/api/stop', '/api/sandboxes/api/start'], 'restart is stop, then start');
  ok('terminals from before a provider change are marked 再起動待ち; main restarts the sandbox');

  // 今すぐ再起動 right after a change, and the mark goes once it is restarted.
  pv.sandbox.restartPending = true; pv.sandbox.status = 'running'; changeResult = {ok: true, restart: true};
  assert.equal(pv.side('provider-panel').hidden, false, 'the panel stays open');
  pv.side('provider-panel').children[5].children[1].children[1].children[1].click(); await flush();
  assert.deepEqual(posts.at(-1).path, '/api/sandboxes/api/providers/detach');
  const box = pv.side('provider-panel').children[2]; assert.equal(box.hidden, false);
  pv.setSandboxHandler(() => response({fake: false, sandboxes: [{name: 'api', status: pv.sandbox.status, detail: ''}], server: {version: '0.3.0'}}));
  box.children[1].children[0].click(); await flush();
  assert.deepEqual(pv.requests.filter((r) => /\/(stop|start)$/.test(r.path)).map((r) => r.path).slice(2), ['/api/sandboxes/api/stop', '/api/sandboxes/api/start'], 'no second confirmation: the owner chose it');
  assert.equal(pv.card().children[0].children[2].hidden, true, 'the mark is gone after the restart');
  ok('今すぐ再起動 restarts the sandbox and clears 再起動待ち');
  }

  {
  // OpenShell refused the configuration: the start ends with its reason, and the card shows it whole.
  const reason = "OpenShell がサンドボックスの設定を受け付けません: credentialed endpoint 'api.anthropic.com:443' in rule 'allow_api_anthropic_com_443' uses L4-only";
  const ff = await environment({fake: false, status: 'stopped'});
  ff.setStartHandler(() => { ff.sandbox.status = 'error'; ff.sandbox.detail = reason; return response({error: reason}, 500); });
  ff.buttons()[0].click(); await flush();
  assert.match(ff.card().children[6].children[0].textContent, /^起動できませんでした: OpenShell がサンドボックスの設定を受け付けません/);
  assert.equal(ff.card().children[1].textContent, reason, 'the card shows the reason once the start failed');
  assert.equal(ff.card().children[1].dataset.state, 'error');
  assert.equal(ff.card().children[0].children[1].textContent, 'エラー');
  assert.equal(ff.buttons()[0].disabled, false, 'the owner can start again after fixing it');
  ok('a start OpenShell refuses ends with its reason, shown on the card');
  }

  {
  // Another page's start: the server reports it; this page shows 起動中 and can give it up.
  const other = await environment({fake: false, status: 'starting'});
  other.sandbox.detail = 'Pulling image';
  await other.tickPoll();
  let [st, stop] = other.buttons();
  assert.equal(other.card().children[0].children[1].textContent, '起動中');
  assert.equal(st.disabled, true); assert.equal(st.textContent, '起動中…');
  assert.equal(stop.disabled, false); assert.equal(stop.textContent, '起動を中止');
  assert.equal(other.card().children[1].textContent, 'Pulling image');
  other.setStopHandler(() => response({ok: true, canceled: true, detail: '起動を待つのをやめました。OpenShell は準備中のサンドボックスを止められません。'}));
  other.setConfirm(true); stop.click(); await flush();
  assert.match(other.confirmations.at(-1), /起動を中止しますか/);
  assert(other.requests.some((r) => r.path === '/api/sandboxes/api/stop' && r.method === 'POST'));
  assert.match(other.card().children[6].children[0].textContent, /^起動を待つのをやめました/);
  ok('a start in progress elsewhere shows 起動中; 起動を中止 gives it up');
  }

  {
  // This page's start, given up: the start's own error is not shown.
  const own = await environment({fake: false, status: 'stopped'});
  const pending = deferred();
  own.setStartHandler(() => pending.promise);
  own.setStopHandler(() => { pending.resolve(response({error: '起動を待つのをやめました'}, 500)); return response({ok: true, canceled: true, detail: '起動を待つのをやめました。'}); });
  const [st, stop] = own.buttons();
  st.click(); await flush();
  assert.equal(stop.disabled, false); assert.equal(stop.textContent, '起動を中止'); assert.equal(own.buttons()[4].disabled, false, 'delete stays available');
  own.setConfirm(true); stop.click(); await flush();
  assert.equal(own.card().children[6].children[0].textContent, '起動を待つのをやめました。');
  assert.equal(st.disabled, false); assert.equal(st.textContent, '起動');
  ok('giving up this page\'s own start shows no start error');
  }

  {
  // The three lists, all from OpenShell: waiting (source, count, times,
  // intent), the effective policy (a provider's rule read-only, rules from
  // proposals undone proposal by proposal, by hand taken out), an approved
  // proposal without its rule, and the rejected ones (newest 10, then more).
  const nodes = (n) => [n, ...n.children.flatMap(nodes)];
  const texts = (n) => nodes(n).map((x) => x.textContent).filter(Boolean).join('\n');
  const find = (n, label) => nodes(n).find((x) => x.tagName === 'button' && (x.textContent === label || x.attributes['aria-label'] === label));
  const id = (c) => c.repeat(32);
  // The page's clock stops at noon today (below), so the times here stay
  // today's (shown as HH:MM) whenever the tests run.
  const noon = new Date(); noon.setHours(12, 0, 0, 0);
  const now = Math.floor(noon.getTime() / 1000);
  const rejected = Array.from({length: 12}, (_, i) => ({id: String(i + 10).repeat(16), digest: String(i % 10).repeat(64), state: 'rejected', source: 'auto', summary: 'r' + i, binaries: ['/usr/bin/curl'], endpoints: [{host: 'r' + i + '.example', ports: [443]}], decidedAt: now - 1800 * (i + 1), lastSeen: now - 60, hits: 3, hitsAfter: i === 0 ? 2 : -1, seenAfter: i === 0, auto: i === 1 ? 'covered' : ''}));
  const data = {available: true, changes: [],
    pending: [{id: id('a'), state: 'pending-approval', source: 'agent', intent: 'clone <b>iwato</b>', summary: 's', rule: 'allow_github_com_443', hits: 3, firstSeen: now - 240, lastSeen: now - 60, binaries: ['/usr/lib/git-core/git-remote-http'], endpoints: [{host: 'github.com', ports: [443], protocol: 'rest'}], rules: [{method: 'GET', path: '/'}]},
      {id: id('b'), state: 'pending-approval', source: 'auto', intent: 'ignored? no: shown only for agents', summary: 's2', hits: 37, firstSeen: now - 9000, lastSeen: now - 30, binaries: ['/sandbox/claude'], endpoints: [{host: 'http-intake.logs.example', ports: [443]}]}],
    rejected,
    unlinked: [{id: id('c'), state: 'approved', source: 'auto', summary: 'm', rule: 'allow_mise', binaries: ['/usr/local/bin/mise'], endpoints: [{host: 'mise.jdx.dev', ports: [443]}], decidedAt: now - 86400 * 3, ruleExists: false}],
    policy: {version: 23, active: 23, loaded: true, rules: [
      {name: 'allow_api', source: 'proposal', binaries: ['/usr/bin/gh', '/usr/bin/git'], endpoints: [{host: 'api.github.com', ports: [443]}],
        chunks: [{id: id('d'), binary: '/usr/bin/gh', binaries: ['/usr/bin/gh'], source: 'agent', intent: 'PR を見る', decidedAt: now - 86400 * 2, removesRule: false}, {id: id('e'), binary: '/usr/bin/git', binaries: ['/usr/bin/git'], source: 'auto', decidedAt: now - 86400, removesRule: false}]},
      {name: 'allow_npm', source: 'proposal', binaries: ['/n/*/bin/node'], endpoints: [{host: 'registry.npmjs.org', ports: [443]}, {host: 'npm.pkg.github.com', ports: [443]}],
        chunks: [{id: id('f'), binary: '/n/22/bin/node', binaries: ['/n/*/bin/node'], source: 'auto', decidedAt: now - 300, removesRule: true, drops: ['npm.pkg.github.com:443']}]},
      {name: 'allow_pypi', source: 'hand', binaries: ['/usr/bin/python3.*'], endpoints: [{host: 'pypi.org', ports: [443]}]},
      {name: '_provider_github_personal', source: 'provider', provider: {name: 'github-personal', profile: 'iwato-github', label: 'GitHub'}, binaries: ['/usr/bin/gh', '/usr/bin/git'], endpoints: [{host: 'github.com', ports: [443], path: '/**', inspect: 'rest', enforcement: 'enforce', rules: [{method: 'GET', path: '**'}]}, {host: 'api.github.com', ports: [443]}]}]}};
  const lists = await environment({fake: false, status: 'running'});
  vm.runInContext(`(() => { const D = Date, at = ${noon.getTime()}; globalThis.Date = class extends D { constructor(...a) { if (a.length) super(...a); else super(at); } static now() { return at; } }; })()`, lists.context);
  lists.setProposalHandler((path) => /\/proposals\/[a-z]+$/.test(path) ? response({ok: true}) : response(data));
  await readPolicy(lists);
  const [pend, cur, rej] = [1, 2, 3].map((i) => lists.policy().children[1].children[i]);
  nodes(pend).find((n) => n.className === 'button policy-drafts-toggle').click(); await flush();
  const items = nodes(pend).filter((n) => n.className === 'review-item');
  const opened = nodes(pend).find((n) => n.className === 'review-detail');
  assert.match(texts(pend), /^承認待ち \(1\)/); assert.match(texts(pend), /\n▾ OpenShell が自動で作った下書き \(1\)\n/);
  assert.match(texts(items[0]), /^github\.com\nエージェントの提案 · 3 回/);
  assert.match(texts(opened), /\/usr\/lib\/git-core\/git-remote-http \(参考/); assert.match(texts(opened), /3 回 · 初回 \d\d:\d\d · 最後 \d\d:\d\d/); assert.match(texts(opened), /clone <b>iwato<\/b>/);
  assert.match(texts(items[1]), /OpenShell の自動提案 · 37 回/);
  ok('waiting proposals show the source, OpenShell\'s count and times, and the agent\'s intent as literal text');
  const rule = (name) => cur.children.find((n) => n.className === 'policy-rule' && n.children[0].children[0].children[0].textContent === name);
  // A provider's rule: labelled, read-only.
  const prov = rule('_provider_github_personal');
  assert.match(texts(prov), /プロバイダー github-personal \(GitHub\)/); assert.match(texts(prov), /外すにはプロバイダーを外す/); assert.match(texts(prov), /github\.com:443 \/\*\* · 検査 \(遮断\)/);
  assert(!nodes(prov).some((n) => n.tagName === 'button' && !['開く'].includes(n.textContent)), 'a provider rule has no edit buttons');
  // From proposals: no 外す, one 取り消す per proposal; the approved glob.
  const api = rule('allow_api');
  assert.equal(find(api, '外す'), undefined); assert.equal(find(api, '規則「allow_api」を外す'), undefined);
  assert.match(texts(api), /提案から\n\/usr\/bin\/gh 「PR を見る」 · \d\d\/\d\d \d\d:\d\d 承認/);
  assert.equal(find(api, 'プログラム /usr/bin/gh を外す'), undefined, 'a proposal\'s program comes out with 取り消す only');
  assert.match(texts(rule('allow_npm')), /\/n\/\*\/bin\/node/);
  assert(find(rule('allow_pypi'), '規則「allow_pypi」を外す') && /手で追加/.test(texts(rule('allow_pypi'))), 'by hand: 外す as before');
  lists.setConfirm(false); find(api, '提案 /usr/bin/gh を取り消す').click(); await flush();
  assert.equal(lists.requests.filter((r) => r.path.endsWith('/proposals/undo')).length, 0, 'undoing asks first');
  assert.match(lists.confirmations.at(-1), /承認待ちに戻ります。\n規則からプログラム \/usr\/bin\/gh が外れます/); assert.doesNotMatch(lists.confirmations.at(-1), /規則ごと/);
  lists.setConfirm(true);
  find(rule('allow_npm'), '提案 /n/22/bin/node を取り消す').click(); await flush();
  const asked = lists.confirmations.at(-1);
  assert.doesNotMatch(asked, /プログラム .* が外れます/); assert.match(asked, /規則ごと消えます/); assert.match(asked, /一緒に消えます: npm\.pkg\.github\.com:443/);
  const undo = lists.requests.filter((r) => r.path === '/api/sandboxes/api/proposals/undo');
  assert.equal(undo.length, 1); assert.deepEqual(JSON.parse(undo[0].body), {requestId: id('f')}); assert.equal(undo[0].headers['X-CSRF-Token'], 'csrf123');
  assert.match(lists.policy().children[0].children[3].textContent, /取り消しました。提案は承認待ちに戻りました/);
  ok('the policy labels provider rules read-only, undoes a proposal (listing the endpoints that go with the rule), and takes out rules by hand');
  // Approved without its rule: put back and undone.
  const cur2 = lists.policy().children[1].children[2];
  const unl = cur2.children.find((n) => n.className === 'policy-rule policy-unlinked');
  assert.match(texts(unl), /allow_mise — 規則がありません/); assert.match(texts(unl), /このままだと同じ通信の提案は OpenShell から出ません/);
  find(unl, '規則を戻して取り消す').click(); await flush();
  assert.match(lists.confirmations.at(-1), /規則「allow_mise」を戻してから取り消し/);
  assert.deepEqual(JSON.parse(lists.requests.filter((r) => r.path === '/api/sandboxes/api/proposals/restore')[0].body), {requestId: id('c')});
  assert.match(texts(lists.policy().children[1].children[2]), /規則なし 1/, 'the folded header counts it');
  ok('an approved proposal without its rule offers to put the rule back and undo');
  // Rejected: newest 10, then the rest; hits since; OpenShell's own.
  const rejItems = () => lists.policy().children[1].children[3].children.filter((n) => n.className === 'proposal-item');
  assert.equal(rejItems().length, 10); assert.match(texts(lists.policy().children[1].children[3]), /^却下した提案 \(12\)/);
  assert.match(texts(rejItems()[0]), /に却下 · 却下後も 2 回、最後は \d\d:\d\d/); assert.match(texts(rejItems()[1]), /OpenShell が自動で却下 \(承認済みの提案と同じ宛先\)/); assert.doesNotMatch(texts(rejItems()[2]), /却下後も/);
  find(lists.policy().children[1].children[3], 'もっと見る (ほか 2 件)').click(); await flush();
  assert.equal(rejItems().length, 12);
  find(rejItems()[0], '承認する').click(); await flush();
  for (const [id, x] of [...lists.timeouts]) if (x.ms === 250) { lists.timeouts.delete(id); x.fn(); }
  await flush();
  find(rejItems()[0], '承認').click(); await flush();
  const appr = lists.requests.filter((r) => r.path === '/api/sandboxes/api/proposals/approve');
  assert.deepEqual(JSON.parse(appr.at(-1).body), {requestId: rejected[0].id, digest: rejected[0].digest, scope: {}});
  ok('the rejected list shows the newest 10 then more, the hits since, OpenShell\'s own rejections, and approves as proposed');
  }

  {
  // A stopped (or failed) sandbox keeps its policy tab: the policy can be fixed before starting.
  const pol = await environment({fake: false, status: 'stopped'});
  pol.setProposalHandler(() => response({available: true, pending: [], recent: [], policy: {version: 3, loaded: true, rules: [{name: 'allow_api_anthropic_com_443', binaries: [], endpoints: [{host: 'api.anthropic.com', ports: [443]}]}]}}));
  assert.equal(pol.card().dataset.created, 'true'); assert.equal(pol.card().dataset.collapsed, 'true');
  const tabs = pol.card().children[2].children[0].children;
  assert.equal(tabs[1].disabled, false); assert.equal(nodes(pol.card()).find((n) => n.dataset?.view === 'links').disabled, true, 'links need a running terminal');
  tabs[1].click(); await flush();
  assert.equal(pol.card().dataset.tab, 'policy');
  await pol.tickPoll();
  assert.equal(pol.card().dataset.tab, 'policy', 'a refresh keeps the policy tab of a stopped sandbox');
  assert.match(pol.policy().children[0].children[1].textContent, /新しい提案は届きません。ポリシーの確認と編集はできます/);
  assert(JSON.stringify(pol.policy().children[1].children[2].children.map(function walk(n) { return [n.textContent, n.children.map(walk)]; })).includes('allow_api_anthropic_com_443'), 'the current policy shows');
  pol.sandbox.status = 'error'; await pol.tickPoll();
  assert.equal(pol.card().dataset.tab, 'policy', 'and of a failed one');
  pol.sandbox.status = 'not-created'; await pol.tickPoll();
  assert.equal(pol.card().dataset.created, 'false'); assert.equal(pol.card().dataset.tab, 'terminal', 'not made yet: no policy tab');
  ok('the policy tab stays for a sandbox that exists but is not running');
  }

  {
  // An approval or edit shows 反映待ち until the sandbox loads its revision, then 反映済み.
  const ap = await environment({fake: false, status: 'running'});
  const nodes = (n) => [n, ...n.children.flatMap(nodes)];
  let policy = {version: 6, active: 4, loaded: false, rules: [{name: 'github', binaries: ['/usr/bin/git'], endpoints: [{host: 'github.com', ports: [443]}]}]};
  const changes = [{version: 5, kind: 'approve', rule: 'github', summary: '/usr/bin/git → github.com:443'}, {version: 6, kind: 'edit', rule: 'gone'}];
  ap.setProposalHandler(() => response({available: true, pending: [], recent: [{decision: 'approved', host: 'github.com', summary: '/usr/bin/git → github.com:443', at: 9}], policy, changes}));
  const badges = () => { const all = []; const walk = (n) => { if (n.className === 'apply-badge') all.push(n); n.children.forEach(walk); }; walk(ap.policy()); return all; };
  ap.card().children[2].children[0].children[1].click(); await flush();
  assert.deepEqual(badges().map((b) => [b.parent.className, b.textContent, b.dataset.state]), [
    ['panel-meta', '変更済み · 反映待ち', 'pending'], ['policy-rule-title', '承認済み · 反映待ち', 'pending']]);
  assert.equal(nodes(ap.policy()).find((n) => n.className === 'panel-meta policy-counts').textContent, '反映待ち 2', 'the folded list says what waits');
  const live = () => ap.intervals.filter((i) => !i.cleared && i.ms === 2000).map((i) => i.ms);
  assert.deepEqual(live(), [2000], 'the tab polls every 2 seconds while a change waits');
  policy = {...policy, active: 6, loaded: true};
  await ap.intervals.find((i) => !i.cleared && i.ms === 2000).fn(); await flush();
  assert.deepEqual(badges().map((b) => [b.textContent, b.dataset.state]), [['反映済み', 'applied'], ['反映済み', 'applied']]);
  assert.deepEqual(live(), [], 'and with the sandbox list once it is loaded');
  policy = {...policy, active: 4, loaded: false, loadError: 'invalid rule'};
  await ap.tickPoll();
  assert.equal(badges()[0].textContent, '反映できませんでした: invalid rule'); assert.equal(badges()[0].dataset.state, 'failed');
  policy = {...policy, loadError: ''}; ap.sandbox.status = 'stopped';
  await ap.tickPoll();
  assert.equal(badges()[1].textContent, '承認済み · 起動時に反映'); assert.match(texts(ap.policy().children[1].children[2]), /版 6 · 起動時に反映/);
  assert.deepEqual(live(), [], 'a stopped sandbox loads it when it starts: no faster polling');
  ok('a change shows 反映待ち until the sandbox loads it, then 反映済み; 起動時に反映 while stopped; the load error');
  }

  {
  // An MCP server by its URL: connected by OAuth (no value), the gateway's refresh state, 再接続, the flow with a pasted callback.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const byText = (root, t) => walk(root, (n) => n.textContent === t)[0];
  const mcpURL = 'https://mcp.atlassian.com/v2/mcp?tools=all';
  const guideOf = (name) => 'claude mcp add --transport http ' + name + " '" + mcpURL + "' --header 'Authorization: Bearer ${MCP_" + name.toUpperCase().replace(/-/g, '_') + "_TOKEN}'";
  const server = (name) => ({url: mcpURL, guide: guideOf(name), readTools: ['getJiraIssue'], otherTools: ['createJiraIssue'], allowedTools: ['getJiraIssue'], scope: 'offline_access read:jira-work'});
  const profiles = [{id: 'iwato-github', label: 'GitHub', note: '', credentials: [{name: 'token', label: 'トークン'}]},
    {id: 'iwato-mcp', label: 'MCP サーバー (OAuth)', note: '', oauth: true, oauthFlow: 'mcp', credentials: []}];
  const provs = [{name: 'atlassian-work', profile: 'iwato-mcp-atlassian-work', mcp: server('atlassian-work'), keys: ['MCP_ATLASSIAN_WORK_TOKEN'], attached: ['api'], refresh: {status: 'refreshed', expiresAt: '2026-10-08T05:00:00Z', nextRefreshAt: '2026-10-08T04:55:00Z'}},
    {name: 'atlassian-oss', profile: 'iwato-mcp-atlassian-oss', mcp: server('atlassian-oss'), keys: ['MCP_ATLASSIAN_OSS_TOKEN'], attached: [], refresh: {status: 'reauthorization_required', recovery: 'reauthorize', failureCode: 'oauth_invalid_grant'}}];
  const posts = []; let flow = null; let authorizeURL = 'https://auth.atlassian.com/authorize?client_id=c&state=s';
  const handler = (path, opt) => {
    if (path === '/api/oauth/mcp?url=' + encodeURIComponent(mcpURL)) return response({scopes: [{name: 'offline_access', default: true}, {name: 'read:jira-work', default: true}, {name: 'write:jira-work', default: false}]});
    if (opt?.method === 'POST') {
      const body = JSON.parse(opt.body); posts.push({path, body, csrf: opt.headers['X-CSRF-Token']});
      if (path === '/api/oauth/mcp/start') { flow = {id: 'f'.repeat(32), name: body.name, status: 'waiting', authorizeURL, redirectURI: 'http://127.0.0.1:50123/callback', guide: guideOf(body.name)}; return response(flow); }
      if (path.endsWith('/callback')) { flow = {...flow, status: 'exchanging', authorizeURL: ''}; return response(flow); }
      if (path.endsWith('/cancel')) { flow = {...flow, status: 'canceled'}; return response(flow); }
      if (path.endsWith('/tools')) return response({ok: true, sandboxes: ['api']});
      return response({ok: true});
    }
    if (path.startsWith('/api/oauth/mcp/flows/')) return response(flow);
    return response({profiles, providers: provs});
  };
  const at = await environment({fake: false, status: 'running'}); at.setProviderHandler(handler);
  at.els['provider-button'].listeners.click(); await flush();
  const group = at.els['provider-list'].children[0];
  assert.equal(group.children[0].textContent, 'MCP サーバー (OAuth)');
  const [workRow, , workGuide, ossRow] = group.children.slice(1);
  assert.equal(workGuide.className, 'provider-fold'); assert.equal(workGuide.open, false, 'the command is folded'); assert.equal(workGuide.children[0].textContent, 'サンドボックスで MCP を登録するコマンド');
  assert.equal(workGuide.children[1].className, 'provider-guide'); assert.equal(workGuide.children[1].children[1].textContent, guideOf('atlassian-work'), 'the MCP command with single quotes');
  const allowBox = () => walk(at.els['provider-list'].children[0].children[1], (n) => n.className === 'provider-mcp-allow')[0];
  assert.equal(workRow.children[0].children[2].textContent, mcpURL); assert.ok(!walk(workRow, (n) => /getJiraIssue/.test(n.textContent)).length, 'the row does not list the tools');
  assert.equal(allowBox().children[0].textContent, 'ツール: 2 個のうち 1 個を許可', 'but counts them');
  assert.match(workRow.className, /provider-row-stacked/, 'its buttons go under it');
  workGuide.open = true; workGuide.listeners.toggle();
  const refreshOf = (row) => walk(row, (n) => /provider-refresh/.test(n.className))[0];
  assert.match(refreshOf(workRow).textContent, /ゲートウェイが更新しています · 期限/); assert.equal(refreshOf(workRow).dataset.reauthorize, 'false');
  assert.match(refreshOf(ossRow).textContent, /再認可が必要です \(oauth_invalid_grant\)/); assert.equal(refreshOf(ossRow).dataset.reauthorize, 'true');
  assert.deepEqual(ossRow.children[1].children.map((b) => b.textContent), ['再接続', '削除', 'プロファイルを YAML で見る'], 'no 値を変更 for a refreshed credential');
  assert.match(ossRow.children[1].children[0].className, /button-primary/);
  assert.deepEqual(workRow.children[1].children.map((b) => b.textContent), ['今すぐ更新', '再接続', '削除', 'プロファイルを YAML で見る']);
  workRow.children[1].children[0].click(); await flush();
  assert.equal(posts.at(-1).path, '/api/providers/atlassian-work/rotate'); assert.match(at.els['provider-status'].textContent, /atlassian-work のアクセストークンをゲートウェイが更新しました/);
  // The other tools: the owner allows them in a dialog (a policy proposal cannot name an MCP tool),
  // and methods beyond the core by name, one per line.
  let shown = null;
  at.setConfirmHandler((title) => {
    const checks = walk(at.els['confirm-details'], (n) => n.type === 'checkbox');
    const methods = walk(at.els['confirm-details'], (n) => n.tagName === 'textarea')[0];
    shown = {title, ok: at.els['confirm-ok'].textContent, heads: walk(at.els['confirm-details'], (n) => n.className === 'provider-mcp-tool-head').map((n) => n.textContent), checks: checks.map((c) => [c.value, c.checked]), methods: methods.value};
    checks[0].checked = false; checks[1].checked = true;
    methods.value = 'events/list\n events/poll \n';
    return true;
  });
  allowBox().children[1].click(); await flush();
  at.setConfirmHandler(null);
  assert.deepEqual(shown, {title: 'atlassian-work のツール', ok: '許可を保存', heads: ['読み取り (サーバーが読み取り専用と示すもの。最初は許可)', '読み取り以外 (最初は許可しない)', 'ツール以外の method'], checks: [['getJiraIssue', true], ['createJiraIssue', false]], methods: ''}, 'read tools are checked like the others');
  assert.deepEqual(posts.at(-1), {path: '/api/providers/atlassian-work/tools', body: {tools: ['createJiraIssue'], methods: ['events/list', 'events/poll']}, csrf: 'csrf123'});
  assert.equal(allowBox().children[2].textContent, 'atlassian-work の許可するツールを保存し、付けているサンドボックス (api) の規則に反映しました。', 'the result shows in the row');
  assert.equal(at.els['provider-list'].children[0].children[3].open, true, 'an open fold stays open as the list is drawn again');
  const saves = posts.length;
  allowBox().children[1].click(); await flush();
  assert.equal(posts.length, saves, 'a cancelled dialog saves nothing');
  // The form: the URL, no value input; the button connects.
  at.els['provider-profile'].value = 'iwato-mcp'; at.els['provider-profile'].listeners.change();
  assert.equal(at.els['provider-values'].children.length, 0); assert.equal(at.els['provider-submit'].textContent, 'MCP サーバーに接続'); assert.equal(at.els['provider-url'].hidden, false);
  at.els['provider-name'].value = 'atlassian-work'; at.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.match(at.els['provider-form-status'].textContent, /もうあります/); assert.equal(at.els['provider-oauth'].hidden, true);
  at.els['provider-name'].value = 'atlassian-new'; at.els['provider-url'].value = 'http://x'; at.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.match(at.els['provider-form-status'].textContent, /https:\/\/ で始まる/); assert.equal(at.els['provider-oauth'].hidden, true);
  at.els['provider-name'].value = 'atlassian-new'; at.els['provider-url'].value = ' ' + mcpURL; at.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  const box = at.els['provider-oauth']; assert.equal(box.hidden, false);
  assert.equal(box.children[0].children[0].textContent, 'MCP サーバーに接続: atlassian-new');
  const form = box.children[1]; const checks = walk(form, (n) => n.type === 'checkbox');
  assert.deepEqual(checks.map((c) => [c.value, c.checked, c.disabled]), [['offline_access', true, true], ['read:jira-work', true, false], ['write:jira-work', false, false]]);
  checks[2].checked = true; walk(form, (n) => n.placeholder?.startsWith('ほかのスコープ'))[0].value = ' manage:jira-configuration ';
  form.listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts.at(-1), {path: '/api/oauth/mcp/start', body: {name: 'atlassian-new', scopes: ['offline_access', 'read:jira-work', 'write:jira-work', 'manage:jira-configuration'], reconnect: false, url: mcpURL}, csrf: 'csrf123'});
  // Waiting: a link to the server, a paste box for a phone.
  const link = walk(box, (n) => n.tagName === 'a')[0];
  assert.equal(link.href, authorizeURL); assert.equal(link.target, '_blank'); assert.equal(link.rel, 'noopener noreferrer');
  assert.ok(byText(box, 'スマホなど別の端末で許可したときは、許可のあとに開けなかったページのアドレス (http://127.0.0.1:50123/callback?…) をコピーして、ここに貼り付けてください。'));
  const paste = walk(box, (n) => n.className === 'login-form provider-paste')[0];
  paste.children[0].value = 'http://127.0.0.1:50123/callback?code=abc&state=s'; paste.listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts.at(-1).body, {url: 'http://127.0.0.1:50123/callback?code=abc&state=s'}); assert.equal(paste.children[0].value, '', 'the pasted URL is cleared');
  assert.match(walk(box, (n) => /provider-oauth-status/.test(n.className))[0].textContent, /ゲートウェイに渡しています/);
  // The page polls until the flow ends; done shows the tools and the sandbox-side command.
  flow = {...flow, status: 'done', message: '接続しました。', refresh: {status: 'refreshed', expiresAt: '2026-10-08T05:00:00Z'}, server: server('atlassian-new')};
  const listed = at.requests.filter((r) => r.path === '/api/providers').length;
  const poll = [...at.timeouts.entries()].find(([, t]) => t.ms === 1500); assert.ok(poll, 'polls the flow'); at.timeouts.delete(poll[0]); poll[1].fn(); await flush();
  assert.match(walk(box, (n) => /provider-oauth-status/.test(n.className))[0].textContent, /^接続しました。ゲートウェイが更新しています/);
  const tools = walk(box, (n) => n.className === 'provider-mcp-tools')[0];
  assert.equal(tools.children[1].textContent, 'ツール: 2 個のうち 1 個を許可', 'its tools counted, not listed'); assert.match(tools.children[2].textContent, /「許可するツールを選ぶ」で変えられます/);
  assert.equal(walk(box, (n) => n.className === 'provider-guide-command')[0].textContent, guideOf('atlassian-new'));
  assert.equal(at.requests.filter((r) => r.path === '/api/providers').length, listed + 1, 'the list is read again');
  ok('MCP server: OAuth instead of a value, its URL, scopes, the paste fallback, polling, its tools and the sandbox command');

  // 再接続 starts a reconnecting flow at the server's URL; a non-https authorization URL is not offered; closing cancels a waiting flow.
  authorizeURL = 'javascript:alert(1)';
  const ossNow = at.els['provider-list'].children[0].children[4];
  ossNow.children[1].children[0].click(); await flush();
  assert.equal(box.children[0].children[0].textContent, '再接続: atlassian-oss');
  box.children[1].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts.at(-1).body, {name: 'atlassian-oss', scopes: ['offline_access', 'read:jira-work'], reconnect: true, url: mcpURL});
  assert.equal(walk(box, (n) => n.tagName === 'a')[0].href, '', 'only an https authorization URL is linked');
  box.children[0].children[1].click(); await flush();
  assert.equal(box.hidden, true); assert.match(posts.at(-1).path, /\/flows\/f{32}\/cancel$/);
  ok('再接続 reconnects the same provider; closing cancels the waiting flow');

  // The card's panel: the command under an attached MCP server, reauthorization noted, another server attachable.
  const menuItem = (card, key) => { let found; const w = (n) => { if (n.dataset?.action === key) found = n; n.children.forEach(w); }; w(card); return found; };
  menuItem(at.card(), 'providers').click(); await flush();
  const side = at.side('provider-panel'); const mcpGroup = side.children[5].children.find((g) => g.children[0].textContent === 'MCP サーバー (OAuth)');
  assert.equal(mcpGroup.children[2].className, 'provider-guide'); assert.equal(mcpGroup.children[2].children[1].textContent, guideOf('atlassian-work'));
  assert.match(mcpGroup.children[3].children[0].children[2].textContent, /再認可が必要/);
  assert.equal(mcpGroup.children[3].children[1].disabled, false, 'each MCP server is attached on its own');
  ok('the card panel shows the MCP command under an attached MCP server');
  }

  {
  // The name is optional: the placeholder shows what the server will make (the profile's default, or the first free -N); the result names the provider.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const profiles = [{id: 'iwato-github', label: 'GitHub', note: '', defaultName: 'github', credentials: [{name: 'token', label: 'トークン'}]},
    {id: 'iwato-claude', label: 'Claude', note: '', defaultName: 'claude', credentials: [{name: 'oauth_token', label: 'トークン'}]},
    {id: 'iwato-mcp', label: 'MCP サーバー (OAuth)', note: '', oauth: true, oauthFlow: 'mcp', credentials: []},
    {id: 'iwato-odd', label: 'Odd', note: '', defaultName: 'Bad Name', credentials: [{name: 'token', label: 'x'}]}];
  let provs = [{name: 'claude', profile: 'iwato-claude', keys: [], attached: []}, {name: 'claude-2', profile: 'iwato-claude', keys: [], attached: []}];
  const posts = []; let flow = null;
  const handler = (path, opt) => {
    if (path.startsWith('/api/oauth/mcp?url=')) return response({scopes: [{name: 'offline_access', default: true}]});
    if (opt?.method === 'POST') {
      const body = JSON.parse(opt.body); posts.push({path, body});
      if (path === '/api/providers') {
        const base = profiles.find((p) => p.id === body.profile).defaultName; let name = body.name; for (let i = 1; !name; i++) { const n = i === 1 ? base : base + '-' + i; if (!provs.some((p) => p.name === n)) name = n; }
        provs = provs.concat([{name, profile: body.profile, keys: [], attached: []}]); return response({ok: true, name});
      }
      if (path === '/api/oauth/mcp/start') { flow = {id: 'f'.repeat(32), name: body.name || 'linear', status: 'waiting', authorizeURL: 'https://mcp.linear.app/authorize?x', redirectURI: 'http://127.0.0.1:50123/callback'}; return response(flow); }
      return response({ok: true});
    }
    if (path.startsWith('/api/oauth/mcp/flows/')) return response(flow);
    return response({profiles, providers: provs});
  };
  const nm = await environment({fake: false, status: 'running'}); nm.setProviderHandler(handler);
  nm.els['provider-button'].listeners.click(); await flush();
  assert.equal(nm.els['provider-name'].placeholder, '名前 (省略すると github)');
  nm.els['provider-name'].value = '  '; nm.els['provider-values'].children[0].value = 'ghp_x';
  nm.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts.at(-1), {path: '/api/providers', body: {name: '', profile: 'iwato-github', values: {token: 'ghp_x'}}});
  assert.equal(nm.els['provider-form-status'].textContent, 'github を追加しました。', 'the name the server chose');
  assert.equal(nm.els['provider-name'].placeholder, '名前 (省略すると github-2)', 'the next one after the list is read again');
  nm.els['provider-profile'].value = 'iwato-claude'; nm.els['provider-profile'].listeners.change();
  assert.equal(nm.els['provider-name'].placeholder, '名前 (省略すると claude-3)');
  nm.els['provider-profile'].value = 'iwato-odd'; nm.els['provider-profile'].listeners.change();
  assert.equal(nm.els['provider-name'].placeholder, '名前 (例: github-personal)', 'an invalid default from the server is not shown');
  // An MCP server: an empty name starts the flow; the server names it from the host, and the title shows it.
  nm.els['provider-profile'].value = 'iwato-mcp'; nm.els['provider-profile'].listeners.change();
  assert.equal(nm.els['provider-name'].placeholder, '名前 (例: github-personal)');
  nm.els['provider-name'].value = ''; nm.els['provider-url'].value = 'https://mcp.linear.app/mcp'; nm.els['provider-form'].listeners.submit({preventDefault() {}}); await flush();
  const box = nm.els['provider-oauth']; assert.equal(box.hidden, false); assert.equal(box.children[0].children[0].textContent, 'MCP サーバーに接続');
  box.children[1].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts.at(-1), {path: '/api/oauth/mcp/start', body: {name: '', scopes: ['offline_access'], reconnect: false, url: 'https://mcp.linear.app/mcp'}});
  assert.equal(box.children[0].children[0].textContent, 'MCP サーバーに接続: linear');
  flow = {...flow, status: 'done', message: 'linear として接続しました。', guide: 'claude mcp add'};
  const poll = [...nm.timeouts.entries()].find(([, t]) => t.ms === 1500); nm.timeouts.delete(poll[0]); poll[1].fn(); await flush();
  assert.match(walk(box, (n) => /provider-oauth-status/.test(n.className))[0].textContent, /^linear として接続しました。/);
  ok('the provider name is optional: the placeholder shows the generated one, the result and the flow name it');
  }

  {
  // Attach answers at once; the card's panel shows 反映待ち until the running sandbox applied it, and a failure with its reason.
  const profiles = [{id: 'iwato-claude', label: 'Claude Code', note: '', credentials: [{name: 'oauth_token', label: 't'}]}, {id: 'iwato-github', label: 'GitHub', note: '', credentials: [{name: 'token', label: 't'}]}];
  let applying = [{sandbox: 'api', attach: true, state: 'pending'}];
  let ghApplying = [{sandbox: 'api', attach: false, state: 'failed', reason: 'supervisor_rejected'}];
  const handler = (path, opt) => {
    if (opt?.method === 'POST') return response({ok: true, restart: true});
    return response({profiles, providers: [{name: 'claude', profile: 'iwato-claude', keys: ['CLAUDE_CODE_OAUTH_TOKEN'], attached: ['api'], applying}, {name: 'github-work', profile: 'iwato-github', keys: ['GH_TOKEN'], attached: [], applying: ghApplying}]});
  };
  const ap = await environment({fake: false, status: 'running'}); ap.setProviderHandler(handler);
  const menuItem = (card, key) => { let found; const w = (n) => { if (n.dataset?.action === key) found = n; n.children.forEach(w); }; w(card); return found; };
  menuItem(ap.card(), 'providers').click(); await flush();
  const list = () => ap.side('provider-panel').children[5];
  const claudeRow = () => list().children[0].children[1];
  assert.equal(claudeRow().children[0].children[0].children[0].textContent, '反映待ち');
  const ghRow = list().children[1].children[1];
  assert.match(ghRow.children[0].children[2].textContent, /外す変更をサンドボックスが反映できませんでした \(failed, supervisor_rejected\)/); assert.equal(ghRow.children[0].children[2].dataset.state, 'failed');
  const timer = [...ap.timeouts.entries()].find(([, t]) => t.ms === 3000); assert.ok(timer, 'looks again while a change is pending');
  applying = []; ap.timeouts.delete(timer[0]); timer[1].fn(); await flush();
  assert.equal(claudeRow().children[0].children[0].children.length, 0, '反映待ち goes once applied');
  assert.equal([...ap.timeouts.values()].filter((t) => t.ms === 3000).length, 0, 'no more polling');
  // The global panel names the sandbox.
  ap.els['provider-button'].listeners.click(); await flush();
  const gh = ap.els['provider-list'].children[1].children[1];
  assert.match(gh.children[0].children[2].textContent, /^api: 外す変更をサンドボックスが反映できませんでした/);
  ok('反映待ち on the card until the sandbox applies a change; a failure keeps its reason');
  }

  {
  // A rule that would carry the credential uninspected: the attach is refused with the rules named; the fix removes them and attaches.
  const profiles = [{id: 'iwato-claude', label: 'Claude Code', note: '', credentials: [{name: 'oauth_token', label: 't'}]}];
  let attached = []; let conflict = true; const posts = [];
  const handler = (path, opt) => {
    if (opt?.method === 'POST') {
      posts.push(path);
      if (path.endsWith('/providers/attach')) {
        if (conflict) return response({error: 'claude の値が送られる宛先を…', conflicts: [{rule: 'allow_api_anthropic_com_443', host: 'api.anthropic.com', ports: [443], mode: 'L4-only', provider: 'claude', binaries: ['/usr/bin/curl']}]}, 409);
        attached = ['api']; return response({ok: true, restart: true});
      }
      if (path.endsWith('/providers/fix')) { conflict = false; return response({ok: true, removed: []}); }
    }
    return response({profiles, providers: [{name: 'claude', profile: 'iwato-claude', keys: ['CLAUDE_CODE_OAUTH_TOKEN'], attached, applying: []}]});
  };
  const cf = await environment({fake: false, status: 'running'}); cf.setProviderHandler(handler);
  const menuItem = (card, key) => { let found; const w = (n) => { if (n.dataset?.action === key) found = n; n.children.forEach(w); }; w(card); return found; };
  menuItem(cf.card(), 'providers').click(); await flush();
  const panel = cf.side('provider-panel'); const [, , restartBox, conflictBox, status, list] = panel.children;
  list.children[0].children[1].children[1].click(); await flush();
  assert.equal(conflictBox.hidden, false); assert.equal(restartBox.hidden, true); assert.match(status.textContent, /claude はまだ付けていません/);
  assert.equal(conflictBox.children[1].children[0].textContent, '規則 allow_api_anthropic_com_443: api.anthropic.com:443 (L4-only) · /usr/bin/curl の検査なしの通信は止まります');
  conflictBox.children[2].children[0].click(); await flush();
  assert.deepEqual(posts, ['/api/sandboxes/api/providers/attach', '/api/sandboxes/api/providers/fix', '/api/sandboxes/api/providers/attach'], 'fix, then attach again');
  assert.equal(conflictBox.hidden, true); assert.equal(restartBox.hidden, false); assert.match(status.textContent, /claude を付けました/);
  ok('a conflicting uninspected rule is named; the fix removes it and attaches');
  }

  {
  // An endpoint the provider's rule would make ambiguous: named with what
  // differs and what it allows now; switched to enforce as is, or removed.
  const profiles = [{id: 'iwato-github', label: 'GitHub', note: '', credentials: [{name: 'token', label: 't'}]}];
  let attached = []; let conflict = true; const posts = [];
  const amb = {rule: 'gh', endpoint: 'api.github.com:443', with: '_provider_github_personal', withProvider: {name: 'github-personal', label: 'GitHub'}, details: ['検査のモード: gh は 監査 (audit)、_provider_github_personal は 遮断 (enforce)'],
    host: 'api.github.com', endpointPorts: [443], binaries: ['/usr/bin/gh'], audited: true, fix: 'enforce', allows: [{method: 'GET', path: '/'}, {method: 'GET', path: '/**'}]};
  let ambiguities = [amb];
  const handler = (path, opt) => {
    if (opt?.method === 'POST') {
      posts.push([path, JSON.parse(opt.body)]);
      if (path.endsWith('/providers/attach')) {
        if (conflict) return response({error: 'github-personal を付けると OpenShell に拒否されます…', ambiguities}, 409);
        attached = ['api']; return response({ok: true, restart: false});
      }
      if (path.endsWith('/providers/fix')) { conflict = false; return response({ok: true}); }
    }
    return response({profiles, providers: [{name: 'github-personal', profile: 'iwato-github', keys: ['GH_TOKEN'], attached, applying: []}]});
  };
  const af = await environment({fake: false, status: 'running'}); af.setProviderHandler(handler);
  const menuItem = (card, key) => { let found; const w = (n) => { if (n.dataset?.action === key) found = n; n.children.forEach(w); }; w(card); return found; };
  menuItem(af.card(), 'providers').click(); await flush();
  const panel = af.side('provider-panel'); const [, , , conflictBox, status, list] = panel.children;
  list.children[0].children[1].children[1].click(); await flush();
  assert.equal(conflictBox.hidden, false); assert.match(status.textContent, /github-personal はまだ付けていません/);
  assert.equal(conflictBox.children[1].children[0].textContent, '規則 gh: api.github.com:443 — 検査のモード: gh は 監査 (audit)、_provider_github_personal は 遮断 (enforce) · 今の許可: GET / (ルートだけ), GET /** (すべて)');
  assert.deepEqual(conflictBox.children[2].children.map((b) => b.textContent), ['今の許可のまま遮断に切り替えて付ける', '記録から選んで遮断に切り替える (「ポリシー」タブ)', 'この宛先を規則から外して付ける', 'やめる']);
  conflictBox.children[2].children[0].click(); await flush();
  assert.deepEqual(posts.map((p) => p[0].split('/').pop() + (p[1].mode ? ':' + p[1].mode : '')), ['attach', 'fix:enforce', 'attach'], 'enforce, then attach again');
  assert.match(status.textContent, /github-personal を付けました/);
  // Not fixable by enforcing (another protocol): only removing.
  attached = []; conflict = true; posts.length = 0; ambiguities = [{...amb, fix: '', audited: false, details: ['検査の種類 (protocol): gh は graphql、_provider_github_personal は rest'], allows: [], access: 'read-only'}];
  menuItem(af.card(), 'providers').click(); await flush(); menuItem(af.card(), 'providers').click(); await flush();
  list.children[0].children[1].children[1].click(); await flush();
  assert.deepEqual(conflictBox.children[2].children.map((b) => b.textContent), ['この宛先を規則から外して付ける', 'やめる']);
  assert.match(conflictBox.children[1].children[0].textContent, /今の許可: 読み取りだけ$/);
  conflictBox.children[2].children[0].click(); await flush();
  assert.deepEqual(posts.map((p) => p[0].split('/').pop() + (p[1].mode ? ':' + p[1].mode : '')), ['attach', 'fix:remove', 'attach']);
  ok('an endpoint the provider would make ambiguous is named; it is switched to enforce or removed, then the provider attached');
  }

  {
  // A profile as YAML: Iwato's shipped file or a gateway profile rendered, read-only, with copy; the newest request wins.
  const profiles = [{id: 'iwato-github', label: 'GitHub', note: '', credentials: [{name: 'token', label: 'トークン'}]}];
  const provs = [{name: 'github-personal', profile: 'iwato-github', keys: ['GH_TOKEN'], attached: []}, {name: 'openai', profile: 'openai', keys: ['OPENAI_API_KEY'], attached: []}];
  const shipped = '# comment <b>kept</b>\nid: iwato-github\n';
  const gets = []; const pending = {};
  const yv = await environment({fake: false, status: 'running'});
  yv.setProviderHandler((path, opt) => {
    if (path.startsWith('/api/provider-profiles/')) {
      gets.push(path);
      if (path.endsWith('/iwato-github')) return response({id: 'iwato-github', source: 'iwato', file: 'profiles/iwato-github.yaml', yaml: shipped});
      if (path.endsWith('/openai')) { pending.openai = deferred(); return pending.openai.promise.then(() => response({id: 'openai', source: 'gateway', scope: 'platform', yaml: 'id: openai\n'})); }
      return response({error: 'ゲートウェイにプロファイル nope がありません'}, 404);
    }
    return response({profiles, providers: provs});
  });
  yv.els['provider-button'].listeners.click(); await flush();
  const box = yv.els['provider-yaml']; assert.equal(box.hidden, true);
  const [ghGroup, otherGroup] = yv.els['provider-list'].children;
  assert.equal(otherGroup.children[0].textContent, 'その他');
  const yamlButton = (row) => row.children[1].children.find((b) => b.textContent === 'プロファイルを YAML で見る');
  yamlButton(ghGroup.children[1]).click(); await flush();
  assert.equal(gets.at(-1), '/api/provider-profiles/iwato-github'); assert.equal(box.hidden, false);
  const [head, pre] = box.children;
  assert.equal(pre.className, 'code-field code-readonly provider-yaml-view'); assert.equal(pre.children[0].value, shipped, 'the shipped file verbatim, as text'); assert.equal(pre.children[0].readOnly, true);
  assert.equal(head.children[0].children[0].dataset.source, 'iwato'); assert.equal(head.children[0].children[0].textContent, 'Iwato 同梱');

  head.children[1].children[0].click(); await flush();
  assert.equal(head.children[1].children[0].textContent, 'コピーしました'); assert.deepEqual(yv.copied.at(-1), shipped);
  // A gateway profile, then the form's button while it loads: the later answer wins.
  yamlButton(otherGroup.children[1]).click(); await flush();
  assert.equal(gets.at(-1), '/api/provider-profiles/openai'); assert.equal(box.children[1].textContent, '読み込み中…');
  yv.els['provider-profile-yaml'].listeners.click(); await flush();
  pending.openai.resolve(); await flush();
  assert.equal(box.children[1].children[0].value, shipped, 'a stale answer does not replace the newer one');
  yamlButton(otherGroup.children[1]).click(); await flush(); pending.openai.resolve(); await flush();
  assert.equal(box.children[0].children[0].children[0].dataset.source, 'gateway'); assert.equal(box.children[0].children[0].children[0].textContent, 'ゲートウェイから');
  assert.equal(box.children[1].children[0].value, 'id: openai\n');
  // Errors are text; closing empties the box, as does closing the panel.
  provs.push({name: 'gone', profile: 'nope', keys: [], attached: []});
  yv.els['provider-close'].listeners.click(); assert.equal(box.hidden, true); assert.equal(box.children.length, 0);
  yv.els['provider-button'].listeners.click(); await flush();
  const gone = yv.els['provider-list'].children[1].children.find((n) => n.children?.[0]?.children?.[0]?.textContent === 'gone');
  yamlButton(gone).click(); await flush();
  assert.match(box.children[1].textContent, /YAML を取得できません: ゲートウェイにプロファイル nope がありません/);
  box.children[0].children[1].children[0].click(); assert.equal(box.hidden, true);
  ok('a profile is shown as YAML: the shipped file or the gateway rendering, marked, with copy');
  }


  {
  // The editor's search marks each word's last occurrence, in any case.
  const box = {window: {}, navigator: {languages: ['ja']}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(editorSource, box); const E = box.window.IwatoEditor;
  assert.deepEqual([...E.marks('App web', 'work/app/web/App.js')].sort((a, b) => a - b), [9, 10, 11, 13, 14, 15]);
  assert.deepEqual([...E.marks('  ', 'a')], []);
  for (const [typed, want] of [['./work/iwato/', '/home/dev/work/iwato'], ['~/work', '/home/dev/work'], ['~', '/home/dev'], ['.', '/home/dev'], ['  src ', '/home/dev/src'], ['/tmp/x/../y/', '/tmp/y'], ['/', '/']]) assert.equal(E.folderOf(typed), want);
  assert.deepEqual({...E.lines('a\r\nb\r\n')}, {eol: '\r\n', text: 'a\nb\n'});
  assert.deepEqual({...E.lines('a\nb')}, {eol: '\n', text: 'a\nb'});
  assert.equal(E.lines('a\r\nb\n'), null); assert.equal(E.lines('a\rb'), null);
  ok('the editor keeps a CRLF file\'s endings and refuses mixed ones');
  for (const [file, want] of [['a/main.go', 'go'], ['x.TSX', 'tsx'], ['web/app.js', 'javascript'], ['Dockerfile', 'dockerfile'], ['build.Dockerfile', 'dockerfile'], ['.bashrc', 'shell'], ['Gemfile', 'ruby'], ['Cargo.lock', 'toml'], ['go.mod', ''], ['notes.txt', ''], ['Makefile', ''], ['icon.svg', 'html']]) assert.equal(E.languageOf(file), want, file);
  ok('the editor picks the highlighting by the file name');
  ok('the editor search marks the words it matched');
  }

  {
  // The editor's file list: one folder at a time, folders entered on a
  // click, back, forward and up, files opened and marked, a file opened
  // elsewhere moving the list to its folder, links, the cap, errors,
  // reading the folder again, and the list and the file taking turns on a phone.
  const store = {}; let narrowWidth = false;
  const box = {AbortController, setInterval: () => 0, clearInterval: () => {}, window: {matchMedia: (q) => ({matches: q.includes('max-width') && narrowWidth})}, navigator: {languages: ['ja']}, localStorage: {getItem: (k) => store[k] ?? null, setItem: (k, v) => { store[k] = String(v); }}};
  vm.runInNewContext(i18nSource, box); vm.runInNewContext(editorSource, box); const E = box.window.IwatoEditor;
  assert.deepEqual(E.dirEntries({entries: [{name: '../x', kind: 'file'}, {name: 'a', kind: 'weird'}, {name: 'ok', kind: 'file', size: 3}], total: 1}).entries.map((e) => e.name), ['ok']);
  const fsTree = {
    '/home/dev/work/iwato': {entries: [{name: 'docs', kind: 'dir'}, {name: 'node_modules', kind: 'dir', heavy: true}, {name: 'web', kind: 'dir'}, {name: 'LINK.md', kind: 'symlink', to: 'file'}, {name: 'README.md', kind: 'file', size: 9}, {name: 'broken', kind: 'symlink'}, {name: 'dlink', kind: 'symlink', to: 'dir'}], total: 9, truncated: true},
    '/home/dev/work/iwato/docs': {entries: [{name: 'editor.md', kind: 'file'}], total: 1},
    '/home/dev/work/iwato/web': {entries: [{name: 'app.js', kind: 'file'}], total: 1},
    '/home/dev/work': {entries: [{name: 'iwato', kind: 'dir'}], total: 1},
    '/home/dev': {entries: [{name: 'notes.md', kind: 'file'}], total: 1}
  };
  const calls = [], searches = [], uploads = [], changes = []; let failDir = null, confirmAnswer = true, nameAnswer = null, changeTimeout, changeHeld = null, slowStarted, stopNow, copyAnswer = {};
  let rootAnswer = {path: '/', homeDir: '/home/dev', work: true};
  const api = async (url, options) => {
    if (url.endsWith('/editor/root')) { if (rootAnswer instanceof Error) throw rootAnswer; return rootAnswer; }
    if (url.includes('/editor/upload?')) {
      uploads.push(url); if (options.body.name === 'bad') throw new Error('権限がありません');
      if (options.body.name === 'stop') { stopNow(); return {}; }
      if (options.body.name === 'slow') { options.onUploadProgress(3); slowStarted(); return new Promise((_, no) => options.signal.addEventListener('abort', () => no(new Error('時間切れ')))); }
      return {};
    }
    if (url.includes('/editor/stat?')) { const p = decodeURIComponent(url.split('path=')[1]); if (fsTree[p.slice(0, p.lastIndexOf('/'))]?.entries.some((e) => e.name === p.slice(p.lastIndexOf('/') + 1)) || p.endsWith('/far.txt')) return {size: 1, mtime: 1}; throw Object.assign(new Error('ファイルがありません'), {status: 404}); }
    if (url.includes('/editor/search?')) { searches.push(url); return {results: [], total: 0, entries: 0}; }
    if (/\/editor\/(mkdir|delete|rename|copy)\?/.test(url)) { changes.push(url); changeTimeout = options.timeoutMs; return changeHeld || (url.includes('/copy?') ? copyAnswer : {}); }
    calls.push(url);
    const m = url.match(/\/editor\/(dir|file)\?path=(.*)$/); const p = decodeURIComponent(m[2]);
    if (m[1] === 'file') return {path: p, content: 'text of ' + p, version: 'v'};
    if (p === failDir) { const e = new Error('サンドボックスは停止しています。起動すると開けます'); e.status = 409; throw e; }
    return fsTree[p] || {entries: [], total: 0};
  };
  const element = (tag, className, text) => { const n = new Element(tag); if (className) n.className = className; if (text !== undefined) n.textContent = text; return n; };
  const button = (cls, label, action) => { const n = element('button', 'button ' + cls, label); n.addEventListener('click', action); return n; };
  const panelHeader = (title, ...controls) => { const h = element('div', 'panel-header'); h.append(element('h3', 'panel-title', title), ...controls); return h; };
  // A name asked for (askName) is typed into the dialog's input.
  const Panel = E.panel({element, button, panelHeader, api, askConfirm: async (_, opts) => { if (opts?.details && nameAnswer !== null) opts.details.value = nameAnswer; return confirmAnswer; }});
  store['iwato-editor-dir:dev'] = 'work/iwato'; // relative: taken from the home
  const sandbox = {name: 'dev', status: 'running'};
  const p = new Panel(sandbox);
  assert.equal(p.list.hidden, false, 'the list shows by default');
  assert.equal(calls.length, 0, 'nothing is read while the tab is hidden');
  p.show(); await flush();
  const rows = (panel = p) => panel.listRows.children.map((li) => li.className === 'editor-list-row' ? li.children[0] : li);
  const row = (path, panel = p) => rows(panel).find((r) => r.dataset?.path === path);
  const label = (r) => r.dataset?.path ? r.dataset.kind + ':' + r.children[1].textContent : r.textContent;
  const crumbs = (panel = p) => panel.crumbs.children.filter((c) => c.className.includes('editor-crumb') && !c.className.includes('sep')).map((c) => c.textContent);
  assert.deepEqual(calls, ['/api/sandboxes/dev/editor/dir?path=%2Fhome%2Fdev%2Fwork%2Fiwato']);
  assert.deepEqual(searches, ['/api/sandboxes/dev/editor/search?q=&refresh=1'], 'showing the editor reads the search\'s index');
  {
    // Without a saved folder, ~/work when the sandbox has it; a root other
    // than / gets a note.
    const before = calls.length;
    const q = new Panel({name: 'box', status: 'running'});
    q.show(); await flush();
    assert.equal(q.dir, '/home/dev/work', 'without a saved folder, the editor opens ~/work');
    assert.deepEqual(crumbs(q), ['~', 'work']);
    assert.equal(q.rootNote.hidden, true);
    q.dispose();
    // Without the daemon (OpenShell's SFTP): the server's note, no editor.
    rootAnswer = Object.assign(new Error('このサンドボックスでは「ファイル」を使えません。標準イメージで作り直すと使えます'), {code: 'editor_recreate', status: 409});
    const r = new Panel({name: 'other', status: 'running'});
    r.show(); await flush();
    assert.equal(r.rootNote.hidden, false); assert.match(r.rootNote.textContent, /作り直す/);
    r.dispose();
    rootAnswer = {path: '/home/dev', homeDir: '/home/dev', work: true};
    const h = new Panel({name: 'old', status: 'running'});
    h.show(); await flush();
    assert.equal(h.rootNote.hidden, false); assert.match(h.rootNote.textContent, /作り直す/, 'an older daemon: the home only');
    h.setDir('/home/dev'); h.up();
    assert.equal(h.dir, '/home/dev', 'an older daemon: not above the home'); assert.equal(h.upButton.disabled, true);
    h.dispose();
    rootAnswer = {path: '/', homeDir: '/home/dev', work: true};
    calls.splice(before);
  }
  assert.deepEqual(rows().map(label), ['dir:docs', 'dir:node_modules', 'dir:web', 'link-file:LINK.md', 'file:README.md', 'link-none:broken', 'link-dir:dlink', '多すぎるため 7 個まで表示しています (全部で 9 個)。ファイルを開く (Ctrl+P) で探せます']);
  assert.deepEqual(crumbs(), ['~', 'work', 'iwato']);
  assert.equal(row('/home/dev/work/iwato/broken').disabled, true); assert.equal(row('/home/dev/work/iwato/dlink').disabled, false); assert.equal(row('/home/dev/work/iwato/LINK.md').disabled, false);
  assert.equal(row('/home/dev/work/iwato/node_modules').dataset.heavy, 'true');
  assert.equal(row('/home/dev/work/iwato/README.md').children[3].textContent, '9 B');
  assert(!p.entries().some((b) => b.dataset.path.endsWith('/broken')), 'arrows skip a row that cannot be opened');
  assert.equal(p.backButton.disabled, true);
  // A folder is entered; back, forward and up.
  row('/home/dev/work/iwato/docs').click(); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato/docs'); assert.deepEqual(rows().map(label), ['file:editor.md']);
  assert.equal(store['iwato-editor-dir:dev'], '/home/dev/work/iwato/docs', 'the folder is remembered');
  p.go(-1); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato'); assert.equal(p.forwardButton.disabled, false);
  p.go(1); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato/docs');
  p.up(); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato');
  assert.equal(p.forwardButton.disabled, true, 'a move drops the forward history');
  p.crumbs.children.find((c) => c.textContent === 'work').click(); await flush();
  assert.equal(p.dir, '/home/dev/work', 'a breadcrumb opens its folder');
  p.go(-1); await flush();
  // Pins: a folder's star, the current folder's button, a chip to go back.
  assert.equal(p.pinBar.hidden, true);
  const beside = (path, cls) => p.listRows.children.find((li) => li.children[0]?.dataset?.path === path)?.children.find((c) => c.className.split(' ').includes(cls));
  const star = (path) => beside(path, 'editor-pin');
  assert.equal(star('/home/dev/work/iwato/README.md'), undefined, 'only folders have a star');
  const down = beside('/home/dev/work/iwato/README.md', 'editor-download');
  assert.equal(down.href, '/api/sandboxes/dev/editor/download?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2FREADME.md'); assert.equal(down.download, 'README.md');
  assert.equal(beside('/home/dev/work/iwato/docs', 'editor-download').download, 'docs.zip', 'a folder downloads as a zip');
  star('/home/dev/work/iwato/docs').click();
  p.pinButton.click();
  assert.deepEqual(JSON.parse(store['iwato-editor-pins:dev']), ['/home/dev/work/iwato/docs', '/home/dev/work/iwato']);
  assert.equal(p.pinBar.hidden, false); assert.equal(p.pinButton.getAttribute('aria-pressed'), 'true');
  assert.deepEqual(p.pinBar.children.map((c) => c.children[0].textContent), ['docs', 'iwato']);
  p.pinBar.children[0].children[0].click(); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato/docs', 'a pin opens its folder');
  p.pinBar.children[0].children[1].click();
  assert.deepEqual(JSON.parse(store['iwato-editor-pins:dev']), ['/home/dev/work/iwato']);
  assert.equal(new Panel(sandbox).pins.length, 1, 'pins are remembered');
  p.togglePin('/home/dev/work/iwato'); p.go(-1); await flush();
  // A path typed in.
  p.editDir(true);
  assert.equal(p.folderForm.hidden, false); assert.equal(p.crumbs.hidden, true); assert.equal(p.dirInput.value, '~/work/iwato');
  p.dirInput.value = '/tmp/../tmp/'; p.folderForm.listeners.submit({preventDefault() {}}); await flush();
  assert.equal(p.folderForm.hidden, true);
  assert.equal(p.dir, '/tmp'); assert.deepEqual(crumbs(), ['/', 'tmp']);
  p.go(-1); await flush();
  // A file's path opens the file, its folder in the list.
  p.editDir(true); p.dirInput.value = '~/work/iwato/web/app.js'; p.folderForm.listeners.submit({preventDefault() {}}); await flush();
  assert.equal(p.current?.path, '/home/dev/work/iwato/web/app.js'); assert.equal(p.dir, '/home/dev/work/iwato/web', 'a file\'s path opens it in its folder');
  await p.closeDoc(p.current); p.go(-1); await flush();
  row('/home/dev/work/iwato/node_modules').click(); await flush();
  assert.equal(p.listRows.focused, true, 'an empty folder\'s list takes the keyboard (Ctrl+V pastes into it)'); p.go(-1); await flush();
  row('/home/dev/work/iwato/README.md').click(); await flush();
  assert(calls.includes('/api/sandboxes/dev/editor/file?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2FREADME.md'));
  assert.equal(row('/home/dev/work/iwato/README.md').getAttribute('aria-current'), 'true');
  // Opened as quick open does: the list moves to its folder (Back returns).
  await p.open('/home/dev/work/iwato/web/app.js'); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato/web');
  assert.equal(row('/home/dev/work/iwato/web/app.js').getAttribute('aria-current'), 'true');
  let before = calls.length; p.go(-1); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato');
  assert.deepEqual(calls.slice(before), ['/api/sandboxes/dev/editor/dir?path=%2Fhome%2Fdev%2Fwork%2Fiwato'], 'a folder shown again is read again');
  // The tab shown again reads the folder again.
  before = calls.length; p.hide(); p.show(); await flush();
  assert.deepEqual(calls.slice(before), ['/api/sandboxes/dev/editor/dir?path=%2Fhome%2Fdev%2Fwork%2Fiwato']);
  fsTree['/home/dev/work/iwato'].entries.push({name: 'zz.txt', kind: 'file'});
  p.hide(); p.show(); await flush(); assert(row('/home/dev/work/iwato/zz.txt'), 'a new name shows');
  fsTree['/home/dev/work/iwato'].entries.pop();
  // A failed folder says why and can be read again.
  failDir = '/home/dev/work/iwato/web';
  row('/home/dev/work/iwato/web').click(); await flush();
  const note = rows().find((r) => r.className === 'editor-list-note' && /停止/.test(r.textContent));
  assert(note, 'the error shows in the list'); failDir = null;
  note.children[0].click(); await flush();
  assert(row('/home/dev/work/iwato/web/app.js'), 'read again');
  // A phone: the list, then the file once picked, the list again on the button.
  narrowWidth = true;
  rootAnswer = {path: '/', homeDir: '/home/dev', work: false};
  const r = new Panel({name: 'phone', status: 'running'}); r.show(); await flush();
  assert.equal(r.main.dataset.list, 'open');
  assert.deepEqual(calls.slice(-1), ['/api/sandboxes/phone/editor/dir?path=%2Fhome%2Fdev']);
  row('/home/dev/notes.md', r).click(); await flush();
  assert.equal(r.main.dataset.list, 'closed', 'picking a file shows it');
  assert.equal(r.current?.path, '/home/dev/notes.md');
  r.listButton.click(); await flush();
  assert.equal(r.main.dataset.list, 'open'); assert.equal(r.listButton.getAttribute('aria-expanded'), 'true');
  // A phone's ⋯ menus: a row's (open, download), the address bar's rest.
  const items = () => r.menuItems.children.map((b) => b.textContent);
  r.listRows.children.find((li) => li.children[0]?.dataset?.path === '/home/dev/notes.md').children.find((n) => n.className.split(' ').includes('editor-more')).click();
  assert.equal(r.menuBox.hidden, false); assert.equal(r.menuTitle.textContent, 'notes.md');
  assert.deepEqual([...items()], ['開く', 'ダウンロード', '移動', 'コピー', '名前を変更', '削除', 'パスをコピー', '閉じる']);
  assert.match(r.menuItems.children[1].href, /editor\/download\?path=%2Fhome%2Fdev%2Fnotes\.md$/);
  r.menuItems.children[0].click(); await flush();
  assert.equal(r.menuBox.hidden, true); assert.equal(r.main.dataset.list, 'closed', 'open from the menu shows the file');
  r.listButton.click(); await flush();
  r.navMore.click();
  assert.deepEqual([...items()], ['進む', 'パスを入力', 'このフォルダーをピン留め', '新しいファイル', '新しいフォルダー', '閉じる']);
  assert.equal(r.menuItems.children[0].disabled, true, 'nothing to go forward to');
  r.menuItems.children[2].click();
  assert.deepEqual([...r.pins], ['/home/dev']); assert.equal(r.menuBox.hidden, true);
  r.dispose();
  // Uploads: into the folder shown, a name already there replaced once
  // agreed, nothing outside the home, a failure said.
  p.setDir('/home/dev/work/iwato'); await flush();
  assert.equal(p.uploadButton.disabled, false);
  const item = (path, size = 1) => ({path, file: {name: path.slice(path.lastIndexOf('/') + 1), size}});
  p.upload([item('README.md'), item('new.txt'), item('docs/sub/x.md')], p.dir); await p.uploads;
  assert.deepEqual(uploads.splice(0), ['/api/sandboxes/dev/editor/upload?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2FREADME.md&replace=1', '/api/sandboxes/dev/editor/upload?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2Fnew.txt', '/api/sandboxes/dev/editor/upload?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2Fdocs%2Fsub%2Fx.md&replace=1'], 'a folder already there takes its files in');
  assert.match(p.status.textContent, /アップロードしました \(3 個\)/);
  p.upload([item('far.txt')], p.dir); await p.uploads;
  assert.deepEqual(uploads.splice(0), ['/api/sandboxes/dev/editor/upload?path=%2Fhome%2Fdev%2Fwork%2Fiwato%2Ffar.txt&replace=1'], 'a name the list does not show (past its cap, read since) is asked about too');
  confirmAnswer = false;
  p.upload([item('README.md'), item('other.txt')], p.dir); await p.uploads;
  assert.deepEqual(uploads, [], 'declining the replace uploads nothing'); confirmAnswer = true;
  p.upload(Promise.resolve([item('bad'), item('ok.txt')]), '/home/dev/work/iwato/docs'); await p.uploads;
  assert.equal(uploads.splice(0).length, 2); assert.match(p.status.textContent, /\(1\/2 個\): bad: 権限がありません/);
  // The progress counts the batch's bytes; 中止 stops the batch.
  const slow = new Promise((ok) => { slowStarted = ok; });
  p.upload([item('a.txt'), item('slow', 4), item('c.txt')], '/home/dev/work/iwato/docs'); await slow;
  assert.deepEqual([p.uploadBox.hidden, p.uploadMeter.value, p.uploadMeter.max, p.uploadName.textContent, p.uploadAmount.textContent], [false, 4, 6, 'アップロード中 (2/3): slow', '4 B / 6 B (66%)']);
  p.uploadStop.click(); await p.uploads;
  assert.equal(uploads.splice(0).length, 2, 'the files after 中止 are not sent'); assert.equal(p.status.textContent, 'アップロードを中止しました (1/3 個はアップロード済み)'); assert.equal(p.uploadBox.hidden, true);
  stopNow = () => p.uploadStop.click();
  p.upload([item('stop'), item('c.txt')], '/home/dev/work/iwato/docs'); await p.uploads;
  assert.equal(uploads.splice(0).length, 1, '中止 between two files stops the next'); assert.equal(p.status.textContent, 'アップロードを中止しました (1/2 個はアップロード済み)');
  // New, rename, delete: the server's routes, then the list read again;
  // the open file follows a rename and closes with a delete, a pin goes
  // with its folder; nothing with unsaved changes under it, no name with
  // a slash, nothing new outside the home.
  const q = (s) => encodeURIComponent('/home/dev/work/iwato/' + s);
  p.newButton.click();
  assert.deepEqual([...p.menuItems.children.map((b) => b.textContent)], ['新しいファイル', '新しいフォルダー', '閉じる']);
  assert.equal(p.menuBox.dataset.at, 'point', 'at the button');
  nameAnswer = 'new.txt';
  p.menuItems.children[0].click(); await flush();
  assert.deepEqual(uploads.splice(0), ['/api/sandboxes/dev/editor/upload?path=' + q('new.txt')], 'a new file is an empty upload');
  assert.equal(p.current?.path, '/home/dev/work/iwato/new.txt', 'and opens');
  nameAnswer = 'lib';
  await p.create(true);
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/mkdir?path=' + q('lib')]); assert.equal(p.status.textContent, 'lib を作りました');
  nameAnswer = 'a/b';
  await p.create(true);
  assert.deepEqual(changes, [], 'a name with a slash'); assert.match(p.status.textContent, /\/ を含められません/);
  nameAnswer = 'renamed.txt';
  await p.rename('/home/dev/work/iwato/new.txt'); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/rename?path=' + q('new.txt') + '&to=' + q('renamed.txt')]);
  assert.equal(p.current?.path, '/home/dev/work/iwato/renamed.txt', 'the open file follows the rename');
  assert(!p.docs.some((d) => d.path.endsWith('/new.txt')));
  p.text.dom.value = p.current.content + ' edited'; // typed
  await p.remove('/home/dev/work/iwato/renamed.txt', false);
  assert.deepEqual(changes, [], 'not with unsaved changes'); assert.match(p.status.textContent, /保存していない変更/);
  p.text.dom.value = p.current.content;
  confirmAnswer = false;
  await p.remove('/home/dev/work/iwato/renamed.txt', false);
  assert.deepEqual(changes, [], 'not without the owner\'s yes'); confirmAnswer = true;
  await p.remove('/home/dev/work/iwato/renamed.txt', false); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/delete?path=' + q('renamed.txt')]);
  assert(!p.docs.some((d) => d.path.endsWith('/renamed.txt')), 'its tab closes');
  p.togglePin('/home/dev/work/iwato/docs/sub');
  await p.remove('/home/dev/work/iwato/docs', true);
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/delete?path=' + q('docs')]); assert(!p.pins.includes('/home/dev/work/iwato/docs/sub'), 'a pin under it goes');
  assert(changeTimeout >= 3600 * 1000, 'a big folder\'s delete is waited for, not given up after the usual 20 s');
  // While it runs, the status says so and other changes wait.
  let release; changeHeld = new Promise((ok) => { release = () => ok({}); });
  const deleting = p.remove('/home/dev/work/iwato/web', true); await flush();
  assert.equal(p.status.textContent, 'web を削除しています…');
  await p.remove('/home/dev/work/iwato/web', true); await p.rename('/home/dev/work/iwato/README.md'); await p.create(false);
  assert.equal(changes.splice(0).length, 1, 'one change at a time'); assert.match(p.status.textContent, /web の操作が終わるまで/);
  changeHeld = null; release(); await deleting;
  assert.equal(p.status.textContent, 'web を削除しました');
  // Move and copy: the row's menu holds it and the bar (or Ctrl+V) puts
  // it in the folder shown (its row marked while the menu is open); a
  // move follows the open file (the list staying where it is), lets go,
  // and is moved back from the status; a copy takes the server's name and stays
  // held; nothing into itself or where it already is. A row dragged onto
  // a folder moves, or copies with Ctrl or Alt; files from elsewhere are
  // uploads.
  await p.open('/home/dev/work/iwato/README.md'); await flush();
  p.setDir('/home/dev/work/iwato'); await flush();
  const rowOf = (name) => p.listRows.children.find((li) => li.children[0]?.dataset?.path === '/home/dev/work/iwato/' + name);
  rowOf('README.md').children.find((c) => c.className.includes('editor-more')).click();
  assert.deepEqual([...p.menuItems.children.map((b) => b.textContent)], ['開く', 'ダウンロード', '移動', 'コピー', '名前を変更', '削除', 'パスをコピー', '閉じる']);
  assert(rowOf('README.md').className.includes('editor-menu-for'), 'the row the menu is for is marked');
  p.menuItems.children[2].click(); await flush();
  assert(!rowOf('README.md').className.includes('editor-menu-for'), 'and no longer once it closes');
  assert.equal(p.clipBar.hidden, false); assert.equal(p.clipText.textContent, 'README.md を移動します。移動先のフォルダーを開いて「ここに移動」を押してください');
  assert.equal(p.clipHere.disabled, true, 'not where it already is'); assert.equal(p.clipHere.title, 'README.md はもうこのフォルダーにあります');
  p.setDir('/home/dev/work/iwato/docs'); await flush();
  assert.equal(p.clipHere.disabled, false);
  p.clipHere.click(); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/rename?path=' + q('README.md') + '&to=' + q('docs/README.md')]);
  assert.equal(p.current?.path, '/home/dev/work/iwato/docs/README.md', 'the open file follows the move');
  assert.equal(p.clipBar.hidden, true, 'a move lets go');
  assert.equal(p.status.children[0].textContent, 'README.md を ~/work/iwato/docs に移動しました ');
  p.status.children[1].click(); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/rename?path=' + q('docs/README.md') + '&to=' + q('README.md')], 'moved back');
  assert.equal(p.current?.path, '/home/dev/work/iwato/README.md'); assert.equal(p.dir, '/home/dev/work/iwato/docs', 'the list stays where it was');
  p.tabs.children.find((tab) => tab.children[0].title.startsWith('~/work/iwato/README.md')).children[0].click(); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato', 'a file\'s tab shows its folder in the list');
  p.setDir('/home/dev/work/iwato/docs'); await flush();
  const mouse = (button) => { const ev = {button, prevented: false, preventDefault() { this.prevented = true; }}; p.root.listeners.mouseup(ev); return ev.prevented; };
  assert.equal(mouse(3), true); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato', 'the mouse\'s back button goes back in the folders, not in the browser');
  assert.equal(mouse(4), true); await flush();
  assert.equal(p.dir, '/home/dev/work/iwato/docs', 'and its forward button forward');
  assert.equal(mouse(0), false, 'other buttons are left alone');
  p.tabs.children.find((tab) => tab.children[0].title.startsWith('~/work/iwato/README.md')).listeners.auxclick({button: 1, preventDefault() {}}); await flush();
  assert(!p.docs.some((d) => d.path === '/home/dev/work/iwato/README.md'), 'a middle click closes a tab');
  await p.open('/home/dev/work/iwato/README.md'); await flush();
  p.setDir('/home/dev/work/iwato/docs'); await flush();
  p.setClip('copy', '/home/dev/work/iwato/web');
  assert.equal(p.clipHere.textContent, 'ここにコピー');
  p.setDir('/home/dev/work/iwato'); await flush();
  copyAnswer = {path: '/home/dev/work/iwato/web (2)'};
  p.listKey({key: 'v', ctrlKey: true, preventDefault() {}}); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/copy?path=' + q('web') + '&to=' + q('web')]);
  assert.equal(p.status.textContent, 'web を ~/work/iwato/web (2) にコピーしました'); assert.equal(p.clipBar.hidden, false, 'a copy stays held');
  p.setDir('/home/dev/work/iwato/web'); await flush();
  assert.equal(p.clipHere.disabled, true); assert.equal(p.clipHere.title, 'フォルダーをその中へは移動もコピーもできません');
  p.listKey({key: 'Escape', preventDefault() {}});
  assert.equal(p.clipBar.hidden, true, 'Esc lets go');
  p.setDir('/home/dev/work/iwato'); await flush();
  const drag = (extra) => ({dataTransfer: {types: [extra.files ? 'Files' : 'application/x-iwato-path'], dropEffect: ''}, ctrlKey: false, altKey: false, preventDefault() {}, ...extra});
  p.dragging = '/home/dev/work/iwato/README.md';
  const over = (ev, dir) => [p.dragOver(ev, dir), ev.dataTransfer.dropEffect];
  assert.deepEqual(over(drag({}), '/home/dev/work/iwato/docs'), [true, 'move']);
  assert.deepEqual(over(drag({ctrlKey: true}), '/home/dev/work/iwato/docs'), [true, 'copy']);
  assert.deepEqual(over(drag({}), '/home/dev/work/iwato'), [true, 'none'], 'a move where it already is');
  assert.deepEqual(over(drag({altKey: true}), '/home/dev/work/iwato'), [true, 'copy'], 'a copy beside it');
  assert.deepEqual(over(drag({}), '/etc'), [true, 'none'], 'not outside the home');
  assert.deepEqual(over(drag({files: true}), '/home/dev/work/iwato/docs'), [false, ''], 'files from elsewhere are uploads');
  assert.equal(p.dragDrop(drag({}), '/home/dev/work/iwato/docs'), true); await flush();
  assert.deepEqual(changes.splice(0), ['/api/sandboxes/dev/editor/rename?path=' + q('README.md') + '&to=' + q('docs/README.md')]);
  assert.equal(p.dragging, null);
  // A copy that fails midway: the folder is read again, showing what it
  // copied.
  p.setDir('/home/dev/work/iwato'); await flush();
  const readBefore = calls.length;
  changeHeld = Promise.reject(Object.assign(new Error('権限がありません'), {status: 403})); changeHeld.catch(() => {});
  await p.transfer('copy', '/home/dev/work/iwato/web', '/home/dev/work/iwato'); await flush();
  changeHeld = null; changes.splice(0);
  assert.equal(p.status.textContent, '権限がありません');
  assert(calls.slice(readBefore).includes('/api/sandboxes/dev/editor/dir?path=' + encodeURIComponent('/home/dev/work/iwato')), 'the folder is read again');
  nameAnswer = null;
  p.setDir('/'); await flush();
  assert.equal(p.newButton.disabled, true, 'nothing new outside the home');
  p.setDir('/home/dev/work/iwato'); await flush();
  // A drop's folders: the files in them with their paths from the drop.
  const fileEntry = (name) => ({isFile: true, name, file: (ok) => ok({name})});
  const dirEntry = (name, kids) => ({isDirectory: true, name, createReader: () => { let read = false; return {readEntries: (ok) => { ok(read ? [] : kids); read = true; }}; }});
  assert.deepEqual([...(await E.dropped([fileEntry('a.txt'), dirEntry('proj', [fileEntry('b.txt'), dirEntry('src', [fileEntry('c.go')]), dirEntry('empty', [])])])).map((i) => i.path)], ['a.txt', 'proj/b.txt', 'proj/src/c.go']);
  p.upload([item('x')], '/tmp'); await p.uploads;
  assert.deepEqual(uploads, []); assert.equal(p.status.textContent, 'ホームの外は読み取り専用です');
  p.setDir('/etc'); await flush();
  assert.equal(p.uploadButton.disabled, true, 'no upload outside the home');
  p.dispose();
  ok('the editor\'s list shows one folder, moves back, forward and up, opens and marks files, takes turns with the file on a phone, uploads and downloads');
  }

  {
  // The Tailscale guide (web/guide.js): offered at the top until put off,
  // where/what/why per step, the key and the owners checked inline, joining
  // then the phone's sign-in QR, and the last step only when this PC reaches
  // the tailnet's page.
  const ge = await environment({fake: false});
  ge.document.body = new Element('body');
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  let settings = {provider: 'local', listen: '127.0.0.1:17600', tag: 'tag:iwato', hostnamePrefix: 'iwato-', owners: [], suggestedOwners: [], defaults: {tag: 'tag:iwato', hostnamePrefix: 'iwato-'}, secret: {set: false}, status: {state: 'on'}, nodes: [], admin: null};
  const posts = [];
  ge.setIngressHandler((path, opt) => {
    if (opt?.method === 'POST') {
      const body = JSON.parse(opt.body); posts.push({path, body});
      if (path === '/api/ingress') settings = {...settings, provider: 'tailscale', owners: body.owners, tailnetOnly: body.tailnetOnly};
      return response({ok: true});
    }
    if (path === '/api/ingress/reach') return response({url: 'https://iwato.tail0000.ts.net/', reachable: true});
    if (settings.provider === 'tailscale') return response({...settings, admin: {hostname: 'iwato', url: 'https://iwato.tail0000.ts.net/', state: 'connected'}});
    return response(settings);
  });
  // The offer shows to the owner; あとで puts it off in this browser.
  assert.equal(ge.els['tailscale-offer'].hidden, false, 'the offer shows while Tailscale is not set up');
  ge.els['tailscale-offer-start'].click(); await flush();
  assert.equal(ge.els['tailscale-offer'].hidden, true);
  const dialog = () => walk(ge.document.body, (n) => n.className.includes('guide-dialog'))[0];
  const textOf = (n) => walk(n, () => true).map((x) => x.textContent || '').join(' ');
  const press = async (label) => { walk(dialog(), (n) => n.tagName === 'button' && n.textContent === label)[0].click(); await flush(); await flush(); };
  assert(dialog(), 'the guide opens'); assert.match(textOf(dialog()), /1 \/ 5/); assert.match(textOf(dialog()), /tailscale\.com\/download/);
  assert.doesNotMatch(textOf(dialog()), /なぜ必要か/, 'no why on the obvious step');
  await press('次へ'); assert.match(textOf(dialog()), /2 \/ 5/); assert.match(textOf(dialog()), /console\.tailscale\.com\/admin\/dns/); assert.match(textOf(dialog()), /なぜ必要か/);
  await press('次へ'); assert.match(textOf(dialog()), /"tag:iwato": \["autogroup:admin"\]/); assert.match(textOf(dialog()), /grant を消している場合だけ[\s\S]*"dst": \["tag:iwato"\]/, 'the grants for a tailnet without the default grant');
  await press('次へ'); assert.match(textOf(dialog()), /trust-credentials/); assert.match(textOf(dialog()), /auth key \(tskey-auth-…: Reusable・Pre-approved・tag tag:iwato[\s\S]*最長 90 日/, 'the auth key and its expiry');
  const secret = walk(dialog(), (n) => n.type === 'password')[0];
  assert.equal(walk(dialog(), (n) => n.textContent === '次へ')[0].disabled, true, 'next waits for a key');
  secret.value = 'nope'; secret.listeners.input(); await press('次へ');
  assert.match(textOf(dialog()), /tskey-client-… で始まる値/); assert.equal(posts.length, 0);
  secret.value = 'tskey' + '-client-k1-0123456789'; secret.listeners.input(); await press('次へ');
  assert.equal(posts[0].path, '/api/ingress/secret'); assert.match(textOf(dialog()), /5 \/ 5/);
  // Owners: empty is refused inline; つなぐ saves, joins, then shows the QR.
  await press('つなぐ'); assert.match(textOf(dialog()), /ログイン名を 1 つ以上/); assert.equal(posts.length, 1);
  walk(dialog(), (n) => n.tagName === 'textarea')[0].value = 'alice@github';
  walk(dialog(), (n) => n.tagName === 'button' && n.textContent === 'つなぐ')[0].click(); await flush();
  assert.deepEqual(posts[1], {path: '/api/ingress', body: {provider: 'tailscale', tag: 'tag:iwato', hostnamePrefix: 'iwato-', owners: ['alice@github'], tailnetOnly: false}});
  assert.match(textOf(dialog()), /参加しています/);
  for (const [id, timer] of [...ge.timeouts]) if (timer.ms === 2000) { ge.timeouts.delete(id); timer.fn(); }
  for (let i = 0; i < 6; i++) await flush();
  assert(walk(dialog(), (n) => n.className === 'guide-qr')[0]?.src.startsWith('data:image/png'), 'the phone gets a sign-in QR');
  assert.match(textOf(dialog()), /5 \/ 6/, 'reachable: the last step joins');
  await press('次へ'); assert.match(textOf(dialog()), /一本化する/); assert.match(textOf(dialog()), /あとで「設定」から戻せます/);
  await press('完了'); assert.equal(dialog(), undefined, 'done closes'); assert.equal(posts.length, 2, 'keeping both saves nothing more');
  ge.els['tailscale-offer-later'].click(); assert.equal(ge.stored.get('iwato-ts-offer'), 'later');
  ok('the Tailscale guide: offer, steps with where/what/why, inline checks, joining with a QR, the reachable-only last step');
  }

  {
  // The editor's image preview: an image by its name (no text read), a file
  // the server says is not text tried as an image, read only, fit or 100 %,
  // a non-image binary refused without a tab, an SVG opened as text.
  const watchers = [];
  const box = {setInterval: (fn, ms) => watchers.push({fn, ms}), clearInterval: () => {}, window: {}, navigator: {languages: ['ja']}, performance: {getEntriesByName: () => [{decodedBodySize: 3072}]}};
  vm.runInNewContext(i18nSource, box); vm.runInNewContext(editorSource, box); const E = box.window.IwatoEditor;
  assert.equal(E.imageName('a/B.PNG'), true); assert.equal(E.imageName('a.svg'), true); assert.equal(E.imageName('png'), false);
  const calls = []; const imgs = []; let mtime = 1;
  const fail = (status, message) => { const e = new Error(message); e.status = status; return e; };
  const api = async (url, options = {}) => {
    calls.push((options.method || 'GET') + ' ' + url);
    const m = url.match(/\/editor\/(dir|file|raw|stat)\?path=([^&]*)/); const p = m && decodeURIComponent(m[2]);
    if (m?.[1] === 'dir') return {entries: [], total: 0};
    if (m?.[1] === 'stat') return {size: 3072, mtime};
    if (m?.[1] === 'raw') throw fail(415, 'テキストでも画像でもない (バイナリの) ファイルは開けません');
    if (p === 'bin/tool' || p === 'shot') throw fail(415, 'テキストではない (バイナリの) ファイルは開けません');
    return {path: p, content: 'text of ' + p, version: 'v'};
  };
  const element = (tag, className, text) => { const n = new Element(tag); if (className) n.className = className; if (text !== undefined) n.textContent = text; if (tag === 'img') imgs.push(n); return n; };
  const button = (cls, label, action) => { const n = element('button', 'button ' + cls, label); n.addEventListener('click', action); return n; };
  const panelHeader = (title, ...controls) => { const h = element('div', 'panel-header'); h.append(element('h3', 'panel-title', title), ...controls); return h; };
  const Panel = E.panel({element, button, panelHeader, api, askConfirm: async () => true});
  const p = new Panel({name: 'dev', status: 'running'}); p.show(); await flush();
  const settle = async (ok = true) => { await flush(); const img = imgs[imgs.length - 1]; if (ok) { img.naturalWidth = 48; img.naturalHeight = 32; img.listeners.load(); } else img.listeners.error(); await flush(); return img; };
  let opening = p.open('web/icon.png'); const icon = await settle(); await opening;
  assert(!calls.some((c) => c.includes('/editor/file')), 'an image by its name is not read as text');
  assert.equal(icon.src, '/api/sandboxes/dev/editor/raw?path=web%2Ficon.png&n=1');
  assert.equal(p.current.image, true); assert.equal(p.text.hidden, true); assert.equal(p.image.hidden, false);
  assert.equal(p.imageBox.children[0], icon); assert.equal(p.imageMeta.textContent, '48 × 32 px · 3.0 KB');
  assert.equal(p.image.dataset.fit, 'fit'); assert.equal(p.imageText.hidden, true);
  assert.equal(p.saveButton.disabled, true); assert.equal(p.unsaved(), false);
  await p.save(); assert(!calls.some((c) => c.startsWith('POST')), 'an image is not saved'); assert.match(p.status.textContent, /保存はできません/);
  p.imageFit.click(); assert.equal(p.image.dataset.fit, 'actual'); assert.equal(p.imageFit.textContent, '全体を表示');
  icon.click(); assert.equal(p.image.dataset.fit, 'fit');
  // Reload reads it again (a new URL).
  opening = p.reload(); const again = await settle(); await opening;
  assert.equal(again.src, '/api/sandboxes/dev/editor/raw?path=web%2Ficon.png&n=2'); assert.equal(p.imageBox.children[0], again);
  // The image shown follows its file: unchanged, nothing is read; changed, it reloads.
  const watch = watchers.find((w) => w.ms === 3000); assert(watch, 'the shown image is checked every 3 s');
  const raws = () => imgs.length; const before = raws();
  await watch.fn(); await flush(); assert.equal(raws(), before, 'an unchanged file is not read again');
  mtime = 2; const watching = watch.fn(); const changed = await settle(); await watching;
  assert.equal(raws(), before + 1, 'a changed file reloads'); assert.equal(p.imageBox.children[0], changed);
  await watch.fn(); await flush(); assert.equal(raws(), before + 1, 'once');
  // A text file, then back to the image.
  await p.open('README.md'); assert.equal(p.text.hidden, false); assert.equal(p.image.hidden, true); assert.equal(p.text.value, 'text of README.md'); assert.equal(p.saveButton.disabled, false);
  p.switchTo(p.docs[0]); assert.equal(p.text.hidden, true); assert.equal(p.image.hidden, false);
  // Not text by its content: tried as an image.
  opening = p.open('shot'); await settle(); await opening;
  assert.equal(p.current.path, 'shot'); assert.equal(p.current.image, true);
  // Neither text nor image: a tab that says why, in place of the content.
  const tabs = p.docs.length;
  opening = p.open('bin/tool'); await settle(false); await opening;
  assert.equal(p.docs.length, tabs + 1); assert.match(p.blockedText.textContent, /テキストでも画像でもない \(バイナリ/);
  assert.equal(p.blockedView.hidden, false); assert.equal(p.text.hidden, true); assert.equal(p.image.hidden, true); assert.equal(p.saveButton.disabled, true);
  await p.closeDoc(p.current); assert.equal(p.blockedView.hidden, true);
  assert(calls.includes('GET /api/sandboxes/dev/editor/raw?path=bin%2Ftool&n=5'), 'the route says why it did not load');
  // An SVG can be opened as text instead.
  opening = p.open('logo.svg'); await settle(); await opening;
  assert.equal(p.imageText.hidden, false);
  await p.openAsText(); assert.equal(p.current.image, undefined); assert.equal(p.text.value, 'text of logo.svg'); assert.equal(p.docs.filter((d) => d.path === 'logo.svg').length, 1);
  // Closing the last tabs hides the preview.
  for (const d of [...p.docs]) await p.closeDoc(d);
  assert.equal(p.image.hidden, true); assert.equal(p.text.hidden, true); assert.equal(p.empty.hidden, false);
  p.dispose();
  ok('the editor previews images read only (by name or when not text), refuses other binaries, and opens an SVG as text');
  }

  {
  // The editor's Markdown preview: the view switch shows for a .md file
  // only, and the choice is remembered (no bundle here: the iframe gets a
  // failure page, never the file's HTML).
  const store = {};
  const box = {setInterval: () => 0, clearInterval: () => {}, window: {}, navigator: {languages: ['ja']}, localStorage: {getItem: (k) => store[k] ?? null, setItem: (k, v) => { store[k] = String(v); }}};
  vm.runInNewContext(i18nSource, box); vm.runInNewContext(editorSource, box); const E = box.window.IwatoEditor;
  assert.equal(E.relativeTo('/w/docs/a.md', '../web/i.png?x#y'), '/w/web/i.png'); assert.equal(E.relativeTo('/a.md', '../x.png'), ''); assert.equal(E.relativeTo('/a.md', 'https://x/y.png'), ''); assert.equal(E.relativeTo('/a.md', '/etc/x.png'), ''); assert.equal(E.relativeTo('/d/a.md', 'my%20pic.png'), '/d/my pic.png');
  const api = async (url) => { const p = decodeURIComponent(url.match(/path=([^&]*)/)?.[1] || ''); return url.includes('/editor/dir') ? {entries: [], total: 0} : {path: p, content: '# t\n<script>x</script>\n', version: 'v'}; };
  const element = (tag, className, text) => { const n = new Element(tag); if (className) n.className = className; if (text !== undefined) n.textContent = text; return n; };
  const button = (cls, label, action) => { const n = element('button', 'button ' + cls, label); n.addEventListener('click', action); return n; };
  const panelHeader = (title, ...controls) => { const h = element('div', 'panel-header'); h.append(element('h3', 'panel-title', title), ...controls); return h; };
  const p = new (E.panel({element, button, panelHeader, api, askConfirm: async () => true}))({name: 'dev', status: 'running'}); p.show(); await flush();
  await p.open('main.go'); assert.equal(p.viewSwitch.hidden, true, 'no view switch for a non-Markdown file'); assert.equal(p.preview.hidden, true);
  await p.open('docs/README.md'); assert.equal(p.viewSwitch.hidden, false, 'a .md file has the view switch');
  assert.equal(p.viewButtons.map((b) => b.textContent).join(' '), 'テキスト プレビュー 両方'); assert.equal(p.viewButtons[0].getAttribute('aria-pressed'), 'true'); assert.equal(p.preview.hidden, true);
  assert.equal(p.preview.getAttribute('sandbox'), 'allow-popups allow-popups-to-escape-sandbox');
  p.viewButtons[1].click(); await flush();
  assert.equal(store['iwato-editor-view'], 'preview'); assert.equal(p.body.dataset.mode, 'preview'); assert.equal(p.preview.hidden, false);
  assert(!p.preview.srcdoc.includes('<script>'), 'the file\'s raw HTML never reaches the iframe unescaped');
  p.switchTo(p.docs[0]); assert.equal(p.viewSwitch.hidden, true); assert.equal(p.body.dataset.mode, 'text'); assert.equal(p.preview.hidden, true);
  await p.open('notes.markdown'); assert.equal(p.body.dataset.mode, 'preview', 'the choice holds for the next Markdown file');
  p.dispose();
  ok('the editor offers a Markdown preview for .md files only and remembers the view');
  }

  {
  // Files: the addresses each OS takes (pure helpers).
  const box = {window: {}, URL, navigator: {languages: ['ja']}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(filesSource, box); const F = box.window.IwatoFiles;
  assert.equal(F.davURL('https://box.tail0000.ts.net', 'dev'), 'https://box.tail0000.ts.net/dav/dev/');
  assert.equal(F.davURL('http://127.0.0.1:17600/', 'dev', 'tok'), 'http://127.0.0.1:17600/dav/tok/dev/');
  assert.equal(F.uncPath('https://box.tail0000.ts.net', 'dev'), '\\\\box.tail0000.ts.net@SSL\\dav\\dev');
  assert.equal(F.uncPath('https://box.tail0000.ts.net:8443', 'dev'), '\\\\box.tail0000.ts.net@SSL@8443\\dav\\dev');
  assert.equal(F.uncPath('http://127.0.0.1:17600', 'dev', 'tok'), '\\\\127.0.0.1@17600\\dav\\tok\\dev');
  assert.equal(F.uncPath('http://127.0.0.1:17600', '', 'tok'), '\\\\127.0.0.1@17600\\dav\\tok');
  assert.equal(F.ago('', 0), '未使用'); assert.equal(F.ago('2026-01-01T00:00:00Z', Date.parse('2026-01-01T00:03:30Z')), '3 分前');
  ok('files: WebDAV URLs and Windows paths for the tailnet and this PC');
  }

  {
  // Files tab: the guide's offer until a key sees this sandbox; the WebDAV
  // guide makes the key (Windows: a secret URL of every sandbox), shows it
  // once and waits for its first use; the settings list every key with revoke.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const keys = [{id: 'iwato-k3f9x2', name: '<img src=x onerror=alert(1)>', kind: 'password', sandbox: 'other', readOnly: false, lastUsed: ''}];
  const posts = [];
  let publicOrigin = 'https://box.tail0000.ts.net';
  const fe = await environment({fake: false, status: 'running'});
  fe.document.body = new Element('body');
  fe.setFilesHandler((path, opt) => {
    if (opt?.method === 'POST') {
      posts.push({path, body: opt.body ? JSON.parse(opt.body) : null, csrf: opt.headers['X-CSRF-Token']});
      if (path === '/api/files/keys') { const b = JSON.parse(opt.body); const key = {id: 'iwato-new' + posts.length, name: b.name, kind: b.kind, sandbox: b.sandbox, readOnly: b.readOnly, lastUsed: ''}; keys.push(key); return response({key, secret: 's'.repeat(52)}); }
      const id = decodeURIComponent(path.split('/')[4]); keys.splice(keys.findIndex((k) => k.id === id), 1); return response({ok: true});
    }
    return response({keys, publicOrigin, localOrigin: 'http://127.0.0.1:17600', available: true});
  });
  const tab = walk(fe.card(), (n) => n.dataset?.view === 'files')[0];
  assert(tab, 'a files tab'); tab.click(); await flush();
  const panel = fe.side('files-panel'); assert.equal(panel.hidden, false); assert.equal(fe.card().dataset.tab, 'files');
  assert.match(walk(panel, (n) => n.className === 'files-state')[0].textContent, /ネットワークドライブ/);
  assert.equal(walk(panel, (n) => n.className === 'files-offer').length, 1, 'no key sees this sandbox: the offer');
  const dialog = () => walk(fe.document.body, (n) => n.className.includes('guide-dialog'))[0];
  const textOf = (n) => walk(n, () => true).map((x) => x.textContent || '').join(' ');
  const press = async (label) => { walk(dialog(), (n) => n.tagName === 'button' && n.textContent === label)[0].click(); for (let i = 0; i < 4; i++) await flush(); };
  walk(panel, (n) => n.textContent === 'ガイドを始める')[0].click(); for (let i = 0; i < 3; i++) await flush();
  assert.match(textOf(dialog()), /1 \/ 4/); assert.match(textOf(dialog()), /Windows のエクスプローラー/);
  await press('次へ');
  assert.equal(walk(dialog(), (n) => n.tagName === 'input' && n.type === 'text')[0].value, 'この PC');
  assert.match(textOf(dialog()), /api だけに限る/, 'from a sandbox: limiting to it is offered');
  await press('次へ');
  assert.deepEqual(posts[0], {path: '/api/files/keys', body: {name: 'この PC', kind: 'url', sandbox: '', readOnly: false}, csrf: 'csrf123'});
  const values = () => walk(dialog(), (n) => n.className === 'text-input files-value').map((n) => n.value);
  assert.deepEqual(values(), ['\\\\127.0.0.1@17600\\dav\\' + 's'.repeat(52)], 'every sandbox: the root of the secret URL');
  assert.match(textOf(dialog()), /サンドボックスごとのフォルダーが並びます/); assert.match(textOf(dialog()), /今だけ表示されます/);
  // Back, read only: the key is replaced, not added.
  await press('戻る');
  walk(dialog(), (n) => n.type === 'radio')[1].checked = true; walk(dialog(), (n) => n.type === 'radio')[1].listeners.change();
  await press('次へ');
  assert.equal(posts[1].body.readOnly, true); assert.equal(posts[2].path, '/api/files/keys/iwato-new1/revoke', 'the first key is revoked');
  await press('次へ');
  const done = () => walk(dialog(), (n) => n.tagName === 'button' && n.textContent === '完了')[0];
  assert.equal(done().disabled, true, 'waits for the first use'); assert.match(textOf(dialog()), /待っています/);
  keys.at(-1).lastUsed = new Date().toISOString(); keys.at(-1).lastClient = 'Microsoft-WebDAV-MiniRedir';
  for (const [id, timer] of [...fe.timeouts]) if (timer.ms === 3000) { fe.timeouts.delete(id); timer.fn(); }
  for (let i = 0; i < 4; i++) await flush();
  assert.match(textOf(dialog()), /「この PC」が使われました \(Microsoft-WebDAV-MiniRedir\)/); assert.equal(done().disabled, false);
  await press('完了'); assert.equal(dialog(), undefined);
  assert.equal(walk(panel, (n) => n.className === 'files-offer').length, 0, 'a key sees it: the devices instead');
  const row = walk(panel, (n) => n.className === 'volume-row files-key');
  assert.equal(row.length, 1); assert.match(textOf(row[0]), /この PC.*すべて · 読み取り専用/);
  assert.equal(walk(panel, (n) => n.textContent === '取り消す').length, 0, 'revoking is in the settings');
  // A phone without the tailnet's address: the Tailscale guide instead.
  publicOrigin = '';
  walk(panel, (n) => n.textContent === '別の端末も追加')[0].click(); for (let i = 0; i < 3; i++) await flush();
  assert.match(textOf(dialog()), /先に Tailscale の設定が要ります/);
  walk(dialog(), (n) => n.type === 'radio')[2].checked = true; walk(dialog(), (n) => n.type === 'radio')[2].listeners.change();
  await press('次へ'); for (let i = 0; i < 3; i++) await flush();
  assert.match(textOf(dialog()), /Tailscale でつなぐ/, 'the Tailscale guide opens'); assert.equal(posts.length, 3, 'no key made');
  walk(dialog(), (n) => n.textContent === 'やめる')[0].click();
  // The settings: every key, revoke asks first.
  fe.els['settings-button'].click(); for (let i = 0; i < 3; i++) await flush();
  const settingsRows = walk(fe.els['settings-body'], (n) => n.className === 'volume-row files-key');
  assert.equal(settingsRows.length, 2); assert.equal(settingsRows[0].children[0].children[0].textContent, keys[0].name, 'a name is text');
  assert.match(textOf(settingsRows[0]), /ID iwato-k3f9x2 · other · 読み書き · 未使用/);
  fe.setConfirm(true);
  walk(settingsRows[0], (n) => n.textContent === '取り消す')[0].click(); await flush(); await flush();
  assert.match(fe.confirmations.at(-1), /を取り消しますか/); assert.equal(posts.at(-1).path, '/api/files/keys/iwato-k3f9x2/revoke');
  // Stopped: the tab stays and says so.
  fe.sandbox.status = 'stopped'; await fe.tickPoll();
  assert.equal(fe.card().dataset.tab, 'files', 'the files tab stays for a stopped sandbox');
  assert.match(walk(panel, (n) => n.className === 'files-state')[0].textContent, /停止中/);
  ok('files: the guide offer, the WebDAV guide (key made once, shown once, first use awaited), Tailscale first for a phone, keys revoked in the settings');
  }
  {
  // Ingress: the helpers (snippets, owners, sanitized views).
  const box = {window: {}}; vm.runInNewContext(ingressSource, box); const I = box.window.IwatoIngress;
  assert.equal(I.tagOwnersSnippet('tag:iwato'), '"tagOwners": {\n  "tag:iwato": ["autogroup:admin"]\n}');
  assert.match(I.grantsSnippet('tag:x'), /"dst": \["tag:x"\]/);
  assert.deepEqual([...I.parseOwners(' alice@github\nbob@github, ALICE@github  ')], ['alice@github', 'bob@github']);
  const v = I.portsView({ports: [{port: 5173, url: 'javascript:alert(1)'}, {port: 3000, url: 'https://iwato-dev.tail0000.ts.net:3000/'}, {port: 0}, {port: 'x'},
    {port: 8000, url: 'http://8000.dev.localhost:17600/'}, {port: 8001, url: 'http://8001.dev.evil.example:17600/'}, {port: 8002, url: 'http://evil.example/'}]});
  assert.deepEqual(v.ports.map((p) => [p.port, p.url]), [[5173, ''], [3000, 'https://iwato-dev.tail0000.ts.net:3000/'], [8000, 'http://8000.dev.localhost:17600/'], [8001, ''], [8002, '']], 'only https node URLs and this PC\'s *.localhost become links');
  assert.equal(I.settingsView({}).provider, 'local', 'local by default');
  assert.equal(I.settingsView({provider: 'cloud'}).provider, 'local');
  ok('ingress: tagOwners and grants snippets, owners parsing, only https and *.localhost links kept');
  }

  {
  // 設定: the Tailscale settings, prefilled owners, the secret sent once, setup steps with copy.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const posts = [];
  let settings = {provider: 'local', listen: '127.0.0.1:17600', tag: 'tag:iwato', hostnamePrefix: 'iwato-', owners: [], defaults: {tag: 'tag:iwato', hostnamePrefix: 'iwato-'}, suggestedOwners: ['alice@github'], secretEnv: 'IWATO_TS_AUTHKEY',
    secret: {set: false, storage: 'dpapi'}, status: {state: 'off', message: '公開していません'}, nodes: [{sandbox: 'api', hostname: 'iwato-api', state: 'off'}]};
  const se = await environment({fake: false, status: 'running'});
  se.setIngressHandler((path, opt) => {
    if (opt?.method === 'POST') {
      const body = JSON.parse(opt.body); posts.push({path, body, csrf: opt.headers['X-CSRF-Token']});
      if (path === '/api/ingress/secret') settings = {...settings, secret: {set: true, source: 'file', kind: 'oauth', hint: 'tskey' + '-client-…WXYZ', storage: 'dpapi'}};
      if (path === '/api/ingress') settings = {...settings, provider: body.provider, owners: body.owners, status: {state: 'on', message: 'Tailscale で公開しています'}};
      return response({ok: true});
    }
    return response(settings);
  });
  assert.equal(se.els['settings-button'].hidden, false, 'the owner sees 設定');
  se.els['settings-button'].click(); await flush();
  assert.equal(se.els['settings-panel'].hidden, false);
  const body = se.els['settings-body'];
  const radios = walk(body, (n) => n.type === 'radio');
  assert.deepEqual(radios.map((r) => [r.value, r.checked]), [['local', true], ['tailscale', false], ['off', false]], 'local is chosen');
  assert(walk(body, (n) => /http:\/\/ポート\.サンドボックス\.localhost:17600\//.test(n.textContent || '')).length >= 1, 'the local URL form with the port');
  const tsParts = walk(body, (n) => n.className === 'stack-form ingress-tailscale');
  assert.equal(tsParts.length, 2); assert(tsParts.every((n) => n.hidden), 'the Tailscale settings are hidden while local is chosen');
  assert.equal(walk(body, (n) => n.attributes['aria-label'] === 'ノード名の接頭辞')[0].required, false, 'the hidden prefix does not block saving local');
  radios[0].checked = false; radios[1].checked = true; radios[1].listeners.change(); 
  assert(tsParts.every((n) => !n.hidden), 'choosing Tailscale shows its settings');
  assert.equal(walk(body, (n) => n.attributes['aria-label'] === 'ノード名の接頭辞')[0].required, true, 'the prefix is required with Tailscale');
  const owners = walk(body, (n) => n.attributes['aria-label'] === '通すログイン名')[0];
  assert.equal(owners.value, 'alice@github', 'owners are prefilled with the suggestion');
  // The secret: sent once, the input emptied, only the hint shown.
  const secretInput = walk(body, (n) => n.type === 'password')[0];
  secretInput.value = ' tskey' + '-client-kXYZ-secretvalueWXYZ ';
  walk(body, (n) => n.textContent === '保存' && n.className === 'button button-primary' && n.type === 'button')[0].click(); await flush();
  assert.deepEqual(posts[0], {path: '/api/ingress/secret', body: {secret: 'tskey' + '-client-kXYZ-secretvalueWXYZ'}, csrf: 'csrf123'});
  assert.equal(secretInput.value, '');
  assert(walk(body, (n) => n.textContent === '設定済み (tskey-client-…WXYZ)').length === 1);
  assert(!walk(body, (n) => /secretvalue/.test(n.textContent || '') || /secretvalue/.test(n.value || '')).length, 'the secret is not kept in the page');
  // Tailscale with owners: the choice survived the secret's refresh.
  assert.equal(walk(body, (n) => n.type === 'radio' && n.value === 'tailscale')[0].checked, true, 'the unsaved choice stays');
  walk(body, (n) => n.attributes['aria-label'] === '通すログイン名')[0].value = 'alice@github\nbob@github';
  walk(body, (n) => n.className === 'stack-form ingress-form')[0].listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts[1].body, {provider: 'tailscale', tag: 'tag:iwato', hostnamePrefix: 'iwato-', owners: ['alice@github', 'bob@github'], tailnetOnly: false});
  assert(walk(body, (n) => n.className === 'stack-form ingress-tailscale').every((n) => !n.hidden), 'saved Tailscale shows its settings');
  assert.equal(walk(body, (n) => n.className === 'ingress-state')[0].dataset.state, 'on');
  se.els['settings-close'].click(); assert.equal(se.els['settings-panel'].hidden, true);
  ok('設定: local by default, Tailscale opt-in with prefilled owners, the secret sent once and shown as a hint, no steps of its own');
  }

  {
  // 設定: the standard image, since when, and 「標準イメージを更新」 for a moving tag only.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const im = await environment({fake: false, status: 'running'}); let info = {available: true, image: 'ghcr.io/mtsmfm/iwato-sandbox:edge', moves: true, present: true, created: '2026-10-15T03:04:05.123Z', at: '2026-10-16T01:00:00Z', update: {}};
  const posts = [];
  im.setImagesHandler((path, opt) => { if (opt?.method === 'POST') { posts.push(opt.headers['X-CSRF-Token']); info = {...info, update: {phase: 'updated', message: '新しいイメージを取得しました'}}; return response({ok: true}); } return response(info); });
  im.els['settings-button'].click(); await flush();
  const body = im.els['settings-body']; const section = body.children.find((n) => n.className === 'image-settings');
  assert(section && !section.hidden, 'the image section shows'); assert(body.children.indexOf(section) < body.children.findIndex((n) => n.className === 'ingress-settings'), 'before the port settings');
  assert(walk(section, (n) => n.textContent === 'ghcr.io/mtsmfm/iwato-sandbox:edge').length); assert.match(walk(section, (n) => n.className === 'panel-meta image-times')[0].textContent, /^作成: .+ · 取得: .+/);
  walk(section, (n) => n.textContent === '標準イメージを更新')[0].click(); await flush();
  assert.deepEqual(posts, ['csrf123']); assert(walk(section, (n) => n.textContent === '新しいイメージを取得しました。これから作る・作り直すサンドボックスで使います').length, 'the result shows in the page\'s words');
  const rel = await environment({fake: false, status: 'running'});
  rel.setImagesHandler(() => response({available: true, image: 'ghcr.io/mtsmfm/iwato-sandbox:0.3.0', moves: false, present: true, update: {}}));
  rel.els['settings-button'].click(); await flush();
  const relSection = rel.els['settings-body'].children.find((n) => n.className === 'image-settings');
  assert.equal(walk(relSection, (n) => n.textContent === '標準イメージを更新').length, 0); assert(walk(relSection, (n) => n.textContent === '最新です').length);
  ok('設定: the standard image with its times; 標準イメージを更新 only for a moving tag (a release says 最新です)');
  }

  {
  // ポート tab: the node, the ports as links, refreshed every 5 s while shown; a stopped sandbox keeps the tab.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  let reads = 0, running = true;
  const pe = await environment({fake: false, status: 'running'});
  pe.setIngressHandler((path) => {
    if (path.endsWith('/ports')) {
      reads++;
      return response({overall: {state: 'on'}, provider: 'tailscale', node: {state: 'connected', dnsName: 'iwato-api.tail0000.ts.net'}, hostname: 'iwato-api', running,
        ports: running ? [{port: 5173, addresses: ['127.0.0.1', '::1'], url: 'https://iwato-api.tail0000.ts.net:5173/', localUrl: 'http://5173.api.localhost:17600/'}, {port: 4000, addresses: ['::1'], ipv6Only: true, url: 'https://iwato-api.tail0000.ts.net:4000/'}, {port: 9229, addresses: ['127.0.0.1'], disabled: true}, {port: 5432, addresses: ['<b>x</b>']}] : []});
    }
    return response({enabled: true, owners: [], secret: {set: true}, status: {state: 'on'}, nodes: []});
  });
  const tab = walk(pe.card(), (n) => n.className === 'card-tab' && n.textContent === 'ポート')[0];
  assert(tab, 'a ポート tab'); tab.click(); await flush();
  const panel = pe.side('ports-panel'); assert.equal(panel.hidden, false); assert.equal(pe.card().dataset.tab, 'ports');
  assert.equal(pe.requests.filter((r) => r.path === '/api/sandboxes/api/ports').length, 1);
  const links = walk(panel, (n) => n.className === 'port-link');
  assert.deepEqual(links.map((a) => [a.href, a.target, a.rel]), [['https://iwato-api.tail0000.ts.net:5173/', '_blank', 'noopener noreferrer'], ['http://5173.api.localhost:17600/', '_blank', 'noopener noreferrer'], ['https://iwato-api.tail0000.ts.net:4000/', '_blank', 'noopener noreferrer']]);
  assert(walk(panel, (n) => /::1 だけで待っています/.test(n.textContent || '')).length === 1);
  assert(walk(panel, (n) => n.textContent === 'このポートは公開しない設定です').length === 1);
  assert(walk(panel, (n) => n.textContent === '<b>x</b>').length === 1, 'addresses are text');
  assert.match(walk(panel, (n) => n.className === 'ingress-dns')[0].textContent, /iwato-api\.tail0000\.ts\.net/);
  assert.equal(walk(panel, (n) => n.textContent === 'コピー').length, 0, 'the ports have no copy button (the links are enough)');
  const localLinks = () => walk(panel, (n) => n.textContent === 'http://5173.api.localhost:17600/').length;
  assert.equal(localLinks(), 1, 'this PC\'s address shows on the PC (loopback page)');
  const timer = pe.intervals.filter((t) => t.ms === 5000 && !t.cleared).at(-1);
  assert(timer, 'refreshes every 5 s while shown'); const before = reads; timer.fn(); await flush(); assert.equal(reads, before + 1);
  pe.location.href = 'https://iwato.tail0000.ts.net/'; timer.fn(); await flush();
  assert.equal(localLinks(), 0, 'not on another device (the tailnet page)'); pe.location.href = 'http://127.0.0.1:8765/';
  pe.document.hidden = true; timer.fn(); await flush(); assert.equal(reads, before + 2, 'not while the page is hidden'); pe.document.hidden = false;
  // Stopped: the tab stays and says so.
  running = false; pe.sandbox.status = 'stopped'; await pe.tickPoll();
  assert.equal(pe.card().dataset.tab, 'ports');
  assert(walk(panel, (n) => /停止中です/.test(n.textContent || '')).length === 1);
  // Leaving the tab stops the refresh.
  walk(pe.card(), (n) => n.className === 'card-tab' && n.textContent === 'ターミナル')[0].click();
  assert.equal(timer.cleared, true);
  ok('ポート tab: node state, ports as links, ::1-only and disabled notes, 5 s refresh while visible, stopped state');
  }

  {
  // ポート with the local provider (the default): *.localhost links, TCP ports explained, a way to Tailscale.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const le = await environment({fake: false, status: 'running'});
  le.setIngressHandler((path) => path.endsWith('/ports')
    ? response({overall: {state: 'on'}, provider: 'local', node: {state: 'connected', dnsName: 'api.localhost'}, running: true,
      ports: [{port: 5173, addresses: ['127.0.0.1'], url: 'http://5173.api.localhost:17600/'}, {port: 5432, addresses: ['127.0.0.1'], tcpOnly: true}]})
    : response({provider: 'local', owners: [], secret: {set: false}, status: {state: 'on'}, nodes: []}));
  walk(le.card(), (n) => n.className === 'card-tab' && n.textContent === 'ポート')[0].click(); await flush();
  const panel = le.side('ports-panel');
  assert.deepEqual(walk(panel, (n) => n.className === 'port-link').map((a) => a.href), ['http://5173.api.localhost:17600/']);
  assert(walk(panel, (n) => n.textContent === 'この PC で公開中').length === 1);
  assert(walk(panel, (n) => /TCP \(mode tcp\) の設定です/.test(n.textContent || '')).length === 1, 'a TCP port says it cannot open here');
  assert(walk(panel, (n) => /認証はありません/.test(n.textContent || '')).length === 1);
  walk(panel, (n) => n.className === 'ingress-settings-link')[0].click(); await flush();
  assert.equal(le.els['settings-panel'].hidden, false, 'the settings open for Tailscale');
  ok('ポート tab with the local provider: *.localhost links, TCP ports explained, settings for Tailscale');
  }

  {
  // ポート without the ingress: an invitation to the settings.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const off = await environment({fake: false, status: 'running'});
  walk(off.card(), (n) => n.className === 'card-tab' && n.textContent === 'ポート')[0].click(); await flush();
  const panel = off.side('ports-panel');
  assert(walk(panel, (n) => n.textContent === 'ポートを公開していません。').length === 1);
  walk(panel, (n) => n.textContent === '設定を開く')[0].click(); await flush();
  assert.equal(off.els['settings-panel'].hidden, false);
  ok('ポート tab without the ingress opens the settings');
  }
  {
  // A terminal that stopped (the server's list says when) is marked on the
  // sidebar entry and its tab until the owner views it here.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const st = await environment({status: 'running', terms: ['main', '2']}); await flush();
  const nav = st.els['sandbox-nav'].children.find((n) => n.className.includes('nav-sandbox'));
  const navMarked = () => !walk(nav, (n) => n.className === 'stopped-mark')[0].hidden;
  const tabMarked = (name) => walk(termTabsOf(st), (n) => n.className.split(' ').includes('term-select') && n.title.startsWith('ターミナル ' + name)).some((n) => n.children.some((c) => c.className === 'stopped-mark'));
  assert(!navMarked());
  st.sandbox.stopped = {main: 100, 2: 100, 'Bad!': 5}; await st.tickPoll();
  assert(navMarked() && tabMarked('2') && !tabMarked('main'), 'the terminal shown is seen; the other is marked');
  walk(termTabsOf(st), (n) => n.className.split(' ').includes('term-select') && n.title.startsWith('ターミナル 2'))[0].click(); await flush();
  assert(!navMarked() && !tabMarked('2'), 'viewing it clears the mark');
  walk(st.card(), (n) => n.className.split(' ').includes('card-tab') && n.textContent === 'ポリシー')[0].click(); await flush();
  st.sandbox.stopped = {main: 100, 2: 200}; await st.tickPoll();
  assert(navMarked() && tabMarked('2'), 'stopped again while another tab shows');
  walk(st.card(), (n) => n.className.split(' ').includes('card-tab') && n.textContent === 'ターミナル')[0].click(); await flush();
  assert(!navMarked(), 'back on the terminal');
  ok('a stopped terminal is marked on the sidebar and its tab until viewed');
  }
  {
  // Ctrl+1–9 and Ctrl+Tab, as the window's capture listeners get them (before the terminal).
  const press = (env, code, {key = code, ctrl = true, shift = false, composing = false, keyCode = 0} = {}) => {
    const event = {type: 'keydown', code, key, ctrlKey: ctrl, shiftKey: shift, altKey: false, metaKey: false, isComposing: composing, keyCode, defaultPrevented: false, stopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }};
    env.win.listeners.keydown(event); return event;
  };
  const release = (env) => env.win.listeners.keyup({type: 'keyup', key: 'Control', code: 'ControlLeft', ctrlKey: false});
  const sc = await environment({fake: false, status: 'running', terms: ['main', '2']});
  let names = ['api', 'db', 'web'];
  sc.setSandboxHandler(() => response({fake: false, sandboxes: names.map((id) => ({name: id, status: 'running', detail: ''}))})); await sc.tickPoll();
  const scCards = () => sc.els['terminal-grid'].children.filter((n) => n.className.split(' ').includes('terminal-card'));
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const shown = () => walk(sc.els['sandbox-nav'].children.find((n) => n.className.split(' ').includes('active')), (n) => n.className === 'nav-name')[0].textContent;
  const navs = sc.els['sandbox-nav'].children.filter((n) => n.className.includes('nav-sandbox'));
  assert.deepEqual(navs.map((n) => n.title), ['Ctrl+1', 'Ctrl+2', 'Ctrl+3'], 'the sidebar entries name their keys');
  sc.els['log-panel'].hidden = true;
  const toast = sc.els['shortcut-toast'];
  const listed = () => toast.children.map((n) => (n.className.includes('current') ? '*' : '') + n.textContent);
  const sentInput = () => sc.sockets.flatMap((s) => s.sent).filter((m) => m.type === 'input').length;
  const inputBefore = sentInput();
  let event = press(sc, 'Digit2'); await flush();
  assert(event.defaultPrevented && event.stopped, 'taken before the terminal');
  assert.equal(shown(), 'db', 'Ctrl+2 shows the second sandbox');
  const db = sc.terminals.at(-1); assert(db.focusCount > 0, 'its terminal gets the keyboard');
  assert.equal(toast.hidden, false); assert.equal(toast.textContent, 'db › ターミナル 1');
  press(sc, 'Digit3'); await flush(); assert.equal(shown(), 'web');
  event = press(sc, 'Tab'); assert(event.defaultPrevented && event.stopped); assert.equal(shown(), 'web', 'nothing switches while Ctrl is held');
  assert.deepEqual(listed(), ['web', '*db', 'api'], 'the toast lists the recent order');
  release(sc); await flush(); assert.equal(shown(), 'db', 'Ctrl+Tab: the previous sandbox');
  assert.equal(toast.textContent, 'db › ターミナル 1'); assert(!toast.className.includes('shortcut-list'));
  press(sc, 'Tab'); release(sc); await flush(); assert.equal(shown(), 'web', 'again: back, a toggle');
  press(sc, 'Tab'); press(sc, 'Tab'); assert.equal(shown(), 'web'); assert.deepEqual(listed(), ['web', 'db', '*api']);
  release(sc); await flush(); assert.equal(shown(), 'api', 'two Tabs with Ctrl held: two back');
  event = press(sc, 'Tab', {shift: true}); assert(event.stopped); assert.deepEqual(listed(), ['api', 'web', '*db'], 'Shift steps the other way');
  press(sc, 'Tab'); press(sc, 'Tab', {shift: true}); release(sc); await flush(); assert.equal(shown(), 'db');
  press(sc, 'Tab'); press(sc, 'ShiftLeft', {key: 'Shift', shift: true}); event = press(sc, 'Escape'); assert(event.defaultPrevented);
  assert.equal(toast.hidden, true); release(sc); await flush(); assert.equal(shown(), 'db', 'Esc cancels');
  press(sc, 'Tab'); sc.win.listeners.blur(); release(sc); await flush(); assert.equal(shown(), 'db', 'blur cancels'); assert.equal(toast.hidden, true);
  press(sc, 'Tab'); event = press(sc, 'KeyA', {key: 'a', ctrl: false}); await flush();
  assert(event.defaultPrevented && event.stopped); assert.equal(shown(), 'api', 'a key without Ctrl after a missed keyup commits');
  event = press(sc, 'KeyA', {key: 'a', ctrl: false}); assert.equal(event.defaultPrevented, false, 'then keys go on as before');
  assert.equal(sentInput(), inputBefore, 'nothing typed into a terminal');
  names = ['api', 'web']; await sc.tickPoll();
  press(sc, 'Tab'); assert.deepEqual(listed(), ['api', '*web'], 'a deleted sandbox leaves the order'); release(sc); await flush(); assert.equal(shown(), 'web');
  event = press(sc, 'Tab', {composing: true}); assert.equal(event.defaultPrevented, false);
  event = press(sc, 'Digit1', {keyCode: 229}); assert.equal(event.defaultPrevented, false); assert.equal(shown(), 'web', 'left alone while composing');
  sc.els['create-panel'].hidden = false;
  event = press(sc, 'Digit1'); assert.equal(event.defaultPrevented, false); event = press(sc, 'Tab'); assert.equal(event.defaultPrevented, false);
  release(sc); await flush(); assert.equal(shown(), 'web', 'left alone with a dialog open');
  sc.els['create-panel'].hidden = true;
  event = press(sc, 'Digit9'); assert(event.defaultPrevented); assert.equal(shown(), 'web', 'no ninth sandbox: nothing');
  const one = await environment({status: 'running'}); await flush(); one.els['log-panel'].hidden = true; const before = one.sockets.length;
  event = press(one, 'Tab'); release(one); await flush(); assert(event.defaultPrevented); assert.equal(one.sockets.length, before, 'one sandbox: nothing'); assert.equal(one.els['shortcut-toast'].hidden, true);
  { // Alt+1–9: the Nth terminal of the shown sandbox.
    const alt = (code, {shift = false} = {}) => { const event = {type: 'keydown', code, key: code.slice(-1), ctrlKey: false, shiftKey: shift, altKey: true, metaKey: false, isComposing: false, keyCode: 0, defaultPrevented: false, stopPropagation() {}, preventDefault() { this.defaultPrevented = true; }}; sc.win.listeners.keydown(event); return event; };
    assert.equal(alt('Digit9').defaultPrevented, false, 'no such terminal: the key goes to the terminal');
    assert.equal(alt('Digit2', {shift: true}).defaultPrevented, false, 'Alt+Shift is not the shortcut');
  }
  ok('Ctrl+1–9 shows a sandbox, Ctrl+Tab the recently shown ones; the terminal gets neither, composing and dialogs leave them alone');
  }
  {
  // web/i18n.js on its own: t(), the fallback to Japanese, language detection.
  const warnings = [];
  const load = ({stored = null, storage = true, debug = false, languages = []} = {}) => {
    const box = {window: {IwatoDebug: debug}, navigator: {languages}, console: {warn: (m) => warnings.push(m), error() {}},
      localStorage: storage ? {getItem: () => stored, setItem(_k, v) { stored = v; }, removeItem() { stored = null; }} : {getItem() { throw Error('blocked'); }, setItem() { throw Error('blocked'); }, removeItem() { throw Error('blocked'); }}};
    vm.runInNewContext(i18nSource, box); return box.window.IwatoI18n;
  };
  const I = load({languages: ['ja-JP']});
  assert.equal(I.language(), 'ja');
  assert.equal(I.t('settings.language.auto', {language: '日本語'}), '自動 (日本語)');
  assert.equal(I.t('settings.language.auto', {}), '自動 ({language})', 'a missing param stays visible');
  assert.equal(I.t('error.name_invalid', {max: 32}, 'en'), 'The name must start with a lowercase letter and have at most 32 lowercase letters, digits and hyphens.');
  assert.equal(I.t('no.such.key'), 'no.such.key');
  for (const [langs, want] of [[['ja-JP'], 'ja'], [['ja'], 'ja'], [['en-US', 'ja'], 'en'], [['fr-FR', 'ja-JP'], 'ja'], [['zh-CN'], 'en'], [[], 'en']]) assert.equal(I.detect(langs), want, langs.join(','));
  assert.equal(load({languages: ['de', 'en-GB']}).language(), 'en');
  assert.equal(load({languages: ['en-US'], stored: 'ja'}).language(), 'ja', 'the saved choice wins over the browser');
  assert.equal(load({languages: ['ja'], stored: 'bogus'}).preference(), 'auto');
  ok('i18n: interpolation, unknown keys, detection from navigator.languages and the saved choice');
  const D = load({languages: ['en'], debug: true});
  D.dictionaries.ja['test.only_ja'] = 'だけ {x}';
  assert.equal(D.t('test.only_ja', {x: 1}), 'だけ 1', 'a key without English falls back to Japanese');
  D.t('test.only_ja'); assert.deepEqual(warnings, ['i18n: no en string for test.only_ja'], 'debug builds log it once');
  load({languages: ['en']}).t('nothing.here'); assert.equal(warnings.length, 1, 'release builds log nothing');
  assert.equal(D.serverError('name_invalid', {max: 63, evil: {toString() { throw Error('x'); }}}, 'サーバーの文'), 'The name must start with a lowercase letter and have at most 63 lowercase letters, digits and hyphens.');
  assert.equal(D.serverError('not_known', {}, 'サーバーの文'), 'サーバーの文', 'unknown codes show the server\'s text');
  assert.equal(D.serverError(undefined, undefined, 'サーバーの文'), 'サーバーの文');
  const B = load({languages: ['ja'], storage: false});
  assert.equal(B.preference(), 'auto'); B.setPreference('en');
  assert.equal(B.language(), 'en'); assert.equal(B.preference(), 'en', 'without storage the choice lasts for the page');
  assert.equal(I.serverError('provider_attached', {sandboxes: ['a', 'b']}, 'x'), 'サンドボックス a、b に付いています。先に外してください', 'a list param is joined in Japanese');
  assert.equal(D.serverError('provider_attached', {sandboxes: ['a', 'b']}, 'x'), 'Attached to a, b. Detach it first', 'and in English');
  assert.equal(D.localized('profile.iwato-github.credential.token', 'トークン'), 'Token'); assert.equal(I.localized('profile.iwato-github.credential.token', 'トークン'), 'トークン', 'Japanese keeps the server\'s text');
  ok('i18n: Japanese fallback, debug logging, server error codes, blocked storage');
  // A key used by name exists: a missing one shows as the key on the page.
  const known = load({languages: ['ja']}).dictionaries.ja;
  for (const file of fs.readdirSync(root).filter((f) => /\.(js|html)$/.test(f) && f !== 'i18n.js')) {
    const text = fs.readFileSync(root + file, 'utf8');
    for (const re of [/data-i18n(?:-[a-z-]+)?="([^"]+)"/g, /\bt\('([a-z][a-zA-Z0-9_-]*\.[a-zA-Z0-9_.-]*[a-zA-Z0-9_-])'/g]) {
      for (const m of text.matchAll(re)) assert.ok(m[1] in known, file + ': no string for ' + m[1]);
    }
  }
  ok('i18n: every key the pages name exists');
  }
  {
  const agentsBox = {window: {}}; vm.runInNewContext(agentsSource, agentsBox);
  const { agentOf, titleOf } = agentsBox.window.IwatoAgents;
  assert.equal(agentOf('claude', 'x'), 'claude');
  assert.equal(agentOf('bash', '✳ Claude Code'), '', 'a title left by an agent that ended');
  assert.equal(agentOf(undefined, 'Antigravity CLI · Fix'), 'agy', 'an older daemon');
  assert.equal(agentOf(undefined, 'Codex-like tool'), '');
  assert.equal(titleOf('agy', 'Antigravity CLI · Fix · it'), 'Fix · it');
  assert.equal(titleOf('claude', 'Claude Code'), 'Claude Code');
  ok('agents.js: the agent by its program, its name out of its title');

  // web/refusals.js: OpenShell's refusals worded from the server's codes and pairs, as the server words them in Japanese.
  const load = (languages) => { const box = {window: {}, navigator: {languages}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(refusalsSource, box); return box.window.IwatoRefusals; };
  const J = load(['ja']), E = load(['en']);
  const a = {rule: '_provider_github', provider: {name: 'github', label: 'GitHub', profile: 'iwato-github'}, with: 'allow_x', endpoint: 'api.github.com:443', diffs: [{field: 'enforcement', value: 'enforce', withValue: 'audit'}], details: ['サーバーの文'], fix: ''};
  assert.equal(J.message('ambiguous_edit', null, {ambiguities: [a]}, 'x'), 'この変更は OpenShell に拒否されます: api.github.com:443 で プロバイダー github (GitHub) の規則 _provider_github と 規則 allow_x の設定が食い違います (検査のモード: _provider_github は 遮断 (enforce)、allow_x は 監査 (audit))。OpenShell は、同じ宛先 (ホスト・ポート・パス) に当たる規則どうしで、検査のしかたがそろっていることを求めます (network endpoint ambiguity)。プロバイダーの規則は変えられないので、検査のモードを 遮断 (enforce) にそろえてください。プロバイダーのプログラムには、プロバイダーの規則が既に許可しています。');
  assert.equal(E.message('ambiguous_edit', null, {ambiguities: [a]}, 'x'), 'OpenShell would refuse this change: at api.github.com:443, rule _provider_github of provider github (GitHub) and rule allow_x disagree (Mode: enforce in _provider_github, audit in allow_x). OpenShell requires rules for the same destination (host, port, path) to inspect it the same way (network endpoint ambiguity). The provider\'s rule cannot change: set Mode to enforce. The provider\'s rule already allows the provider\'s programs.');
  assert.match(E.message('ambiguous_approve', null, {ambiguities: [a]}, 'x'), /change what it allows, or reject this proposal\.$/);
  assert.equal(J.message('ambiguous_edit', null, {ambiguities: []}, 'サーバーの文'), 'サーバーの文', 'without the pairs, the server\'s text');
  assert.equal(J.message('provider_fix_remove_failed', {rule: 'r', host: 'h', detail: 'raw'}, {gateway: [a]}, 'x'), '規則 r の h を外せませんでした: OpenShell が拒否しました: api.github.com:443 で プロバイダー github (GitHub) の規則 _provider_github と 規則 allow_x の設定が食い違います (検査のモード: _provider_github は 遮断 (enforce)、allow_x は 監査 (audit))。同じ宛先 (ホスト・ポート・パス) に当たる規則どうしで、検査のしかたがそろっている必要があります。承認一覧で、プロバイダーではない方の規則の宛先をもう一方に合わせる (監査なら「遮断に切り替え」) か、外してください。', 'the gateway\'s refusal as the detail');
  assert.match(E.message('gateway_ambiguous', null, {gateway: []}, 'x'), /^OpenShell refused it: rules for the same destination/);
  const c = {rule: 'allow_api', host: 'api.github.com', ports: [443], mode: 'L4-only', provider: 'gh', label: 'GitHub', profile: 'iwato-github'};
  assert.match(E.message('credential_uninspected', null, {conflicts: [c]}, 'x'), /^This would allow the destinations that get the value of gh \(GitHub\), attached to this sandbox, uninspected: rule allow_api: api\.github\.com:443 \(L4-only\)\./);
  assert.match(E.message('provider_attach_refused', {provider: 'gh'}, {conflicts: [c], ambiguities: [a]}, 'x'), /^The policy allows .* OpenShell would refuse attaching gh: at api\.github\.com:443/);
  assert.deepEqual([...J.details({...a, diffs: []})], ['サーバーの文'], 'no diffs: the server\'s details');
  assert.equal(J.unshown(['rules > 128', 'binaries > 8']), '提案どおりには承認できません。許可する条件 (メソッドとパス) が 128 個を超えています。プログラムが 8 個を超えています。却下すると、項目を減らして (パスを * や ** でまとめる、提案を分けるなど) 提案し直すようエージェントに伝えます。または「ポリシー」タブの「YAML」で規則を書いてください');
  assert.equal(E.message('proposal_unshown', {parts: ['rules > 128', 'graphql', 'protocol: websocket']}, {}, 'x'), 'This proposal cannot be approved. It has more than 128 allow rules (method and path). It has a setting Iwato cannot show (GraphQL). It has a setting Iwato cannot show (protocol: websocket). Proposing it again will not help: write the rule in YAML on the Policy tab.', 'a setting: YAML only; unknown parts raw');
  assert.match(J.unshown(['host length', 'odd > 3']), /^提案どおりには承認できません。宛先のホストかパスが長すぎて表示できません。oddが 3 個を超えています。提案し直してもらっても/);
  ok('refusals.js: ambiguities, the gateway\'s refusal, credential conflicts and unshown proposals, in Japanese and English');
  }
  {
  // The example screens: login in the browser's language, the settings'
  // language section switching and remembering it.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const en = await environment({languages: ['en-US']});
  en.els['login-input'].value = 'not a token'; en.els['login-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(en.els['notice-title'].textContent, 'Cannot sign in'); assert.equal(en.els['notice-text'].textContent, 'This is not a valid link or token.');
  const lg = await environment();
  lg.els['settings-button'].click(); await flush();
  const select = walk(lg.els['settings-body'], (n) => n.className === 'text-input language-select')[0];
  assert.equal(select.value, 'auto'); assert.equal(select.attributes['aria-label'], '表示する言語');
  assert.deepEqual(select.children.map((o) => [o.value, o.textContent]), [['auto', '自動 (日本語)'], ['ja', '日本語'], ['en', 'English']]);
  select.value = 'en'; select.listeners.change(); await flush();
  assert.equal(lg.stored.get('iwato-lang'), 'en'); assert.equal(lg.context.window.IwatoI18n.language(), 'en');
  assert.equal(select.attributes['aria-label'], 'Display language'); assert.equal(select.children[0].textContent, 'Automatic (日本語)', 'automatic names the browser\'s language');
  lg.els['login-input'].value = 'x'; lg.els['login-form'].listeners.submit({preventDefault() {}}); await flush();
  assert.equal(lg.els['notice-title'].textContent, 'Cannot sign in');
  select.value = 'auto'; select.listeners.change(); await flush();
  assert(!lg.stored.has('iwato-lang'), 'automatic forgets the choice'); assert.equal(lg.context.window.IwatoI18n.language(), 'ja');
  ok('login follows the browser language; the settings switch it, remember it and go back to automatic');
  }
  {
  // English: the sidebar, a card and a coded server error; switching back
  // to Japanese redraws the card without a reload.
  const en = await environment({languages: ['en-US'], fake: false});
  const card = en.card(), [start] = en.buttons();
  assert.equal(en.els['server-label'].textContent, 'Connected to the local server');
  assert.equal(card.children[0].children[1].textContent, 'Not created'); assert.equal(start.textContent, 'Start');
  assert.equal(card.children[2].children[0].children[0].textContent, 'Terminal'); assert.equal(card.attributes['aria-label'], 'api terminal');
  en.setStartHandler(() => response({error: '起動処理が進行中です', code: 'busy_start'}, 409));
  start.click(); await flush();
  assert.equal(card.children[6].children[0].textContent, 'Could not start: The sandbox is starting.', 'the code is translated');
  en.setStartHandler(() => response({error: 'サーバーの文', code: 'not_known'}, 500));
  start.click(); await flush();
  assert.equal(card.children[6].children[0].textContent, 'Could not start: サーバーの文', 'an unknown code shows the server\'s text');
  en.context.window.IwatoI18n.setPreference('ja'); await flush();
  assert.equal(card.children[0].children[1].textContent, '未作成'); assert.equal(start.textContent, '起動');
  ok('English: the sidebar, the card and coded errors; Japanese again without a reload');
  }
  {
  // 設定の「すべて消す」: the dialog says what goes and what stays, needs
  // the typed word, sends it with CSRF, and ends the login when closed.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const box = {window: {}}; vm.runInNewContext(resetSource, box); const R = box.window.IwatoReset;
  assert(R.ready(' reset ') && !R.ready('Reset') && !R.ready(''));
  assert.deepEqual(R.resultView({warnings: ['a', 3, null, 'b'.repeat(2000)]}).warnings.map((w) => w.length), [1, 1000]);
  const boxEn = {window: {}, navigator: {languages: ['en']}}; vm.runInNewContext(i18nSource, boxEn); vm.runInNewContext(resetSource, boxEn);
  const coded = {warnings: ['could not delete volume v: busy', 'x'], warningCodes: [{code: 'volume', params: {name: 'v', detail: 'busy'}}, {code: 'unknown'}]};
  assert.deepEqual([...boxEn.window.IwatoReset.resultView(coded).warnings], ['Could not delete volume v: busy', 'x'], 'a coded warning in the page\'s words, others as sent');
  const re = await environment({fake: false, status: 'running'});
  const posts = [];
  const answer = deferred();
  re.setResetHandler((path, opt) => { if (opt?.method === 'POST') { posts.push({body: JSON.parse(opt.body), csrf: opt.headers['X-CSRF-Token']}); return answer.promise; } return response({running: true, step: 'ゲートウェイを削除しています…', seconds: 3}); });
  re.els['settings-button'].click(); await flush();
  const body = re.els['settings-body'];
  const section = body.children.at(-1);
  assert.equal(section.className, 'reset-settings', 'the reset is the last section of the settings');
  walk(section, (n) => n.tagName === 'button' && n.textContent === 'すべて消す')[0].click(); await flush();
  const dialog = walk(section, (n) => n.className.includes('reset-dialog'))[0];
  assert(dialog && !dialog.hidden, 'the dialog opens');
  const all = walk(dialog, () => true).map((n) => n.textContent || '').join('\n');
  assert(/サンドボックス/.test(all) && /ゲートウェイ/.test(all) && /VHDX/.test(all) && /Iwato のプログラム/.test(all), 'what goes and what stays');
  const kept = walk(dialog, (n) => n.className.includes('reset-kept'))[0];
  assert(/presets\//.test(kept.textContent), 'the owner\'s files stay by default');
  const owner = walk(dialog, (n) => n.type === 'checkbox')[0];
  owner.checked = true; owner.listeners.change();
  assert(!/presets\//.test(kept.textContent), 'checked: they go too');
  const input = walk(dialog, (n) => n.type === 'text')[0];
  const submit = walk(dialog, (n) => n.type === 'submit')[0];
  const form = walk(dialog, (n) => n.tagName === 'form')[0];
  assert.equal(submit.disabled, true);
  input.value = 'rest'; input.listeners.input(); assert.equal(submit.disabled, true);
  form.listeners.submit({preventDefault() {}}); await flush();
  assert.equal(posts.length, 0, 'nothing is sent without the word');
  input.value = 'reset'; input.listeners.input(); assert.equal(submit.disabled, false);
  form.listeners.submit({preventDefault() {}}); await flush();
  assert.deepEqual(posts, [{body: {confirm: 'reset', ownerFiles: true}, csrf: 'csrf123'}]);
  assert(submit.disabled && walk(dialog, (n) => n.textContent === 'キャンセル')[0].disabled, 'no second reset, no cancel while it runs');
  answer.resolve(response({ok: true, warnings: ['ノード iwato-api をログアウトできませんでした']})); await flush();
  assert(walk(dialog, (n) => /新しい URL/.test(n.textContent || '')).length === 1, 'says to open the console\'s new URL');
  assert(walk(dialog, (n) => n.textContent === 'ノード iwato-api をログアウトできませんでした').length === 1, 'what could not be done');
  assert.equal(re.els['login-panel'].hidden, true);
  walk(dialog, (n) => n.textContent === '閉じる')[0].click(); await flush();
  assert(dialog.hidden && !re.els['login-panel'].hidden && re.els['settings-panel'].hidden, 'closing ends the session on the page');
  ok('すべて消す: the typed word, what stays, the request with CSRF, the end of the login');
  }
  {
  // Updating Iwato: the sidebar's button, the dialog naming the sandboxes a
  // gateway change restarts, the request with CSRF, then the wait for the
  // new server and a reload.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const up = await environment({status: 'running'});
  const next = {version: '0.3.0', commit: 'abcdef1' + '0'.repeat(33), built: '2026-11-29T12:05:00Z'};
  up.setSandboxHandler(() => response({fake: true, sandboxes: [{...up.sandbox}], server: {version: '0.3.0', commit: '98cb328'}, update: next}));
  await up.tickPoll();
  assert.equal(up.els['update-button'].hidden, false, 'the button shows when there is an update');
  assert.match(up.els['update-button'].title, /^v0\.3\.0 · abcdef1 \(11\/\d\d \d\d:\d\d\) に更新できます$/, 'the build names when it was built');
  let current = {version: '0.3.0', commit: '98cb328'}, phase = '', down = false; const applied = [];
  up.setUpdateHandler((path, opt) => {
    if (path === '/api/update/apply') { applied.push({body: JSON.parse(opt.body), csrf: opt.headers['X-CSRF-Token']}); phase = 'downloading'; return response({enabled: true, current, latest: next, supported: true, phase}); }
    if (down) throw new TypeError('Failed to fetch');
    return response({enabled: true, current, latest: next, supported: true, gateway: true, restart: ['api', '<b>'], phase});
  });
  up.document.body = new Element();
  up.els['update-button'].click(); await flush();
  const dialog = walk(up.document.body, (n) => n.className.includes('update-dialog'))[0];
  assert(dialog && !dialog.hidden, 'the dialog opens');
  const all = walk(dialog, () => true).map((n) => n.textContent || '').join('\n');
  assert(/v0\.3\.0 · 98cb328 → v0\.3\.0 · abcdef1 \(11\/\d\d \d\d:\d\d\)/.test(all) && /再起動します/.test(all) && /ファイルは残ります/.test(all), 'versions and the restart warning');
  assert.deepEqual(walk(dialog, (n) => n.tagName === 'li').map((n) => n.textContent), ['api'], 'the running sandboxes, valid names only');
  let reloaded = 0; up.location.reload = () => { reloaded++; };
  const sleeps = () => [...up.timeouts.entries()].filter(([, timer]) => timer.ms === 1500);
  const tick = async () => { const entry = sleeps()[0]; assert(entry, 'a poll is waiting'); up.timeouts.delete(entry[0]); entry[1].fn(); await flush(); };
  walk(dialog, (n) => n.tagName === 'button' && n.textContent === '更新')[0].click(); await flush();
  assert.deepEqual(applied, [{body: {commit: next.commit}, csrf: 'csrf123'}]);
  const status = walk(dialog, (n) => n.attributes.role === 'status')[0];
  assert.equal(status.textContent, 'ダウンロードしています…');
  down = true; await tick();
  assert.match(status.textContent, /^新しい Iwato を待っています… \(\d+ 秒\)$/, 'the server is away while it restarts');
  assert.equal(reloaded, 0);
  down = false; current = {version: '0.3.0', commit: 'abcdef1'}; await tick();
  assert.equal(reloaded, 1, 'the new server answers: the page reloads');
  ok('update: the button, the gateway dialog with the sandboxes that restart, CSRF, the wait and the reload');
  // An update already running answers busy: the dialog follows it instead of failing.
  const busy = await environment({status: 'running'});
  busy.setSandboxHandler(() => response({fake: true, sandboxes: [{...busy.sandbox}], server: {version: '0.3.0', commit: '98cb328'}, update: next}));
  await busy.tickPoll();
  busy.setUpdateHandler((path) => path === '/api/update/apply'
    ? response({error: '更新しています', code: 'update_busy'}, 409)
    : response({enabled: true, current: {version: '0.3.0', commit: '98cb328'}, latest: next, supported: true, gateway: true, restart: [], phase: 'downloading'}));
  busy.document.body = new Element();
  busy.els['update-button'].click(); await flush();
  const busyDialog = walk(busy.document.body, (n) => n.className.includes('update-dialog'))[0];
  walk(busyDialog, (n) => n.tagName === 'button' && n.textContent === '更新')[0].click(); await flush();
  assert.equal(walk(busyDialog, (n) => n.attributes.role === 'status')[0].textContent, 'ダウンロードしています…', 'no failure');
  assert([...busy.timeouts.values()].some((timer) => timer.ms === 1500), 'it polls the running update');
  ok('update: a running update is followed, not reported as a failure');
  }
  {
  // A pull request's build: trying one from edge (its full head commit and
  // the warnings), and the way back to edge.
  const walk = (n, pred, out = []) => { if (pred(n)) out.push(n); n.children.forEach((c) => walk(c, pred, out)); return out; };
  const pr = await environment({status: 'running'});
  const head = 'abcdef1' + '0'.repeat(33), edge = '2222222' + '0'.repeat(33);
  const switched = [];
  pr.setUpdateHandler((path, opt) => {
    if (path === '/api/update/prs') return response({builds: [{version: '0.3.0', commit: head, pr: 12, title: '<b>Faster</b>', built: '2026-10-20T00:00:00Z'}, {pr: 3, commit: 'bad'}]});
    if (path === '/api/update/switch') { switched.push({body: JSON.parse(opt.body), csrf: opt.headers['X-CSRF-Token']}); return response({enabled: true, current: {version: '0.3.0', commit: '98cb328'}, phase: 'downloading'}); }
    return response({enabled: true, channel: 'edge', switch: true, supported: true, current: {version: '0.3.0', commit: '98cb328'}});
  });
  pr.document.body = new Element();
  pr.els['settings-button'].click(); await flush();
  const section = walk(pr.els['settings-body'], (n) => n.className === 'update-settings')[0];
  walk(section, (n) => n.tagName === 'button' && n.textContent === 'PR のビルドを試す')[0].click(); await flush();
  const items = walk(section, (n) => n.className === 'update-pr');
  assert.equal(items.length, 1, 'builds without a full head commit are left out');
  assert(walk(items[0], () => true).some((n) => n.textContent === '#12 <b>Faster</b>'), 'the number and the title, as text');
  walk(items[0], (n) => n.tagName === 'button')[0].click(); await flush();
  const dialog = walk(pr.document.body, (n) => n.className.includes('update-dialog'))[0];
  const all = walk(dialog, () => true).map((n) => n.textContent || '').join('\n');
  assert(all.includes('PR #12 のビルドを入れる') && all.includes('コミット: ' + head) && /マージされていない/.test(all) && /PC での操作/.test(all), 'the head commit and the warnings');
  walk(dialog, (n) => n.tagName === 'button' && n.textContent === '入れる')[0].click(); await flush();
  assert.deepEqual(switched, [{body: {tag: 'pr-12', commit: head}, csrf: 'csrf123'}]);
  const back = await environment({status: 'running'});
  const current = {version: '0.3.0', commit: 'abcdef1', pr: 12, title: 'Faster'};
  back.setUpdateHandler((path, opt) => {
    if (path === '/api/update/switch') { switched.push({body: JSON.parse(opt.body)}); return response({enabled: true, current, phase: 'downloading'}); }
    return response({enabled: true, channel: 'pr', switch: true, supported: true, current, edge: {version: '0.3.0', commit: edge}});
  });
  back.document.body = new Element();
  back.els['settings-button'].click(); await flush();
  const again = walk(back.els['settings-body'], (n) => n.className === 'update-settings')[0];
  assert(walk(again, () => true).some((n) => n.textContent === 'PR #12 をお試し中'), 'the settings say which pull request runs');
  walk(again, (n) => n.tagName === 'button' && n.textContent === 'edge に戻す')[0].click(); await flush();
  const edgeDialog = walk(back.document.body, (n) => n.className.includes('update-dialog'))[0];
  assert(walk(edgeDialog, () => true).some((n) => n.textContent === 'PR #12 · v0.3.0 · abcdef1 → v0.3.0 · 2222222'), 'back to edge names both builds');
  walk(edgeDialog, (n) => n.tagName === 'button' && n.textContent === 'edge に戻す')[0].click(); await flush();
  assert.deepEqual(switched.at(-1), {body: {tag: 'edge', commit: edge}});
  ok('update: a pull request\'s build to try (head commit, warnings, CSRF) and back to edge');
  }
  {
  // web/resources.js: the header's values (long and short), the levels, the totals.
  const box = {window: {}, navigator: {languages: ['ja']}}; vm.runInNewContext(i18nSource, box); vm.runInNewContext(resourcesSource, box); const R = box.window.IwatoResources;
  const G = 2 ** 30; const store = new R.Store(); const plain = (v) => JSON.parse(JSON.stringify(v)); const all = (n, test) => [...(test(n) ? [n] : []), ...n.children.flatMap((c) => all(c, test))];
  const data = (over = {}) => ({host: {cpus: 16, memory: 32 * G}, settings: {},
    sandboxes: {comfy: {running: true, at: 1000, cpu: 62.4, cores: 4.99, cpuLimit: 8, memory: {used: 15.3 * G, current: 15.5 * G, cache: 3 * G, limit: 16 * G}, gpu: {used: 13.6 * G, total: 16 * G, noPerProcess: true}},
      dev: {running: true, at: 1000, cpu: 9, cores: 0.36, cpuLimit: 4, memory: {used: 3 * G, current: 3.5 * G, cache: G, limit: 8 * G}},
      old: {running: false, disk: {total: 9.8 * G, at: 100, top: []}}, ...over}});
  store.update(data(), 1000);
  const m = R.headerMetrics(store.get('comfy'));
  assert.deepEqual(plain(m.map((x) => [x.key, x.value, x.short, x.level])), [['cpu', '62%', '62%', ''], ['memory', '15.3/16.0 GB', '15.3G', 'crit'], ['gpu', '13.6/16.0 GB', '13.6G', 'warn']]);
  assert.deepEqual(plain(R.headerMetrics(store.get('old')).map((x) => [x.key, x.value])), [['home', '9.8 GB']], 'a stopped sandbox shows only its home');
  assert.equal(R.headerMetrics({running: true, cpu: null, memory: null}).length, 0, 'nothing before the first sample');
  assert.equal(R.level(0.79), ''); assert.equal(R.level(0.8), 'warn'); assert.equal(R.level(0.95), 'crit');
  const sum = R.totals(store, ['comfy', 'dev']);
  assert.equal(sum.count, 2); assert.equal(sum.cpu.used.toFixed(2), '5.35'); assert.equal(sum.cpu.total, 16); assert.equal(sum.memory.used, 18.3 * G); assert.equal(sum.memory.total, 32 * G);
  assert.deepEqual(plain([sum.gpu.used, sum.gpu.total, sum.gpu.level]), [13.6 * G, 16 * G, 'warn'], 'the GPU is counted once (nvidia-smi gives the whole GPU)');
  store.update(data({comfy: {running: true, at: 5000, cpu: 50, cores: 4, memory: {used: G, current: G, cache: 0, limit: 16 * G}}}), 5000);
  assert.equal(store.history.get('comfy').length, 2, 'the history grows per new sample');
  store.update(data({comfy: {running: true, at: 5000 + 11 * 60000, cpu: 50, memory: {used: G, current: G, cache: 0, limit: 16 * G}}}), 5000 + 11 * 60000);
  assert.equal(store.history.get('comfy').length, 1, 'and keeps 10 minutes');
  // Subscription usage pace severity and compact duration.
  const nowMs = Date.parse('2026-12-27T12:00:00Z');
  const win = (over) => ({kind: '7d', hours: 168, used: 30, resetsAt: new Date(nowMs + 4 * 24 * 3600e3).toISOString(), forecast: {atReset: 90, fullAt: ''}, ...over});
  assert.equal(R.shortDuration(96), '4日'); assert.equal(R.shortDuration(36), '1日'); assert.equal(R.shortDuration(14.9), '14時間'); assert.equal(R.shortDuration(0.5), '30分');
  assert.equal(R.usageSeverity(win({used: 4, forecast: {atReset: 140, fullAt: new Date(nowMs + 50 * 3600e3).toISOString()}}), nowMs), '', '<5% early-window blip stays green');
  assert.equal(R.usageSeverity(win({used: 35, forecast: {atReset: 135, fullAt: new Date(nowMs + 72 * 3600e3).toISOString()}}), nowMs), 'warn', '1.35x pace is amber');
  assert.equal(R.usageSeverity(win({used: 30, forecast: {atReset: 240, fullAt: new Date(nowMs + 40 * 3600e3).toISOString()}}), nowMs), 'crit', '2.4x pace is red');
  assert.equal(R.usageSeverity(win({used: 20, forecast: {atReset: 110, fullAt: new Date(nowMs - 3600e3).toISOString()}}), nowMs), 'warn', 'past fullAt does not trigger crit');
  assert.equal(R.usageSeverity(win({used: 88, forecast: {atReset: 95, fullAt: ''}}), nowMs), 'warn', '88% is amber even at safe pace');
  assert.equal(R.paceSeverity(win({used: 88, forecast: {atReset: 95, fullAt: ''}}), nowMs), '', 'pace itself stays unhighlighted at 0.95x');
  assert.equal(R.usageSeverity(win({kind: '5h', hours: 5, used: 72, forecast: {atReset: 180, fullAt: new Date(nowMs + 3600e3).toISOString()}}), nowMs), '', '5h window ignores forecast pace below 80%');
  assert.equal(R.usageSeverity(win({kind: '5h', hours: 5, used: 82, forecast: null}), nowMs), 'warn');
  assert.equal(R.usageSeverity(win({kind: '5h', hours: 5, used: 96, forecast: null}), nowMs), 'crit');
  ok('resources: header values and short values, levels, totals, history');

  // In the page: the header row, the sidebar line and totals; the row opens the tab.
  const env = await environment({status: 'running'}); env.setResourcesHandler(() => response(data({api: {running: true, at: 1, cpu: 97, cores: 3.9, cpuLimit: 4, memory: {used: 2 * G, current: 2 * G, cache: 0, limit: 8 * G}}})));
  await env.intervals.find((i) => i.ms === 4000).fn(); await flush();
  const row = env.card().children[0].children.find((n) => n.className === 'res-row');
  assert.equal(row.className, 'res-row'); assert.equal(row.hidden, false);
  assert.deepEqual(row.children.map((n) => n.className), ['res-metric res-cpu crit', 'res-metric res-memory']);
  assert.deepEqual(row.children[1].children[1].children.map((n) => [n.className, n.textContent]), [['res-long', '2.0/8.0 GB'], ['res-short', '2.0G']], 'both values; the narrow header shows the short one (CSS)');
  const nav = env.els['sandbox-nav'].children.find((n) => n.className.includes('nav-sandbox'));
  assert.ok(!nav.children.some((n) => n.className === 'nav-res'), 'no resource line under the name');
  const totals = env.els['res-totals']; assert.equal(totals.hidden, false); assert.equal(totals.children[0].textContent, '合計（動作中 1 台）'); assert.equal(totals.children[1].children[2].textContent, '3.9 / 16 コア'); assert.equal(totals.children[2].children[2].textContent, '2.0 / 32.0 GB');
  row.click(); assert.equal(env.card().dataset.tab, 'resources'); const panel = env.side('res-panel'); assert.equal(panel.hidden, false);
  assert.deepEqual(all(panel, (n) => n.className === 'res-head').map((n) => n.textContent), ['CPU', 'メモリ', 'ホーム']);
  assert(env.requests.some((r) => r.path === '/api/resources?focus=api'), 'the shown sandbox is the focus');
  ok('resources: the header row, the sidebar totals, the Resources tab');
  }
  {
  const paths = async (subscriptionKey) => {
    const env = await environment({push: true, subscriptionKey}); await flush();
    return [env.requests.map((r) => r.path).filter((p) => /unsubscribe|push\/subscribe/.test(p)), env.els['push-button'].hidden];
  };
  const key = Uint8Array.from(atob('B'.repeat(87) + '='), (c) => c.charCodeAt(0));
  assert.deepEqual(await paths(key.buffer), [['/api/push/subscribe'], true]);
  assert.deepEqual(await paths(new Uint8Array(65).buffer), [['/api/push/unsubscribe', 'browser-unsubscribe'], false], 'a key from before a reset: subscribe again');
  ok('push: a subscription made with another key is dropped and the button comes back');
  }
  {
  // Font loading: Regular loads eagerly (ASCII base subset), all Bold CSS rules
  // are detached so bold text synthesizes from Regular without FOIT/shift until
  // bold text appears; then Bold base loads before add() while non-base Bold
  // subsets register lazily with unicodeRange + display:swap in CSS declaration
  // order (so jis1 stays after cjk2). Data-Saver and 2G skip the webfont entirely.
  const makeRule = (props) => ({type: 5, style: {getPropertyValue: (k) => props[k] || ''}});
  const makeSheets = () => {
    const cssRules = [
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '400', src: 'url("/vendor/fonts/reg-extra.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+0100-024F'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '400', src: 'url("/vendor/fonts/reg-base.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+0000-00FF, U+2000-206F'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '700', src: 'url("/vendor/fonts/bold-extra.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+0100-024F'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '700', src: 'url("/vendor/fonts/bold-cjk2.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+3400-4DBF, U+4E00-9FFF, U+F900-FAFF'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '700', src: 'url("/vendor/fonts/bold-jis1.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+4E00-4E01'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '700', src: 'url("/vendor/fonts/bold-kana.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+3000-30FF'}),
      makeRule({'font-family': '"Iwato Term"', 'font-weight': '700', src: 'url("/vendor/fonts/bold-base.woff2") format("woff2")', 'ascent-override': '95%', 'descent-override': '30%', 'unicode-range': 'U+0-FF, U+2000-206F'})
    ];
    return [{cssRules, deleteRule(i) { cssRules.splice(i, 1); }}];
  };
  const runFont = async ({connection, faces = [{}], reject = false, boldDeferred = null, boldReject = false} = {}) => {
    const loaded = [], added = [], boldFaces = [], eagerLoads = [];
    const styleSheets = makeSheets();
    const fonts = {
      load: (spec) => { loaded.push(spec); return reject ? Promise.reject(new Error('not served')) : Promise.resolve(faces); },
      add: (face) => { added.push(face); },
      addEventListener() {}
    };
    class MockFontFace {
      constructor(family, src, desc) { this.family = family; this.src = src; this.desc = desc; boldFaces.push(this); }
      load() {
        eagerLoads.push(this);
        if (boldDeferred) return boldDeferred.promise.then(() => this);
        return boldReject ? Promise.reject(new Error('bold failed')) : Promise.resolve(this);
      }
    }
    const env = await environment({status: 'running', fonts, connection, styleSheets, FontFace: MockFontFace});
    env.buttons()[2].click(); await flush();
    env.sockets.at(-1).open();
    return {env, loaded, added, boldFaces, eagerLoads, styleSheets, fontFamily: env.terminals.at(-1).options.fontFamily};
  };
  const boldWait = deferred();
  const normal = await runFont({connection: {saveData: false, effectiveType: '4g'}, boldDeferred: boldWait});
  assert.deepEqual(normal.loaded, ['12px "Iwato Term"'], 'only Regular loads eagerly');
  assert.equal(normal.styleSheets[0].cssRules.length, 2, 'all Bold @font-face subsets detached from CSS');
  assert(normal.fontFamily.includes('"Iwato Term"'));
  assert.equal(normal.boldFaces.length, 0, 'Bold is not requested before bold text appears');
  // Plain output does not load Bold.
  normal.env.terminals.at(-1).styles = new Map([[1, {flags: 0}]]);
  normal.env.sockets.at(-1).receive('plain\r\n'); await flush();
  assert.equal(normal.boldFaces.length, 0, 'plain styles do not trigger Bold');
  // Bold style: only base calls load() eagerly; nothing is added to document.fonts
  // until base resolves (otherwise weight-700 matching stops synthesizing bold for
  // ASCII and shifts columns). Once base resolves, non-base subsets register lazily
  // with display:swap in CSS declaration order (jis1 after cjk2).
  normal.env.terminals.at(-1).styles.set(2, {flags: 1});
  normal.env.sockets.at(-1).receive('bold\r\n'); await flush();
  assert.equal(normal.boldFaces.length, 1, 'only base FontFace created while base downloads');
  assert.equal(normal.eagerLoads.length, 1, 'only base subset calls load() eagerly');
  assert.equal(normal.eagerLoads[0].src, 'url("/vendor/fonts/bold-base.woff2") format("woff2")');
  assert.deepEqual(JSON.parse(JSON.stringify(normal.eagerLoads[0].desc)), {
    weight: '700', style: 'normal', ascentOverride: '95%', descentOverride: '30%', unicodeRange: 'U+0-FF, U+2000-206F'
  });
  assert.equal(normal.added.length, 0, 'no Bold face added to document.fonts while base is downloading');
  boldWait.resolve(); await flush();
  assert.equal(normal.boldFaces.length, 5, 'all 5 Bold FontFace subsets created after base loads');
  assert.equal(normal.eagerLoads.length, 1, 'non-base subsets never call load() eagerly');
  assert.deepEqual(normal.added.map((f) => f.src), [
    'url("/vendor/fonts/bold-base.woff2") format("woff2")',
    'url("/vendor/fonts/bold-extra.woff2") format("woff2")',
    'url("/vendor/fonts/bold-cjk2.woff2") format("woff2")',
    'url("/vendor/fonts/bold-jis1.woff2") format("woff2")',
    'url("/vendor/fonts/bold-kana.woff2") format("woff2")'
  ], 'base added first, then non-base subsets in declaration order (jis1 after cjk2)');
  assert(normal.added.slice(1).every((f) => f.desc.display === 'swap' && f.desc.unicodeRange), 'non-base Bold subsets use display:swap and unicodeRange');
  // Subsequent frames do not re-load Bold.
  normal.env.sockets.at(-1).receive('more\r\n'); await flush();
  assert.equal(normal.boldFaces.length, 5);
  // Bold base load failure stays on synthesized bold without adding any Bold face.
  const boldFail = await runFont({boldReject: true});
  boldFail.env.terminals.at(-1).styles = new Map([[1, {flags: 1}]]);
  boldFail.env.sockets.at(-1).receive('bold\r\n'); await flush();
  assert.equal(boldFail.eagerLoads.length, 1);
  assert.equal(boldFail.added.length, 0, 'failed Bold base adds no Bold faces');
  const noConn = await runFont();
  assert.deepEqual(noConn.loaded, ['12px "Iwato Term"']);
  assert(noConn.fontFamily.includes('"Iwato Term"'));
  const empty = await runFont({faces: []});
  assert(!empty.fontFamily.includes('"Iwato Term"'), 'no loaded faces keeps fallback');
  const rejected = await runFont({reject: true});
  assert(!rejected.fontFamily.includes('"Iwato Term"'), 'load failure keeps fallback');
  for (const conn of [{saveData: true, effectiveType: '4g'}, {saveData: false, effectiveType: '2g'}, {saveData: false, effectiveType: 'slow-2g'}]) {
    const skipped = await runFont({connection: conn});
    assert.deepEqual(skipped.loaded, [], 'skips webfont on ' + JSON.stringify(conn));
    assert.equal(skipped.boldFaces.length, 0);
    assert(!skipped.fontFamily.includes('"Iwato Term"'), 'stays on fallback on ' + JSON.stringify(conn));
  }
  // Verify web/styles.css WOFF2 subset declarations: cjk2 before jis1, U+23FA (⏺) excluded,
  // and no Reserved Font Name ("Moralerspace") in CSS font-family or font URLs (SIL OFL-1.1).
  const stylesCss = fs.readFileSync(root + 'styles.css', 'utf8');
  const stylesNoComments = stylesCss.replace(/\/\*[\s\S]*?\*\//g, '');
  assert(!/moralerspace/i.test(stylesNoComments), 'styles.css must not use Reserved Font Name in CSS rules');
  const editorJs = fs.readFileSync(root + 'editor.js', 'utf8');
  assert(!/moralerspace/i.test(editorJs), 'editor.js must not use Reserved Font Name');
  const fontRules = [...stylesCss.matchAll(/@font-face\{([^}]+)\}/g)].map((m) => m[1]);
  const subsetRules = fontRules.filter((r) => r.includes('iwato-mono-2.0.0-'));
  assert.equal(subsetRules.length, 20, '2 families x 2 weights x 5 WOFF2 subsets in styles.css');
  for (const fam of ['Iwato Mono', 'Iwato Term']) {
    for (const [w, name] of [['400', 'regular'], ['700', 'bold']]) {
      const group = subsetRules.filter((r) => r.includes(`font-family:"${fam}"`) && r.includes(`font-weight:${w}`));
      assert.deepEqual(
        group.map((r) => r.match(/iwato-mono-2\.0\.0-(?:regular|bold)-([a-z0-9]+)\.woff2/)[1]),
        ['extra', 'cjk2', 'jis1', 'kana', 'base'],
        `${fam} ${name} subset order`
      );
      for (const r of group) {
        const subset = r.match(/iwato-mono-2\.0\.0-(?:regular|bold)-([a-z0-9]+)\.woff2/)[1];
        const wantDisplay = subset === 'base' ? 'font-display:block' : 'font-display:swap';
        assert(r.includes(wantDisplay), `${fam} ${name}-${subset} must use ${wantDisplay}`);
        const ur = r.match(/unicode-range:([^;]+)/)[1];
        const covers23FA = ur.split(',').some((p) => {
          const m = p.trim().match(/^U\+([0-9A-F]+)(?:-([0-9A-F]+))?$/i);
          const a = parseInt(m[1], 16), b = m[2] ? parseInt(m[2], 16) : a;
          return 0x23fa >= a && 0x23fa <= b;
        });
        assert(!covers23FA, `${fam} ${name} must not cover U+23FA (⏺)`);
      }
    }
  }
  ok('font loading: WOFF2 unicode-range subsets, lazy Bold detach/load, Data-Saver / 2G fallback');
  }
  {
  // /api/resources polling pauses while the mobile on-screen keyboard is open, and catches up when closed if stale or unloaded.
  const env = await environment({status: 'running'});
  const D = vm.runInContext('Date', env.context);
  const realNow = D.now;
  let clock = realNow.call(D);
  D.now = () => clock;
  try {
    env.buttons()[2].click(); await flush(); env.sockets.at(-1).open();
    const resCount = () => env.requests.filter((r) => r.path.startsWith('/api/resources')).length;
    const resTick = async () => { env.intervals.find((i) => i.ms === 4000).fn(); await flush(); };
    const surface = env.card().children[4], viewport = env.win.visualViewport;
    await resTick();
    const afterInitial = resCount();
    // Open keyboard: polling pauses.
    env.document.activeElement = surface.children[0];
    viewport.height = 450; viewport.offsetTop = 0; viewport.listeners.resize(); await flush();
    assert(env.els['app-shell'].className.includes('keyboard-open'));
    clock += 1000;
    await resTick();
    assert.equal(resCount(), afterInitial, 'no /api/resources poll while keyboard is open');
    // Close keyboard while still fresh (< 4s): no immediate catch-up fetch.
    viewport.height = 800; viewport.listeners.resize(); await flush();
    assert(!env.els['app-shell'].className.includes('keyboard-open'));
    assert.equal(resCount(), afterInitial, 'fresh close does not trigger an extra fetch');
    await resTick();
    assert.equal(resCount(), afterInitial + 1, 'polling resumes after keyboard closes');
    // Open keyboard again, let data go stale (>= 4s), skip poll, then close: catches up immediately.
    viewport.height = 450; viewport.listeners.resize(); await flush();
    clock += 5000;
    await resTick();
    assert.equal(resCount(), afterInitial + 1, 'still paused while keyboard stays open');
    viewport.height = 800; viewport.listeners.resize(); await flush();
    assert.equal(resCount(), afterInitial + 2, 'closing after >= 4s refreshes immediately');
  } finally {
    D.now = realNow;
  }
  // If initial load failed (!resStore.loaded), closing the keyboard fetches immediately even within 4s.
  {
    const unloaded = await environment({noSandboxes: true});
    let failFirst = true;
    unloaded.setResourcesHandler(() => failFirst ? (failFirst = false, response({error: 'temporary'}, 500)) : response({sandboxes: {}, host: {cpus: 16, memory: 32 * 2 ** 30}, settings: {}}));
    unloaded.setSandboxHandler(() => response({fake: true, sandboxes: [{name: 'api', status: 'running', detail: ''}]}));
    await unloaded.tickPoll();
    const uCount = () => unloaded.requests.filter((r) => r.path.startsWith('/api/resources')).length;
    assert.equal(uCount(), 1, 'initial /api/resources failed so resStore.loaded stays false');
    unloaded.buttons()[2].click(); await flush(); unloaded.sockets.at(-1).open();
    unloaded.document.activeElement = unloaded.card().children[4].children[0];
    unloaded.win.visualViewport.height = 450; unloaded.win.visualViewport.listeners.resize(); await flush();
    unloaded.win.visualViewport.height = 800; unloaded.win.visualViewport.listeners.resize(); await flush();
    assert.equal(uCount(), 2, 'closing keyboard refreshes immediately while !resStore.loaded even within 4s');
  }
  ok('resources polling pauses while the on-screen keyboard is open and refreshes on close when stale or unloaded');
  }
  {
  // /api/terminals polling pauses while the mobile on-screen keyboard is open, and catches up on close if stale or unloaded.
  const env = await environment({status: 'running'});
  const D = vm.runInContext('Date', env.context);
  const realNow = D.now;
  let clock = realNow.call(D);
  D.now = () => clock;
  try {
    env.buttons()[2].click(); await flush(); env.sockets.at(-1).open();
    const termCount = () => env.requests.filter((r) => r.path === '/api/terminals').length;
    const termTick = async () => { env.intervals.find((i) => i.ms === 3000).fn(); await flush(); };
    const surface = env.card().children[4], viewport = env.win.visualViewport;
    await termTick();
    const afterInitial = termCount();
    // Open keyboard: polling pauses.
    env.document.activeElement = surface.children[0];
    viewport.height = 450; viewport.offsetTop = 0; viewport.listeners.resize(); await flush();
    assert(env.els['app-shell'].className.includes('keyboard-open'));
    clock += 1000;
    await termTick();
    assert.equal(termCount(), afterInitial, 'no /api/terminals poll while keyboard is open');
    // Close keyboard while still fresh (< 3s): no immediate catch-up fetch.
    viewport.height = 800; viewport.listeners.resize(); await flush();
    assert(!env.els['app-shell'].className.includes('keyboard-open'));
    assert.equal(termCount(), afterInitial, 'fresh close does not trigger an extra /api/terminals fetch');
    await termTick();
    assert.equal(termCount(), afterInitial + 1, 'polling resumes after keyboard closes');
    // Open keyboard again, let data go stale (>= 3s), skip poll, then close: catches up immediately.
    viewport.height = 450; viewport.listeners.resize(); await flush();
    clock += 4000;
    await termTick();
    assert.equal(termCount(), afterInitial + 1, 'still paused while keyboard stays open');
    viewport.height = 800; viewport.listeners.resize(); await flush();
    assert.equal(termCount(), afterInitial + 2, 'closing after >= 3s refreshes /api/terminals immediately');
  } finally {
    D.now = realNow;
  }
  // If initial load failed (!termPoll.at), closing the keyboard fetches immediately even within 3s.
  {
    const unloaded = await environment({noSandboxes: true});
    let failFirst = true;
    unloaded.setTermStatesHandler(() => failFirst ? (failFirst = false, response({error: 'temporary'}, 500)) : response({terminals: []}, 200, {ETag: 'W/"ok"'}));
    unloaded.setSandboxHandler(() => response({fake: true, sandboxes: [{name: 'api', status: 'running', detail: ''}]}));
    await unloaded.tickPoll();
    const uCount = () => unloaded.requests.filter((r) => r.path === '/api/terminals').length;
    assert.equal(uCount(), 1, 'initial /api/terminals failed so termPoll.at stays 0');
    unloaded.buttons()[2].click(); await flush(); unloaded.sockets.at(-1).open();
    unloaded.document.activeElement = unloaded.card().children[4].children[0];
    unloaded.win.visualViewport.height = 450; unloaded.win.visualViewport.listeners.resize(); await flush();
    unloaded.win.visualViewport.height = 800; unloaded.win.visualViewport.listeners.resize(); await flush();
    assert.equal(uCount(), 2, 'closing keyboard refreshes immediately while !termPoll.at even within 3s');
  }
  ok('terminals polling pauses while the on-screen keyboard is open and refreshes on close when stale or unloaded');
  }
  {
  // /api/terminals sends If-None-Match, skips DOM work on 304, updates on new ETag, and resets cache when a card is added.
  const env = await environment({noSandboxes: true, terms: ['main']});
  let sandboxes = [{name: 'api', status: 'running', detail: ''}];
  let etag = 'W/"v1"';
  let states = [{sandbox: 'api', term: 'main', topic: 'Topic 1'}];
  let deferredResp = null;
  env.setSandboxHandler(() => response({fake: true, sandboxes}));
  env.setTermStatesHandler((_path, opt) => {
    if (deferredResp) { const d = deferredResp; deferredResp = null; return d.promise; }
    if (opt?.headers?.['If-None-Match'] === etag) {
      return {ok: false, status: 304, headers: {get: (k) => k.toLowerCase() === 'etag' ? etag : null}, json: async () => { throw new Error('304 must not read json'); }};
    }
    return response({terminals: states}, 200, {ETag: etag});
  });
  const termReqs = () => env.requests.filter((r) => r.path === '/api/terminals');
  const termTick = async () => { env.intervals.find((i) => i.ms === 3000).fn(); await flush(); };
  await env.tickPoll();
  assert.equal(termReqs().length, 1);
  assert.equal(termReqs()[0].headers['If-None-Match'], undefined, 'initial request omits If-None-Match');
  assert.equal(env.els['nav-current-title'].textContent, 'Topic 1', 'initial 200 populates terminal topic');

  // Unchanged poll sends If-None-Match and 304 skips redundant DOM updates without errors.
  const writesBefore = env.els['nav-current-title'].textWrites;
  await termTick();
  assert.equal(termReqs().length, 2);
  assert.equal(termReqs()[1].headers['If-None-Match'], 'W/"v1"');
  assert.equal(env.els['nav-current-title'].textWrites, writesBefore, '304 skips setTermStates DOM work');

  // Changed state on server returns 200 with a new ETag and updates UI.
  etag = 'W/"v2"';
  states = [{sandbox: 'api', term: 'main', topic: 'Topic 2'}, {sandbox: 'web', term: 'main', topic: 'Web topic'}];
  await termTick();
  assert.equal(termReqs()[2].headers['If-None-Match'], 'W/"v1"');
  assert.equal(env.els['nav-current-title'].textContent, 'Topic 2');

  // Adding a new card resets the cached ETag so the next poll omits If-None-Match and populates the new card.
  sandboxes = [{name: 'api', status: 'running', detail: ''}, {name: 'web', status: 'running', detail: ''}];
  await env.tickPoll();
  await termTick();
  assert.equal(termReqs()[3].headers['If-None-Match'], undefined, 'new card resets cached ETag');
  const webTabs = env.els['sandbox-nav'].children.filter((n) => n.className === 'term-tabs')[1];
  assert(webTabs && JSON.stringify(webTabs.children.map(function walk(n) { return [n.textContent, n.children.map(walk)]; })).includes('Web topic'), 'new card receives its terminal topic after cache reset');

  // Concurrent race: an in-flight 304 completing after a new card is added must not restore the old ETag.
  const wait = deferred();
  deferredResp = wait;
  await termTick();
  assert.equal(termReqs()[4].headers['If-None-Match'], 'W/"v2"');
  sandboxes = [...sandboxes, {name: 'worker', status: 'running', detail: ''}];
  await env.tickPoll();
  wait.resolve({ok: false, status: 304, headers: {get: (k) => k.toLowerCase() === 'etag' ? 'W/"v2"' : null}, json: async () => { throw new Error('304 must not read json'); }});
  await flush();
  await termTick();
  assert.equal(termReqs()[5].headers['If-None-Match'], undefined, 'in-flight 304 does not restore ETag cleared by a new card');

  // If loadTerms fails when a new terminal appears, the ETag cache is cleared so the next tick retries even if /api/terminals is unchanged.
  let listCalls = 0, failListOnce = true;
  env.setTermHandler(() => {
    listCalls++;
    if (failListOnce) { failListOnce = false; return response({error: 'busy'}, 500); }
    return response({terminals: ['main', '2'], multi: true});
  });
  etag = 'W/"v3"';
  states = [{sandbox: 'api', term: 'main', topic: 'Topic 2'}, {sandbox: 'api', term: '2', topic: 'Second'}, {sandbox: 'web', term: 'main', topic: 'Web topic'}];
  await termTick();
  assert.equal(listCalls, 1, 'initial loadTerms attempted on new terminal');
  await termTick();
  assert.equal(termReqs().at(-1).headers['If-None-Match'], undefined, 'failed loadTerms cleared ETag so next tick retries without 304');
  assert.equal(listCalls, 2, 'loadTerms retried on next tick');
  // Once termNames caught up, one confirming 200 stores the ETag and subsequent ticks go back to conditional 304.
  await termTick();
  assert.equal(listCalls, 2, 'no extra loadTerms once termNames caught up');
  await termTick();
  assert.equal(termReqs().at(-1).headers['If-None-Match'], 'W/"v3"', 'after loadTerms succeeds, ETag caching resumes');

  // Session invalidation clears the cached ETag so re-authentication fetches without If-None-Match.
  env.setSandboxHandler(() => response({error: 'expired'}, 401));
  await env.tickPoll();
  env.setSandboxHandler(() => response({fake: true, sandboxes}));
  env.els['login-input'].value = 'http://127.0.0.1:8765/#token=' + 'c'.repeat(64);
  env.els['login-form'].listeners.submit({preventDefault() {}});
  await flush();
  assert.equal(termReqs().at(-1).headers['If-None-Match'], undefined, 're-auth after session invalidation omits stale If-None-Match');
  ok('terminals polling uses If-None-Match / 304 to skip DOM work, retries failed loadTerms, and resets cache on new cards or re-auth');
  }
  {
  // /api/sandboxes sends If-None-Match, skips redundant card updates on 304, refreshes open Policy tab, clears ETag on error/mutation/re-auth, and guards in-flight races.
  const env = await environment({noSandboxes: true});
  let etag = 'W/"sb1"';
  let sandboxes = [{name: 'api', status: 'running', detail: '', pending: []}];
  let failOnce = false;
  let deferredResp = null;
  let proposalCalls = 0;
  env.setProposalHandler(() => { proposalCalls++; return response({available: true, pending: [], recent: []}); });
  env.setSandboxHandler((_path, opt) => {
    if (deferredResp) { const d = deferredResp; deferredResp = null; return d.promise; }
    if (failOnce) { failOnce = false; return response({error: 'temporary'}, 500); }
    if (opt?.headers?.['If-None-Match'] === etag) {
      return {ok: false, status: 304, headers: {get: (k) => k.toLowerCase() === 'etag' ? etag : null}, json: async () => { throw new Error('304 must not read json'); }};
    }
    return response({fake: true, sandboxes, server: {version: '0.3.0', commit: '98cb328', built: '2026-10-04T03:04:00Z'}}, 200, {ETag: etag});
  });
  const sbReqs = () => env.requests.filter((r) => r.path === '/api/sandboxes' && (!r.method || r.method === 'GET'));

  // First poll after custom handler setup (initial authenticate used default handler with no ETag).
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], undefined, 'first poll without cached ETag omits If-None-Match');
  const badge = env.card().children[0].children[1];
  assert.equal(badge.dataset.state, 'running', 'initial 200 populates card status');
  const badgeWritesBefore = badge.textWrites;
  const buildWritesBefore = env.els['server-build'].textWrites;

  // Unchanged poll sends If-None-Match and 304 skips card.update and renderBuild DOM writes.
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb1"');
  assert.equal(badge.textWrites, badgeWritesBefore, '304 skips redundant card badge update');
  assert.equal(env.els['server-build'].textWrites, buildWritesBefore, '304 skips redundant renderBuild');
  assert.equal(env.els.notice.hidden, true, '304 raises no notice');

  // While the Policy tab is open on the selected card, 304 still refreshes /proposals on the 10s cadence.
  const [termTab, policyTab] = env.card().children[2].children[0].children;
  policyTab.click();
  await flush();
  const propBefore = proposalCalls;
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb1"');
  assert.equal(proposalCalls, propBefore + 1, '304 still refreshes open policy tab');
  termTab.click();
  await flush();

  // Hidden-tab 200 with a new pending agent proposal: returning visible on 304 still updates badges/title.
  env.document.hidden = true;
  etag = 'W/"sb-pending"';
  sandboxes = [{name: 'api', status: 'running', detail: '', pending: [{id: 'e'.repeat(32), state: 'pending-approval', source: 'agent', summary: 'curl -> example.com:443', endpoints: []}]}];
  env.els['refresh-button'].click();
  await flush();
  assert.equal(env.document.title, 'Iwato', 'hidden 200 deferred pollProposals');
  env.document.hidden = false;
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb-pending"');
  assert.equal(env.document.title, '(1) Iwato', 'visible 304 applies pending agent proposal badge/title');

  // Active autoStopAt countdown still updates on 304.
  etag = 'W/"sb-autostop"';
  sandboxes = [{name: 'api', status: 'running', detail: '', autoStopAt: Math.floor(Date.now() / 1000) + 60, pending: []}];
  await env.tickPoll();
  const detail = env.card().children[1];
  const detailWritesBefore = detail.textWrites;
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb-autostop"');
  assert(detail.textWrites > detailWritesBefore, '304 refreshes autoStopAt countdown text');

  // If a running terminal disconnects after a 200 already reported stopped, the subsequent 304 disposes the stale screen and shows the placeholder.
  env.buttons()[2].click();
  await flush();
  const termSock = env.sockets.at(-1);
  const termInst = env.terminals.at(-1);
  termSock.open();
  await flush();
  etag = 'W/"sb2"';
  sandboxes = [{name: 'api', status: 'stopped', detail: '', pending: null}];
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb-autostop"');
  assert.equal(badge.dataset.state, 'stopped', '200 with new ETag updates card status');
  assert.equal(termInst.disposed, undefined, 'terminal stays while socket is still desired');
  termSock.close(1000);
  await flush();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb2"', 'onclose 1000 poll uses new ETag');
  assert.equal(termInst.disposed, true, '304 disposes stale terminal once desired is false on stopped sandbox');
  assert.equal(env.card().children[4].children[1].hidden, false, '304 shows stopped placeholder after disposing terminal');

  // Failed poll clears cached ETag so recovery omits If-None-Match, gets 200, and clears error notice.
  failOnce = true;
  await env.tickPoll();
  assert.equal(env.els.notice.hidden, false, 'failed poll shows notice');
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], undefined, 'recovery poll after error omits stale If-None-Match');
  assert.equal(env.els.notice.hidden, true, 'recovery 200 clears notice');
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb2"', 'ETag caching resumes after recovery');

  // Concurrent race: an in-flight 304 completing when refresh button forces a refresh must not restore stale ETag.
  const wait = deferred();
  deferredResp = wait;
  const pollPromise = env.tickPoll();
  await flush();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb2"');
  env.els['refresh-button'].click();
  wait.resolve({ok: false, status: 304, headers: {get: (k) => k.toLowerCase() === 'etag' ? 'W/"sb2"' : null}, json: async () => { throw new Error('304 must not read json'); }});
  await pollPromise;
  await flush();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], undefined, 'forced refresh omits If-None-Match after waiting for in-flight 304');

  // Session invalidation clears cached ETag so re-authentication omits If-None-Match.
  await env.tickPoll();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], 'W/"sb2"');
  env.setSandboxHandler(() => response({error: 'expired'}, 401));
  await env.tickPoll();
  env.setSandboxHandler((_path, opt) => {
    if (opt?.headers?.['If-None-Match'] === etag) {
      return {ok: false, status: 304, headers: {get: (k) => k.toLowerCase() === 'etag' ? etag : null}, json: async () => { throw new Error('304 must not read json'); }};
    }
    return response({fake: true, sandboxes, server: {version: '0.3.0', commit: '98cb328', built: '2026-10-04T03:04:00Z'}}, 200, {ETag: etag});
  });
  env.els['login-input'].value = 'http://127.0.0.1:8765/#token=' + 'd'.repeat(64);
  env.els['login-form'].listeners.submit({preventDefault() {}});
  await flush();
  assert.equal(sbReqs().at(-1).headers['If-None-Match'], undefined, 're-auth after invalidateSession omits stale If-None-Match');
  ok('sandboxes polling uses If-None-Match / 304 to skip card updates and resets cache on error, force, or re-auth');
  }
  {
  // Open network mode: create checkbox sends openNetwork and resets; policy tab shows status, toggles, and renders iwato_open_network cleanly.
  const env = await environment({status: 'running'});
  let openNet = false;
  const openPosts = [];
  env.setProposalHandler((path, opt) => {
    if (path.endsWith('/policy/open-network') && opt?.method === 'POST') {
      const body = JSON.parse(opt.body);
      openPosts.push(body);
      openNet = Boolean(body.enabled);
      return response({ok: true, enabled: openNet, version: 2});
    }
    return response({
      available: true, openNetwork: openNet, pending: [], rejected: [], unlinked: [], changes: [],
      policy: {
        version: 2, active: 2, loaded: true,
        rules: openNet ? [{
          name: 'iwato_open_network', source: 'open-network', binaries: ['/**'], presets: [], chunks: [],
          endpoints: [{host: '', ports: [80, 443], inspect: '', enforcement: '', access: '', rules: [], deny: [], allowedIps: ['1.0.0.0/8', '2.0.0.0/7'], observed: [], denied: []}]
        }] : []
      }
    });
  });
  env.els['create-button'].click();
  await flush();
  env.els['create-name'].value = 'open-box';
  env.els['create-open-network'].checked = true;
  env.els['create-form'].listeners.submit({preventDefault() {}});
  await flush();
  const createReq = env.requests.filter(r => r.path === '/api/sandboxes' && r.method === 'POST').at(-1);
  assert.equal(JSON.parse(createReq.body).openNetwork, true, 'create form sends openNetwork: true');
  assert.equal(env.els['create-open-network'].checked, false, 'create form resets openNetwork checkbox');

  // Policy tab toggle and iwato_open_network rule rendering.
  const all = (n) => [n, ...(n.children || []).flatMap(all)];
  env.card().children[2].children[0].children[1].click();
  await flush();
  const policyPanel = env.policy();
  const openBox = all(policyPanel).find(n => n.className.includes('policy-open-network'));
  assert(openBox && !openBox.hidden, 'policy tab shows open network mode section');
  assert.equal(openBox.dataset.enabled, 'false');
  env.setConfirm(true);
  all(openBox).find(n => n.tagName === 'button').click();
  await flush();
  assert.deepEqual(openPosts, [{enabled: true}], 'enable button posts {enabled: true}');
  assert.equal(openBox.dataset.enabled, 'true');
  const ruleRow = all(policyPanel).find(n => n.dataset?.rule === 'iwato_open_network');
  assert(ruleRow, 'iwato_open_network rule rendered');
  assert.equal(all(ruleRow).find(n => n.className.includes('policy-addto')), undefined, 'iwato_open_network hides addEndpoint');
  const ipsLine = all(ruleRow).find(n => n.className.includes('policy-allowed-ips'));
  assert(ipsLine && !ipsLine.children[0].textContent.includes('1.0.0.0/8'), 'iwato_open_network shows summary instead of raw CIDRs');
  ok('open network mode: create checkbox, policy tab toggle, and concise rule rendering');
  }
  console.log('\n' + tests + ' UI behavior tests passed. These are VM unit tests, not rendered-browser validation.');
})().catch(error => { console.error(error); process.exitCode = 1; });
