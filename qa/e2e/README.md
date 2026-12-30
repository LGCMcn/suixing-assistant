# R01-09 桌面与手机网页联调

在合并后的 Go 工程根目录执行一条命令。用 PowerShell 7 启动独立进程，无需登录或手填任何凭据。

```powershell
pwsh -NoProfile -File .\qa\e2e\run.ps1 -Suite Full
```

Full 仅在服务、正式协议适配器、对话路由、桌面和手机网页全部通过时返回 0。它不加载 `probe.js`。缺少依赖会返回非零，测试不会跳过或退回替身。接入点为 [接口约定](../../docs/r01-api.md) 和 [并行约定](../../docs/r01-parallel.md) 中的现有接口，无生产代码或共享契约变更。

## 离线环境和隔离

- 本机需要 Go 1.26.3 或兼容版本及已缓存的 go.mod 依赖、Node、可由 `require('playwright')` 加载的 Playwright 和 Chrome。启动器优先使用本机 `SuiXingBuild` 工具目录，也可走 PATH。可预设 `NODE_PATH`、`CHROME_PATH`。脚本不下载依赖，禁止 Go 代理和自动切换工具链，使用只读模块模式、`-p 2`、`-count=1`。
- 默认写入工程内忽略的 `tmp\r01-09`。`-Scratch` 接受相对工程根目录的路径或独立目录绝对路径。09 工作树运行时按下表指定专用目录。Go 构建缓存、临时文件和每次独立的截图目录均放在这里。截图目录名由命令输出，旧截图不表示本次通过。
- 每组服务只监听 `127.0.0.1` 的临时端口，使用新建的 `DATA_DIR`、`KEY_DIR`、`PUBLIC_ORIGIN` 和精确测试白名单。真实 `openApp` 与 `handler` 执行同源校验、邀请注册、登录和隔离。初始化码由 Go 从本轮新建的文件读取，只通过同源 POST 完成初始化，并验证文件已删除。模拟账号和连接所需的随机值通过标准输入给 Node。不要开启浏览器跟踪、录屏、HTTP 请求日志或打印异常对象。
- 服务端 `a.client.Transport` 仅在内存处理三种 `.invalid` 假模型的固定方法和地址，校验鉴权头、请求格式、模型与上下文。Go 默认 HTTP 传输被阻断，测试客户端只可拨本次回环地址。浏览器使用独立临时配置，拦截异源请求、WebSocket 和 Service Worker，外部代理也指向回环。没有真实供应商、云资源或设备调用。
- 退出时关闭测试服务、数据库和浏览器，并回收临时数据和密钥目录。截图只在配置完成或恢复历史后拍摄，会遮挡可见输入框。只保留经人工检查的证据，不提交运行产物。

## 分层运行

从 R01 的 09 工作树根目录运行。每条命令独立返回退出码。

```powershell
pwsh -NoProfile -File .\qa\e2e\run.ps1 -Scratch ..\..\临时\09 -Suite Check
pwsh -NoProfile -File .\qa\e2e\run.ps1 -Scratch ..\..\临时\09 -Suite Baseline
pwsh -NoProfile -File .\qa\e2e\run.ps1 -Scratch ..\..\临时\09 -Suite Full
```

| 测试 | 套件 | 验证内容 |
| --- | --- | --- |
| 常规检查 | Check | 两份 Node 脚本语法、常规 Go 测试、常规和 e2e 标签的 vet、带标签仅编译 |
| TestE2EService | Baseline、Full | 初始化、邀请注册、三种协议各自的配置、读取模型、留空保留密钥、选用并重登、跨账号 404、退出后 401 |
| TestE2ETransport | Baseline、Full | 假模型拒绝非预期地址、分段 SSE、协议终止标记、暂停放行与上下文取消。只验证测试设施 |
| TestE2EProbe | Baseline | Playwright 用 `probe.js` 替换 `/app.js`，操作基线 HTML 与 CSS，走真实账号和连接 API。截图明确标注替身，无法证明正式 UI 或聊天已接通 |
| TestE2EProtocols | Full | 独立调用正式 `modelapi.Stream` 验证 chat、responses、messages 的请求及可见文本，即使缺少 03 也会执行 |
| TestE2EChat | Full | 三种协议各自经过实际 HTTP 路由，检查首轮、相同请求重放、历史与身份隔离、生成中删除 409、幂等停止和上游取消、另一客户端恢复、上下文剔除停止轮、退出及删除 |
| TestE2EWeb | Full | 桌面 1366×900 和触屏手机视口 390×844 都通过正式 UI 配置 chat 连接、读取并选用模型、发送、重载历史、停止、离线关页及重连、退出换号。手机尺寸属于浏览器模拟，原生 Flutter 和真机另验 |

停止与离线都先等首段文本。停止必须使上游上下文取消且保留已显示片段。离线时浏览器须确认同源资源无法读取，再关页并通知 Go 放行尾段。恢复时校验原轮次、完整答案和推理次数，拒绝重复拼接或重发。异常时只输出测试名称、固定步骤或 HTTP 状态，不打印请求、响应、Cookie 和凭据。

## 定位 Full 失败

- `ErrUnavailable` 先核对 04 及 12–14 的 Stream、请求路径和 SSE 解码。`chat/send` 返回 404 时核对 03 的路由。协议测试和 HTTP 测试独立报告。
- `launch` 核对 Node、Playwright、Chrome 和临时目录权限。`assets` 核对 01、02、10 的脚本引入、`SuiChat.mount`、`SuiProfiles.mount` 和聊天导航。基线没有这些组件。
- `configure`、`discover`、`select` 复用约定的表单 ID。`send`、`history`、`stop`、`offline`、`restore` 依赖 `#chat` 内可见的输入框、带可访问名称的发送和停止按钮、历史标题或自动恢复。合并后若控件呈现方式有变化，在 `browser.cjs` 校准定位器，保留接口、终态和调用次数断言。
- `logout`、`isolation` 核对清理与账号切换。`screenshot` 核对页面横向溢出、弹窗与可见敏感值。只看截图不能判定整组成功。
