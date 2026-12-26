# Amadeus System New

> 后续云端服务与更新参见 [https://cyberspirit.io](https://cyberspirit.io)

[English](README_EN.md) | 中文

基于 **Go + NSGo 混合模式（WebView 嵌去敏 Vue 前端 + NSGo 五端原生能力）** 重构的跨端 Amadeus 客户端，支持 **macOS、Windows、Linux、iOS 与 Android**。

EL PSY CONGROO~

## 项目结构

```text
.
├── cmd/
│   ├── amadeus-nsgo/    # NSGo 混合模式五端客户端（core.WebView + 系统能力桥 + 托盘/移动端宿主）
│   └── amadeus-cli/     # 本地语音/文本 CLI 客户端
├── core/                # 进程内 appserver（双模 Cloud Proxy ↔ Local BYOK）、MCP、提醒调度、Omni/Opus 会话核心
├── internal/platform/   # Android 嵌入式宿主（android-host）原生事件与调用桥
├── android-host/        # Android Kotlin 宿主（锁屏全屏来电、精确闹钟、16kHz PCM 后台录音保活、OEM 引导）
├── web/                 # 完整去敏的 Vue 3 + TypeScript + PixiJS 8 WebView 源码（含内嵌产物 web/dist 与 embed.go）
└── config.example.json  # Local BYOK 本地直连配置示例
```

## 快速开始

### 1. 前端开发与构建（`web/`）

`web/` 维护一套完整且已去敏的独立 Vue 3 WebView 源码（零 `@capacitor/*` / `@capgo/*` / Sentry / 外部 CDN 依赖），同时跟踪构建产物 `web/dist` 以便无 Node 环境直接构建 Go 二进制。

```bash
cd web
pnpm install
pnpm test        # Vitest 单元测试
pnpm typecheck   # vue-tsc 类型检查
pnpm build       # 构建至 web/dist（由 web/embed.go 内嵌）
```

如需热重载联调正在运行的 `amadeus-nsgo`（默认 `http://127.0.0.1:39200`）：

```bash
cd web
pnpm dev
```

### 2. NSGo 五端客户端运行与打包（`cmd/amadeus-nsgo`）

纯 Go 构建（`CGO_ENABLED=0`，无 C/libopus 编译依赖）：

```bash
cd cmd/amadeus-nsgo

# 本地开发运行
go tool nsgo dev

# 五端静态检查
go tool nsgo check -target macos_arm64,windows_x64,linux_x64,ios,android_arm64

# 五端打包构建
go tool nsgo build -target macos_arm64,windows_x64,linux_x64,ios,android_arm64

# 嵌入式 Android AAR（复制到 android-host/app/libs/Amadeus.aar）
go tool nsgo build -embed -target android_arm64
```

### 3. 双模后端（Cloud Proxy ↔ Local BYOK）

- **默认 `-mode auto`**：
  - 检测到有效本地 `config.json`（含 Qwen `apiKey`，见 `config.example.json`）→ **Local BYOK 模式**（直连 Qwen Realtime + 内置 MCP 提醒）。
  - 无本地配置 → **Cloud Proxy 模式**，由进程内 `core/appserver` 同源反代 `/xiaozhi/*` 与 `/xiaozhi/v1` 至云端（默认 `https://cyberspirit.io/xiaozhi` 与 `wss://realtime.cyberspirit.io/xiaozhi/v1`）。
- 构建期可通过 `-ldflags` 覆盖云端地址：
  ```bash
  go build -ldflags "-X github.com/ai-poet/amadeus-system-new/core/appserver.DefaultCloudManagerURL=https://your-api.example.com/xiaozhi -X github.com/ai-poet/amadeus-system-new/core/appserver.DefaultCloudWSURL=wss://your-ws.example.com/xiaozhi/v1" ./cmd/amadeus-nsgo
  ```

### 4. 常用启动参数与运行期说明

- `-mode <auto|cloud|local>`：后端路由模式（默认 `auto`）。
- `-config <path>`：本地 JSON 配置文件路径（桌面默认 `~/.amadeus/config.json`，移动端默认 `cx.DataDir()/config.json`）。
- `-listen <addr>`：本地 HTTP/WS 监听地址（默认 `127.0.0.1:39200`，端口冲突自动回退随机端口）。
- `-web <dir>`：使用外部前端目录覆盖内嵌的 `web/dist`。
- `-no-tray`：禁用桌面系统托盘。
- **Linux 运行期依赖**：GTK 4 + WebKitGTK 6.0（Debian/Ubuntu：`sudo apt install libgtk-4-1 libwebkitgtk-6.0-4`）。

### 5. 全量测试

```bash
go test -count=1 ./core/... ./internal/... ./cmd/...
go vet ./...
```

## 致谢

感谢 **命运石之门 0（Steins;Gate 0）** 以及所有开源项目与贡献者。
