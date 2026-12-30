'use strict';

// Both strings fit the connection editor's 64-character limit.
const labels = {
  long: 'R01-' + 'W'.repeat(60),
  chinese: '随行助手离线演示'.repeat(8),
};

function state(signedIn) {
  const provider = {
    ID: 'custom', Title: '自定义连接', Kind: 'model',
    Endpoint: '', Protocol: 'chat', Region: '',
  };
  const snapshot = { Setup: false, Mode: 'open', User: null, Providers: [provider],
    Android: { Size: 67108864, SHA256: 'ab'.repeat(32) } };
  if (signedIn) {
    snapshot.User = { ID: 25, Name: '演示用户', Admin: false, Disabled: false };
    snapshot.Profiles = Object.values(labels).map((Label, index) => ({
      ID: 'example-' + index, Provider: provider.ID, Label,
      Endpoint: 'https://example.invalid/v1', Protocol: 'chat', Region: '',
      Models: ['demo-model'], Default: index === 0, Selected: 'demo-model', CanList: false,
    }));
  }
  return snapshot;
}

// Runs only in the isolated static page. Reuse the shipped markup and CSS,
// including the actual modal elements. No submit, persistence or login logic.
function mountStatic(snapshot) {
  const el = id => document.getElementById(id);
  const write = (id, value) => { el(id).textContent = value; };
  el('load').hidden = true;
  el('auth').hidden = !!snapshot.User;
  el('app').hidden = !snapshot.User;
  if (!snapshot.User) {
    el('confirm-row').hidden = el('code-row').hidden = true;
    write('auth-tip', '使用本机账号登录。');
    write('alternate', '注册新账号');
    const install = el('install-auth');
    if (install && snapshot.Android) {
      install.hidden = false;
      install.querySelector('a').textContent = '下载 Android 安装包 · 64.0 MB';
      install.querySelector('small').textContent = '安装后填写服务地址 https://example.invalid。SHA-256 ' + snapshot.Android.SHA256;
    }
    return;
  }

  el('admin-nav').hidden = true;
  el('profiles').hidden = false;
  document.querySelector('[data-page="model"]').setAttribute('aria-current', 'page');
  write('who', snapshot.User.Name);
  write('role', '普通用户');
  write('avatar', '演');
  write('heading', '大模型');
  write('intro', '离线排版样例，连接名称和模型均为虚构数据。');
  write('selection-label', '默认连接');
  write('chosen', snapshot.Profiles[0].Label);
  write('chosen-info', snapshot.Profiles[0].Selected);
  write('picker-title', '切换连接');
  const button = text => {
    const node = document.createElement('button');
    node.type = 'button';
    node.textContent = text;
    return node;
  };
  for (const profile of snapshot.Profiles) {
    const row = document.createElement('div');
    row.className = 'item';
    const info = document.createElement('div');
    const name = document.createElement('strong');
    name.textContent = profile.Label;
    const detail = document.createElement('small');
    detail.textContent = profile.Selected;
    info.append(name, detail);
    const edit = button('编辑');
    edit.onclick = () => el('editor').showModal();
    row.append(info, edit);
    el('list').append(row);
    const option = button(profile.Label);
    option.onclick = () => el('picker').close();
    el('options').append(option);
  }
  el('provider').add(new Option(snapshot.Providers[0].Title, snapshot.Providers[0].ID));
  el('region-row').hidden = el('access-row').hidden = el('remove').hidden = true;
  el('new').onclick = () => el('editor').showModal();
  el('switch').onclick = () => el('picker').showModal();
  for (const close of document.querySelectorAll('[data-close]')) {
    close.onclick = () => close.closest('dialog').close();
  }
}

module.exports = { labels, state, mountStatic };
