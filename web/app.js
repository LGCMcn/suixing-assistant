(() => {
  'use strict';

  const $ = id => document.getElementById(id);
  const sidebar = $('app').querySelector('aside');
  const menu = [...$('menu').querySelectorAll('[data-page]')];
  const pages = ['chat', 'tasks', 'library', 'jobs', 'profiles', 'account', 'admin', 'settings', 'unavailable'];
  const session = window.BroadcastChannel && new BroadcastChannel('sui-account');
  let state;
  let screen;
  let noticeTimer;
  let authMode;

  function notify(message) {
    clearTimeout(noticeTimer);
    $('notice').textContent = message;
    $('notice').hidden = !message;
    if (message) noticeTimer = setTimeout(() => notify(''), 4000);
  }

  function clearInvite() {
    $('invite-code').value = '';
    $('invite-expiry').textContent = '';
    $('invite-result').hidden = true;
  }

  function clearPassword() {
    $('password').value = $('confirm').value = $('code').value = '';
  }

  // Invalidate the old context before unmount so late callbacks cannot change the next page.
  function leave() {
    const previous = screen;
    screen = null;
    previous?.controller.abort();
    previous?.unlock?.();
    try {
      previous?.component?.unmount();
    } catch {
      // Keep cleanup and sign-out available even if a component failed.
    }
    for (const id of pages) $(id).hidden = true;
    $('chat').replaceChildren();
    $('tasks').replaceChildren();
    $('library').replaceChildren();
    $('jobs').replaceChildren();
    for (const id of ['editor', 'picker']) {
      if ($(id).open) $(id).close();
    }
    $('access').value = $('secret').value = '';
    clearPassword();
    clearInvite();
    $('change-password').reset();
    $('users').replaceChildren();
    for (const id of ['password-error', 'auth-error', 'auth-status', 'admin-error', 'users-error']) {
      $(id).textContent = '';
    }
    notify('');
  }

  function begin(name) {
    leave();
    screen = { name, controller: new AbortController() };
    $('load').hidden = name !== 'load';
    $('auth').hidden = name !== 'auth';
    $('app').hidden = name === 'auth' || name === 'load';
    for (const button of menu) {
      if (button.dataset.page === name) button.setAttribute('aria-current', 'page');
      else button.removeAttribute('aria-current');
    }
    window.scrollTo(0, 0);
    return screen;
  }

  function ensureCurrent(owner) {
    if (screen !== owner) throw new DOMException('已离开此页面', 'AbortError');
  }

  function failure(status, message) {
    return Object.assign(new Error(message), { status });
  }

  async function api(owner, path, body = {}, { signal } = {}) {
    ensureCurrent(owner);
    const lifetime = owner.controller.signal;
    const request = {
      method: 'POST', credentials: 'same-origin', cache: 'no-store', redirect: 'error',
      headers: { 'Content-Type': 'application/json', 'X-Assistant': 'settings-v1' },
      body: JSON.stringify(body),
      signal: signal && AbortSignal.any ? AbortSignal.any([lifetime, signal]) : signal || lifetime
    };
    let response, result;
    try {
      response = await fetch('/api/' + path, request);
      result = await response.json().catch(error => {
        if (error.name === 'AbortError') throw error;
        return null;
      });
    } catch (error) {
      if (error.name === 'AbortError') throw error;
      throw failure(0, '无法连接服务，请检查网络后重试。');
    }
    ensureCurrent(owner);
    if (!response.ok) {
      const message = typeof result?.error === 'string' ? result.error : '请求失败，请稍后再试。';
      if (response.status === 401 && state?.User) {
        showAuth({ Setup: false, Mode: state.Mode, Android: state.Android, SiteName: state.SiteName }, '登录已过期，请重新登录。');
      }
      throw failure(response.status, message);
    }
    if (!result || typeof result !== 'object') throw failure(response.status, '服务返回的数据有误，请重试。');
    return result;
  }

  // Only shell writes take this lock. Component requests remain independently cancellable.
  async function submit(group, errorId, task) {
    const owner = screen;
    if (owner.unlock) return;
    if (errorId) $(errorId).textContent = '';
    const controls = [...group.querySelectorAll('button:enabled, input:enabled, select:enabled')];
    sidebar.inert = true;
    group.setAttribute('aria-busy', 'true');
    for (const control of controls) control.disabled = true;
    owner.unlock = () => {
      for (const control of controls) control.disabled = false;
      group.removeAttribute('aria-busy');
      sidebar.inert = false;
      delete owner.unlock;
    };
    try {
      await task(owner);
    } catch (error) {
      if (screen !== owner) return;
      if (errorId) $(errorId).textContent = error.message;
      else notify(error.message);
    } finally {
      owner.unlock?.();
    }
  }

  function resetAccount() {
    state = null;
    $('username').value = '';
    $('who').textContent = $('role').textContent = $('avatar').textContent = '';
    $('settings-nav').hidden = $('admin-nav').hidden = $('tasks-nav').hidden = true;
    $('connection').reset();
    for (const id of ['list', 'options', 'chosen', 'chosen-info', 'remote-model']) $(id).replaceChildren();
  }

  function setAuthMode(mode) {
    authMode = mode;
    clearPassword();
    const setup = mode === 'setup';
    const login = mode === 'login';
    const invite = mode === 'register' && state.Mode === 'invite';
    const title = setup ? '创建管理员账号' : login ? '登录' : '注册账号';
    document.title = title + ' · ' + (window.SuiIdentity?.title(state) || '随行助手');
    $('auth-title').textContent = $('submit-auth').textContent = title;
    $('auth-tip').textContent = setup ? '首次使用，请从服务端密钥目录的 initialize.txt 文件中获取初始化码。'
      : login ? '登录后继续对话，管理你的模型与云服务器连接。'
      : invite ? '请向管理员获取一次性邀请码。' : '注册后将自动登录，你可以添加自己的连接。';
    $('password').autocomplete = login ? 'current-password' : 'new-password';
    $('confirm-row').hidden = $('confirm').disabled = login;
    $('confirm').required = !login;
    $('code-row').hidden = $('code').disabled = !setup && !invite;
    $('code').required = setup || invite;
    $('code-label').textContent = setup ? '初始化码' : '邀请码';
    $('alternate').hidden = setup || !['invite', 'open'].includes(state.Mode);
    $('alternate').textContent = login ? (state.Mode === 'invite' ? '使用邀请码注册' : '注册新账号') : '已有账号，返回登录';
    $('auth-error').textContent = '';
    $('auth-status').hidden = true;
  }

  function showInstaller(box, pkg) {
    box.hidden = !(Number.isSafeInteger(pkg?.Size) && pkg.Size > 0 && /^[a-f0-9]{64}$/.test(pkg.SHA256));
    if (box.hidden) return;
    box.querySelector('a').textContent = `下载 Android 安装包 · ${(pkg.Size / 1048576).toFixed(1)} MB`;
    box.querySelector('small').textContent = `安装后请填写带受信任证书的公网 HTTPS 地址。SHA-256 ${pkg.SHA256}`;
  }

  function showAuth(data, message = '') {
    begin('auth');
    resetAccount();
    state = data;
    showInstaller($('install-auth'), data.Android);
    setAuthMode(data.Setup ? 'setup' : 'login');
    $('auth-status').textContent = message;
    $('auth-status').hidden = !message;
    window.SuiIdentity?.paint(data);
  }

  function validatePassword(value, confirmation) {
    if ([...value.trim()].length < 12 || new TextEncoder().encode(value).length > 512) {
      throw new Error('密码去除首尾空白后至少 12 个字符，完整密码最长 512 字节。');
    }
    if (confirmation !== undefined && value !== confirmation) throw new Error('两次输入的密码不一致。');
  }

  $('alternate').onclick = () => setAuthMode(authMode === 'login' ? 'register' : 'login');

  $('sign').onsubmit = event => {
    event.preventDefault();
    submit($('auth'), 'auth-error', async owner => {
      const Name = $('username').value.trim();
      const Password = $('password').value;
      const Code = $('code').required ? $('code').value.trim() : '';
      if (!/^[a-zA-Z0-9_\p{Script=Han}.-]{2,40}$/u.test(Name)) {
        throw new Error('用户名限 2–40 个汉字、英文字母、数字、点、横线或下划线。');
      }
      validatePassword(Password, authMode === 'login' ? undefined : $('confirm').value);
      if ($('code').required && !Code) throw new Error('请输入' + $('code-label').textContent + '。');
      try {
        await api(owner, authMode, { Name, Password, Code });
      } finally {
        if (owner === screen) clearPassword();
      }
      accountChanged();
    });
  };

  $('change-password').onsubmit = event => {
    event.preventDefault();
    submit($('change-password'), 'password-error', async owner => {
      const Old = $('old').value;
      const New = $('next').value;
      validatePassword(New, $('repeat').value);
      if (Old === New) throw new Error('新密码不能与原密码相同。');
      try {
        await api(owner, 'password', { Old, New });
      } finally {
        if (owner === screen) $('change-password').reset();
      }
      accountChanged('密码已修改，请使用新密码重新登录。');
    });
  };

  $('logout').onclick = () => submit(sidebar, null, async owner => {
    await api(owner, 'logout');
    accountChanged();
  });

  function updateInvites() {
    clearInvite();
    $('invites').hidden = state.Mode !== 'invite' || $('mode').value !== 'invite';
  }

  $('mode').onchange = updateInvites;
  $('policy').onsubmit = event => {
    event.preventDefault();
    submit($('admin'), 'admin-error', async owner => {
      const Mode = $('mode').value;
      await api(owner, 'admin/policy', { Mode });
      state = { ...state, Mode };
      updateInvites();
      notify('已保存注册方式');
    });
  };

  $('make-code').onclick = () => submit($('admin'), 'admin-error', async owner => {
    clearInvite();
    const { Code, Expires } = await api(owner, 'admin/invite');
    $('invite-code').value = Code;
    $('invite-expiry').textContent = '仅展示一次，请及时保存。有效期至 ' +
      new Date(Expires * 1000).toLocaleString('zh-CN', { hour12: false });
    $('invite-result').hidden = false;
  });
  $('invite-code').onclick = event => event.target.select();
  $('hide-code').onclick = clearInvite;
  $('revoke').onclick = () => submit($('admin'), 'admin-error', async owner => {
    await api(owner, 'admin/revoke');
    clearInvite();
    notify('已撤销所有未使用的邀请码');
  });

  function userRow(user) {
    const row = document.createElement('div');
    row.className = 'item';
    const badge = document.createElement('span');
    badge.className = 'badge';
    badge.setAttribute('aria-hidden', 'true');
    badge.textContent = [...user.Name][0];
    const info = document.createElement('div');
    const name = document.createElement('strong');
    name.textContent = user.Name;
    const status = document.createElement('small');
    status.textContent = user.Admin ? '管理员' : user.Disabled ? '普通账号 · 已停用' : '普通账号 · 正常';
    info.append(name, status);
    row.append(badge, info);
    if (!user.Admin) {
      const button = document.createElement('button');
      button.type = 'button';
      button.textContent = user.Disabled ? '启用' : '停用';
      button.setAttribute('aria-label', button.textContent + ' ' + user.Name);
      if (!user.Disabled) button.className = 'danger';
      button.onclick = () => submit($('admin'), 'users-error', async owner => {
        const Disabled = !user.Disabled;
        await api(owner, 'admin/status', { ID: user.ID, Disabled });
        row.replaceWith(userRow({ ...user, Disabled }));
        notify(Disabled ? '账号已停用，所有设备均已退出' : '账号已启用');
      });
      row.append(button);
    }
    return row;
  }

  async function loadUsers() {
    const owner = screen;
    $('users-error').textContent = '';
    $('reload-users').disabled = true;
    $('users').textContent = '正在读取用户列表…';
    try {
      const users = await api(owner, 'admin/users');
      $('users').replaceChildren(...users.map(userRow));
    } catch (error) {
      if (owner !== screen) return;
      $('users').replaceChildren();
      $('users-error').textContent = error.message;
    } finally {
      if (owner === screen) $('reload-users').disabled = false;
    }
  }

  $('reload-users').onclick = loadUsers;

  function ready(component) {
    return typeof component?.mount === 'function' && typeof component.unmount === 'function';
  }

  function showAccount(data) {
    state = data;
    showInstaller($('install-account'), data.Android);
    const user = data.User;
    $('who').textContent = user.Name;
    $('role').textContent = user.Admin ? '管理员' : '普通账号';
    $('avatar').textContent = [...user.Name][0];
    $('settings-nav').hidden = $('admin-nav').hidden = !user.Admin;
    $('tasks-nav').hidden = !ready(window.SuiTasks);
    window.SuiIdentity?.paint(data);
  }

  async function refresh(owner) {
    const data = await api(owner, 'state');
    if (!data.User) {
      showAuth(data, '登录已过期，请重新登录。');
    } else if (state.User.ID !== data.User.ID || state.User.Admin !== data.User.Admin) {
      enter(data);
    } else {
      showAccount(data);
      return data;
    }
    // A different account owns the new page. Do not pass its snapshot to the caller.
    throw new DOMException('账号已变更', 'AbortError');
  }

  function context(owner) {
    return {
      state,
      api: (path, body, options) => api(owner, path, body, options),
      refresh: () => refresh(owner),
      draft: owner.draft || '',
      command: owner.command || '',
      compose: text => {
        ensureCurrent(owner);
        if (new TextEncoder().encode(text).length > 8192) throw new Error('内容超过聊天上限，请复制后分段发送。');
        if (!state.Profiles?.some(p => p.CanList && p.Models?.length)) throw new Error('请先配置可用的模型。');
        return navigate('chat', false, {draft: String(text)});
      },
      reviewJob: command => {
        ensureCurrent(owner);
        return navigate('jobs', false, {command: String(command)});
      },
      navigate: page => { if (screen === owner) navigate(page); },
      notify: message => { if (screen === owner) notify(String(message)); }
    };
  }

  function unavailable(title, message) {
    const settings = screen.name === 'chat' || screen.name === 'tasks';
    $('module-title').textContent = title;
    $('module-message').textContent = message;
    $('module-settings').textContent = settings ? '设置大模型' : '我的账号';
    $('module-settings').onclick = () => navigate(settings ? 'model' : 'account');
    $('unavailable').hidden = false;
  }

  $('module-retry').onclick = () => location.reload();

  async function navigate(page, fresh = false, handoff = {}) {
    const button = menu.find(item => item.dataset.page === page);
    if (!button || button.hidden || !state?.User || screen?.unlock || screen?.name === page) return;
    const owner = begin(page);
    Object.assign(owner, handoff);
    const title = button.textContent;
    document.title = title + ' · ' + (window.SuiIdentity?.title(state) || '随行助手');
    if (page === 'settings') {
      $('settings').hidden = false;
      const modules = [[window.SuiDeployment, 'deployment-settings'], [window.SuiCloudSettings, 'cloud-settings']];
      owner.component = { unmount() {
        for (const [mod, id] of modules) {
          try { mod?.unmount(); } finally { $(id).replaceChildren(); }
        }
      }};
      await Promise.all(modules.map(async ([mod, id]) => {
        try {
          if (!ready(mod)) throw new Error('设置组件未加载，请刷新页面');
          await mod.mount($(id), context(owner));
        } catch (error) {
          if (screen === owner) $(id).textContent = error.message;
        }
      }));
      return;
    }
    if ((page === 'account' || page === 'admin') && ready(window.SuiIdentity)) {
      owner.component = window.SuiIdentity;
      owner.component.mount($(page === 'account' ? 'identity-editor' : 'site-editor'), context(owner));
    }
    if (page === 'account') {
      $('account').hidden = false;
      return;
    }
    if (page === 'admin') {
      $('admin').hidden = false;
      $('mode').value = state.Mode;
      updateInvites();
      loadUsers();
      return;
    }

    const profiles = page === 'model' || page === 'cloud';
    const root = $(profiles ? 'profiles' : page);
    const component = profiles ? window.SuiProfiles : ({chat: window.SuiChat, tasks: window.SuiTasks, library: window.SuiLibrary, jobs: window.SuiJobs})[page];
    if ((page === 'chat' || page === 'jobs' || page === 'library') && !fresh) {
      root.hidden = false;
      root.textContent = '正在更新连接…';
      try {
        await refresh(owner);
      } catch (error) {
        if (owner !== screen) return;
        root.hidden = true;
        unavailable('暂时无法打开' + title, error.message);
        return;
      }
      root.replaceChildren();
    }
    if (!ready(component)) {
      root.hidden = true;
      unavailable(title, title + '组件未加载。可以先使用其他设置，或重新加载页面。');
      return;
    }
    root.hidden = false;
    owner.component = component;
    try {
      await component.mount(profiles ? page : root, context(owner));
    } catch {
      if (screen !== owner) return;
      begin(page);
      unavailable(title, title + '暂时无法使用，请重新加载页面。');
    }
  }

  for (const button of menu) button.onclick = () => navigate(button.dataset.page);

  function enter(data, message) {
    if (!data.User) {
      showAuth(data, message);
      return;
    }
    if (screen?.name !== 'load') {
      leave();
      resetAccount();
    }
    showAccount(data);
    navigate('chat', true);
  }

  async function start(message = '') {
    const owner = begin('load');
    resetAccount();
    $('loading').textContent = '正在读取本机服务…';
    $('retry').hidden = true;
    try {
      enter(await api(owner, 'state'), message);
    } catch (error) {
      if (owner !== screen) return;
      $('loading').textContent = error.message;
      $('retry').hidden = false;
    }
  }

  function accountChanged(message) {
    session?.postMessage('changed');
    start(message);
  }

  if (session) session.onmessage = () => start();
  $('retry').onclick = () => start();
  window.addEventListener('pagehide', () => {
    begin('load');
    resetAccount();
  });
  window.addEventListener('pageshow', event => { if (event.persisted) start(); });
  start();
})();
