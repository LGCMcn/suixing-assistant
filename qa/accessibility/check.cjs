'use strict';

const fs = require('node:fs/promises');
const path = require('node:path');
const { parseArgs } = require('node:util');
const { loopback, intercept } = require('./source.cjs');
const { labels, state, mountStatic } = require('./fixtures.cjs');
const { audit } = require('./audit.cjs');

const sizes = [[320, 568], [390, 844], [430, 932], [768, 1024], [1440, 900]];
const usage = 'node qa/accessibility/check.cjs --out DIR [--url http://127.0.0.1:PORT/]';

async function screenshot(page, file, integrated) {
  // Masks are drawn above the top layer. Keep masks for background content
  // from painting over a modal. Restore the page before pressing another key.
  const modal = page.locator('dialog:modal');
  const open = await modal.count() > 0;
  const scope = open ? modal : page.locator('body');
  const mask = [page.locator([
    'input', 'textarea', 'select', '[contenteditable]',
    '#notice', '#invite-result', '[role=alert]', '[role=status]', 'canvas', 'iframe', 'video',
  ].map(selector => selector + ':visible').join(','))];
  if (!open) mask.push(page.locator('#who,#avatar,#role'));
  if (integrated) {
    // The loopback frontend can contain additional dynamic regions. Treat all
    // directly rendered text and images as private, regardless of element id.
    mask.push(scope.locator('xpath=.//*[text()[normalize-space()]]'), page.locator('img,svg,object,embed'));
  }
  const restore = await page.evaluateHandle(({ open, integrated }) => {
    const saved = [];
    const hide = (el, key, value) => {
      const s = el.style;
      const previous = s.getPropertyValue(key), priority = s.getPropertyPriority(key);
      saved.push(() => s.setProperty(key, previous, priority));
      s.setProperty(key, value, 'important');
    };
    if (integrated) {
      for (const el of document.querySelectorAll('body, body *')) {
        hide(el, '-webkit-text-fill-color', 'transparent');
        hide(el, 'text-shadow', 'none');
        hide(el, 'background-image', 'none');
      }
    } else if (open) {
      for (const el of document.querySelectorAll('#who,#avatar,#role')) hide(el, 'visibility', 'hidden');
    }
    return () => saved.forEach(fn => fn());
  }, { open, integrated });
  try {
    await page.screenshot({ path: file, mask, maskColor: '#627581', animations: 'disabled', scale: 'css' });
  } finally {
    await restore.evaluate(fn => fn());
    await restore.dispose();
  }
}

async function tabTo(page, selector) {
  for (let i = 0; i < 40; i++) {
    if (await page.locator(selector + ':focus').count()) return true;
    await page.keyboard.press('Tab');
  }
  return false;
}

// At a boundary Chromium can focus the scrollable dialog itself and hand
// focus to browser chrome. Allow each once, never a background control.
async function dialogStop(page, selector, key) {
  const skipped = new Set();
  while (true) {
    if (key) await page.keyboard.press(key);
    const stop = await page.locator(selector).evaluate(dialog => {
      const active = document.activeElement;
      const chrome = active === document.body && !document.hasFocus();
      const scroller = active === dialog && dialog.tabIndex < 0 && dialog.scrollHeight > dialog.clientHeight;
      const stops = [...dialog.querySelectorAll('button,input,textarea,select,a[href],[tabindex]')]
        .filter(n => n.tabIndex >= 0 && !n.matches(':disabled') && n.getClientRects().length &&
          getComputedStyle(n).visibility === 'visible');
      return { index: stops.indexOf(active), count: stops.length, boundary: chrome ? 1 : scroller ? 2 : 0 };
    });
    if (!key || !stop.boundary || skipped.has(stop.boundary)) return stop;
    skipped.add(stop.boundary);
  }
}

function record(scene, rule, target, ok, metrics = {}) {
  scene.checks.push({ rule, target, status: ok ? 'pass' : 'fail', ...metrics });
}

async function exercise(page, view, out, integrated, signedIn) {
  const { width, insets, scenes } = view;
  const source = integrated ? 'loopback-mock' : 'fixture';
  let scene;
  let step;
  function begin(id, type = source) {
    scene = { id, source: type, checks: [] };
    scenes.push(scene);
  }
  async function measure(scope, options = {}) {
    step = 'measure';
    scene.checks.push(...await page.evaluate(audit, { scope, width, insets, ...options }));
  }
  const focus = scope => measure(scope, { focusOnly: true });
  async function capture(footer = false) {
    step = 'screenshot';
    const file = width + '-' + scene.id + (footer ? '-footer' : '') + '.png';
    await screenshot(page, path.join(out, file), integrated);
    if (footer) scene.footerScreenshot = file;
    else scene.screenshot = file;
  }
  async function show(scope) {
    step = 'wait-visible';
    await page.locator(scope).waitFor({ state: 'visible' });
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    await measure(scope, scope === '#app' ? { labels } : {});
    await capture();
  }
  async function dialog(id, opener, key) {
    const scope = '#' + id;
    begin(id);
    step = 'opener';
    const reached = await tabTo(page, opener);
    record(scene, 'tab-to-opener', opener, reached);
    if (!reached) return capture();
    await focus(opener);
    step = 'open-dialog';
    await page.keyboard.press(key);
    await show(scope);
    step = 'modal-focus';
    const first = await dialogStop(page, scope);
    record(scene, 'initial-focus', scope, first.index >= 0);
    await focus(scope);
    const reverse = await dialogStop(page, scope, 'Shift+Tab');
    record(scene, 'reverse-tab', scope, reverse.index >= 0 &&
      reverse.index === (first.index + first.count - 1) % first.count);
    await focus(scope);
    const visited = new Set();
    let current;
    for (let i = 0; i <= first.count; i++) {
      step = 'tab-cycle';
      current = await dialogStop(page, scope, 'Tab');
      if (current.index < 0 || visited.has(current.index)) break;
      visited.add(current.index);
      await focus(scope);
      if (id === 'editor' && await page.locator('#save-profile:focus').count() &&
        await page.locator(scope).evaluate(el => el.scrollHeight > el.clientHeight)) await capture(true);
    }
    record(scene, 'modal-tab-cycle', scope, visited.size === first.count &&
      current.index === first.index && first.index >= 0, { reached: visited.size, total: first.count });
    step = 'escape';
    await page.keyboard.press('Escape');
    await page.locator(scope).waitFor({ state: 'hidden' });
    record(scene, 'escape-restores-focus', opener, !!await page.locator(opener + ':focus').count());
    await focus(opener);
  }

  try {
    if (!integrated && !signedIn) {
      begin('markup', 'static');
      await measure('body');
    }
    begin(signedIn ? 'profiles' : 'login');
    if (!integrated) {
      step = 'mount-fixture';
      await page.evaluate(mountStatic, state(signedIn));
    }
    if (!signedIn) {
      await show('#auth');
      step = 'login-keyboard';
      record(scene, 'tab-to-user', '#username', await tabTo(page, '#username'));
      await focus('#username');
      await page.keyboard.press('Tab');
      await focus('#password');
      await page.keyboard.press('Shift+Tab');
      await focus('#username');
    } else {
      if (integrated) {
        step = 'model-navigation';
        const menu = '[data-page="model"]';
        await page.locator(menu).waitFor({ state: 'visible' });
        if (await page.locator('#chat').isVisible()) {
          const profiles = scene;
          begin('chat');
          await show('#chat');
          scene = profiles;
        }
        record(scene, 'tab-to-model', menu, await tabTo(page, menu));
        if (await page.locator(menu + ':focus').count()) await page.keyboard.press('Enter');
        await page.locator('#profiles').waitFor({ state: 'visible' });
        await page.locator('#list').waitFor({ state: 'visible' });
      }
      await show('#app');
      for (const args of [['editor', '#new', 'Enter'], ['picker', '#switch', 'Space']]) {
        try {
          await dialog(...args);
        } catch {
          record(scene, step, '#' + scene.id, false);
          if (!scene.screenshot) await capture();
          if (await page.locator('dialog:modal').count()) await page.keyboard.press('Escape');
        }
      }
    }
  } catch {
    const target = { login: '#auth', markup: 'body', profiles: '#app' }[scene.id] || '#' + scene.id;
    record(scene, step, target, false);
    if (!scene.screenshot) {
      try { await capture(); } catch { record(scene, 'screenshot', 'html', false); }
    }
  }
}

async function sample(browser, view, origin, out, signedIn) {
  const { width, height, insets } = view;
  const mobile = width <= 768;
  const context = await browser.newContext({
    viewport: { width, height }, locale: 'zh-CN', isMobile: mobile, hasTouch: mobile,
    reducedMotion: 'reduce', serviceWorkers: 'block', acceptDownloads: false,
  });
  const issues = [];
  let step = 'setup';
  try {
    const base = await intercept(context, origin, signedIn, issues);
    const page = await context.newPage();
    page.setDefaultTimeout(5000);
    page.on('pageerror', () => issues.push('page-error'));
    if (mobile) {
      step = 'emulate-safe-area';
      const session = await context.newCDPSession(page);
      await session.send('Emulation.setSafeAreaInsetsOverride', { insets });
    }
    step = 'navigate';
    await page.goto(base + '/', { waitUntil: 'load', timeout: 10000 });
    step = 'exercise';
    await exercise(page, view, out, Boolean(origin), signedIn);
  } catch {
    issues.push(step);
  } finally {
    await context.close();
  }
  if (issues.length) {
    const scene = { id: signedIn ? 'app-load' : 'auth-load', source: 'runtime', checks: [] };
    for (const issue of new Set(issues)) record(scene, issue, 'html', false);
    view.scenes.push(scene);
  }
}

async function run({ url, out }) {
  const origin = url === undefined ? undefined : loopback(url);
  const { chromium } = require('playwright');
  const options = process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } :
    process.platform === 'win32' ? { channel: 'chrome' } : {};
  await fs.mkdir(out, { recursive: true });
  const browser = await chromium.launch({ ...options, headless: true });
  const report = {
    schema: 1, mode: origin ? 'loopback-mock' : 'static-fixture', browser: browser.version(),
    realBackend: false, realDevice: false, views: [], summary: { pass: 0, warn: 0, fail: 0 },
  };
  try {
    for (const [width, height] of sizes) {
      const insets = width <= 768 ? { top: 24, right: 8, bottom: 20, left: 8 } :
        { top: 0, right: 0, bottom: 0, left: 0 };
      const view = { width, height, insets, scenes: [] };
      report.views.push(view);
      await sample(browser, view, origin, out, false);
      await sample(browser, view, origin, out, true);
      for (const scene of view.scenes) {
        for (const result of scene.checks) report.summary[result.status]++;
      }
    }
  } finally {
    await browser.close();
  }
  await fs.writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2) + '\n');
  return report;
}

async function main() {
  const { values } = parseArgs({ options: {
    url: { type: 'string' }, out: { type: 'string' }, help: { type: 'boolean' },
  } });
  if (values.help) return console.log(usage);
  if (!values.out) throw new Error();
  const report = await run(values);
  console.log(JSON.stringify({ mode: report.mode, ...report.summary, report: 'report.json' }));
  if (report.summary.fail) process.exitCode = 1;
}

main().catch(() => {
  // Never leak CLI arguments, paths, browser errors or response content.
  console.error('检查参数、输出目录和 Chrome 环境。仅接受本机回环根地址。\n' + usage);
  process.exitCode = 2;
});
