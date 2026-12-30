(() => {
  'use strict';
  const template = `
    <section class="card">
      <div class="heading"><h2>访问与模型</h2><button type="button" id="network-read">重新读取</button></div>
      <p id="network-current" role="status">正在读取…</p>
      <form id="network-form" method="post" hidden>
        <label>公网访问地址<input id="network-origin" type="url" autocapitalize="off" spellcheck="false" maxlength="300" placeholder="https://assistant.example.com:8443"></label>
        <small>填入证书有效、与隧道一致的 HTTPS 地址，保留非标准端口。留空恢复启动时的地址。修改后立即生效，内网设置入口保持可用。</small>
        <label>允许的自定义模型端点<textarea id="network-models" rows="3" maxlength="24576" autocapitalize="off" spellcheck="false" placeholder="https://api.example.com/v1"></textarea></label>
        <small>每行一个受信任的 HTTPS 基础地址。内置官方端点已允许。这里的设置作用于所有账号，个人 API Key 在「大模型」中填写。</small>
        <label>管理员当前密码<input id="network-password" type="password" autocomplete="current-password" required></label>
        <div class="row"><button class="primary">保存访问设置</button><span role="status" id="network-result"></span></div>
      </form>
      <div id="network-error" class="error" role="alert"></div>
    </section>
    <section class="card" id="network-panel" hidden>
      <div class="heading"><h2>樱花内网穿透</h2><a id="panel-link" href="#" rel="noopener noreferrer" target="_blank" hidden>打开官方面板 ↗</a></div>
      <p id="panel-status"></p>
      <div id="panel-content">
        <small id="panel-cert"></small>
        <p>在官方面板填写樱花访问密钥、选择隧道。将 HTTP 目标指向 <strong id="panel-target"></strong>，公网侧启用受信任的 HTTPS。请勿将两个管理端口加入隧道。</p>
        <details><summary>更改樱花 WebUI 密码</summary>
          <form method="post" id="panel-form">
            <label>管理员当前密码<input id="panel-admin" type="password" required autocomplete="current-password"></label>
            <label>新面板密码<input id="panel-new" type="password" required autocomplete="new-password" minlength="8" placeholder="至少 8 个字符"></label>
            <label>再次输入新面板密码<input id="panel-repeat" type="password" required autocomplete="new-password" minlength="8"></label>
            <small>保存后请重启容器或便携服务。重启前旧密码仍有效。</small>
            <div class="row"><button class="primary">保存新密码</button><span id="panel-result" role="status"></span></div>
            <div id="panel-error" class="error" role="alert"></div>
          </form>
        </details>
      </div>
    </section>`;
  let dispose;
  function unmount() {
    dispose?.();
    dispose = null;
  }
  function mount(root, ctx) {
    unmount();
    if (!ctx.state?.User?.Admin) return;
    root.innerHTML = template;
    const el = id => root.querySelector('#' + id);
    const form = el('network-form'), panel = el('panel-form');
    let revision, busy = false, left = false;
    function render(v, readNetwork = true) {
      if (readNetwork) {
        revision = v.Revision;
        el('network-current').textContent = (v.Local ? '内网管理中 · 当前业务地址 ' : '当前业务地址 ') + v.Origin;
        el('network-origin').value = v.Origin.startsWith('https://') ? v.Origin : '';
        el('network-models').value = v.Allowlist.join('\n');
        form.hidden = false;
      }
      el('network-panel').hidden = false;
      el('panel-content').hidden = v.Mode !== 'panel';
      const link = el('panel-link');
      link.hidden = !v.Local || v.Mode !== 'panel';
      if (!link.hidden) link.href = 'https://' + location.hostname + ':7102/';
      el('panel-status').textContent = v.Mode === 'panel' ?
        (v.Listening ? '面板端口已就绪' : '面板端口未就绪') +
        (v.Pending ? ' · 有新密码等待重启生效' : '') +
        '。请在内网访问 NAS 的 HTTPS 7102 端口，若改过端口请使用实际映射值。' :
        v.Mode === '1' ? '当前为单隧道模式。' : '当前未启用樱花服务。';
      el('panel-cert').textContent = v.Fingerprint ? '面板证书 SHA-256  ' + v.Fingerprint : '';
      el('panel-target').textContent = '127.0.0.1:' + v.ProxyPort;
    }
    async function request(action, data, message) {
      if (busy || left) return;
      busy = true;
      const changePass = action === 'panel-password';
      const error = el(changePass ? 'panel-error' : 'network-error');
      const result = el(changePass ? 'panel-result' : 'network-result');
      error.textContent = result.textContent = '';
      const controls = [...root.querySelectorAll('input, textarea, button')];
      for (const control of controls) control.disabled = true;
      panel.reset();
      el('network-password').value = '';
      try {
        const view = await ctx.api('deployment/' + action, data);
        if (left) return;
        render(view, !changePass);
        result.textContent = message;
        if (action === 'save' && !view.Local && view.Origin !== location.origin) {
          result.textContent += ' 请从新地址或内网入口重新登录。';
        }
      } catch (e) {
        if (!left) error.textContent = e.message;
      } finally {
        busy = false;
        for (const control of controls) control.disabled = false;
      }
    }
    el('network-read').onclick = () => request('get', {}, '');
    form.onsubmit = event => {
      event.preventDefault();
      request('save', { Origin: el('network-origin').value, Revision: revision,
        Allowlist: el('network-models').value.split(/\r?\n/).map(s => s.trim()).filter(Boolean),
        Password: el('network-password').value }, '已保存，设置立即生效。');
    };
    const detail = panel.closest('details');
    detail.ontoggle = () => { if (!detail.open) panel.reset(); };
    panel.onsubmit = event => {
      event.preventDefault();
      if (el('panel-new').value !== el('panel-repeat').value) {
        el('panel-error').textContent = '两次输入的新密码不一致。';
        return;
      }
      request('panel-password', { Password: el('panel-admin').value,
        New: el('panel-new').value }, '已保存，请重启服务。');
    };
    dispose = () => {
      left = true;
      form.reset();
      panel.reset();
      root.replaceChildren();
    };
    return request('get', {}, '');
  }
  window.SuiDeployment = { mount, unmount };
})();
