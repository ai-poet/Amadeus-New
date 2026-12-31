# Amadeus System New

> 云端服务与后续更新：[https://cyberspirit.io](https://cyberspirit.io)

[English](README_EN.md) | 中文

灵感来自《命运石之门 0》的跨端 AI 伴侣客户端，一份代码同时支持 **macOS、Windows、Linux、iOS 和 Android**。EL PSY CONGROO~

## 主要功能

- **动态立绘与对话**：内置牧濑红莉栖动态立绘，会根据对话内容做出眨眼、口型和表情变化，支持切换场景与换装；既可以在主舞台聊天，也能切换到类似 RINE 的消息记录界面发送文字和图片。
- **实时语音与视频通话**：支持低延迟实时语音交流和摄像头拍照识图；Android 端配合原生宿主支持锁屏后继续收听。
- **提醒、闹钟与本机记忆**：支持自然语言设定本地定时提醒、系统通知弹窗和锁屏来电提醒；长期记忆与历史对话默认保存在你的设备本地，不上传无关隐私。
- **两种使用方式，开箱即用**：
  - **云端模式（默认）**：无需任何配置，打开即可登录云端账号使用。
  - **本地直连模式（BYOK）**：如果你有自己的 Qwen API Key，配置本地 `config.json` 后会自动切换为本地直连模型，同时启用内置的本地提醒等工具。

## 技术栈与架构

项目采用「**Go 原生外壳 + 内嵌 Vue 界面**」的混合架构，兼顾五端一致的视觉体验和系统级原生能力：

- **界面与立绘渲染（Vue 3 + TypeScript + PixiJS 8，见 `web/`）**  
  所有页面、交互和基于 PixiJS 8 的动态立绘都由同一套前端代码实现，保证桌面端和移动端界面完全统一；打包后的静态资源直接内嵌进 Go 程序里，运行时零外部依赖。
- **跨端外壳与系统能力（Go + NSGo，见 `cmd/amadeus-nsgo/`）**  
  使用 NSGo 驱动各平台自带的原生窗口与 WebView，并将系统通知、麦克风/摄像头权限、相册选图、拍照、定位、剪贴板、触觉震动、防熄屏、桌面系统托盘等原生能力统一封装后提供给界面调用。
- **本地服务与实时音频引擎（Go，见 `core/`）**  
  客户端启动时会在本机后台起一个轻量服务：在云端模式下负责透明代理接口和 WebSocket 连接；在本地直连模式下直接与语音大模型通信，并完成纯 Go Opus 音频编解码、内置 MCP 工具调用和定时提醒调度。
- **Android 原生增强宿主（Kotlin，见 `android-host/`）**  
  在 Android 平台补充系统级保活能力，包括锁屏全屏来电界面、精确闹钟唤醒、前台录音服务和常见国产手机权限设置引导。

## 目录一览

```text
.
├── web/                 # Vue 前端源码与内置构建产物（web/dist）
├── cmd/amadeus-nsgo/    # 五端混合客户端入口、窗口/托盘与原生能力桥
├── cmd/amadeus-cli/     # 命令行版语音/文本客户端
├── core/                # 本地服务、云端代理、语音会话、Opus 编解码、MCP 与提醒调度
├── internal/platform/   # Go 与 Android 宿主的通信桥
├── android-host/        # Android Kotlin 宿主工程（保活录音、闹钟、全屏来电）
└── config.example.json  # 本地直连模式（BYOK）配置模板
```

## 快速开始

### 1. 直接运行客户端

无需安装 Node.js 或 C/C++ 工具链，安装 Go 1.27.5+ 后即可启动：

```bash
cd cmd/amadeus-nsgo
go tool nsgo dev
```

### 2. 修改前端界面（可选）

如果你修改了 `web/src/` 下的页面代码，重新构建后产物会自动输出到 `web/dist` 供 Go 内嵌：

```bash
cd web
pnpm install
pnpm test        # 运行前端单元测试
pnpm build       # 构建到 web/dist
```

开发界面时也可以边开客户端边开热重载预览（默认代理到 `http://127.0.0.1:39200`）：

```bash
cd web
pnpm dev
```

### 3. 打包各平台安装包

```bash
cd cmd/amadeus-nsgo

# 一次性检查五个目标平台
go tool nsgo check -target macos_arm64,windows_x64,linux_x64,ios,android_arm64

# 打包五端产物（输出在 cmd/amadeus-nsgo/dist/）
go tool nsgo build -target macos_arm64,windows_x64,linux_x64,ios,android_arm64

# 仅需集成到 android-host/ 工程时，生成嵌入式 AAR
go tool nsgo build -embed -target android_arm64
```

### 4. 使用本地直连模式（可选）

复制 `config.example.json` 为 `~/.amadeus/config.json`（移动端为应用数据目录下的 `config.json`）并填入你的 Qwen API Key，再次启动会自动切入本地直连模式。

常用启动参数：
- `-mode auto|cloud|local`：切换后端模式（默认 `auto`，有本地有效配置则直连，否则走云端）
- `-config <路径>`：指定配置文件路径
- `-listen <地址>`：修改本地服务端口（默认 `127.0.0.1:39200`，被占用时自动换随机端口）
- `-web <目录>`：临时使用外部前端构建目录，方便调试
- `-no-tray`：禁用桌面系统托盘

> **Linux 运行提示**：需预先安装系统运行库 GTK 4 与 WebKitGTK 6.0（Debian / Ubuntu 可执行 `sudo apt install libgtk-4-1 libwebkitgtk-6.0-4`）。

### 5. 运行 Go 测试

```bash
go test -count=1 ./core/... ./internal/... ./cmd/...
go vet ./...
```

## 素材与清晰度取舍（2.0.0-alpha-5）

清晰度优先于帧率，alpha5 对舞台/悬浮窗/桌宠素材做了如下取舍：

- **动作 clips**：全部 23 条改用美工 960×960 原始分辨率重导（q96，`wave_hello` 为控体积降到 q95），帧率从 10–12fps 降到 **8fps**（时长不变，首尾帧保留），单条体积 0.62–1.27MB、合计 495 帧 / 21.0MB；校验脚本单条预算由 0.8MiB 放宽到 **1.5MiB**（`web/scripts/build-sprites.mjs` 的 `MAX_CLIP_BYTES`）。帧率虽降，但分辨率从 512/768 提升到 960，边缘与线稿在手机上明显更锐利。
- **背景循环 `bg_loop.webm`**：保持 2560×1440，重编码为 **4fps / VP9 CRF14**（原 8fps/CRF20 档），约 534KB。因无更高分辨率源，画面仍来自 1280×720 生成帧的上采样（剩余源素材限制）。
- **窗口转场 `transition/*.webm`**：保持 3840×2160 + VP9 alpha，重编码为 **8fps / CRF14**（原 16fps/CRF20 档），单条 61–268KB（均 ≤1MiB）。同样受限于 1280×720 的生成源帧上采样，无真 4K 源。
- **静态立绘 / gaze**：rig 分层与 gaze 均为原生 1024×1024 WebP，不做下采样；PixiJS 渲染分辨率上限 DPR 3、开启抗锯齿与线性纹理过滤，保证高分屏不发糊。
- **圣诞皮肤**：当前 manifest 未挂动作 clips，只沿用 1024 静态立绘与背景；后续如补素材可复用同一 960×960 / 单条 ≤1.5MiB 规范。

## 跨端发布与自动更新

仓库内置两条 GitHub Actions 流水线，采用 **NSGo 原生签名更新器**（Ed25519 签名清单 `nsgo-update.yaml` + 安装包 SHA-256 校验），默认以 GitHub Releases（`releases/latest/download/`）作为更新源：

- **持续集成（`.github/workflows/ci.yml`）**：每次 `push` / `pull_request` 自动执行立绘清单校验、前端单测/类型检查/构建、Go 全量构建/vet/单测、Android arm64 交叉编译以及 Linux x64 冒烟打包。
- **多端发版（`.github/workflows/release.yml`）**：推送 `v*` tag 或手动 `workflow_dispatch` 触发，自动校验 `cmd/amadeus-nsgo/nsgo.yaml`、`cmd/amadeus-nsgo/main.go` 与 `android-host/app/build.gradle.kts` 版本号/构建号一致性，并行构建 **macOS (arm64)**、**Windows (x64)**、**Linux (x64)**、**Android (arm64 嵌入式 APK/AAB)** 与可选 **iOS (IPA)**，合并签名 `nsgo-update.yaml` 并执行 `go tool nsgo publish preflight updates` 离线验签，最后生成带 `SHA256SUMS.txt` 的 **Draft GitHub Release**。

### 发版流程

1. 同步更新以下三处的版本号与构建号（`build_number` 需单调递增）：
   - `cmd/amadeus-nsgo/nsgo.yaml`：`version`、`build_number`
   - `cmd/amadeus-nsgo/main.go`：`appVersion`、`appBuild`
   - `android-host/app/build.gradle.kts`：`versionName`、`versionCode`
2. 运行前端构建同步 `web/dist` 并提交代码，然后打 tag 推送：
   ```bash
   git tag v2.1.0
   git push origin v2.1.0
   ```
   > **预发布发版方式**：若版本为 SemVer 预发布（如 `2.0.0-alpha-1`），推送对应 tag `v2.0.0-alpha-1`（或手动触发 `workflow_dispatch` 并选择 `channel=beta`）后，流水线会自动使用 `release_channel=beta`，产出带 `prerelease` 标记的 Draft GitHub Release（`make_latest=false`），**不会覆盖**正式版 `latest` 标签或 S3 镜像的 `latest/` 目录。
3. 等待 `Release` workflow 完成后，在 GitHub Releases 页面检查 Draft 产物与说明并点击 **Publish release**。

### 需配置的 GitHub Secrets

| Secret 名称 | 适用平台 | 说明 |
| --- | --- | --- |
| `NSGO_UPDATES_KEY` | 全端（必需） | Ed25519 更新私钥（与 `nsgo.yaml` 中 `updates.key` 公钥配对，严禁提交到仓库） |
| `APPLE_CERTIFICATE` / `APPLE_CERTIFICATE_PASSWORD` / `APPLE_SIGNING_IDENTITY` | macOS（正式版必需） | Developer ID Application `.p12`（Base64）、密码与签名身份名 |
| `NSGO_NOTARY_KEY` / `NSGO_NOTARY_KEY_ID` / `NSGO_NOTARY_ISSUER`（或 `APPLE_ID` / `APPLE_APP_SPECIFIC_PASSWORD` / `APPLE_TEAM_ID`） | macOS（正式版必需） | Apple 公证凭据（推荐 App Store Connect API Key `.p8`） |
| `WINDOWS_CERTIFICATE` / `NSGO_CERTIFICATE_PASSWORD`（可选 `WINDOWS_TIMESTAMP_URL`） | Windows（正式版必需） | Authenticode `.pfx`（Base64）与密码（纯 Go 签名，无需 Inno Setup） |
| `ANDROID_KEYSTORE_BASE64` / `ANDROID_STORE_PASSWORD` / `ANDROID_KEY_ALIAS` / `ANDROID_KEY_PASSWORD` | Android（正式版必需） | Android 发布签名 keystore（Base64）及口令 |
| `NSGO_APP_STORE_KEY` / `NSGO_APP_STORE_KEY_ID` / `NSGO_APP_STORE_ISSUER`（或 `APPLE_IOS_CERTIFICATE` / `APPLE_IOS_CERTIFICATE_PASSWORD` / `APPLE_IOS_PROFILE` / `APPLE_IOS_WIDGETS_PROFILE`） | iOS（可选） | 配置后自动构建 iOS IPA；未配置时自动跳过并在 Release Notes 注明 |
| `S3_BUCKET` / `S3_ACCESS_KEY_ID` / `S3_SECRET_ACCESS_KEY`（可选 `S3_ENDPOINT` / `S3_REGION` / `S3_PREFIX`） | 镜像（可选） | 配置后自动同步发布产物到 S3/OSS 镜像；未配置时默认使用 GitHub Releases |

> 仅在手动触发 `workflow_dispatch` 且显式勾选 `allow_unsigned=true` 时允许冒烟构建（强制 Draft，不会污染正式 tag；此时 Android 在未配置正式 secrets 时自动使用仓库公开测试密钥 `android-host/ci/smoke.keystore` 签名以保证可安装覆盖升级，但绝不可用于正式发布）。

### 各平台自动更新行为

- **macOS (arm64)**：启动及每日自动检查 `nsgo-update.yaml`，校验 Ed25519 签名与 `.dmg` SHA-256 及同 Team 签名，支持立即重启替换或退出时自动安装（菜单栏「Amadeus → 检查更新…」与设置页均可触发）。
- **Windows (x64)**：校验签名与 `setup.exe` SHA-256，支持静默重启安装或退出时自动安装。
- **Linux (x64)**：AppImage 原地原子替换，`.deb` / Arch 包通过系统包管理器提权安装；非直发包回退打开 Release 页面。
- **Android (arm64)**：检测安装未知来源权限后下载并校验签名 APK 的 SHA-256，直接调起系统安装器完成升级。
- **iOS**：通过 App Store 检测与跳转更新，不在应用内下载安装二进制包。

## 致谢

感谢《命运石之门 0（Steins;Gate 0）》以及所有开源项目与贡献者。
