'use strict';
// Does opening the on-screen keyboard leave the terminal rows alone? Fewer
// rows make Claude Code redraw its last rows while the terminal keeps the
// rows it pushed into the scrollback, so they show twice once the keyboard
// closes (web/app.js holdRows). Runs `serve -fake` and a phone-sized
// Chromium whose visualViewport is replaced to open and close a keyboard,
// then checks that no resize reaches the server, the rows stay and the
// cursor shows above the keyboard. Usage (AGENTS.md):
//   cd ~/.cache/iwato-browser && NODE_PATH=$PWD/node_modules mise exec node@24 -- node <repo>/scripts/keyboard-rows-check.cjs
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-keyboard-'));
const failures = [];
const check = (ok, what) => { console.log((ok ? 'PASS ' : 'FAIL ') + what); if (!ok) failures.push(what); };

(async () => {
  execFileSync('go', ['build', '-tags', 'uitest', '-o', path.join(dir, 'iwato'), '.'], { cwd: repo, stdio: 'inherit' });
  const server = spawn(path.join(dir, 'iwato'), ['serve', '-fake', '-fake-demo', '-listen', '127.0.0.1:0'], { cwd: dir });
  const url = await new Promise((resolve, reject) => {
    let out = '';
    server.stdout.on('data', (d) => { out += d; const m = out.match(/http:\/\/127\.0\.0\.1:\d+\/#token=[0-9a-f]+/); if (m) resolve(m[0]); });
    server.on('exit', () => reject(new Error('serve -fake exited: ' + out)));
  });
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, userAgent: 'Mozilla/5.0 (Android 17; Mobile; rv:162.0) Gecko/162.0 Firefox/162.0', deviceScaleFactor: 2, locale: 'ja-JP' });
    // A visual viewport the test moves: the keyboard covers the page's bottom.
    await context.addInitScript(() => {
      const listeners = {};
      const vv = { scale: 1, offsetTop: 0, offsetLeft: 0, width: innerWidth, height: innerHeight,
        addEventListener(name, fn) { (listeners[name] = listeners[name] || []).push(fn); }, removeEventListener() {} };
      Object.defineProperty(window, 'visualViewport', { value: vv });
      window.setKeyboard = (px) => { vv.height = innerHeight - px; for (const fn of listeners.resize || []) fn(); };
      window.addEventListener('resize', () => setKeyboard(0));
      const match = window.matchMedia.bind(window);
      window.matchMedia = (q) => (q === '(display-mode: standalone)' ? { matches: Boolean(window.installedApp) } : match(q));
    });
    // To drop the connection, as a phone that slept does.
    await context.addInitScript(() => { const WS = window.WebSocket; window.sockets = []; window.WebSocket = class extends WS { constructor(...a) { super(...a); window.sockets.push(this); } }; });
    const page = await context.newPage();
    page.on('pageerror', (e) => failures.push('page error: ' + e.message));
    const resizes = [];
    // Resize messages (internal/termsync): 'r', then uvarint cols and rows.
    const uvarints = (b) => { const out = []; let v = 0, m = 1; for (const x of b) { v += (x & 0x7f) * m; m *= 128; if (x < 0x80) { out.push(v); v = 0; m = 1; } } return out; };
    const hellos = [];
    page.on('websocket', (ws) => ws.on('framesent', (f) => {
      const p = f.payload;
      if (typeof p === 'string') return;
      if (p[0] === 0x72) { const [cols, rows] = uvarints(p.subarray(1)); resizes.push(cols + 'x' + rows); }
      if (p[0] === 0x76) { const [, cols, rows] = uvarints(p.subarray(1)); hellos.push(cols + 'x' + rows); }
    }));
    await page.goto(url);
    const card = page.locator('.terminal-card.selected');
    await card.waitFor();
    const start = card.getByRole('button', { name: '起動' });
    if (await start.isVisible() && await start.isEnabled()) { await start.click(); await page.waitForTimeout(1500); }
    // A running sandbox connects when it is shown.
    const connect = card.getByRole('button', { name: /^接続/ });
    if (await connect.isVisible() && await connect.isEnabled()) await connect.click();
    await card.locator('.connection-label[data-state=connected]').waitFor({ state: 'attached' });
    await page.waitForTimeout(500);
    const textarea = card.locator('.iw-input');
    await textarea.focus();
    const settle = () => page.waitForTimeout(400);
    const size = () => card.locator('.dimensions').innerText();
    // The cursor's row.
    const cursorShown = () => page.evaluate(() => {
      const t = document.querySelector('.terminal-card.selected .iw-cursor').getBoundingClientRect();
      const s = document.querySelector('.terminal-card.selected .terminal-surface').getBoundingClientRect();
      const bottom = visualViewport.offsetTop + visualViewport.height;
      return t.top >= s.top - 1 && t.top + t.height <= Math.min(s.bottom, bottom) + 1;
    });
    const typeLine = async (text) => { await page.keyboard.type(text); await page.keyboard.press('Enter'); };

    // A prompt on the last row (the screen full of output), then near the top (after clear).
    for (let i = 1; i <= 60; i++) await typeLine('echo line ' + i);
    await settle();
    const before = await size();
    const sent = resizes.length;
    for (const [label, prepare] of [['a prompt on the last row', async () => {}], ['a prompt near the top', () => typeLine('clear')]]) {
      await page.evaluate(() => setKeyboard(0)); await prepare(); await settle();
      await page.evaluate(() => setKeyboard(380)); await settle();
      check(await page.evaluate(() => document.getElementById('app-shell').classList.contains('keyboard-open')), label + ': the keyboard layout is on');
      check(await size() === before, label + ': the keyboard keeps the rows (' + before + ', now ' + await size() + ')');
      check(await cursorShown(), label + ': the cursor shows above the keyboard');
      await typeLine('echo typed'); await settle();
      check(await cursorShown(), label + ': the cursor still shows after typing');
      await page.evaluate(() => setKeyboard(0)); await settle();
      check(await size() === before, label + ': closing the keyboard keeps the rows');
    }
    // Firefox's installed app shrinks the page itself; on closing, the field
    // loses the focus first and the page shrinks a little more before it grows.
    const pageHeight = (height) => page.setViewportSize({ width: 390, height });
    await page.evaluate(() => { window.installedApp = true; const other = document.createElement('input'); other.id = 'other-field'; other.style.cssText = 'position:fixed;top:0;left:0'; document.body.append(other); });
    for (const [label, field] of [['the page shrinks', textarea], ['the page shrinks for another field', page.locator('#other-field')]]) {
      await page.evaluate(() => document.activeElement.blur()); await page.waitForTimeout(800);
      await field.focus(); await pageHeight(520); await page.waitForTimeout(2000); // a lasting shrink is sent after 1.5 s
      check(await size() === before, label + ': the keyboard keeps the rows (' + before + ', now ' + await size() + ')');
      if (field === textarea) {
        check(await page.evaluate(() => document.getElementById('app-shell').classList.contains('keyboard-open')), label + ': the keyboard layout is on');
        await typeLine('echo typed'); await settle();
        check(await cursorShown(), label + ': the cursor shows above the keyboard');
      }
      await field.blur(); await page.waitForTimeout(65); await pageHeight(485); await page.waitForTimeout(75); await pageHeight(844); await page.waitForTimeout(1000);
      check(await size() === before, label + ': closing the keyboard keeps the rows');
    }
    await page.evaluate(() => document.getElementById('other-field').remove());
    check(resizes.length === sent || resizes.slice(sent).every((s) => s === before.replace(/\s/g, '').replace('×', 'x')), 'no other size reached the server (sent: ' + (resizes.slice(sent).join(', ') || 'none') + ')');
    // Reconnecting attaches at the size it keeps, not a row less (the
    // header's reconnect button) with a resize giving the row back.
    const shown = (await size()).replace(/\s/g, '').replace('×', 'x');
    const sentBefore = resizes.length;
    const hellosBefore = hellos.length;
    await page.evaluate(() => { for (const w of window.sockets) if (w.readyState === 1) w.close(); });
    await card.locator('.connection-label:not([data-state=connected])').waitFor({ state: 'attached' });
    await card.locator('.connection-label[data-state=connected]').waitFor({ state: 'attached', timeout: 15000 });
    await page.waitForTimeout(500);
    check(hellos.length > hellosBefore && hellos[hellos.length - 1] === shown, 'reconnecting attaches at the size shown (' + shown + ', hello ' + hellos.slice(hellosBefore).join(', ') + ')');
    check(resizes.length === sentBefore, 'no resize follows the reconnect (sent: ' + (resizes.slice(sentBefore).join(', ') || 'none') + ')');
    await page.evaluate(() => { document.activeElement.blur(); }); await page.waitForTimeout(800);
    await pageHeight(520); await settle();
    check(await size() !== before, 'a shorter window without a keyboard gets fewer rows (' + await size() + ')');
    await pageHeight(844); await page.evaluate(() => { window.installedApp = false; }); await textarea.focus(); await settle();
    await pageHeight(520); await settle();
    check(await size() !== before && !await page.evaluate(() => document.getElementById('app-shell').classList.contains('keyboard-open')), 'other browsers: a shorter page is no keyboard (' + await size() + ')');
    await page.screenshot({ path: path.join(dir, 'after.png') });
  } finally {
    await browser.close();
    server.kill();
  }
  fs.rmSync(dir, { recursive: true, force: true });
  if (failures.length) { console.log(failures.length + ' failed'); process.exitCode = 1; } else console.log('keyboard keeps the terminal rows');
})().catch((e) => { console.error(e); process.exitCode = 1; });
