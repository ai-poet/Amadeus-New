# Amadeus 前端界面（`web/`）

这里存放 Amadeus 客户端的全部界面代码（Vue 3 + TypeScript + PixiJS 8）。构建生成的 `web/dist` 会通过 [embed.go](embed.go) 直接内嵌到 Go 客户端二进制中，因此日常编译 Go 程序时无需提前安装 Node.js。

## 技术组成

- **Vue 3 + TypeScript + Pinia + Vue Router**：负责所有页面交互、状态管理与路由跳转。
- **PixiJS 8**：负责主舞台角色立绘的分层合成、眨眼、口型和换装渲染。
- **AudioWorklet + Opus**：处理浏览器/WebView 内的语音采集与音频解码。
- **原生能力桥（`src/app/platform/`）**：运行在 NSGo 壳内时，通过 `window.__AMADEUS_NATIVE__` 和本地 `/api/system/*` 调用通知、权限、相册/文件选择、拍照、定位、震动与系统状态栏等能力；直接用浏览器打开时则自动降级为 Web 标准接口。

## 常用命令

```bash
cd web
pnpm install     # 安装依赖
pnpm test        # 运行单元测试（Vitest）
pnpm typecheck   # TypeScript 类型检查（vue-tsc）
pnpm build       # 构建生产产物到 web/dist
```

配合本地运行中的 `amadeus-nsgo`（默认监听 `http://127.0.0.1:39200`）进行热重载开发：

```bash
cd web
pnpm dev
```

如需连接其他本地端口，可通过 `VITE_DEV_PROXY_TARGET=http://127.0.0.1:39201 pnpm dev` 指定。
