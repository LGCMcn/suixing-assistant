(() => {
  'use strict';

  const planFields = ['Zone', 'InstanceType', 'ImageID', 'VpcID', 'SubnetID', 'SecurityGroupID', 'MaxPrice'];
  const amounts = ['Minutes', 'ReserveFen', 'DailyFen'];
  const template = `
    <section class="card cs-panel" aria-label="腾讯云竞价与执行计划">
      <div class="cs-head">
        <h2>腾讯云竞价与执行计划</h2>
        <span class="cs-status" role="status">正在读取…</span>
        <button type="button" data-reload>重新读取</button>
      </div>
      <p data-policy hidden></p>
      <div data-issue class="error" role="alert"></div>
      <form method="post" autocomplete="off" hidden>
        <fieldset data-fields disabled>
          <legend>实例与私网</legend>
          <div class="cs-grid">
            <label>可用区<input name="Zone" placeholder="ap-guangzhou-3" maxlength="63" required></label>
            <label>实例规格<input name="InstanceType" placeholder="S5.MEDIUM4" maxlength="49" required></label>
            <label>Linux 镜像 ID<input name="ImageID" placeholder="img-…" maxlength="36" required></label>
            <label>私有网络 ID<input name="VpcID" placeholder="vpc-…" maxlength="36" required></label>
            <label>子网 ID<input name="SubnetID" placeholder="subnet-…" maxlength="39" required></label>
            <label>安全组 ID<input name="SecurityGroupID" placeholder="sg-…" maxlength="35" required></label>
          </div>
          <small>请使用已安装 TAT 的镜像，隔离实例与 NAS。腾讯云 API 凭据在「云服务器」中管理，连接地域须与可用区一致。</small>

          <div class="cs-divider">
            <h3>竞价与预算</h3>
            <span data-used></span>
          </div>
          <div class="cs-grid">
            <label>竞价上限（元 / 小时）<input name="MaxPrice" inputmode="decimal" maxlength="15" placeholder="最多 6 位小数" required></label>
            <label>最长运行时间（分钟）<input name="Minutes" inputmode="numeric" maxlength="2" placeholder="2 至 60" required></label>
            <label>单次预留（分）<input name="ReserveFen" inputmode="numeric" maxlength="10" placeholder="正整数" required></label>
            <label>每日预算（分）<input name="DailyFen" inputmode="numeric" maxlength="10" placeholder="至少覆盖一次预留" required></label>
          </div>
          <small data-budget></small>
          <small>按北京时间统计当天预留，取消任务不退回额度。预算只用于本地控制，实际费用以腾讯云账单为准。</small>

          <div class="cs-divider"><h3>执行方式</h3></div>
          <div class="cs-grid">
            <label>传输模式<select name="Transport" required>
              <option value="">请选择执行方式</option>
              <option value="tat">腾讯云自动化助手 TAT</option>
              <option value="ssh">私网 SSH</option>
            </select></label>
            <label data-source hidden>SSH 登录凭据<select name="SSHSource">
              <option value="saved">沿用已加密保存的凭据</option>
              <option value="new">上传新的登录凭据</option>
              <option value="server">使用部署端挂载的凭据</option>
            </select></label>
          </div>
          <small data-ssh-note hidden>服务端须能通过私网访问实例的 22 端口。TAT 用于核对主机公钥，SSH 校验失败会终止执行。</small>
          <fieldset class="cs-login" data-login hidden disabled>
            <div class="cs-grid">
              <label>密钥对 ID<input name="SSHKeyID" placeholder="skey-…" maxlength="37" required></label>
              <label>Linux 登录用户<input name="SSHUser" placeholder="镜像对应的用户名" maxlength="32" required></label>
            </div>
            <label>SSH 私钥文件<input name="SSHPrivateKey" type="file" required></label>
            <small>仅支持无口令私钥，最大 24 KiB。三项凭据将一起加密保存并替换原值，保存后无法从页面读回。</small>
          </fieldset>
          <label class="cs-check" data-clear hidden><input type="checkbox" name="ClearSSH">同时删除网页保存的 SSH 凭据</label>
          <div class="cs-approval" data-approval>
            <label class="cs-check"><input type="checkbox" name="Enabled">允许创建付费竞价实例</label>
            <small>保存设置不会购买实例。每次执行仍需在「云任务」核对命令并确认付费。关闭后将禁止新任务，已有任务继续执行和回收。</small>
            <label class="cs-check cs-warning" data-confirm hidden>
              <input type="checkbox" name="Confirm">我已核对计划和预算，确认开启付费云任务
            </label>
          </div>
          <div class="cs-save" data-save>
            <label>管理员当前密码<input name="Password" type="password" autocomplete="current-password" required maxlength="512"></label>
            <button class="primary" type="submit">保存云任务设置</button>
          </div>
        </fieldset>
        <div data-error class="error" role="alert"></div>
        <div data-result role="status"></div>
      </form>
    </section>`;

  let dispose;
  function unmount() {
    dispose?.();
    dispose = undefined;
  }

  function mount(root, ctx) {
    unmount();
    if (!root) return;
    root.replaceChildren();
    if (ctx?.state?.User?.Admin !== true) return;
    root.innerHTML = template;
    const controller = new AbortController();
    const { signal } = controller;
    const $ = selector => root.querySelector(selector);
    const form = $('form');
    const field = name => form.elements.namedItem(name);
    const fields = $('[data-fields]');
    const reload = $('[data-reload]');
    const status = $('.cs-status');
    const error = $('[data-error]');
    const result = $('[data-result]');
    const source = field('SSHSource');
    const api = (op, body) => ctx.api('cloud-settings/' + op, body, { signal });
    const money = n => '¥' + (n / 100).toFixed(2);
    let current;
    let busy = false;
    for (const input of form.querySelectorAll('input:not([type])')) {
      input.spellcheck = false;
      input.autocapitalize = 'off';
    }

    function clearSecrets() {
      field('Password').value = '';
      field('SSHPrivateKey').value = '';
      field('Confirm').checked = false;
    }

    function lock(value) {
      busy = value;
      reload.disabled = value;
      fields.disabled = value || current?.Mode !== 'web';
      form.setAttribute('aria-busy', String(value));
    }

    function showBudget() {
      const day = Number(field('DailyFen').value);
      const once = Number(field('ReserveFen').value);
      const summary = $('[data-budget]');
      summary.hidden = !(day > 0 && once > 0 && Number.isSafeInteger(day) && Number.isSafeInteger(once));
      if (summary.hidden) return;
      const remaining = Math.max(0, day - current.UsedFen);
      summary.textContent = '按此预算，今日剩余 ' + money(remaining) + '，最多还可预留 ' + Math.floor(remaining / once) + ' 次。';
    }

    function showOptions() {
      const ssh = field('Transport').value === 'ssh';
      const upload = ssh && source.value === 'new' && current.Mode === 'web';
      $('[data-source]').hidden = $('[data-ssh-note]').hidden = !ssh;
      $('[data-login]').hidden = $('[data-login]').disabled = !upload;
      if (!upload) {
        field('SSHUser').value = field('SSHKeyID').value = field('SSHPrivateKey').value = '';
      }
      const canClear = current.HasSSH && (!ssh || source.value === 'server');
      $('[data-clear]').hidden = !canClear;
      if (!canClear) field('ClearSSH').checked = false;
      const enable = field('Enabled').checked;
      $('[data-confirm]').hidden = !enable;
      field('Confirm').required = enable;
    }

    function render(data) {
      if (!['web', 'environment', 'disabled'].includes(data?.Mode) || !Number.isSafeInteger(data.Revision)) {
        throw new Error('云任务设置响应不完整，请重新读取。');
      }
      current = data;
      const editable = data.Mode === 'web';
      form.reset();
      form.hidden = false;
      $('[data-approval]').hidden = $('[data-save]').hidden = !editable;
      const policy = $('[data-policy]');
      policy.hidden = editable;
      policy.textContent = data.Mode === 'environment'
        ? '当前由部署端管理。切换到 SUI_CVM_ENABLED=web 后可在此设置。'
        : '部署端已禁用付费任务。仅当部署端设置 SUI_CVM_ENABLED=web 时才允许网页修改。';
      status.textContent = data.Issue ? '配置不可用' : data.Enabled ? '付费已开启' : '付费已关闭';
      status.classList.toggle('cs-on', data.Enabled && !data.Issue);
      $('[data-issue]').textContent = data.Issue || '';
      $('[data-used]').textContent = '今日已预留 ' + money(data.UsedFen);
      for (const name of [...planFields, ...amounts, 'Transport']) field(name).value = data[name] || '';
      field('Enabled').checked = data.Enabled === true;
      source.querySelector('[value=saved]').disabled = !data.HasSSH;
      source.querySelector('[value=server]').disabled = !data.ServerSSHConfigured && !data.UseServerSSH;
      source.value = data.UseServerSSH ? 'server' : data.HasSSH ? 'saved' : 'new';
      showOptions();
      showBudget();
    }

    async function load() {
      if (busy || signal.aborted) return;
      lock(true);
      clearSecrets();
      error.textContent = result.textContent = $('[data-issue]').textContent = '';
      status.textContent = '正在读取…';
      status.classList.remove('cs-on');
      try {
        const data = await api('get', {});
        if (!signal.aborted) render(data);
      } catch (e) {
        if (signal.aborted) return;
        current = undefined;
        form.hidden = true;
        status.textContent = '未读取';
        $('[data-issue]').textContent = e.message || '设置读取失败，请重试。';
      } finally {
        if (!signal.aborted) lock(false);
      }
    }

    async function payload() {
      const v = { Revision: current.Revision, Transport: field('Transport').value,
        Enabled: field('Enabled').checked, Confirm: field('Confirm').checked,
        ClearSSH: field('ClearSSH').checked, Password: field('Password').value };
      for (const name of planFields) v[name] = field(name).value;
      if (!/^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$/.test(v.MaxPrice) || Number(v.MaxPrice) <= 0) {
        throw new Error('竞价上限应为正数，整数最多 8 位，小数最多 6 位。');
      }
      for (const name of amounts) {
        const text = field(name).value;
        if (!/^[1-9][0-9]{0,9}$/.test(text) || Number(text) > 2147483647) {
          throw new Error('时长和预算需填正整数，最大为 2147483647。');
        }
        v[name] = Number(text);
      }
      if (v.Minutes < 2 || v.Minutes > 60) throw new Error('运行时间应为 2 至 60 分钟。');
      if (v.DailyFen < v.ReserveFen) throw new Error('每日预算应至少覆盖一次预留。');
      if (v.Transport === 'ssh') {
        v.UseServerSSH = source.value === 'server';
        if (source.value === 'new') {
          const file = field('SSHPrivateKey').files[0];
          if (!file?.size || file.size > 24 * 1024) throw new Error('请选择非空且不超过 24 KiB 的 SSH 私钥文件。');
          v.SSHUser = field('SSHUser').value;
          v.SSHKeyID = field('SSHKeyID').value;
          v.SSHPrivateKey = await file.text();
        }
      }
      return v;
    }

    async function save(event) {
      event.preventDefault();
      if (busy || signal.aborted || current?.Mode !== 'web') return;
      lock(true);
      error.textContent = '';
      result.textContent = '正在保存…';
      try {
        const v = await payload();
        if (signal.aborted) return;
        clearSecrets();
        const saved = await api('save', v);
        if (signal.aborted) return;
        render(saved);
        result.textContent = saved.Enabled ? '设置已保存。提交任务时仍需确认付费。' : '设置已保存，付费任务已关闭。';
      } catch (e) {
        if (signal.aborted) return;
        result.textContent = '';
        error.textContent = e.status === 0 ? '保存结果未确认，请重新读取设置。' : e.message || '保存失败，请重试。';
      } finally {
        if (!signal.aborted) {
          clearSecrets();
          lock(false);
        }
      }
    }

    form.addEventListener('input', event => {
      if (!current || busy) return;
      error.textContent = result.textContent = '';
      if (!['Password', 'Confirm'].includes(event.target.name)) field('Confirm').checked = false;
      if (amounts.includes(event.target.name)) showBudget();
    }, { signal });
    form.addEventListener('change', event => {
      if (current && ['Transport', 'SSHSource', 'Enabled'].includes(event.target.name)) showOptions();
    }, { signal });
    reload.addEventListener('click', load, { signal });
    form.addEventListener('submit', save, { signal });
    dispose = () => {
      controller.abort();
      clearSecrets();
      form.reset();
      current = undefined;
      root.replaceChildren();
    };
    return load();
  }

  window.SuiCloudSettings = { mount, unmount };
})();
