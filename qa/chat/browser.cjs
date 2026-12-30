// 从工作树根目录执行 node qa/chat/browser.cjs [证据目录]，仅使用本机 Playwright 和 Chrome。
"use strict";

const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const output = process.argv[2];
const root = path.resolve(__dirname, "../..");
const web = file => fs.readFileSync(path.join(root, "web", file), "utf8");
// 只借用外壳导航和基础样式。合入其他组件后也不会启动 app.js 或访问服务端。
const aside = web("index.html").match(/<aside\b[^>]*>[\s\S]*?<\/aside>/)[0]
  .replace(/<button\b[^>]*data-page="chat"[^>]*>[^<]*<\/button>/, "")
  .replace(/<nav\b[^>]*>/, '$&<button data-page="chat" aria-current="page">对话</button>')
  .replace('id="who">', 'id="who">小林')
  .replace('id="avatar">', 'id="avatar">林')
  .replace('id="role">', 'id="role">普通账号')
  .replace('id="admin-nav"', 'id="admin-nav" hidden');
const pageHTML = [
  '<!doctype html><html lang="zh-CN"><meta charset="utf-8">',
  '<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">',
  '<link rel="icon" href="/mark.svg"><link rel="stylesheet" href="/style.css">',
  '<link rel="stylesheet" href="/chat.css">',
  '<script src="/chat.js" defer></script><script src="/mock.js" defer></script>',
  '<body><div id="app">', aside, '<main><section id="chat"></section></main></div></body></html>',
].join("\n");

const assets = new Map([
  ["/", ["text/html", pageHTML]],
  ["/mock.js", ["text/javascript", fs.readFileSync(path.join(__dirname, "mock.js"), "utf8")]],
  ["/chat.js", ["text/javascript", web("chat.js")]],
  ["/chat.css", ["text/css", web("chat.css")]],
  ["/style.css", ["text/css", web("style.css")]],
  ["/mark.svg", ["image/svg+xml", web("mark.svg")]],
]);
const csp = "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; " +
  "base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'";
const origin = "http://127.0.0.1";
const results = {passed: [], layouts: [], errors: []};
const pass = label => {
  results.passed.push(label);
  console.log("PASS", label);
};

async function fixture(browser, width, height) {
  const phone = width < 761;
  const context = await browser.newContext({
    viewport: {width, height}, isMobile: phone, hasTouch: phone, locale: "zh-CN",
    timezoneId: "Asia/Shanghai", serviceWorkers: "block", reducedMotion: "reduce",
  });
  await context.route("**/*", route => {
    const url = new URL(route.request().url());
    const asset = url.origin === origin && assets.get(url.pathname);
    if (!asset) {
      results.errors.push("出现非测试资源请求");
      return route.abort();
    }
    return route.fulfill({
      status: 200, contentType: asset[0] + "; charset=utf-8", body: asset[1],
      headers: {"Content-Security-Policy": csp},
    });
  });
  const page = await context.newPage();
  page.setDefaultTimeout(4000);
  page.on("pageerror", error => results.errors.push(error.message));
  page.on("console", msg => { if (msg.type() === "error") results.errors.push(msg.text()); });
  const evaluate = (fn, arg) => page.evaluate(fn, arg);
  const wait = (fn, arg) => page.waitForFunction(fn, arg, {timeout: 4000});
  const chat = page.locator("#chat");
  const loc = cls => chat.locator(".sc-" + cls);
  const click = name => chat.getByRole("button", {name, exact: true}).click();
  async function load() {
    if (page.url() !== "about:blank") assert.deepEqual(await evaluate(() => mock.errors), []);
    await page.goto(origin + "/");
    await loc("input").waitFor();
    assert.equal(await evaluate(() => window.SuiText), undefined);
  }
  await load();
  async function screenshot(label) {
    if (output) await page.screenshot({path: path.join(output, width + "-" + label + ".png")});
  }
  async function layout(label) {
    const metrics = await evaluate(() => {
      const doc = document.documentElement;
      const panel = document.querySelector("#chat .sc-panel");
      const elements = [doc, panel, ...panel.querySelectorAll(
        ".sc-feed,.sc-header,.sc-control,.sc-answer,.sc-question,.sc-welcome,.sc-subject"
      ), ...document.querySelectorAll("dialog[open],dialog[open] .sc-items")];
      return {
        viewport: [innerWidth, innerHeight], page: [doc.scrollWidth, doc.scrollHeight],
        panelBottom: panel.getBoundingClientRect().bottom,
        horizontalOverflow: elements.filter(n => n.scrollWidth > n.clientWidth + 1).map(n => n.className || n.tagName),
      };
    });
    results.layouts.push({label, ...metrics});
    assert.deepEqual(metrics.viewport, [width, height]);
    assert.deepEqual(metrics.horizontalOverflow, [], label);
    assert.ok(metrics.panelBottom <= height && metrics.page[1] <= height + 1, JSON.stringify(metrics));
  }
  async function send(text) {
    await loc("input").fill(text);
    await click("发送");
  }
  async function pending() {
    await wait(() => mock.waits.size === 1);
    return evaluate(() => mock.last("watch").ID);
  }
  async function publish(answer, status = "done") {
    await evaluate(([text, state]) => mock.publish(mock.last("watch").ID, text, state), [answer, status]);
    await wait(text => [...document.querySelectorAll(".sc-answer")].at(-1).textContent === text, answer);
  }
  async function finish() {
    assert.deepEqual(await evaluate(() => mock.errors), []);
    assert.deepEqual(results.errors, []);
    await context.close();
  }
  return {context, page, evaluate, wait, loc, click, load, layout, screenshot, send, pending, publish, finish};
}

async function normal(browser, width, height) {
  const {page, evaluate, wait, loc, click, layout, screenshot, send, pending, publish, finish} =
    await fixture(browser, width, height);
  assert.equal(await loc("model").textContent(), "Breeze Pro");
  assert.equal(await loc("models").locator("option").count(), 3);
  assert.ok(await loc("send").isDisabled());
  await layout("空对话");
  await screenshot("empty");
  await click("历史");
  await wait(() => document.querySelector(".sc-list-status").textContent.includes("还没有"));
  await click("关闭历史");
  await click("整理思路");
  assert.match(await loc("input").inputValue(), /提纲/);
  assert.equal(await evaluate(() => mock.count("send")), 0);

  await send("想在杭州过一个慢节奏的周末，有什么建议？");
  const ID = await pending();
  const first = await evaluate(() => mock.last("send"));
  assert.match(first.RequestID, /^[\da-f]{8}-[\da-f]{4}-4[\da-f]{3}-[89ab][\da-f]{3}-[\da-f]{12}$/);
  assert.deepEqual([first.ID, first.ProfileID, first.Model], ["", "a", "Breeze Pro"]);
  assert.equal(await evaluate(() => mock.calls.find(c => c.name === "watch").body.Version), 0);
  await publish("周六沿西湖走一段。", "running");
  await pending();
  await evaluate(id => mock.flush(id, {...mock.latest(id), Answer: "过期文本", Version: 1}), ID);
  await pending();
  assert.equal(await loc("answer").textContent(), "周六沿西湖走一段。");
  await evaluate(id => mock.flush(id, {...mock.latest(id), Answer: "相同版本"}), ID);
  await pending();
  assert.equal(await loc("answer").textContent(), "周六沿西湖走一段。");
  const plan = "周六沿西湖走一段。从北山街出发，穿过白堤，在孤山找个地方喝茶。\n\n周日留给运河边的老街。沿小河直街散步，午后去桥西看博物馆。";
  await publish(plan);
  await send("如果周日下雨呢？");
  assert.equal(await pending(), ID);
  const second = await evaluate(() => mock.last("send"));
  assert.equal(second.ID, ID);
  assert.notEqual(first.RequestID, second.RequestID);
  const rain = "可以把博物馆挪到上午。午饭后找一家临河的茶馆，听雨、读书，等雨小了再逛老街。";
  await publish(rain, "running");
  await pending();
  await layout("多轮生成");
  await screenshot("chat");
  assert.deepEqual(await loc("answer").allTextContents(), [plan, rain]);
  await click("停止");
  await wait(() => document.querySelectorAll(".sc-state")[1].textContent === "已停止");
  assert.equal(await evaluate(() => mock.count("stop")), 1);
  assert.equal(await loc("answer").last().textContent(), rain);
  await loc("models").selectOption("2");
  assert.equal(await loc("turn").count(), 0);
  assert.equal(await loc("model").textContent(), "Ink");
  await send("继续写一段。");
  const nextID = await pending();
  assert.notEqual(nextID, ID);
  const switched = await evaluate(() => mock.last("send"));
  assert.deepEqual([switched.ID, switched.ProfileID, switched.Model], ["", "b", "Ink"]);
  assert.deepEqual(await evaluate(() => mock.state.Profiles[0].Selected), "Breeze Pro");
  await publish("写作练习已完成。");
  await click("历史");
  await loc("open").filter({hasText: "杭州"}).click();
  await wait(() => document.querySelectorAll(".sc-turn").length === 2);
  assert.equal(await loc("model").textContent(), "Breeze Pro");
  assert.equal(await loc("question").first().getAttribute("contenteditable"), null);
  pass(width + " 空态、模型过滤、UUID、多轮、旧及同版快照、停止、切模型新建、历史固定模型");

  await loc("input").fill("中".repeat(2731));
  assert.ok(await loc("send").isDisabled());
  assert.match(await loc("limit").textContent(), /8193/);
  await loc("input").fill("\u0001".repeat(6000));
  await click("发送");
  assert.match(await loc("banner").textContent(), /编码后过长/);
  const hostile = '<img src="/no-image" onerror="alert(1)"><script>bad()</script>';
  const longText = hostile.padEnd(8192, "x");
  await send(longText);
  assert.equal(await pending(), ID);
  const answer = (hostile + "y".repeat(65536)).slice(0, 65536);
  await publish(answer, "running");
  await pending();
  await layout("8192 字节输入和 65536 字节流式回答");
  await loc("feed").evaluate(n => { n.scrollTop = 0; });
  await loc("bottom").waitFor();
  await publish(answer.slice(0, -1) + "z");
  assert.equal(await loc("feed").evaluate(n => n.scrollTop), 0);
  await click("回到底部");
  await wait(() => document.querySelector(".sc-bottom").hidden);
  assert.equal(await page.locator(".sc-question img,.sc-answer img,#chat script").count(), 0);
  await layout("超长回答终态");
  await screenshot("long");
  pass(width + " 字节上限、请求体上限、纯文本防注入、长内容换行、阅读位置、回到底部");
  await finish();
}

async function recovery(browser) {
  const {context, evaluate, wait, loc, click, load, layout, screenshot, send, pending, publish, finish} =
    await fixture(browser, 390, 844);
  await evaluate(() => { mock.loseReceipt = true; });
  await send("给我列一份春游清单。");
  await loc("retry").waitFor();
  const original = await evaluate(() => mock.last("send"));
  assert.equal(await loc("input").inputValue(), original.Text);
  assert.equal(await evaluate(() => mock.count("send")), 1);
  await click("重试");
  const ID = await pending();
  assert.deepEqual(await evaluate(() => mock.last("send")), original);
  assert.equal(await evaluate(() => mock.requests.size), 1);
  await publish("一、随身物品", "running");
  await pending();
  const version = await evaluate(() => mock.last("watch").Version);
  await context.setOffline(true);
  await evaluate(() => mock.drop());
  await loc("retry").waitFor();
  await layout("离线重连");
  await screenshot("offline");
  await evaluate(id => {
    mock.publish(id, "一、随身物品\n水壶、纸巾。");
    mock.publish(id, "一、随身物品\n水壶、纸巾。\n二、防晒用品\n帽子、防晒霜。", "done");
    mock.offline = false;
  }, ID);
  await context.setOffline(false);
  await wait(() => document.querySelector(".sc-answer").textContent.endsWith("防晒霜。"));
  assert.equal(await evaluate(() => mock.last("watch").Version), version);
  assert.equal(await evaluate(() => mock.count("send")), 2);
  assert.equal(await loc("question").count(), 1);
  assert.equal(await loc("banner").textContent(), "");
  pass("发送回执丢失、手动原 UUID 重试、Chrome 离线后按已知版本补齐、无自动重发");

  await send("再加两件物品");
  await pending();
  await evaluate(() => mock.drop());
  await wait(() => document.querySelector(".sc-banner").textContent.includes("连接中断"));
  await evaluate(id => {
    mock.publish(id, "便携雨衣、备用袜子。");
    mock.offline = false;
  }, ID);
  await wait(() => [...document.querySelectorAll(".sc-answer")].at(-1).textContent === "便携雨衣、备用袜子。");
  await pending();
  await evaluate(() => mock.fail("stop", 503, "模拟暂时不可用"));
  await click("停止");
  await click("重试停止");
  await wait(() => [...document.querySelectorAll(".sc-state")].at(-1).textContent === "已停止");
  assert.equal(await evaluate(() => mock.count("stop")), 2);
  await send("模拟失败");
  await pending();
  await evaluate(id => mock.publish(id, "部分回答", "failed", "模拟服务超时"), ID);
  await wait(() => [...document.querySelectorAll(".sc-state")].at(-1).textContent === "生成失败");
  assert.match(await loc("issue").last().textContent(), /模拟服务超时/);
  await loc("issue").last().getByRole("button").click();
  assert.equal(await loc("input").inputValue(), "模拟失败");
  assert.equal(await evaluate(() => mock.count("send")), 4);
  pass("断线退避恢复、停止出错重试、失败内容保留、手动重新编辑");

  await load();
  await evaluate(() => mock.seed("thread", "已接收的任务"));
  await click("历史");
  await loc("open").click();
  await evaluate(() => { mock.loseReceipt = true; });
  await send("确认回执");
  await loc("retry").waitFor();
  await evaluate(() => mock.publish("thread", "已处理。", "done"));
  await click("历史");
  await loc("open").click();
  await wait(() => document.querySelectorAll(".sc-turn").length === 2);
  await click("重试");
  await wait(() => !document.querySelector(".sc-send").hidden);
  assert.equal(await loc("turn").count(), 2);
  assert.equal(await evaluate(() => mock.requests.size), 1);
  pass("历史已含本次回执时重试不重复展示同一轮");
  await finish();
}

async function historyFlow(browser) {
  const {evaluate, wait, loc, click, load, layout, screenshot, send, pending, finish} =
    await fixture(browser, 390, 844);
  await evaluate(() => {
    mock.seed("archived", "旧连接记录", {ProfileID: "gone", Model: "Archive", Answer: "以前的内容"});
    mock.seed("inactive", "暂不可用的连接", {ProfileID: "c", Model: "Offline"});
    mock.seed("notes", "整理读书笔记");
    mock.seed("weekend", "周末的徒步清单", {ProfileID: "b", Model: "Ink"});
    mock.seed("garden", "阳台上适合种什么？", {Model: "Breeze"});
    mock.seed("route", "去西湖的路线", {Status: "interrupted", Issue: "模拟服务重启"});
    mock.fail("list", 503, "读取失败");
  });
  await click("历史");
  await click("重试");
  await loc("more").waitFor();
  assert.equal(await loc("open").count(), 3);
  await evaluate(() => mock.fail("list", 503, "下一页加载失败"));
  await click("加载更多");
  await click("重试");
  assert.equal(await loc("open").count(), 6);
  assert.deepEqual(await evaluate(() => mock.calls.filter(c => c.name === "list").map(c => c.body.Cursor)),
    ["", "", "p3", "p3"]);
  assert.equal(await loc("more").count(), 0);
  await layout("历史分页");
  await screenshot("history");
  await loc("open").filter({hasText: "旧连接记录"}).click();
  await loc("answer").waitFor();
  assert.equal(await loc("answer").textContent(), "以前的内容");
  assert.ok(await loc("input").isHidden());
  assert.match(await loc("banner").textContent(), /只读/);
  await click("历史");
  await loc("open").filter({hasText: "西湖"}).click();
  assert.match(await loc("issue").textContent(), /模拟服务重启/);
  assert.equal(await loc("state").textContent(), "生成中断");
  assert.equal(await evaluate(() => mock.count("send")), 0);
  await evaluate(() => mock.fail("send", 409, "原端点已变更，历史对话只读"));
  await send("保留草稿");
  assert.ok(await loc("input").evaluate(n => n.readOnly));
  assert.ok(await loc("send").isDisabled());
  assert.equal(await loc("input").inputValue(), "保留草稿");
  await click("历史");
  await loc("open").filter({hasText: "西湖"}).click();
  await loc("answer").waitFor();
  assert.ok(await loc("input").evaluate(n => n.readOnly));
  pass("分页游标、首页及下页重试、连接缺失只读、重启中断、服务端拒绝改址后续写");

  await click("删除当前对话");
  await click("取消");
  assert.equal(await evaluate(() => mock.count("delete")), 0);
  await click("删除当前对话");
  await evaluate(() => mock.fail("delete", 500, "删除暂时失败"));
  await click("确认删除");
  assert.equal(await loc("delete-error").textContent(), "删除暂时失败");
  await click("确认删除");
  await loc("welcome").waitFor();
  assert.ok(await evaluate(() => !mock.threads.has("route")));

  await click("历史");
  await click("删除对话 阳台上适合种什么？");
  await evaluate(() => mock.seed("garden", "阳台上适合种什么？", {Status: "running", Answer: "薄荷"}));
  await click("确认删除");
  await wait(() => document.querySelector(".sc-remove").textContent === "停止并删除");
  assert.equal(await evaluate(() => mock.count("stop")), 0);
  await screenshot("delete");
  await click("停止并删除");
  await wait(() => !mock.threads.has("garden"));
  assert.deepEqual(await evaluate(() => mock.calls.slice(-6).map(c => c.name)),
    ["delete", "read", "stop", "read", "delete", "list"]);
  await click("关闭历史");
  await send("边生成边删除");
  const id = await pending();
  await click("删除当前对话");
  await click("停止并删除");
  await loc("welcome").waitFor();
  assert.ok(await evaluate(id => !mock.threads.has(id), id));
  assert.equal(await evaluate(() => mock.waits.size), 0);
  pass("删除取消、失败重试、409 后二次确认、停止并读取终态再删除、生成中删除当前对话");

  await load();
  await evaluate(() => {
    mock.seed("limit", "已经 50 轮");
    const {Turns} = mock.threads.get("limit");
    while (Turns.length < 50) Turns.push({...Turns[0], ID: "history-" + Turns.length});
    mock.fail("read", 500, "读取中断");
  });
  await click("历史");
  await loc("open").click();
  await click("重新读取");
  assert.equal(await loc("turn").count(), 50);
  assert.ok(await loc("input").isHidden());
  assert.match(await loc("banner").textContent(), /50 轮/);
  await evaluate(() => {
    mock.state.Profiles = mock.state.Profiles.slice(2);
    mock.mount();
  });
  assert.ok(await loc("input").isHidden());
  await click("添加模型连接");
  assert.deepEqual(await evaluate(() => mock.pages), ["model"]);
  await click("历史");
  await loc("open").click();
  assert.equal(await loc("turn").count(), 50);
  assert.match(await loc("banner").textContent(), /只读/);
  await layout("无模型仍可读取历史");
  pass("读取失败恢复、50 轮上限、无可用连接跳转设置、仍可读取历史");
  await finish();
}

async function isolation(browser) {
  const {page, evaluate, wait, loc, click, load, layout, send, pending, publish, finish} =
    await fixture(browser, 1440, 900);
  await evaluate(() => {
    mock.seed("a", "先打开的会话", {Answer: "旧回答"});
    mock.hold("list");
  });
  await click("历史");
  await wait(() => mock.waiting("list"));
  await evaluate(() => mock.seed("b", "后打开的会话", {Answer: "新回答"}));
  await click("刷新历史");
  await wait(() => document.querySelectorAll(".sc-open").length === 2);
  await evaluate(() => mock.release("list"));
  await wait(() => mock.late === 1);
  assert.equal(await loc("open").count(), 2);
  await evaluate(() => mock.hold("read"));
  await loc("open").filter({hasText: "先打开"}).click();
  await wait(() => mock.waiting("read"));
  await click("历史");
  await loc("open").filter({hasText: "后打开"}).click();
  await loc("answer").waitFor();
  await evaluate(() => mock.release("read"));
  await wait(() => mock.late === 2);
  assert.equal(await loc("answer").textContent(), "新回答");
  pass("忽略取消信号的列表与读取迟回均未覆盖新界面");

  await evaluate(() => mock.hold("watch"));
  await send("旧任务");
  await wait(() => mock.waiting("watch"));
  await click("新对话");
  await evaluate(() => mock.release("watch"));
  await wait(() => mock.late === 3);
  assert.equal(await loc("turn").count(), 0);
  await send("另一轮");
  assert.match(await loc("banner").textContent(), /已有对话正在生成/);
  assert.equal(await loc("input").inputValue(), "另一轮");
  await evaluate(() => mock.publish("b", "后台补齐的内容"));
  await click("查看历史");
  await loc("open").filter({hasText: "生成中"}).click();
  assert.equal(await pending(), "b");
  assert.equal(await loc("answer").last().textContent(), "后台补齐的内容");
  assert.equal(await evaluate(() => mock.last("watch").Version), 2);
  await loc("input").fill("未发送的草稿");
  await evaluate(() => { SuiChat.unmount(); SuiChat.unmount(); });
  assert.equal(await page.locator("#chat > *").count(), 0);
  assert.equal(await evaluate(() => mock.waits.size), 0);
  assert.equal(await evaluate(() => mock.count("stop")), 0);
  assert.equal(await evaluate(() => mock.aborts), 1);
  await evaluate(() => {
    mock.publish("b", "切页期间的终态", "done");
    mock.mount();
  });
  assert.equal(await loc("input").inputValue(), "");
  await click("历史");
  await loc("open").filter({hasText: "后打开"}).click();
  assert.equal(await loc("answer").last().textContent(), "切页期间的终态");
  assert.equal(await evaluate(() => mock.count("send")), 2);
  pass("旧 watch 隔离、409 保留草稿、读取运行中快照、幂等卸载只取消订阅、重入补齐终态");

  await load();
  await loc("input").fill("旧账号");
  await loc("input").dispatchEvent("keydown", {key: "Enter", isComposing: true});
  await loc("input").press("Shift+Enter");
  assert.equal(await evaluate(() => mock.count("send")), 0);
  await evaluate(() => mock.hold("send"));
  await loc("input").press("Enter");
  await wait(() => mock.waiting("send"));
  assert.ok(await loc("send").isDisabled());
  await evaluate(() => {
    SuiChat.unmount();
    mock.state.User = {ID: 2, Name: "小雨"};
    mock.threads.clear();
    mock.mount();
  });
  await loc("input").fill("新账号的草稿");
  await evaluate(() => mock.release("send"));
  await wait(() => mock.late === 1);
  assert.equal(await loc("input").inputValue(), "新账号的草稿");
  assert.equal(await loc("turn").count(), 0);
  assert.equal(await evaluate(() => mock.count("watch")), 0);
  assert.equal(await evaluate(() => mock.count("stop")), 0);
  await evaluate(() => mock.fail("send", 401, "登录已过期"));
  await click("发送");
  assert.equal(await page.locator("#chat > *").count(), 0);
  assert.deepEqual(await evaluate(() => mock.pages), []);
  assert.equal(await page.locator("#who").textContent(), "小林");
  pass("中文输入法、键盘换行及发送、跨账号迟到回执隔离、401 由模拟外壳处理");

  await load();
  await evaluate(() => {
    mock.rendered = 0;
    window.SuiText = {
      render(container, text) {
        mock.rendered++;
        const paragraph = document.createElement("p");
        paragraph.textContent = text;
        container.replaceChildren(paragraph);
      },
    };
  });
  await send("渲染测试");
  await pending();
  const literal = '<a href="/never">模型文字</a>';
  await publish(literal, "running");
  await pending();
  assert.equal(await evaluate(() => mock.rendered), 0);
  await publish(literal + "完成");
  assert.equal(await loc("answer").locator("p").textContent(), literal + "完成");
  assert.equal(await evaluate(() => mock.rendered), 1);
  await evaluate(() => { window.SuiText.render = () => { throw new Error("模拟渲染异常"); }; });
  await send("回退测试");
  await pending();
  await publish(literal);
  assert.equal(await loc("answer").locator("a").count(), 0);
  await layout("可选文本渲染与异常回退");
  pass("SuiText 测试替身仅处理终态、抛错回退纯文字");
  await finish();
}

async function narrow(browser) {
  const {evaluate, wait, loc, click, layout, send, pending, publish, finish} = await fixture(browser, 320, 667);
  await evaluate(() => {
    const Model = "chat-" + "m".repeat(90);
    mock.state.Profiles[0].Label = "连接".repeat(32);
    mock.state.Profiles[0].Selected = Model;
    mock.state.Profiles[0].Models.push(Model);
    mock.seed("wide", "x".repeat(200), {Model, Status: "running", Answer: "尚未完成"});
    mock.mount();
  });
  await layout("超长模型与连接名");
  await click("历史");
  await loc("open").waitFor();
  await layout("超长标题与生成标记");
  await loc("open").click();
  await pending();
  await layout("超长标题与模型");
  await publish("已完成。");
  await loc("input").fill("这是一条内存草稿");
  await click("新对话");
  assert.equal(await loc("input").inputValue(), "");
  await click("历史");
  await loc("open").click();
  await wait(() => document.querySelector(".sc-input").value === "这是一条内存草稿");
  await send("继续");
  await pending();
  await publish("继续完成。");
  assert.deepEqual(await evaluate(() => [localStorage.length, sessionStorage.length]), [0, 0]);
  pass("320 窄屏超长标题、模型和连接名、同次挂载草稿隔离、未写浏览器存储");
  await finish();
}

async function main() {
  if (output) fs.mkdirSync(output, {recursive: true});
  const browser = await chromium.launch({
    executablePath: process.env.CHROME_PATH || path.join(process.env.ProgramFiles, "Google/Chrome/Application/chrome.exe"),
    headless: true, args: ["--disable-background-networking"],
  });
  results.chrome = browser.version();
  try {
    await normal(browser, 390, 844);
    await normal(browser, 1440, 900);
    await narrow(browser);
    await isolation(browser);
    await historyFlow(browser);
    await recovery(browser);
    assert.deepEqual(results.errors, []);
    console.log("PASS", results.layouts.length, "项布局检查，页面错误 0");
    if (output) fs.writeFileSync(path.join(output, "browser.json"), JSON.stringify(results, null, 2) + "\n");
  } finally {
    await browser.close();
  }
}

main().catch(error => { console.error(error, results.errors); process.exitCode = 1; });
