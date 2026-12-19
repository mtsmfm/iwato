'use strict';
// The files tab (ファイル) in a real browser against `serve -fake`: a folder
// (remembered), quick open by words in the path (Ctrl+P, arrows, Enter, Esc;
// the 「ファイルを開く」 button on phones), editing with the unsaved mark,
// saving (Ctrl+S or 「保存」), a save refused because the file changed
// meanwhile (overwrite, reload), the folder's list (beside the text, in
// turns with it on phones; back, forward, up, breadcrumbs), a binary file refused, images previewed (PNG, SVG,
// WebP; HTML named .png refused), audio and video played (Range), Ctrl+P left to the terminal, and a
// stopped sandbox, uploads (dropped, picked, replacing, progress, 中止) and downloads (a folder as a zip). The text is CodeMirror: Go and JavaScript highlighted,
// Ctrl+F's search, no CSP violations. A Markdown preview. Saves
// screenshots. Usage
// (AGENTS.md):
//   cd ~/.cache/iwato-browser && NODE_PATH=$PWD/node_modules mise exec node@24 -- node <repo>/scripts/editor-check.cjs [--phone]
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-editor-'));
const phone = process.argv.includes('--phone');
const failures = [];
const check = (ok, what) => { console.log((ok ? 'PASS ' : 'FAIL ') + what); if (!ok) failures.push(what); };

// mark finds the element under scope (CSS) whose text is text (a button,
// a tab, an option) and gives it a selector to click.
let marks = 0;
async function mark(page, scope, text, tags = 'button, [role=tab], [role=option], li') {
  const id = 'm' + (++marks);
  const found = await page.evaluate(([scope, text, tags, id]) => {
    const root = document.querySelector(scope);
    const el = root && [...root.querySelectorAll(tags)].find((e) => e.offsetParent !== null && (e.getAttribute('aria-label') === text || e.textContent.trim() === text));
    if (el) el.dataset.check = id;
    return !!el;
  }, [scope, text, tags, id]);
  if (!found) throw new Error('not found: ' + text + ' in ' + scope);
  return '[data-check="' + id + '"]';
}
const click = async (page, scope, text, tags) => page.click(await mark(page, scope, text, tags));

const panelSel = '.terminal-card.selected .editor-panel';
const textSel = panelSel + ' .editor-text';
const quickSel = panelSel + ' .editor-quick';
const mod = process.platform === 'darwin' ? 'Meta' : 'Control';

(async () => {
  execFileSync('go', ['build', '-tags', 'uitest', '-o', path.join(dir, 'iwato'), '.'], { cwd: repo, stdio: 'inherit' });
  const server = spawn(path.join(dir, 'iwato'), ['serve', '-fake', '-listen', '127.0.0.1:0'], { cwd: dir });
  const url = await new Promise((resolve, reject) => {
    let out = '';
    server.stdout.on('data', (d) => { out += d; const m = out.match(/(http:\/\/127\.0\.0\.1:\d+\/)(#token=[0-9a-f]+)/); if (m) resolve(m[1] + m[2]); });
    server.on('exit', () => reject(new Error('serve -fake exited: ' + out)));
  });
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext(phone
      ? { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2, locale: 'ja-JP' }
      : { viewport: { width: 1280, height: 860 }, locale: 'ja-JP' });
    // The text is CodeMirror (web/vendor/codemirror.js): read and place
    // the cursor through its view. CSP violations are failures.
    await context.addInitScript(() => {
      const view = (sel) => { const el = document.querySelector(sel); return el && window.IwatoCodeMirror?.EditorView.findFromDOM(el); };
      window.__editorText = (sel) => view(sel)?.state.doc.toString() ?? '';
      window.__editorFocus = (sel) => view(sel)?.focus();
      window.__editorEnd = (sel) => { const v = view(sel); v.focus(); v.dispatch({ selection: { anchor: v.state.doc.length } }); };
      window.__csp = [];
      document.addEventListener('securitypolicyviolation', (e) => window.__csp.push(e.violatedDirective + ' ' + e.blockedURI));
    });
    const page = await context.newPage();
    page.on('pageerror', (e) => failures.push('page error: ' + e.message));
    page.on('console', (m) => { if (m.type() === 'error') console.log('console: ' + m.text()); });
    await page.goto(url);
    await page.waitForSelector('.terminal-card.selected');
    const shot = (name) => page.screenshot({ path: path.join(dir, name) });
    const status = () => page.evaluate((sel) => document.querySelector(sel).textContent, panelSel + ' .editor-status');
    // Another editor (another tab or device): the API with the session.
    const external = (p, content) => page.evaluate(async ([p, content]) => {
      const { csrf } = await (await fetch('/api/session')).json();
      const cur = await (await fetch('/api/sandboxes/dev/editor/file?path=' + encodeURIComponent(p))).json();
      const r = await fetch('/api/sandboxes/dev/editor/file', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ path: p, content, base: cur.version }) });
      return r.status;
    }, [p, content]);
    const read = (p) => page.evaluate(async (p) => (await (await fetch('/api/sandboxes/dev/editor/file?path=' + encodeURIComponent(p))).json()).content, p);

    if (await page.evaluate(() => [...document.querySelectorAll('.terminal-card.selected button')].some((b) => b.textContent.trim() === '起動' && b.offsetParent && !b.disabled))) {
      await click(page, '.terminal-card.selected', '起動');
    }
    await page.waitForSelector('.terminal-card.selected .badge[data-state=running]');

    await click(page, '.terminal-card.selected .card-tabs', 'ファイル');
    await page.waitForSelector(panelSel + (phone ? ' .editor-list' : ' .editor-empty'), { state: 'visible' }); // a phone starts with the list
    await shot('editor-empty.png');

    // The folder: typed (the ✎ button; a phone's is in the address bar's
    // ⋯ menu), then remembered for the sandbox.
    const crumbs = () => page.evaluate((sel) => [...document.querySelectorAll(sel)].map((b) => b.textContent).join(' '), panelSel + ' .editor-crumb');
    // pick chooses label in the menu opener opens (a phone's ⋯).
    const pick = async (opener, label) => {
      await page.click(opener);
      await page.locator(panelSel + ' .editor-menu-item').filter({ hasText: new RegExp('^' + label + '$') }).click();
    };
    const rowSel = (p, part) => listSel + ' .editor-list-row:has(.editor-entry[data-path="' + p + '"]) ' + part;
    const typeDir = async (value) => {
      if (phone) await pick(panelSel + ' .editor-nav-more', 'パスを入力');
      else await page.click(panelSel + ' .editor-dir-edit');
      await page.fill(panelSel + ' .editor-dir', value);
      // Enter asks whether it is a file first: wait for the answer and
      // what the page does with it.
      const asked = page.waitForResponse((r) => r.url().includes('/editor/stat?'));
      await page.keyboard.press('Enter');
      await (await asked).finished();
      await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => setTimeout(done))));
    };
    await typeDir('./work/iwato/');
    check(await page.evaluate(() => localStorage.getItem('iwato-editor-dir:dev')) === '/home/dev/work/iwato', 'the folder is normalized and remembered (/home/dev/work/iwato)');
    check(await crumbs() === '~ work iwato' && await page.isHidden(panelSel + ' .editor-dir'), 'the breadcrumbs show the home as ~ (' + await crumbs() + ')');

    // Quick open: Ctrl+P on a PC, the button on a phone.
    if (phone) await click(page, panelSel, 'ファイルを開く');
    else await page.keyboard.press(mod + '+P');
    await page.waitForSelector(quickSel, { state: 'visible' });
    check(await page.evaluate((sel) => document.activeElement === document.querySelector(sel), quickSel + ' input'), 'the quick open input has the keyboard');
    await page.waitForFunction((sel) => /件/.test(document.querySelector(sel)?.textContent), quickSel + ' .editor-quick-meta');
    check(await page.evaluate((sel) => document.querySelectorAll(sel).length === 0, quickSel + ' .editor-quick-item'), 'nothing typed and nothing opened yet: an empty list');
    await page.keyboard.type('WEB app.js');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/work/iwato/web/app.js', quickSel + ' .editor-quick-item');
    check(await page.evaluate((sel) => [...document.querySelectorAll(sel + ' mark')].map((m) => m.textContent).join(' '), quickSel + ' .editor-quick-item') === 'web app.js', 'every word matches, in any case, and is marked');
    await page.fill(quickSel + ' input', 'x.js');
    await page.waitForFunction((sel) => /見つかりません/.test(document.querySelector(sel)?.textContent), quickSel + ' .editor-quick-meta');
    check(true, 'node_modules is not entered');
    await page.fill(quickSel + ' input', 'agent-notes');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '/tmp/agent-notes.md', quickSel + ' .editor-quick-item');
    check(true, '/tmp is searched too');
    await page.fill(quickSel + ' input', 'iwato main.go');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/work/iwato/main.go', quickSel + ' .editor-quick-item');
    await shot('editor-quick.png');
    if (phone) {
      await click(page, quickSel, '~/work/iwato/main.go', 'li');
    } else {
      await page.keyboard.press('ArrowDown');
      const second = await page.evaluate((sel) => document.querySelector(sel)?.getAttribute('aria-selected'), quickSel + ' .editor-quick-item:nth-child(2)');
      check(second === 'true' || await page.evaluate((sel) => document.querySelectorAll(sel).length === 1, quickSel + ' .editor-quick-item'), 'ArrowDown moves the choice');
      await page.keyboard.press('ArrowUp');
      await page.keyboard.press('Escape');
      await page.waitForSelector(quickSel, { state: 'hidden' });
      check(true, 'Escape closes the quick open');
      await page.keyboard.press(mod + '+P');
      await page.waitForSelector(quickSel, { state: 'visible' });
      // Enter before the answer opens the answer's first.
      await page.keyboard.type('iwato main.go');
      await page.keyboard.press('Enter');
    }
    await page.waitForSelector(textSel, { state: 'visible' });
    await page.waitForFunction((sel) => __editorText(sel).includes('こんにちは'), textSel);
    check(true, 'main.go opens in the editor');
    // Highlighting: Go's keyword package in the keyword colour.
    const colored = (sel, word) => page.evaluate(([sel, word]) => {
      const content = document.querySelector(sel + ' .cm-content');
      const base = getComputedStyle(content).color;
      const span = [...content.querySelectorAll('span')].find((s) => s.textContent === word);
      const want = getComputedStyle(document.documentElement).getPropertyValue('--code-keyword').trim();
      return { color: span ? getComputedStyle(span).color : null, base, want };
    }, [sel, word]);
    const goColor = await colored(textSel, 'package');
    check(goColor.color && goColor.color !== goColor.base, 'Go is highlighted (' + JSON.stringify(goColor) + ')');
    if (!phone) {
      // Search: Ctrl+F opens CodeMirror's panel (in the page's language),
      // Escape closes it and leaves a panel of the page (the log) open.
      await page.click('#settings-button');
      await page.click('#log-button');
      await page.evaluate((sel) => __editorFocus(sel), textSel);
      await page.keyboard.press(mod + '+F');
      await page.waitForSelector(panelSel + ' .cm-search', { state: 'visible' });
      check(await page.evaluate((sel) => document.querySelector(sel + ' .cm-search input[name=search]').placeholder === '検索', panelSel), 'Ctrl+F opens the search, in Japanese');
      await page.keyboard.type('Println');
      await page.keyboard.press('Enter');
      check(await page.evaluate((sel) => !!document.querySelector(sel + ' .cm-searchMatch'), panelSel), 'the search marks the match');
      await page.keyboard.press('Escape');
      await page.waitForSelector(panelSel + ' .cm-search', { state: 'detached' });
      check(await page.isVisible('#log-panel'), 'Escape closes the search, not the log');
      await page.keyboard.press('Escape');
      check(await page.isVisible('#log-panel'), 'Escape in the editor leaves the log open');
      await page.click('#log-close');
    }
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'the page does not scroll sideways');

    // The list: beside the text on a PC; on a phone it takes turns with
    // the file (the 一覧 button).
    const listSel = panelSel + ' .editor-list';
    const item = (p) => listSel + ' .editor-entry[data-path="' + p + '"]';
    const listButton = () => page.click(panelSel + ' .editor-list-toggle');
    const dirIs = (dir) => page.waitForFunction((dir) => localStorage.getItem('iwato-editor-dir:dev') === dir, dir, { timeout: 5000 }).then(() => true, () => false);
    if (phone) {
      check(await page.isHidden(listSel), 'on a phone the file shows instead of the list');
      await listButton();
    }
    await page.waitForSelector(item('/home/dev/work/iwato/main.go'), { state: 'visible' });
    check(await page.getAttribute(item('/home/dev/work/iwato/main.go'), 'aria-current') === 'true', 'the list marks the file opened by quick open');
    const names = await page.evaluate((sel) => [...document.querySelectorAll(sel + ' .editor-entry')].map((b) => b.dataset.path.slice(b.dataset.path.lastIndexOf('/') + 1)), listSel);
    check(names.indexOf('.git') < names.indexOf('docs') && names.indexOf('web') < names.indexOf('main.go') && names.includes('LINK.md'), 'folders come first, dotfiles shown (' + names.join(', ') + ')');
    check(await page.getAttribute(item('/home/dev/work/iwato/node_modules'), 'data-heavy') === 'true', 'node_modules is marked heavy');
    check(await page.evaluate((sel) => document.querySelector(sel).disabled, item('/home/dev/work/iwato/broken')), 'a broken link cannot be opened');
    check(/\d+ B$/.test(await page.innerText(item('/home/dev/work/iwato/main.go') + ' .editor-entry-size')) && /\d/.test(await page.innerText(item('/home/dev/work/iwato/main.go') + ' .editor-entry-time')), 'a file shows its size and modification time');
    if (phone) check(await page.isHidden(textSel), 'on a phone the list hides the text');
    else {
      const box = await page.evaluate(([l, x]) => ({ listRight: document.querySelector(l).getBoundingClientRect().right, textLeft: document.querySelector(x).getBoundingClientRect().left }), [listSel, textSel]);
      check(box.listRight <= box.textLeft + 1, 'the list is on the left of the text (' + JSON.stringify(box) + ')');
    }
    await shot('editor-list.png');
    await page.click(item('/home/dev/work/iwato/docs'));
    await page.waitForSelector(item('/home/dev/work/iwato/docs/editor.md'), { state: 'visible' });
    check(await dirIs('/home/dev/work/iwato/docs') && await crumbs() === '~ work iwato docs', 'a click enters a folder, remembered');
    await page.click(item('/home/dev/work/iwato/docs/editor.md'));
    await page.waitForFunction((sel) => __editorText(sel) === '# エディタ\n', textSel);
    check(true, 'a click in the list opens the file');
    if (phone) {
      check(await page.isHidden(listSel), 'on a phone picking a file shows it');
      await listButton();
    }
    check(await page.getAttribute(item('/home/dev/work/iwato/docs/editor.md'), 'aria-current') === 'true', 'the list marks the file opened from it');
    await page.click(panelSel + ' .editor-back');
    check(await dirIs('/home/dev/work/iwato'), 'back');
    if (phone) {
      check(await page.isHidden(panelSel + ' .editor-forward') && await page.isHidden(panelSel + ' .editor-dir-edit') && await page.isHidden(panelSel + ' .editor-nav .editor-upload'), 'a phone\'s address bar keeps back, up and the breadcrumbs');
      await page.click(panelSel + ' .editor-nav-more');
      await shot('editor-menu.png');
      await page.locator(panelSel + ' .editor-menu-item', { hasText: '進む' }).click();
    } else await page.click(panelSel + ' .editor-forward');
    check(await dirIs('/home/dev/work/iwato/docs'), 'forward');
    await page.click(panelSel + ' .editor-up');
    check(await dirIs('/home/dev/work/iwato'), 'up');
    {
      // A short list, so that the fake's few entries scroll.
      const style = await page.addStyleTag({ content: '.editor-list-rows{max-height:70px!important}' });
      const rows = listSel + ' .editor-list-rows';
      const top = () => page.$eval(rows, (el) => el.scrollTop);
      await page.$eval(item('/home/dev/work/iwato/docs'), (el) => el.scrollIntoView({ block: 'start' }));
      const saved = await top();
      await page.waitForTimeout(100);
      await page.click(item('/home/dev/work/iwato/docs'));
      await dirIs('/home/dev/work/iwato/docs');
      await page.click(panelSel + ' .editor-back');
      const back = await top();
      check(saved > 0 && await dirIs('/home/dev/work/iwato') && back === saved, 'back restores the folder\'s scroll position (' + saved + ' → ' + back + ')');
      await style.evaluate((el) => el.remove());
    }
    if (!phone) {
      check(await page.evaluate((sel) => document.activeElement === document.querySelector(sel), item('/home/dev/work/iwato/docs')), 'up leaves the keyboard on the folder it came from');
      await page.keyboard.press('ArrowDown');
      check(await page.evaluate((sel) => document.activeElement === document.querySelector(sel), item('/home/dev/work/iwato/media')), 'arrows move between the rows');
      await page.keyboard.press('Enter');
      check(await dirIs('/home/dev/work/iwato/media') && await page.waitForFunction((sel) => document.querySelector(sel).contains(document.activeElement), listSel).then(() => true, () => false), 'Enter opens the folder, the keyboard on its first row');
      await page.keyboard.press('Alt+ArrowLeft');
      check(await dirIs('/home/dev/work/iwato'), 'Alt+← goes back');
    }
    // Pins: a folder's star; the chip opens it from anywhere, remembered.
    if (phone) await pick(rowSel('/home/dev/work/iwato/docs', '.editor-more'), 'このフォルダーをピン留め');
    else await page.click(rowSel('/home/dev/work/iwato/docs', '.editor-pin'));
    await page.waitForSelector(panelSel + ' .editor-pins .editor-pin-go', { state: 'visible' });
    await shot('editor-pins.png');
    await typeDir('/tmp');
    await click(page, panelSel + ' .editor-pins', 'docs');
    check(await dirIs('/home/dev/work/iwato/docs') && await page.evaluate(() => localStorage.getItem('iwato-editor-pins:dev')) === '["/home/dev/work/iwato/docs"]', 'a pinned folder opens from its chip');
    await page.click(panelSel + ' .editor-pin-remove');
    check(await page.isHidden(panelSel + ' .editor-pins'), 'unpinning the last folder hides the bar');
    // A file's path opens the file, its folder in the list.
    await typeDir('~/work/iwato/docs/editor.md');
    check(await dirIs('/home/dev/work/iwato/docs') && await page.waitForFunction((sel) => [...document.querySelectorAll(sel)].some((t) => t.getAttribute('aria-selected') === 'true' && t.textContent.includes('editor.md')), panelSel + ' .editor-tab', { timeout: 5000 }).then(() => true, () => false), 'a file\'s path opens the file, its folder in the list');
    if (phone && await page.isHidden(listSel)) await listButton();
    await typeDir('~/work/iwato');
    // A file made elsewhere shows when the tab shows again.
    await page.evaluate(async () => {
      const { csrf } = await (await fetch('/api/session')).json();
      await fetch('/api/sandboxes/dev/editor/upload?path=' + encodeURIComponent('/home/dev/work/iwato/elsewhere.txt'), { method: 'POST', headers: { 'X-CSRF-Token': csrf }, body: 'x' });
    });
    await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
    await click(page, '.terminal-card.selected .card-tabs', 'ファイル');
    check(await page.waitForSelector(item('/home/dev/work/iwato/elsewhere.txt'), { state: 'visible', timeout: 5000 }).then(() => true, () => false), 'a file made elsewhere shows when the tab shows again');
    {
      // Transfers: files dropped on a folder's row go into it (not on a
      // phone: no drag and drop); the upload button; a name already there
      // replaced once agreed; a file's download; no upload outside the home.
      const uploaded = (n) => page.waitForFunction(([sel, n]) => document.querySelector(sel).textContent.includes('アップロードしました (' + n + ' 個)'), [panelSel + ' .editor-status', n], { timeout: 10000 }).then(() => true, () => false);
      if (!phone) {
        const dt = await page.evaluateHandle(() => { const d = new DataTransfer(); d.items.add(new File(['dropped\n'], 'drop.txt', { type: 'text/plain' })); return d; });
        await page.dispatchEvent(item('/home/dev/work/iwato/docs'), 'dragover', { dataTransfer: dt });
        check(await page.evaluate((sel) => document.querySelector(sel).classList.contains('editor-drop'), item('/home/dev/work/iwato/docs')), 'a folder\'s row shows it takes the files dragged over it');
        await shot('editor-drop.png');
        await page.dispatchEvent(item('/home/dev/work/iwato/docs'), 'drop', { dataTransfer: dt });
        check(await uploaded(1) && await read('/home/dev/work/iwato/docs/drop.txt') === 'dropped\n' && await page.evaluate((sel) => !document.querySelector(sel + ' .editor-drop'), listSel), 'files dropped on a folder\'s row are uploaded into it');
      }
      await page.click(item('/home/dev/work/iwato/docs'));
      await dirIs('/home/dev/work/iwato/docs');
      const input = panelSel + ' .editor-nav input[type=file]';
      await page.setInputFiles(input, [{ name: 'up.txt', mimeType: 'text/plain', buffer: Buffer.from('uploaded\n') }, { name: 'up2.bin', mimeType: 'application/octet-stream', buffer: Buffer.from([0, 1, 2, 255]) }]);
      check(await uploaded(2) && await read('/home/dev/work/iwato/docs/up.txt') === 'uploaded\n', 'the upload button uploads into the folder shown');
      await page.waitForSelector(item('/home/dev/work/iwato/docs/up2.bin'), { state: 'visible' });
      check(true, 'the list shows the uploaded files');
      await page.setInputFiles(input, [{ name: 'up.txt', mimeType: 'text/plain', buffer: Buffer.from('again\n') }]);
      await page.locator('#confirm-panel').waitFor();
      check(/up\.txt/.test(await page.innerText('#confirm-text')), 'a name already there asks first');
      await page.click('#confirm-ok');
      check(await uploaded(1) && await read('/home/dev/work/iwato/docs/up.txt') === 'again\n', 'agreeing replaces it');
      // On a slow link the bar counts the bytes sent; 中止 stops the upload
      // without leaving the file.
      const cdp = await page.context().newCDPSession(page);
      const uplink = (bytes) => cdp.send('Network.emulateNetworkConditions', { offline: false, latency: 0, downloadThroughput: -1, uploadThroughput: bytes });
      await cdp.send('Network.enable');
      await uplink(256 << 10);
      await page.setInputFiles(input, [{ name: 'slow.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(4 << 20) }]);
      check(await page.waitForFunction((sel) => document.querySelector(sel + ' .editor-upload-meter').value > 0 && /^[\d.]+ (B|KB|MB) \/ 4\.0 MB \(\d+%\)$/.test(document.querySelector(sel + ' .editor-upload-amount').textContent), panelSel, { timeout: 10000 }).then(() => true, () => false), 'a slow upload shows the bytes sent');
      await shot('editor-upload-progress.png');
      await page.click(panelSel + ' .editor-upload-progress button');
      check(await page.waitForFunction((sel) => /中止しました/.test(document.querySelector(sel).textContent), panelSel + ' .editor-status', { timeout: 5000 }).then(() => true, () => false) && await page.isHidden(panelSel + ' .editor-upload-progress'), '中止 stops it');
      await uplink(-1);
      check(await page.evaluate(async () => (await fetch('/api/sandboxes/dev/editor/stat?path=' + encodeURIComponent('/home/dev/work/iwato/docs/slow.bin'))).status) === 404, 'a stopped upload leaves no file');
      // A phone's row has one ⋯ for its actions.
      const save = (p, label) => phone ? pick(rowSel(p, '.editor-more'), label) : page.click(rowSel(p, '.editor-download'));
      if (phone) check(await page.isVisible(panelSel + ' .editor-upload-fab'), 'a phone uploads from the button over the list');
      const [download] = await Promise.all([page.waitForEvent('download'), save('/home/dev/work/iwato/docs/up2.bin', 'ダウンロード')]);
      const got = fs.readFileSync(await download.path());
      check(download.suggestedFilename() === 'up2.bin' && got.equals(Buffer.from([0, 1, 2, 255])), 'a file\'s row downloads it (' + download.suggestedFilename() + ', ' + got.length + ' bytes)');
      await page.click(panelSel + ' .editor-up');
      await dirIs('/home/dev/work/iwato');
      const [zip] = await Promise.all([page.waitForEvent('download'), save('/home/dev/work/iwato/docs', 'zip でダウンロード')]);
      const zipped = fs.readFileSync(await zip.path());
      check(zip.suggestedFilename() === 'docs.zip' && zipped.subarray(0, 2).toString() === 'PK' && zipped.includes('up2.bin') && zipped.includes('editor.md'), 'a folder\'s row downloads it as a zip (' + zip.suggestedFilename() + ', ' + zipped.length + ' bytes)');
      await typeDir('/tmp');
      check(phone ? await page.isHidden(panelSel + ' .editor-upload-fab') : await page.isDisabled(panelSel + ' .editor-upload'), 'no upload outside the home');
      if (!phone) check(await page.isDisabled(panelSel + ' .editor-new'), 'nothing new outside the home');
      await typeDir('~/work/iwato');
    }
    {
      // New, rename, delete: the + button (a phone's in the bar's ⋯), a
      // name typed into the dialog and Enter; a row's right click (a
      // phone's ⋯, a PC's Delete key) renames and deletes.
      const stat = (p) => page.evaluate(async (p) => (await fetch('/api/sandboxes/dev/editor/stat?path=' + encodeURIComponent(p))).status, p);
      const shown = (p, state = 'visible') => page.waitForSelector(item(p), { state, timeout: 5000 }).then(() => true, () => false);
      const tabs = () => page.evaluate((sel) => [...document.querySelectorAll(sel)].map((t) => t.textContent).join(' '), panelSel + ' .editor-tab');
      const answer = async (name) => {
        await page.locator('#confirm-details input').waitFor();
        await page.fill('#confirm-details input', name);
        await page.keyboard.press('Enter');
      };
      const newItem = (label) => pick(panelSel + (phone ? ' .editor-nav-more' : ' .editor-new'), label);
      const rowMenu = async (p, label) => {
        if (phone) return pick(rowSel(p, '.editor-more'), label);
        await page.click(item(p), { button: 'right' });
        await page.locator(panelSel + ' .editor-menu-item').filter({ hasText: new RegExp('^' + label + '$') }).click();
      };
      await newItem('新しいフォルダー');
      await answer('made');
      check(await shown('/home/dev/work/iwato/made'), 'a new folder shows in the list');
      await newItem('新しいファイル');
      await answer('made.txt');
      check(await page.waitForFunction((sel) => [...document.querySelectorAll(sel)].some((t) => t.textContent.includes('made.txt')), panelSel + ' .editor-tab', { timeout: 5000 }).then(() => true, () => false) && await read('/home/dev/work/iwato/made.txt') === '', 'a new file is made empty and opens');
      if (phone && await page.isHidden(listSel)) await listButton(); // the new file shows instead
      if (!phone) {
        await page.click(item('/home/dev/work/iwato/made.txt'), { button: 'right' });
        const box = await page.locator(panelSel + ' .editor-menu').boundingBox();
        const row = await page.locator(item('/home/dev/work/iwato/made.txt')).boundingBox();
        check(await page.getAttribute(panelSel + ' .editor-menu-backdrop', 'data-at') === 'row' && box.width < 400 && Math.abs(box.y - (row.y + row.height / 2)) < 30, 'a right click opens the menu where it is');
        const marked = () => page.locator(listSel + ' .editor-list-row.editor-menu-for').evaluateAll((rows) => rows.map((r) => r.firstChild.dataset.path).join(' '));
        check(await marked() === '/home/dev/work/iwato/made.txt', 'the row the menu is for is marked');
        await shot('editor-context-menu.png');
        await page.keyboard.press('Escape');
        check(await marked() === '', 'and no longer once it closes');
        // While it is open, the other rows still hover, and a right click
        // on one opens its menu instead; a press elsewhere closes it.
        const menuShown = () => page.isVisible(panelSel + ' .editor-menu');
        await page.click(item('/home/dev/work/iwato/made.txt'), { button: 'right' });
        await page.hover(item('/home/dev/work/iwato/docs'));
        check(await page.evaluate((sel) => document.querySelector(sel).matches(':hover'), item('/home/dev/work/iwato/docs')), 'another row hovers while the menu is open');
        await page.click(item('/home/dev/work/iwato/docs'), { button: 'right' });
        check(await marked() === '/home/dev/work/iwato/docs' && await menuShown(), 'a right click on it opens its menu instead');
        await page.click(panelSel + ' .editor-list-head');
        check(await marked() === '' && !await menuShown(), 'a press elsewhere closes it');
      }
      await rowMenu('/home/dev/work/iwato/made.txt', '名前を変更');
      await page.locator('#confirm-details input').waitFor();
      check(await page.inputValue('#confirm-details input') === 'made.txt' && await page.evaluate(() => { const i = document.querySelector('#confirm-details input'); return i.selectionStart === 0 && i.selectionEnd === 4 && document.activeElement === i; }), 'the dialog has the name, its stem selected');
      await shot('editor-rename.png');
      await answer('renamed.txt');
      check(await shown('/home/dev/work/iwato/renamed.txt') && await stat('/home/dev/work/iwato/made.txt') === 404, 'a rename shows under the new name, the list still shown');
      check(/renamed\.txt/.test(await tabs()) && !/made\.txt/.test(await tabs()), 'the open file follows the rename');
      await rowMenu('/home/dev/work/iwato/renamed.txt', '削除');
      await page.locator('#confirm-panel').waitFor();
      check(/renamed\.txt/.test(await page.innerText('#confirm-text')), 'a delete asks first');
      await page.click('#confirm-ok');
      const gone = [await shown('/home/dev/work/iwato/renamed.txt', 'detached'), await stat('/home/dev/work/iwato/renamed.txt'), await tabs()];
      check(gone[0] && gone[1] === 404 && !/renamed\.txt/.test(gone[2]), 'a delete removes it and closes its tab (' + gone.join(', ') + ')');
      if (phone) await rowMenu('/home/dev/work/iwato/made', '削除');
      else {
        await page.focus(item('/home/dev/work/iwato/made'));
        await page.keyboard.press('Delete');
      }
      await page.locator('#confirm-panel').waitFor();
      check(/フォルダー made/.test(await page.innerText('#confirm-text')), 'deleting a folder says what is in it goes too');
      await page.click('#confirm-ok');
      check(await shown('/home/dev/work/iwato/made', 'detached') && await stat('/home/dev/work/iwato/made') === 404, 'the folder is deleted');
      // Move and copy: the row's menu holds it and the bar puts it in the
      // folder opened (a copy beside it gets " (2)"); the status moves it
      // back. A PC also holds it with Ctrl+X (Esc lets go) and drags a row
      // onto a folder's row or a breadcrumb (Ctrl held copies). パスをコピー
      // puts the path on the clipboard.
      const eventually = async (fn) => { for (let i = 0; i < 50; i++) { if (await fn()) return true; await page.waitForTimeout(100); } return false; };
      const clip = panelSel + ' .editor-clip';
      const here = clip + ' .button-primary';
      const iw = '/home/dev/work/iwato/';
      await newItem('新しいフォルダー');
      await answer('dest');
      check(await shown(iw + 'dest'), 'a folder to move into');
      await rowMenu(iw + 'README.md', 'コピー');
      check(/README\.md をコピーします/.test(await page.innerText(clip)), 'the bar says what is held');
      await shot('editor-clip.png');
      await page.click(here);
      check(await shown(iw + 'README (2).md') && await read(iw + 'README (2).md') === await read(iw + 'README.md'), 'a copy beside it gets (2)');
      await page.click(clip + ' .button-subtle');
      check(await page.isHidden(clip), 'キャンセル lets go');
      if (!phone) {
        // Ctrl+V into an empty folder just opened.
        await page.focus(item(iw + 'README (2).md'));
        await page.keyboard.press('Control+C');
        await page.click(item(iw + 'dest'));
        await page.waitForFunction((sel) => document.querySelector(sel).contains(document.activeElement), listSel);
        await page.keyboard.press('Control+V');
        check(await shown(iw + 'dest/README (2).md'), 'Ctrl+V pastes into an empty folder just opened');
        await page.click(clip + ' .button-subtle');
        await rowMenu(iw + 'dest/README (2).md', '削除');
        await page.click('#confirm-ok');
        await shown(iw + 'dest/README (2).md', 'detached');
        await page.click(panelSel + ' .editor-up');
        await shown(iw + 'README (2).md');
      }
      await rowMenu(iw + 'README (2).md', '移動');
      check(await page.isDisabled(here), 'a move is not put where it already is');
      await page.click(item(iw + 'dest'));
      await page.click(here);
      check(await shown(iw + 'dest/README (2).md') && await stat(iw + 'README (2).md') === 404 && await page.isHidden(clip), 'the bar moves it into the folder opened');
      await shot('editor-moved.png');
      await page.click(panelSel + ' .editor-status .editor-undo');
      check(await eventually(async () => await stat(iw + 'README (2).md') === 200 && await stat(iw + 'dest/README (2).md') === 404), 'the status moves it back');
      await page.click(panelSel + ' .editor-up');
      await shown(iw + 'README (2).md');
      if (!phone) {
        await page.focus(item(iw + 'README (2).md'));
        await page.keyboard.press('Control+X');
        check(/README \(2\)\.md を移動します/.test(await page.innerText(clip)), 'Ctrl+X holds it to move');
        await page.keyboard.press('Escape');
        check(await page.isHidden(clip), 'Esc lets go');
        await page.dragAndDrop(item(iw + 'README (2).md'), item(iw + 'dest'));
        check(await eventually(async () => await stat(iw + 'dest/README (2).md') === 200 && await stat(iw + 'README (2).md') === 404), 'a row dragged onto a folder moves into it');
        await page.click(item(iw + 'dest'));
        await shown(iw + 'dest/README (2).md');
        await page.hover(item(iw + 'dest/README (2).md'));
        await page.mouse.down();
        await page.keyboard.down('Control');
        const crumb = page.locator(panelSel + ' .editor-crumb', { hasText: /^iwato$/ });
        await crumb.hover();
        await crumb.hover({ position: { x: 4, y: 4 } });
        await page.mouse.up();
        await page.keyboard.up('Control');
        check(await eventually(async () => await stat(iw + 'README (2).md') === 200 && await stat(iw + 'dest/README (2).md') === 200), 'a row dragged with Ctrl onto a breadcrumb copies there');
        await page.click(panelSel + ' .editor-up');
        await shown(iw + 'README (2).md');
      }
      // A folder renamed with a file in it open: the file follows, the
      // list stays where it is.
      await page.click(item(iw + 'dest'));
      await dirIs(iw + 'dest');
      await newItem('新しいファイル');
      await answer('in.txt');
      await page.waitForFunction((sel) => [...document.querySelectorAll(sel)].some((t) => t.textContent.includes('in.txt')), panelSel + ' .editor-tab');
      if (phone && await page.isHidden(listSel)) await listButton();
      await page.click(panelSel + ' .editor-up');
      await shown(iw + 'dest');
      await rowMenu(iw + 'dest', '名前を変更');
      await answer('dest2');
      check(await shown(iw + 'dest2') && await dirIs('/home/dev/work/iwato') && await eventually(async () => /in\.txt/.test(await tabs())) && await stat(iw + 'dest2/in.txt') === 200, 'a folder renamed with a file in it open: the file follows, the list stays');
      if (!phone) {
        // A file's tab shows its folder in the list.
        await click(page, panelSel + ' .editor-tabs', 'in.txt');
        check(await dirIs(iw + 'dest2') && await shown(iw + 'dest2/in.txt'), 'a file\'s tab shows its folder in the list');
        await page.click(panelSel + ' .editor-up');
        await shown(iw + 'dest2');
        // The mouse's back and forward buttons move in the folders, not
        // in the browser; a middle click closes a tab.
        const mouseButton = async (button) => {
          const box = await page.locator(listSel).boundingBox();
          const at = { x: Math.round(box.x + box.width / 2), y: Math.round(box.y + box.height - 12) };
          const c = await context.newCDPSession(page);
          for (const type of ['mousePressed', 'mouseReleased']) await c.send('Input.dispatchMouseEvent', { type, button, buttons: type === 'mousePressed' ? (button === 'back' ? 8 : 16) : 0, clickCount: 1, ...at });
          await c.detach();
        };
        const before = page.url();
        await mouseButton('back');
        check(await dirIs(iw + 'dest2') && page.url() === before, 'the mouse\'s back button goes back in the folders, not in the browser');
        await mouseButton('forward');
        check(await dirIs('/home/dev/work/iwato') && page.url() === before, 'and its forward button forward');
        await page.locator(panelSel + ' .editor-tab', { hasText: 'in.txt' }).click({ button: 'middle' });
        check(await eventually(async () => !/in\.txt/.test(await tabs())), 'a middle click closes a tab');
      }
      await context.grantPermissions(['clipboard-read', 'clipboard-write']);
      await rowMenu(iw + 'README (2).md', 'パスをコピー');
      check(await eventually(async () => await page.evaluate(() => navigator.clipboard.readText()) === iw + 'README (2).md'), 'パスをコピー puts the path on the clipboard');
      for (const p of [iw + 'README (2).md', iw + 'dest2']) {
        await rowMenu(p, '削除');
        await page.click('#confirm-ok');
        await shown(p, 'detached');
      }
    }
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'the list does not make the page scroll sideways');
    await listButton();
    await page.waitForSelector(listSel, { state: 'hidden' });
    check(true, 'the list can be hidden');
    if (!phone) await listButton();
    await click(page, panelSel + ' .editor-tabs', 'main.go');
    await page.waitForFunction((sel) => __editorText(sel).includes('こんにちは'), textSel);

    // Edit: the tab shows the unsaved mark.
    if (phone) await page.click(textSel);
    await page.evaluate((sel) => __editorEnd(sel), textSel);
    await page.keyboard.type('// 編集しました');
    await page.keyboard.press('Enter');
    await page.waitForSelector(panelSel + ' .editor-tab[data-dirty=true]');
    check(true, 'an edit marks the file unsaved');
    if (!phone) {
      const lastLine = () => page.evaluate((sel) => __editorText(sel).split('\n').pop(), textSel);
      await page.keyboard.type('zz');
      await page.keyboard.press('Shift+Home');
      await page.keyboard.press('Tab');
      check(await lastLine() === '\tzz', 'Tab indents a selection instead of replacing it');
      await page.keyboard.press('Shift+Tab');
      check(await lastLine() === 'zz', 'Shift+Tab unindents');
      await page.keyboard.press('End');
      await page.keyboard.press('Backspace');
      await page.keyboard.press('Backspace');
    }
    await page.keyboard.type(' ' + 'x'.repeat(400));
    check(await page.evaluate((sel) => { const s = document.querySelector(sel + ' .cm-scroller'); return s.scrollWidth <= s.clientWidth + 1; }, textSel), 'a long line wraps instead of scrolling sideways');
    for (let i = 0; i < 401; i++) await page.keyboard.press('Backspace');
    await shot('editor-edited.png');

    // Save: Ctrl+S on a PC, the button on a phone.
    if (phone) await click(page, panelSel, '保存');
    else await page.keyboard.press(mod + '+S');
    await page.waitForFunction((sel) => /保存しました/.test(document.querySelector(sel).textContent), panelSel + ' .editor-status');
    check(await page.evaluate((sel) => !document.querySelector(sel), panelSel + ' .editor-tab[data-dirty=true]'), 'saving clears the unsaved mark');
    check((await read('/home/dev/work/iwato/main.go')).endsWith('}\n// 編集しました\n'), 'the sandbox has the saved text');
    await shot('editor-saved.png');

    // Changed elsewhere without unsaved changes: the text follows, the
    // cursor stays at the end.
    check(await external('/home/dev/work/iwato/main.go', '// top\n' + await read('/home/dev/work/iwato/main.go')) === 200, 'an agent changes the open file');
    await page.waitForFunction((sel) => __editorText(sel).startsWith('// top\n'), textSel, { timeout: 15000 });
    check(await page.evaluate((sel) => !document.querySelector(sel), panelSel + ' .editor-tab[data-dirty=true]'), 'a followed change is not unsaved');
    await page.evaluate((sel) => __editorFocus(sel), textSel);
    const followed = await page.evaluate((sel) => __editorText(sel), textSel);
    await page.keyboard.press(mod + '+Z');
    const undone = await page.evaluate((sel) => __editorText(sel), textSel);
    check(undone !== followed && undone.startsWith('// top\n'), 'undo takes back the typing, not the followed change');
    await page.keyboard.press(process.platform === 'darwin' ? 'Meta+Shift+Z' : 'Control+Y');
    check(await page.evaluate((sel) => __editorText(sel), textSel) === followed, 'redo puts it back');
    await page.keyboard.type('!');
    check((await page.evaluate((sel) => __editorText(sel), textSel)).endsWith('// 編集しました\n!'), 'the cursor kept its place');
    await page.keyboard.press('Backspace');

    // Changed meanwhile: the save is refused; overwrite. (Typed first, so
    // the change elsewhere is not followed.)
    await page.evaluate((sel) => __editorFocus(sel), textSel);
    await page.keyboard.type('x');
    check(await external('/home/dev/work/iwato/main.go', 'package main // other\n') === 200, 'another editor saves the file');
    if (phone) await click(page, panelSel, '保存');
    else await page.keyboard.press(mod + '+S');
    await page.waitForSelector(panelSel + ' .editor-conflict', { state: 'visible' });
    check(await read('/home/dev/work/iwato/main.go') === 'package main // other\n', 'a save over another change is refused');
    await shot('editor-conflict.png');
    await click(page, panelSel + ' .editor-conflict', '上書き保存');
    await page.waitForSelector(panelSel + ' .editor-conflict', { state: 'hidden' });
    check((await read('/home/dev/work/iwato/main.go')).endsWith('// 編集しました\nx'), '上書き保存 writes this page\'s text');

    // Changed again: reload takes the other text.
    await page.evaluate((sel) => __editorFocus(sel), textSel);
    await page.keyboard.type('y');
    await external('/home/dev/work/iwato/main.go', 'package main // third\n');
    if (phone) await click(page, panelSel, '保存');
    else await page.keyboard.press(mod + '+S');
    await page.waitForSelector(panelSel + ' .editor-conflict', { state: 'visible' });
    await click(page, panelSel + ' .editor-conflict', '読み込み直す');
    await page.waitForFunction((sel) => __editorText(sel) === 'package main // third\n', textSel);
    check(await page.evaluate((sel) => !document.querySelector(sel), panelSel + ' .editor-tab[data-dirty=true]'), '読み込み直す takes the file as it is, not unsaved');

    // With nothing typed, the files opened lately; a folder found shows in
    // the list.
    if (phone) await click(page, panelSel, 'ファイルを開く');
    else await page.keyboard.press(mod + '+P');
    await page.waitForSelector(quickSel, { state: 'visible' });
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/work/iwato/main.go', quickSel + ' .editor-quick-item');
    check(true, 'with nothing typed, the files opened lately are listed');
    await page.keyboard.type('docs tree');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/work/iwato/docs/tree/', quickSel + ' .editor-quick-item');
    if (phone) await click(page, quickSel, '~/work/iwato/docs/tree/', 'li');
    else await page.keyboard.press('Enter');
    await page.waitForSelector(item('/home/dev/work/iwato/docs/tree/a'), { state: 'visible' });
    check(await dirIs('/home/dev/work/iwato/docs/tree'), 'a folder found shows in the list');

    // Outside the home: /tmp as the folder, a file there opened from the
    // list.
    await typeDir('/tmp/');
    await page.waitForSelector(item('/tmp/agent-notes.md'), { state: 'visible' });
    await page.click(item('/tmp/agent-notes.md'));
    await page.waitForFunction((sel) => __editorText(sel).startsWith('# /tmp'), textSel);
    check(await page.evaluate(() => localStorage.getItem('iwato-editor-dir:dev')) === '/tmp', 'a folder outside the home opens, and its files');
    check(await page.evaluate((sel) => document.querySelector(sel).disabled, panelSel + ' .editor-panel .panel-header .button-primary, ' + panelSel + ' .button-primary') && /読み取り専用/.test(await page.evaluate((sel) => document.querySelector(sel).textContent, panelSel + ' .editor-status')), 'a file outside the home is read-only: no save, and the status says so');
    await page.evaluate((sel) => __editorEnd(sel), textSel);
    await page.keyboard.type('zz');
    await page.keyboard.press('Tab');
    check(await page.evaluate((sel) => __editorText(sel).startsWith('# /tmp') && !/zz|\t|  $/.test(__editorText(sel)), textSel), 'its text takes no typing, nor a Tab');
    await click(page, panelSel + ' .editor-tabs', '/tmp/agent-notes.md を閉じる');

    // A binary file, from the home (no find in the fake: the SFTP walk).
    await typeDir('');
    if (phone) await click(page, panelSel, 'ファイルを開く');
    else await page.keyboard.press(mod + '+P');
    await page.waitForSelector(quickSel, { state: 'visible' });
    await page.fill(quickSel + ' input', 'bin/tool');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/bin/tool', quickSel + ' .editor-quick-item');
    check(/find がない/.test(await page.evaluate((sel) => document.querySelector(sel).textContent, quickSel + ' .editor-quick-meta')), 'without find the list says it walked SFTP');
    if (phone) await click(page, quickSel, '~/bin/tool', 'li');
    else await page.keyboard.press('Enter');
    await page.waitForSelector(panelSel + ' .editor-blocked', { state: 'visible' });
    check(/バイナリ/.test(await page.innerText(panelSel + ' .editor-blocked')) && await page.isHidden(textSel) && await page.evaluate((sel) => [...document.querySelectorAll(sel)].some((tab) => /^tool/.test(tab.textContent)), panelSel + ' .editor-tab'), 'a binary file opens as a tab that says why, in place of the text');
    check(await page.isDisabled(panelSel + ' .panel-header .button-primary'), 'it cannot be saved');
    await shot('editor-blocked.png');
    await click(page, panelSel + ' .editor-tabs', '~/bin/tool を閉じる');

    // A CRLF file opens unchanged, and saves with its CRLF line endings.
    if (phone) await click(page, panelSel, 'ファイルを開く');
    else await page.keyboard.press(mod + '+P');
    await page.waitForSelector(quickSel, { state: 'visible' });
    await page.fill(quickSel + ' input', 'windows.txt');
    await page.waitForFunction((sel) => document.querySelector(sel)?.textContent === '~/work/iwato/windows.txt', quickSel + ' .editor-quick-item');
    if (phone) await click(page, quickSel, '~/work/iwato/windows.txt', 'li');
    else await page.keyboard.press('Enter');
    await page.waitForFunction((sel) => __editorText(sel).startsWith('CRLF'), textSel);
    check(await page.evaluate((sel) => !document.querySelector(sel), panelSel + ' .editor-tab[data-dirty=true]'), 'a CRLF file opens without the unsaved mark');
    await page.evaluate((sel) => __editorEnd(sel), textSel);
    await page.keyboard.type('3');
    if (phone) await click(page, panelSel, '保存');
    else await page.keyboard.press(mod + '+S');
    await page.waitForFunction((sel) => /保存しました/.test(document.querySelector(sel).textContent), panelSel + ' .editor-status');
    check(await read('/home/dev/work/iwato/windows.txt') === 'CRLF の行\r\n2 行目\r\n3', 'a CRLF file saves with CRLF');
    await click(page, panelSel + ' .editor-tabs', '~/work/iwato/windows.txt を閉じる');
    await click(page, panelSel + ' .editor-tabs', 'main.go');
    await page.waitForFunction((sel) => __editorText(sel) === 'package main // third\n', textSel);

    // Ctrl+P belongs to the terminal while it shows.
    if (!phone) {
      const style = await page.addStyleTag({ content: '.editor-list-rows{max-height:70px!important}' });
      const rows = listSel + ' .editor-list-rows';
      const top = () => page.$eval(rows, (el) => el.scrollTop);
      await page.$eval(rows, (el) => { el.scrollTop = 30; });
      const saved = await top();
      await page.waitForTimeout(100);
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await page.waitForSelector(panelSel, { state: 'hidden' });
      await page.keyboard.press(mod + '+P');
      await page.waitForTimeout(300);
      check(await page.evaluate((sel) => document.querySelector(sel).hidden, quickSel), 'Ctrl+P in the terminal leaves the editor alone');
      await click(page, '.terminal-card.selected .card-tabs', 'ファイル');
      await page.waitForSelector(textSel, { state: 'visible' });
      check(await page.evaluate((sel) => __editorText(sel) === 'package main // third\n', textSel), 'the open file stays while another tab shows');
      const shown = await top();
      check(saved > 0 && shown === saved, 'the list keeps its scroll position while another tab shows (' + saved + ' → ' + shown + ')');
      await style.evaluate((el) => el.remove());
    }

    // Images: a read-only preview (fit, 100 %), marked in the list; HTML
    // named .png refused; an SVG's script never runs; the raw route's headers.
    const imageSel = panelSel + ' .editor-image';
    const openQuick = async (query, want) => {
      if (phone) await click(page, panelSel, 'ファイルを開く');
      else await page.keyboard.press(mod + '+P');
      await page.waitForSelector(quickSel, { state: 'visible' });
      await page.fill(quickSel + ' input', query);
      await page.waitForFunction(([sel, want]) => document.querySelector(sel)?.textContent === want, [quickSel + ' .editor-quick-item', want]);
      if (phone) await click(page, quickSel, want, 'li');
      else await page.keyboard.press('Enter');
    };
    await openQuick('icon.png', '~/work/iwato/web/icon.png');
    await page.waitForSelector(imageSel + ' img', { state: 'visible' });
    const icon = await page.evaluate(([p, t]) => ({ w: document.querySelector(p + ' img').naturalWidth, meta: document.querySelector(p + ' .editor-image-meta').textContent, text: document.querySelector(t).offsetParent === null }), [imageSel, textSel]);
    check(icon.w === 48 && /48 × 32 px/.test(icon.meta) && icon.text, 'a PNG opens as an image (' + JSON.stringify(icon) + ')');
    check(await page.evaluate((sel) => [...document.querySelectorAll(sel + ' button')].find((b) => b.textContent.trim() === '保存').disabled, panelSel), 'saving is off for an image');
    const fits = await page.evaluate((sel) => { const r = document.querySelector(sel + ' .editor-image-box').getBoundingClientRect(); const i = document.querySelector(sel + ' img').getBoundingClientRect(); return i.width <= r.width + 1 && i.height <= r.height + 1; }, imageSel);
    check(fits, 'the image fits in the view');
    await page.click(imageSel + ' img');
    check(await page.evaluate((sel) => document.querySelector(sel).dataset.fit === 'actual', imageSel), 'a click shows it at 100 %');
    await click(page, imageSel, '全体を表示');
    if (phone) await listButton();
    await page.waitForSelector(item('/home/dev/work/iwato/web/icon.png'), { state: 'visible' });
    check(await page.evaluate((sel) => document.querySelector(sel).getAttribute('aria-current') === 'true', item('/home/dev/work/iwato/web/icon.png')), 'the list marks the image (in its folder)');
    await shot('editor-image.png');
    await page.click(item('/home/dev/work/iwato/web/logo.svg'));
    await page.waitForFunction((sel) => document.querySelector(sel + ' img')?.alt === 'logo.svg' && document.querySelector(sel + ' img').complete, imageSel);
    check(await page.evaluate(() => document.title !== 'ran'), 'the SVG\'s script does not run');
    if (phone) await listButton();
    await page.click(item('/home/dev/work/iwato/web/dot.webp'));
    await page.waitForFunction((sel) => document.querySelector(sel + ' img')?.alt === 'dot.webp' && document.querySelector(sel + ' img').naturalWidth === 1, imageSel);
    check(true, 'a WebP opens');
    await openQuick('fake.png', '~/work/iwato/web/fake.png');
    await page.waitForFunction((sel) => /^fake\.png/.test(document.querySelector(sel)?.textContent) , panelSel + ' .editor-tab[aria-selected="true"]');
    await page.waitForSelector(panelSel + ' .editor-blocked', { state: 'visible' });
    check(await page.evaluate((sel) => /^fake\.png/.test(document.querySelector(sel)?.textContent), panelSel + ' .editor-tab[aria-selected="true"]') && await page.isHidden(imageSel), 'HTML named .png is refused: its tab says why, no image');
    check(await page.evaluate((sel) => { const row = document.querySelector(sel + ' .editor-tabs').getBoundingClientRect(); const tab = document.querySelector(sel + ' .editor-tab[aria-selected="true"]')?.getBoundingClientRect(); return !!tab && tab.left >= row.left - 1 && tab.right <= row.right + 1; }, panelSel), 'the current tab is in view');
    for (const name of ['icon.png', 'logo.svg', 'dot.webp', 'fake.png']) await click(page, panelSel + ' .editor-tabs', '~/work/iwato/web/' + name + ' を閉じる');
    // Audio and video: a player of the media route (Range), play only, a
    // download link; one the browser cannot play says so.
    await openQuick('tone.wav', '~/work/iwato/media/tone.wav');
    await page.waitForFunction((sel) => document.querySelector(sel + ' audio')?.readyState >= 1, imageSel);
    const tone = await page.evaluate((sel) => { const d = document.querySelector(sel + ' a.button'); const a = document.querySelector(sel + ' audio'); return { controls: a.controls, duration: a.duration, download: d.offsetParent !== null && d.download === 'tone.wav', save: [...document.querySelectorAll('.terminal-card.selected .editor-panel button')].find((b) => b.textContent.trim() === '保存').disabled }; }, imageSel);
    check(tone.controls && Math.abs(tone.duration - 0.5) < 0.05 && tone.download && tone.save, 'a WAV opens in an audio player, play only, with a download link (' + JSON.stringify(tone) + ')');
    await openQuick('clip.mp4', '~/work/iwato/media/clip.mp4');
    await page.waitForFunction((sel) => document.querySelector(sel + ' video')?.readyState >= 1, imageSel);
    const clip = await page.evaluate((sel) => { const box = document.querySelector(sel + ' .editor-image-box').getBoundingClientRect(); const v = document.querySelector(sel + ' video'); const r = v.getBoundingClientRect(); return { w: v.videoWidth, meta: document.querySelector(sel + ' .editor-image-meta').textContent, fits: r.width <= box.width + 1 && r.height <= box.height + 1, note: document.querySelector(sel + ' .editor-media-note').offsetParent !== null }; }, imageSel);
    check(clip.w === 64 && /64 × 36 px/.test(clip.meta) && clip.fits && !clip.note, 'an MP4 opens in a video player that fits the view (' + JSON.stringify(clip) + ')');
    await shot('editor-video.png');
    await openQuick('broken.mp4', '~/work/iwato/media/broken.mp4');
    await page.waitForFunction((sel) => document.querySelector(sel + ' video')?.getAttribute('aria-label') === 'broken.mp4' && document.querySelector(sel + ' .editor-media-note').offsetParent !== null, imageSel);
    check(true, 'a file the browser cannot play opens with a note');
    for (const name of ['tone.wav', 'clip.mp4', 'broken.mp4']) await click(page, panelSel + ' .editor-tabs', '~/work/iwato/media/' + name + ' を閉じる');
    // JavaScript is highlighted too (a string).
    await openQuick('web/app.js', '~/work/iwato/web/app.js');
    await page.waitForFunction((sel) => __editorText(sel).startsWith("'use strict'"), textSel);
    const js = await page.evaluate((sel) => {
      const content = document.querySelector(sel + ' .cm-content');
      const span = [...content.querySelectorAll('span')].find((s) => s.textContent === "'use strict'");
      return { color: span ? getComputedStyle(span).color : null, base: getComputedStyle(content).color };
    }, textSel);
    check(js.color && js.color !== js.base, 'JavaScript is highlighted (' + JSON.stringify(js) + ')');
    await click(page, panelSel + ' .editor-tabs', '~/work/iwato/web/app.js を閉じる');
    await click(page, panelSel + ' .editor-tabs', 'main.go');
    await page.waitForFunction((sel) => __editorText(sel) === 'package main // third\n', textSel);

    // Markdown: a preview in a sandboxed iframe (instead of the text, or
    // beside it on a PC), GFM rendered, the file's raw HTML inert, a
    // relative image through the raw route, http(s) links in a new tab.
    await openQuick('preview.md', '~/work/iwato/docs/preview.md');
    await page.waitForFunction((sel) => __editorText(sel).startsWith('# プレビュー'), textSel);
    const viewSel = panelSel + ' .editor-view';
    const previewSel = panelSel + ' iframe.editor-preview';
    check(await page.evaluate((sel) => document.querySelector(sel).offsetParent !== null, viewSel), 'a Markdown file has the view switch');
    await click(page, viewSel, 'プレビュー');
    await page.waitForSelector(previewSel, { state: 'visible' });
    const frame = await (await page.$(previewSel)).contentFrame();
    await frame.waitForSelector('table');
    const md = await frame.evaluate(() => ({
      cells: [...document.querySelectorAll('td')].map((td) => td.textContent).join(','),
      tasks: document.querySelectorAll('input[type=checkbox]').length,
      del: !!document.querySelector('del'),
      code: document.querySelector('pre code')?.textContent,
      links: [...document.querySelectorAll('a')].map((a) => a.href + ' ' + a.target + ' ' + a.rel),
      scripts: document.querySelectorAll('script').length,
      wide: document.documentElement.scrollWidth <= innerWidth + 1
    }));
    check(md.cells === 'a,1,b,2' && md.tasks === 2 && md.del && md.code === 'func main() {}\n', 'the preview renders GFM: a table, task lists, strikethrough, code (' + JSON.stringify(md) + ')');
    check(md.links.length === 2 && md.links.every((l) => /^https:\/\/example\.com\/\S* _blank noopener noreferrer$/.test(l)), 'only http(s) links are links, opening a new tab (' + md.links.join(' | ') + ')');
    const sandbox = await page.evaluate((sel) => document.querySelector(sel).getAttribute('sandbox'), previewSel);
    check(!/allow-scripts|allow-same-origin/.test(sandbox), 'the iframe has neither allow-scripts nor allow-same-origin (' + sandbox + ')');
    await frame.waitForSelector('img[alt=アイコン]');
    check(await frame.evaluate(() => document.querySelector('img[alt=アイコン]').naturalWidth === 48), 'a relative image shows through the raw route as data:');
    const imgs = await frame.evaluate(() => [...document.querySelectorAll('img')].map((i) => i.getAttribute('src').slice(0, 15) + (i.getAttribute('onerror') ? ' onerror' : '')));
    const alts = await frame.evaluate(() => [...document.querySelectorAll('.alt')].map((a) => a.textContent).join(','));
    check(md.scripts === 0 && imgs.length === 1 && imgs.every((i) => i.startsWith('data:image/') && !i.includes('onerror')), 'the raw HTML is text, no img with onerror (' + imgs.join(', ') + ')');
    check(alts === '外部の画像', 'an external image shows only its alt text (' + alts + ')');
    await page.waitForTimeout(300);
    check(await page.evaluate(() => window.__pwned === undefined), 'no script of the file ran');
    check(await page.evaluate(([t]) => document.querySelector(t).offsetParent === null, [textSel]), 'the preview takes the text\'s place');
    check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1) && md.wide, 'the preview does not scroll sideways');
    await context.route('https://example.com/**', (r) => r.fulfill({ contentType: 'text/plain', body: 'example' }));
    const [popup] = await Promise.all([context.waitForEvent('page'), frame.click('a[href="https://example.com/docs"]')]);
    await popup.waitForLoadState();
    check(popup.url() === 'https://example.com/docs' && await popup.evaluate(() => window.opener === null), 'a link opens in a new tab without an opener (' + popup.url() + ')');
    await popup.close();
    await shot('editor-markdown.png');
    if (phone) {
      check(await page.evaluate((sel) => [...document.querySelectorAll(sel + ' button')].every((b) => b.textContent !== '両方' || b.offsetParent === null), viewSel), 'a phone has no side-by-side view');
    } else {
      await click(page, viewSel, '両方');
      await page.waitForSelector(textSel, { state: 'visible' });
      const both = await page.evaluate(([t, f]) => { const a = document.querySelector(t).getBoundingClientRect(); const b = document.querySelector(f).getBoundingClientRect(); return { textRight: a.right, previewLeft: b.left, width: b.width }; }, [textSel, previewSel]);
      check(both.textRight <= both.previewLeft + 1 && both.width > 200, 'both: the preview beside the text (' + JSON.stringify(both) + ')');
      await page.evaluate((sel) => __editorEnd(sel), textSel);
      await page.keyboard.type('\n## 追加した見出し\n');
      await frame.waitForFunction(() => [...document.querySelectorAll('h2')].some((h) => h.textContent === '追加した見出し'));
      check(true, 'the preview follows the typing');
      check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'both views do not scroll the page sideways');
      await shot('editor-markdown-both.png');
      for (let i = 0; i < '\n## 追加した見出し\n'.length; i++) await page.keyboard.press('Backspace');
    }
    await click(page, viewSel, 'テキスト');
    await page.waitForSelector(previewSel, { state: 'hidden' });
    check(await page.evaluate(() => localStorage.getItem('iwato-editor-view')) === 'text', 'the view is remembered');
    await click(page, panelSel + ' .editor-tabs', '~/work/iwato/docs/preview.md を閉じる');
    await click(page, panelSel + ' .editor-tabs', 'main.go');
    await page.waitForFunction((sel) => __editorText(sel) === 'package main // third\n', textSel);
    check(await page.evaluate((sel) => document.querySelector(sel).offsetParent === null, viewSel), 'other files have no view switch');

    // A path printed in the terminal, relative to where cd went, opens here
    // at its line and column: a new file, and one open already.
    {
      const { clickPath, editorAt, pathPoint } = require('./path-links.cjs');
      const card = page.locator('.terminal-card.selected');
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await card.locator('.connection-label[data-state=connected]').waitFor({ state: 'attached' });
      await card.locator('.iw-input').focus();
      await page.keyboard.type('cd iwato');
      await page.keyboard.press('Enter');
      await clickPath(page, card, 'no ./web/nope.css:1', './web/nope.css:1', phone);
      await page.waitForTimeout(600);
      check(await card.getAttribute('data-tab') === 'terminal' && !/開け/.test(await card.locator('.card-message-text').allInnerTexts().then((a) => a.join(' '))), 'a missing file\'s path does nothing');
      await clickPath(page, card, 'ok ./web/styles.css:1:6', './web/styles.css:1:6', phone);
      let at = await editorAt(page, 'web/styles.css');
      check(at.text.startsWith('body {') && at.line === 1 && at.col === 6, 'a path from the terminal opens at its line and column, from where cd went (' + JSON.stringify({ line: at.line, col: at.col }) + ')');
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      const linked = '/home/dev/work/iwato/web/styles.css';
      if (!phone) {
        // Ctrl+hover underlines it from the hyperlink, also under a label.
        await card.locator('.iw-input').focus();
        await page.keyboard.type('filelink ' + linked + ' スタイル');
        await page.keyboard.press('Enter');
        await page.waitForTimeout(300);
        const { x, y } = await pathPoint(card, 'スタイル');
        await page.mouse.move(x, y);
        await page.keyboard.down(mod);
        await page.mouse.move(x + 1, y);
        const lit = await card.locator('.iw-term.iw-pointer').waitFor({ timeout: 3000 }).then(() => true, () => false);
        await page.keyboard.up(mod);
        check(lit, 'Ctrl+hover underlines a file:// hyperlink that opens, under a label too');
      }
      await clickPath(page, card, linked, linked, phone, 'filelink');
      at = await editorAt(page, 'web/styles.css');
      check(at.text.startsWith('body {'), 'a path an application links to its file:// URL (OSC 8, as agy prints them) opens');
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await clickPath(page, card, 'main.go: ./main.go:1:9', './main.go:1:9', phone);
      await page.waitForFunction(() => document.querySelector('.terminal-card.selected')?.dataset.tab === 'editor');
      at = await editorAt(page, 'main.go');
      check(at.text === 'package main // third\n' && at.line === 1 && at.col === 9, 'a file open already keeps its edits and gets the cursor (' + JSON.stringify({ line: at.line, col: at.col }) + ')');
      // A folder's path shows it in the list.
      const folderBefore = await page.evaluate(() => localStorage.getItem('iwato-editor-dir:dev') || '');
      await typeDir('work/iwato');
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await clickPath(page, card, 'dir ./web/', './web/', phone);
      const found = card.locator('.editor-entry[data-path="/home/dev/work/iwato/web/app.js"]');
      check(await found.waitFor({ timeout: 5000 }).then(() => true, () => false) && await card.getAttribute('data-tab') === 'editor', 'a folder\'s path opens the list at it');
      await shot('editor-dir.png');
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await clickPath(page, card, '~/work/', '~/work/', phone);
      check(await dirIs('/home/dev/work') && await crumbs() === '~ work', 'a folder\'s path outside the folder shown, too');
      await typeDir(folderBefore);
      // The cursor back at the start, where the next step types.
      await click(page, '.terminal-card.selected .card-tabs', 'ターミナル');
      await clickPath(page, card, './main.go:1:1', './main.go:1:1', phone);
      await page.waitForFunction(() => document.querySelector('.terminal-card.selected')?.dataset.tab === 'editor');
    }

    // Stopped: the tab and the text stay; saving says why it cannot.
    await page.evaluate((sel) => __editorFocus(sel), textSel);
    await page.keyboard.type('z');
    await click(page, '.terminal-card.selected', 'その他の操作');
    await click(page, '.terminal-card.selected', '停止', '[role=menuitem]');
    await page.waitForSelector('#confirm-panel', { state: 'visible', timeout: 2000 }).then(() => page.click('#confirm-ok'), () => {});
    await page.waitForSelector('.terminal-card.selected .badge[data-state=stopped]');
    await page.waitForFunction((sel) => /停止中/.test(document.querySelector(sel).textContent), panelSel + ' .editor-status');
    check(await page.evaluate((sel) => !document.querySelector(sel).hidden, panelSel), 'the editor tab stays for a stopped sandbox');
    const kept = await page.evaluate((sel) => __editorText(sel), textSel);
    check(kept.startsWith('z') || kept.endsWith('z'), 'the unsaved text stays (' + JSON.stringify(kept.slice(-30)) + ')');
    await click(page, panelSel, '保存');
    await page.waitForFunction((sel) => /起動すると保存/.test(document.querySelector(sel).textContent), panelSel + ' .editor-status');
    check(true, 'saving a stopped sandbox says to start it');
    await shot('editor-stopped.png');
    const csp = await page.evaluate(() => window.__csp);
    check(!csp.length, 'no CSP violations (' + csp.join(', ') + ')');
    console.log('screenshots in ' + dir);
  } finally {
    await browser.close();
    server.kill();
  }
  if (failures.length) { console.log(failures.length + ' failed:\n' + failures.join('\n')); process.exit(1); }
})().catch((e) => { console.error(e); process.exit(1); });
