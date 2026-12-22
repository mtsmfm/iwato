'use strict';
// The providers in a real browser against `serve -fake`: the panel (list
// without values, add, change, delete; an MCP server's OAuth connection and
// 再接続 through the fake's authorization page, pasting the redirect on a
// phone), the create form's picker and CPU limit, a refused attach that names the
// uninspected or ambiguous rule and its fix, the rules attaching adds, a
// sandbox's attach/detach with the restart
// choice, and 再起動待ち on the card and its terminals, after a reload too.
// Also creating a provider without a name (Iwato names it), and the
// profiles as YAML (Iwato's files and a gateway profile). Saves
// screenshots in a temporary directory (printed at the end). Usage
// (AGENTS.md):
//   cd ~/.cache/iwato-browser && NODE_PATH=$PWD/node_modules mise exec node@24 -- node <repo>/scripts/providers-check.cjs [--phone]
const { spawn, execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { chromium } = require('playwright');

const repo = path.join(__dirname, '..');
const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'iwato-providers-'));
const phone = process.argv.includes('--phone');
const failures = [];
const check = (ok, what) => { console.log((ok ? 'PASS ' : 'FAIL ') + what); if (!ok) failures.push(what); };
// A YAML box (.code-field, CodeMirror once loaded): its text, and replacing
// it as an edit does.
const yamlValue = async (box) => { await box.locator('.cm-editor').waitFor(); return box.evaluate((el) => window.IwatoCodeMirror.EditorView.findFromDOM(el.querySelector('.cm-editor')).state.doc.toString()); };
const yamlFill = async (box, text) => { await box.locator('.cm-editor').waitFor(); await box.evaluate((el, text) => { const v = window.IwatoCodeMirror.EditorView.findFromDOM(el.querySelector('.cm-editor')); v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: text }, userEvent: 'input' }); }, text); };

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
    const menu = async (id) => {
      if (phone) await page.click('#menu-button');
      await page.click(id);
    };
    const shot = (name) => page.screenshot({ path: path.join(dir, name) });

    // The global panel.
    await menu('#provider-button');
    const panel = page.locator('#provider-panel');
    const group = (label) => panel.locator('.volume-group', { has: page.locator('.volume-sandbox', { hasText: label }) });
    await group('GitHub').waitFor();
    check((await group('GitHub').innerText()).includes('github-personal') && (await group('GitHub').innerText()).includes('GH_TOKEN, GITHUB_TOKEN'), 'GitHub providers are listed with their variables');
    check(await panel.locator('.login-body').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the panel does not scroll sideways');
    await page.fill('#provider-name', 'github-new');
    const value = panel.locator('#provider-values input');
    check(await value.getAttribute('type') === 'password', 'the value is a password input');
    await value.fill('ghp_SECRET_VALUE');
    await shot('providers-panel.png');
    await page.click('#provider-submit');
    await group('GitHub').locator('.provider-row', { hasText: 'github-new' }).waitFor();
    check(await value.inputValue() === '' && !(await panel.innerText()).includes('SECRET'), 'the value is cleared and never shown');
    const row = group('GitHub').locator('.provider-row', { hasText: 'github-new' });
    await row.getByRole('button', { name: '値を変更' }).click();
    await panel.locator('.provider-edit:visible input').fill('ghp_OTHER');
    await panel.locator('.provider-edit:visible').getByRole('button', { name: '保存' }).click();
    await page.locator('#provider-status', { hasText: 'github-new の値を変更しました' }).waitFor();
    check(true, 'a value is changed');
    check(await group('GitHub').locator('.provider-row', { hasText: 'github-personal' }).getByRole('button', { name: '削除' }).isDisabled(), 'a provider in use cannot be deleted');
    await row.getByRole('button', { name: '削除' }).click();
    await page.click('#confirm-ok');
    await row.waitFor({ state: 'detached' });
    check(true, 'an unused provider is deleted after the warning');

    // A provider of a profile Iwato no longer offers says so.
    const retired = panel.locator('.provider-row', { hasText: 'antigravity-subscription' });
    check((await retired.locator('.provider-retired').innerText()).includes('もう扱わない'), 'a retired provider says to detach and delete it');
    await retired.scrollIntoViewIfNeeded();
    await shot('providers-retired.png');

    // No name: the placeholder says what Iwato makes; the result names it.
    const byName = (g, name) => group(g).locator('.provider-row', { has: page.locator('.volume-path', { hasText: new RegExp('^' + name + '$') }) });
    check(await page.getAttribute('#provider-name', 'placeholder') === '名前 (省略すると github)', 'the placeholder shows the generated name');
    await page.fill('#provider-name', '');
    await value.fill('ghp_UNNAMED');
    await shot('providers-unnamed.png');
    await page.click('#provider-submit');
    await page.locator('#provider-form-status', { hasText: 'github を追加しました。' }).waitFor();
    await byName('GitHub', 'github').waitFor();
    check(await page.getAttribute('#provider-name', 'placeholder') === '名前 (省略すると github-2)', 'the placeholder moves on to github-2');
    await byName('GitHub', 'github').getByRole('button', { name: '削除' }).click();
    await page.click('#confirm-ok');
    await byName('GitHub', 'github').waitFor({ state: 'detached' });
    check(true, 'a provider created without a name is named github');

    // A profile as YAML: Iwato's file as shipped (marked so), and a
    // profile imported with OpenShell's CLI read from the gateway and
    // rendered; read-only monospace, copied as it is.
    const yamlBox = panel.locator('#provider-yaml');
    await byName('GitHub', 'github-personal').getByRole('button', { name: 'プロファイルを YAML で見る' }).click();
    const view = yamlBox.locator('.provider-yaml-view');
    const shippedYAML = await yamlValue(view);
    check(shippedYAML.startsWith("# Iwato's GitHub provider profile.") && shippedYAML.includes('\nid: iwato-github\n') && shippedYAML.includes('  iwato/credential-hosts: "api.github.com:443,'), 'the shipped YAML is shown verbatim, comments included');
    check((await yamlBox.locator('.tag-source').innerText()) === 'Iwato 同梱', 'it is marked as the shipped file');
    check(/mono|Consolas/i.test(await view.locator('.cm-scroller').evaluate((el) => getComputedStyle(el).fontFamily)) && await view.locator('.cm-content').getAttribute('aria-readonly') === 'true', 'the YAML is read-only monospace');
    check(await panel.locator('.login-body').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'long YAML lines scroll inside the block, not the panel');
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    await yamlBox.getByRole('button', { name: 'コピー' }).click();
    await yamlBox.getByRole('button', { name: 'コピーしました' }).waitFor();
    check(await page.evaluate(() => navigator.clipboard.readText()) === (await page.evaluate(() => fetch('/api/provider-profiles/iwato-github').then((r) => r.json()))).yaml, 'コピー copies the file exactly');
    await yamlBox.scrollIntoViewIfNeeded();
    await shot('profile-yaml-shipped.png');
    await group('その他').locator('.provider-row', { hasText: 'openai' }).getByRole('button', { name: 'プロファイルを YAML で見る' }).click();
    await yamlBox.locator('.tag-source[data-source=gateway]').waitFor();
    const gatewayYAML = await yamlValue(yamlBox.locator('.provider-yaml-view'));
    check(gatewayYAML.startsWith('id: openai\n') && gatewayYAML.includes('inference_capable: true') && gatewayYAML.includes('    access: read-write') && !gatewayYAML.includes('source:'), 'a CLI-imported profile is rendered from the gateway in OpenShell\'s format');
    check((await yamlBox.locator('.tag-source').innerText()) === 'ゲートウェイから', 'it is marked as rendered from the gateway');
    await yamlBox.scrollIntoViewIfNeeded();
    await shot('profile-yaml-gateway.png');
    // The add form's profile list.
    await page.selectOption('#provider-profile', 'iwato-openrouter');
    await page.click('#provider-profile-yaml');
    await page.waitForFunction(() => { const el = document.querySelector('#provider-yaml .provider-yaml-view .cm-editor'); return !!el && window.IwatoCodeMirror.EditorView.findFromDOM(el).state.doc.toString().includes('\nid: iwato-openrouter\n'); });
    check((await yamlBox.locator('.tag-source').innerText()) === 'Iwato 同梱', 'the add form shows the chosen profile as YAML');
    await yamlBox.locator('.cm-content').click();
    await page.keyboard.press('Escape');
    check(!(await yamlBox.isVisible()) && await panel.isVisible(), 'Escape in the YAML closes only the YAML');
    await page.selectOption('#provider-profile', 'iwato-github');

    // A model hub's hint and its fake provider.
    check(!(await page.isVisible('#provider-hint')), 'GitHub has no usage hint');
    await page.selectOption('#provider-profile', 'iwato-huggingface');
    check((await page.locator('#provider-hint').innerText()).includes('HF_TOKEN') && (await page.locator('#provider-note').innerText()).includes('HUGGING_FACE_HUB_TOKEN'), 'Hugging Face shows its variables and a usage hint');
    check(await page.getAttribute('#provider-name', 'placeholder') === '名前 (省略すると huggingface-2)', 'the fake already has a huggingface provider');
    await shot('providers-huggingface.png');
    await page.click('#provider-profile-yaml');
    await page.waitForFunction(() => { const el = document.querySelector('#provider-yaml .provider-yaml-view .cm-editor'); return !!el && window.IwatoCodeMirror.EditorView.findFromDOM(el).state.doc.toString().includes('\nid: iwato-huggingface\n'); });
    check((await yamlValue(yamlBox.locator('.provider-yaml-view'))).includes('HUGGING_FACE_HUB_TOKEN'), 'the Hugging Face profile is shown as YAML');
    await yamlBox.getByRole('button', { name: '閉じる' }).click();
    check((await group('Hugging Face').innerText()).includes('HF_TOKEN, HUGGING_FACE_HUB_TOKEN'), 'the fake Hugging Face provider is listed with its variables');
    // Backblaze B2: under ストレージ, two values (key ID and key).
    await page.selectOption('#provider-profile', 'iwato-backblaze');
    const b2 = { group: await page.locator('#provider-profile option[value=iwato-backblaze]').evaluate((o) => o.parentElement.label), values: await page.locator('#provider-values input').evaluateAll((l) => l.map((i) => i.type + ':' + i.placeholder)), note: await page.locator('#provider-note').innerText() };
    check(b2.group === 'ストレージ' && b2.values.join(',') === 'password:アプリケーションキー ID (keyID),password:アプリケーションキー (applicationKey)' && b2.note.includes('RCLONE_B2_KEY') && (await page.locator('#provider-hint').innerText()).includes('b2 ls'), 'Backblaze B2 is under ストレージ with its two values (' + JSON.stringify(b2) + ')');
    await page.locator('#provider-form').screenshot({ path: path.join(dir, 'providers-backblaze.png') });
    await page.selectOption('#provider-profile', 'iwato-github');

    // GitHub: what the proxy cannot narrow, and a provider made with a
    // profile of its own before ADR 0022 (under GitHub, marked).
    check((await group('GitHub').locator('.provider-limit').innerText()).includes('GraphQL の引数と push するブランチ'), 'GitHub says what the proxy cannot narrow');
    check(!(await byName('GitHub', 'github-personal').innerText()).includes('追加し直して'), 'a current GitHub provider has no mark');
    const work = byName('GitHub', 'github-work');
    check((await work.innerText()).includes('追加し直してください') && await work.getByRole('button', { name: '値を変更' }).count() === 0, 'one made before ADR 0022 says to add it again, and keeps its value');
    check(await panel.locator('.provider-access-form').count() === 0 && await panel.getByRole('button', { name: '範囲を変更' }).count() === 0, 'no scope editor');
    await work.scrollIntoViewIfNeeded();
    await shot('provider-legacy.png');
    const editor = yamlBox.locator('.provider-yaml-editor');

    // A custom profile: added as YAML in the page (refusals inline), then
    // offered in the type selector under カスタム.
    await page.click('#provider-custom-add');
    const template = await yamlValue(editor);
    await yamlFill(editor, template.replace('id: my-api', 'id: iwato-mine'));
    await yamlBox.getByRole('button', { name: '保存' }).click();
    await yamlBox.locator('.provider-yaml-status', { hasText: 'iwato- で始まる' }).waitFor();
    check(true, 'a custom profile cannot take an iwato- id');
    await yamlFill(editor, template);
    await yamlBox.getByRole('button', { name: '保存' }).click();
    await yamlBox.waitFor({ state: 'hidden' });
    check(await page.inputValue('#provider-profile') === 'my-api' && (await page.locator('#provider-profile optgroup[label=カスタム] option').allInnerTexts()).includes('My API'), 'the custom profile is offered under カスタム');
    check((await page.innerText('#provider-profile-yaml')) === 'プロファイルを YAML で編集', 'a custom profile is edited, not just shown');
    await page.selectOption('#provider-profile', 'iwato-github');

    // MCP servers by URL: the gateway's refresh state of the seeded ones
    // (at Atlassian's URL), connecting by OAuth (the fake's authorization
    // page), 再接続. On a phone the redirect to 127.0.0.1 cannot load, so
    // the owner pastes its URL.
    const mcpGroup = group('MCP サーバー');
    await mcpGroup.waitFor();
    check((await mcpGroup.locator('.provider-guide-command').allTextContents()).some((c) => c.endsWith("--header 'Authorization: Bearer ${MCP_ATLASSIAN_WORK_TOKEN}'")), 'the MCP command is shown with single quotes');
    {
      const guide = mcpGroup.locator('.provider-fold', { has: page.locator('.provider-guide-command', { hasText: 'MCP_ATLASSIAN_WORK_TOKEN' }) });
      check(!(await guide.locator('.provider-guide-command').isVisible()), 'the command is folded at first');
      await guide.locator('summary').click();
      check(await guide.locator('.provider-guide-command').isVisible(), 'the command opens');
    }
    const oss = mcpGroup.locator('.provider-row', { hasText: 'atlassian-oss' });
    check((await oss.innerText()).includes('再認可が必要です'), 'a revoked grant asks for 再接続');
    check(await oss.getByRole('button', { name: '値を変更' }).count() === 0, 'a refreshed credential has no 値を変更');
    check((await mcpGroup.locator('.provider-row', { hasText: 'atlassian-work' }).innerText()).includes('ゲートウェイが更新しています'), 'a healthy grant shows its refresh times');
    await mcpGroup.scrollIntoViewIfNeeded();
    await shot('mcp-seeded.png');
    // The tools are chosen in a dialog, the read ones too: a policy proposal cannot name an MCP tool.
    // Methods beyond the core (events/list) are named there too (ADR 0039).
    {
      const work = mcpGroup.locator('.provider-row', { hasText: 'atlassian-work' });
      const counts = work.locator('.provider-mcp-allow > p').first();
      check(!(await work.innerText()).includes('getJiraIssue') && (await counts.innerText()) === 'ツール: 3 個のうち 2 個を許可', 'the row counts the tools instead of listing them');
      check((await work.locator('.volume-info').boundingBox()).width > (await work.boundingBox()).width * 0.9, 'the row\'s text takes its whole width, its buttons under it');
      const choose = work.getByRole('button', { name: '許可するツールを選ぶ' });
      const dialog = page.locator('#confirm-panel');
      const box = (name) => dialog.locator(`input[value=${name}]`);
      const checked = async () => { const out = []; for (const name of ['getJiraIssue', 'searchJiraIssuesUsingJql', 'createJiraIssue']) out.push(await box(name).isChecked()); return out.join(); };
      await choose.click();
      check((await dialog.locator('#confirm-text').innerText()) === 'atlassian-work のツール' && (await dialog.locator('.provider-mcp-tool-head').allInnerTexts()).join('|') === '読み取り (サーバーが読み取り専用と示すもの。最初は許可)|読み取り以外 (最初は許可しない)|ツール以外の method' && await checked() === 'true,true,false', 'the dialog checks the read tools and leaves the others, in two groups, then takes methods');
      await shot('mcp-tools-dialog.png');
      await box('createJiraIssue').check();
      await dialog.getByRole('button', { name: 'キャンセル' }).click();
      await choose.click();
      check(!(await box('createJiraIssue').isChecked()), 'a cancelled choice is not kept');
      const methods = dialog.locator('.provider-mcp-methods-input');
      await methods.fill('tools/call');
      await dialog.getByRole('button', { name: '許可を保存' }).click();
      await work.locator('.provider-mcp-allow-note', { hasText: 'method tools/call は許可できません' }).waitFor();
      check(!(await work.innerText()).includes('許可する method'), 'tools/call is refused as a method: it would allow every tool');
      await choose.click();
      await box('getJiraIssue').uncheck();
      await box('createJiraIssue').check();
      await methods.fill('events/list\nevents/poll\n');
      await choose.scrollIntoViewIfNeeded().catch(() => {});
      const top = (await work.boundingBox()).y;
      await dialog.getByRole('button', { name: '許可を保存' }).click();
      await work.locator('.provider-mcp-allow-note', { hasText: 'atlassian-work の許可するツールを保存しました' }).waitFor();
      await shot('mcp-allowed.png');
      check(Math.abs((await work.boundingBox()).y - top) < 40, 'saving keeps the row where it was on the screen');
      check((await counts.innerText()) === 'ツール: 3 個のうち 2 個を許可', 'the count follows');
      check((await work.locator('.provider-mcp-methods').innerText()) === '許可する method: events/list, events/poll', 'the row names the methods allowed');
      await choose.click();
      check(await checked() === 'false,true,true' && (await methods.inputValue()) === 'events/list\nevents/poll', 'the dialog opens again with the read tool left out, the other one checked and the methods');
      await dialog.getByRole('button', { name: 'キャンセル' }).click();
      await dialog.waitFor({ state: 'hidden' });
    }
    // variable: the one the server's command names.
    const authorize = async (expect, variable) => {
      const box = panel.locator('#provider-oauth');
      await box.locator('.provider-scope').first().waitFor();
      check(await box.locator('input[value="jobs:read"]').isChecked() && await box.locator('input[value=offline_access]').count() === 0, 'an MCP server\'s scopes are all checked, without an offline_access it does not list');
      await shot(expect + '-scopes.png');
      await box.getByRole('button', { name: '許可を求める' }).click();
      const link = box.getByRole('link', { name: 'サーバーで許可する' });
      await link.waitFor();
      check(await panel.locator('.login-body').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the flow does not scroll the panel sideways');
      await shot(expect + '-waiting.png');
      const popupP = page.waitForEvent('popup');
      await link.click();
      const popup = await popupP;
      await popup.locator('#approve').waitFor();
      if (phone) {
        // The phone's browser fails to load 127.0.0.1: its address is pasted.
        const back = await popup.locator('#approve').getAttribute('href');
        await popup.close();
        await box.locator('.provider-paste input').fill(back);
        await box.locator('.provider-paste').getByRole('button', { name: '送る' }).click();
      } else {
        await popup.click('#approve');
        await popup.locator('text=Iwato の画面に戻って').waitFor();
        await popup.screenshot({ path: path.join(dir, expect + '-callback.png') });
        await popup.close();
      }
      await box.locator('.provider-oauth-status', { hasText: expect === 'mcp-reconnect' ? '再接続しました' : '接続しました' }).waitFor({ timeout: 15000 });
      check((await box.innerText()).includes('ゲートウェイが更新しています') && (await box.locator('.provider-guide-command').innerText()).includes(variable), expect + ': done, refreshed, with the sandbox command');
      check(!/fake-(access|refresh)/.test(await page.content()), expect + ': no token reaches the page');
      await shot(expect + '-done.png');
    };
    // An MCP server by its URL: named from its host, its tools listed.
    await page.selectOption('#provider-profile', 'iwato-mcp');
    check(await page.isVisible('#provider-url') && !(await page.isVisible('#provider-profile-yaml')) && (await page.locator('#provider-submit').innerText()) === 'MCP サーバーに接続', 'the MCP server type asks for its URL');
    check(await page.locator('#provider-url-known option').getAttribute('value') === 'https://mcp.atlassian.com/v2/mcp?tools=all' && (await page.innerText('#provider-hint')).includes('tools=all'), 'Atlassian\'s URL is suggested, with why tools=all');
    await page.fill('#provider-name', '');
    await page.fill('#provider-url', 'https://board.example.dev/mcp');
    await page.click('#provider-submit');
    await authorize('mcp-connect', 'MCP_BOARD_TOKEN');
    const mcpBox = await panel.locator('#provider-oauth').innerText();
    check(mcpBox.includes('MCP サーバーに接続: board') && mcpBox.includes('ツール: 4 個のうち 2 個を許可'), 'the flow names the provider from the host and counts the tools it allows');
    await byName('MCP サーバー', 'board').waitFor();
    check((await byName('MCP サーバー', 'board').locator('.provider-mcp-url').innerText()) === 'https://board.example.dev/mcp' && (await group('MCP サーバー').locator('.provider-guide-command').allTextContents()).some((c) => c.startsWith("claude mcp add --transport http board 'https://board.example.dev/mcp'")), 'the server is listed with its URL and its command');
    await shot('mcp-list.png');
    await panel.locator('#provider-oauth').getByRole('button', { name: '閉じる' }).click();
    // A second server: its own variable, so a sandbox can have both.
    await page.fill('#provider-url', 'https://mcp.linear.example/mcp');
    await page.click('#provider-submit');
    await authorize('mcp-connect-2', 'MCP_LINEAR_TOKEN');
    await byName('MCP サーバー', 'linear').waitFor();
    await panel.locator('#provider-oauth').getByRole('button', { name: '閉じる' }).click();
    await oss.getByRole('button', { name: '再接続' }).click();
    await authorize('mcp-reconnect', 'MCP_ATLASSIAN_OSS_TOKEN');
    await page.waitForFunction(() => !document.querySelector('#provider-list').innerText.includes('再認可が必要'));
    check(true, '再接続 restores the revoked grant');
    await panel.locator('#provider-oauth').getByRole('button', { name: '閉じる' }).click();
    await page.selectOption('#provider-profile', 'iwato-github');

    // Claude Code's sign-in: on the PC the fake's page comes back to the
    // loopback listener; on a phone the second link ends on a page that
    // shows CODE#STATE, which is pasted.
    await page.selectOption('#provider-profile', 'iwato-claude-subscription');
    check((await page.locator('#provider-submit').innerText()) === 'Claude にログイン' && (await page.innerText('#provider-note')).includes('api.anthropic.com'), 'the Claude sign-in profile takes no value');
    await page.click('#provider-submit');
    {
      const box = panel.locator('#provider-oauth');
      const link = box.getByRole('link', { name: phone ? 'スマホなどでログイン (コードを貼る)' : 'Claude でログイン' });
      await link.waitFor();
      check(await panel.locator('.login-body').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the Claude flow does not scroll the panel sideways');
      await shot('claude-waiting.png');
      const popupP = page.waitForEvent('popup');
      await link.click();
      const popup = await popupP;
      await popup.click('#approve');
      if (phone) {
        const code = await popup.locator('#code').innerText();
        await popup.close();
        await box.locator('.provider-paste input').fill(code);
        // The flow is polled every 1.5 s: the pasted code stays.
        await page.waitForTimeout(3500);
        check(await box.locator('.provider-paste input').inputValue() === code, 'the pasted code stays while the flow is polled');
        await box.locator('.provider-paste').getByRole('button', { name: '送る' }).click();
      } else {
        await popup.locator('text=Iwato の画面に戻って').waitFor();
        await popup.close();
      }
      await box.locator('.provider-oauth-status', { hasText: '接続しました' }).waitFor({ timeout: 15000 });
      check((await box.innerText()).includes('ゲートウェイが更新しています') && !/fake-(access|refresh)/.test(await page.content()), 'Claude: done, refreshed, no token on the page');
      await shot('claude-done.png');
      await byName('Claude Code', 'claude-subscription').waitFor();
      check(true, 'the Claude provider is listed');
      await box.getByRole('button', { name: '閉じる' }).click();
    }
    // Codex's ChatGPT sign-in: a device code entered at the fake's page.
    await page.selectOption('#provider-profile', 'iwato-codex-subscription');
    check((await page.locator('#provider-submit').innerText()) === 'ChatGPT でログイン' && /\bchatgpt\.com\b/.test(await page.innerText('#provider-note')), 'the Codex sign-in profile takes no value');
    await page.click('#provider-submit');
    {
      const box = panel.locator('#provider-oauth');
      const link = box.getByRole('link', { name: 'OpenAI でコードを入力' });
      await link.waitFor();
      const code = await box.locator('.provider-user-code').innerText();
      check(/^[A-Z0-9-]+$/.test(code) && await panel.locator('.login-body').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the Codex flow shows the code without scrolling sideways');
      await shot('codex-waiting.png');
      const popupP = page.waitForEvent('popup');
      await link.click();
      const popup = await popupP;
      await popup.click('#approve');
      await popup.close();
      await box.locator('.provider-oauth-status', { hasText: '接続しました' }).waitFor({ timeout: 15000 });
      check(!/fake-(access|refresh)/.test(await page.content()), 'Codex: done, no token on the page');
      await byName('Codex', 'codex-subscription').waitFor();
      check(true, 'the Codex provider is listed');
      await box.getByRole('button', { name: '閉じる' }).click();
    }
    await page.keyboard.press('Escape');
    check(await panel.isHidden(), 'Escape closes the providers');

    // The create form's picker.
    await menu('#create-button');
    await page.locator('#create-providers select[data-profile=iwato-github]').waitFor();
    const options = await page.locator('#create-providers select[data-profile=iwato-github]').locator('option').allInnerTexts();
    check(options.join(',') === 'なし,github-personal,github-work', 'the create form offers one GitHub provider at most (' + options.join(', ') + ')');
    await page.locator('#create-providers select[data-profile=iwato-github]').selectOption('github-work');
    const mcpSelects = page.locator('#create-providers select[data-profile=iwato-mcp]');
    check(await mcpSelects.count() === 4 && (await mcpSelects.nth(1).locator('option').allInnerTexts()).length === 2, 'the create form offers each MCP server on its own');
    // The presets: defaults, what a preset requires, and its rules behind 詳細.
    const preset = (id) => page.locator('#create-presets input[data-preset=' + id + ']');
    check(await page.locator('#create-presets input[type=radio]').count() === 0 && await preset('packages').isChecked() && await preset('tools').isChecked() && await preset('agents').isChecked() && !(await preset('research').isChecked()) && !(await preset('antigravity').isChecked()), 'packages, tools and agents start checked, references and the Antigravity CLI not');
    await preset('tools').uncheck();
    check(!(await preset('agents').isChecked()), 'unchecking tool installs unchecks the agents');
    await preset('agents').check();
    check(await preset('tools').isChecked(), 'checking the agents checks tool installs');
    const rows = page.locator('#create-presets .create-preset-line');
    check(await rows.evaluateAll((list) => list.every((el) => el.offsetHeight < 40)), 'each preset is one line');
    const details = page.locator('#create-presets .create-preset').first().locator('.create-preset-details');
    check(await details.isHidden(), 'the details start closed');
    // The CPU limit: a slider up to the engine's CPUs (the fake's docker info: 16), all of them being none.
    const cpus = page.locator('#create-panel').getByLabel('CPU の上限');
    const cpusShown = () => page.locator('#create-cpus-value').innerText();
    check(await cpus.isVisible() && await cpus.getAttribute('max') === '16' && await cpus.inputValue() === '16' && await cpusShown() === '制限なし' && await page.locator('#create-recreate-note').isVisible(), 'the create form offers the CPU limit up to the engine\'s CPUs, none at first');
    await cpus.press('Home');
    for (let i = 0; i < 3; i++) await cpus.press('ArrowRight');
    check(await cpusShown() === '4 / 16 コア', 'the slider shows the limit (' + await cpusShown() + ')');
    await shot('create-form.png');
    await cpus.press('End');
    check(await cpusShown() === '制限なし', 'all the CPUs is no limit');
    await shot('create-form-cpus-none.png');
    // The memory limit starts at three quarters of the engine's (the fake's: 32 GB).
    const memory = page.locator('#create-panel').getByLabel('メモリの上限');
    const memoryShown = await page.locator('#create-memory-value').innerText();
    check(await memory.isVisible() && await memory.getAttribute('max') === '32' && await memory.inputValue() === '24' && memoryShown === '24 / 32 GB', 'the create form offers the memory limit at three quarters of the engine\'s (' + memoryShown + ')');
    await page.locator('#create-presets .create-preset-more').first().click();
    const allowed = await details.innerText();
    check(await details.isVisible() && /registry\.npmjs\.org:443/.test(allowed) && /POST \/-\/npm\/v1\/security\/advisories\/bulk/.test(allowed), 'the details list the rules: ' + allowed.slice(0, 80));
    check(await details.evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the details fit the width');
    await shot('create-form-details.png');
    check(await page.locator('#create-panel').evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the create form does not scroll sideways');
    await shot('create-providers.png');
    await page.keyboard.press('Escape');
    check(await page.locator('#create-panel').isHidden(), 'Escape closes the create form');

    // A running sandbox: attach, the restart choice, 再起動待ち.
    const start = card.getByRole('button', { name: '起動' });
    if (await start.isVisible() && await start.isEnabled()) { await start.click(); }
    await card.locator('.badge[data-state=running]').waitFor();
    const openPanel = async () => {
      await card.getByRole('button', { name: 'その他の操作' }).click();
      await card.getByRole('menuitem', { name: 'プロバイダー' }).click();
    };
    // One side panel at a time: delete opens over providers, not under it.
    await openPanel();
    await card.getByRole('button', { name: 'その他の操作' }).click();
    await card.getByRole('menuitem', { name: '削除' }).click();
    check(await card.locator('.delete-panel').isVisible() && await card.locator('.provider-panel').isHidden(), 'opening delete closes the provider panel');
    await card.locator('.delete-panel').getByRole('button', { name: '閉じる' }).click();
    await openPanel();
    const side = card.locator('.provider-panel');
    await side.locator('.provider-row').first().waitFor();
    check(await side.locator('.provider-row', { hasText: 'github-work' }).getByRole('button', { name: '付ける' }).isDisabled(), 'a second GitHub provider cannot be attached');
    // Each MCP server has its own variable: a sandbox takes both.
    for (const name of ['board', 'linear']) {
      await side.locator('.provider-row', { hasText: name }).getByRole('button', { name: '付ける' }).click();
      await side.locator('.restart-choice').waitFor({ timeout: 3000 });
      await side.getByRole('button', { name: 'あとで' }).click();
      await side.locator('.provider-row', { hasText: name }).getByRole('button', { name: '外す' }).waitFor();
    }
    check(true, 'two MCP servers are attached to one sandbox');
    for (const name of ['board', 'linear']) {
      await side.locator('.provider-row', { hasText: name }).getByRole('button', { name: '外す' }).click();
      await side.locator('.restart-choice').waitFor({ timeout: 3000 });
      await side.getByRole('button', { name: 'あとで' }).click();
      await side.locator('.provider-row', { hasText: name }).getByRole('button', { name: '付ける' }).waitFor();
    }
    // A provider of a profile Iwato does not ship (OpenShell's CLI, or
    // one Iwato removed) is under その他 and can be attached and detached.
    const other = side.locator('.volume-group', { has: page.locator('h3', { hasText: 'その他' }) }).locator('.provider-row', { hasText: 'openai' });
    await other.getByRole('button', { name: '付ける' }).click();
    await side.locator('.restart-choice').waitFor({ timeout: 3000 });
    await side.getByRole('button', { name: 'あとで' }).click();
    await other.getByRole('button', { name: '外す' }).click();
    await side.locator('.restart-choice').waitFor({ timeout: 3000 });
    await side.getByRole('button', { name: 'あとで' }).click();
    await other.getByRole('button', { name: '付ける' }).waitFor();
    check(true, 'a provider of another profile is attached and detached from the card');
    // The fake policy allows api.anthropic.com uninspected (L4): the
    // attach is refused with the rule named; the fix removes it.
    await side.locator('.provider-row', { hasText: /^claude(?!-)/ }).getByRole('button', { name: '付ける' }).click();
    const conflict = side.locator('.conflict-choice');
    await conflict.waitFor();
    check((await conflict.innerText()).includes('規則 allow_api_anthropic_com_443: api.anthropic.com:443 (L4-only)'), 'an uninspected rule for the credential is named');
    check(await side.locator('.provider-row', { hasText: /^claude(?!-)/ }).getByRole('button', { name: '付ける' }).isVisible(), 'nothing is attached before the fix');
    await shot('attach-conflict.png');
    const attachedAt = Date.now();
    await conflict.getByRole('button', { name: 'この宛先を規則から外して付ける' }).click();
    await side.locator('.restart-choice').waitFor({ timeout: 3000 });
    check(Date.now() - attachedAt < 3000, 'attaching answers without waiting for the sandbox (' + (Date.now() - attachedAt) + ' ms)');
    // The message follows the restart choice, after the list is read again.
    check(await side.getByText('claude を付けました').waitFor({ timeout: 5000 }).then(() => true, () => false), 'attaching says so');
    const applyingTag = side.locator('.provider-row', { hasText: /^claude(?!-)/ }).locator('.tag-applying');
    check(await applyingTag.isVisible() && (await applyingTag.innerText()) === '反映待ち', 'the card shows 反映待ち until the sandbox applies it');
    await shot('attach-restart.png');
    await applyingTag.waitFor({ state: 'detached', timeout: 15000 });
    check(true, '反映待ち goes once the sandbox applied it');
    await shot('attach-applied.png');
    await side.getByRole('button', { name: 'あとで' }).click();
    const badge = card.locator('.badge-restart');
    check(await badge.isVisible(), 'あとで leaves the card marked 再起動待ち');
    await page.keyboard.press('Escape');
    check(await side.isHidden(), 'Escape closes the card\'s providers');
    await page.locator('#sandbox-nav .nav-sandbox.active + .term-tabs .term-tab .term-provider').first().waitFor({ state: 'attached' });
    check(await card.locator('.term-notice[data-kind=provider]').isVisible(), 'the main terminal says it lacks the change');
    await shot('restart-pending.png');
    // A new terminal has the change.
    if (phone) await page.click('#nav-current');
    await page.locator('#sandbox-nav .nav-sandbox.active + .term-tabs .term-add').click();
    await page.waitForTimeout(800);
    check(await page.locator('#sandbox-nav .nav-sandbox.active + .term-tabs .term-tab').nth(1).locator('.term-provider').count() === 0, 'a terminal opened after the change is not marked');

    await page.reload();
    await card.waitFor();
    await card.locator('.badge-restart').waitFor();
    check(true, '再起動待ち survives a reload');
    await shot('restart-pending-reload.png');

    // 今すぐ再起動 closes the panel and shows the restart on the terminal;
    // a stop the server refuses is said on the card, 再起動待ち stays.
    await openPanel();
    await side.locator('.provider-row', { hasText: /^claude(?!-)/ }).getByRole('button', { name: '外す' }).click();
    await side.locator('.restart-choice').waitFor();
    await page.route('**/api/sandboxes/*/stop', (route) => route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ error: 'fake stop refused' }) }), { times: 1 });
    await side.getByRole('button', { name: '今すぐ再起動' }).click();
    await card.locator('.card-message', { hasText: '再起動できませんでした: fake stop refused' }).waitFor({ timeout: 15000 });
    check(await side.isHidden() && await badge.isVisible() && (await card.locator('.terminal-surface').getAttribute('data-restarting')) === 'false', 'a failed restart closes the panel, says why on the card and keeps 再起動待ち');
    await shot('restart-failed.png');
    // Then it goes through stopping and starting to running, with the old
    // screen and the connection's state hidden until the terminal is back.
    await card.locator('.badge').first().evaluate((el) => {
      window.badgeStates = [];
      window.restartShown = [];
      const surface = el.closest('.terminal-card').querySelector('.terminal-surface');
      new MutationObserver(() => {
        window.badgeStates.push(el.dataset.state);
        if (surface.dataset.restarting === 'true') window.restartShown.push(surface.querySelector('.terminal-placeholder').innerText.replace(/\s+/g, ' ') + ' | label hidden: ' + surface.querySelector('.connection-label').hidden);
      }).observe(el, { attributes: true, attributeFilter: ['data-state'] });
    });
    await openPanel();
    await side.locator('.provider-row', { hasText: /^claude(?!-)/ }).getByRole('button', { name: '付ける' }).click();
    await side.locator('.restart-choice').waitFor();
    await side.getByRole('button', { name: '今すぐ再起動' }).click();
    check(await side.isHidden(), '今すぐ再起動 closes the panel');
    await card.locator('.connection-label[data-state=connected]').waitFor({ state: 'attached', timeout: 15000 });
    await card.locator('.terminal-surface[data-restarting=false]').waitFor({ timeout: 15000 });
    await badge.waitFor({ state: 'hidden' });
    const all = (await page.evaluate(() => window.badgeStates)).filter((v, i, a) => v !== a[i - 1]);
    const states = all.slice(all.indexOf('stopping'));
    const order = ['stopping', 'starting', 'running'].map((v) => states.indexOf(v));
    check(order.every((v, i) => v >= 0 && (i === 0 || v > order[i - 1])), '今すぐ再起動 goes through stopping, starting, running (' + all.join(' → ') + ')');
    const shown = await page.evaluate(() => window.restartShown);
    check(shown.length > 0 && shown.every((v) => v.includes('再起動しています') && v.endsWith('label hidden: true')), 'the terminal says it restarts, without the connection state (' + shown.join(' / ') + ')');
    check(!(await badge.isVisible()) && await card.locator('.badge[data-state=running]').isVisible() && await card.locator('.terminal-placeholder').isHidden(), '今すぐ再起動 restarts, clears 再起動待ち and shows the terminal');
    await shot('restarted.png');
    if (phone) await page.click('#nav-current');
    await page.locator('#sandbox-nav .nav-sandbox.active + .term-tabs .term-add').click();
    await page.waitForTimeout(800);
    check(await page.locator('#sandbox-nav .nav-sandbox.active + .term-tabs .term-tab .term-provider').count() === 0 && !(await card.locator('.term-notice[data-kind=provider]').isVisible()), 'after the restart no terminal lacks the change');

    // An endpoint the provider's rule would make ambiguous: a rule auditing
    // api.openai.com, added by hand; attaching openai (a profile with
    // endpoints of its own, which OpenShell composes: it enforces there)
    // is refused with the rule named and the fixes.
    const sandboxName = (await card.locator('.card-title').innerText()).trim();
    const added = await page.evaluate(async (name) => {
      const { csrf } = await (await fetch('/api/session')).json();
      const r = await fetch('/api/sandboxes/' + name + '/policy/add', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        body: JSON.stringify({ rule: 'allow_api_openai_com_443', binaries: ['/usr/bin/curl'], host: 'api.openai.com', ports: [443], rules: [{ method: 'GET', path: '/v1/models' }], audit: true }) });
      return r.status + ' ' + (await r.text());
    }, sandboxName);
    check(added.startsWith('200'), 'an audited rule for api.openai.com is added (' + added + ')');
    const policy = card.locator('.policy-panel');
    if (!(await side.isVisible())) await openPanel();
    const openai = side.locator('.provider-row', { hasText: /^openai/ });
    await openai.getByRole('button', { name: '付ける' }).click();
    await conflict.waitFor();
    const ambText = await conflict.innerText();
    check(ambText.includes('規則 allow_api_openai_com_443: api.openai.com:443') && ambText.includes('検査のモード: allow_api_openai_com_443 は 監査 (audit)、_provider_openai は 遮断 (enforce)'), 'an ambiguous endpoint is named with what differs: ' + ambText);
    // In English (attached again: the list is worded when shown), then in Japanese again.
    await page.evaluate(() => window.IwatoI18n.setPreference('en'));
    await openai.getByRole('button', { name: 'Attach' }).click();
    await conflict.getByRole('button', { name: 'Switch to enforce with the current allowances, and attach' }).waitFor();
    const ambEn = await conflict.innerText();
    check(ambEn.includes('Rule allow_api_openai_com_443: api.openai.com:443 — Mode: audit in allow_api_openai_com_443, enforce in _provider_openai'), 'and in English: ' + ambEn);
    await page.evaluate(() => window.IwatoI18n.setPreference('ja'));
    await openai.getByRole('button', { name: '付ける' }).click();
    await conflict.getByRole('button', { name: '今の許可のまま遮断に切り替えて付ける' }).waitFor();
    check(await conflict.getByRole('button', { name: '今の許可のまま遮断に切り替えて付ける' }).isVisible() && await conflict.getByRole('button', { name: '記録から選んで遮断に切り替える (「ポリシー」タブ)' }).isVisible() && await conflict.getByRole('button', { name: 'この宛先を規則から外して付ける' }).isVisible(), 'it offers to enforce (as is, or from the log) or to remove');
    check(await side.evaluate((el) => el.scrollWidth <= el.clientWidth + 1), 'the conflict does not scroll the panel sideways');
    await conflict.scrollIntoViewIfNeeded();
    await shot('attach-ambiguity.png');
    // From the log: the policy tab, the rule open, what to do next.
    await conflict.getByRole('button', { name: '記録から選んで遮断に切り替える (「ポリシー」タブ)' }).click();
    const done = policy.locator('.proposal-done');
    await done.waitFor();
    await policy.locator('.policy-rule[data-rule=allow_api_openai_com_443] .policy-observed').waitFor({ timeout: 5000 }).catch(() => {});
    check((await done.innerText()).includes('プロバイダー openai をもう一度付けてください') && await policy.locator('.policy-rule[data-rule=allow_api_openai_com_443] .policy-observed').isVisible(), 'the policy tab opens the audited rule with its log and says what to do: ' + (await done.innerText()));
    await shot('attach-ambiguity-policy.png');
    // As is: switched to enforce, then attached.
    await openPanel();
    await openai.getByRole('button', { name: '付ける' }).click();
    await conflict.getByRole('button', { name: '今の許可のまま遮断に切り替えて付ける' }).click();
    await side.locator('.panel-meta', { hasText: 'openai を付けました' }).waitFor();
    check(await openai.getByRole('button', { name: '外す' }).isVisible(), 'switched to enforce, the provider is attached');
    await side.getByRole('button', { name: '閉じる' }).click();
    await card.locator('.card-tab', { hasText: 'ポリシー' }).click();
    await policy.locator('.policy-rule[data-rule=allow_api_openai_com_443]', { hasText: 'api.openai.com:443 · 検査 (遮断)' }).waitFor();
    check(true, 'the rule now enforces, keeping its reads');
    await shot('attach-ambiguity-done.png');

    // Attaching one of Iwato's providers adds its initial rule, bound to it
    // (ADR 0022); detaching takes it out again.
    await openPanel();
    const runpod = side.locator('.provider-row', { hasText: /^runpod/ });
    await runpod.getByRole('button', { name: '付ける' }).click();
    await side.locator('.panel-meta', { hasText: 'runpod を付けました' }).waitFor();
    await side.getByRole('button', { name: '閉じる' }).click();
    await card.locator('.card-tab', { hasText: 'ポリシー' }).click();
    const runpodRule = policy.locator('.policy-rule[data-rule=provider_runpod]');
    await runpodRule.waitFor();
    check((await runpodRule.locator('.policy-src[data-source=provider-host]').innerText()) === 'トークン: runpod', 'the rule is marked with the credential it carries');
    await runpodRule.scrollIntoViewIfNeeded();
    await shot('attach-rules.png');
    await openPanel();
    await runpod.getByRole('button', { name: '外す' }).click();
    await side.locator('.panel-meta', { hasText: 'runpod を外しました' }).waitFor();
    await side.getByRole('button', { name: '閉じる' }).click();
    await card.locator('.card-tab', { hasText: 'ポリシー' }).click();
    await runpodRule.waitFor({ state: 'detached' });
    check(true, 'detaching takes its rule out');
    console.log('screenshots in ' + dir);
  } finally {
    await browser.close();
    server.kill();
  }
  if (failures.length) { console.log(failures.length + ' failed'); process.exit(1); }
})().catch((e) => { console.error(e); process.exit(1); });
