'use strict';

const fs = require('node:fs/promises');
const path = require('node:path');
const http = require('node:http');
const https = require('node:https');
const { state } = require('./fixtures.cjs');

const assets = new Set([
  '/', '/mark.svg', '/style.css', '/app.js', '/chat.css', '/chat.js', '/tasks.css',
  '/tasks.js', '/library.css', '/library.js', '/jobs.css', '/jobs.js',
  '/personalization.js', '/personalization.css', '/deployment.js', '/cloud_settings.js',
  '/cloud_settings.css', '/appearance.css', '/harness.js', '/harness.css',
  '/profiles.js', '/text.js', '/manifest.webmanifest',
  '/icons/icon-192.png', '/icons/icon-512.png', '/icons/apple-touch-icon.png',
]);

function loopback(value) {
  if (!/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(?::\d{1,5})?\/?$/i.test(value)) {
    throw new Error('loopback origin required');
  }
  const url = new URL(value);
  if (url.port === '0') throw new Error('invalid port');
  return url.origin;
}

// Do not forward browser headers, cookies, query strings or redirects. Pin
// localhost to IPv4 loopback even on machines with a custom hosts file.
function localAsset(origin, pathname) {
  const url = new URL(origin);
  const client = url.protocol === 'https:' ? https : http;
  return new Promise((resolve, reject) => {
    const req = client.get({
      hostname: url.hostname === '[::1]' ? '::1' : '127.0.0.1',
      port: url.port || undefined, path: pathname, headers: { Host: url.host },
      signal: AbortSignal.timeout(5000), agent: false,
    }, res => {
      const chunks = [];
      let length = 0;
      res.on('error', reject);
      if (res.statusCode !== 200) {
        res.destroy();
        reject(new Error('static asset unavailable'));
        return;
      }
      res.on('data', chunk => {
        length += chunk.length;
        if (length > 5 * 1024 * 1024) res.destroy(new Error('oversized asset'));
        else chunks.push(chunk);
      });
      res.on('end', () => {
        const headers = {};
        for (const key of ['content-type', 'content-security-policy', 'x-content-type-options']) {
          if (res.headers[key]) headers[key] = res.headers[key];
        }
        resolve({ headers, body: Buffer.concat(chunks) });
      });
    });
    req.on('error', reject);
  });
}

async function staticAsset(pathname) {
  // Never run a partial app.js in baseline mode, even after merging.
  if (pathname.endsWith('.js')) return { contentType: 'text/javascript', body: '' };
  const name = pathname === '/' ? 'index.html' : pathname.slice(1);
  const type = { '.html': 'text/html', '.css': 'text/css', '.svg': 'image/svg+xml',
    '.png': 'image/png', '.webmanifest': 'application/manifest+json' }[path.extname(name)];
  return { contentType: type, body: await fs.readFile(path.join(__dirname, '../../web', name)) };
}

// No route continues onto the network. Only explicitly listed static GETs
// can leave the browser via localAsset. The two API replies stay in memory.
async function intercept(context, origin, signedIn, issues) {
  const base = origin || 'http://127.0.0.1';
  await context.setOffline(true);
  await context.routeWebSocket('**/*', socket => {
    issues.push('websocket-blocked');
    return socket.close();
  });
  await context.route('**/*', async route => {
    const req = route.request();
    const { origin: requested, pathname } = new URL(req.url());
    if (requested === base && req.method() === 'GET' && assets.has(pathname)) {
      try {
        const response = origin ? await localAsset(base, pathname) : await staticAsset(pathname);
        return await route.fulfill(response);
      } catch {
        issues.push('asset:' + pathname);
        return route.abort();
      }
    }
    if (origin && requested === base && req.method() === 'POST') {
      if (pathname === '/api/state') return route.fulfill({ json: state(signedIn) });
      if (pathname === '/api/chat/list') return route.fulfill({ json: { Threads: [], NextCursor: '' } });
    }
    issues.push(requested === base ? 'unexpected-request' : 'off-origin-blocked');
    return route.abort();
  });
  return base;
}

module.exports = { loopback, intercept };
