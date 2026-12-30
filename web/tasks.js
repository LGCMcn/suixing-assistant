(() => {
  'use strict';

  // 本页只播放固定的示例快照。金额均为整数分，审批和回收均不调用外壳。
  const budget = 100;
  const money = cents => '¥' + (cents / 100).toFixed(2);
  const steps = ['审批与预算', '准备实例', '合并与去重', '核对结果', '回收实例'];

  const planned = {
    state: 'planned', title: '待审批', step: 0, instance: '未创建',
    note: '仅在本地模拟，不上传文件或创建真实实例。'
  };
  const approved = {
    state: 'approved', title: '已批准', step: 1, instance: '未创建',
    note: '预算检查通过，已批准本次演示。'
  };
  const starting = {
    state: 'starting', title: '启动中', step: 1, instance: '启动中',
    note: '正在准备 2 核 4 GB 的模拟竞价实例。'
  };
  const running = {
    state: 'running', title: '执行中', step: 2, instance: '运行中',
    note: '已处理 2 / 3 份订单，已保存当前进度。'
  };
  const checking = {
    ...running, title: '核对中', step: 3,
    note: '已合并 3 份订单，正在核对行数和冲突清单。'
  };
  const releasing = {
    state: 'releasing', title: '回收中', step: 4, instance: '释放中',
    note: '任务已完成，实例释放仍待确认。'
  };
  const released = {
    state: 'released', title: '已结束', step: 5, instance: '已释放',
    note: '合并表和冲突清单已核对，已确认实例释放。'
  };
  const blocked = {
    state: 'blocked', title: '预算拦截', step: 0, instance: '未创建', warning: true,
    note: '预估费用超过预算，审批未通过。未创建实例，无需回收。'
  };

  function cancelFrames(cents) {
    return [
      [{ ...releasing, canceled: true, note: '任务已取消，未生成结果。正在确认实例释放。' }, cents],
      [{ ...released, canceled: true, title: '已取消', note: '任务已取消，已确认实例释放。保留取消前的模拟费用。' }, cents]
    ];
  }

  // 每一步分别记录所处阶段和累计费用。中断后沿用原来的预算。
  const start = [[approved, 0], [starting, 2]];
  const finish = [[checking, 11], [releasing, 14], [released, 15]];
  const scenarios = {
    success: {
      name: '正常完成', estimate: 15,
      frames: [...start, [running, 6], ...finish]
    },
    cancel: {
      name: '中途取消', estimate: 15,
      frames: [...start, [running, 6], ...cancelFrames(6)]
    },
    preempt: {
      name: '抢占恢复', estimate: 22,
      frames: [
        ...start, [running, 6],
        [{ state: 'recovering', title: '恢复中', step: 2, instance: '已被抢占', warning: true,
          note: '竞价实例被抢占。已保存前两份进度，正核实旧实例是否释放。' }, 7],
        [{ ...starting, title: '恢复中', step: 2, instance: '重新启动',
          note: '旧实例已释放，剩余时间和预算充足。开始唯一一次恢复。' }, 9],
        [{ ...running, note: '已从第 3 份订单继续处理，不重复合并前两份。' }, 13],
        [checking, 18], [releasing, 21], [released, 22]
      ]
    },
    'lost-reply': {
      name: '回执丢失', estimate: 17,
      frames: [
        ...start,
        [{ state: 'recovering', title: '核实中', step: 1, instance: '待核实', warning: true,
          note: '创建回执丢失，正在按原记录核实实例，不重复创建。' }, 3],
        [{ ...running, note: '已核实原实例，继续处理 3 份订单。' }, 8],
        [checking, 13], [releasing, 16], [released, 17]
      ]
    },
    'over-budget': {
      name: '超出预算', estimate: 110,
      frames: [[blocked, 0]]
    },
    'cleanup-failed': {
      name: '回收失败', estimate: 15,
      frames: [
        ...start, [running, 6], [checking, 11], [releasing, 14],
        [{ state: 'cleanup_failed', title: '需处理', step: 4, instance: '待核实', warning: true,
          note: '回收失败，尚未确认释放。模拟费用可能增加，请人工核实实例状态。' }, 16]
      ]
    }
  };

  function outcome(frame) {
    const { state, canceled, step } = frame;
    if (state === 'blocked') return ['已拦截', '无需回收'];
    if (state === 'cleanup_failed') return ['已完成', '回收失败'];
    if (step >= 4) return [canceled ? '已取消' : '已完成', state === 'released' ? '已确认' : '待确认'];
    if (state === 'recovering') return ['暂停中', '待核实'];
    if (state === 'starting' && step === 2) return ['恢复中', '待回收'];
    if (state === 'running') return ['处理中', '待回收'];
    return ['未开始', state === 'starting' ? '待回收' : '无需回收'];
  }

  function stepStatus(frame, index, scenario) {
    if (frame.state === 'blocked') return index === 0 ? ['error', '未通过'] : ['skipped', '已跳过'];
    if (frame.canceled && (index === 2 || index === 3)) {
      return ['skipped', index === 2 ? '已取消' : '已跳过'];
    }
    if (index > frame.step) return ['waiting', '待执行'];
    if (index === frame.step) {
      if (frame.state === 'cleanup_failed') return ['error', '回收失败'];
      const label = frame.state === 'approved' ? '待启动' : frame.title;
      return [frame.warning ? 'warning' : 'current', label];
    }
    if (index === 1 && scenario === 'lost-reply') return ['done', '已核实原实例'];
    if (index === 2 && scenario === 'preempt') return ['done', '已恢复 1 次'];
    return ['done', ['已批准', '已就绪', '已合并', '已核对', '已释放'][index]];
  }

  const icons = {
    offline: '<path d="M3 3l18 18M5.6 6a8 8 0 0 0-3 6.1A5.9 5.9 0 0 0 8.5 18H14m5.7-.7A4.5 4.5 0 0 0 18 9a8 8 0 0 0-8.3-5"/>',
    approval: '<rect x="5" y="5" width="14" height="16" rx="3"/><rect x="9" y="3" width="6" height="4" rx="1" fill="white"/><path d="m9 14 2 2 4-5"/>',
    steps: '<circle cx="6" cy="6" r="2.5"/><circle cx="18" cy="18" r="2.5"/><path d="M8.5 6H17a3 3 0 0 1 0 6H7a3 3 0 0 0 0 6h8.5"/>',
    info: '<circle cx="12" cy="12" r="9"/><path d="M12 11v5m0-9v.5"/>',
    alert: '<path d="m10.3 4-8 14a2 2 0 0 0 1.7 3h16a2 2 0 0 0 1.7-3l-8-14a2 2 0 0 0-3.4 0ZM12 9v5m0 3v.2"/>',
    check: '<path d="m5 12 5 5L19 7"/>'
  };

  function icon(name) {
    return `<svg aria-hidden="true" class="st-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      stroke-width="1.9" stroke-linejoin="round" stroke-linecap="round">${icons[name]}</svg>`;
  }

  // 内嵌装饰图，离线页面不需要取用其他资源。
  function serverArt() {
    return `<svg class="st-art" aria-hidden="true" viewBox="0 0 222 136" fill="none" stroke-linejoin="round">
      <g stroke="#8ae3c2" stroke-opacity=".45">
        <path d="M1 87h21l39-19M35 114h16l27-13M221 36h-26l-39 18M219 95h-26l-37-17M71 12l24 12"/>
        <path stroke-dasharray="3 5" d="M10 61h25l26-13M148 96l28 14h31M149 23l26-13h17"/>
      </g>
      <g fill="#acffd3"><circle cx="22" cy="87" r="3"/><circle cx="195" cy="36" r="3"/>
        <circle cx="193" cy="95" r="2.5"/><circle cx="51" cy="114" r="2.5"/></g>
      <path fill="#092f2f" opacity=".5" d="M42 94l69-34 69 34-69 34z"/>
      ${[22, 0].map(y => `<g transform="translate(0 ${y})" stroke="#85d9bb" stroke-width="1.4">
        <path fill="#126862" d="M51 48l60 29 60-29v15l-60 29-60-29z"/>
        <path fill="#0c4346" d="M111 77l60-29v15l-60 29z"/>
        <path fill="#319583" d="M51 48l60-29 60 29-60 29z"/>
        <path stroke="#bbffce" stroke-linecap="round" stroke-width="3" d="M60 60l17 8m15 7 1 .5m7 3.5 1 .5"/>
        <path d="M155 64v-5m5 2.5v-5m5 2.5v-5"/>
      </g>`).join('')}
      <path fill="#72d9b3" d="M62 48l49-23 49 23-49 23z"/>
      <path stroke="#175950" stroke-linejoin="round" stroke-linecap="round" stroke-width="4" d="M99 47l9 6 16-10"/>
    </svg>`;
  }

  function markup() {
    return `<div class="st-demo">
      <header class="st-header">
        <h1>任务与费用</h1>
        <strong class="st-offline">${icon('offline')}离线演示 · 不计费</strong>
      </header>
      <div class="st-scenes" role="group" aria-label="选择演示情景">
        ${Object.entries(scenarios).map(([id, scene]) =>
          `<button type="button" data-scenario="${id}">${scene.name}</button>`).join('')}
      </div>
      <section class="st-summary" aria-label="任务与预算概览">
        <div class="st-cost">
          ${serverArt()}
          <div class="st-title"><h2>六月订单合并去重</h2><span class="st-state"></span></div>
          <div class="st-amount-label"></div>
          <div class="st-amount"><strong></strong><span>单次预算 ${money(budget)}</span></div>
          <progress max="${budget}" value="0"></progress>
          <div class="st-balance"><span></span><strong></strong></div>
        </div>
        <dl class="st-outcome">
          <div><dt>任务结果</dt><dd class="st-result"></dd></div>
          <div><dt>实例状态</dt><dd class="st-instance"></dd></div>
          <div><dt>资源回收</dt><dd class="st-cleanup"></dd></div>
        </dl>
        <div class="st-note" role="status" aria-atomic="true">${icon('info')}<span></span></div>
        <div class="st-alert" role="alert" aria-atomic="true" hidden>${icon('alert')}<span></span></div>
      </section>
      <div class="st-columns">
        <section class="st-panel">
          <div class="st-title"><h2>${icon('approval')}审批摘要</h2><span class="st-decision"></span></div>
          <dl class="st-terms">
            <div><dt>处理规则</dt><dd>按订单号去重，冲突另列</dd></div>
            <div><dt>数据范围</dt><dd>3 份示例 CSV，仅限本地</dd></div>
            <div><dt>实例规格</dt><dd>2 核 4 GB · 竞价实例</dd></div>
            <div><dt>运行限制</dt><dd>15 分钟内，最多恢复 1 次</dd></div>
          </dl>
          <div class="st-controls">
            <button type="button" data-action="play"></button>
            <button type="button" data-action="next" hidden>下一步</button>
            <button type="button" data-action="cancel" hidden>模拟取消</button>
          </div>
        </section>
        <section class="st-panel">
          <div class="st-title"><h2>${icon('steps')}步骤进度</h2><span class="st-count"></span></div>
          <ol class="st-steps">
            ${steps.map((name, i) => `<li><span class="st-mark" aria-hidden="true">${i + 1}</span>
              <span>${name}</span><span class="st-step-status"></span></li>`).join('')}
          </ol>
        </section>
      </div>
    </div>`;
  }

  function showCost(view, frame, estimate, spent) {
    const preview = frame.state === 'planned' || frame.state === 'blocked';
    const value = preview ? estimate : spent;
    const label = preview ? '预估费用' : '模拟累计费用';
    const bar = view.querySelector('progress');
    bar.value = Math.min(value, budget);
    bar.setAttribute('aria-label', label + '占单次预算');
    bar.setAttribute('aria-valuetext', `${money(value)}，预算 ${money(budget)}`);
    view.querySelector('.st-amount-label').textContent = label;
    view.querySelector('.st-amount strong').textContent = money(value);
    view.querySelector('.st-balance span').textContent = preview ? '模拟累计 ' + money(spent) : '预估费用 ' + money(estimate);
    view.querySelector('.st-balance strong').textContent = value > budget
      ? '超出预算 ' + money(value - budget)
      : (preview ? '预计结余 ' : '剩余预算 ') + money(budget - value);
    view.classList.toggle('st-over', value > budget);
  }

  function showSteps(view, frame, scenario) {
    let done = 0;
    view.querySelectorAll('.st-steps li').forEach((item, index) => {
      const [type, label] = stepStatus(frame, index, scenario);
      if (type === 'done') done++;
      if (item.dataset.type === type && item.lastElementChild.textContent === label) return;
      item.dataset.type = type;
      if (type === 'current' || type === 'warning') item.setAttribute('aria-current', 'step');
      else item.removeAttribute('aria-current');
      const mark = item.firstElementChild;
      if (type === 'done') mark.innerHTML = icon('check');
      else mark.textContent = ({ error: '!', warning: '!', skipped: '–' })[type] || index + 1;
      item.lastElementChild.textContent = label;
    });
    view.querySelector('.st-count').textContent = `已完成 ${done} / ${steps.length}`;
  }

  let dispose;
  function unmount() {
    if (dispose) dispose();
    dispose = undefined;
  }

  function mount(root, ctx) {
    if (root?.id !== 'tasks') return;
    unmount();
    root.innerHTML = markup();
    const view = root.firstElementChild;
    const play = view.querySelector('[data-action="play"]');
    const next = view.querySelector('[data-action="next"]');
    const cancel = view.querySelector('[data-action="cancel"]');
    const motion = window.matchMedia('(prefers-reduced-motion: reduce)');
    let scenario = 'success';
    let frames;
    let position;
    let timer;

    function stop() {
      clearTimeout(timer);
      timer = undefined;
    }

    function render() {
      const [frame, spent] = frames[position];
      const { estimate } = scenarios[scenario];
      const [work, cleanup] = outcome(frame);
      const first = position === 0;
      const last = position === frames.length - 1;
      view.dataset.state = frame.state;
      view.querySelector('.st-state').textContent = frame.title;
      view.querySelector('.st-result').textContent = work;
      view.querySelector('.st-instance').textContent = frame.instance;
      view.querySelector('.st-cleanup').textContent = cleanup;
      view.querySelector('.st-decision').textContent = first ? '待确认' : frame.state === 'blocked' ? '未通过' : '已批准';
      showCost(view, frame, estimate, spent);
      showSteps(view, frame, scenario);

      const warning = frame.warning || (first && estimate > budget);
      const note = view.querySelector('.st-note');
      const alert = view.querySelector('.st-alert');
      note.hidden = !!warning;
      alert.hidden = !warning;
      const message = first && warning ? '预估费用已超出单次预算，模拟检查将拦截启动。' : frame.note;
      (warning ? note : alert).querySelector('span').textContent = '';
      const text = (warning ? alert : note).querySelector('span');
      if (text.textContent !== message) text.textContent = message;

      if (first) play.textContent = estimate > budget ? '模拟预算检查' : '模拟批准并开始';
      else if (last) play.textContent = '重置演示';
      else play.textContent = timer === undefined ? '继续演示' : '暂停演示';

      const focused = root.ownerDocument.activeElement;
      next.hidden = first || last;
      // 自动播放时保持“下一步”的触控位置，避免按钮移位造成误取消。
      cancel.hidden = first || last;
      cancel.disabled = frame.state !== 'running' || frame.step !== 2;
      if ((next.hidden && focused === next) || (cancel.disabled && focused === cancel)) {
        play.focus({ preventScroll: true });
      }
    }

    function select(id) {
      stop();
      scenario = id;
      frames = [[planned, 0], ...scenarios[id].frames];
      position = 0;
      view.querySelectorAll('[data-scenario]').forEach(button => {
        button.setAttribute('aria-pressed', String(button.dataset.scenario === id));
      });
      render();
    }

    function playback(auto) {
      stop();
      if (auto && position < frames.length - 1) {
        timer = setTimeout(() => advance(true), 2200);
      }
      render();
    }

    function advance(auto) {
      if (position < frames.length - 1) position++;
      playback(auto);
    }

    function onClick(event) {
      const button = event.target.closest('button');
      if (!button || button.hidden || button.disabled) return;
      const { scenario: id, action } = button.dataset;
      if (id && id !== scenario) select(id);
      if (action === 'play') {
        if (position === 0) advance(!motion.matches);
        else if (position === frames.length - 1) select(scenario);
        else playback(timer === undefined);
      }
      if (action === 'next') advance(false);
      if (action === 'cancel') {
        frames = [...frames.slice(0, position + 1), ...cancelFrames(frames[position][1])];
        advance(timer !== undefined);
      }
    }

    function onMotionChange() {
      if (motion.matches) playback(false);
    }

    view.addEventListener('click', onClick);
    motion.addEventListener('change', onMotionChange);
    dispose = () => {
      stop();
      motion.removeEventListener('change', onMotionChange);
      view.removeEventListener('click', onClick);
      root.replaceChildren();
    };
    select(scenario);
  }

  window.SuiTasks = { mount, unmount };
})();
