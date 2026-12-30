# 随行助手桌面图标

在仓库根目录使用项目的 Go 工具链离线校验。两条命令只依赖标准库，不启动服务，不访问会话或 API。

```sh
go run -p 2 ./qa/install
go test -p 2 -count=1 ./qa/install
```

第一条命令检查清单名称、根路径、独立窗口、配色和图标声明，解码 4 张 PNG 并检查尺寸、不透明度、底色和安全圆。第二条还检验错误声明、格式、尺寸和透明像素是否会被拒绝。

## 重绘

只有更新 `web/mark.svg` 时才需要重绘。使用本地已有的 Node.js 和 sharp，在仓库根目录执行 `node qa/install/generate.cjs`，然后重新校验。已验证的 sharp 版本为 0.35.5。

普通图标和 Apple 图标沿用原图比例，以标志底色填满四角。自适应版在 512 px 画布四周各留 32 px 底色，描边和小圆均位于直径 80% 的安全圆内。

## 网页接入

网页外壳负责在 `<head>` 中引入清单和独立的 Apple 图标。

```html
<link rel="manifest" href="/manifest.webmanifest">
<link rel="apple-touch-icon" sizes="180x180" href="/icons/apple-touch-icon.png">
```

集成后另查同源 GET 的响应头。清单应返回 `application/manifest+json`，图标应返回 `image/png`。离线校验只检查文件和声明，无法确认服务端的扩展名映射。
