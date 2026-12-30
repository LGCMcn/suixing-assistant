'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { execFile } = require('node:child_process');
const { promisify } = require('node:util');
const fs = require('node:fs/promises');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { loopback } = require('./source.cjs');
const { mountStatic, labels } = require('./fixtures.cjs');

const execute = promisify(execFile);
const script = path.join(__dirname, 'check.cjs');
const marker = 'synthetic-display-marker';

test('accept loopback roots only and suppress rejected input in diagnostics', async () => {
  for (const url of ['http://127.0.0.1:9000/', 'http://localhost', 'https://[::1]:9443']) {
    assert.equal(loopback(url), new URL(url).origin);
  }
  for (const url of ['https://example.invalid', 'http://localhost.invalid', 'http://127.0.0.1@localhost',
    'http://127.0.0.1:0/', 'http://localhost/api/state', 'http://localhost/#x', 'file:///']) {
    assert.throws(() => loopback(url));
  }
  await assert.rejects(execute(process.execPath, [script, '--url', 'http://localhost/?' + marker,
    '--out', os.tmpdir()]), err => err.code === 2 && !err.stderr.includes(marker));
});

// Local-only stand-in for the absent outer app. Do not import or execute
// production JS in these regression tests. Serve only known static files.
async function site(t, broken) {
  const calls = [];
  const web = path.join(__dirname, '../../web');
  const read = name => fs.readFile(path.join(web, name), 'utf8');
  // Keep the test independent of the script bundle introduced at integration.
  const html = (await read('index.html')).replace(/<head[^>]*>[\s\S]*?<\/head>/i, `<head>
    <meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
    <link rel="stylesheet" href="/style.css"><script defer src="/app.js"></script></head>`);
  const app = `
    const mount = ${mountStatic.toString()};
    const api = path => fetch('/api/' + path, {
      method: 'POST', body: '{}', headers: {'Content-Type':'application/json','X-Assistant':'settings-v1'}
    }).then(r => r.json());
    api('state').then(async snapshot => {
      mount(snapshot);
      document.querySelector('#username').value = '${marker}';
      if (!snapshot.User) return;
      const list = await api('chat/list');
      if (list.Threads.length) throw new Error();
      const chat = document.querySelector('#chat') || document.createElement('section');
      chat.id = 'chat';
      chat.hidden = false;
      const field = document.createElement('textarea');
      field.setAttribute('aria-label', '对话');
      field.value = '${marker}';
      chat.replaceChildren(field);
      document.querySelector('main').append(chat);
      const profiles = document.querySelector('#profiles');
      profiles.hidden = true;
      document.querySelector('[data-page="model"]').onclick = () => {
        chat.hidden = true;
        profiles.hidden = false;
      };
      if (${broken}) {
        document.querySelector('#editor').addEventListener('keydown', e => {
          if (e.key === 'Tab') e.preventDefault();
        });
        api('unavailable').catch(() => {});
      }
    });`;
  const faults = `
    #app::after { content:""; position:absolute; top:0; left:0; width:150vw; height:1px }
    #logout { position:fixed; top:0; right:16px; height:24px; min-height:0; padding:0 }
    #username:focus { outline:none; box-shadow:none }
    #new { width:16px; height:16px; min-height:0; padding:0; overflow:hidden }
    #chosen, #list strong { display:block; white-space:nowrap; overflow:hidden }
    #editor::after { content:""; position:fixed; inset:0; z-index:10 }
    #picker { min-width:110vw }`;
  const files = new Map([
    ['/', ['text/html', html]], ['/app.js', ['text/javascript', app]],
    ['/style.css', ['text/css', await read('style.css') + (broken ? faults : '')]],
    ['/mark.svg', ['image/svg+xml', await read('mark.svg')]],
  ]);
  const server = http.createServer((req, res) => {
    calls.push([req.method, req.url]);
    const asset = files.get(req.url);
    if (!asset) return res.writeHead(404).end();
    res.writeHead(200, {
      'Content-Type': asset[0] + '; charset=utf-8',
      'Content-Security-Policy': "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'",
    });
    res.end(asset[1]);
  });
  await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
  t.after(() => new Promise(resolve => server.close(resolve)));
  return { url: 'http://127.0.0.1:' + server.address().port, calls, files };
}

async function exercise(t, broken) {
  const { url, calls, files } = await site(t, broken);
  const out = await fs.mkdtemp(path.join(os.tmpdir(), 'r01-25-'));
  const result = await execute(process.execPath, [script, '--url', url, '--out', out],
    { windowsHide: true, timeout: 120000 }).catch(err => err);
  assert.equal(result.code ?? 0, broken ? 1 : 0, result.stdout + result.stderr);
  assert.ok(calls.some(([, file]) => file === '/app.js'));
  assert.ok(calls.every(([method, file]) => method === 'GET' && files.has(file)));
  const json = await fs.readFile(path.join(out, 'report.json'), 'utf8');
  for (const value of [marker, labels.long, labels.chinese, url, out]) assert.ok(!json.includes(value));
  const report = JSON.parse(json);
  assert.equal(report.mode, 'loopback-mock');
  assert.deepEqual(report.views.map(v => v.width), [320, 390, 430, 768, 1440]);
  return { report, out };
}

test('loopback UI with mocked API, keyboard cycle, geometry and masked PNG dimensions', async t => {
  const { report, out } = await exercise(t, false);
  assert.equal(report.summary.fail, 0);
  for (const { width, height, scenes } of report.views) {
    assert.deepEqual(scenes.map(s => s.id).sort(), ['chat', 'editor', 'login', 'picker', 'profiles']);
    for (const scene of scenes) {
      assert.ok(scene.screenshot);
      for (const file of [scene.screenshot, scene.footerScreenshot].filter(Boolean)) {
        const png = await fs.readFile(path.join(out, file));
        assert.equal(png.readUInt32BE(16), width);
        assert.equal(png.readUInt32BE(20), height);
      }
      if (['editor', 'picker'].includes(scene.id)) {
        assert.ok(scene.checks.some(c => c.rule === 'modal-tab-cycle' && c.reached === c.total && c.total > 1));
      }
    }
  }
});

test('negative fixture detects blocked API, overflow, clipped names, unsafe targets, focus trap and occlusion', async t => {
  const { report } = await exercise(t, true);
  const failures = report.views[0].scenes.flatMap(s => s.checks).filter(c => c.status === 'fail');
  for (const rule of ['unexpected-request', 'horizontal-overflow', 'wrap-long', 'wrap-chinese',
    'safe-centre', 'touch-min', 'focus-indicator', 'modal-tab-cycle', 'hit-centre', 'dialog-bounds']) {
    assert.ok(failures.some(c => c.rule === rule), rule);
  }
  assert.ok(failures.some(c => c.rule === 'hit-centre' && c.target === '#provider'));
});
