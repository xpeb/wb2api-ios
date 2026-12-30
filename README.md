# WB2API iOS（iOS 27）

[misakano7545/workbuddy2api-panel](https://github.com/misakano7545/workbuddy2api-panel) 的 iOS App：**网关内核直接编进 App**，启动即在手机本机 `127.0.0.1:7863` 运行，不需要额外服务器或电脑。

- 部署目标 iOS 27.0，Xcode 27 SDK 编译（`xcode-27` runner，云端 GitHub Actions 构建，不在本机编译）
- App 名称 `WB2API`，bundle id `com.xpeb.wb2api`

## 功能

- **内置网关**：Go 网关编成 iOS 静态库（`-buildmode=c-archive`），`WbStart` / `WbStop` / `WbStatus` 控制
- **面板**：WKWebView 打开 `/panel/`，自动注入 `api_key`（`localStorage['wb2api.key']`）
- **后台音频保活**：静音 WAV + `AVAudioSession(.playback)` + `UIBackgroundModes=audio`
- **数据**：全部在 App 沙盒 `Documents/WB2API/`：`config.json`、`auths/`、`data/`、`gateway.log`

## 使用

1. 打开 App，内置网关自动启动并显示面板（首次启动自动生成 `config.json` 与随机 `api_key`）。
2. 在面板「添加账号」完成 OAuth 登录，凭证落在 `Documents/WB2API/auths/`。
3. 把 `http://127.0.0.1:7863` 和 API Key 填到客户端；其他设备访问需在设置页开启「允许局域网访问（0.0.0.0:7863）」（iOS 会请求本地网络权限）。
4. 设置页（齿轮）可看网关状态、重启网关、改监听地址、改管理员密钥、开关后台保活。

## 维护

- **改管理员密钥**：设置页「管理员密钥」→「应用密钥到网关并保存」，走网关 `/panel/api/config` 写回 `config.json` 并热生效（不重启网关）；网关未运行时直接写沙盒里的 `config.json`。面板里直接改 key 也会在 App 回到前台时自动对齐。
- **局域网访问**：开启时会弹安全提醒（`:7863`、`[::]:7863` 等通配写法同样触发）；网关没开鉴权时自动补一把强随机 `api_key`。网关侧同样拒绝「非回环监听 + 空/样例 api_key」。
- **监听地址**：支持 `127.0.0.1:7863`、`0.0.0.0:7863`、`[::]:7863`，端口 1–65535，非法输入不保存。以 App 设置页为准（启动时传给网关并写回 `config.json`）。
- **自动更新**：沙盒内无法自替换可执行文件，App 启动时强制 `update.auto_enabled=false`。
- **版本**：CI 按上海时间生成日期版本（如 `2026.12.30.2310`）用 `-X main.appVersion` 注入网关，App 的 `MARKETING_VERSION` 取前三段（`2026.12.30`）。
- **保活恢复**：来电结束、耳机路由变化后自动恢复播放；前台 20 秒心跳会在启动失败后继续重试。

## 同步上游

网关快照在 `gateway/`（来源与 commit 见 `gateway/UPSTREAM.txt`），上游是 misakano7545 的分支（内嵌前端、无 npm 构建步骤）：

- 在仓库 Actions 手动运行 **sync-gateway** 工作流（可填上游分支/tag，默认 `main`）：同步后先做 CLI + c-archive 两种编译校验，通过才提交推送，并显式触发 **iOS Build** 出新 IPA，或
- 本地：`bash scripts/sync-gateway.sh main`（或 tag / commit SHA）。脚本会保留本地集成层文件（`ios_export.go`、`gateway_entry.go`），并用 `scripts/patch-main.py` 重新拆分 `main.go`。

本地对上游的改动（同步脚本自动维护）：

1. `cmd/server/main.go`：`main()` 拆成 `main()` + `runGateway(cfgPath)`；`log.Fatalf` 改走 `gatewayFatal`（静态库下 panic 成错误，不让 `os.Exit` 杀宿主 App）；`signal.NotifyContext` 改走 `gatewaySignalContext`（可被 `WbStop` 取消）。
2. `cmd/server/gateway_entry.go`：CLI 模式的 `gatewayFatal` / `gatewaySignalContext`（`!carchive`）。
3. `cmd/server/ios_export.go`：c-archive 入口，导出 `WbStart` / `WbStop` / `WbStatus` / `WbFree`。

## 构建

GitHub Actions（`xcode-27` runner）全程云端编译，产出未签名 IPA：

1. `GOOS=ios GOARCH=arm64 CGO_ENABLED=1 go build -tags carchive -buildmode=c-archive` → `WB2API/GoLib/libwb2api.a`（注入日期版本串）
2. `xcodegen generate` → `xcodebuild -destination 'generic/platform=iOS'`（注入 `MARKETING_VERSION`），打包为 `WB2API-unsigned.ipa`

## 说明

- 部署目标 iOS 27.0；`xcode-27` runner（Xcode 27.3 / iphoneos27.3 SDK）
- 未签名 IPA 需用 AltStore / SideStore / 全能签 等重签后安装
- 网关内核来自 [misakano7545/workbuddy2api-panel](https://github.com/misakano7545/workbuddy2api-panel)（MIT），精简快照在 `gateway/`
- 后台音频保活可能被 App Store 审核认为滥用后台模式；仅建议自签/侧载使用
