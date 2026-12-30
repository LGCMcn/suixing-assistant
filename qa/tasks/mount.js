// 独立测试页没有账号和服务。意外使用外壳接口时直接报错。
window.SuiTasks.mount(document.getElementById('tasks'), new Proxy({}, {
  get() { throw new Error('离线演示不应读取外壳上下文'); }
}));
