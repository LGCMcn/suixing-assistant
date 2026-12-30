# 随行助手离线打包

在 Windows PowerShell 5.1 中，从已提交的仓库根目录执行。需要 Git、符合 `go.mod` 的本机 Go 和已缓存的依赖。本项目优先使用 `%LOCALAPPDATA%\SuiXingBuild` 下的工具链和模块缓存，也可使用 PATH 上的 Go 和现有模块缓存。打包不联网、不签名、不推送、不创建 Release。

## main 合入后复跑

先确认 `git rev-parse HEAD` 指向预期集成提交。以下命令在仓库根目录运行，产物写入 Git 已忽略的 `artifacts` 下的新目录。示例版本可按需替换。

```powershell
$area = Join-Path (Get-Location).Path 'artifacts'
$version = 'v0.1.0-r01.27'
$dest = Join-Path $area ('main-' + [guid]::NewGuid().ToString('N'))
powershell.exe -NoProfile -NonInteractive -File .\qa\release\test.ps1 -Version $version -OutputDir $dest
if ($LASTEXITCODE -ne 0) { throw '离线验收未通过' }
Get-Content -LiteralPath "$dest\SHA256SUMS"
```

验收脚本会实际打包一次。它要求 Windows ARM64 本机，检查失败退出码、清单、每个 ZIP 的精确成员、解包前后的 SHA-256、ELF64 / PE32+ 头、Go 构建信息和常见本地路径。它从 ZIP 启动 Windows 版，用独立的 `DATA_DIR`、`KEY_DIR` 和空闲回环端口检查首页与 `POST /api/state`，核对缺少同源请求头时返回 403、无效端口时退出 1。结束时只停止自己启动的进程，移除本次产生的临时密钥、初始化文件和数据库。两份 Linux 程序只做静态校验。

只打包时，在上面的 `$area` 和 `$version` 设置后执行以下命令。每次使用新目录。

```powershell
$dest = Join-Path $area ('pack-' + [guid]::NewGuid().ToString('N'))
powershell.exe -NoProfile -NonInteractive -File .\scripts\release\build.ps1 -Version $version -OutputDir $dest
if ($LASTEXITCODE -ne 0) { throw '打包失败' }
```

## 输出与校验

| 目标 | ZIP 内程序 | 预期格式 |
| --- | --- | --- |
| linux-amd64 | `assistant` | ELF64，x86-64 |
| linux-arm64 | `assistant` | ELF64，AArch64 |
| windows-arm64 | `assistant.exe` | PE32+，ARM64 |

- 每个 `suixing-<版本>-<目标>.zip` 只含程序、`LICENSE` 和 `build.json`。Linux 解包工具若未保留执行位，可执行 `chmod 0755 ./assistant`。
- `manifest.json` 列出版本、完整 Git 提交号、系统、架构、格式、Go 版本、Build ID，以及程序和压缩包各自的字节数与 SHA-256。`SHA256SUMS` 以相对文件名列出三个 ZIP 与清单的哈希。在有 GNU 工具的环境中可在产物目录运行 `sha256sum -c SHA256SUMS`。哈希用于检查一致性，不能认证来源。
- 解包后在对应目录执行 `go tool buildid ./assistant` 和 `go version -m -json ./assistant`，Windows 文件名加 `.exe`。前者应为 `suixing/<版本>/<完整提交号>/<系统>/<架构>`，后者用于复核 Go 工具链、目标平台、禁用 CGO 和去路径标记。Go 主模块版本可显示 `(devel)`。服务没有版本命令，传入 `--version` 也可能启动服务。

## 边界与失败处理

- 参数必须显式提供。`-Version` 支持 `v主.次.修订` 和可选的 `-预发布标记`，最长 48 个字符。`-OutputDir` 仅接受上述 27 临时区的单层新目录，使用反斜杠绝对路径。目录名以英文字母或数字开头，允许字母、数字、点、下划线、短横线，最多 63 个字符，不可以点结尾。拒绝保留名称、已有路径、路径穿越及临时区祖先的重解析点。
- `build.ps1` 成功退出 0，参数或目录校验失败退出 2，源码、工具链、构建或打包异常退出 1。先在同一临时区的独立 `work-*` 目录完成构建，再移动整个成品目录，避免覆盖已有文件。工作副本、构建缓存 `go-cache` 和验收临时文件均留在 27 临时区，不随包分发。验收失败退出 1，即使已产生完整包也须先排查失败项。
- 脚本固定读取启动时的 Git HEAD。工作区的未提交内容不参与构建。仅从该提交导出主包和 `internal/` 中的 Go 源码（排除测试文件与 testdata）、模块文件、许可及已审查的网页资源。合入新增网页文件时，先对照 `build.ps1` 中的 `$assets` 逐项确认。未列入的已跟踪网页文件、非常规源文件和 `go.mod` 的 replace 指令会阻止打包。
- 使用 `go build -p 2 -mod=readonly -pgo=off -trimpath -buildvcs=false`，固定 `CGO_ENABLED=0`，不启用 e2e 标签。版本写入链接器的 Build ID，不改应用入口和共享接口。请在提交前审查允许嵌入的源码和资源内容，路径检查仅覆盖本机已知目录，无法识别任意硬编码的敏感文本。
