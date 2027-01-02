'use strict';
// The rented workers in a real browser against `serve -fake` (fake_workers.go):
// a provider's key in the settings (a refused one, then a good one), a budget in
// the Resources tab, and returning the worker the fake's agent rents. Saves
// screenshots in a temporary directory (printed at the end). Usage (AGENTS.md):
//   cd ~/.cache/iwato-browser && NODE_PATH=$PWD/node_modules mise exec node@24 -- node <repo>/scripts/workers-check.cjs [--phone]
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-workers-'));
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
  const sent = [];
  const browser = await chromium.launch();
  try {
    const context = await browser.newContext(phone
      ? { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2, locale: 'ja-JP' }
      : { viewport: { width: 1280, height: 860 }, locale: 'ja-JP' });
    const page = await context.newPage();
    page.on('pageerror', (e) => failures.push('page error: ' + e.message));
    const shot = (name) => page.screenshot({ path: path.join(dir, name) });
    const noSideScroll = (loc) => loc.evaluate((el) => el.scrollWidth <= el.clientWidth + 1);
    await page.goto(url);
    const nav = (name) => page.locator('#sandbox-nav .nav-sandbox', { has: page.locator('.nav-name', { hasText: new RegExp('^' + name + '$') }) });
    const card = page.locator('.terminal-card.selected');
    // On a phone the bar opens the list.
    const openList = async () => { if (phone) await page.click('#nav-current'); };
    const start = async (name) => {
      await openList();
      await nav(name).click();
      await card.locator('.card-title', { hasText: name }).waitFor({ state: 'attached' });
      await card.getByRole('button', { name: '起動' }).click();
      await card.locator('.badge[data-state=running]').waitFor({ timeout: 20000 });
    };
    const settings = async (open) => {
      if (open) { if (phone) await page.click('#menu-button'); await page.click('#settings-button'); } else await page.click('#settings-close');
    };
    await start('dev');
    await card.locator('.res-row').click();
    const budget = card.locator('.worker-budget');
    await budget.getByText('借り先がありません').waitFor();
    check(await budget.locator('form').isHidden(), 'no budget to set before there is a place to rent from');

    await settings(true);
    const sources = page.locator('.worker-settings');
    const key = sources.getByLabel('RunPod の API キー');
    await sources.scrollIntoViewIfNeeded();
    await key.fill('key-bad');
    await sources.getByRole('button', { name: '保存' }).first().click();
    await sources.getByText('この API キーでは接続できませんでした').waitFor();
    check(await key.inputValue() === 'key-bad', 'a refused key is told and stays to be corrected');
    await key.fill('key-good');
    await sources.getByRole('button', { name: '保存' }).first().click();
    await sources.getByText('設定済み').waitFor();
    await sources.getByLabel('Vast.ai の API キー').fill('key-good');
    await sources.getByRole('button', { name: '保存' }).nth(1).click();
    await sources.getByText('設定済み').nth(1).waitFor();
    // As Modal's page shows a token, made up here.
    await page.route('**/api/worker-sources', async (route) => { if (route.request().method() === 'POST') sent.push(route.request().postDataJSON()); await route.continue(); });
    await sources.getByLabel('Modal の API キー').fill('modal token set --token-id ak-one --token-secret as-two --profile=me');
    await sources.getByRole('button', { name: '保存' }).nth(2).click();
    await sources.getByText('設定済み').nth(2).waitFor();
    check(sent.length === 1 && sent[0].source === 'modal' && sent[0].key === 'ak-one:as-two', "Modal's command is taken as its token");
    check(await noSideScroll(sources), 'the settings do not scroll sideways');
    await shot('sources.png');
    await settings(false);

    await openList();
    await nav('dev').click();
    if (await budget.isHidden()) await card.locator('.res-row').click();
    else { await card.locator('.res-panel').getByRole('button', { name: '閉じる' }).click(); await card.locator('.res-row').click(); }
    await budget.getByText('予算は未設定です').waitFor();
    check(await budget.locator('form').isHidden(), 'without a budget no numbers look like one');
    await shot('unset.png');
    await budget.getByRole('button', { name: '予算を設定' }).click();
    await budget.locator('form').waitFor();
    check(await budget.getByText('予算は未設定です').isVisible(), 'the form does not look like a budget that is set');
    check(await budget.getByText('まだ試験的な機能です').isVisible() && await noSideScroll(budget), 'who sets a budget is told that this is experimental');
    await shot('trial.png');
    await budget.getByLabel('RunPod').fill('5');
    await budget.getByLabel('Vast.ai').fill('3');
    await budget.getByLabel('同時に借りる台数').fill('2');
    await budget.getByRole('button', { name: '予算を保存' }).click();
    await budget.getByText('残り $4.49').waitFor();
    check(await budget.getByText('残り $3.00').isVisible() && await budget.getByText('合計: 残り $7.49').isVisible(), 'what is left at each source, and the sum');
    check(await budget.getByText('予算は未設定です').isHidden() && await budget.getByText('まだ試験的な機能です').isHidden(), 'a saved budget is set');
    const row = budget.locator('.volume-row');
    check(/worker-1/.test(await row.innerText()) && /RTX 4090/.test(await row.innerText()) && /\$0\.34/.test(await row.innerText()), 'the worker, its machine and its price (' + (await row.innerText()).replace(/\n/g, ' ') + ')');
    check(await noSideScroll(budget), 'the budget does not scroll sideways');
    await budget.scrollIntoViewIfNeeded();
    await shot('budget.png');
    await row.getByRole('button', { name: '返却' }).click();
    await page.click('#confirm-ok');
    await row.getByText('返却中').waitFor();
    check(await row.getByRole('button').count() === 0, 'a returned worker cannot be returned again');
    // A source whose key comes back while the form has the focus leaves the other's amount.
    await page.route('**/api/sandboxes/dev/workers', async (route) => {
      const res = await route.fetch(), data = await res.json();
      await route.fulfill({ response: res, json: { ...data, sources: data.sources.slice(0, 1) } });
    });
    await budget.getByLabel('Vast.ai').waitFor({ state: 'detached' });
    await budget.getByLabel('RunPod').fill('6');
    await page.unroute('**/api/sandboxes/dev/workers');
    await budget.getByLabel('Vast.ai').waitFor();
    const amounts = [await budget.getByLabel('RunPod').inputValue(), await budget.getByLabel('Vast.ai').inputValue()].join();
    check(amounts === '6,3', 'amounts stay when a source is added (' + amounts + ')');
    await budget.getByRole('button', { name: '予算を削除' }).click();
    await budget.getByText('予算は未設定です').waitFor();
    check(await budget.locator('form').isHidden() && await budget.getByRole('button', { name: '予算を設定' }).isVisible(), 'a removed budget is no longer set');
  } finally {
    await browser.close();
    server.kill();
  }
  console.log('screenshots in ' + dir);
  if (failures.length) { console.log(failures.length + ' failed'); process.exit(1); }
})().catch((e) => { console.error(e); process.exit(1); });
