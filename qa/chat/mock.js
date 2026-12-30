// 仅在离线浏览器测试中使用。所有对话、账号和连接均为虚构数据。
(() => {
  const root = document.querySelector("#chat");
  const state = {
    User: {ID: 1, Name: "小林"},
    Providers: [{ID: "demo", Kind: "model"}, {ID: "storage", Kind: "cloud"}],
    Profiles: [
      {ID: "a", Provider: "demo", Label: "日常连接", CanList: true,
        Models: ["Breeze", "Breeze Pro"], Default: true, Selected: "Breeze Pro"},
      {ID: "b", Provider: "demo", Label: "写作连接", CanList: true, Models: ["Ink"]},
      {ID: "c", Provider: "demo", Label: "不可用", CanList: false, Models: ["Offline"]},
      {ID: "d", Provider: "storage", Label: "云连接", CanList: true, Models: ["Cloud"]},
    ],
  };

  const bodies = {
    list: ["Cursor"], read: ["ID"], send: ["ID", "ProfileID", "Model", "Text", "RequestID"],
    stop: ["ID", "TurnID"], watch: ["ID", "TurnID", "Version"], delete: ["ID"],
  };
  const threads = new Map();
  const requests = new Map();
  const failures = new Map();
  const held = new Map();
  const waits = new Set();
  let tick = 1798588800;
  let counter = 0;

  const error = (status, message) => Object.assign(new Error(message), {status});
  const latest = id => threads.get(id).Turns.at(-1);
  const active = () => [...threads.values()].find(t => t.Thread.ActiveTurnID);
  const count = name => mock.calls.filter(c => c.name === name).length;
  const last = name => mock.calls.findLast(c => c.name === name)?.body;

  function seed(ID, Title, options = {}) {
    const {ProfileID = "a", Model = "Breeze Pro", Text = Title,
      Answer = "这是一条历史回答。", Status = "done", Issue = "", Version = 3} = options;
    const turn = {ID: "turn" + ++counter, Text, Answer, Status, Issue, Version, Created: tick};
    const Thread = {ID, Title, ProfileID, Model, Updated: ++tick, ActiveTurnID: Status === "running" ? turn.ID : ""};
    threads.set(ID, {Thread, Turns: [turn]});
  }

  function flush(ID, snapshot) {
    for (const w of [...waits]) {
      if (w.ID === ID) w.resolve({Turn: structuredClone(snapshot)});
    }
  }

  function publish(ID, Answer, Status = "running", Issue = "") {
    const turn = latest(ID);
    Object.assign(turn, {Answer, Status, Issue, Version: turn.Version + 1});
    const {Thread} = threads.get(ID);
    Thread.Updated = ++tick;
    Thread.ActiveTurnID = Status === "running" ? turn.ID : "";
    flush(ID, turn);
  }

  function watch(body, signal) {
    const {ID, TurnID, Version} = body;
    const turn = threads.get(ID).Turns.find(t => t.ID === TurnID);
    if (turn.Version > Version || turn.Status !== "running") return {Turn: turn};
    return new Promise((resolve, reject) => {
      const pending = {ID, resolve: finish(resolve), reject: finish(reject)};
      function finish(fn) {
        return value => {
          signal.removeEventListener("abort", cancel);
          waits.delete(pending);
          fn(value);
        };
      }
      function cancel() {
        mock.aborts++;
        pending.reject(new DOMException("已取消", "AbortError"));
      }
      waits.add(pending);
      signal.addEventListener("abort", cancel, {once: true});
    });
  }

  function perform(name, body, signal) {
    const {ID, Text, ProfileID, Model, RequestID, TurnID} = body;
    if (name === "list") {
      const sorted = [...threads.values()].map(t => t.Thread).sort((a, b) => b.Updated - a.Updated);
      const start = Number(body.Cursor.slice(1));
      return {Threads: sorted.slice(start, start + 3), NextCursor: start + 3 < sorted.length ? "p" + (start + 3) : ""};
    }
    if (name === "send" && requests.has(RequestID)) {
      const prev = requests.get(RequestID);
      if (JSON.stringify(body) !== JSON.stringify(prev.body)) throw error(409, "请求号重复");
      return prev.answer;
    }
    if (ID && !threads.has(ID)) throw error(404, "找不到对话");
    if (name === "send") {
      if (active()) throw error(409, "已有对话正在生成");
      const ThreadID = ID || "chat" + ++counter;
      if (!ID) {
        threads.set(ThreadID, {
          Thread: {ID: ThreadID, Title: Text.slice(0, 30), ProfileID, Model, Updated: ++tick},
          Turns: [],
        });
      }
      const {Thread, Turns} = threads.get(ThreadID);
      if (Thread.ProfileID !== ProfileID || Thread.Model !== Model) throw error(409, "原对话只读");
      if (Turns.length === 50) throw error(409, "对话已满");
      const turn = {ID: "turn" + ++counter, Text, Answer: "", Status: "running", Version: 1, Created: ++tick, Issue: ""};
      Turns.push(turn);
      Thread.Updated = tick;
      Thread.ActiveTurnID = turn.ID;
      const answer = {ThreadID, TurnID: turn.ID};
      requests.set(RequestID, {answer, body});
      if (mock.loseReceipt) {
        mock.loseReceipt = false;
        throw new TypeError("离线");
      }
      return answer;
    }
    if (name === "read") return threads.get(ID);
    if (name === "watch") return watch(body, signal);
    if (name === "stop") {
      if (threads.get(ID).Thread.ActiveTurnID === TurnID) publish(ID, latest(ID).Answer, "stopped");
      return {ok: true};
    }
    if (name === "delete") {
      if (threads.get(ID).Thread.ActiveTurnID) throw error(409, "仍在生成");
      threads.delete(ID);
      return {ok: true};
    }
  }

  async function api(path, body, {signal}) {
    const name = path.split("/")[1];
    if (path !== "chat/" + name || !bodies[name] || !(signal instanceof AbortSignal) ||
        Object.keys(body).sort().join() !== [...bodies[name]].sort().join()) {
      mock.errors.push("接口或字段不匹配 " + path);
      throw error(400, "请求格式不正确");
    }
    mock.calls.push({name, body: structuredClone(body)});
    if (mock.offline) throw new TypeError("离线");
    const failure = failures.get(name);
    if (failure) {
      failures.delete(name);
      if (failure.status === 401) SuiChat.unmount();
      throw failure;
    }
    const result = structuredClone(await perform(name, body, signal));
    // 此处故意让传输忽略 abort，以验证旧请求真实返回也不能写回。
    const gate = held.get(name);
    if (gate && !gate.waiting) {
      gate.waiting = true;
      await new Promise(resolve => { gate.release = resolve; });
      held.delete(name);
      mock.late++;
    }
    return result;
  }

  const mock = window.mock = {
    state, calls: [], pages: [], notes: [], errors: [], aborts: 0, late: 0,
    threads, requests, waits, latest, seed, publish, flush, count, last,
    fail(name, status, message) { failures.set(name, error(status, message)); },
    hold(name) { held.set(name, {}); },
    waiting(name) { return !!held.get(name)?.waiting; },
    release(name) { held.get(name).release(); },
    drop() {
      mock.offline = true;
      for (const w of [...waits]) w.reject(new TypeError("网络断开"));
    },
    mount() {
      SuiChat.mount(root, {
        state, api,
        navigate: page => mock.pages.push(page),
        notify: text => mock.notes.push(text),
        refresh: async () => state,
      });
    },
  };
  mock.mount();
})();
