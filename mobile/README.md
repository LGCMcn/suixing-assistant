# 随行助手 · Android / iOS

客户端通过同一台随行助手服务处理账号、连接设置和对话。请先确认服务端的 `PUBLIC_ORIGIN`。在首次连接页只填源地址，例如 `https://nas.example.org:8443`。不要填写路径、登录信息、查询串或片段。域名使用小写 ASCII，默认端口省略。服务端必须使用相同写法。证书需要设备信任。

## 工程装配

在仓库根目录的 `mobile/` 下运行 Flutter。使用包含 Dart 3.8 或更高 3.x 的 Flutter 稳定版和本工程锁文件。按平台配置 Android SDK 与 JDK，或在 macOS 上配置 Xcode 和签名团队。标识符 `org.suixing.assistant` 供本地开发，分发前由维护者确认唯一标识和签名。

工程已包含注册、登录、账号管理、模型与双云设置、对话、资料库和云任务页面。客户端通过右上角的更多菜单切换功能。

```sh
flutter pub get
flutter analyze --no-pub
flutter test --no-pub
flutter build bundle --debug --no-pub
flutter devices
flutter run --debug -d <设备ID>
```

- Android 开发机执行 `flutter build apk --debug --no-pub`，可用 `adb install -r build/app/outputs/flutter-apk/app-debug.apk` 安装到授权测试设备。USB 调试可用 `adb reverse tcp:19830 tcp:19830` 映射本机回环服务，填写 `http://127.0.0.1:19830`。测试结束执行 `adb reverse --remove tcp:19830`。端口跟随实际服务配置。
- iOS 在 Mac 上执行 `flutter build ios --debug --simulator --no-pub`，再用 `flutter run -d <模拟器ID>` 安装运行。设备安装需在 Xcode 的 Runner 工程选择开发团队，确认 Keychain 权限，用可信 HTTPS 地址连接。真机的回环地址指向真机自身。
- 首次拉取依赖需要包源。缓存完整时可以用 `flutter pub get --offline`。测试仅用进程内存储和本机回环临时端口。在 22–24 尚未接入时，`flutter test --no-pub test/core` 可独立验证网络、会话和地址表单。仓库根目录可执行 `python qa/mobile/check_platforms.py` 做静态平台检查。

## 连接与会话

首次启动先输入地址。冷启动读取系统安全存储并向该源重新请求 `state`，成功后根据服务端身份进入登录或对话。连接失败可重试或更换地址。登录后从顶部打开设置或退出账号。更换服务前先退出，再在登录页选择“更换服务器”。离开聊天页不会发送停止指令。

- 正式包仅允许 HTTPS。调试包额外允许主机恰为 `127.0.0.1` 的 HTTP 源。所有 API 请求按 [R01 API](../docs/r01-api.md) 发同源 POST，禁用重定向和自动业务重试。请求体最多 32,768 字节，响应解码前最多 24 MiB。普通请求超时 25 秒，退出 5 秒。
- 仅保存一个源、该源的会话标识和失效时间。Android 使用系统密钥库保护的加密存储并禁用备份，iOS 使用仅本机解锁时可用的钥匙串条目。不会落盘保存密码、初始化码、模型与云凭据或会话内容。切换源即丢弃旧会话，包括只更换端口。退出时同时清除本机登录状态并请求服务端撤销。若撤销未获确认，服务端的旧会话仍可能有效至过期。
- 页面通过 `AppBridge.api` 传入省略 `/api/` 的路径和 JSON 对象。失败时可显示 `ApiException.message`，HTTP 错误可读 `status`。登录、注册、初始化成功后先 `await bridge.refresh()`，再 `bridge.navigate('chat')`。受保护接口返回 401、改密成功或服务端状态变为匿名时，外壳清除账号数据并回到登录页。每次发送用 `bridge.newRequestId()` 生成 UUID v4，重试同一轮由页面复用原值。切页后旧页面不能使用新页面的会话。

## 资料与云任务

在资料库打开记忆或文本文件，点「带入对话草稿」。新草稿会先显示在输入框中。请核对模型、连接和待发送文本。过长的内容需要分段。

管理员可在已完成的回答中选择带有 sh、bash 或 shell 标记的完整代码块，带到「云任务」审核。每段最多 4096 个 UTF-8 字节。审核页不会自动执行。确认连接、命令、实例和预算后再决定是否付费。任务详情中的「带回对话分析」可以在新会话中准备分析草稿，长输出会标注截断。草稿仅在当前账号的内存中传递，切页前请处理尚未发送的内容。

## 设备复测

用专用测试服务和虚构输入，依次验证首次连接、注册或登录、设置与对话切换、杀进程后恢复、服务端撤销后回登录页、断网退出再重启。分别检查存储不可用时的提示和更换端口后的匿名状态。静态检查和回环测试无法验证真实设备的密钥库、系统证书、签名或安装行为。
