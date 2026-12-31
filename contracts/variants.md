# 角色分档 v1

随仓的 variants.v1.json 是空索引。启动只依赖两套内置 v3 基包。索引与独立资源由外部适配器提供，禁止打进 web/dist/sprites。没有配置签名密钥、下载地址或自动安装入口。

## 生产契约

- version 固定为 1。logicalWidth 取 1024 或 2048，必须匹配整套逻辑画布。现有客户端默认 1024，旧静态 manifest 缺 packWidth 取 768。
- tiers 数组按 skin、group、packWidth 唯一。group 可取 rig、gaze、clips、background、transition。source 只能是 original、restored 或 redrawn。assetRevision 是非空版本标识。manifest 相对索引，sha256 是该 JSON 原始字节的 64 位小写十六进制摘要，bytes 是本组媒体净字节。
- 组清单沿用 v3 的 canvas、packWidth 与对应分组字段，增加 files 对象，键为相对于组清单的资源路径，值含 width、height、bytes、sha256。帧按 0 起始的数字后缀递增。角色每层都是完整方图，口型偏移只在局部乘 packWidth。背景和转场保留实际宽高。转场校验使用本机 ffprobe。
- 新动作声明皮肤、场景、起止表情、抑制层、逐帧边界、时序与 QA。window 和 hair 仅在有同皮肤可用资源且满足硬条件时抽取。场景道具缺省不可用。旧片段从 v3 读取。单条标准档上限 1.5 MiB，2048 档目标 4.5 MiB、硬限 6 MiB。sample 为 true 的独立包上限 25 MiB，总上限 150 MiB。
- 安装适配器使用内置公钥验签索引原文，检查兼容版本和可用空间，只下载列出的 JSON 和 WebP/WebM 到隔离目录。拒绝链接、脚本、路径穿越、未列出文件及测试资源。校验后按版本原子切换活动指针，失败清临时目录并保留上一个版本和基包。Go 的 petPackStore 与 Web 的 PackStore 为适配边界，Web 的 validateGroups 应执行与离线校验相同的媒体检查。Web 适配器将验证后的组映射到根路径下的 skin/group/packWidth/assetRevision/，由 verifiedGroups 注入 StageEngine。Go 通过 mountVerified 挂接只读 FS。
- stage.syncState 保留 clip 兼容，cue 字段为 v1，stage.playCue 事件回推仲裁结果。传 pull=true 拉当前进度。ownerEpoch 和 seq 共同判重，elapsedMs 为发送时播放进度，issuedAtMs 仅供诊断。冷却的 until 是同机 Unix 毫秒，历史仅留最近三条，无跨设备传输。

## 离线交付复核

交付根目录由 AMADEUS_ART_DELIVERY 指定。下列命令在 web 目录执行。最后一步需要 Python 和 Pillow。

```sh
node scripts/build-sprites.mjs --check
node scripts/check-variants.mjs --check
node scripts/check-variants.mjs --check "$AMADEUS_ART_DELIVERY/static/variants.v1.json"
node scripts/check-variants.mjs --check "$AMADEUS_ART_DELIVERY/test-only/variants.v1.json"
python3 scripts/verify-delivery.py "$AMADEUS_ART_DELIVERY"
```

静态修复选集使用 files 数组，原创角色试片使用 manifest.draft.json 与逐帧对象。inspect-delivery.mjs 仅在离线检查时转换这两种格式。两条动作各档的四个端点与同档共同中性帧逐字节相同，因此它们彼此的 IoU 和任意同一脸区 SSIM 均为 1，锚点位移为 0。这个结论只适用于测试角色的端点，无法验证与产品角色的衔接。未签名、未签收的选集和 original_test 不参与生产选档或自动调度。

### alpha6 离线复核记录

下表记录交付原件，用于识别测试输入。表中的摘要不构成发布签名。

| 相对索引 | assetRevision | 索引 SHA-256 |
| --- | --- | --- |
| static/variants.v1.json | a6-static-restored-01 | `00f4a6f025a11adfadc98abfc0f2c094a7bae354acc7de16ace80afd234449ff` |
| test-only/variants.v1.json | cenlan-d1-01 | `30ce14562867daa8f71b6d20d9ea0d41ec45c190bd04d5b795ab0c44686c9c94` |

| 档宽 | idle_window，24 帧，字节 | idle_hair，20 帧，字节 |
| --- | ---: | ---: |
| 512 | 1,022,374 | 888,724 |
| 960 | 1,510,676 | 1,457,722 |
| 2048 | 4,391,334 | 4,255,584 |

设置 AMADEUS_ART_DELIVERY 后，Web 的 checkVariants.spec.ts 和 Go 的 TestPetDeliveryIsolation 读取同一套外部索引。Go 验证清单摘要和拒绝挂载行为。Web 另外核对逐帧文件、时码、来源与动作字段。像素边界和母版归档内的逐帧摘要由 verify-delivery.py 离线复核。

交付 QA 记录的两条 2048 试片单轮解码 p95 分别为 157.65 ms 和 231.26 ms，超过 8 fps 的 125 ms 帧间隔。该结果不含 GPU 上传。实机验收仍需使用获准的产品素材，记录 30 分钟的帧耗时、丢帧率、内存、温度和功耗，并与同设备 alpha5 对照。
