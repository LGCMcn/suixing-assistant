// Build the Go service into an isolated temporary directory first.
// node qa/connections/smoke.cjs <temporary executable> [screenshot directory]
const { strict: assert } = require('node:assert');
const { randomUUID } = require('node:crypto');
const fs = require('node:fs/promises');
const path = require('node:path');
const run = require('./harness.cjs');

const [, , binary, evidence] = process.argv;
const longLabel = '设计协作组' + 'A'.repeat(59);
const longModel = 'design/' + 'x'.repeat(153);

async function exercise(page, post) {
  const find = s => page.locator(s);
  const click = s => find(s).click();
  const fill = (s, value) => find(s).fill(value);
  const text = s => find(s).textContent();
  const value = s => find(s).inputValue();
  const disabled = s => find(s).isDisabled();
  const required = s => find(s).evaluate(n => n.required);
  const calls = () => page.evaluate(() => qa.calls);
  const lastCall = async () => (await calls()).at(-1);
  const profiles = async () => (await post('state', {})).Profiles;
  const show = kind => page.evaluate(k => qa.show(k), kind);
  async function checkProviders(kind) {
    const options = await find('#provider option').evaluateAll(items => items.map(o => o.value));
    const expected = await page.evaluate(k => qa.ctx.state.Providers.filter(p => p.Kind === k).map(p => p.ID), kind);
    assert.deepEqual(options, expected);
  }
  const edit = label => find('#list .item').filter({ hasText: label }).locator('button').click();
  const ready = () => page.waitForFunction(() =>
    !document.querySelector('dialog[open]') && !document.getElementById('profiles').inert);
  async function add(provider, label) {
    await click('#new');
    await find('#provider').selectOption(provider);
    await fill('#label', label);
    await blank();
  }
  async function save() {
    await click('#save-profile');
    await ready();
    await blank();
    assert.equal((await lastCall()).path, 'profiles/save');
  }
  async function blank() {
    assert.ok(await page.evaluate(() => ['access', 'secret'].every(id => {
      const n = document.getElementById(id);
      return n.type === 'password' && !n.value && !n.getAttribute('value');
    })), '凭据必须为空且使用密码输入框');
  }
  async function select(label) {
    await click('#switch');
    await find('#options button').filter({ hasText: label }).click();
    await ready();
    assert.equal((await lastCall()).path, 'profiles/select');
  }
  async function screenshot(name) {
    await blank();
    const overflow = await page.evaluate(() => {
      const nodes = document.querySelectorAll('html, #profiles, .selection, .item, dialog[open], #options, #options button, #connection, #catalog');
      return [...nodes].filter(n => n.clientWidth && n.scrollWidth > n.clientWidth + 1)
        .map(n => n.id || n.className || n.tagName);
    });
    assert.deepEqual(overflow, [], name + ' 横向溢出');
    if (evidence) {
      await fs.mkdir(evidence, { recursive: true });
      await page.screenshot({ path: path.join(evidence, name + '.png'), fullPage: !await find('dialog[open]').count() });
    }
  }

  assert.equal(await find('#list .item').count(), 0);
  assert.ok(await disabled('#switch'));
  await add('openai', '文案助手');
  await checkProviders('model');
  assert.equal(await value('#protocol'), 'responses');
  assert.equal(await value('#endpoint'), 'https://api.openai.com/v1');
  assert.ok(await required('#secret') && await disabled('#discover'));
  await fill('#secret', randomUUID());
  await save();
  assert.ok(await disabled('#switch'));
  await edit('文案助手');
  await blank();
  assert.ok(await disabled('#provider') && !await disabled('#discover'));
  await page.evaluate(() => { qa.catalog = { Models: ['alpha', 'alpha', 'beta'], More: true }; });
  await click('#discover');
  assert.deepEqual((await lastCall()).fields, ['ID']);
  assert.equal(await find('#remote-model option').count(), 2);
  assert.match(await text('#discover-note'), /部分/);
  await fill('#models', ' alpha \nalpha\n');
  await click('#include');
  assert.equal(await value('#models'), 'alpha');
  await find('#remote-model').selectOption('beta');
  await click('#include');
  assert.equal(await value('#models'), 'alpha\nbeta');
  await fill('#models', 'alpha\nbeta,alpha，gamma\n gamma ');
  await save();
  assert.ok(!(await lastCall()).hasSecret);
  assert.deepEqual((await profiles())[0].Models, ['alpha', 'beta', 'gamma']);
  await select('beta');
  assert.equal(await text('#chosen'), 'beta');
  console.log('通过 · 空状态、保存后读取、目录分页提示、手填和在线去重、默认模型持久化');

  await add('openai', longLabel);
  await fill('#models', longModel);
  await fill('#secret', randomUUID());
  await save();
  await add('custom', '手动配置 <b>测试</b>');
  await fill('#endpoint', 'https://model.example.invalid/v1/');
  await fill('#secret', randomUUID());
  await fill('#models', 'offline-small');
  await save();
  assert.equal(await find('#list b').count(), 0);
  assert.match(await text('#list'), /不能在线请求/);
  await edit('手动配置');
  assert.match(await text('#discover-note'), /不能在线请求/);
  assert.ok(await disabled('#discover'));
  const before = (await calls()).length;
  await find('#discover').dispatchEvent('click');
  await click('#editor .close');
  assert.equal((await calls()).length, before);
  await screenshot('model-desktop');
  await page.setViewportSize({ width: 390, height: 844 });
  await select(longModel);
  await screenshot('model-390');
  await click('#switch');
  assert.equal(await find('#options .active').count(), 1);
  await screenshot('picker-390');
  await click('#picker .close');
  await select('beta');
  assert.equal((await profiles()).filter(p => p.Default).length, 1);
  console.log('通过 · 同服务商多连接、自定义禁用、纯文本标签、64 字符名称和 160 字符模型、390px 切换');

  await edit('手动配置');
  await fill('#label', '研究助手');
  await fill('#endpoint', 'https://catalog.example.invalid/v1');
  await find('#protocol').selectOption('messages');
  await fill('#secret', randomUUID());
  await save();
  assert.ok((await profiles()).find(p => p.Label === '研究助手').CanList);
  await edit('研究助手');
  await click('#discover');
  await find('#include').scrollIntoViewIfNeeded();
  await screenshot('catalog-390');
  await fill('#secret', randomUUID());
  assert.ok(await find('#catalog').isHidden() && await disabled('#discover'));
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true })));
  await blank();
  assert.ok(await find('#editor').isHidden());
  console.log('通过 · 自定义地址获许可、Messages 协议、编辑密钥使目录失效、模拟 pagehide 清空');

  await edit('文案助手');
  await page.evaluate(() => { qa.catalog = { Models: [], More: false }; });
  await click('#discover');
  assert.match(await text('#discover-note'), /手填/);
  await page.evaluate(() => { qa.catalog = { error: '模拟读取失败' }; });
  await click('#discover');
  assert.match(await text('#discover-note'), /模拟读取失败/);
  assert.ok(await find('#catalog').isHidden());
  await fill('#endpoint', 'https://api.openai.com/v1/');
  assert.ok(!await required('#secret'));
  await fill('#endpoint', 'https://other.example.invalid/v1');
  assert.ok(await required('#secret') && await disabled('#discover'));
  await fill('#endpoint', 'https://api.openai.com/v1');
  await find('#protocol').selectOption('messages');
  assert.ok(await required('#secret') && await disabled('#discover'));
  await fill('#secret', randomUUID());
  await click('#editor .actions [data-close]');
  await blank();
  assert.equal((await profiles())[0].Protocol, 'responses');
  await edit('文案助手');
  await find('#protocol').selectOption('chat');
  await fill('#secret', randomUUID());
  await save();
  assert.equal((await profiles())[0].Protocol, 'chat');
  await edit('文案助手');
  await fill('#label', longLabel);
  await click('#save-profile');
  await find('#editor-error').waitFor({ state: 'visible' });
  assert.match(await text('#editor-error'), /连接名称/);
  await fill('#label', '文案助手');
  await fill('#models', 'gamma');
  await page.evaluate(() => { qa.failRefresh = true; });
  await save();
  const writes = (await calls()).length;
  await click('#list button');
  await ready();
  assert.equal((await calls()).length, writes);
  assert.equal(await text('#chosen'), '尚未选择');
  assert.ok(!(await profiles())[0].Default);
  console.log('通过 · 空目录和失败提示、协议及地址重填、取消、重名 409、移除默认模型与刷新重试');

  await edit('文案助手');
  await page.evaluate(() => { qa.catalog = { Models: ['stale'], More: false }; qa.holdList = true; });
  await click('#discover');
  await page.keyboard.press('Escape');
  await blank();
  await edit(longLabel);
  await page.evaluate(() => qa.releaseList());
  assert.ok(await page.evaluate(() => qa.listAborted));
  assert.ok(await find('#catalog').isHidden());
  assert.equal(await value('#models'), longModel);
  await page.evaluate(() => { qa.holdList = true; qa.listAborted = false; });
  await click('#discover');
  await show('cloud');
  await page.evaluate(() => qa.releaseList());
  assert.ok(await page.evaluate(() => qa.listAborted));
  assert.equal(await find('dialog[open], #remote-model option, #list .item').count(), 0);
  await blank();
  console.log('通过 · Esc、切页、重复卸载、忽略已取消请求的迟到响应');

  const startCloud = (await calls()).length;
  await add('tencent', '华南开发');
  await checkProviders('cloud');
  assert.equal(await text('#access-label'), 'SecretId');
  assert.equal(await text('#secret-label'), 'SecretKey');
  assert.equal(await value('#region'), 'ap-guangzhou');
  assert.ok(await find('#models-row').isHidden() && await find('#protocol-row').isHidden());
  await fill('#access', randomUUID());
  assert.ok(await required('#secret'));
  await fill('#secret', randomUUID());
  await save();
  await add('tencent', '华东项目');
  await fill('#access', randomUUID());
  await fill('#secret', randomUUID());
  await find('#provider').selectOption('aliyun');
  await blank();
  assert.equal(await text('#access-label'), 'AccessKey ID');
  assert.equal(await text('#secret-label'), 'AccessKey Secret');
  assert.equal(await value('#region'), 'cn-hangzhou');
  assert.equal(await value('#endpoint'), 'https://ecs.cn-hangzhou.aliyuncs.com');
  await fill('#access', randomUUID());
  await fill('#secret', randomUUID());
  await save();
  await select('华南开发');
  assert.equal((await lastCall()).model, '');
  await select('华东项目');
  await screenshot('cloud-390');
  await edit('华东项目');
  await screenshot('aliyun-390');
  assert.ok(!await required('#access') && !await required('#secret'));
  await fill('#access', randomUUID());
  assert.ok(await required('#secret'));
  await fill('#access', '');
  await fill('#secret', randomUUID());
  assert.ok(await required('#access'));
  await fill('#secret', '');
  await fill('#label', '华东研发');
  await save();
  assert.ok(!(await lastCall()).hasAccess && !(await lastCall()).hasSecret);
  await edit('华南开发');
  await screenshot('tencent-390');
  await fill('#region', 'ap-shanghai');
  assert.ok(await required('#access') && await required('#secret'));
  await fill('#region', 'ap-guangzhou');
  assert.ok(!await required('#access') && !await required('#secret'));
  await fill('#endpoint', 'https://cloud.example.invalid');
  assert.ok(await required('#access') && await required('#secret'));
  await fill('#region', 'ap-shanghai');
  await fill('#access', randomUUID());
  await fill('#secret', randomUUID());
  await save();
  const cloud = (await profiles()).filter(p => ['tencent', 'aliyun'].includes(p.Provider));
  assert.deepEqual(cloud.map(p => [p.Protocol, p.Region, p.Models, p.Default]), [
    ['cvm', 'ap-shanghai', [], false], ['ecs', 'cn-hangzhou', [], true]
  ]);
  assert.equal(cloud[0].Endpoint, 'https://cloud.example.invalid');
  assert.ok((await calls()).slice(startCloud).every(c => ['profiles/save', 'profiles/select'].includes(c.path)));
  await page.setViewportSize({ width: 1280, height: 900 });
  await screenshot('cloud-desktop');
  console.log('通过 · 腾讯云与阿里云、地域和端点、双项重填和留空、云默认项、只保存不访问云');

  await edit('华东研发');
  page.once('dialog', d => d.dismiss());
  await click('#remove');
  assert.equal(await find('#editor[open]').count(), 1);
  page.once('dialog', d => d.accept());
  await click('#remove');
  await ready();
  assert.equal((await lastCall()).path, 'profiles/delete');
  assert.equal(await text('#chosen'), '尚未选择');
  assert.equal(await find('#list .item').count(), 1);
  await edit('华南开发');
  await fill('#access', randomUUID());
  await fill('#secret', randomUUID());
  await show(null);
  await blank();
  assert.equal(await text('#list'), '');
  assert.equal(await value('#region'), '');
  await show('model');
  await edit('文案助手');
  await page.evaluate(() => { qa.holdRefresh = true; });
  await click('#save-profile');
  await page.waitForFunction(() => !!qa.releaseRefresh);
  await show(null);
  const invite = await post('admin/invite', {});
  await post('register', { Name: '演示乙', Password: randomUUID(), Code: invite.Code });
  await show('model');
  await page.evaluate(() => qa.releaseRefresh());
  assert.equal(await find('#list .item').count(), 0);
  await show('cloud');
  assert.equal(await find('#list .item').count(), 0);
  await add('tencent', '华南开发');
  await fill('#access', randomUUID());
  await fill('#secret', randomUUID());
  await save();
  assert.equal((await profiles()).length, 1);
  const history = await calls();
  for (const call of history) {
    const fields = {
      'profiles/models': ['ID'], 'profiles/delete': ['ID'], 'profiles/select': ['ID', 'Model'],
      'profiles/save': ['AccessID', 'Endpoint', 'ID', 'Label', 'Models', 'Protocol', 'Provider', 'Region', 'Secret']
    };
    assert.deepEqual(call.fields, fields[call.path]);
  }
  console.log('通过 · 确认与取消删除、离页清密、切账号时旧刷新不回写、第二账号重用名称、请求字段');
  console.log('连接操作总数 ' + history.length + '，其中离线目录请求 ' + history.filter(c => c.path === 'profiles/models').length);
}

run(binary, exercise).catch(error => {
  console.error(error.stack);
  process.exitCode = 1;
});
