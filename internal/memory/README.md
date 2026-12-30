# 用户长期记忆

只保存用户明确提交的文本。包内没有会话读取、自动提取、模型调用、后台清理或 HTTP 路由。保存和引用是两个独立操作，保存一次不会自动把内容发给任何服务商。

## 接到服务端

使用 `personal.assistant/settings/internal/memory`。在 `openApp` 完成账号建表和主密钥校验后、开始服务前初始化一次。沿用已有的 SQLite 驱动、单连接池和 `PRAGMA foreign_keys=ON`。由应用关闭数据库。

```go
// 在 openApp 中，成功后由宿主持有 store。
store, err := memory.New(context.Background(), a.db, a.aead)
if err != nil {
    return nil, err
}
```

每次请求从已验证的登录会话取 `u.ID`，检查用户仍启用、当前用户有项目权限，再构造 `Scope`。不要接受客户端指定的 owner。项目用不含秘密的稳定 ID，缺省 `""` 只代表无项目范围。范围之间没有继承或回退。项目 ID 需为合法 UTF-8，最多 128 字节，不允许首尾空白和控制字符。

```go
// 模拟保存。只在用户按下保存并确认内容后执行。
scope := memory.Scope{Owner: u.ID, Project: "mock-project"}
id, err := store.Add(r.Context(), scope, memory.Input{Text: "模拟偏好：使用短句"})
check(err) // 将 id 返回给当前用户

// 模拟引用。仅在用户允许本次引用、且已为记忆留出预算时执行。
result, err := store.Retrieve(r.Context(), scope, memory.Query{
    Text: "短句", Limit: 3, MaxBytes: 512,
})
check(err) // result.Text 为“模拟偏好：使用短句”，result.IDs 仅含上面的 id
```

[可运行示例](example_test.go) 用内存库、模拟账号和一次性随机测试密钥演示上述流程。正式服务必须复用调用方管理的 AEAD。用户关闭记忆时跳过检索。向用户展示本次引用可使用 `result.IDs`。引用文本只作为用户数据，不授予工具权限，外发前另行确认。不要记录正文、查询、密钥或原始存储错误。

## 管理与检索

各方法前两个参数均为 `context.Context` 和 `Scope`。所有时间均为 Unix 秒。

| 方法与其余输入 | 成功结果及约定 |
| --- | --- |
| `Add(Input{Text, Expires})` | 返回随机字符串 ID。正文原样保留，需为非空白 UTF-8，最多 8192 字节。`Expires=0` 表示长期有效，其余须晚于当前时间。 |
| `Edit(id, Input)` | 同时替换正文和过期时间，沿用 ID、创建时间和停用状态。要保留有效期须传回原值。 |
| `List()` | 返回 `[]Entry`，含 ID、Text、Created、Updated、Expires、Disabled。按更新时间降序，同秒按后插入优先。管理页可见停用及过期记录。 |
| `SetDisabled(id, true)` | 立即停止引用。传 `false` 恢复启用，不延长有效期。 |
| `Delete(id)` | 从当前范围删除该行。重复删除、跨用户、跨项目均返回 `ErrNotFound`。 |
| `PurgeExpired()` | 显式删除当前范围到期的行并返回条数。到期当秒起，即使尚未清理也不再参与检索。 |
| `Retrieve(Query{Text, Limit, MaxBytes})` | 返回按引用顺序排列的 `IDs` 和已经拼好的 `Text`。无匹配时为 `[]` 和空串。 |

每个用户的每个范围最多 256 条，含停用和到期记录。达到上限返回 `ErrFull`，可由用户删除或清理过期项。包不自动淘汰旧记录。

- 查询文本最多 8192 字节，按空白分词、转小写、去重，最多 32 个词。以命中的不同子串数降序排列，同分沿用列表顺序。中文多关键词之间加空格。空查询按最近更新选取，非空查询无命中时不补无关内容。
- `Limit` 范围为 0–32 条，`MaxBytes` 为 0–16384 字节。任一为 0 返回空结果。预算包含正文中的换行和条间一个 LF。放不下就跳过整条，继续尝试更短的条目。不会截断 UTF-8。ID、外层提示和协议开销由调用方另计。
- 参数越界返回 `ErrInvalid`。建议宿主将其映射为 400，将 `ErrNotFound` 映射为 404、`ErrFull` 映射为 409。遇到 `ErrAuth` 停止使用该存储并检查原钥和备份。对外仅显示通用存储错误。

## 存储与复测

首次初始化在事务中创建 `memories`、`memory_meta` 及范围索引，依赖 `users(id)` 外键。开启外键时删除账号会级联删除其记录。主密钥由宿主在数据库外保管。库中只有密钥校验密文、正文密文和用于查询的元数据。账号、项目、记录 ID、时间、停用状态及密文长度可见。

正文使用调用方的标准 `cipher.AEAD`，关联数据绑定账号、项目、记录 ID、创建及更新时间、过期时间和停用状态。已验证 `cipher.NewGCMWithRandomNonce` 和 `cipher.NewGCM`。后者由包生成随机 nonce 并随密文保存。错钥在初始化时被拒绝，读取认证失败不返回部分正文。删除影响当前库中的行，既有备份及历史中已经复制的内容需由宿主单独管理。

在工程根目录离线执行，使用已缓存的 Go 依赖。

```sh
go test -p 2 ./internal/memory -count=1
go test -p 2 ./internal/memory -run '^ExampleNew$' -count=1 -v
```

测试仅使用模拟文本、最小 `users` 表、内存库与临时文件库。文件测试会关闭并重开 SQLite，验证原钥恢复、错钥拒绝和删除持久性。
