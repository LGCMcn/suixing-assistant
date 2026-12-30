'use strict';

// Serialized by Playwright. Keep user text, URLs, dynamic ids and field values
// in the page. Only report structural selectors, rule ids and measurements.
function audit({ scope, width, insets, labels, focusOnly = false }) {
  const root = document.querySelector(scope);
  const checks = [];
  const known = new Set(('auth username password submit-auth app profiles list chosen new switch ' +
    'editor picker connection provider label protocol endpoint secret models save-profile ' +
    'chat logout options alternate discover').split(' '));
  function locate(node) {
    const parts = [];
    while (node && node !== document.documentElement) {
      if (known.has(node.id)) {
        parts.unshift('#' + node.id);
        break;
      }
      const index = Array.prototype.indexOf.call(node.parentElement.children, node) + 1;
      parts.unshift(':nth-child(' + index + ')');
      node = node.parentElement;
    }
    if (node === document.documentElement) parts.unshift('html');
    return parts.join(' > ') || 'html';
  }
  function check(rule, target, ok, metrics = {}, advisory = false) {
    checks.push({ rule, target, status: ok ? 'pass' : advisory ? 'warn' : 'fail', ...metrics });
  }
  const visible = node => node.getClientRects().length > 0 &&
    getComputedStyle(node).visibility === 'visible';
  const box = rect => ({
    x: Math.round(rect.x), y: Math.round(rect.y),
    w: Math.round(rect.width), h: Math.round(rect.height),
  });
  function hit(node, r) {
    const x = r.x + r.width / 2, y = r.y + r.height / 2;
    const top = document.elementFromPoint(x, y);
    const clear = !!top && node.contains(top);
    const safe = x >= insets.left && x < width - insets.right &&
      y >= insets.top && y < innerHeight - insets.bottom;
    return { clear, safe, blockedBy: clear ? undefined : (top ? locate(top) : 'viewport') };
  }
  if (!root || !visible(root)) {
    check('visible', scope, false);
    return checks;
  }
  if (focusOnly) {
    const active = document.activeElement;
    const style = getComputedStyle(active);
    const r = active.getBoundingClientRect();
    const { clear, safe, blockedBy } = hit(active, r);
    const outline = style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0 &&
      style.outlineColor !== 'rgba(0, 0, 0, 0)';
    const ring = active.matches(':focus-visible') && (outline || style.boxShadow !== 'none');
    check('focus-in-scope', scope, root.contains(active), { active: locate(active) });
    check('focus-indicator', locate(active), ring);
    check('focus-unobscured', locate(active), clear && safe, { ...box(r), safe, blockedBy });
    return checks;
  }

  const doc = document.documentElement;
  const meta = document.querySelector('meta[name=viewport]')?.content || '';
  check('viewport', 'html', doc.clientWidth === width && /width\s*=\s*device-width/i.test(meta),
    { viewport: doc.clientWidth });
  if (width <= 768) check('viewport-fit', 'head', /viewport-fit\s*=\s*cover/i.test(meta), {}, true);
  check('allow-zoom', 'head', !/user-scalable\s*=\s*(no|0)\b|maximum-scale\s*=\s*1(?:\.0*)?(?:,|$)/i.test(meta));
  check('language', 'html', /^zh\b/i.test(doc.lang));
  check('horizontal-overflow', 'html', doc.scrollWidth <= doc.clientWidth + 1,
    { scroll: doc.scrollWidth, client: doc.clientWidth });
  if (doc.scrollWidth > width + 1) {
    const offender = [...root.querySelectorAll('*')].find(n => n.getBoundingClientRect().right > width + 1);
    if (offender) check('overflow-source', locate(offender), false, box(offender.getBoundingClientRect()));
  }
  if (scope === 'body') {
    for (const selector of ['#auth', '#sign', '#username', '#password', '#app', '#profiles',
      '#new', '#switch', 'dialog#editor', 'dialog#picker']) {
      check('static-hook', selector, document.querySelectorAll(selector).length === 1);
    }
    check('stylesheet', 'head', !!document.querySelector('link[href="/style.css"]')?.sheet);
    return checks;
  }

  // Read back env() independently of any project-specific CSS variable.
  const probe = document.createElement('div');
  probe.style.cssText = 'position:fixed;visibility:hidden;padding:env(safe-area-inset-top) ' +
    'env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left)';
  document.body.append(probe);
  const style = getComputedStyle(probe);
  const observed = {
    top: parseFloat(style.paddingTop), right: parseFloat(style.paddingRight),
    bottom: parseFloat(style.paddingBottom), left: parseFloat(style.paddingLeft),
  };
  probe.remove();
  check('safe-area-env', 'html', Object.keys(insets).every(key => observed[key] === insets[key]), observed);

  function named(node) {
    return Boolean(node.getAttribute('aria-label')?.trim() ||
      node.getAttribute('aria-labelledby')?.split(/\s+/).some(id => document.getElementById(id)?.textContent.trim()) ||
      [...(node.labels || [])].some(label => label.textContent.trim()) ||
      (node.matches('button,a,[role=button]') && (node.textContent.trim() || node.querySelector('img[alt]:not([alt=""])'))));
  }
  if (root.matches('dialog')) {
    const rect = root.getBoundingClientRect();
    check('modal', scope, root.matches(':modal') && named(root));
    check('dialog-bounds', scope, rect.left >= -1 && rect.top >= -1 &&
      rect.right <= width + 1 && rect.bottom <= innerHeight + 1 &&
      root.scrollWidth <= root.clientWidth + 1, { ...box(rect), scroll: root.scrollWidth, client: root.clientWidth });
  }

  // Measure text fragments, including clipping that overflow:hidden can hide
  // from the document's scrollWidth. Never serialize their content.
  if (labels) {
    const walker = document.createTreeWalker(document.querySelector('#profiles'), NodeFilter.SHOW_TEXT);
    const nodes = [];
    while (walker.nextNode()) nodes.push(walker.currentNode);
    for (const [kind, sample] of Object.entries(labels)) {
      let matches = 0;
      for (const node of nodes) {
        const offset = node.data.indexOf(sample);
        if (offset < 0 || !visible(node.parentElement)) continue;
        const range = document.createRange();
        range.setStart(node, offset);
        range.setEnd(node, offset + sample.length);
        const rects = [...range.getClientRects()].filter(r => r.width > 0);
        if (!rects.length) continue;
        matches++;
        let bounds = node.parentElement;
        while (getComputedStyle(bounds).display === 'inline') bounds = bounds.parentElement;
        const r = bounds.getBoundingClientRect();
        let fits = rects.every(line => line.left >= Math.max(0, r.left) - 1 &&
          line.right <= Math.min(width, r.right) + 1 && line.bottom <= r.bottom + 2);
        for (let parent = bounds; parent && parent !== doc; parent = parent.parentElement) {
          const css = getComputedStyle(parent);
          const outer = parent.getBoundingClientRect();
          if (css.overflowX !== 'visible') fits &&= rects.every(line =>
            line.left >= outer.left - 1 && line.right <= outer.right + 1);
          if (css.overflowY !== 'visible') fits &&= rects.every(line =>
            line.top >= outer.top - 2 && line.bottom <= outer.bottom + 2);
        }
        const lines = new Set(rects.map(line => Math.round(line.top))).size;
        check('wrap-' + kind, locate(node.parentElement), fits && (width > 430 || lines > 1),
          { lines, length: sample.length, ...box(r) });
      }
      if (!matches) check('wrap-' + kind, '#profiles', false, { missing: true });
    }
  }

  const actionable = 'a[href],button,input:not([type=hidden]),textarea,select,[role=button],[contenteditable=true]';
  const controls = [...root.querySelectorAll(actionable)].filter(n => visible(n) && !n.matches(':disabled,[aria-disabled=true]'));
  check('controls-present', scope, controls.length > 0, { count: controls.length });
  // Try to expose every centre via ordinary scrolling. Restore positions for
  // the keyboard test and screenshot. Never force a click through an overlay.
  const scroll = new Map();
  for (const control of controls) {
    for (let p = control.parentElement; p; p = p.parentElement) {
      if (!scroll.has(p) && (p.scrollHeight > p.clientHeight || p.scrollWidth > p.clientWidth)) {
        scroll.set(p, [p.scrollLeft, p.scrollTop]);
      }
    }
    control.scrollIntoView({ block: 'center', inline: 'nearest', behavior: 'instant' });
    const rect = control.getBoundingClientRect();
    const { clear, safe, blockedBy } = hit(control, rect);
    const target = locate(control);
    const size = Math.min(rect.width, rect.height);
    check('accessible-name', target, named(control));
    check('horizontal-bounds', target, rect.left >= -1 && rect.right <= width + 1, box(rect));
    check('touch-min', target, size >= 24, box(rect));
    if (width <= 768 && size >= 24 && size < 44) check('touch-44', target, false, box(rect), true);
    check('hit-centre', target, clear, { ...box(rect), blockedBy });
    check('safe-centre', target, safe, box(rect));
    if (safe && (rect.top < insets.top || rect.left < insets.left ||
      rect.bottom > innerHeight - insets.bottom || rect.right > width - insets.right)) {
      check('safe-edge', target, false, box(rect), true);
    }
  }
  for (const [node, [left, top]] of scroll) node.scrollTo({ left, top, behavior: 'instant' });
  return checks;
}

module.exports = { audit };
