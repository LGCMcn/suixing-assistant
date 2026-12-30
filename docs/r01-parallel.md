# R01 并行模块接口

本文是 [R01 API](r01-api.md) 的补充。以下描述开发目标。基础分支的模型处理函数仅为可编译的占位实现。

## 网页组件

01 管理外壳与既有 HTML。保持原有表单、选择器和对话框 ID。静态脚本按 profiles.js、text.js、chat.js、tasks.js、app.js 顺序 defer 装载。样式先 style.css，再 chat.css 和 tasks.css。各组件通过独立作用域注册，卸载后清空敏感输入及异步任务。基线只有部分静态资源，隔离开发时允许使用只在测试目录加载的替身。

- 01 注入第 2 节 ctx，补充 `ctx.refresh()` 返回新 state 的 Promise 并更新外壳缓存，不自动重新挂载。每次切页先卸载旧组件。外壳处理 #picker 和 #editor 以外的表单。选择器 `[data-close]` 在设置模块内处理。
- 10 提供 `window.SuiProfiles.mount(kind, ctx)` 和幂等 `unmount()`。kind 为 model 或 cloud。10 仅操作 #profiles、#editor、#picker 的既有节点，01 控制 #profiles 的显隐与页面切换。
- 02 提供 SuiChat，使用本地模型选择器，缺少连接时跳转 model 页面。11 的 `window.SuiText.render(container, text)` 同步替换指定容器的内容。组件缺失时 02 直接赋 textContent，流式阶段可以暂用纯文字。
- 32 提供 `window.SuiTasks.mount(root, ctx)` 和幂等 `unmount()`，限定 #tasks 作用域。01 仅当该组件存在才展示 tasks 菜单，挂载到 section#tasks。所有情景为本地模拟，禁止出现真实购买控件。与对话使用同一导航。
- 30 生成 /manifest.webmanifest、/icons/icon-192.png、/icons/icon-512.png、/icons/apple-touch-icon.png。01 引入 manifest 和 apple-touch-icon。禁止缓存 API、凭据和聊天数据。

## Go 服务与协议

- 03 管理 main.go 和 chat*.go。保留原有 profile 与认证接口。第 4 节 generate 的签名必须兼容 modelapi.Generator。测试中的假生成器不得写进生产路径。
- 04 管理 internal/modelapi/stream.go 及传输辅助文件。调用 chatCodec、responsesCodec、messagesCodec。各构造函数签名见相应 Go 文件。04 负责请求上下文、接入调用方传入的 Client、HTTP、编码、SSE 分帧、读取限制、回调和非 2xx 统一映射。使用注入的假 codec 测试传输逻辑。
- 12、13、14 分别实现 chat、responses、messages。每次生成独立 codec。Path 必须是以 / 开头的相对路径，04 用去尾斜线的 Endpoint 拼接 Path。Headers 由适配器产生认证及版本头，04 统一写入 Content-Type 与 Accept。Body 是待编码的 Go 值。Decode 每次接收完整 SSE 事件的 event 名和合并过的 data，不含 data: 前缀，保留 [DONE] 标记。普通 JSON 只调用一次，stream 为 false。返回 text 表示本次新增可见文字，done 表示已收到协议终态。04 先处理错误，再回调文字，最后检查 done。异常、截断、无有效输出不当作成功。各模块的额外 Go 符号加所属协议前缀。
- 05 只测账号和管理员。15 只测 profiles。28 只测数据持久化、版本兼容和重启。顶层测试辅助函数分别用 acct、prof、persist 前缀。09 的测试服务限定在 e2e 构建标签下。

## Flutter

08 管理 mobile 工程、依赖、路由、网络和会话。22、23、24 分别提供下列三个文件和同名 Widget。为避免冲突，08 不提交三个页面的替身。单独验证时使用临时工程。三个页面只用 Flutter SDK 与 Dart 标准库，统一导入 `../bridge.dart`。08 在 mobile/lib/bridge.dart 实现以下合同，其他页面在临时工程内照抄合同即可测试。

```dart
typedef Json = Map<String, dynamic>;
typedef Rpc = Future<dynamic> Function(String path, Json body);
abstract interface class AppBridge {
  Json get state;
  Rpc get api;
  Future<Json> refresh();
  void navigate(String page);
  void notify(String message);
  String newRequestId();
}
```

| 模块 | 文件 | 导出 |
| --- | --- | --- |
| 22 | mobile/lib/screens/auth_screen.dart | AuthScreen({super.key, required this.bridge}) |
| 23 | mobile/lib/screens/settings_screen.dart | SettingsScreen({super.key, required this.bridge}) |
| 24 | mobile/lib/screens/chat_screen.dart | ChatScreen({super.key, required this.bridge}) |

各组件 bridge 类型为 AppBridge。页面名限定 auth、settings、chat。已有认证要求与第 1 节一致，api 的 path 省略 /api/，失败时抛出可显示的脱敏异常。refresh 更新 bridge.state 并返回。登录成功先 refresh 再 navigate。08 处理冷启动和 401，提供 UUID v4 和服务器地址输入。08 负责合并后运行完整 Flutter 验收。

## 部署和离线组件

06 的 compose.yaml 定义 app 服务，容器内 DATA_DIR=/var/lib/suixing/data、KEY_DIR=/var/lib/suixing/private、PORT=9000。16 的 deploy/compose.tunnel.yaml 作为第二个 Compose 文件，增加 edge，并将 app 的 network_mode 设为 service:edge。06 的基础版无宿主机业务端口映射，单独可做容器内验证。16 的覆盖文件在仓库根目录与基础文件组合使用。

07 是离线主模拟器。17、18、19、20、21、29、31 分别开发独立可测试的 Go 包，本轮不互相直接导入，不更改线上路由。各包在自己目录提供最小 Go 示例和输入输出说明。模拟值必须显式标记，金额使用整数分，时间为 Unix 秒，绝不调用云端。07 与 32 共有的演示场景编号为 success、cancel、preempt、lost-reply、over-budget、cleanup-failed。状态使用 planned、approved、starting、running、recovering、releasing、released、blocked、cleanup_failed。工作成功与资源已释放分开表达。
