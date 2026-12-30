# R01-25 手机适配与无障碍检查

在仓库根目录运行独立的 Node 命令。脚本只使用 Playwright 和 Node 内置模块，不启动业务服务，不要求账号。每个视口的访客和模拟登录状态各用一个全新浏览器上下文。

## 离线复现

本机验收环境为 Node 24.22.3、Playwright 1.62.1 和 Chrome 159。Windows 默认使用已安装的 Chrome，其他平台默认使用 Playwright 的 Chromium。可用 `CHROME_PATH` 指向兼容的浏览器。手机安全区依赖 Chromium 的 `Emulation.setSafeAreaInsetsOverride`，缺少该能力会在报告中按失败记录。

在 25 号工作树中用 PowerShell 指定现有依赖和专用临时区，设置仅对当前进程生效。其他工作树复测时把第一行换成其自有临时目录。

```powershell
$path25 = (Resolve-Path '../../临时/25').Path
$env:TEMP = $env:TMP = $env:TMPDIR = $path25
$env:DATA_DIR = Join-Path $path25 'data'
$env:KEY_DIR = Join-Path $path25 'private'
$env:NODE_PATH = Join-Path $env:USERPROFILE '.cache\codex-runtimes\codex-primary-runtime\dependencies\node\node_modules'
Get-ChildItem qa/accessibility -Filter '*.cjs' | ForEach-Object { node --check $_.FullName; if ($LASTEXITCODE) { throw $_.Name } }
node qa/accessibility/check.cjs --out ../../临时/25/baseline
node --test qa/accessibility/check.test.cjs
```

默认 `static-fixture` 模式直接在内存中提供仓库的 `web/index.html`、样式和图标，跳过业务脚本。先检查原始页面的视口、语言、样式、控件挂载点和横向宽度，再由 `fixtures.cjs` 展示登录表单、模型连接列表和两个原生对话框。样例复用实际 HTML 和 CSS，列表、文案、打开和关闭动作由夹具提供。

独立回归测试会在临时目录写入两组结果，使用 `127.0.0.1` 的系统分配端口，结束时关闭本次启动的站点。用正常页验证回环加载与截图尺寸，用故障页验证溢出、裁切、触控目标过小、安全区、遮挡、焦点和请求拦截。故障子进程须返回 1 并命中指定规则，外层测试才通过。

## main 接入

合入网页外壳 01、连接组件 10 以及对话组件 02 后，在专用测试服务上使用与 `PUBLIC_ORIGIN` 一致的实际端口。以下示例假设已按上节设置依赖与当前工作树的临时目录。

```powershell
node qa/accessibility/check.cjs --url http://127.0.0.1:9000/ --out "$env:TEMP/r01-25-integrated"
```

- `loopback-mock` 模式运行该站点的实际网页脚本。仅接受 HTTP(S) 的 `127.0.0.1`、`localhost` 或 `[::1]` 根地址，`localhost` 固定为 IPv4。拒绝凭据、路径、查询、片段和重定向。仅使用专用离线测试站点。
- 仅从回环地址 GET `source.cjs` 明列的静态资源，保留页面 CSP。浏览器请求由 Playwright 拦截，不转发查询参数、Cookie 或业务请求。按 `docs/r01-api.md` 在内存响应 `POST /api/state` 和 `POST /api/chat/list`。其余请求和 WebSocket 被阻断并计失败。
- 访客检查登录页。模拟用户进入后，如首屏显示 `#chat` 则增加一轮布局检查，再用键盘进入 `[data-page="model"]`，检查 `#profiles`、`#editor` 和 `#picker`。外壳或组件缺失会留下失败记录，不自动切回静态夹具。
- 没有提交表单、读取真实账号、发起推理或访问云端。服务端认证与实际数据流需由集成测试另验。

## 读报告

每次指定独立的 `--out` 目录，重复使用同一路径会覆盖同名文件。退出码 0 表示无失败，1 表示有检查失败，2 表示参数、依赖、浏览器启动或写入异常。先看 `report.json` 的 `mode` 和 `summary`，再按 `views[].width → scenes[].id → checks[]` 筛选 `fail` 或 `warn`。每条带规则名和可定位的 CSS 选择器，几何检查提供 CSS 像素或遮挡源。滚动后的坐标对应测量时刻。截图是进入场景时的视口，长编辑框在保存按钮获得焦点时补拍底部。

| 检查 | 判定 |
| --- | --- |
| 视口与溢出 | 320×568、390×844、430×932、768×1024、1440×900。前四档启用触控与移动视口。页面与对话框允许 1 像素取整差，检查控件左右边界和缩放限制。 |
| 长连接名与中文 | 连续英文段和连续中文各 64 字符。逐行测量文本片段和裁切祖先，缺样、越界或三档手机未换行均失败。 |
| 焦点与键盘 | Tab 和 Shift+Tab 往返用户名与密码。用 Enter 和空格分别打开编辑框与选择器，检查焦点指示、反向首尾、整个 Tab 循环、Escape 关闭与焦点归还。允许 Chromium 在边界分别短暂停留一次于浏览器和可滚动对话框本身。 |
| 遮挡与安全区 | 实测 `env(safe-area-inset-*)`。移动端模拟上 24、右 8、下 20、左 8，桌面全零。逐个滚动到控件并用 `elementFromPoint` 命中中心。中心受阻或越过安全区计失败，仅边缘侵入记 `safe-edge` 提醒。 |
| 名称与触控 | 检查标签、文本及 ARIA 名称来源。短边不足 24 像素计失败，前四档不足 44 且达到 24 时记 `touch-44` 提醒。这是本脚本的筛查阈值。 |

JSON 不记录页面正文、动态标识、输入值、服务地址、原始异常或本地路径。PNG 在截取时遮挡表单、身份和提示等区域。静态截图保留虚构连接名以便核对换行，回环截图另隐藏文字和图像内容以保留布局轮廓。截图用的临时遮挡在键盘检查前撤销。

这些检查只覆盖 Chromium 的指定场景。焦点指示按可见轮廓或阴影判断，名称检查采用 DOM 启发式规则。无法据此确认读屏顺序、语音反馈、软键盘、真实刘海屏、系统字体缩放、其他浏览器或完整无障碍规范符合性。
