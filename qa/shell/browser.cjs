// Build the current Go package first. Usage: node qa/shell/browser.cjs <binary> <temporary directory>
'use strict';
const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const fs = require('node:fs');
const net = require('node:net');
const path = require('node:path');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { setTimeout: delay } = require('node:timers/promises');

const binary = fs.realpathSync(process.argv[2]);
const temporary = fs.realpathSync(process.argv[3]);
process.env.TMPDIR = process.env.TEMP = process.env.TMP = temporary;
const { chromium } = require('playwright');
const capture = path.join(temporary, 'screens');
fs.mkdirSync(capture, { recursive: true });
const random = () => randomBytes(24).toString('hex');
const admin = '本地管理员';
const member = '受邀用户';
const visitor = '自由注册';
const viewports = { desktop: { width: 1366, height: 900 }, mobile: { width: 390, height: 844 } };

async function service() {
  const root = fs.mkdtempSync(path.join(temporary, 'local-'));
  const probe = net.createServer();
  probe.listen(0, '127.0.0.1');
  await once(probe, 'listening');
  const port = String(probe.address().port);
  await new Promise(resolve => probe.close(resolve));
  const origin = 'http://127.0.0.1:' + port;
  const keys = path.join(root, 'keys');
  const setup = path.join(keys, 'initialize.txt');
  const child = spawn(binary, [], {
    cwd: root, windowsHide: true, stdio: 'ignore',
    env: {
      ...process.env, PORT: port, PUBLIC_ORIGIN: origin, MODEL_ALLOWLIST: '',
      KEY_DIR: keys, DATA_DIR: path.join(root, 'data')
    }
  });
  const stopped = once(child, 'close');
  const stop = async () => {
    if (child.exitCode === null) child.kill();
    await stopped;
    // Only remove this run's ephemeral directory, after the service has released its database.
    if (path.dirname(root) === temporary && path.basename(root).startsWith('local-')) {
      fs.rmSync(root, { recursive: true, force: true, maxRetries: 4 });
    }
  };
  try {
    for (let i = 0; i < 200; i++) {
      if (child.exitCode !== null) break;
      if (fs.existsSync(setup)) {
        const res = await fetch(origin, { redirect: 'error' }).catch(() => null);
        if (res?.ok) return { origin, setup, stop };
      }
      await delay(75);
    }
    throw new Error('local service failed to start');
  } catch (error) {
    await stop();
    throw error;
  }
}

// Four optional scripts are either missing or supplied by fixtures, independent of merge order.
function profilesFixture() {
  window.trace = [];
  window.SuiProfiles = {
    mount(kind, ctx) {
      window.trace.push('profiles:' + kind);
      window.ctx = ctx;
      document.getElementById('heading').textContent = kind;
    },
    unmount() { window.trace.push('leave:profiles'); }
  };
}
function textFixture() {
  window.SuiText = { render(root, value) { root.textContent = value; } };
}
function chatFixture() {
  window.SuiChat = {
    mount(root, ctx) {
      window.trace.push('chat:' + ctx.state.Profiles.length);
      window.ctx = ctx;
      window.SuiText.render(root, ctx.state.User.Name);
    },
    unmount() { window.trace.push('leave:chat'); }
  };
}
function tasksFixture() {
  window.SuiTasks = {
    mount(root, ctx) {
      window.trace.push('tasks');
      window.ctx = ctx;
      root.textContent = '本地模拟';
    },
    unmount() { window.trace.push('leave:tasks'); }
  };
}
const fixtures = {
  '/profiles.js': profilesFixture, '/text.js': textFixture, '/chat.js': chatFixture, '/tasks.js': tasksFixture
};

const visible = (page, selector) => page.locator(selector).waitFor({ state: 'visible' });
const hidden = (page, selector) => page.locator(selector).waitFor({ state: 'hidden' });
const hasText = (page, selector, text) => page.locator(selector).filter({ hasText: text }).first().waitFor();
const nav = (page, name) => page.click('#menu [data-page="' + name + '"]');
const clickSubmit = page => page.click('#submit-auth');
async function signedIn(page, name) {
  await hasText(page, '#who', name);
  await visible(page, '#menu [data-page="chat"][aria-current="page"]');
  assert.equal(await page.isVisible('#admin-nav'), name === admin);
  assert.equal(await page.isVisible('#settings-nav'), name === admin);
  await cleared(page);
}
async function cleared(page) {
  assert(await page.evaluate(() =>
    [...document.querySelectorAll('input[type=password], #invite-code')].every(input => input.value === '') &&
    !localStorage.length && !sessionStorage.length
  ), 'sensitive inputs or storage were not cleared');
}
async function signedOut(page) {
  await hasText(page, '#auth-title', '登录');
  await hidden(page, '#app');
  await cleared(page);
  assert(!await page.inputValue('#username'));
  assert(!await page.textContent('#users'));
  assert(!await page.textContent('#who'));
}
async function fillAuth(page, name, password, code = '') {
  await page.fill('#username', name);
  await page.fill('#password', password);
  if (await page.isVisible('#confirm')) await page.fill('#confirm', password);
  if (await page.isVisible('#code')) await page.fill('#code', code);
}
async function login(page, name, password) {
  await fillAuth(page, name, password);
  await clickSubmit(page);
  await signedIn(page, name);
}
async function logout(page) {
  await page.click('#logout');
  await signedOut(page);
}
async function invite(page) {
  await page.click('#make-code');
  await visible(page, '#invite-code');
  await hasText(page, '#invite-expiry', '有效期');
  const code = await page.inputValue('#invite-code');
  assert(code.length > 0);
  return code;
}
async function policy(page, mode) {
  await page.selectOption('#mode', mode);
  const saved = page.waitForResponse(res => res.url().endsWith('/api/admin/policy') && res.ok());
  await page.click('#policy button');
  await saved;
  await hidden(page, '#admin[aria-busy]');
  assert.equal(await page.isVisible('#invites'), mode === 'invite');
}
async function shot(page, file) {
  await cleared(page);
  assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'horizontal overflow');
  await page.evaluate(() => window.scrollTo(0, 0));
  await page.screenshot({ path: path.join(capture, file + '.png') });
}
async function checkMenu(page) {
  assert(await page.evaluate(() => [...document.querySelectorAll('#menu button:not([hidden])')].every(button => {
    const { left, right, height } = button.getBoundingClientRect();
    return left >= 0 && right <= innerWidth && height >= 40 && button.scrollWidth <= button.clientWidth;
  })), 'navigation clipped');
}

async function run(browser, name, viewport) {
  const { origin, setup, stop } = await service();
  const password = random(), oldPassword = random(), newPassword = random(), other = random();
  const errors = [];
  const contexts = [];
  const pass = step => console.log('PASS ' + name + ' ' + step);
  async function open(useFixtures = false) {
    const context = await browser.newContext({
      viewport, locale: 'zh-CN', isMobile: name === 'mobile', hasTouch: name === 'mobile',
      serviceWorkers: 'block'
    });
    contexts.push(context);
    context.setDefaultTimeout(6500);
    context.on('page', p => p.on('pageerror', error => errors.push(error.name)));
    await context.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin !== origin) {
        errors.push('external request');
        return route.abort();
      }
      if (Object.hasOwn(fixtures, url.pathname)) {
        if (!useFixtures) return route.fulfill({ status: 404, body: '' });
        return route.fulfill({ contentType: 'application/javascript', body: '(' + fixtures[url.pathname] + ')()' });
      }
      return route.continue();
    });
    const page = await context.newPage();
    await page.goto(origin);
    return page;
  }

  try {
    const a = await open();
    await hasText(a, '#auth-title', '创建管理员');
    await hidden(a, '#alternate');
    await shot(a, name + '-setup');
    await fillAuth(a, '含 空格', password, random());
    await clickSubmit(a);
    await hasText(a, '#auth-error', '用户名');
    await a.fill('#username', admin);
    await a.fill('#confirm', other);
    await clickSubmit(a);
    await hasText(a, '#auth-error', '不一致');
    await a.fill('#confirm', password);
    await clickSubmit(a);
    await hasText(a, '#auth-error', '初始化码');
    await cleared(a);
    await fillAuth(a, admin, password, fs.readFileSync(setup, 'utf8'));
    const setupResponse = a.waitForResponse(r => r.url().endsWith('/api/setup'));
    await clickSubmit(a);
    assert((await setupResponse).ok());
    await signedIn(a, admin);
    assert(!fs.existsSync(setup));
    await hidden(a, '#tasks-nav');
    await checkMenu(a);
    await visible(a, '#unavailable');
    await a.click('#module-settings');
    await hasText(a, '#module-title', '大模型');
    await a.click('#module-settings');
    await visible(a, '#account');
    pass('setup, validation, missing components, account access');

    await a.route('**/api/state', route => route.abort(), { times: 1 });
    await a.reload();
    await visible(a, '#retry');
    await a.click('#retry');
    await signedIn(a, admin);
    await a.route('**/api/admin/users', route => route.fulfill({
      status: 503, contentType: 'application/json', json: { error: '模拟暂时不可用' }
    }), { times: 1 });
    await nav(a, 'admin');
    await hasText(a, '#users-error', '模拟暂时不可用');
    await a.click('#reload-users');
    await hasText(a, '#users', admin);
    assert.equal(await a.locator('#users button').count(), 0);
    pass('injected state network failure and users 503, recovery against Go');
    const revoked = await invite(a);
    await a.click('#revoke');
    await hidden(a, '#invite-result');
    await cleared(a);
    const b = await open(true);
    await b.click('#alternate');
    await fillAuth(b, member, oldPassword, revoked);
    await clickSubmit(b);
    await hasText(b, '#auth-error', '邀请码无效');
    await cleared(b);
    const code = await invite(a);
    await nav(a, 'account');
    await cleared(a);
    await nav(a, 'admin');
    await hidden(a, '#invite-result');
    await fillAuth(b, member, oldPassword, code);
    await clickSubmit(b);
    await signedIn(b, member);
    await hasText(b, '#chat', member);
    await checkMenu(b);
    const c = await open();
    await c.click('#alternate');
    await fillAuth(c, visitor, other, code);
    await clickSubmit(c);
    await hasText(c, '#auth-error', '邀请码无效');
    await cleared(c);
    pass('invite, revoke, one-time use, clearing and ordinary account permissions');

    await b.evaluate(() => {
      window.saved = window.ctx;
      window.ctx.navigate('admin');
      window.ctx.notify('<b>仅文本</b>');
    });
    await hasText(b, '#notice', '<b>仅文本</b>');
    assert.equal(await b.locator('#notice b').count(), 0);
    await hidden(b, '#admin');
    await b.evaluate(() => window.ctx.navigate('model'));
    await hasText(b, '#heading', 'model');
    assert.equal(await b.evaluate(async () => {
      window.saved.notify('迟到的提示');
      window.saved.navigate('account');
      try { await window.saved.refresh(); }
      catch (error) { return error.name; }
    }), 'AbortError');
    await hidden(b, '#notice');
    await visible(b, '#profiles');
    const contract = await b.evaluate(async () => {
      const ctx = window.ctx;
      const { ID } = await ctx.api('profiles/save', {
        ID: '', Provider: 'custom', Label: '离线模拟', Endpoint: 'https://example.invalid/v1',
        Protocol: 'chat', Region: '', Models: ['demo'], AccessID: '', Secret: crypto.randomUUID()
      });
      const after = await ctx.refresh();
      const aborted = new AbortController();
      aborted.abort();
      let signalOK = false;
      try { await ctx.api('state', {}, { signal: aborted.signal }); }
      catch (error) { signalOK = error.name === 'AbortError'; }
      const p = after.Profiles.find(item => item.ID === ID);
      document.getElementById('secret').value = crypto.randomUUID();
      document.getElementById('access').value = crypto.randomUUID();
      return !!p && !('Secret' in p) && !('AccessID' in p) && signalOK && ctx === window.ctx;
    });
    assert(contract, 'profile/refresh/signal contract');
    await nav(b, 'cloud');
    await hasText(b, '#heading', 'cloud');
    await cleared(b);
    assert.equal(await b.evaluate(() => window.ctx.state.Profiles.length), 1);
    await nav(b, 'tasks');
    await hasText(b, '#tasks', '本地模拟');
    const stateRequest = b.waitForResponse(res => res.url().endsWith('/api/state') && res.ok());
    await nav(b, 'chat');
    await stateRequest;
    await hasText(b, '#chat', member);
    assert.deepEqual(await b.evaluate(() => window.trace), [
      'chat:0', 'leave:chat', 'profiles:model', 'leave:profiles', 'profiles:cloud',
      'leave:profiles', 'tasks', 'leave:tasks', 'chat:1'
    ]);
    pass('fixture mounts, ctx.api/refresh/navigate/notify, abort, state reload and profile isolation');

    const intercepted = b.waitForRequest('**/api/state');
    const finish = Promise.withResolvers();
    await b.route('**/api/state', async route => {
      await finish.promise;
      await route.fulfill({ status: 401, json: { error: '迟到的响应' } });
    }, { times: 1 });
    await b.evaluate(() => {
      window.pending = window.ctx.refresh().then(() => 'unexpected', error => error.name);
    });
    await intercepted;
    await nav(b, 'account');
    finish.resolve();
    assert.equal(await b.evaluate(() => window.pending), 'AbortError');
    await visible(b, '#account');
    await b.evaluate(() => {
      window.SuiTasks.mount = () => { throw new Error('fixture failed'); };
    });
    await nav(b, 'tasks');
    await hasText(b, '#module-message', '暂时无法使用');
    await nav(b, 'chat');
    await hasText(b, '#chat', member);
    pass('stale context ignored, in-flight refresh aborted and mount exception recovered');

    await a.click('#reload-users');
    await hasText(a, '#users', member);
    await hidden(a, '#notice');
    await shot(a, name + '-admin');
    const status = a.locator('#users .item').filter({ hasText: member });
    await status.getByRole('button', { name: /停用/ }).click();
    await hasText(a, '#users', '已停用');
    const unauth = await b.evaluate(async () => {
      const profile = window.ctx.state.Profiles[0];
      try { await window.ctx.api('profiles/select', { ID: profile.ID, Model: 'demo' }); }
      catch (error) { return [error.status, Boolean(error.message)]; }
    });
    assert.deepEqual(unauth, [401, true]);
    await signedOut(b);
    assert.equal(await b.evaluate(() => window.trace.at(-1)), 'leave:chat');
    await fillAuth(b, member, oldPassword);
    await clickSubmit(b);
    await hasText(b, '#auth-error', '停用');
    await cleared(b);
    await status.getByRole('button', { name: /启用/ }).click();
    await hasText(a, '#users', '普通账号 · 正常');
    await login(b, member, oldPassword);
    await nav(b, 'account');
    await shot(b, name + '-account');
    await c.click('#alternate');
    await login(c, member, oldPassword);
    await nav(c, 'account');
    await c.fill('#old', oldPassword);
    const second = await b.context().newPage();
    await second.goto(origin);
    await signedIn(second, member);
    async function change(old, confirm) {
      await b.fill('#old', old);
      await b.fill('#next', newPassword);
      await b.fill('#repeat', confirm);
      await b.click('#change-password button');
    }
    await change(oldPassword, other);
    await hasText(b, '#password-error', '不一致');
    await change(other, newPassword);
    await hasText(b, '#password-error', '原密码');
    await cleared(b);
    await change(oldPassword, newPassword);
    await signedOut(b);
    await signedOut(second);
    await nav(c, 'chat');
    await signedOut(c);
    await hasText(c, '#auth-status', '过期');
    await hasText(b, '#auth-status', '密码已修改');
    await fillAuth(b, member, oldPassword);
    await clickSubmit(b);
    await hasText(b, '#auth-error', '不正确');
    await login(b, member, newPassword);
    await signedIn(second, member);
    await logout(b);
    await signedOut(second);
    await second.close();
    pass('disable, Go 401, enable, password change, old password rejected, two tabs and independent session');

    await policy(a, 'closed');
    await c.reload();
    await signedOut(c);
    await hidden(c, '#alternate');
    await policy(a, 'open');
    await b.reload();
    await b.click('#alternate');
    await hidden(b, '#code-row');
    await fillAuth(b, visitor, other);
    const pending = b.waitForRequest('**/api/register');
    const release = Promise.withResolvers();
    let requests = 0;
    await b.route('**/api/register', async route => {
      requests++;
      await release.promise;
      await route.continue();
    });
    await clickSubmit(b);
    await pending;
    assert(await b.isDisabled('#submit-auth'));
    assert(await b.isDisabled('#alternate'));
    await b.evaluate(() => document.getElementById('sign').requestSubmit());
    release.resolve();
    await signedIn(b, visitor);
    assert.equal(requests, 1);
    assert.equal(await b.evaluate(() => window.ctx.state.Profiles.length), 0);
    await logout(b);
    await login(b, admin, password);
    await checkMenu(b);
    await nav(b, 'admin');
    await hasText(b, '#users', visitor);
    await shot(b, name + '-menu');
    await policy(b, 'invite');
    await invite(b);
    await b.click('#hide-code');
    await cleared(b);
    await invite(b);
    await logout(b);
    await login(b, member, newPassword);
    assert.equal(await b.evaluate(() => window.ctx.state.Profiles.length), 1);
    await logout(b);
    await logout(a);
    pass('closed/open/invite policies, busy lock, account switching and field cleanup');

    assert.deepEqual(errors, []);
    pass('no uncaught page errors or external page requests');
  } finally {
    try {
      await Promise.all(contexts.map(ctx => ctx.close()));
    } finally {
      await stop();
    }
  }
}

(async () => {
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_PATH || path.join(process.env.ProgramFiles, 'Google/Chrome/Application/chrome.exe'),
    headless: true, args: ['--disable-background-networking', '--disable-component-update', '--no-first-run']
  });
  try {
    console.log('Chrome ' + browser.version() + ' / loopback Go / isolated data and keys');
    for (const [name, viewport] of Object.entries(viewports)) {
      console.log(name + ' ' + viewport.width + 'x' + viewport.height);
      await run(browser, name, viewport);
    }
  } finally {
    await browser.close();
  }
})().catch(error => {
  // Keep Playwright fill traces and generated form values out of logs.
  console.error(error.name, error.message.split('\n')[0].replace(/[a-zA-Z0-9_-]{22,}/g, '[redacted]'));
  for (const line of error.stack.split('\n').filter(line => line.includes('browser.cjs:'))) {
    console.error(line.slice(line.lastIndexOf('browser.cjs:')));
  }
  process.exitCode = 1;
});
