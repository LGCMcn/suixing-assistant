# R01 开发接口约定

此文档约束并行开发。第 1 节已由起始版本实现。第 2 至 5 节定义本轮目标，实际完成度以集成测试为准。

## 1　已有账号与连接接口

所有业务接口均为同源 POST，路径前缀 `/api/`。请求携带 `Content-Type: application/json`、`X-Assistant: settings-v1`、与 PUBLIC_ORIGIN 完全相同的 Origin 以及浏览器自动管理的会话 Cookie。Host 保留非默认端口。空请求体发 `{}`。最大请求体 32768 字节，未知字段会被拒绝。成功为 HTTP 200 JSON，普通写入返回 `{"ok":true}`，失败为非 2xx 和 `{"error":"可显示的简短说明"}`。未经登录的 state 可用。登录过期的受保护操作返回 401。

| 路径 | 输入 | 返回 |
| --- | --- | --- |
| state | {} | Setup、Mode、User、Providers，以及登录后的 Profiles |
| setup / register / login | Name, Password, Code | 成功设置 Cookie。登录的 Code 为空字符串 |
| password | Old, New | 改密后原会话全部失效 |
| logout | {} | 当前设备退出 |
| admin/users | {} | 用户数组 |
| admin/policy | Mode | invite / closed / open |
| admin/invite | {} | Code、Expires，单次有效 |
| admin/revoke | {} | 撤销未使用邀请码 |
| admin/status | ID, Disabled | 对普通账号生效 |
| profiles/save | ID, Provider, Label, Endpoint, Protocol, Region, Models, AccessID, Secret | ID，新建时输入 ID 为空 |
| profiles/select | ID, Model | 修改当前用户同类型的默认项，云连接 Model 传空字符串 |
| profiles/delete | ID | 删除本人连接 |
| profiles/models | ID | Models、More。CanList 为真才开放 |

- User 为 null 或含 ID、Name、Admin、Disabled 的对象。用户 ID 是整数，连接、会话和轮次 ID 是字符串。
- Provider 元数据含 ID、Title、Kind、Endpoint、Protocol、Region。Kind 为 model 或 cloud。模型协议为 chat、responses、messages。云协议为 cvm、ecs。
- Profile 只含 ID、Provider、Label、Endpoint、Protocol、Region、Models、Default、Selected、CanList。Models 是字符串数组。Secret 和 AccessID 只写。编辑时留空保留旧值，换地址、协议或地域须重填。云凭据两项一起改。
- 模型连接的 AccessID、Region 传空字符串，云的 Models 传空数组。模型密钥和云凭据各自独立。服务商与可用状态取自 state，禁止根据 UI 名称推断。
- 设置页调用 profiles/select 持久化默认模型。当前对话选择可以只在本地生效，历史对话固定使用创建时的连接和模型。

## 2　网页组件边界 · 01 与 02

01 提供 `<section id="chat" hidden></section>` 和 `<button data-page="chat">对话</button>`，引入 /chat.css 并依次 defer 加载 /chat.js、/app.js。主菜单使用 chat、model、cloud、account、admin。登录后优先进入 chat。若组件未装载，显示说明并允许进入设置。01 的脚本用独立作用域。02 只操作传入根节点，样式以 #chat 为作用域。

02 提供唯一全局 `window.SuiChat = {mount, unmount}`。进入时 01 同步调用 `SuiChat.mount(root, ctx)`，组件内部自行处理异步异常。切换页面、退出、账号变更前调用幂等的 `SuiChat.unmount()`。取消浏览器订阅并清空 DOM，卸载不会停止服务端生成。避免旧请求回写新账号。登录期草稿只保存在内存。

| ctx 成员 | 约定 |
| --- | --- |
| state | 本次进入时的 state 快照 |
| api(path, body = {}, options = {}) | 返回已解码 JSON 的 Promise。path 形如 chat/list。options.signal 可选。非成功时抛出含 status 与 message 的 Error。受保护接口 401 由外壳处理登录跳转 |
| navigate(page) | 切页，例如 navigate('model')。每次重回 chat 前刷新 state |
| notify(message) | 展示纯文字短提示 |

## 3　对话接口 · 02、03、08、09

沿用第 1 节请求规范。ID、时间戳和状态格式在四个模块保持一致。所有时间为 Unix 秒，服务端依据登录身份隔离，所有资源操作都检查归属。跨用户查询与不存在统一 404。

| 路径 | 输入 | 返回 |
| --- | --- | --- |
| chat/list | {Cursor}，可省略 Cursor | {Threads, NextCursor}，按最近更新时间降序，每页至多 30 条，空串表示末页 |
| chat/read | {ID} | {Thread, Turns}，按时间升序，至多 50 轮，包含生成中的文本快照 |
| chat/send | {ID, ProfileID, Model, Text, RequestID} | {ThreadID, TurnID}，已持久化且接受后台执行。新对话 ID 为空字符串 |
| chat/watch | {ID, TurnID, Version} | {Turn}，Version 是当前轮次已知的数字版本，首次传 0。若无变化最多等待 8 秒后返回当前快照，终态立即返回 |
| chat/stop | {ID, TurnID} | {ok:true}，幂等。通过 watch/read 核实终态 |
| chat/delete | {ID} | {ok:true}，生成中返回 409，先停止再删除 |

```json
{
  "Thread": {
    "ID": "thread_example", "Title": "周末计划", "ProfileID": "profile_example",
    "Model": "example-model", "Updated": 1798588800, "ActiveTurnID": ""
  },
  "Turns": [
    {
      "ID": "turn_example", "Text": "安排周末", "Answer": "可以先确定时间。",
      "Status": "done", "Issue": "", "Version": 3, "Created": 1798588800
    }
  ]
}
```

- Thread 和 Turn 字段均必传，字符串缺省值为空串。Threads、Turns 无数据时使用 []。ActiveTurnID 无运行任务时为空。状态枚举为 running、done、stopped、failed、interrupted。Version 从 1 开始递增。watch 返回整个 Turn，客户端以新版本覆盖旧快照，禁止重复拼接。
- Text 非空，UTF-8 上限 8192 字节且完整请求须满足请求体上限。每轮回答上限 65536 字节。每个用户最多一轮正在生成，冲突或第 51 轮返回 409。历史上下文只选最近成功的完整轮次，最多 12 轮，按字节控制总量。失败、停止和重启中断保持可见。
- RequestID 由客户端为每次发送生成一个 UUID v4。相同用户重放同一 RequestID 和同一请求返回原来的两个 ID，内容不同返回 409。先检查幂等再检查占用。删除历史后仍防止短时间重放创建新任务。客户端断线时恢复快照，避免自动重新发起推理。
- ProfileID 和 Model 每次显式传入。仅允许当前用户已保存、可在线访问且 Models 内存在的模型。服务端复用 canList 的精确端点规则。绑定创建时的连接、端点、协议与模型，原连接删除、地址改变或模型移除时历史只读。更换模型开启新对话，不把原历史发到另一服务商。
- 离开手机、切页或关闭前端不终止后台任务。停止时取消上游请求，已经产生的费用可能保留。账号停用取消其生成。服务启动时修复遗留 running 为 interrupted，不自动重发。

## 4　模型调用边界 · 03、04、09

锁定 [types.go](../internal/modelapi/types.go) 提供的类型与 [stream.go](../internal/modelapi/stream.go) 提供的 Stream 函数签名。03 在 app 上提供 `generate modelapi.Generator`，默认使用 modelapi.Stream，单测可注入替代实现。流式调用复用 a.client 的 Transport 和拒绝跳转策略，复制客户端后独立设置流式时限，禁止直接修改共享客户端。09 可在测试服务启动前为 a.client 指定本地模拟 Transport。

03 负责认证、连接校验、解密、历史拼装、超时与存储。04 只接收已校验的 Target、按时间排序的 user/assistant 纯文本消息及回调。按协议组装请求并按顺序回调可见文字增量。不要输出内部推理、原始响应体、请求头或 API Key。错误映射到约定哨兵错误，保留上下文取消、超时和回调错误。禁止自动切模型、自动重发或跳转。

## 5　部署与模拟

06 在容器内固定 Go 监听 127.0.0.1:9000，Nginx 监听 127.0.0.1:8080，根路径整体代理，完整保留 Host 与 Origin。健康检查可以使用带正确 Host 的 GET / 和同源 POST /api/state，无须增加免认证的管理接口。隧道和应用共享网络命名空间，不发布业务端口。

07 的模拟器独立运行。不得接入真实云厂商或应用密钥库，不允许由普通聊天隐式触发。08 的原生客户端与网页复用同一契约和会话鉴权。09 的测试服务仅通过测试构建和本地回环使用。
