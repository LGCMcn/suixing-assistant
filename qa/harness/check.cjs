// node qa/harness/check.cjs [截图目录]。只加载内存中的静态资源，ctx.api 由 mock.js 提供。
'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { chromium } = require('playwright');

const output = process.argv[2];
const chrome = process.env.CHROME_PATH || path.join(process.env.ProgramFiles || '', 'Google/Chrome/Application/chrome.exe');
const origin = 'http://127.0.0.1';
const web = name => fs.readFileSync(path.resolve(__dirname, '../../web', name), 'utf8');
const appearance = fs.existsSync(path.resolve(__dirname, '../../web/appearance.css'));
const assets = new Map([
  ['/', ['text/html', '<!doctype html><html lang="zh-CN"><meta charset="utf-8">' +
    '<meta name="viewport" content="width=device-width,initial-scale=1">' +
    '<link rel="stylesheet" href="/style.css"><link rel="stylesheet" href="/jobs.css">' +
    '<link rel="stylesheet" href="/harness.css">' +
    (appearance ? '<link rel="stylesheet" href="/appearance.css">' : '') +
    '<script defer src="/harness.js"></script><script defer src="/jobs.js"></script>' +
    '<script defer src="/mock.js"></script><body><main><section id="jobs"></section></main></body></html>']],
  ['/mock.js', ['text/javascript', fs.readFileSync(path.join(__dirname, 'mock.js'), 'utf8')]]
]);
for (const name of ['harness.js', 'jobs.js', 'style.css', 'jobs.css', 'harness.css', ...(appearance ? ['appearance.css'] : [])]) {
  assets.set('/' + name, [name.endsWith('.css') ? 'text/css' : 'text/javascript', web(name)]);
}
const uuid = /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/;
const plan = JSON.stringify({ steps: [
  { title: '检查项目', command: 'go vet ./...' },
  { title: '测试', command: 'go test ./...' },
  { title: '构建', command: 'go build ./...' }
] });
const calls = (page, route) => page.evaluate(route =>
  mock.calls.filter(c => c.path === route).map(c => c.body), route);
const mount = (page, options) => page.evaluate(options => mountFixture(options), options);
const press = (page, text) => page.getByRole('button', { name: text, exact: true }).click();
const shot = async (page, name) => {
  const faults = await page.evaluate(() => {
    const problems = [];
    if (document.documentElement.scrollWidth > innerWidth) problems.push('横向溢出');
    for (const e of document.querySelectorAll('button, ol, article, fieldset, .jb-panel')) {
      const box = e.getBoundingClientRect();
      if (box.height && (e.scrollWidth > e.clientWidth + 1 ||
          (e.tagName === 'BUTTON' && box.height < 44))) problems.push(e.outerHTML.slice(0, 90));
    }
    return problems;
  });
  assert.deepEqual(faults, [], name);
  if (output) await page.screenshot({ path: path.join(output, name + '.png'), fullPage: !name.includes('confirm') });
};

async function manual(page, width) {
  await mount(page, { noModel: true, command: 'echo offline' });
  assert.equal(await page.getByRole('textbox', { name: '运行命令' }).inputValue(), 'echo offline');
  await press(page, '多步计划');
  assert.equal(await page.locator('[data-model]').isVisible(), false);
  assert.equal(await page.locator('[data-review]').isDisabled(), true);
  await page.selectOption('[data-example]', '2');
  assert.equal(await page.locator('[data-task]').inputValue(), '');
  await press(page, '替换当前步骤');
  await page.fill('[data-dir]', '/workspace/project');
  await page.locator('[data-task]').first().fill('wc -l batch/sample.csv');
  await press(page, '下移第 1 步');
  assert.equal(await page.locator('[data-task]').nth(1).inputValue(), 'wc -l batch/sample.csv');
  await press(page, '上移第 2 步');
  for (let i = 0; i < 3; ++i) await page.click('[data-add]');
  assert.equal(await page.locator('[data-add]').isDisabled(), true);
  for (const n of [5, 4, 3]) await press(page, '删除第 ' + n + ' 步');
  for (const bad of ['wc -l ../sample.csv', 'go test ./... && go build ./...', 'sort -u /example.txt']) {
    await page.locator('[data-task]').first().fill(bad);
    assert.equal(await page.locator('[data-review]').isDisabled(), true);
  }
  await page.locator('[data-task]').first().fill('wc -l batch/sample.csv');
  await page.fill('[data-dir]', '/workspace/../app');
  assert.equal(await page.locator('[data-review]').isDisabled(), true);
  await page.fill('[data-dir]', '/workspace/app');
  await page.click('.hx-preview summary');
  const script = await page.textContent('[data-script]');
  assert.match(script, /cd \/workspace\/app \|\| exit 1/);
  assert.match(script, /sx_step 1 wc -l batch\/sample\.csv[\s\S]*sx_step 2 head -n 5 data\.csv/);
  assert.match(script, /"\$@" 2>&1 \|\| sx_code=\$\?[\s\S]*\|\| exit "\$sx_code"/);
  assert.equal(await page.textContent('[data-size]'), Buffer.byteLength(script) + ' / 4096 字节');
  await shot(page, width + '-manual');
  await press(page, '核对计划与费用');
  assert.equal(await page.locator('dialog').evaluate(el => el.scrollTop), 0);
  assert.equal(await page.textContent('[data-preview]'), script);
  assert.equal(await page.locator('[data-confirm]').isDisabled(), true);
  await shot(page, width + '-confirm');
  await page.check('.jb-agree input');
  await press(page, '返回修改');
  await page.click('[data-review]');
  assert.equal(await page.isChecked('.jb-agree input'), false);
  await page.keyboard.press('Escape');
  assert.deepEqual(await page.evaluate(() => mock.calls.map(c => c.path)), ['jobs/config', 'jobs/list']);
  await press(page, '单条命令');
  assert.equal(await page.inputValue('[data-command]'), 'echo offline');
  await page.fill('[data-command]', '测'.repeat(1366));
  assert.equal(await page.isDisabled('[data-review]'), true);
  await page.fill('[data-command]', 'echo offline');
  await submit(page);
  assert.equal((await calls(page, 'jobs/start'))[0].Command, 'echo offline');
  await page.evaluate(() => { Object.assign(mock.items[0], { Status: 'done', Output: 'ok' }); });
  await page.click('[data-refresh]');
  await page.click('.jb-list summary');
  await press(page, '带回对话分析');
  assert.equal(await page.evaluate(() => mock.drafts.length), 1);
  console.log('PASS', width, '手工编排、排序和上限、语法约束、脚本预览、逐笔确认、单命令');
}

async function submit(page) {
  await page.click('[data-review]');
  await page.check('.jb-agree input');
  await page.click('[data-confirm]');
  await page.waitForSelector('dialog', { state: 'hidden' });
}

async function assistant(page, width) {
  await mount(page, { config: { Transport: 'ssh' } });
  await press(page, '多步计划');
  assert.equal(await page.locator('[data-model] option').count(), 2);
  await page.fill('[data-goal]', '检查并构建 Go 项目');
  await page.fill('[data-dir]', '/workspace/private');
  await page.evaluate(answer => { mock.answer = '```json\n' + answer + '\n```'; }, plan);
  await press(page, '让模型规划');
  const [request] = await calls(page, 'chat/send');
  assert.equal(request.ID, '');
  assert.equal(request.Model, 'model-b');
  assert.equal(request.ProfileID, 'model-example');
  assert.match(request.RequestID, uuid);
  assert.match(request.Text, /检查并构建 Go 项目/);
  assert.doesNotMatch(request.Text, /workspace|cloud-example/);
  assert.deepEqual(await calls(page, 'chat/watch'), [0, 1].map(Version => ({ ID: 'thread', TurnID: 'turn', Version })));
  assert.equal(await page.locator('[data-task]').inputValue(), '');
  assert.deepEqual(await calls(page, 'jobs/start'), []);
  await shot(page, width + '-suggestion');
  await press(page, '替换当前步骤');
  await page.locator('[data-title]').nth(1).fill('单元测试');
  const script = await page.textContent('[data-script]');
  assert.match(script, /# 单元测试\nsx_step 2 go test \.\/\.\.\./);
  await page.click('[data-review]');
  assert.match(await page.textContent('[data-target]'), /SSH/);
  assert.match(await page.textContent('[data-scope]'), /3 步[\s\S]*workspace\/private[\s\S]*2\. 单元测试 · go test/);
  assert.equal(await page.textContent('[data-preview]'), script);
  assert.deepEqual(await calls(page, 'jobs/start'), []);
  await page.check('.jb-agree input');
  await page.evaluate(() => {
    const b = document.querySelector('[data-confirm]');
    b.click();
    b.click();
  });
  const jobs = await calls(page, 'jobs/start');
  assert.equal(jobs.length, 1);
  const { RequestID } = jobs[0];
  assert.match(RequestID, uuid);
  assert.deepEqual(jobs[0], { RequestID, ProfileID: 'cloud-example', Confirm: true, Command: script });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), Array(3).fill('待回传'));
  assert.equal(await page.isDisabled('[data-review]'), true);
  const tag = script.match(/# suixing-plan-v1 ([0-9a-f]{16})/)[1];
  const mark = (n, v) => '@@sx-' + tag + ':' + n + ':' + v + '@@';
  const Output = [mark(1, 'start'), 'ok', mark(1, 0), mark(2, 'start'),
    '示例日志 <img src=x> REMOVE_ME', mark(2, 2)].join('\r\n');
  const first = await page.evaluate(() => mock.items[0]);
  const failed = { ...first, Status: 'failed', Output, Issue: '模拟失败' };
  // 页面重挂后完全从 jobs/list 恢复，不能依赖当前编辑器。
  const success = [1, 2, 3].flatMap(n => [mark(n, 'start'), 'ok', mark(n, 0)]).join('\n');
  await mount(page, { items: [{ ...first, Status: 'done', Output: success }] });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), Array(3).fill('已通过'));
  assert.deepEqual(await calls(page, 'chat/send'), []);
  await mount(page, { items: [{ ...failed, Output: Output + '\n' + mark(3, 'start') }] });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), Array(3).fill('回执异常'));
  await mount(page, { items: [{ ...failed, Output: '@@sx-unrelated:1:0@@' }], noModel: true });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), Array(3).fill('未确认'));
  assert.equal(await page.getByRole('button', { name: '总结结果' }).count(), 0);
  await mount(page, { items: [failed] });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), ['已通过', '失败 · 退出码 2', '已跳过']);
  assert.equal(await page.locator('#jobs img').count(), 0);
  assert.deepEqual(await calls(page, 'chat/send'), []);
  await shot(page, width + '-failure');
  await press(page, '总结结果');
  assert.deepEqual(await calls(page, 'chat/send'), []);
  assert.match(await page.inputValue('[data-excerpt]'), /REMOVE_ME/);
  await press(page, '放弃发送');
  assert.deepEqual(await calls(page, 'chat/send'), []);
  await press(page, '总结结果');
  await page.fill('[data-excerpt]', '简化后的日志');
  await page.evaluate(() => { mock.answer = '<b>总结</b> 第二步失败'; });
  await press(page, '发送给模型总结');
  const [summary] = await calls(page, 'chat/send');
  assert.equal(summary.ID, '');
  assert.match(summary.Text, /总结[\s\S]*简化后的日志/);
  assert.doesNotMatch(summary.Text, /REMOVE_ME|示例日志|workspace|instance-local/);
  assert.match(await page.textContent('[data-feedback]'), /<b>总结/);
  assert.equal(await page.locator('[data-feedback] b').count(), 0);
  await press(page, '修正计划');
  await page.evaluate(answer => { mock.answer = answer; }, plan);
  assert.equal((await calls(page, 'chat/send')).length, 1);
  await press(page, '发送给模型修正');
  const repair = (await calls(page, 'chat/send'))[1];
  assert.match(repair.Text, /修正[\s\S]*失败 · 退出码 2[\s\S]*示例日志/);
  assert.doesNotMatch(repair.Text, /@@sx-|workspace|instance-local|cloud-example|task-local/);
  assert.equal(await page.locator('[data-task]').inputValue(), '');
  await press(page, '替换步骤和目录');
  assert.equal(await page.inputValue('[data-dir]'), '/workspace/private');
  assert.equal(await page.isVisible('dialog'), false);
  assert.deepEqual(await calls(page, 'jobs/start'), []);
  await press(page, '复用计划');
  assert.equal(await page.isDisabled('[data-review]'), true);
  await press(page, '替换步骤和目录');
  assert.equal(await page.inputValue('[data-dir]'), '/workspace/private');
  await mount(page, { items: [{ ...failed, Output: Output.slice(0, -8) }] });
  assert.deepEqual(await page.locator('.hx-run strong').allTextContents(), ['已通过', '无结束回执', '未确认']);
  await mount(page, { items: [{ ...failed, Output: '测'.repeat(2700) }] });
  await press(page, '修正计划');
  assert.match(await page.inputValue('[data-excerpt]'), /摘录已截断/);
  assert.doesNotMatch(await page.inputValue('[data-excerpt]'), /\ufffd/);
  await press(page, '发送给模型修正');
  assert.ok(Buffer.byteLength((await calls(page, 'chat/send'))[0].Text) <= 8192);
  console.log('PASS', width, '规划、一次提交、失败停止回执、恢复计划、日志摘录与确认发送、修正仅生成候选');
  return failed;
}

async function example(page) {
  await press(page, '多步计划');
  await page.selectOption('[data-example]', '0');
  await press(page, '替换当前步骤');
}

async function guardrails(page, failed) {
  for (const opts of [{ admin: false }, { config: { Admin: false } }, { config: { Enabled: false } },
    { noCloud: true }, { config: { UsedFen: 91 } }, { config: { Zone: '' } }]) {
    await mount(page, opts);
    await example(page);
    assert.equal(await page.isDisabled('[data-review]'), true);
    assert.deepEqual(await calls(page, 'jobs/start'), []);
  }
  await mount(page);
  await example(page);
  await page.evaluate(() => { mock.failList = true; });
  await page.click('[data-refresh]');
  assert.equal(await page.isDisabled('[data-review]'), true);
  for (const change of [{ UsedFen: 22 }, { Transport: 'ssh' }, { Enabled: false }, { Admin: false }]) {
    await mount(page);
    await example(page);
    await page.click('[data-review]');
    await page.check('.jb-agree input');
    await page.evaluate(change => { Object.assign(mock.config, change); }, change);
    await page.click('[data-confirm]');
    assert.deepEqual(await calls(page, 'jobs/start'), []);
    assert.match(await page.textContent('.jb-error'), /未提交/);
  }
  await mount(page);
  await example(page);
  await page.evaluate(() => { mock.lost = true; });
  await submit(page);
  assert.equal((await calls(page, 'jobs/start')).length, 1);
  await page.evaluate(() => { mock.lost = false; });
  await submit(page);
  const requests = await calls(page, 'jobs/start');
  assert.equal(requests.length, 2);
  assert.deepEqual(requests[0], requests[1]);
  await press(page, '取消任务');
  assert.deepEqual(await calls(page, 'jobs/cancel'), [{ ID: 'task-local' }]);
  assert.equal(await page.isDisabled('[data-review]'), true);
  await mount(page, { items: [{ ...failed, Status: 'attention' }] });
  await press(page, '再次回收');
  assert.deepEqual(await calls(page, 'jobs/retry'), [{ ID: 'task-local' }]);
  assert.deepEqual(await calls(page, 'jobs/start'), []);
  await mount(page, { items: [{ ...failed, Command: failed.Command + '# changed' }] });
  assert.equal(await page.locator('.hx-run').count(), 0);
  console.log('PASS 权限、预算、刷新失败、确认时再核对、丢回执复用请求号、取消和再次回收');
}

async function invalid(page) {
  await mount(page);
  await example(page);
  const draft = await page.textContent('[data-script]');
  await page.fill('[data-goal]', '检查构建');
  for (const answer of ['没有 JSON', { steps: [] }, { steps: Array(6).fill({ title: '测试', command: 'npm test' }) },
    { steps: [{ title: '测试\n新增一行', command: 'npm test' }] },
    { steps: [{ title: '测试', command: 'npm test; npm test' }] },
    { steps: [{ title: '测试', command: 'wc -l $(example).txt' }] }]) {
    await page.evaluate(answer => { mock.answer = answer; }, typeof answer === 'string' ? answer : JSON.stringify(answer));
    await press(page, '让模型规划');
    assert.equal(await page.isVisible('[data-proposal]'), false);
    assert.match(await page.textContent('[data-feedback]'), /已保留/);
    assert.equal(await page.textContent('[data-script]'), draft);
  }
  await page.evaluate(answer => { mock.answer = answer; mock.mismatch = true; }, plan);
  await press(page, '让模型规划');
  assert.match(await page.textContent('[data-feedback]'), /不匹配/);
  await page.evaluate(() => { mock.hold = true; });
  await press(page, '让模型规划');
  assert.equal(await page.isDisabled('[data-review]'), true);
  await press(page, '停止生成');
  assert.deepEqual(await calls(page, 'chat/stop'), [{ ID: 'thread', TurnID: 'turn' }]);
  assert.equal(await page.textContent('[data-script]'), draft);
  await press(page, '让模型规划');
  await page.evaluate(() => SuiJobs.unmount());
  assert.ok(await page.evaluate(() => mock.aborted));
  assert.equal(await page.textContent('#jobs'), '');
  assert.deepEqual(await calls(page, 'jobs/start'), []);
  console.log('PASS 异常回答保留草稿、停止生成、页面卸载中止请求');
}

async function main() {
  const browser = await chromium.launch({ headless: true, executablePath: fs.existsSync(chrome) ? chrome : undefined });
  const errors = [];
  try {
    for (const width of [1180, 360]) {
      const context = await browser.newContext({ offline: true, serviceWorkers: 'block', locale: 'zh-CN',
        viewport: { width, height: 820 }, isMobile: width < 500, hasTouch: width < 500 });
      await context.route('**/*', route => {
        const req = route.request();
        const url = new URL(req.url());
        const asset = req.method() === 'GET' && url.origin === origin && assets.get(url.pathname);
        if (!asset) {
          errors.push('意外网络请求 ' + url.pathname);
          return route.abort();
        }
        return route.fulfill({ contentType: asset[0] + '; charset=utf-8', body: asset[1],
          headers: { 'Content-Security-Policy': "default-src 'self'; connect-src 'none'; img-src 'none'" } });
      });
      const page = await context.newPage();
      page.setDefaultTimeout(3500);
      page.on('pageerror', e => { errors.push(e.message); console.error(e.message); });
      await page.goto(origin);
      await manual(page, width);
      const failed = await assistant(page, width);
      if (width > 500) {
        await guardrails(page, failed);
        await invalid(page);
      }
      assert.deepEqual(await page.evaluate(() => badCalls), []);
      await context.close();
    }
  } finally {
    await browser.close();
  }
  assert.deepEqual(errors, []);
  console.log('PASS 仅使用本地模拟资源，页面错误和意外网络请求均为 0');
}
main().catch(err => { console.error(err); process.exitCode = 1; });
