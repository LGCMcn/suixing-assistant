(() => {
  'use strict';

  const fileLimit = 20 * 1024;
  const encoder = new TextEncoder();
  const date = new Intl.DateTimeFormat('zh-CN', {
    year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'
  });
  let dispose;

  function node(tag, cls, text) {
    const el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text != null) el.textContent = text;
    return el;
  }

  function unmount() {
    dispose?.();
    dispose = undefined;
  }

  function mount(root, ctx) {
    unmount();
    const controller = new AbortController();
    const { signal } = controller;
    const urls = new Map();
    let previewVersion = 0;
    const view = node('div', 'lib-view');
    const dialog = node('dialog', 'lib-dialog');
    const note = node('div', 'lib-note');
    note.setAttribute('role', 'status');
    const heading = node('h1', '', '个人空间');
    const intro = node('p', 'lib-intro', '只有你能访问。带入聊天后，内容会先放进草稿。');
    view.append(heading, intro, note);
    root.replaceChildren(view, dialog);

    function release(url) {
      clearTimeout(urls.get(url));
      urls.delete(url);
      URL.revokeObjectURL(url);
    }

    function close() {
      previewVersion++;
      if (dialog.open) dialog.close();
      for (const field of dialog.querySelectorAll('textarea')) field.value = '';
      dialog.replaceChildren();
    }

    dispose = () => {
      controller.abort();
      close();
      for (const url of urls.keys()) release(url);
      root.replaceChildren();
    };

    dialog.addEventListener('cancel', event => {
      event.preventDefault();
      if (!dialog.hasAttribute('aria-busy')) close();
    });

    async function api(path, body = {}) {
      signal.throwIfAborted();
      const response = await ctx.api(path, body, { signal });
      signal.throwIfAborted();
      return response;
    }

    function message(text, error = false) {
      if (signal.aborted) return;
      const target = dialog.open ? dialog.querySelector('[role="status"]') : note;
      target.classList.toggle('lib-error', error);
      target.textContent = text;
    }

    function button(label, action, cls = '') {
      const el = node('button', cls, label);
      el.type = 'button';
      el.addEventListener('click', async () => {
        if (signal.aborted || (!view.contains(el) && !dialog.contains(el))) return;
        message('');
        try {
          await action(el);
        } catch (error) {
          if (el.isConnected) message(error?.message || '操作失败，请重试。', true);
        }
      });
      return el;
    }

    function modal(title) {
      close();
      dialog.setAttribute('aria-label', title);
      const status = node('div', 'lib-note');
      status.setAttribute('role', 'status');
      dialog.append(node('h2', '', title), status);
    }

    function actions(...items) {
      const row = node('div', 'lib-actions');
      row.append(...items);
      return row;
    }

    function textActions(text) {
      const copy = button('复制', async el => {
        el.disabled = true;
        try {
          await navigator.clipboard.writeText(text);
          if (el.isConnected) message('已复制');
        } catch {
          if (el.isConnected) message('请选中文字手动复制。', true);
        } finally {
          el.disabled = false;
        }
      });
      const compose = button('带入聊天', async el => {
        if (typeof ctx.compose !== 'function') return message('聊天草稿暂不可用。', true);
        el.disabled = true;
        try {
          await ctx.compose(text);
          if (!signal.aborted && dialog.contains(el)) close();
        } finally {
          el.disabled = false;
        }
      }, 'lib-compose');
      compose.disabled = copy.disabled = !text;
      return [copy, compose];
    }

    function edit(item) {
      modal(item ? '编辑记忆' : '新建记忆');
      const label = node('label', '', '记忆内容');
      const input = node('textarea');
      input.rows = 6;
      input.placeholder = '例如，回答时先给结论，再列出步骤。';
      input.value = item?.Text ?? '';
      input.autocomplete = 'off';
      label.append(input);
      const count = node('small', 'lib-count');
      input.setAttribute('aria-describedby', 'lib-bytes');
      count.id = 'lib-bytes';
      const cancel = button('取消', close);
      const save = button('保存', async () => {
        if (!validate()) return;
        dialog.setAttribute('aria-busy', 'true');
        save.disabled = cancel.disabled = input.readOnly = true;
        try {
          await api('memory/save', { ID: item?.ID ?? '', Text: input.value });
          if (signal.aborted) return;
          close();
          message('记忆已保存');
          memories.refresh();
        } finally {
          dialog.removeAttribute('aria-busy');
          save.disabled = cancel.disabled = input.readOnly = false;
        }
      }, 'primary');
      function validate() {
        const size = encoder.encode(input.value).length;
        count.textContent = size + ' / 2000 字节';
        count.classList.toggle('lib-error', size > 2000);
        save.disabled = !input.value.trim() || size > 2000;
        return !save.disabled;
      }
      input.addEventListener('input', validate);
      validate();
      dialog.append(label, count, actions(cancel, save));
      dialog.showModal();
      input.focus();
    }

    function preview(name, bytes) {
      let text;
      try {
        text = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
      } catch {
        text = null;
      }
      modal(name);
      const done = button('关闭', close);
      if (text === null || /[\x00-\x08\x0b\x0e-\x1f]/.test(text)) {
        dialog.append(node('p', '', '仅支持预览 UTF-8 文本。可下载原文件查看。'), actions(done));
      } else {
        const pre = node('pre', 'lib-preview', text || '文件为空');
        pre.tabIndex = 0;
        dialog.append(pre, actions(done, ...textActions(text)));
      }
      dialog.showModal();
    }

    async function read(item) {
      const { Name, Data } = await api('files/read', { ID: item.ID });
      if (typeof Data !== 'string' || Data.length > Math.ceil(fileLimit / 3) * 4) {
        throw new Error('附件数据无效。');
      }
      const bytes = Uint8Array.from(atob(Data), c => c.charCodeAt(0));
      if (bytes.length > fileLimit) throw new Error('附件超过 20 KiB。');
      return { name: Name, bytes };
    }

    function downloadFile(name, bytes) {
      const link = node('a');
      link.download = name.replace(/[\\/\x00-\x1f\u202a-\u202e\u2066-\u2069]/g, '_') || '附件';
      const url = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }));
      link.href = url;
      urls.set(url, setTimeout(() => release(url), 30000));
      link.click();
    }

    function section(kind, title, hint, add) {
      const memory = kind === 'memory';
      const box = node('section', 'lib-section');
      const head = node('div', 'lib-head');
      const titleEl = node('h2', '', title);
      const count = node('span', 'lib-total');
      titleEl.append(count);
      head.append(titleEl, add);
      const list = node('div', 'lib-list');
      box.append(head, node('small', '', hint), list);
      view.append(box);
      let version = 0;

      function card(item) {
        const row = node('article', 'lib-entry');
        const meta = node('small', 'lib-meta');
        const when = date.format(item.Updated * 1000);
        meta.textContent = memory ? when : item.Size + ' 字节 · ' + when;
        const content = node(memory ? 'div' : 'strong', 'lib-content', memory ? item.Text : item.Name);
        content.dir = 'auto';
        const del = button('删除', async () => {
          if (!window.confirm('确定删除这' + (memory ? '条记忆' : '个附件') + '吗？删除后无法恢复。')) return;
          for (const el of [del, ...controls]) el.disabled = true;
          try {
            await api(kind + '/delete', { ID: item.ID });
            message('已删除' + title);
            await refresh();
          } finally {
            for (const el of [del, ...controls]) el.disabled = false;
          }
        }, 'lib-delete');
        const controls = memory
          ? [button('编辑', () => edit(item)), ...textActions(item.Text)]
          : [button('预览', el => openFile(el, false)), button('下载', el => openFile(el, true))];
        async function openFile(trigger, download) {
          const request = download ? null : ++previewVersion;
          let file;
          for (const el of [del, ...controls]) el.disabled = true;
          try {
            file = await read(item);
          } finally {
            for (const el of [del, ...controls]) el.disabled = false;
            // showModal records the active element for both Escape and close.
            // A disabled trigger loses focus while the file is being read.
            if (!signal.aborted && trigger.isConnected && document.activeElement === document.body) {
              trigger.focus({ preventScroll: true });
            }
          }
          if (signal.aborted || !trigger.isConnected) return;
          if (download) return downloadFile(file.name, file.bytes);
          // A delayed preview must not replace another dialog or a newer request.
          if (request === previewVersion) preview(file.name, file.bytes);
        }
        row.append(content, meta, actions(del, ...controls));
        return row;
      }

      async function refresh() {
        const current = ++version;
        list.replaceChildren(node('small', 'lib-empty', '正在读取…'));
        count.textContent = '';
        try {
          const { Items } = await api(kind + '/list');
          if (signal.aborted || current !== version) return;
          const items = Items ?? [];
          count.textContent = items.length;
          list.replaceChildren(...items.map(card));
          if (!items.length) list.append(node('div', 'lib-empty', memory
            ? '还没有记忆，写下常用偏好或提示词吧。' : '还没有附件，可上传笔记或小文件。'));
        } catch (error) {
          if (signal.aborted || current !== version) return;
          list.replaceChildren(node('div', 'lib-error', error?.message || '加载失败'), button('重新加载', refresh));
        }
      }
      return { refresh };
    }

    const picker = node('input');
    picker.type = 'file';
    picker.hidden = true;
    const upload = button('上传附件', () => picker.click(), 'primary');
    picker.addEventListener('change', async () => {
      const file = picker.files[0];
      picker.value = '';
      if (!file || signal.aborted || upload.disabled) return;
      if (file.size > fileLimit) return message('单个附件不能超过 20 KiB。', true);
      upload.disabled = true;
      upload.textContent = '上传中…';
      try {
        const bytes = new Uint8Array(await file.arrayBuffer());
        const Data = btoa(String.fromCharCode(...bytes));
        await api('files/put', { Name: file.name, Data });
        message('附件已上传');
        await files.refresh();
      } catch (error) {
        message(error?.message || '上传失败，请重试。', true);
      } finally {
        upload.textContent = '上传附件';
        upload.disabled = false;
      }
    });
    view.append(picker);
    const memories = section('memory', '记忆', '保存常用的偏好、背景或指令。', button('新建记忆', () => edit(), 'primary'));
    const files = section('files', '附件', '单个文件最多 20 KiB，可预览和复制 UTF-8 文本。', upload);
    memories.refresh();
    files.refresh();
  }

  window.SuiLibrary = { mount, unmount };
})();
