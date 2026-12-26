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

## 致谢

感谢《命运石之门 0（Steins;Gate 0）》以及所有开源项目与贡献者。
