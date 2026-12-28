'use strict';
// The policy tab's refused requests and rules without effect (the native
// runtime's) in a real browser against `serve -fake`. Usage as
// policy-check.cjs's.
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-blocked-'));
const phone = process.argv.includes('--phone');
const failures = [];
const check = (ok, what) => { console.log((ok ? 'PASS ' : 'FAIL ') + what); if (!ok) failures.push(what); };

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
    const page = await context.newPage();
    page.on('pageerror', (e) => failures.push('page error: ' + e.message));
    page.on('console', (m) => { if (m.type() === 'error') console.log('console: ' + m.text()); });
    await page.goto(url);
    const card = page.locator('.terminal-card.selected');
    await card.waitFor();
    const start = card.getByRole('button', { name: '起動' });
    if (await start.isVisible() && await start.isEnabled()) { await start.click(); await page.waitForTimeout(1500); }
    const type = async (line) => {
      await card.locator('.card-tab', { hasText: 'ターミナル' }).click();
      await card.locator('.iw-input').focus();
      await page.keyboard.type(line);
      await page.keyboard.press('Enter');
    };
    await type('block files.example GET /a/b');
    await type('block files.example POST /up');
    await type('block db.example');
    await type('oldrule');
    await card.locator('.card-tab', { hasText: 'ポリシー' }).click();
    const blocked = card.locator('.policy-blocked');
    const refused = (host) => blocked.locator('.policy-denied').filter({ hasText: host });
    await refused('files.example:443').waitFor();
    check((await blocked.innerText()).includes('止められた通信 (2)') && (await refused('files.example').innerText()).includes('POST /up') && (await refused('db.example').innerText()).includes('接続'), 'the refused requests are listed by host');
    await refused('files.example').getByRole('button', { name: 'files.example:443 への通信を許可する' }).click();
    check(await page.locator('#policy-host').inputValue() === 'files.example' && await page.locator('#approve-rules input').count() === 2, 'allowing them starts from their host, methods and paths');
    await page.locator('#confirm-ok').click();
    await card.locator('.policy-rule', { hasText: 'files.example' }).waitFor();
    await refused('db.example').waitFor();
    check(await refused('files.example').count() === 0, 'the allowed ones leave the list, the others stay');
    const dropped = card.locator('.policy-dropped');
    check((await dropped.innerText()).includes('old_downloads'), 'a rule that is not used is listed');
    await page.screenshot({ path: path.join(dir, 'blocked.png'), fullPage: true });
    await dropped.getByRole('button', { name: 'すべてのプログラムに許可' }).click();
    await page.locator('#confirm-ok').click();
    await dropped.waitFor({ state: 'hidden' });
    const anyYaml = await page.evaluate(async () => (await (await fetch('/api/sandboxes/dev/policy/yaml')).json()).yaml);
    check(/old_downloads:[\s\S]*?path: \/\*\*/.test(anyYaml) && !anyYaml.includes('/usr/bin/wget'), 'it is made for every program');
    console.log('screenshots in ' + dir);
  } finally {
    await browser.close();
    server.kill();
  }
  if (failures.length) { console.log(failures.length + ' failed'); process.exit(1); }
})().catch((e) => { console.error(e); process.exit(1); });
