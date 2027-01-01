'use strict';
// The resources in a real browser against `serve -fake` (fake_resources.go):
// the header's row on one line (short values and no scrollbar on a phone),
// the Resources tab's sections, the sidebar's line and totals, a stopped
// sandbox's home, the volumes' sizes and the requests while idle. Saves
// screenshots in a temporary directory (printed at the end). Usage (AGENTS.md):
//   cd ~/.cache/iwato-browser && NODE_PATH=$PWD/node_modules mise exec node@24 -- node <repo>/scripts/resources-check.cjs [--phone]
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-resources-'));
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
    const requests = [];
    page.on('request', (r) => requests.push({ at: Date.now(), path: new URL(r.url()).pathname }));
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
    // experiment has the GPU (fake_serve.go); dev is shown last.
    await start('experiment');
    await start('dev');
    const row = card.locator('.res-row');
    await row.locator('.res-cpu', { hasText: /\d+%/ }).waitFor({ timeout: 15000 });
    const header = card.locator('.card-header');
    const headerBox = await header.boundingBox();
    const tops = await header.evaluate((h) => [...h.children].filter((c) => c.offsetParent).map((c) => Math.round(c.getBoundingClientRect().top + c.getBoundingClientRect().height / 2)));
    check(Math.max(...tops) - Math.min(...tops) <= 2 && headerBox.height < 48, 'the header stays one line (' + headerBox.height + 'px, centres ' + tops.join(',') + ')');
    const shown = await row.evaluate((r) => ({ long: getComputedStyle(r.querySelector('.res-long')).display, mini: r.querySelector('.res-mini') && getComputedStyle(r.querySelector('.res-mini')).display, bar: r.offsetHeight - r.clientHeight - 2 * parseFloat(getComputedStyle(r).borderTopWidth), text: r.innerText.replace(/\n/g, ' ') }));
    if (phone) check(shown.long === 'none' && shown.mini === 'none' && shown.bar === 0, 'narrow: short values, no bars, no scrollbar (' + shown.text + ')');
    else check(shown.long !== 'none' && shown.mini !== 'none' && /CPU \d+%/.test(shown.text) && /メモリ \d+\.\d\/8\.0 GB/.test(shown.text), 'wide: CPU and memory with bars (' + shown.text + ')');
    await shot('header.png');
    const lefts = new Set();
    for (let i = 0; i < 4; i++) { lefts.add(Math.round(await card.locator('.card-header .badge[data-state=running]').evaluate((b) => b.getBoundingClientRect().left))); await page.waitForTimeout(4500); }
    check(lefts.size === 1, 'the state badge stays put as the numbers change (' + [...lefts].join(',') + ')');

    await row.click();
    const panel = card.locator('.res-panel');
    await panel.locator('.res-spark').first().waitFor({ timeout: 15000 });
    const heads = await panel.locator('.res-head').evaluateAll((list) => list.map((h) => h.firstChild.textContent));
    check(heads.join(',') === 'CPU,メモリ,ホーム', 'the Resources tab shows CPU, memory and the home (' + heads.join(',') + ')');
    check(await panel.locator('.res-legend span').count() === 3, 'the memory breakdown: used, cache, free');
    await panel.locator('.res-folders tr').first().waitFor({ timeout: 15000 });
    check((await panel.locator('.res-folder').allInnerTexts()).includes('~/work/iwato'), 'the home\'s largest folders');
    check(await panel.evaluate((p) => p.scrollWidth <= p.clientWidth + 1), 'the tab does not scroll sideways');
    await shot('tab.png');

    // The limits change while the sandbox runs, and less memory than it uses waits for the next start.
    const cpus = panel.getByLabel('CPU の上限'), memory = panel.getByLabel('メモリの上限');
    const change = panel.getByRole('button', { name: '上限を変更' });
    check(await cpus.inputValue() === '16' && await memory.inputValue() === '32' && await change.isDisabled(), 'the limits show, none for a sandbox without one');
    await cpus.press('Home');
    await cpus.press('ArrowRight');
    check(await panel.locator('.limit-value').first().innerText() === '2 / 16 コア', 'the slider sets 2 cores');
    await change.click();
    await panel.getByText('変更しました。').waitFor();
    await panel.getByText('上限 2 コア').waitFor({ timeout: 15000 });
    check(await card.locator('.badge[data-state=running]').isVisible() && await change.isDisabled(), 'the limit applies without a restart');
    await memory.press('Home');
    await change.click();
    await panel.getByText(/保存しました。今 \d+\.\d GB 使っているので、メモリの上限は次に起動したとき/).waitFor();
    check(await memory.inputValue() === '1' && await change.isDisabled(), 'less memory than it uses is saved for the next start');
    await shot('limits-later.png');
    await memory.press('End');
    await change.click();
    await panel.getByText('変更しました。').waitFor();
    check(await panel.evaluate((p) => p.scrollWidth <= p.clientWidth + 1), 'the limits do not scroll sideways');
    await shot('limits.png');

    await openList();
    await nav('experiment').click();
    await card.locator('.res-row .res-gpu').waitFor({ timeout: 15000 });
    await card.locator('.res-row').click();
    await card.locator('.res-panel .res-warn').waitFor({ timeout: 15000 });
    check((await card.locator('.res-panel .res-head').last().innerText()).includes('GPU 全体'), 'the GPU is labelled GPU-wide, with the WSL note');
    await shot('gpu.png');

    if (phone) {
      // The sidebar's blocks are hidden; the usage is in the menu.
      check(!(await page.locator('#usage-totals').isVisible()) && !(await page.locator('#menu-usage').isVisible()), 'the usage shows only once the menu opens');
      await page.click('#menu-button');
      const usage = page.locator('#menu-usage');
      await usage.getByText('サブスクの使用量').waitFor({ timeout: 10000 });
      check(/Claude[^]*Fable[^]*Codex[^]*Gemini/.test(await usage.innerText()), "the menu's usage (" + (await usage.innerText()).replace(/\n/g, ' ') + ')');
      await usage.locator('.usage-service').first().click();
      const dialog = page.locator('.usage-dialog');
      await dialog.locator('.usage-chart-line').waitFor({ timeout: 10000 });
      check(await noSideScroll(dialog.locator('.usage-body')), 'the history fits a phone');
      await shot('usage-dialog.png');
      await dialog.getByRole('button', { name: '閉じる' }).click();
      check(await dialog.count() === 0 && await usage.isVisible(), 'closing the history keeps the menu open');
      const box = await page.locator('#sidebar-actions').boundingBox();
      check(box && box.x >= 0 && box.x + box.width <= page.viewportSize().width && box.y + box.height <= page.viewportSize().height, 'the menu fits the screen');
      await shot('usage-menu.png');
      await usage.getByRole('button', { name: '表示', exact: true }).click();
      for (const part of ['使用率', '残り時間']) await usage.getByRole('checkbox', { name: '5時間 ' + part }).uncheck();
      check(await usage.locator('.usage-service').first().locator('.usage-numbers').count() === 1 && await usage.isVisible(), 'a column as bars only, and the menu stays open');
      await shot('usage-menu-show.png');
      await page.click('#menu-button');
    } else {
      check(!(await page.locator('#menu-usage').isVisible()), 'no usage in the PC sidebar actions');
      const totals = page.locator('#res-totals');
      check(await totals.isVisible() && (await totals.innerText()).includes('合計（動作中 2 台）') && /\/ 16 コア/.test(await totals.innerText()) && /\/ 32\.0 GB/.test(await totals.innerText()), 'the sidebar totals against the PC (' + (await totals.innerText()).replace(/\n/g, ' ') + ')');
      check(await page.locator('#sandbox-nav .nav-res').count() === 0, 'no resource line under the sandbox names');
      // The subscriptions' usage under the totals: Claude now, Codex older.
      const usage = page.locator('#usage-totals');
      await usage.getByText('サブスクの使用量').waitFor({ timeout: 10000 });
      const usageText = await usage.innerText();
      const codexWeek = usage.locator('.usage-service', { hasText: 'Codex' }).locator('.usage-bar').nth(1);
      check(/Claude[^]*Fable[^]*Codex[^]*Gemini[^]*Claude/.test(usageText) && await codexWeek.locator('i.warn').count() === 1, 'a row per service; 88% is amber (' + usageText.replace(/\n/g, ' ') + ')');
      check(await usage.locator('.usage-pace').count() === 5, "an even-pace mark on the weeks' bars");
      const codex = usage.locator('.usage-service', { hasText: 'Codex' });
      check(await codex.evaluate((el) => el.classList.contains('usage-stale')) && (await codex.getAttribute('title')).includes('40 分前の値'), 'an older reading is dimmed, with why in its title');
      const claudeTitle = await usage.locator('.usage-service').first().getAttribute('title');
      check(await usage.locator('.usage-sub').count() === 2 && /Fable 41%/.test(claudeTitle), "the models' and groups' windows are rows of their own, in the column of their length");
      check(/5時間 62%/.test(claudeTitle) && /週 24% \(均等なら \d+%\)/.test(claudeTitle) && /このペースだと/.test(claudeTitle), 'the title has the numbers, the even pace and the forecast');
      await usage.scrollIntoViewIfNeeded();
      await shot('usage.png');
      // What each column shows, kept in the browser.
      const columns = async () => (await usage.locator('.usage-service').first().locator(':scope > span').evaluateAll((l) => l.map((n) => [...n.querySelectorAll('.usage-numbers > *')].map((x) => x.textContent).join(' ') || 'bar'))).join(', ');
      check(/^62% \d+(時間|分), 24% \d+日$/.test(await columns()) && await usage.locator('.usage-service').first().locator('.usage-bar').count() === 2, 'the share used and the time left over the bars (' + await columns() + ')');
      check(await usage.locator('.usage-numbers').evaluateAll((l) => l.every((n) => { const old = n.innerHTML; n.innerHTML = '<span>100%</span><small>23時間</small>'; const fits = n.scrollWidth <= n.clientWidth; n.innerHTML = old; return fits; })), 'the longest numbers fit their columns');
      const show = usage.getByRole('button', { name: '表示', exact: true });
      await show.click();
      const box = (name, part) => usage.getByRole('checkbox', { name: name + ' ' + part });
      for (const part of ['使用率', '残り時間']) await box('5時間', part).uncheck();
      check(/^bar, 24% /.test(await columns()), 'the 5 hours as a bar only (' + await columns() + ')');
      await shot('usage-show.png');
      for (const part of ['使用率', '残り時間', 'バー']) await box('週', part).uncheck();
      check(await columns() === 'bar' && await usage.locator('.usage-sub').count() === 1, 'without the week, no rows that only have one');
      await page.reload();
      await usage.locator('.usage-service').first().waitFor();
      check(await columns() === 'bar', 'the choice stays after a reload');
      await show.click();
      await box('5時間', 'バー').uncheck();
      check(await usage.locator('.usage-service').count() === 0 && await show.isVisible(), 'with both hidden, only the heading stays');
      for (const name of ['5時間', '週']) for (const part of ['使用率', '残り時間', 'バー']) await box(name, part).check();
      await show.click();
      // The history: a tab per window, the readings and the forecast.
      const row = usage.locator('.usage-service').first();
      await row.click();
      const dialog = page.locator('.usage-dialog');
      await dialog.locator('.usage-chart-line').waitFor({ timeout: 10000 });
      check(await dialog.getByRole('tab').count() === 3 && await dialog.getByRole('tab', { name: '5時間' }).getAttribute('aria-selected') === 'true', 'the history opens on the row\'s window, a tab per window');
      check(/このペースだと/.test(await dialog.locator('.usage-verdict').innerText()), 'the forecast in a line');
      await dialog.getByRole('tab', { name: '週', exact: true }).click();
      check(await dialog.locator('.usage-chart-prev').count() === 1 && await dialog.locator('.usage-chart-even').count() === 1, "the week's chart has the previous week and an even pace");
      await shot('usage-dialog.png');
      await page.keyboard.press('Escape');
      check(await dialog.count() === 0 && await row.evaluate((el) => el === document.activeElement), 'Esc closes it, back on the row');
      // Idle: the page polls; count a minute's requests.
      await page.waitForTimeout(2000);
      const from = Date.now();
      await page.waitForTimeout(60000);
      const minute = requests.filter((r) => r.at >= from);
      const by = {};
      for (const r of minute) by[r.path] = (by[r.path] || 0) + 1;
      console.log('requests in a minute at idle: ' + JSON.stringify(by));
      check((by['/api/resources'] || 0) <= 16, 'the resources are read at most every 4 seconds');
    }

    // The settings: hiding hides the row.
    const settings = async () => { if (phone) await page.click('#menu-button'); await page.click('#settings-button'); await page.locator('.res-settings').waitFor(); };
    await settings();
    const section = page.locator('.res-settings');
    await section.getByLabel(/カードとサイドバーに/).uncheck();
    await section.getByText('保存しました。').waitFor();
    await page.click('#settings-close');
    await card.locator('.res-row').waitFor({ state: 'hidden' });
    check(await page.locator('#res-totals').isHidden(), 'hidden: no row and no totals');
    await settings();
    await section.getByLabel(/カードとサイドバーに/).check();
    await page.waitForTimeout(300);
    await page.click('#settings-close');
    await card.locator('.res-row').waitFor();

    // Stopped: only the home, in the header and the sidebar.
    await openList();
    await nav('dev').click();
    await card.getByRole('button', { name: 'その他の操作' }).click();
    await card.getByRole('menuitem', { name: '停止', exact: true }).click();
    await page.locator('#confirm-panel').waitFor({ timeout: 2000 }).then(() => page.click('#confirm-ok'), () => {});
    await card.locator('.badge[data-state=stopped]').waitFor();
    await card.locator('.res-row .res-home').waitFor({ timeout: 15000 });
    check(await card.locator('.res-row .res-metric').count() === 1, 'a stopped sandbox shows only its home');
    await shot('stopped.png');

    if (phone) await page.click('#menu-button');
    await page.click('#volume-button');
    const size = page.locator('#volume-panel .volume-group', { has: page.locator('.volume-sandbox', { hasText: /^dev/ }) }).locator('.volume-size').first();
    await size.waitFor();
    check(/^\d+\.\d GB$/.test(await size.innerText()), 'the volumes show the home\'s size (' + await size.innerText() + ')');
    await shot('volumes.png');
    console.log('screenshots in ' + dir);
  } finally {
    await browser.close();
    server.kill();
  }
  if (failures.length) {
    console.log('\n' + failures.length + ' failed');
    process.exitCode = 1;
  }
})().catch((e) => { console.error(e); process.exitCode = 1; });
