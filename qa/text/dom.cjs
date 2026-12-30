// From the repo root, with Playwright on NODE_PATH and a local Chrome installation:
// node qa/text/dom.cjs [screenshot-directory]
const assert = require('node:assert/strict');
const path = require('node:path');
const { mkdir } = require('node:fs/promises');
const { chromium } = require('playwright');

const screenshots = process.argv[2];
const web = path.resolve(__dirname, '../../web');
const origin = 'http://127.0.0.1';
const fixture = `<!doctype html><html lang="zh-CN"><head>
  <meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
  <link rel="stylesheet" href="/style.css"><script defer src="/text.js"></script></head>
  <body><main><section id="chat">
    <div class="brand"><img width="32" height="32" src="/mark.svg" alt="">随行助手</div>
    <h2>怎样把周末计划排成清单？</h2><article></article>
  </section></main></body></html>`;
const assets = new Map([['/style.css', 'text/css'], ['/text.js', 'text/javascript'], ['/mark.svg', 'image/svg+xml']]);
const sample = [
  '用 `map()` 给每项计划加上序号。', '下面以周六的安排为例。', '',
  '1. 把活动按时间顺序写进 `plans`。', '2. 生成清单，每行显示一项。', '',
  '```javascript', 'const plans = [', '  "逛书店", "去看展"', '];', 'const list = plans.map(',
  '  (p, i) => `${i + 1}. ${p}`', ');', 'console.log(list.join("\\n"));', '```', '',
  '发给朋友前，还可以补上这两项信息。', '- 集合时间', '- 地铁站出口',
].join('\n');

async function openFixture(browser, viewport, mobile) {
  const page = await browser.newPage({
    offline: true, serviceWorkers: 'block', viewport, isMobile: mobile, hasTouch: mobile,
    deviceScaleFactor: mobile ? 2 : 1, locale: 'zh-CN',
  });
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text()); });
  // Fulfil every asset in memory. There is no HTTP listener or real clipboard.
  await page.route('**/*', route => {
    const url = new URL(route.request().url());
    if (url.origin === origin && url.pathname === '/') {
      return route.fulfill({
        contentType: 'text/html', body: fixture,
        headers: { 'Content-Security-Policy': "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'" },
      });
    }
    if (url.origin === origin && assets.has(url.pathname)) {
      return route.fulfill({ path: path.join(web, url.pathname), contentType: assets.get(url.pathname) });
    }
    errors.push('unexpected request');
    return route.abort();
  });
  await page.addInitScript(() => {
    window.copies = [];
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true, value: { writeText: async text => { window.copies.push(text); } },
    });
  });
  await page.goto(origin);
  page.on('request', () => errors.push('request after fixture load'));
  const output = page.locator('article');
  const render = text => output.evaluate((root, value) => window.SuiText.render(root, value), text);
  const capture = async name => {
    if (!screenshots) return;
    // Let Chrome's native tap highlight fade before saving the feedback state.
    if (mobile) await page.waitForTimeout(500);
    await page.screenshot({ path: path.join(screenshots, name + '.png') });
  };
  const finish = async () => {
    assert.equal(await page.locator('.brand').textContent(), '随行助手');
    assert.deepEqual(errors, []);
    await page.close();
  };
  return { page, output, render, capture, finish };
}

async function desktop(browser) {
  const { page, output, render, capture, finish } = await openFixture(browser, { width: 1280, height: 800 }, false);
  await render('中文，🌱\r\n第二行 `x` 和 ``a`b``\r\n\r\n- 甲\n* 乙\n+ 丙\n3. 今天\n5) 后天\n\n1、清晨\n2）傍晚\n3.14');
  assert.deepEqual(await output.locator(':scope > *').evaluateAll(nodes => nodes.map(n => n.tagName)),
    ['P', 'UL', 'OL', 'OL', 'P']);
  assert.equal(await output.locator('br').count(), 1);
  assert.equal(await output.locator('p').first().innerText(), '中文，🌱\n第二行 x 和 a`b');
  assert.deepEqual(await output.locator('p code').allTextContents(), ['x', 'a`b']);
  assert.equal(await output.getByRole('list').count(), 3);
  assert.equal(await output.getByRole('listitem').count(), 7);
  assert.equal(await output.locator('ol').first().getAttribute('start'), '3');
  assert.equal(await output.locator('ol li').nth(1).getAttribute('value'), '5');
  assert.equal(await output.locator('p').last().textContent(), '3.14');
  console.log('PASS Chinese paragraphs, CRLF, inline code and native flat lists');

  const literal = '<em>原文</em> <img src="https://example.invalid/pic"> ![图片](https://example.invalid/pic) <script>示例</script>';
  await render([literal, '', '```<em>', literal, '```'].join('\n'));
  assert.equal(await output.locator('p').textContent(), literal);
  assert.equal(await output.locator('pre code').textContent(), literal);
  assert.equal(await output.locator('.tag').textContent(), '代码');
  assert.equal(await output.locator('em, img, a, script, iframe, [src], [href], [style]').count(), 0);
  console.log('PASS HTML and image syntax stay literal in paragraphs and code');

  await render('尚未完成 `半截');
  assert.equal(await output.textContent(), '尚未完成 `半截');
  await render('```js');
  assert.equal(await output.getByRole('button').isDisabled(), true);
  const stream = '文字\n\n````js\n  中文\n```\n~~~\n`a`';
  for (let end = 0; end <= stream.length; end++) await render(stream.slice(0, end));
  assert.equal(await output.locator('pre code').textContent(), '  中文\n```\n~~~\n`a`');
  const complete = stream + '\n````\n末行';
  for (let i = 0; i < 10; i++) await render(complete);
  assert.equal(await output.locator('pre').count(), 1);
  assert.equal(await output.getByRole('button').count(), 1);
  assert.equal(await output.locator('p').last().textContent(), '末行');
  await render('');
  assert.equal(await output.evaluate(root => root.childNodes.length), 0);
  console.log('PASS incomplete inline/fenced code, evolving snapshots, 10 rerenders, clear');

  const source = '  中文 `原样`  \n\n\t下一行\n';
  await render('~~~txt\n' + source + '\n~~~\n```\n第二段\n```');
  const copy = output.getByRole('button', { name: '复制代码（第 1 段）' });
  const status = output.getByRole('status').first();
  assert.equal(await copy.getAttribute('type'), 'button');
  assert.equal(await status.getAttribute('aria-live'), 'polite');
  assert.equal(await status.getAttribute('aria-atomic'), 'true');
  await page.keyboard.press('Tab');
  assert.ok(await copy.evaluate(button => button === document.activeElement));
  await page.keyboard.press('Enter');
  assert.equal(await status.textContent(), '已复制');
  assert.ok(await copy.evaluate(button => button === document.activeElement));
  await page.keyboard.press('Tab');
  await page.keyboard.press('Space');
  assert.deepEqual(await page.evaluate(() => window.copies), [source, '第二段']);
  console.log('PASS Tab, Enter, Space, retained focus, named buttons and live status; exact code copied');

  await page.evaluate(() => {
    window.attempts = 0;
    navigator.clipboard.writeText = () => new Promise(resolve => {
      window.attempts++;
      window.finishCopy = resolve;
    });
  });
  await copy.click();
  assert.ok(await copy.isDisabled());
  await page.keyboard.press('Enter');
  assert.equal(await page.evaluate(() => window.attempts), 1);
  assert.equal(await status.textContent(), '正在复制…');
  await render('```\n新消息\n```');
  await page.evaluate(() => window.finishCopy());
  assert.equal(await status.textContent(), '');
  await page.evaluate(() => { navigator.clipboard.writeText = async () => { throw Error('denied'); }; });
  await copy.click();
  assert.equal(await status.textContent(), '请手动复制');
  assert.equal(await output.locator('pre code').textContent(), '新消息');
  assert.equal(await copy.isEnabled(), true);
  await page.evaluate(() => { navigator.clipboard.writeText = async text => { window.copies.push(text); }; });
  await copy.click();
  assert.equal(await status.textContent(), '已复制');
  assert.deepEqual(await page.evaluate(() => window.copies), [source, '第二段', '新消息']);
  console.log('PASS pending copy isolation, denied clipboard with manual fallback and retry');

  await render(sample);
  await capture('desktop');
  await finish();
  console.log('PASS desktop 1280x800, isolated container, no console errors or unexpected requests');
}

async function phone(browser, width, height) {
  const { page, output, render, capture, finish } = await openFixture(browser, { width, height }, true);
  const fits = () => output.evaluate(root =>
    document.documentElement.scrollWidth <= innerWidth && root.scrollWidth <= root.clientWidth &&
    root.querySelector('pre').scrollWidth <= root.querySelector('pre').clientWidth);
  const code = 'x'.repeat(65536 - '```js\n\n```'.length);
  await render('```js\n' + code + '\n```');
  assert.ok(await fits());
  assert.ok(await output.locator('pre code').evaluate((el, source) => el.textContent === source, code));
  await output.getByRole('button').tap();
  assert.ok(await page.evaluate(source => window.copies[0] === source, code));
  await render('`' + 'A'.repeat(500) + '`\n```\n中文\n```');
  assert.ok(await fits());
  console.log(`PASS ${width}px: 65536-byte reply, wrapped long code and inline code, exact touch copy`);

  await render(sample);
  const button = output.getByRole('button');
  const box = await button.boundingBox();
  assert.ok(box.width >= 44 && box.height >= 44);
  if (width === 320) {
    await page.evaluate(() => Object.defineProperty(navigator, 'clipboard', { value: undefined }));
  }
  await button.tap();
  const message = width === 320 ? '请手动复制' : '已复制';
  assert.equal(await output.getByRole('status').textContent(), message);
  assert.ok(await fits());
  assert.ok(await output.evaluate(root => root.getBoundingClientRect().bottom <= innerHeight));
  await capture('mobile-' + width);
  await finish();
  console.log(`PASS ${width}x${height} touch: ${message}, 44px target, no horizontal overflow or unexpected requests`);
}

async function main() {
  if (screenshots) await mkdir(screenshots, { recursive: true });
  const browser = await chromium.launch({ channel: 'chrome', args: ['--disable-background-networking'] });
  try {
    console.log('Offline DOM | Node ' + process.version + ' | Chrome ' + browser.version());
    await desktop(browser);
    await phone(browser, 390, 844);
    await phone(browser, 320, 740);
  } finally {
    await browser.close();
  }
}

main().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
