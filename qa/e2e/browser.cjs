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
  const raw = JSON.stringify(result.data);
  check(!raw.includes(password) && !raw.includes(key));
  return result.data;
}

async function submit(page, button, route) {
  const [response] = await Promise.all([
    page.waitForResponse(r => r.url() === origin + '/api/' + route && r.request().method() === 'POST'),
    button.click(),
  ]);
  check(response.status() === 200);
  return response.json();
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
  await menu(page, '[data-page="model"]');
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
      if (url.origin !== origin) { failed = true; return route.abort(); }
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
    stage('login');
    await login(page, 'Owner09');
    const id = await configure(page);
    let thread;
    if (probe) await screenshot(page);
    else ({ page, thread } = await conversation(page, id));
    stage('logout');
    await logout(page);
    stage('isolation');
    await login(page, 'Guest09');
    check((await api(page, 'state')).Profiles.length === 0);
    await api(page, 'profiles/models', { ID: id }, 404);
    if (!probe) {
      await api(page, 'chat/read', thread, 404);
      check((await api(page, 'chat/list')).Threads.length === 0);
      check(!await page.locator('#chat').evaluate((el, answer) => el.textContent.includes(answer), answer));
    }
    await logout(page);
    check(!failed);
    await context.close();
  } finally {
    await browser.close();
  }
}

run().then(() => stage('done')).catch(() => { process.exitCode = 1; });
