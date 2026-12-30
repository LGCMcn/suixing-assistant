(() => {
  'use strict';

  const $ = id => document.getElementById(id);
  const restricted = '未获许可，不能在线请求';
  const models = text => [...new Set(text.split(/[\s,，]+/).filter(Boolean))];

  function element(tag, text, className) {
    const node = document.createElement(tag);
    node.textContent = text;
    if (className) node.className = className;
    return node;
  }

  function button(text, action) {
    const node = element('button', text);
    node.type = 'button';
    node.addEventListener('click', action);
    return node;
  }

  let dispose;
  function unmount() {
    dispose?.();
    dispose = null;
  }

  function mount(kind, ctx) {
    unmount();
    const cloud = kind === 'cloud';
    const owner = ctx.state.User?.ID;
    const life = new AbortController();
    const { signal } = life;
    const on = (node, event, fn) => node.addEventListener(event, fn, { signal });
    const root = $('profiles');
    const editor = $('editor');
    const picker = $('picker');
    const form = $('connection');
    const provider = $('provider');
    const access = $('access');
    const secret = $('secret');
    const protocol = $('protocol');
    const titles = new Map(Array.from(protocol.options, o => [o.value, o.text]));
    let providers, profiles, editing, reading;
    let locked = [];

    function describe(p) {
      const title = providers.get(p.Provider).Title;
      if (cloud) return title + ' · ' + p.Region;
      const protocolTitle = titles.get(p.Protocol) || p.Protocol;
      const name = protocolTitle.startsWith(title + ' ') ? protocolTitle : title + ' · ' + protocolTitle;
      return p.CanList ? name : name + ' · ' + restricted;
    }

    function draw(state) {
      providers = new Map(state.Providers.filter(p => p.Kind === kind).map(p => [p.ID, p]));
      profiles = (state.Profiles || []).filter(p => providers.has(p.Provider));
      const chosen = profiles.find(p => p.Default);
      const selectable = profiles.some(p => cloud || p.Models.length);
      $('heading').textContent = cloud ? '云服务器' : '大模型';
      $('intro').textContent = cloud
        ? '可为不同账号或地域分别保存云连接。这里只保存凭据，不调用云服务或购买实例。'
        : '同一服务商可添加多条连接。每条连接都能保存多个模型 ID。';
      $('selection-label').textContent = cloud ? '默认云连接' : '默认模型';
      $('chosen').textContent = chosen ? (cloud ? chosen.Label : chosen.Selected) : '尚未选择';
      $('chosen-info').textContent = chosen
        ? (cloud ? '' : chosen.Label + ' · ') + describe(chosen)
        : selectable ? '从已保存的连接中选择默认项。'
          : profiles.length ? '请先编辑连接，读取或填写模型 ID。' : '请先添加连接。';
      $('switch').disabled = !selectable;
      $('switch').textContent = chosen ? '切换' : '选择';
      $('new').disabled = !providers.size;
      $('list-title').textContent = '我的连接 · ' + profiles.length;
      $('foot').textContent = cloud
        ? '已保存的两项凭据均不可查看。更新时请同时填写，修改地域时请核对端点。'
        : '模型 ID 可手动填写。自定义端点未经管理员许可，不能在线请求或读取模型列表。';
      const list = $('list');
      list.replaceChildren();
      if (!profiles.length) {
        list.append(element('div', providers.size ? '还没有连接，点击「添加连接」开始设置。' : '暂无可用服务商。', 'empty'));
      }
      for (const p of profiles) {
        const row = element('div', '', 'item');
        const name = element('strong', p.Label);
        if (p.Default) name.append(element('span', '默认', 'tag'));
        const info = element('div', '');
        info.append(name, element('small', describe(p)), element('small', p.Endpoint));
        if (!cloud) {
          info.append(element('small', p.Models.length
            ? p.Models.length + ' 个模型'
            : p.CanList ? '请点「编辑」读取或填写模型 ID' : '请点「编辑」手填模型 ID'));
        }
        const edit = button('编辑', () => openEditor(p));
        edit.setAttribute('aria-label', '编辑 ' + p.Label);
        const badge = Array.from(providers.get(p.Provider).Title).slice(0, 2).join('');
        row.append(element('span', badge, 'badge'), info, edit);
        list.append(row);
      }
    }

    function openPicker() {
      $('picker-title').textContent = cloud ? '选择默认云连接' : '选择默认模型';
      const options = $('options');
      options.replaceChildren();
      for (const p of profiles) {
        for (const model of cloud ? [''] : p.Models) {
          const active = p.Default && (cloud || p.Selected === model);
          const choice = button('', () => {
            if (active) close(picker);
            else write(picker, 'select', { ID: p.ID, Model: model }, '已更新默认项');
          });
          choice.append(element('strong', model || p.Label),
            element('small', (cloud ? '' : p.Label + ' · ') + describe(p)));
          choice.classList.toggle('active', active);
          choice.setAttribute('aria-pressed', String(active));
          options.append(choice);
        }
      }
      picker.showModal();
      picker.scrollTop = 0;
    }

    function clearCatalog() {
      reading?.abort();
      reading = null;
      $('catalog').hidden = true;
      $('remote-model').replaceChildren();
      $('discover-note').textContent = '';
    }

    function reset(dialog) {
      if (dialog === editor) {
        clearCatalog();
        editing = null;
        form.reset();
        access.value = secret.value = '';
        provider.replaceChildren();
        $('editor-error').textContent = '';
      } else {
        $('options').replaceChildren();
        $('picker-error').textContent = '';
      }
    }

    function close(dialog) {
      dialog.close();
      reset(dialog);
    }

    function target() {
      return {
        Endpoint: $('endpoint').value.trim().replace(/\/+$/, ''),
        Protocol: cloud ? providers.get(provider.value).Protocol : protocol.value,
        Region: cloud ? $('region').value.trim() : ''
      };
    }

    function changedTarget() {
      const t = target();
      return !!editing && (t.Endpoint !== editing.Endpoint ||
        t.Protocol !== editing.Protocol || t.Region !== editing.Region);
    }

    function updateRequirements() {
      clearCatalog();
      const changed = changedTarget();
      const pair = cloud && !!(access.value || secret.value);
      secret.required = !editing || changed || pair;
      access.required = cloud && secret.required;
      if (cloud) {
        $('key-tip').textContent = changed ? '端点或地域已更改，请重新填写两项凭据。'
          : editing ? '两项都留空可沿用已存凭据。更新时请同时填写。' : '请填写同一账号的两项凭据。';
        return;
      }
      $('key-tip').textContent = changed ? '端点或协议已更改，请重新填写 API Key。'
        : editing ? '留空沿用已存密钥，填写新值即可替换。' : '保存后无法查看 API Key。';
      const reason = !editing ? '先保存连接，再点「编辑」读取。'
        : changed || secret.value ? '请先保存新的端点、协议或密钥。'
          : !editing.CanList ? restricted + '，请手填模型 ID。' : '';
      $('discover').disabled = !!reason;
      $('discover-note').textContent = reason || '使用此连接已保存的密钥读取。';
    }

    function fillProvider() {
      const spec = providers.get(provider.value);
      const values = editing || spec;
      access.value = secret.value = '';
      $('endpoint').value = values.Endpoint;
      $('region').value = cloud ? values.Region : '';
      protocol.value = cloud ? '' : values.Protocol;
      $('models').value = editing && !cloud ? editing.Models.join('\n') : '';
      $('access-label').textContent = spec.Protocol === 'cvm' ? 'SecretId' : 'AccessKey ID';
      $('secret-label').textContent = !cloud ? 'API Key' : spec.Protocol === 'cvm' ? 'SecretKey' : 'AccessKey Secret';
      $('endpoint-tip').textContent = cloud
        ? '请核对地域和 HTTPS 端点。只保存配置，不向云端发起请求。'
        : '填写 HTTPS 基础地址，不含密钥或 /models 等接口路径。使用自定义地址时，请让管理员在「系统设置」中允许该端点。';
      $('editor-error').textContent = '';
      updateRequirements();
    }

    function openEditor(profile) {
      reset(editor);
      editing = profile;
      $('editor-title').textContent = profile ? '编辑连接' : '添加连接';
      for (const spec of providers.values()) provider.add(new Option(spec.Title, spec.ID));
      if (profile) provider.value = profile.Provider;
      provider.disabled = !!profile;
      $('label').value = profile?.Label || '';
      $('remove').hidden = !profile;
      $('protocol-row').hidden = $('models-row').hidden = cloud;
      $('access-row').hidden = $('region-row').hidden = !cloud;
      $('region').required = cloud;
      fillProvider();
      editor.showModal();
      editor.scrollTop = 0;
    }

    async function discover() {
      if (cloud || !editing?.CanList || changedTarget() || secret.value || reading || locked.length) return;
      clearCatalog();
      const request = reading = new AbortController();
      $('discover').disabled = true;
      $('discover-note').textContent = '正在读取…';
      $('editor-error').textContent = '';
      try {
        const result = await ctx.api('profiles/models', { ID: editing.ID }, { signal: request.signal });
        if (request.signal.aborted || !editor.open) return;
        const ids = [...new Set(result.Models)];
        for (const id of ids) $('remote-model').add(new Option(id, id));
        $('catalog').hidden = !ids.length;
        $('discover-note').textContent = !ids.length ? '未读取到模型，请手填模型 ID。'
          : result.More ? '仅显示部分模型，其他 ID 可手填。' : '已读取 ' + ids.length + ' 个模型。';
      } catch (error) {
        if (!request.signal.aborted) $('discover-note').textContent = error.message || '读取失败，请手填模型 ID。';
      } finally {
        if (!request.signal.aborted) {
          reading = null;
          $('discover').disabled = false;
        }
      }
    }

    function include() {
      const id = $('remote-model').value;
      if (!id) return;
      const field = $('models');
      const ids = models(field.value);
      const exists = ids.includes(id);
      if (!exists) ids.push(id);
      field.value = ids.join('\n');
      $('discover-note').textContent = exists ? '该模型已在列表中。' : '已加入列表，保存连接后生效。';
    }

    function save(event) {
      event.preventDefault();
      if (locked.length || !form.reportValidity()) return;
      const body = {
        ID: editing?.ID || '', Provider: provider.value, Label: $('label').value.trim(),
        ...target(), Models: cloud ? [] : models($('models').value),
        AccessID: cloud ? access.value : '', Secret: secret.value
      };
      write(editor, 'save', body, '连接已保存');
    }

    function remove() {
      if (editing && window.confirm('确定删除连接「' + editing.Label + '」及已保存的凭据？此操作无法撤销。')) {
        write(editor, 'delete', { ID: editing.ID }, '连接已删除');
      }
    }

    function unlock() {
      for (const field of locked) field.disabled = false;
      locked = [];
    }

    // 写入已经成功时，只允许重试刷新，避免再次提交同一份凭据。
    async function refresh(message) {
      root.inert = true;
      try {
        const state = await ctx.refresh();
        if (signal.aborted) return;
        if (state.User?.ID !== owner) return unmount();
        draw(state);
        ctx.notify(message);
      } catch {
        if (signal.aborted) return;
        $('chosen').textContent = '待刷新';
        $('chosen-info').textContent = message + '，请重新读取连接列表。';
        $('list-title').textContent = '我的连接';
        $('new').disabled = $('switch').disabled = true;
        $('list').replaceChildren(button('重新读取', () => refresh(message)));
      } finally {
        if (!signal.aborted) root.inert = false;
      }
    }

    async function write(dialog, action, body, message) {
      if (locked.length) return;
      const error = $(dialog.id + '-error');
      error.textContent = '';
      if (dialog === editor) updateRequirements();
      locked = [...dialog.querySelectorAll(':is(input, select, textarea, button):enabled')];
      for (const field of locked) field.disabled = true;
      try {
        await ctx.api('profiles/' + action, body, { signal });
      } catch (e) {
        if (!signal.aborted) error.textContent = e.message || '操作失败，请稍后再试。';
        return;
      } finally {
        if (!signal.aborted) unlock();
      }
      if (signal.aborted) return;
      close(dialog);
      await refresh(message);
    }

    on($('new'), 'click', () => openEditor(null));
    on($('switch'), 'click', openPicker);
    on(provider, 'change', fillProvider);
    on(protocol, 'change', updateRequirements);
    for (const field of [$('endpoint'), $('region'), access, secret]) {
      on(field, 'input', updateRequirements);
    }
    $('discover-note').setAttribute('role', 'status');
    on($('discover'), 'click', discover);
    on($('include'), 'click', include);
    on(form, 'submit', save);
    on($('remove'), 'click', remove);
    // 浏览器可能将整个页面放入往返缓存，不能让输入中的凭据随页面恢复。
    on(window, 'pagehide', () => {
      if (editor.open) close(editor);
      if (picker.open) close(picker);
    });
    for (const dialog of [editor, picker]) {
      for (const control of dialog.querySelectorAll('[data-close]')) {
        on(control, 'click', () => close(dialog));
      }
      on(dialog, 'cancel', event => {
        event.preventDefault();
        if (!locked.length) close(dialog);
      });
      on(dialog, 'close', () => { if (!dialog.open) reset(dialog); });
    }

    dispose = () => {
      life.abort();
      unlock();
      close(editor);
      close(picker);
      root.inert = false;
      $('list').replaceChildren();
      $('chosen').textContent = $('chosen-info').textContent = $('list-title').textContent = '';
    };
    draw(ctx.state);
  }

  window.SuiProfiles = { mount, unmount };
})();
