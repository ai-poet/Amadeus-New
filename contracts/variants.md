# 角色分档 v1

`contracts/variants.v1.json` 仍是空索引，保留给外部签名可选包适配器；没有配置签名密钥、下载地址或自动安装入口。

alpha6 起，发布包内的静态资源分两层：

- **内置 960 基包**：`web/public/sprites/manifest.json` 与 `web/public/sprites/christmas/manifest.json`，`packWidth: 960`、`source: restored`、`assetRevision` 分别为 `a6-default-restored-01` / `a6-christmas-restored-01`。默认包 17 表情 / 49 姿态 / 302 rig + 5 张 gaze（约 11.47 MiB）；圣诞包 17 表情 / 301 rig（约 11.01 MiB）；两套基包静态合计约 22.5 MiB。全部来自离线交付的 960 修复档（从 768 修复重采样），不是原生 2K 或重绘，保留既有修颈、口型偏移和围巾修复。
- **桌面内置高清档**：`web/public/sprites-hd/variants.v1.json` 是标准 v1 索引，6 档全部 `source: restored`：default 的 rig、gaze 与 christmas 的 rig，各含 512 / 2048 两档，净图 70.25 MiB。该目录只由桌面构建（`//go:embed all:dist`）内嵌；移动构建在 `web/embed_mobile.go` 明确排除 `dist/sprites-hd`，继续使用 960 基包。任何档位缺文件、摘要不符或结构不符都会跳过并回退 960 基包，不拼接半档。

Web 的 `web/src/app/stage/releasePack.ts` 与 Go 的 `cmd/amadeus-nsgo/pet_variants.go` 共用 `variants.v1.json` 校验结果：按需读取 `/sprites-hd/variants.v1.json` 和所需组清单，校验清单 SHA-256、逻辑画布、packWidth、文件元数据和引用，再交给 `verifiedGroups` / `mountVerified` 注入 StageEngine 或 Go 精灵库。`TierSelector` 按 CSS 宽 × 有效 DPR 和纹理预算选档：手机预算 64 MiB（基包 960；资源存在时小窗可选 512）、桌面预算 192 MiB（像素需求 >1280 且预算足够时可选 2048），20% 滞回 + 2 秒稳态，低功耗/内存压力立即退回基包；Go 桌面 worker 目标 1024 时会下采样 2048 源。`AMADEUS_ART_RELEASE=<alpha6-delivery/release> node web/scripts/import-release-art.mjs` 可从离线 release 目录复现这套内置资源，不修改交付源文件。

## 生产契约

- version 固定为 1。logicalWidth 取 1024 或 2048，必须匹配整套逻辑画布。现有客户端默认 1024，旧静态 manifest 缺 packWidth 取 768。
- tiers 数组按 skin、group、packWidth 唯一。group 可取 rig、gaze、clips、background、transition。source 只能是 original、restored 或 redrawn。assetRevision 是非空版本标识。manifest 相对索引，sha256 是该 JSON 原始字节的 64 位小写十六进制摘要，bytes 是本组媒体净字节。
- 组清单沿用 v3 的 canvas、packWidth 与对应分组字段，增加 files 对象，键为相对于组清单的资源路径，值含 width、height、bytes、sha256。帧按 0 起始的数字后缀递增。角色每层都是完整方图，口型偏移只在局部乘 packWidth。背景和转场保留实际宽高。转场校验使用本机 ffprobe。
- 新动作声明皮肤、场景、起止表情、抑制层、逐帧边界、时序与 QA。window 和 hair 仅在有同皮肤可用资源且满足硬条件时抽取。场景道具缺省不可用。旧片段从 v3 读取。单条标准档上限 1.5 MiB，2048 档目标 4.5 MiB、硬限 6 MiB。sample 为 true 的独立包上限 25 MiB，总上限 150 MiB。
- 安装适配器使用内置公钥验签索引原文，检查兼容版本和可用空间，只下载列出的 JSON 和 WebP/WebM 到隔离目录。拒绝链接、脚本、路径穿越、未列出文件及测试资源。校验后按版本原子切换活动指针，失败清临时目录并保留上一个版本和基包。Go 的 petPackStore 与 Web 的 PackStore 为适配边界，Web 的 validateGroups 应执行与离线校验相同的媒体检查。Web 适配器将验证后的组映射到根路径下的 skin/group/packWidth/assetRevision/，由 verifiedGroups 注入 StageEngine。Go 通过 mountVerified 挂接只读 FS。内置桌面高清档按同一布局存放在 `web/public/sprites-hd/<skin>/<group>/<packWidth>/<assetRevision>/`，组清单 `rig.json`/`gaze.json` 也在该目录，`files` 键相对组清单目录（`sprites/...` 或 `gaze/...`）。
- stage.syncState 保留 clip 兼容，cue 字段为 v1，stage.playCue 事件回推仲裁结果。传 pull=true 拉当前进度。ownerEpoch 和 seq 共同判重，elapsedMs 为发送时播放进度，issuedAtMs 仅供诊断。冷却的 until 是同机 Unix 毫秒，历史仅留最近三条，无跨设备传输。

## 离线交付复核

交付根目录由 AMADEUS_ART_DELIVERY 指定。下列命令可按仓库根目录执行（最后一步需要 Python 和 Pillow）：

```sh
node web/scripts/build-sprites.mjs --check
node web/scripts/check-variants.mjs --check web/public/sprites-hd/variants.v1.json
node web/scripts/check-variants.mjs --check "$AMADEUS_ART_DELIVERY/release/variants.v1.json"
node web/scripts/check-variants.mjs --check "$AMADEUS_ART_DELIVERY/static/variants.v1.json"
node web/scripts/check-variants.mjs --check "$AMADEUS_ART_DELIVERY/test-only/variants.v1.json"
python3 web/scripts/verify-delivery.py "$AMADEUS_ART_DELIVERY"
```

`check-variants.mjs --check` 不带参数时优先校验内置 `web/public/sprites-hd/variants.v1.json`；`contracts/variants.v1.json` 仍为空的外部可选包契约。`build-sprites.mjs --check` 现在还会核对静态层与 gaze 的实际 WebP 尺寸是否等于 `packWidth`（基包 960）。CI 与 release 的 `build-web` 步骤同时执行这两项检查。

### alpha6 release 双入口与格式适配

离线交付 `release/variants.v1.json` 是 `kind: independent-skin-indexes` 的双入口目录，不是可直接读取的统一 `tiers` 清单：

- 根索引 `entries[]` 的 `path` 相对 release 根目录，`bytes`/`sha256` 校验子索引。
- 默认皮肤 `default/variants.v1.json` 的 `tiers[].manifest` 相对 `default/`，组清单（v3）的 `files[].path` 相对组清单所在目录（如 `default/960/rig.json` 下是 `sprites/annoyed/underlay.webp`，最终 `release/default/960/sprites/annoyed/underlay.webp`）。
- 圣诞皮肤 `christmas/variants.v1.json` 是 v1（`baseVersion: 3`），`tiers[].manifest` 相对 `christmas/`，`files[].path` 相对皮肤子索引根并带宽度前缀（如 `960/sprites/xmas_normal/underlay.webp`，最终 `release/christmas/960/sprites/xmas_normal/underlay.webp`），不能再额外拼一层档位目录。
- `check-variants.mjs` 和 `verify-delivery.py` 已按各皮肤基准解析该格式，并兼容旧的 `static/` 选集与 `test-only/` 试片。`verify-delivery.py` 现在同时核验 `release/` 的 9 组清单和 1,824 张 WebP（含皮肤根总清单大小/摘要）。`web/scripts/import-release-art.mjs` 会把 960 放入基包并生成规范化 v3 的 512/2048 内置档。

静态修复选集使用 files 数组，原创角色试片使用 manifest.draft.json 与逐帧对象。inspect-delivery.mjs 仅在离线检查时转换这两种格式。两条动作各档的四个端点与同档共同中性帧逐字节相同，因此它们彼此的 IoU 和任意同一脸区 SSIM 均为 1，锚点位移为 0。这个结论只适用于测试角色的端点，无法验证与产品角色的衔接。未签名、未签收的选集和 original_test 不参与生产选档或自动调度。

### alpha6 离线复核记录

下表记录交付原件，用于识别测试输入。表中的摘要不构成发布签名。

| 相对索引 | assetRevision | 索引 SHA-256 |
| --- | --- | --- |
| release/variants.v1.json（双入口根） | default/christmas | `1def7fdaa9bdc33b543dac886ede9c09f280f1646625e3ecc74c291b52cc4e58` |
| release/default/variants.v1.json | a6-default-restored-01 | `9a6d6b1c7116fcadd81e3b10683b79c963a31ba0a2d09165e552dded0f663412` |
| release/christmas/variants.v1.json | a6-christmas-restored-01 | `b7a5a3bd2c4dbf4b8fb6d51a3c8514e772a5db4a6c58714104581516b9f95811` |
| static/variants.v1.json | a6-static-restored-01 | `00f4a6f025a11adfadc98abfc0f2c094a7bae354acc7de16ace80afd234449ff` |
| test-only/variants.v1.json | cenlan-d1-01 | `30ce14562867daa8f71b6d20d9ea0d41ec45c190bd04d5b795ab0c44686c9c94` |

| 档宽 | idle_window，24 帧，字节 | idle_hair，20 帧，字节 |
| --- | ---: | ---: |
| 512 | 1,022,374 | 888,724 |
| 960 | 1,510,676 | 1,457,722 |
| 2048 | 4,391,334 | 4,255,584 |

设置 AMADEUS_ART_DELIVERY 后，Web 的 checkVariants.spec.ts 和 Go 的 TestPetDeliveryIsolation 读取同一套外部索引。Go 验证清单摘要和拒绝挂载行为。Web 另外核对逐帧文件、时码、来源与动作字段。像素边界和母版归档内的逐帧摘要由 verify-delivery.py 离线复核。

交付 QA 记录的两条 2048 试片单轮解码 p95 分别为 157.65 ms 和 231.26 ms，超过 8 fps 的 125 ms 帧间隔。该结果不含 GPU 上传，因此 2048 只作为桌面静态按需档，不用于 8fps 动作实时解码；动作 clips 仍是 960。实机验收仍需使用获准的产品素材，记录 30 分钟的帧耗时、丢帧率、内存、温度和功耗，并与同设备 alpha5 对照。

alpha6 静态修复档仍是 `restored`（非原生 2K）、美术 QA `humanApproved: false`：亮底手指/指缝、侧脸闭口、圣诞帽顶 1px 透明边、围巾拼接与发梢压缩纹理需真机复验；`test-only/original_test` 与 `static/` 四组未核验样张保持离线隔离，禁止进入正式皮肤、自动加载或回退。圣诞没有新增 idle 动画，缺失时只在本皮肤内回退，不借默认皮肤。
