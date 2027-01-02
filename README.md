# Amadeus New

> 云端服务与后续更新：[https://cyberspirit.io](https://cyberspirit.io)

[English](README_EN.md) | 中文

灵感来自《命运石之门 0》的跨端 AI 伴侣客户端，一份代码同时支持 **macOS、Windows、Linux、iOS 和 Android**。EL PSY CONGROO~

## ❤️ 赞助商

本项目由 **[CheapRouter.site](https://cheaprouter.site)** 赞助，项目开发所使用的 AI 模型亦由 CheapRouter.site 提供支持。

<table>
<tr>
<td width="150"><a href="https://cheaprouter.site"><img src="assets/partners/logos/cheaprouter.svg" alt="CheapRouter" width="96"></a></td>
<td><strong><a href="https://cheaprouter.site">CheapRouter.site</a></strong> 是面向开发者的 AI 模型路由服务，支持 Claude、GPT、Gemini 等主流模型，适配 Claude Code、Codex 等 AI 编程工具。感谢 CheapRouter.site 对本开源项目的赞助，并为本项目的开发提供 AI 模型支持。</td>
</tr>
</table>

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

## 2.0.0-beta-1 更新说明

`2.0.0-beta-1`（build 206）是首个公开 beta，汇总 alpha-6 之后的主要用户可见改进：

- **对话与陪伴**：调整回复语气；新增角色内心 OS 与“记忆来源卡”，回复可展示所引用的本地记忆来源。
- **待办小本本**：在对话里记下约定的小事，可随时查看与完成。
- **轻日记与回忆册**：把日常互动按天沉淀成轻日记，并在回忆册里回看。
- **桌面语音胶囊与今日状态卡**：桌面端展示当前语音状态与今日摘要。
- **摄像头手势 2.0**：支持挥手 / 比心 / 手掌停下 / 指向看屏，并让目光跟随手的位置（桌面端离线手势模型）。
- **一起听与手动陪看**：音乐页“陪我听”提供本地节拍轻动作与低频台词；桌面端可手动发起单帧陪看，只读取当次屏幕帧，不持续截屏。
- **小游戏**：新增二十问、海龟汤、1v1 小冒险、井字棋、五子棋、猜拳，可离线游玩。
- **留言条与纪念日轻卡**：可给角色留留言条；纪念日根据真实互动记录在当天展示一次轻卡，不设打卡、好感或断签。
- **alpha8 美术与稳定性改进**：接入 alpha8 图标、卡片、桌宠/组件/书桌道具等美术资源（缺图回退文字），并修复一批交互、权限与稳定性问题。

素材沿用 alpha6 的 restored 960 静态基包与桌面 512/2048 高清档，规格与清晰度取舍见下一节。

## 素材与清晰度取舍（2.0.0-beta-1）

清晰度优先于帧率。alpha5 把 23 条动作 clips 与背景/转场上采样到 960/2K/4K 档；alpha6 把美工交付的静态修复档真正接入发布包：

- **静态基包升级为 960 restored**：默认皮肤 17 表情 / 49 姿态 / 302 张 rig WebP + 5 张 gaze，约 11.47 MiB；圣诞皮肤 17 表情 / 301 张 rig WebP，约 11.01 MiB；两套合计约 22.5 MiB。manifest 的 `packWidth` / `gaze.packWidth` 改为 960、`source: restored`（`assetRevision` `a6-default-restored-01` / `a6-christmas-restored-01`），全部来自离线交付的 960 修复档，不是原生 2K 或重绘，保留修颈、口型偏移与围巾修复。
- **桌面内置 512/2048 高清档（按需）**：`web/public/sprites-hd/variants.v1.json` 提供 default rig/gaze 与 christmas rig 的 512 / 2048 档（6 组，净图 70.25 MiB）。桌面构建内嵌该目录（`web/dist` → `//go:embed all:dist`），移动构建在 `web/embed_mobile.go` 明确排除它，APK/IPA 继续使用 960 基包以控制体积。内嵌后 `web/dist` 约从 80.9 MiB 增至 160.3 MiB（桌面安装包随之增加约 79.5 MiB）；移动端不内嵌高清档，静态基包约增加 8.9 MiB。
- **选档与回退**：Web（`web/src/app/stage/releasePack.ts`、`useStageEngine`）与 Go（`pet_variants.go` 的 `mountBuiltinVariants`、`selectGroups`）都会读取 `variants.v1.json`，校验组清单 SHA-256、画布/档位/文件元数据和引用；缺文件、摘要不符或结构错误时跳过该档并回退 960 基包。`TierSelector` 按 CSS 宽 × 有效 DPR 和纹理预算选档：手机预算 64 MiB（基包 960；有 512 档时小窗可选 512），桌面预算 192 MiB（像素需求 >1280 且预算足够时可选 2048），带 20% 滞回和 2 秒稳态，低功耗/内存压力立即退档；Go 桌面 worker 目标 1024 时下采样 2048 源。动作 clips（23 条、8fps、960）、背景与转场保持原规范。
- **圣诞皮肤**：仍无动作 clips 与 gaze；缺失的 idle 动画只在本皮肤内回退，不借用默认皮肤服装。`test-only/original_test` 与 `static/` 四组未核验样张保持离线隔离，禁止进入正式皮肤、自动加载或回退。
- **校验**：`build-sprites --check` 额外核对静态层实际 WebP 尺寸与 `packWidth`；`check-variants --check` 默认校验内置 512/2048 索引，并可校验外部 `release/variants.v1.json` 双入口（默认相对组清单目录、圣诞相对皮肤子索引根）以及旧 `static`/`test-only`；`verify-delivery.py` 也覆盖 release 的 9 组与 1,824 张 WebP。`web/scripts/import-release-art.mjs` 可复现导入。
- **仍待验收**：全部修复档 `restored` 非原生 2K，美术 QA `humanApproved: false`；亮底手指/指缝、侧脸闭口、圣诞帽顶 1px 透明边、围巾拼接与发梢需真机复验；整包体积、真机内存/功耗与 2048 实际观感需在目标设备复核。`2.0.0-beta-1` 沿用 alpha6 的 restored 960 基包与桌面 512/2048 高清档，未调整素材规格与上述取舍；版本为 2.0.0-beta-1 / build 206。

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
