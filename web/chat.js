(() => {
  "use strict";

  const paths = {
    history: "M3 5v5h5 M3.6 10a9 9 0 1 1 1.8 8 M12 7v5l3 2",
    plus: "M12 5v14 M5 12h14",
    down: "m6 9 6 6 6-6",
    send: "M12 19V5 M5 12l7-7 7 7",
    stop: "M6 6h12v12H6z",
    trash: "M3 6h18 M9 6V3h6v3 M5 6l1 15h12l1-15 M10 10v7 M14 10v7",
    close: "M6 6l12 12 M6 18 18 6",
    reload: "M20 4v6h-6 M4 20v-6h6 M20 10a8.3 8.3 0 0 0-15-3 M4 14a8.3 8.3 0 0 0 15 3",
    list: "M9 6h12 M9 12h12 M9 18h12 M3 6h1 M3 12h1 M3 18h1",
    compass: "M21.5 12a9.5 9.5 0 1 1-19 0 9.5 9.5 0 0 1 19 0Z M16 8l-2.5 5.5L8 16l2.5-5.5z",
    pen: "m4 16 12-12a2.8 2.8 0 0 1 4 4L8 20l-5 1z M14 6l4 4",
  };

  function icon(name) {
    const ns = "http://www.w3.org/2000/svg";
    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", paths[name]);
    svg.append(path);
    return svg;
  }

  function el(tag, cls, text) {
    const node = document.createElement(tag);
    if (cls) node.className = "sc-" + cls;
    if (text) node.textContent = text;
    return node;
  }

  function button(cls, label, action, symbol, iconOnly = false) {
    const node = el("button", cls, iconOnly ? "" : label);
    node.type = "button";
    node.onclick = action;
    if (symbol) node.prepend(icon(symbol));
    if (iconOnly) {
      node.setAttribute("aria-label", label);
      node.title = label;
    }
    return node;
  }

  function status(cls) {
    const node = el("div", cls);
    node.setAttribute("role", "status");
    return node;
  }

  function mark() {
    const image = el("img", "mark");
    image.src = "/mark.svg";
    image.alt = "";
    return image;
  }

  function requestID() {
    if (crypto.randomUUID) return crypto.randomUUID();
    // 非安全上下文的局域网页面也可用 getRandomValues。
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    bytes[6] = (bytes[6] & 15) | 64;
    bytes[8] = (bytes[8] & 63) | 128;
    return Array.from(bytes, (n, i) =>
      ([4, 6, 8, 10].includes(i) ? "-" : "") + n.toString(16).padStart(2, "0")
    ).join("");
  }

  function savedModels(state) {
    const providers = new Set(state.Providers.filter(p => p.Kind === "model").map(p => p.ID));
    return (state.Profiles || []).filter(p => providers.has(p.Provider) && p.CanList)
      .flatMap(p => p.Models.map(Model => ({
        ProfileID: p.ID, Model, label: p.Label, preferred: p.Default && p.Selected === Model,
      })));
  }

  const encoder = new TextEncoder();
  const size = text => encoder.encode(text).length;
  const sameModel = (a, b) => a.ProfileID === b.ProfileID && a.Model === b.Model;
  const ignored = (signal, error) => signal.aborted || error.status === 401;
  const reason = error => error.status && error.message ? error.message : "连接中断，请检查网络。";

  let dispose;
  function unmount() {
    dispose?.();
    dispose = null;
  }

  function mount(root, ctx) {
    unmount();
    const life = new AbortController();
    const models = savedModels(ctx.state);
    let selected = models.find(m => m.preferred) || models[0];
    const drafts = new Map();
    let view;
    let listing;
    const threads = new Map();

    const panel = el("div", "panel");
    const header = el("div", "header");
    const picker = el("div", "picker");
    const select = el("select", "models");
    select.setAttribute("aria-label", "选择模型，切换模型会新建对话");
    const modelName = el("strong", "model");
    const connection = el("span", "connection");
    const setup = () => ctx.navigate("model");
    const addModel = button("setup", "设置模型", setup);
    const modelLabel = el("div", "model-label");
    modelLabel.append(modelName, icon("down"));
    picker.append(modelLabel, connection, select);
    const newChat = button("tool", "新对话", () => openChat(), "plus");
    header.append(button("tool", "历史", showHistory, "history"), picker, addModel, newChat);

    const subject = el("div", "subject");
    const feed = el("div", "feed");
    feed.tabIndex = 0;
    feed.setAttribute("role", "region");
    feed.setAttribute("aria-label", "对话记录");
    const bottom = button("bottom", "回到底部", scrollToEnd, "down", true);
    const messages = el("div", "messages");
    messages.append(feed, bottom);
    const banner = status("banner");
    const composer = el("div", "composer");
    const input = el("textarea", "input");
    input.rows = 1;
    input.placeholder = "输入消息…";
    input.autocomplete = "off";
    input.setAttribute("aria-label", "输入消息");
    const send = button("send", "发送", submit, "send", true);
    const stop = button("stop", "停止", stopTurn, "stop");
    const limit = status("limit");
    const control = el("div", "control");
    control.append(input, send, stop);
    composer.append(control, limit);
    panel.append(header, subject, messages, banner, composer);

    const history = el("dialog", "history");
    history.setAttribute("aria-label", "历史对话");
    const historyHead = el("div", "dialog-head");
    const refresh = button("tool", "刷新历史", () => listThreads(), "reload", true);
    historyHead.append(el("h2", "", "历史对话"), refresh,
      button("tool", "关闭历史", () => history.close(), "close", true));
    const items = el("div", "items");
    const listStatus = status("list-status");
    history.append(historyHead, items, listStatus);
    const confirm = el("dialog", "confirm");
    confirm.setAttribute("aria-label", "删除对话");
    const confirmTitle = el("h2");
    const detail = el("p", "detail");
    const deleteError = status("delete-error");
    const actions = el("div", "actions");
    const cancel = button("cancel", "取消", () => confirm.close());
    const remove = button("remove", "删除", deleteThread);
    actions.append(cancel, remove);
    confirm.append(confirmTitle, detail, deleteError, actions);
    root.replaceChildren(panel, history, confirm);

    function leaveChat() {
      view?.controller.abort();
      view?.watch?.abort();
    }

    dispose = () => {
      life.abort();
      listing?.abort();
      leaveChat();
      drafts.clear();
      input.value = "";
      root.replaceChildren();
    };

    function nearEnd() {
      return feed.scrollHeight - feed.scrollTop - feed.clientHeight < 48;
    }

    function scrollToEnd() {
      feed.scrollTop = feed.scrollHeight;
      bottom.hidden = true;
    }

    feed.onscroll = () => { bottom.hidden = nearEnd(); };
    const layout = () => {
      const top = root.getBoundingClientRect().top + window.scrollY;
      const height = window.visualViewport?.height ?? window.innerHeight;
      panel.style.setProperty("--sc-space", Math.floor(height - top) + "px");
    };
    layout();
    // 外壳可能在同步挂载结束后才显示 section。
    const frame = requestAnimationFrame(layout);
    life.signal.addEventListener("abort", () => cancelAnimationFrame(frame), {once: true});
    window.addEventListener("resize", layout, {signal: life.signal});
    window.visualViewport?.addEventListener("resize", layout, {signal: life.signal});

    function showModel() {
      const thread = view.thread;
      const model = view.model;
      picker.hidden = !thread && !model;
      addModel.hidden = !picker.hidden;
      modelName.textContent = thread?.Model || model?.Model || "";
      connection.textContent = model?.label || "原连接不可用";
      select.replaceChildren();
      if (thread && !model) select.add(new Option(thread.Model + " · 只读", "", true, true));
      models.forEach((m, index) => {
        const prefix = thread && m !== model ? "新对话 · " : "";
        select.add(new Option(prefix + m.Model + " · " + m.label, String(index), false, m === model));
      });
      select.disabled = !models.length;
      subject.hidden = !thread;
      if (thread) {
        subject.replaceChildren(el("strong", "", thread.Title || "未命名对话"),
          button("tool", "删除当前对话", () => askDelete(thread), "trash", true));
      }
    }

    select.onchange = () => {
      if (select.value === "") return;
      selected = models[Number(select.value)];
      if (view.thread && selected !== view.model) ctx.notify("已新建对话，原对话保留在历史中。");
      openChat();
    };

    function welcome() {
      const intro = el("div", "welcome");
      const emblem = el("div", "emblem");
      emblem.append(mark());
      intro.append(emblem, el("h1", "", selected ? "今天想聊什么？" : "先连接一个模型"));
      if (!selected) {
        intro.append(el("p", "", "添加支持在线对话的模型后，就可以开始聊天了。"),
          button("connect", "添加模型连接", setup, "plus"));
      } else {
        const ideas = el("div", "ideas");
        for (const [symbol, title, text] of [
          ["list", "整理思路", "请帮我把以下想法整理成一份提纲：\n"],
          ["compass", "规划行程", "我想安排一次周末短途旅行，出发地是"],
          ["pen", "润色文字", "请帮我润色下面这段文字，保留原意：\n"],
        ]) {
          ideas.append(button("idea", title, () => {
            if (!input.value.trim()) edit(text);
            input.focus();
          }, symbol));
        }
        intro.append(ideas);
      }
      feed.replaceChildren(intro);
    }

    function draftFor(thread, model) {
      const key = thread?.ID ?? model;
      let draft = drafts.get(key);
      if (!draft) {
        draft = {text: ""};
        drafts.set(key, draft);
      }
      return draft;
    }

    function edit(text) {
      if (input.value !== text) input.value = text;
      view.draft.text = text;
      view.draft.request = null;
      view.error = "";
      updateControls();
    }

    input.oninput = () => edit(input.value);
    input.onkeydown = event => {
      if (event.key !== "Enter" || event.shiftKey || event.isComposing || event.keyCode === 229) return;
      if (matchMedia("(pointer: coarse)").matches && !event.ctrlKey && !event.metaKey) return;
      event.preventDefault();
      if (!event.repeat) submit();
    };

    function readOnly() {
      if (view.draft.lock) return view.draft.lock;
      if (!view.model) return "原连接或模型已不可用，历史对话只读。";
      if (view.count >= 50) return "已满 50 轮，请新建对话。";
      return "";
    }

    function notice(message, action, handler) {
      banner.replaceChildren(el("span", "", message));
      if (action) banner.append(button("retry", action, handler));
    }

    function updateControls() {
      const {thread, sending, active, loading, draft} = view;
      const locked = readOnly();
      const bytes = size(input.value.trim());
      const tooLong = bytes > 8192;
      panel.classList.toggle("sc-locked", !!locked);
      composer.hidden = loading || (!thread && !view.model) || (locked && !active && !input.value);
      input.readOnly = !!(sending || locked);
      input.placeholder = active ? "等待回答时也可以起草消息…" : "输入消息…";
      send.hidden = !!active;
      stop.hidden = !active;
      stop.disabled = !!active?.stopping;
      send.disabled = !!(sending || loading || active || locked || !bytes || tooLong);
      limit.textContent = bytes >= 7000 ? bytes + " / 8192 字节" + (tooLong ? "，请缩短消息" : "") : "";
      limit.classList.toggle("sc-over", tooLong);
      input.setAttribute("aria-invalid", String(tooLong));
      banner.replaceChildren();
      if (loading || (!thread && !view.model)) return;
      if (sending) notice("正在发送…");
      else if (active?.stopError) notice(active.stopError, "重试停止", stopTurn);
      else if (active?.disconnected) notice(active.disconnected, "立即重连", watchTurn);
      else if (active?.stopping) notice("正在停止，等待确认…");
      else if (active) return;
      else if (locked) {
        if (models.length) notice(locked, "新对话", () => openChat());
        else notice(locked, "设置模型", setup);
      } else if (draft.request) {
        notice("发送结果未确认。可先查看历史，重试会沿用原请求。", "重试", submit);
      } else if (view.error) notice(view.error, view.conflict ? "查看历史" : "", showHistory);
    }

    // 每次进入对话都持有独立的取消信号。即使传输忽略取消，旧回调也不再拥有界面。
    function openChat(thread = null) {
      leaveChat();
      const model = thread ? models.find(m => sameModel(m, thread)) : selected;
      view = {
        controller: new AbortController(), thread, model, draft: draftFor(thread, model),
        count: 0, loading: !!thread,
      };
      bottom.hidden = true;
      input.value = view.draft.text;
      showModel();
      updateControls();
      if (thread) readThread(thread.ID);
      else welcome();
    }

    async function snapshot(ID, signal) {
      const data = await ctx.api("chat/read", {ID}, {signal});
      if (data.Thread.ID !== ID) throw new Error();
      return data;
    }

    async function readThread(ID) {
      const {signal} = view.controller;
      feed.replaceChildren(status("loader"));
      feed.firstChild.textContent = "正在读取对话…";
      try {
        const {Thread, Turns} = await snapshot(ID, signal);
        if (signal.aborted) return;
        view.thread = Thread;
        view.model = models.find(m => sameModel(m, Thread));
        view.loading = false;
        showModel();
        feed.replaceChildren();
        for (const turn of Turns) appendTurn(turn);
        if (!Turns.length) feed.append(el("div", "loader", "暂无消息"));
        updateControls();
        scrollToEnd();
        if (view.active) watchTurn();
      } catch (error) {
        if (ignored(signal, error)) return;
        const failure = el("div", "loader");
        failure.append(el("span", "", reason(error)),
          button("retry", "重新读取", () => openChat(view.thread), "reload"));
        feed.replaceChildren(failure);
      }
    }

    function appendTurn(turn) {
      const block = el("article", "turn");
      const user = el("div", "question", turn.Text);
      user.setAttribute("aria-label", "我的消息");
      const byline = el("div", "byline");
      const state = status("state");
      byline.append(mark(), el("strong", "", "随行助手"), state);
      const answer = el("div", "answer");
      const issue = el("div", "issue");
      block.append(user, byline, answer, issue);
      feed.append(block);
      const row = {turn, state, answer, issue};
      view.count++;
      if (turn.Status === "running") view.active = row;
      paint(row);
    }

    function paint({turn, state, answer, issue}) {
      const running = turn.Status === "running";
      const label = {
        running: "生成中", stopped: "已停止", failed: "生成失败", interrupted: "生成中断",
      }[turn.Status] || "";
      if (state.textContent !== label) state.textContent = label;
      state.classList.toggle("sc-running", running);
      // 流式文本是完整快照。只把终态交给 11 的安全渲染器。
      if (!running && window.SuiText?.render) {
        try {
          window.SuiText.render(answer, turn.Answer);
          if (turn.Status === "done" && ctx.state.User?.Admin && ctx.reviewJob) {
            for (const code of answer.querySelectorAll("pre > code")) {
              const card = code.closest(".card");
              const language = card?.querySelector(".tag")?.textContent || "";
              if (!/^(bash|sh|shell|zsh|console)$/i.test(language)) continue;
              const source = code.textContent;
              if (!source.trim() || new TextEncoder().encode(source).length > 4096) continue;
              const review = button("review", "带到云任务审核", () => ctx.reviewJob(source));
              card.append(review);
            }
          }
        } catch {
          answer.textContent = turn.Answer;
        }
      } else {
        answer.textContent = turn.Answer;
      }
      issue.textContent = turn.Issue;
      if (["failed", "interrupted", "stopped"].includes(turn.Status)) {
        issue.append(button("retry", "重新编辑", () => {
          if (readOnly() || view.sending) return;
          if (input.value && input.value !== turn.Text) {
            ctx.notify("请先处理输入框中的草稿。");
            return;
          }
          edit(turn.Text);
          input.focus();
        }));
      }
    }

    async function submit() {
      if (send.disabled || view.active) return;
      const {draft, model, thread, controller} = view;
      const {signal} = controller;
      // 只有用户主动重试未确认的原文时才重放同一个请求。
      const replay = !!draft.request;
      view.conflict = false;
      const request = draft.request || {
        ID: thread?.ID || "", ProfileID: model.ProfileID, Model: model.Model,
        Text: input.value.trim(), RequestID: requestID(),
      };
      if (size(JSON.stringify(request)) > 32768) {
        view.error = "消息编码后过长，请缩短消息。";
        updateControls();
        return;
      }
      draft.request = request;
      view.sending = true;
      updateControls();
      try {
        const {ThreadID, TurnID} = await ctx.api("chat/send", request, {signal});
        if (signal.aborted) return;
        if (!ThreadID || !TurnID || (thread && ThreadID !== thread.ID)) throw new Error();
        view.sending = false;
        draft.text = "";
        draft.request = null;
        view.error = "";
        if (!thread) {
          view.thread = {
            ID: ThreadID, ProfileID: model.ProfileID, Model: model.Model,
            Title: Array.from(request.Text).slice(0, 36).join(""),
          };
          view.draft = draftFor(view.thread, model);
          showModel();
        }
        input.value = "";
        if (history.open) listThreads();
        if (replay) {
          // 丢失回执后可能已经从历史读到了这一轮，重新读取可避免重复插入。
          openChat(view.thread);
          return;
        }
        if (!view.count) feed.replaceChildren();
        view.thread.ActiveTurnID = TurnID;
        appendTurn({ID: TurnID, Text: request.Text, Answer: "", Issue: "", Status: "running", Version: 0});
        updateControls();
        scrollToEnd();
        watchTurn();
      } catch (error) {
        if (ignored(signal, error)) return;
        view.sending = false;
        if (error.status >= 400 && error.status < 500 && error.status !== 408) {
          draft.request = null;
          view.error = reason(error);
          view.conflict = error.status === 409;
          // Thread 不含端点或协议，绑定变化只能由服务端判断。
          if (thread && ([403, 404].includes(error.status) || /只读|连接已变更|模型已移除/.test(view.error))) {
            draft.lock = view.error;
          }
        }
        updateControls();
      }
    }

    function watchTurn() {
      const row = view.active;
      if (!row) return;
      view.watch?.abort();
      view.watch = new AbortController();
      const {signal} = view.watch;
      const ID = view.thread.ID;
      const TurnID = row.turn.ID;
      let delay = 1000;
      let timer;
      signal.addEventListener("abort", () => clearTimeout(timer), {once: true});

      async function next() {
        const Version = row.turn.Version;
        try {
          const {Turn} = await ctx.api("chat/watch", {ID, TurnID, Version}, {signal});
          if (signal.aborted) return;
          if (Turn.ID !== TurnID) throw new Error();
          const follow = nearEnd();
          if (row.disconnected) {
            row.disconnected = "";
            updateControls();
          }
          delay = 1000;
          if (Turn.Version > Version) {
            row.turn = Turn;
            paint(row);
            if (Turn.Status !== "running") {
              view.thread.ActiveTurnID = "";
              view.active = null;
              updateControls();
              if (history.open) listThreads();
            }
            if (follow) scrollToEnd();
            else bottom.hidden = nearEnd();
          }
          if (view.active) timer = setTimeout(next, Turn.Version > Version ? 0 : 250);
        } catch (error) {
          if (ignored(signal, error)) return;
          const retry = !error.status || error.status >= 500 || [408, 429].includes(error.status);
          row.disconnected = retry ? "连接中断，正在尝试恢复回答…" : reason(error);
          updateControls();
          if (retry) {
            timer = setTimeout(next, delay);
            delay = Math.min(delay * 2, 15000);
          }
        }
      }
      next();
    }

    function resume() {
      if (!document.hidden && view.active) watchTurn();
    }

    window.addEventListener("online", resume, {signal: life.signal});
    document.addEventListener("visibilitychange", resume, {signal: life.signal});

    async function stopTurn() {
      const row = view.active;
      if (!row || row.stopping) return;
      const {signal} = view.controller;
      row.stopError = "";
      row.stopping = true;
      updateControls();
      try {
        await ctx.api("chat/stop", {ID: view.thread.ID, TurnID: row.turn.ID}, {signal});
        // stop 只确认收到操作，以 watch 的最终快照为准。
        if (!signal.aborted && view.active === row) watchTurn();
      } catch (error) {
        if (ignored(signal, error) || view.active !== row) return;
        row.stopping = false;
        row.stopError = "停止未确认。" + reason(error);
        updateControls();
      }
    }

    function showHistory() {
      history.showModal();
      listThreads();
    }

    const date = new Intl.DateTimeFormat("zh-CN", {
      month: "short", day: "numeric", hour: "2-digit", minute: "2-digit",
    });

    function renderList() {
      items.replaceChildren();
      for (const thread of threads.values()) {
        const title = thread.Title || "未命名对话";
        const item = el("div", "item");
        const open = button("open", "", () => {
          history.close();
          openChat(thread);
        });
        if (thread.ID === view.thread?.ID) open.setAttribute("aria-current", "true");
        const info = el("span", "info");
        if (thread.ActiveTurnID) info.append(el("span", "live", "生成中"));
        info.append(el("span", "", thread.Model), el("time", "", date.format(thread.Updated * 1000)));
        open.append(el("strong", "", title), info);
        item.append(open, button("tool", "删除对话 " + title, () => askDelete(thread), "trash", true));
        items.append(item);
      }
    }

    async function listThreads(next = "") {
      listing?.abort();
      listing = new AbortController();
      const {signal} = listing;
      if (!next) {
        threads.clear();
        items.replaceChildren();
        history.scrollTop = 0;
      }
      listStatus.textContent = "正在读取历史…";
      try {
        const {Threads, NextCursor} = await ctx.api("chat/list", {Cursor: next}, {signal});
        if (signal.aborted) return;
        for (const thread of Threads) threads.set(thread.ID, thread);
        renderList();
        listStatus.textContent = threads.size ? "已显示全部对话" : "还没有历史对话";
        if (NextCursor) listStatus.replaceChildren(button("more", "加载更多", () => listThreads(NextCursor)));
      } catch (error) {
        if (ignored(signal, error)) return;
        listStatus.replaceChildren(el("span", "", reason(error)),
          button("retry", "重试", () => listThreads(next)));
      }
    }

    let target;
    function describeDelete() {
      const active = !!target.ActiveTurnID;
      confirmTitle.textContent = active ? "停止生成并删除对话？" : "删除这段对话？";
      detail.textContent = "「" + (target.Title || "未命名对话") + "」删除后无法恢复。" +
        (active ? "已生成的内容仍可能计费。" : "");
      remove.textContent = active ? "停止并删除" : "确认删除";
    }

    function askDelete(thread) {
      target = {...thread};
      describeDelete();
      deleteError.textContent = "";
      confirm.showModal();
      cancel.focus();
    }

    confirm.oncancel = event => {
      if (remove.disabled) event.preventDefault();
    };

    async function deleteThread() {
      if (remove.disabled) return;
      const {ID, ActiveTurnID} = target;
      const {signal} = life;
      cancel.disabled = remove.disabled = true;
      deleteError.textContent = "正在处理…";
      try {
        if (ActiveTurnID) {
          await ctx.api("chat/stop", {ID, TurnID: ActiveTurnID}, {signal});
          if (signal.aborted) return;
          if (view.thread?.ID === ID && view.active?.turn.ID === ActiveTurnID) watchTurn();
          const {Thread} = await snapshot(ID, signal);
          if (signal.aborted) return;
          target = Thread;
          if (Thread.ActiveTurnID) {
            describeDelete();
            deleteError.textContent = "对话仍在生成，请稍后重试。";
            return;
          }
        }
        try {
          await ctx.api("chat/delete", {ID}, {signal});
        } catch (error) {
          if (signal.aborted || error.status !== 409) throw error;
          // 列表快照可能已过期，停止新任务前需再次明确确认。
          const {Thread} = await snapshot(ID, signal);
          if (signal.aborted) return;
          target = Thread;
          describeDelete();
          deleteError.textContent = "对话状态已变化，请重新确认。";
          return;
        }
        if (signal.aborted) return;
        confirm.close();
        drafts.delete(ID);
        if (view.thread?.ID === ID) openChat();
        if (history.open) listThreads();
        ctx.notify("对话已删除");
      } catch (error) {
        if (!ignored(signal, error)) deleteError.textContent = reason(error);
      } finally {
        if (!signal.aborted) cancel.disabled = remove.disabled = false;
      }
    }

    openChat();
    if (ctx.draft && selected) {
      edit(ctx.draft);
      input.focus();
    }
  }

  window.SuiChat = {mount, unmount};
})();
