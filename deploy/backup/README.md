# 随行助手 R01 离线备份与 NAS 迁移

`backupcheck` 只校验停服后复制出的 `assistant.sqlite` 和同一实例的原始 `master.key`。它不会启动服务、生成密钥、修复数据库、复制文件或切换挂载。**先停写，再取副本。即使工具返回成功，也不能证明复制时服务已经停止。**

## 运行校验

在项目根目录用与 `go.mod` 匹配的 Go 工具链构建。依赖已缓存时可全程离线。

```sh
GOPROXY=off GOTOOLCHAIN=local go test -p 2 ./cmd/backupcheck
GOPROXY=off GOTOOLCHAIN=local CGO_ENABLED=0 go build -p 2 -o ./bin/backupcheck ./cmd/backupcheck
```

把与 NAS 系统及 CPU 匹配的可执行文件放到受控工具目录。下文在该目录运行命令。`COPY_DATA`、`COPY_KEYS` 分别指向按第 1 节准备的两份副本所在目录。

```sh
./backupcheck --offline --data-dir "$COPY_DATA" --key-dir "$COPY_KEYS"
```

`--offline` 表示操作员已确认两个目录是独立、静止的本地副本。两个目录均须显式给出。只传目录，切勿把密钥内容放入命令行。程序不会从环境变量补全输入。它拒绝指向当前环境 `DATA_DIR`、`KEY_DIR`、服务默认目录或容器标准目录的路径。使用真实目录和独立的普通文件，避开符号链接、硬链接和 UNC 路径。

| 退出码 | 操作 |
| --- | --- |
| 0 | 校验命令通过，可继续隔离试恢复。单独运行 `--help` 仅显示用法 |
| 1 | 停止迁移。按提示核对副本、密钥批次、文件权限、残留日志及服务版本，必要时重新取备份 |
| 2 | 参数不完整或无效，按用法重试 |

校验包括文件头、页数与实际长度、SQLite `integrity_check`、外键、六张基线表 `config`、`users`、`sessions`、`invites`、`profiles`、`choices` 及必需字段、账号标志和注册策略。原始密钥须为 32 字节。程序按服务的 AES-GCM 随机 nonce 格式认证唯一一行 `config.id=1` 的 `proof`，核对 `settings-v1` 标记。只输出固定结论，不输出路径、校验值、记录或底层错误。

程序通过只读句柄检查数据库，校验前后复查日志、文件身份、大小和修改时间。它不校验备份日期、额外业务表的完整业务规则、每条连接的解密结果或整份备份的来源真实性。无日志的在线库也可能看起来正常，不能用此命令判断服务是否在运行。

## 1. 停服并复制

1. 记录实例版本、Compose 文件组合、实际挂载源、服务 UID/GID、权限和恢复时间点。先关闭外部入口，等待请求和后台写入结束，暂停自动重启、同步及定时写入。保留旧配置和原目录。
2. 在原 Compose 项目目录用启动时的同一组合停服。基础部署用 `docker compose stop app`。使用隧道时用 `docker compose -f compose.yaml -f deploy/compose.tunnel.yaml stop app edge`。用同一组合的 `ps -a` 确认已停止，再确认没有其他进程或容器挂载该库写入。独立安装在 NAS 服务管理器中停止进程并核对状态。
3. 找到宿主机上对应容器 `/var/lib/suixing/data` 和 `/var/lib/suixing/private` 的原目录。只要有 `assistant.sqlite-wal`、`-shm` 或 `-journal`，即使为空也先停止操作。保留整组文件，请维护人员用匹配版本在隔离克隆上处理后再干净停服。**不要删除日志、强行改文件头或只拿走主库。** 本工具也拒绝没有旁文件的 WAL 模式主库。
4. 将 `SRC_DATA`、`SRC_KEYS` 指向上述源目录。为同一批次指定两个全新绝对路径 `COPY_DATA`、`COPY_KEYS`，父目录分别位于受限的备份介质和密钥保管区。两者不得嵌套或位于源目录内。以下示例由管理员在本地核对后逐步执行，任一步失败就停下，重试时换新目录。

```sh
(
  set -eu
  umask 077
  : "${SRC_DATA:?}" "${SRC_KEYS:?}" "${COPY_DATA:?}" "${COPY_KEYS:?}"
  db="$SRC_DATA/assistant.sqlite"
  key="$SRC_KEYS/master.key"
  test -f "$db" && test ! -L "$db" || exit 1
  test -f "$key" && test ! -L "$key" || exit 1
  for suffix in -wal -shm -journal; do
    test ! -e "$db$suffix" && test ! -L "$db$suffix" || exit 1
  done
  mkdir -m 700 "$COPY_DATA" "$COPY_KEYS"
  cp "$db" "$COPY_DATA/assistant.sqlite"
  cp "$key" "$COPY_KEYS/master.key"
  chmod 600 "$COPY_DATA/assistant.sqlite" "$COPY_KEYS/master.key"
  cmp -s "$db" "$COPY_DATA/assistant.sqlite"
  cmp -s "$key" "$COPY_KEYS/master.key"
  for suffix in -wal -shm -journal; do
    test ! -e "$db$suffix" && test ! -L "$db$suffix" || exit 1
  done
  ./backupcheck --offline --data-dir "$COPY_DATA" --key-dir "$COPY_KEYS"
)
```

只复制这两个文件，不带初始化码、日志、环境文件或隧道凭据。数据库含个人数据，需要加密保管。将密钥放入另一份独立加密且单独授权的保管区，分别记录相同的非敏感批次号、版本和日期。只在受控校验期间同时挂载两份副本，随后卸载。密钥遗失时停止恢复，找回原件，切勿新建密钥替换。常规备份通过后可启动原服务。计划立即迁移时保持原服务停写，防止两边产生不同的新数据。

## 2. 在全新目录演练恢复

1. 先在隔离环境核实批次和版本。保持外部入口、真实模型和云任务关闭。归档和旧目录均不挂给待启动的实例。将 `RESTORE_DATA`、`RESTORE_KEYS` 设为两个尚不存在的独立绝对路径，父目录须已存在。
2. 用以下步骤将已通过的同批次文件复制到新位置，并在首次启动前复检。使用副本目录参数，暂不切换服务环境。

```sh
(
  set -eu
  umask 077
  : "${COPY_DATA:?}" "${COPY_KEYS:?}" "${RESTORE_DATA:?}" "${RESTORE_KEYS:?}"
  ./backupcheck --offline --data-dir "$COPY_DATA" --key-dir "$COPY_KEYS"
  mkdir -m 700 "$RESTORE_DATA" "$RESTORE_KEYS"
  cp "$COPY_DATA/assistant.sqlite" "$RESTORE_DATA/assistant.sqlite"
  cp "$COPY_KEYS/master.key" "$RESTORE_KEYS/master.key"
  chmod 600 "$RESTORE_DATA/assistant.sqlite" "$RESTORE_KEYS/master.key"
  cmp -s "$COPY_DATA/assistant.sqlite" "$RESTORE_DATA/assistant.sqlite"
  cmp -s "$COPY_KEYS/master.key" "$RESTORE_KEYS/master.key"
  ./backupcheck --offline --data-dir "$RESTORE_DATA" --key-dir "$RESTORE_KEYS"
)
```

3. 仅对新目录和新文件设置服务 UID/GID 及 NAS ACL，目录权限建议 `0700`，文件 `0600`。以服务身份复核可读性及数据目录写权限。将两个新路径分别挂到 `app` 的数据和密钥目录。独立安装则成对切换 `DATA_DIR` 和 `KEY_DIR`。先使用相同版本，仅在隔离环境启动单个实例。Compose 挂载变更后需按新配置重建容器，不能只重启旧容器。
4. 从本地核对服务状态，使用原账号登录，检查管理员权限、连接列表、默认选择和已有历史。原本已初始化的实例若又要求初始化，立刻停服检查挂载。不要重新注册或触发模型调用。确认旧会话和邀请的处理方式，旧快照可能使当时有效的授权重新生效。验收成功后才切换入口并恢复写入。

## 3. 回退

验收失败时保持入口关闭，停掉新实例，保留失败目录用于隔离排查。恢复旧版程序和两处原挂载，确认只有旧实例在运行，重新登录核对后再开放入口。不要将试恢复的库或密钥覆盖回原位置。若切换后已有新写入，先停写并另存该批次，确认需要保留的变更和可接受的数据损失后再决定回退。旧目录不可用时，用另一批已通过的成对备份再次恢复到全新位置。
