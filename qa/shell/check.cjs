// Run with node qa/shell/check.cjs. No browser or service required.
'use strict';
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const read = name => readFileSync(path.join(__dirname, '../../web', name), 'utf8');
const html = read('index.html');
const js = read('app.js');

const ids = [...html.matchAll(/\bid="([^"]+)"/g)].map(match => match[1]);
assert.equal(ids.length, new Set(ids).size, 'duplicate HTML id');
const required = [
  'load', 'auth', 'sign', 'app', 'chat', 'library', 'jobs', 'tasks', 'profiles', 'account', 'admin',
  'identity-editor', 'site-editor', 'settings', 'cloud-settings', 'deployment-settings', 'heading', 'intro', 'new', 'selection-label', 'chosen', 'chosen-info', 'switch',
  'list-title', 'list', 'foot', 'editor', 'editor-title', 'connection', 'provider',
  'label', 'protocol-row', 'protocol', 'region-row', 'region', 'endpoint', 'endpoint-tip',
  'access-row', 'access-label', 'access', 'secret-label', 'secret', 'key-tip', 'models-row',
  'models', 'discover', 'discover-note', 'catalog', 'remote-model', 'include', 'editor-error',
  'remove', 'save-profile', 'picker', 'picker-title', 'options', 'picker-error'
];
for (const id of [...required, ...Array.from(js.matchAll(/\$\('([^']+)'\)/g), m => m[1])]) {
  assert(ids.includes(id), 'missing #' + id);
}
assert.equal((html.match(/\bdata-close\b/g) || []).length, 3);
const scripts = html.match(/<script\b[^>]*>/g);
assert(scripts.every(tag => /\bdefer\b/.test(tag)));
const urls = tags => tags.map(tag => tag.match(/(?:src|href)="([^"]+)"/)[1]);
assert.deepEqual(urls(scripts), [
  '/personalization.js', '/deployment.js', '/cloud_settings.js', '/profiles.js', '/text.js', '/chat.js', '/tasks.js', '/library.js', '/harness.js', '/jobs.js', '/app.js'
]);
assert.deepEqual(urls(html.match(/<link rel="stylesheet"[^>]*>/g)), [
  '/style.css', '/chat.css', '/tasks.css', '/library.css', '/jobs.css',
  '/personalization.css', '/cloud_settings.css', '/harness.css', '/appearance.css'
]);
assert.match(html, /rel="manifest" href="\/manifest.webmanifest"/);
assert.match(html, /rel="apple-touch-icon" href="\/icons\/apple-touch-icon.png"/);
assert.doesNotMatch(js, /\b(localStorage|sessionStorage|indexedDB|caches|innerHTML|outerHTML|insertAdjacentHTML)\b|document\.cookie/);
assert.doesNotMatch(html, /\son\w+=/i);
console.log('PASS shell markup, component assets, ID bindings and storage/HTML guardrails (' + ids.length + ' IDs)');
