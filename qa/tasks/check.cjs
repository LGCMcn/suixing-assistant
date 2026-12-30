// node qa/tasks/check.cjs [截图目录]。只打开本地文件，浏览器上下文保持离线。
'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL, fileURLToPath } = require('node:url');
const { chromium } = require('playwright');

const fixture = path.join(__dirname, 'demo.html');
const allowed = new Set(['demo.html', 'mount.js', '../../web/style.css', '../../web/tasks.css', '../../web/tasks.js']
  .map(file => path.resolve(__dirname, file)));
const output = process.argv[2] && path.resolve(process.argv[2]);
const chrome = process.env.CHROME_PATH || (process.env.ProgramFiles &&
  path.join(process.env.ProgramFiles, 'Google', 'Chrome', 'Application', 'chrome.exe'));

const cases = {
  success: {
    states: 'approved starting running running releasing released',
    costs: [0, 2, 6, 11, 14, 15], done: 5
  },
  cancel: {
    states: 'approved starting running releasing released',
    costs: [0, 2, 6, 6, 6], done: 3
  },
  preempt: {
    states: 'approved starting running recovering starting running running releasing released',
    costs: [0, 2, 6, 7, 9, 13, 18, 21, 22], done: 5
  },
  'lost-reply': {
    states: 'approved starting recovering running running releasing released',
    costs: [0, 2, 3, 8, 13, 16, 17], done: 5
  },
  'over-budget': {
    states: 'blocked', costs: [0], done: 0
  },
  'cleanup-failed': {
    states: 'approved starting running running releasing cleanup_failed',
    costs: [0, 2, 6, 11, 14, 16], done: 4
  }
};

async function snapshot(page) {
  const data = await page.locator('#tasks .st-demo').evaluate(view => {
    const text = selector => view.querySelector(selector).innerText;
    const visible = Array.from(view.querySelectorAll('button:not([hidden])'));
    const next = view.querySelector('[data-action=next]').getBoundingClientRect();
    return {
      scenario: view.querySelector('[aria-pressed=true]').dataset.scenario,
      state: view.dataset.state,
      outcome: Array.from(view.querySelectorAll('dd')).slice(0, 3).map(el => el.innerText),
      alert: view.querySelector('[role=alert]').hidden ? '' : text('[role=alert]'),
      note: view.querySelector('[role=status]').hidden ? '' : text('[role=status]'),
      balance: text('.st-balance').replace(/\s+/g, ' '),
      amount: text('.st-amount strong'),
      decision: text('.st-decision'),
      count: text('.st-count'),
      steps: text('ol'),
      button: text('[data-action=play]'),
      next: [next.x, next.y + scrollY, next.width],
      bar: view.querySelector('progress').value,
      offline: text('.st-offline'),
      timers: window.pendingTimers(),
      overflow: document.documentElement.scrollWidth > innerWidth ||
        Array.from(view.querySelectorAll('section, dl, dd, button')).some(el => el.scrollWidth > el.clientWidth + 1),
      shortButtons: visible.filter(el => el.getBoundingClientRect().height < 44).map(el => el.innerText)
    };
  });
  assert.equal(data.overflow, false, '存在横向溢出');
  assert.deepEqual(data.shortButtons, [], '触控高度不足 44px');
  assert.match(data.offline, /离线演示.*不计费/);
  return data;
}

async function capture(page, name) {
  if (output) await page.screenshot({ path: path.join(output, name + '.png'), fullPage: true, animations: 'disabled' });
}

async function routes(page, device, press) {
  const scenes = page.locator('#tasks [data-scenario]');
  assert.deepEqual(await scenes.evaluateAll(list => list.map(el => el.dataset.scenario)), Object.keys(cases));
  assert.match(await page.locator('#tasks .st-terms').innerText(), /仅限本地/);
  assert.match(await page.locator('#tasks .st-amount span').innerText(), /单次预算 ¥1\.00/);
  await capture(page, device + '-approval');

  for (const [id, test] of Object.entries(cases)) {
    await press(`[data-scenario="${id}"]`);
    const initial = await snapshot(page);
    assert.equal(initial.scenario, id);
    assert.equal(initial.state, 'planned');
    assert.equal(initial.timers, 0);
    assert.equal(initial.decision, '待确认');
    assert.match(initial.balance, /模拟累计 ¥0\.00/);
    if (id === 'over-budget') {
      assert.equal(initial.button, '模拟预算检查');
      assert.match(initial.balance, /超出预算 ¥0\.10/);
    } else {
      assert.equal(initial.button, '模拟批准并开始');
    }
    await press('[data-action=play]');
    const states = test.states.split(' ');
    let nextPosition;
    for (const [i, state] of states.entries()) {
      if (i) await page.clock.fastForward(2500);
      const current = await snapshot(page);
      const end = i === states.length - 1;
      const work = id === 'cancel' ? '已取消' : '已完成';
      assert.equal(current.scenario, id);
      assert.equal(current.state, state, `${device} ${id} #${i}`);
      assert.equal(current.timers, end ? 0 : 1);
      if (!end) {
        nextPosition ??= current.next;
        assert.deepEqual(current.next, nextPosition, '自动播放时下一步按钮移位');
      }
      assert.equal(current.decision, state === 'blocked' ? '未通过' : '已批准');
      if (state === 'blocked') {
        assert.deepEqual(current.outcome, ['已拦截', '未创建', '无需回收']);
        assert.equal(current.amount, '¥1.10');
        assert.match(current.balance, /模拟累计 ¥0\.00/);
        assert.match(current.alert, /超过预算/);
        assert.equal(current.bar, 100);
      } else {
        const cents = test.costs[i];
        assert.equal(current.bar, cents);
        assert.equal(current.amount, '¥' + (cents / 100).toFixed(2));
        assert.ok(current.balance.includes('剩余预算 ¥' + ((100 - cents) / 100).toFixed(2)));
      }
      if (state === 'recovering') {
        assert.match(current.alert, id === 'preempt' ? /被抢占/ : /回执丢失.*不重复创建/);
        assert.equal(current.outcome[2], '待核实');
        await capture(page, device + '-' + id + '-recovering');
      }
      if (state === 'starting' && id === 'preempt' && i > 1) assert.match(current.note, /旧实例已释放/);
      if (state === 'releasing') {
        assert.deepEqual(current.outcome, [work, '释放中', '待确认']);
        if (id === 'success') await capture(page, device + '-pending-release');
      }
      if (state === 'released') {
        assert.deepEqual(current.outcome, [work, '已释放', '已确认']);
        assert.equal(current.alert, '');
        if (id === 'cancel') assert.match(current.steps, /已取消[\s\S]*已跳过/);
        if (id === 'preempt') assert.match(current.steps, /已恢复 1 次/);
        if (id === 'lost-reply') assert.match(current.steps, /已核实原实例/);
      }
      if (state === 'cleanup_failed') {
        assert.deepEqual(current.outcome, ['已完成', '待核实', '回收失败']);
        assert.match(current.alert, /回收失败.*尚未确认释放/);
        await page.clock.fastForward(30000);
        assert.equal((await snapshot(page)).alert, current.alert);
      }
      if (end) {
        assert.equal(current.count, `已完成 ${test.done} / 5`);
        assert.equal(current.button, '重置演示');
        await capture(page, device + '-' + id);
        console.log(`PASS ${device} ${id} | ${states.join(' > ')} | ${current.outcome.join(' / ')} | 累计 ${test.costs[i]} 分`);
      }
    }
  }
}

async function controls(page, press, device) {
  const play = () => press('[data-action=play]');
  const next = () => press('[data-action=next]');
  await play(); // 从回收失败重置
  assert.equal((await snapshot(page)).state, 'planned');
  await press('[data-scenario=success]');
  await play();
  await play();
  await page.clock.fastForward(10000);
  const paused = await snapshot(page);
  assert.equal(paused.state, 'approved');
  assert.equal(paused.timers, 0);
  await play();
  await page.clock.fastForward(2500);
  assert.equal((await snapshot(page)).state, 'starting');
  await next();
  assert.equal((await snapshot(page)).timers, 0);
  await press('[data-action=cancel]');
  assert.deepEqual((await snapshot(page)).outcome, ['已取消', '释放中', '待确认']);
  await next();
  assert.deepEqual((await snapshot(page)).outcome, ['已取消', '已释放', '已确认']);

  await play();
  await play();
  await press('[data-scenario=preempt]');
  assert.equal((await snapshot(page)).timers, 0);
  await page.clock.fastForward(10000);
  assert.equal((await snapshot(page)).state, 'planned');
  await play();
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.waitForFunction(() => window.pendingTimers() === 0);
  await page.clock.fastForward(10000);
  assert.equal((await snapshot(page)).state, 'approved');
  await press('[data-scenario=success]');
  await play();
  await page.clock.fastForward(10000);
  assert.equal((await snapshot(page)).button, '继续演示');
  assert.equal(await page.locator('#tasks [data-action=play]').evaluate(el => getComputedStyle(el).transitionDuration), '0s');
  await next();
  await next();
  assert.equal((await snapshot(page)).state, 'running');
  await play(); // 手动选择继续
  assert.equal((await snapshot(page)).timers, 1);
  await page.evaluate(() => {
    window.SuiTasks.unmount();
    window.SuiTasks.unmount();
    window.SuiTasks.mount(document.getElementById('other'), {});
  });
  assert.equal(await page.evaluate(() => window.pendingTimers()), 0);
  await page.clock.fastForward(10000);
  assert.equal(await page.locator('#tasks').innerHTML(), '');
  assert.equal(await page.locator('#other').textContent(), '其他页面');
  await page.evaluate(() => {
    const root = document.getElementById('tasks');
    root.hidden = true;
    window.SuiTasks.mount(root, {});
    window.SuiTasks.mount(root, {});
  });
  assert.equal(await page.locator('#tasks').isHidden(), true);
  await page.evaluate(() => { document.getElementById('tasks').hidden = false; });
  assert.equal((await snapshot(page)).scenario, 'success');
  assert.equal(await page.locator('#tasks .st-demo').count(), 1);
  if (device === 'desktop') {
    const playButton = page.getByRole('button', { name: '模拟批准并开始' });
    await playButton.press('Enter');
    const stepButton = page.getByRole('button', { name: '下一步' });
    for (let i = 0; i < 5; i++) await stepButton.press('Space');
    assert.equal((await snapshot(page)).state, 'released');
    assert.equal(await page.evaluate(() => document.activeElement.textContent), '重置演示');
    console.log('PASS desktop | 键盘审批、空格单步、结束时保留焦点');
  }
  console.log(`PASS ${device} | 暂停、继续、单步、主动取消、切换情景、减少动态效果、重复卸载和挂载、根节点隔离`);
}

async function testViewport(browser, device, width, height) {
  const mobile = device !== 'desktop';
  const context = await browser.newContext({
    viewport: { width, height }, offline: true, isMobile: mobile, hasTouch: mobile,
    serviceWorkers: 'block', reducedMotion: 'no-preference'
  });
  try {
    const page = await context.newPage();
    const unexpected = [];
    page.setDefaultTimeout(5000);
    page.on('pageerror', error => unexpected.push(error.message));
    page.on('console', msg => { if (msg.type() === 'error') unexpected.push(msg.text()); });
    page.on('websocket', () => unexpected.push('WebSocket'));
    page.on('request', req => {
      if (req.method() !== 'GET' || !req.url().startsWith('file:') || !allowed.has(fileURLToPath(req.url()))) {
        unexpected.push(req.resourceType());
      }
    });
    await page.clock.install({ time: new Date('2026-01-01T00:00:00Z') });
    await page.clock.pauseAt(new Date('2026-01-01T00:00:05Z'));
    await page.goto(pathToFileURL(fixture).href);
    // 在独立页面统计未清理的超时回调，仍由 Playwright 时钟驱动真实组件。
    await page.evaluate(() => {
      const timers = new Set();
      const schedule = window.setTimeout;
      const stop = window.clearTimeout;
      window.setTimeout = (fn, ms, ...args) => {
        const id = schedule(() => {
          timers.delete(id);
          fn(...args);
        }, ms);
        timers.add(id);
        return id;
      };
      window.clearTimeout = id => {
        timers.delete(id);
        stop(id);
      };
      window.pendingTimers = () => timers.size;
    });
    const press = selector => {
      const button = page.locator('#tasks ' + selector);
      return mobile ? button.tap() : button.click();
    };
    if (device === 'narrow') {
      await page.emulateMedia({ reducedMotion: 'reduce' });
      await press('[data-scenario=cleanup-failed]');
      await press('[data-action=play]');
      for (let i = 0; i < 5; i++) {
        const current = await snapshot(page);
        assert.equal(current.timers, 0);
        await press('[data-action=next]');
      }
      assert.equal((await snapshot(page)).state, 'cleanup_failed');
      await capture(page, 'narrow-cleanup-failed');
    } else {
      await routes(page, device, press);
      await controls(page, press, device);
    }
    assert.deepEqual(unexpected, [], '有意外请求、脚本错误或浏览器错误');
    console.log(`PASS ${device} ${width}×${height} | 无横向溢出，按钮 ≥44px，额外请求和浏览器错误均为 0`);
  } finally {
    await context.close();
  }
}

async function main() {
  if (output) fs.mkdirSync(output, { recursive: true });
  const browser = await chromium.launch({ executablePath: chrome && fs.existsSync(chrome) ? chrome : undefined });
  try {
    console.log('Playwright', require('playwright/package.json').version, 'Chromium', browser.version(), 'offline');
    await testViewport(browser, 'phone', 390, 844);
    await testViewport(browser, 'desktop', 1280, 900);
    await testViewport(browser, 'narrow', 320, 640);
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
