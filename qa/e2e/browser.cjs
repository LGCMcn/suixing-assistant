'use strict';

// stdout is a fixed vocabulary consumed by Go. Never print browser exceptions or request data.
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');
const [mode, device] = process.argv.slice(2);
const probe = mode === 'probe';
const phone = device === 'phone';
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const { origin, endpoint, model, key, password, first, answer, stop, drop } = input;
const label = '离线测试连接';
const stage = name => process.stdout.write(name + '\n');

function check(ok) {
  if (!ok) throw new Error('check failed');
}

function checkedData(data) {
  const raw = JSON.stringify(data);
  check(!raw.includes(password) && !raw.includes(key));
  return data;
}

async function api(page, route, body = {}, expected = 200) {
  const result = await page.evaluate(async ({ route, body }) => {
    const response = await fetch('/api/' + route, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Assistant': 'settings-v1' },
      body: JSON.stringify(body),
    });
    return { status: response.status, data: await response.json() };
  }, { route, body });
  check(result.status === expected);
  return checkedData(result.data);
}

async function posted(page, route) {
  const response = await page.waitForResponse(r =>
    r.url() === origin + '/api/' + route && r.request().method() === 'POST');
  check(response.status() === 200);
  return checkedData(await response.json());
}

async function submit(page, button, route) {
  const [data] = await Promise.all([posted(page, route), button.click()]);
  return data;
}

async function menu(page, selector) {
  const item = page.locator(selector).first();
  if (!await item.isVisible()) {
    const toggle = page.getByRole('button', { name: /菜单|打开导航|更多选项/ }).first();
    if (await toggle.isVisible()) await toggle.click();
  }
  await item.click();
}

async function login(page, name) {
  await page.locator('#username').fill(name);
  await page.locator('#password').fill(password);
  await submit(page, page.locator('#submit-auth'), 'login');
  await page.locator('#app').waitFor();
  check((await api(page, 'state')).User.Name === name);
}

async function androidPackage(page) {
  stage('download');
  const box = page.locator('#install-auth');
  await box.waitFor();
  const pkg = (await api(page, 'state')).Android;
  const expected = Buffer.from('PK\x03\x04offline-android-payload');
  check(pkg.Size === expected.length);
  check(pkg.SHA256 === require('node:crypto').createHash('sha256').update(expected).digest('hex'));
  check((await box.textContent()).includes(pkg.SHA256));
  check(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
  const [download] = await Promise.all([
    page.waitForEvent('download'), box.getByRole('link', { name: /下载 Android 安装包/ }).click(),
  ]);
  try {
    check(download.suggestedFilename() === 'suixing.apk');
    check((await fs.promises.readFile(await download.path())).equals(expected));
  } finally {
    await download.delete();
  }
}

async function logout(page) {
  await menu(page, '#logout');
  await page.locator('#auth').waitFor();
  check((await api(page, 'state')).User === null);
  await api(page, 'profiles/models', {}, 401);
}

async function screenshot(page) {
  stage('screenshot');
  const { width } = page.viewportSize();
  check(await page.evaluate(({ width, key, password }) => {
    const text = document.body.innerText;
    return document.documentElement.scrollWidth <= width + 1 &&
      !text.includes(password) && !text.includes(key) &&
      !document.querySelector('dialog[open]');
  }, { width, key, password }));
  if (process.env.E2E_SCREEN_DIR) {
    const file = path.join(process.env.E2E_SCREEN_DIR, mode + '-' + device + '.png');
    await page.screenshot({
      path: file, animations: 'disabled', fullPage: true,
      mask: [page.locator('input:visible,textarea:visible,[contenteditable]:visible')],
    });
  }
}

async function configure(page) {
  stage('configure');
  if (probe) {
    // probe.js populates the panel but replaces the shell that normally opens it.
    await page.locator('#profiles').evaluate(panel => { panel.hidden = false; });
    await page.locator('#intro').filter({ hasText: '页面脚本为测试替身' }).waitFor();
  } else {
    await menu(page, '[data-page="model"]');
  }
  await page.locator('#new').click();
  await page.locator('#provider').selectOption('custom');
  await page.locator('#label').fill(label);
  await page.locator('#protocol').selectOption('chat');
  await page.locator('#endpoint').fill(endpoint);
  await page.locator('#secret').fill(key);
  await page.locator('#models').fill('offline-manual');
  const saved = await submit(page, page.locator('#save-profile'), 'profiles/save');
  check(saved.ID);
  await page.locator('#editor').waitFor({ state: 'hidden' });

  stage('discover');
  const list = page.locator('#list');
  await list.getByText(label, { exact: false }).first().waitFor();
  const edit = list.getByRole('button', { name: /编辑|修改|管理|设置/ });
  await (await edit.count() ? edit.first() : list.getByRole('button').first()).click();
  const remote = await submit(page, page.locator('#discover'), 'profiles/models');
  check(remote.Models.length === 1 && remote.Models[0] === model && !remote.More);
  await page.locator('#remote-model').selectOption(model);
  await page.locator('#include').click();
  check((await page.locator('#models').inputValue()).includes(model));
  check((await submit(page, page.locator('#save-profile'), 'profiles/save')).ID === saved.ID);
  await page.locator('#editor').waitFor({ state: 'hidden' });

  stage('select');
  const selected = s => s.Profiles.some(p => p.ID === saved.ID && p.CanList && p.Default &&
    p.Protocol === 'chat' && p.Endpoint === endpoint && p.Models.includes(model) && p.Selected === model);
  if (!selected(await api(page, 'state'))) {
    await page.locator('#switch').click();
    const option = page.locator('#options button').filter({ hasText: model }).first();
    await submit(page, option, 'profiles/select');
    await page.locator('#picker').waitFor({ state: 'hidden' });
  }
  check(selected(await api(page, 'state')));
  await page.locator('#profiles').getByText(model, { exact: false }).first().waitFor();
  return saved.ID;
}

async function send(page, text) {
  const chat = page.locator('#chat');
  const editor = chat.locator('textarea:visible, [contenteditable=true]:visible, input[type=text]:visible').last();
  await editor.fill(text);
  const sent = await submit(page, chat.getByRole('button', { name: /发送|^send$/i }).last(), 'chat/send');
  check(sent.ThreadID && sent.TurnID);
  return sent;
}

async function expectText(page, text, count) {
  await page.waitForFunction(({ text, count }) => {
    const root = document.querySelector('#chat');
    return root && root.innerText.split(text).length - 1 === count;
  }, { text, count });
}

async function expectTerminal(page, sent, status, text) {
  let version = 0;
  const deadline = Date.now() + 15000;
  do {
    const { Turn } = await api(page, 'chat/watch', {
      ID: sent.ThreadID, TurnID: sent.TurnID, Version: version,
    });
    check(Turn.ID === sent.TurnID && Turn.Version >= 1 && Turn.Version >= version);
    if (Turn.Status !== 'running') {
      check(Turn.Status === status && Turn.Answer === text);
      return;
    }
    version = Turn.Version;
  } while (Date.now() < deadline);
  throw new Error('watch timed out');
}

async function openHistory(page, title, count) {
  const root = page.locator('#chat');
  await root.waitFor();
  const entry = root.getByText(title, { exact: true }).filter({ visible: true }).first();
  const history = root.getByRole('button', { name: /历史|会话列表|对话列表/ }).first();
  if (!await entry.isVisible() && await history.isVisible()) await history.click();
  // Some shells automatically restore the last thread. Others open a blank draft.
  const restored = root.getByText(answer, { exact: false }).filter({ visible: true }).first();
  await entry.or(restored).first().waitFor();
  if (!await restored.isVisible()) await entry.click();
  await expectText(page, answer, count);
}

async function conversation(page, profileID) {
  stage('send');
  await menu(page, '[data-page="chat"]');
  const start = await send(page, '第一轮');
  const thread = { ID: start.ThreadID };
  await expectText(page, answer, 1);
  await expectTerminal(page, start, 'done', answer);
  stage('history');
  const read = await api(page, 'chat/read', thread);
  check(read.Thread.ProfileID === profileID && read.Thread.Model === model &&
    read.Turns.length === 1 && read.Turns[0].ID === start.TurnID &&
    read.Turns[0].Status === 'done' && read.Turns[0].Answer === answer);
  await page.reload();
  await openHistory(page, read.Thread.Title, 1);

  stage('stop');
  const paused = await send(page, stop);
  check(paused.ThreadID === thread.ID);
  await expectText(page, first, 2);
  const btn = page.locator('#chat').getByRole('button', { name: /停止|中止|取消生成|^stop$/i }).last();
  await submit(page, btn, 'chat/stop');
  await expectTerminal(page, paused, 'stopped', first);

  stage('offline');
  const pending = await send(page, drop);
  check(pending.ThreadID === thread.ID);
  await expectText(page, first, 3);
  const context = page.context();
  await context.setOffline(true);
  check(await page.evaluate(() => fetch('/style.css', { cache: 'no-store' }).then(() => false, () => true)));
  await page.close();
  stage('resume'); // Go releases the second SSE chunk only after this page is gone.
  stage('restore');
  await context.setOffline(false);
  page = await context.newPage();
  await page.goto(origin);
  await openHistory(page, read.Thread.Title, 2);
  await expectTerminal(page, pending, 'done', answer);
  const after = await api(page, 'chat/read', thread);
  check(after.Turns.length === 3 && after.Turns[1].ID === paused.TurnID &&
    after.Turns[1].Status === 'stopped' && after.Turns[2].ID === pending.TurnID &&
    after.Turns[2].Status === 'done' && after.Turns[2].Answer === answer);
  await screenshot(page);
  return { page, thread };
}

async function openLibrary(page) {
  const [memories, files] = await Promise.all([
    posted(page, 'memory/list'), posted(page, 'files/list'), menu(page, '[data-page="library"]'),
  ]);
  return { memories: memories.Items, files: files.Items };
}

async function readLibrary(page, { memoryID, text, fileID, name, size }) {
  stage('library-read');
  const { memories, files } = await openLibrary(page);
  check(memories.length === 1 && memories[0].ID === memoryID && memories[0].Text === text);
  check(files.length === 1 && files[0].ID === fileID && files[0].Name === name && files[0].Size === size);
  const root = page.locator('#library');
  await root.getByText(text, { exact: true }).waitFor();
  await root.getByText(name, { exact: true }).waitFor();
}

async function library(page) {
  stage('memory');
  const text = '离线偏好：请先列出要点。';
  const name = '离线笔记.txt';
  const buffer = Buffer.from('本机附件\n第二行 123\n');
  const root = page.locator('#library');
  const dialog = root.getByRole('dialog');
  await openLibrary(page);
  await root.getByRole('button', { name: '新建记忆' }).click();
  await dialog.getByRole('textbox').fill(text);
  const memory = await submit(page, dialog.getByRole('button', { name: '保存' }), 'memory/save');
  check(memory.ID);
  await root.getByText(text, { exact: true }).waitFor();

  stage('upload');
  const [picker] = await Promise.all([
    page.waitForEvent('filechooser'), root.getByRole('button', { name: '上传附件' }).click(),
  ]);
  const [file] = await Promise.all([
    posted(page, 'files/put'), picker.setFiles({ name, mimeType: 'text/plain', buffer }),
  ]);
  check(file.ID);
  await root.getByText(name, { exact: true }).waitFor();

  stage('library-read');
  // Leave the library via a draft, then verify a fresh mount reads both stored records.
  await root.getByRole('button', { name: '带入聊天' }).click();
  check(await page.locator('#chat').getByRole('textbox', { name: '输入消息' }).inputValue() === text);
  const saved = { memoryID: memory.ID, text, fileID: file.ID, name, size: buffer.length };
  await readLibrary(page, saved);
  const row = root.getByRole('article').filter({ hasText: name });
  const preview = row.getByRole('button', { name: '预览' });
  for (const escape of [true, false]) {
    const read = await submit(page, preview, 'files/read');
    check(read.Name === name && read.Data === buffer.toString('base64'));
    check(await dialog.locator('pre').textContent() === buffer.toString());
    if (escape) await page.keyboard.press('Escape');
    else await dialog.getByRole('button', { name: '关闭' }).click();
    await dialog.waitFor({ state: 'hidden' });
    check(await preview.evaluate(el => el === document.activeElement));
  }

  stage('download');
  const [download] = await Promise.all([
    page.waitForEvent('download'), row.getByRole('button', { name: '下载' }).click(),
  ]);
  try {
    check(download.suggestedFilename() === name);
    check((await fs.promises.readFile(await download.path())).equals(buffer));
  } finally {
    await download.delete();
  }
  return saved;
}

async function libraryIsolation(page, { fileID, text, name }) {
  stage('library-isolation');
  // The guest has no model, so the composer is hidden. Check its value as well.
  check(await page.locator('#chat textarea[aria-label="输入消息"]').inputValue() === '');
  const { memories, files } = await openLibrary(page);
  check(memories.length === 0 && files.length === 0);
  const root = page.locator('#library');
  await root.getByText(/^还没有记忆/).waitFor();
  await root.getByText(/^还没有附件/).waitFor();
  const content = await root.textContent();
  check(!content.includes(text) && !content.includes(name));
  await api(page, 'files/read', { ID: fileID }, 404);
}

async function disabledJobs(page, admin) {
  stage('jobs');
  const [config, history] = await Promise.all([
    posted(page, 'jobs/config'), posted(page, 'jobs/list'), menu(page, '[data-page="jobs"]'),
  ]);
  check(config.Enabled === false && config.Admin === admin && history.Items.length === 0);
  if (admin) check(config.DailyFen === 100 && config.UsedFen === 0);
  const root = page.locator('#jobs');
  await root.getByText('执行已禁用', { exact: true }).waitFor();
  await root.getByText(admin ? /云端任务默认关闭/ : /仅管理员可执行付费任务/).waitFor();
  await root.getByText('暂无云端任务。').waitFor();
  await root.getByRole('textbox', { name: '运行命令' }).fill('echo offline');
  check(await root.locator('[data-review]').isDisabled());
  check(await root.locator('[data-confirm]').isDisabled());
  check(!await root.locator('dialog').isVisible());
}

async function simulatedBudget(page) {
  stage('tasks');
  await menu(page, '[data-page="tasks"]');
  const root = page.locator('#tasks');
  await root.getByText('离线演示 · 不计费').waitFor();
  await root.getByRole('button', { name: '超出预算' }).click();
  await root.getByRole('button', { name: '模拟预算检查' }).click();
  await root.getByText('已拦截', { exact: true }).waitFor();
  await root.getByText('未创建', { exact: true }).waitFor();
  await root.getByText('模拟累计 ¥0.00').waitFor();
}

async function run() {
  check(['probe','web'].includes(mode) && ['desktop','phone'].includes(device));
  check(/^http:\/\/127\.0\.0\.1:\d+$/.test(origin));
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_PATH, headless: true,
    args: [
      '--disable-background-networking', '--disable-component-update', '--disable-sync',
      '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
      '--proxy-server=' + origin, '--proxy-bypass-list=127.0.0.1',
      '--force-webrtc-ip-handling-policy=disable_non_proxied_udp',
    ],
  });
  try {
    const context = await browser.newContext({
      viewport: phone ? { width: 390, height: 844 } : { width: 1366, height: 900 },
      isMobile: phone, hasTouch: phone, locale: 'zh-CN', serviceWorkers: 'block',
    });
    context.setDefaultTimeout(8500);
    let failed = false;
    context.on('page', p => {
      p.on('pageerror', () => { failed = true; });
      p.on('dialog', d => d.accept());
    });
    await context.routeWebSocket('**/*', ws => { failed = true; return ws.close(); });
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      const jobWrite = url.pathname.startsWith('/api/jobs/') &&
        !['/api/jobs/config', '/api/jobs/list'].includes(url.pathname);
      if (url.origin !== origin || jobWrite) { failed = true; return route.abort(); }
      if (probe && url.pathname === '/app.js') {
        return route.fulfill({ path: path.join(__dirname, 'probe.js'), contentType: 'text/javascript' });
      }
      return route.continue();
    });

    stage('assets');
    let page = await context.newPage();
    check((await page.goto(origin)).ok());
    if (!probe) {
      check(await page.evaluate(() => !!(window.SuiChat?.mount && window.SuiProfiles?.mount &&
        document.querySelector('#chat') && document.querySelector('[data-page="chat"]'))));
    }
    if (!probe) await androidPackage(page);
    stage('login');
    await login(page, 'Owner09');
    if (!probe) {
      await menu(page, '[data-page="account"]');
      await page.locator('#install-account a[href="/download/suixing.apk"]').waitFor();
    }
    const id = await configure(page);
    let thread, saved;
    if (probe) await screenshot(page);
    else {
      ({ page, thread } = await conversation(page, id));
      await simulatedBudget(page);
      await disabledJobs(page, true);
      saved = await library(page);
    }
    stage('logout');
    await logout(page);
    if (!probe) {
      await api(page, 'memory/list', {}, 401);
      await api(page, 'files/read', { ID: saved.fileID }, 401);
    }
    stage('isolation');
    await login(page, 'Guest09');
    check((await api(page, 'state')).Profiles.length === 0);
    await api(page, 'profiles/models', { ID: id }, 404);
    if (!probe) {
      await api(page, 'chat/read', thread, 404);
      check((await api(page, 'chat/list')).Threads.length === 0);
      check(!await page.locator('#chat').evaluate((el, answer) => el.textContent.includes(answer), answer));
      await libraryIsolation(page, saved);
      await disabledJobs(page, false);
    }
    stage('logout');
    await logout(page);
    if (!probe) {
      // Empty guest lists must not pass just because logout discarded the owner's data.
      stage('login');
      await login(page, 'Owner09');
      await readLibrary(page, saved);
      stage('logout');
      await logout(page);
    }
    check(!failed);
    await context.close();
  } finally {
    await browser.close();
  }
}

run().then(() => stage('done')).catch(() => { process.exitCode = 1; });
