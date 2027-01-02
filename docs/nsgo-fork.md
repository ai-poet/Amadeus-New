# NSGo 受控依赖补丁（alpha6 / D1）

Amadeus 2.0.0-alpha-6 起，Android 悬浮窗依赖通过 `go.mod` 的 `replace` 固定到一个可追溯的受控 fork（2.0.0-beta-1 继续沿用同一固定版本）：

```text
github.com/nsgo-dev/nsgo => github.com/ai-poet/nsgo v0.7.0-enhanced.2
```

- 仓库：`https://github.com/ai-poet/nsgo`（**nsgo-dev/nsgo 的真正 GitHub fork**，公开；仓库定位为社区公共补丁/改进，不只服务 Amadeus）
- 分支与 tag 组织（便于同步上游）：
  - `main`：跟踪上游 `nsgo-dev/nsgo` 的 `main`，不直接放补丁
  - `patches/0.7.0-enhanced`：本仓固定补丁分支（基于上游 `v0.7.0`），当前 HEAD `23cb746`
  - `v0.7.0-enhanced.1` = `a21afdd`（官方 nsgo `v0.7.0` 模块源码原样导入基线）
  - `v0.7.0-enhanced.2` = `23cb746`（alpha6 A0/A1 最小补丁；go.mod 固定版本）
  - 旧 `v0.7.0-amadeus.*` 命名仅保留于归档仓库 `ai-poet/nsgo-amadeus-archive`，新 fork 不再使用 amadeus 专属命名
- 同步上游：`git clone https://github.com/ai-poet/nsgo && git remote add upstream https://github.com/nsgo-dev/nsgo && git fetch upstream && git checkout main && git merge --ff-only upstream/main`；补丁分支按需 rebase/cherry-pick 到新上游基线并发布新的 `vX.Y.Z-enhanced.N` tag。
- 校验：`go.sum` 含 `github.com/ai-poet/nsgo v0.7.0-enhanced.2` 的模块与 `go.mod` 摘要；`go list -m all | rg nsgo` 应显示上述 `=>` 映射。CI 的 `go build`、`go test` 与 `nsgo build` 会直接从该公开 fork 拉取，不依赖本机模块缓存或临时路径。

## 补丁原因与范围

官方 `v0.7.0` 的 `SurfaceOverlay` 动态悬浮窗在 `internal/platform/android/overlay.go:openOverlays` 创建 overlay 后没有在 `surfaceFence` 登记 ID，而输入事件在 `android.go` / `handshake.go:permits` 会因未登记的非零 surface ID 被拒绝，导致“窗口画得出、触摸进不了 Go”。此外 Java 运行时缺少呈现/可见确认与分段诊断，应用侧无法区分创建中、可见与失败。`v0.7.0-enhanced.2` 仅包含：

1. `surfaceFence.registerOverlay(id)`：在窗口命令发给 Java 前登记一次性 live entry（`active=0`），拒绝 `0`、客户端保留段、重复 ID 与 closed 墓碑；不放宽未知 ID/旧 generation 的拒绝，不用每帧 STATE 重置 generation；关闭路径幂等收敛到 `end`。
2. 首 STATE 失败/撤权/服务结束时清理 overlay 表并上报结束；client scene 路径保持原语义。
3. 窗口呈现/可见回报（首帧确认）与原生拖动/指针锁定、触摸与派发分段诊断（短环形缓冲与计数，可用 `log.tag.NsgoOverlay=DEBUG` 开启；不采集聊天、截图、包名、输入文本或触点轨迹）。
4. 重新生成并提交 `internal/platform/android/runtime/classes.jar`、`classes.dex` 与 `source.sha256`，供 `go tool nsgo build -embed -target android_arm64` 打包 AAR 使用。

## 评审与测试

- fork 内新增 `internal/platform/android/overlay_host_test.go` 等测试，覆盖 `ItemOpenSurface → 首 STATE → 编码 EVENT → Dispatch → WINDOW_DESTROY/ENDED`、未登记非零 ID、旧 generation、重复 `register`/重复结束、end 后拒绝，以及 Java `DragTest`。
- 主仓库 `go test -count=1 ./...`、`GOOS=android GOARCH=arm64 CGO_ENABLED=0 go build ./web ./internal/platform ./core/... ./cmd/amadeus-nsgo` 通过；Android 宿主 Kotlin 使用 fork `classes.jar` 编译通过（`android-host/app/libs/*.aar` 为本地忽略产物，CI 会先由 fork 构建 AAR）。

## 撤销/切换条件

- 当上游 nsgo 正式版本包含等价修复且通过本仓测试时，将 `go.mod` 的 `replace` 移除并升级 `github.com/nsgo-dev/nsgo` 版本，同时删除本文件对应说明。
- 如 fork 补丁导致回归，可立即把 `replace` 改回 `v0.7.0-enhanced.1`（纯官方 v0.7.0 基线）验证是否由补丁引入；不要改写已发布的 tag 或修改机器模块缓存。若 `v0.7.0-enhanced.2` 需继续修复，应发布新 tag（如 `v0.7.0-enhanced.3`）并同步更新 `go.mod`、`go.sum` 与本文件。
