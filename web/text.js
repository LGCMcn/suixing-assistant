(() => {
  'use strict';

  function element(tag, text, className) {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    if (className) node.className = className;
    return node;
  }

  // Pair equal runs on one line. A streaming snapshot may end mid-span.
  function appendInline(parent, line) {
    let start = 0;
    let open;
    for (const run of line.matchAll(/`+/g)) {
      if (!open) {
        open = run;
      } else if (run[0] === open[0]) {
        const code = line.slice(open.index + open[0].length, run.index);
        parent.append(line.slice(start, open.index), element('code', code, 'tag'));
        start = run.index + run[0].length;
        open = undefined;
      }
    }
    if (start < line.length) parent.append(line.slice(start));
  }

  function codeBlock(info, source, number) {
    const language = info.trim().split(/\s+/, 1)[0];
    const label = /^[a-zA-Z0-9][a-zA-Z0-9_+#.-]{0,31}$/.test(language) ? language : '代码';
    const block = element('div', undefined, 'card');
    const header = element('div', undefined, 'heading row');
    const copy = element('button', '复制代码', 'text');
    copy.type = 'button';
    copy.disabled = !source;
    copy.setAttribute('aria-label', `复制代码（第 ${number} 段）`);
    const feedback = element('span');
    feedback.setAttribute('role', 'status');
    feedback.setAttribute('aria-live', 'polite');
    feedback.setAttribute('aria-atomic', 'true');
    header.append(element('span', label, 'tag'), feedback, copy);

    const pre = element('pre');
    // Use the browser's pre-wrap behavior with style.css's overflow-wrap.
    pre.setAttribute('wrap', '');
    const code = element('code', source);
    pre.append(code);
    block.append(header, pre);

    copy.addEventListener('click', async () => {
      if (copy.hasAttribute('aria-disabled') || !copy.isConnected) return;
      // Keep keyboard focus while waiting for clipboard permission.
      copy.setAttribute('aria-disabled', 'true');
      feedback.textContent = '正在复制…';
      try {
        await navigator.clipboard.writeText(code.textContent);
        feedback.textContent = '已复制';
      } catch {
        feedback.textContent = '请手动复制';
      } finally {
        copy.removeAttribute('aria-disabled');
      }
    });
    return block;
  }

  const fence = /^ {0,3}(`{3,}|~{3,})(.*)$/;
  const item = /^ {0,3}(?:[-+*•][ \t]+|(\d{1,9})(?:[.)][ \t]+|[、）][ \t]*))(\S.*)$/;

  function render(container, text) {
    const lines = (text ?? '').replace(/\r\n?/g, '\n').split('\n');
    const output = document.createDocumentFragment();
    let paragraph, list;
    let blocks = 0;

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const open = fence.exec(line);
      if (open && !(open[1][0] === '`' && open[2].includes('`'))) {
        paragraph = list = null;
        const start = ++i;
        // At EOF an unfinished fence still displays all available code.
        for (; i < lines.length; i++) {
          const close = fence.exec(lines[i]);
          if (close && close[1].startsWith(open[1]) && !close[2].trim()) break;
        }
        output.append(codeBlock(open[2], lines.slice(start, i).join('\n'), ++blocks));
        continue;
      }

      if (!line.trim()) {
        paragraph = list = null;
        continue;
      }
      const match = item.exec(line);
      if (match) {
        paragraph = null;
        const tag = match[1] ? 'ol' : 'ul';
        if (!list || list.localName !== tag) {
          list = element(tag);
          if (match[1]) list.start = Number(match[1]);
          output.append(list);
        }
        const entry = element('li');
        if (match[1]) entry.value = Number(match[1]);
        appendInline(entry, match[2]);
        list.append(entry);
        continue;
      }

      list = null;
      if (paragraph) {
        paragraph.append(element('br'));
      } else {
        paragraph = element('p');
        output.append(paragraph);
      }
      appendInline(paragraph, line);
    }

    container.replaceChildren(output);
  }

  window.SuiText = { render };
})();
