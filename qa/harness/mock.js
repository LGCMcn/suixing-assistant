// 仅供离线页面测试。保留请求副本，按预置状态回执，不连接任何服务或执行命令。
'use strict';

window.mountFixture = (options = {}) => {
  const cloud = {
    ID: 'cloud-example', Label: '测试连接', Default: true, Provider: 'tencent', Protocol: 'cvm',
    Endpoint: 'https://cvm.tencentcloudapi.com', Region: 'ap-test'
  };
  const model = {
    ID: 'model-example', Label: '离线模拟', Provider: 'example', CanList: !options.noModel,
    Models: ['model-a', 'model-b'], Default: true, Selected: 'model-b'
  };
  const mock = window.mock = {
    calls: [], drafts: [], items: options.items || [], answer: '', failList: false,
    config: {
      Admin: true, Enabled: true, Zone: 'ap-test-1', InstanceType: '模拟机型', ImageID: '模拟镜像',
      Transport: 'tat', MaxPrice: '0.25', Minutes: 15, ReserveFen: 10, DailyFen: 100, UsedFen: 20,
      ...options.config
    },
    state: {
      User: { Admin: options.admin !== false },
      Providers: [{ ID: 'example', Kind: 'model' }, { ID: 'tencent', Kind: 'cloud' }],
      Profiles: [
        ...(options.noCloud ? [] : [cloud]),
        { ...model, ID: 'blocked', CanList: false },
        { ...model, ID: 'wrong-kind', Provider: 'tencent', Endpoint: 'unavailable' },
        model
      ]
    }
  };
  const api = async (path, body, { signal }) => {
    mock.calls.push({ path, body: structuredClone(body) });
    if (signal.aborted) throw new Error('请求已中止');
    switch (path) {
      case 'jobs/config': return { ...mock.config };
      case 'jobs/list':
        if (mock.failList) throw new Error('列表不可用');
        return { Items: structuredClone(mock.items) };
      case 'jobs/start':
        if (mock.lost) throw new Error('模拟丢失回执');
        mock.items.unshift({
          ID: 'task-local', ProfileID: body.ProfileID, Command: body.Command, Status: 'running',
          ReserveFen: 10, Created: 1798621200, Updated: 1798621200, InstanceID: 'instance-local', Output: ''
        });
        return { ID: 'task-local' };
      case 'jobs/cancel':
      case 'jobs/retry':
        mock.items[0].Status = 'reclaiming';
        return { ok: true };
      case 'chat/send':
        if (mock.lost) throw new Error('模拟丢失回执');
        return { ThreadID: 'thread', TurnID: 'turn' };
      case 'chat/watch':
        if (body.Version === 0) return { Turn: { ID: 'turn', Status: 'running', Version: 1, Answer: '未完成' } };
        if (mock.hold) {
          return new Promise(resolve => {
            mock.finish = Turn => resolve({ Turn });
            signal.addEventListener('abort', () => {
              mock.aborted = true;
              mock.finish({ ID: 'turn', Status: 'done', Version: 2, Answer: mock.answer });
            }, { once: true });
          });
        }
        return { Turn: { ID: mock.mismatch ? 'unrelated' : 'turn', Status: 'done', Version: 2, Answer: mock.answer } };
      case 'chat/stop':
        mock.finish({ ID: 'turn', Status: 'stopped', Version: 2 });
        return { ok: true };
      default:
        window.badCalls.push(path);
        throw new Error('意外请求');
    }
  };
  window.SuiJobs.mount(document.getElementById('jobs'), {
    api, state: mock.state, command: options.command,
    compose: text => mock.drafts.push(text), navigate: page => { mock.page = page; }
  });
};
window.badCalls = [];
window.mountFixture();
