// Loaded only by the isolated Playwright probe in place of missing /app.js.
// All data and authentication go through the unmodified baseline HTTP service.
(() => {
  const el = id => document.getElementById(id);
  const button = (text, action) => {
    const b = document.createElement('button');
    b.textContent = text;
    b.type = 'button';
    b.onclick = action;
    return b;
  };
  const api = async (path, body = {}) => {
    const res = await fetch('/api/' + path, {
      method: 'POST', headers: { 'X-Assistant': 'settings-v1', 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    if (!res.ok) throw new Error('probe request failed');
    return res.json();
  };

  let profiles, editing;
  async function refresh() {
    const state = await api('state');
    el('load').hidden = true;
    el('auth').hidden = !!state.User;
    el('app').hidden = !state.User;
    el('list').replaceChildren();
    profiles = state.Profiles || [];
    if (!state.User) return;
    el('who').textContent = state.User.Name;
    el('role').textContent = '测试账号';
    el('avatar').textContent = '09';
    el('heading').textContent = '模型连接';
    el('intro').textContent = 'R01-09 隔离验证 · 页面脚本为测试替身，账号与连接来自本地服务。';
    el('selection-label').textContent = '已选模型';
    el('chosen').textContent = profiles.find(p => p.Default)?.Selected || '待选择';
    el('list-title').textContent = '我的连接';
    el('provider').replaceChildren(...state.Providers.filter(p => p.Kind === 'model').map(p => new Option(p.Title,p.ID)));
    for (const p of profiles) {
      const item = document.createElement('div');
      item.className = 'item';
      const name = document.createElement('strong');
      name.textContent = p.Label;
      item.append(name, button('编辑', () => edit(p)));
      el('list').append(item);
    }
  }

  function edit(p) {
    editing = p?.ID || '';
    el('connection').reset();
    el('catalog').hidden = true;
    el('discover').disabled = !p;
    el('provider').value = p?.Provider || 'custom';
    el('protocol').value = p?.Protocol || 'chat';
    el('label').value = p?.Label || '';
    el('endpoint').value = p?.Endpoint || '';
    el('models').value = p?.Models.join('\n') || '';
    el('editor').showModal();
  }

  for (const id of ['confirm-row','code-row','access-row','region-row','remove']) el(id).hidden = true;
  el('sign').onsubmit = async event => {
    event.preventDefault();
    await api('login', { Name: el('username').value, Password: el('password').value, Code: '' });
    el('sign').reset();
    await refresh();
  };
  el('logout').onclick = async () => { await api('logout'); await refresh(); };
  el('new').onclick = () => edit();
  el('connection').onsubmit = async event => {
    event.preventDefault();
    await api('profiles/save', {
      ID: editing, Provider: el('provider').value, Label: el('label').value,
      Endpoint: el('endpoint').value, Protocol: el('protocol').value, Region: '', AccessID: '',
      Models: el('models').value.split('\n'), Secret: el('secret').value,
    });
    el('connection').reset();
    await refresh();
    el('editor').close();
  };
  el('discover').onclick = async () => {
    const list = await api('profiles/models', { ID: editing });
    el('remote-model').replaceChildren(...list.Models.map(m => new Option(m,m)));
    el('catalog').hidden = false;
  };
  el('include').onclick = () => { el('models').value += '\n' + el('remote-model').value; };
  el('switch').onclick = () => {
    el('options').replaceChildren();
    for (const p of profiles) for (const m of p.Models) {
      el('options').append(button(m, async () => {
        await api('profiles/select', { ID: p.ID, Model: m });
        await refresh();
        el('picker').close();
      }));
    }
    el('picker').showModal();
  };
  refresh();
})();
