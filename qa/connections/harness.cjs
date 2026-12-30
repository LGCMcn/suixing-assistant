// Run a fresh loopback-only Go build. The page uses its embedded HTML, CSS and
// profiles.js. Replace the shell and model catalog so no provider receives a call.
const { strict: assert } = require('node:assert');
const { spawn } = require('node:child_process');
const { randomUUID } = require('node:crypto');
const { once } = require('node:events');
const fs = require('node:fs/promises');
const net = require('node:net');
const path = require('node:path');
const { setTimeout: sleep } = require('node:timers/promises');
const { chromium } = require('playwright');

async function availablePort() {
  const probe = net.createServer().listen(0, '127.0.0.1');
  await once(probe, 'listening');
  const { port } = probe.address();
  await new Promise(resolve => probe.close(resolve));
  return port;
}

async function shell() {
  const qa = window.qa = { calls: [], notices: [], catalog: { Models: [], More: false } };
  async function api(path, body = {}, { signal } = {}) {
    if (path !== 'state') {
      qa.calls.push({
        path, fields: Object.keys(body).sort(), hasAccess: !!body.AccessID, hasSecret: !!body.Secret,
        model: body.Model
      });
    }
    if (path === 'profiles/models') {
      const result = qa.catalog;
      if (qa.holdList) {
        qa.holdList = false;
        // Deliberately finish after abort to exercise the component's stale-response guard.
        await new Promise(resolve => { qa.releaseList = resolve; });
        qa.listAborted = signal.aborted;
      }
      if (result.error) throw new Error(result.error);
      return result;
    }
    const response = await fetch('/api/' + path, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Assistant': 'settings-v1' },
      body: JSON.stringify(body), signal
    });
    const data = await response.json();
    if (!response.ok) throw Object.assign(new Error(data.error), { status: response.status });
    return data;
  }

  qa.show = async kind => {
    window.SuiProfiles.unmount();
    window.SuiProfiles.unmount();
    document.getElementById('profiles').hidden = !kind;
    if (!kind) return;
    const ctx = {
      state: await api('state'), api, navigate: qa.show, notify: message => qa.notices.push(message),
      async refresh() {
        if (qa.failRefresh) {
          qa.failRefresh = false;
          throw new Error('模拟刷新中断');
        }
        const state = await api('state');
        if (qa.holdRefresh) {
          qa.holdRefresh = false;
          await new Promise(resolve => { qa.releaseRefresh = resolve; });
        }
        return ctx.state = state;
      }
    };
    qa.ctx = ctx;
    for (const item of document.querySelectorAll('nav [data-page]')) {
      if (item.dataset.page === kind) item.setAttribute('aria-current', 'page');
      else item.removeAttribute('aria-current');
    }
    document.getElementById('who').textContent = ctx.state.User.Name;
    document.getElementById('avatar').textContent = '演';
    document.getElementById('role').textContent = '本机演示';
    window.SuiProfiles.mount(kind, ctx);
  };
  document.getElementById('load').hidden = true;
  document.getElementById('app').hidden = false;
  await qa.show('model');
}

async function run(binary, exercise) {
  const temp = await fs.mkdtemp(path.join(path.dirname(path.resolve(binary)), 'connections-'));
  const port = await availablePort();
  const origin = 'http://127.0.0.1:' + port;
  const keyDir = path.join(temp, 'private');
  const service = spawn(path.resolve(binary), [], {
    windowsHide: true, stdio: 'ignore',
    env: { ...process.env, PORT: String(port), PUBLIC_ORIGIN: origin, MODEL_ALLOWLIST: 'https://catalog.example.invalid/v1',
      DATA_DIR: path.join(temp, 'data'), KEY_DIR: keyDir }
  });
  let browser;
  try {
    await once(service, 'spawn');
    const init = path.join(keyDir, 'initialize.txt');
    for (let i = 0; i < 200; i++) {
      if (service.exitCode !== null) throw new Error('本机测试服务启动失败');
      if (await fs.stat(init).catch(() => null)) break;
      await sleep(50);
    }
    browser = await chromium.launch({
      executablePath: process.env.CHROME_PATH,
      args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
    });
    const page = await browser.newPage({ viewport: { width: 1280, height: 900 }, serviceWorkers: 'block' });
    page.setDefaultTimeout(6000);
    const errors = [];
    page.on('pageerror', e => errors.push(e.name));
    await page.route('**/*', route => {
      const url = new URL(route.request().url());
      if (url.origin === origin) {
        if (url.pathname === '/app.js') return route.fulfill({ contentType: 'text/javascript', body: '' });
        if (!url.pathname.startsWith('/api/') ||
            /^\/api\/(state|profiles\/(save|select|delete))$/.test(url.pathname)) return route.continue();
      }
      errors.push('未允许的页面请求');
      return route.abort();
    });
    async function post(endpoint, data) {
      const response = await page.request.post(origin + '/api/' + endpoint, {
        data, headers: { Origin: origin, 'X-Assistant': 'settings-v1' }
      });
      assert.equal(response.status(), 200, endpoint);
      return response.json();
    }
    await post('setup', { Name: '演示甲', Password: randomUUID(), Code: await fs.readFile(init, 'utf8') });
    await page.goto(origin);
    if (!await page.evaluate(() => !!window.SuiProfiles)) await page.addScriptTag({ url: '/profiles.js' });
    await page.evaluate(shell);
    console.log('本机 Go + Chrome ' + browser.version() + '，原 HTML/CSS，替身外壳和离线模型目录');
    await exercise(page, post);
    assert.deepEqual(errors, []);
    console.log('通过 · 页面异常和未允许的页面请求均为 0');
  } finally {
    try {
      await browser?.close();
    } finally {
      if (service.pid && service.exitCode === null) {
        const exited = once(service, 'exit');
        service.kill();
        await exited;
      }
      if (path.dirname(temp) === path.dirname(path.resolve(binary)) && path.basename(temp).startsWith('connections-')) {
        await fs.rm(temp, { recursive: true, force: true });
      }
    }
  }
}

module.exports = run;
