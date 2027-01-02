# Alpha8 P0｜静态引用校验记录

2027-01-02（UTC+8） · **R01–R12 清单引用与文件存在性通过。** 不包括图标成品验收、素材授权、业务代码、接入状态、真机、画质或视频播放检查。未打开媒体内容，未读取视频字节。以下“存在”仅表示路径指向非空普通文件，不证明文件可解码。

## 输入和核对方法

- 路线图与盘点：`/workspace/assets/ai-clips-test/alpha8-art-plan/` 的 `03-roadmap.md`、`01-stage.md`、`02-ui.md`。按路线图 §1 的 P0 表逐行拆分，未标前缀归 D，`X:` 归 X；斜线连接表情与姿态，不拆成两个 ID。
- 仓库清单根：`/workspace/repos/amadeus-system-new/web/public/sprites/`。D `manifest.json`（`a6-default-restored-01`）；X `christmas/manifest.json`（`a6-christmas-restored-01`），均为 v3、restored、960 档。只解析这两个美术清单，不以动作映射键数推定片段数。
- 相对**各自清单目录**：基础层和姿态文件在 `sprites/<表情ID>/` 下，按 `underlay`、`rig` 与 `poses.<姿态ID>.files` 逐个取非空文件名。例：D 坐姿 `sprites/normal/pose-sit-full.webp`；X 挥手 `sprites/xmas_happy/pose-wave-full.webp`。角色片段逐项取 `clips.<ID>.frames`，视线及背景取路径值，转场和背景循环取 `src`。只看文件类型与大小。

## 首批结果

|分装|逐行 ID 引用|去重 ID|展开后去重文件|缺键 / 缺件或空文件|
|---|---:|---:|---:|---:|
|D|35|29|252|0 / 0|
|X|14|8|32|0 / 0|

首批按 `default` / `christmas` 数组统计：裸表情计全部基础层候选，指定姿态只计 full，片段计全部帧；不重复计片段端点、公共兜底或外部 UI。共 49 次引用，37 个分装 ID，284 个文件。逐行分装列表、顺序与路线图一致。D 的 `skin_switch` 只登记在 D，不能因切装而给 X 增加默认资源依赖。

- D 九个片段的 `cooldownMs` 已对照原字段：`pet_react` 20000、`poke_react` 15000、`wave_hello` 60000、`shy_react` 20000、`yawn_tired` 120000、`stretch` 60000、`idle_glance` 90000、`idle_fidget` 120000、`focus_write_loop` 0。前两项未声明 `interruptOnSpeech`，其余七项为 true；全部让位发声是建议。提醒分钟数、空闲过滤及控频不是清单冷却。
- D 坐姿 `files` 仅 full；两装开心挥手均无独立闭眼片。X `clips` 为空且没有 gaze、坐姿、午景、转场或循环，不算丢文件。无跨装补齐。
- JSON 可解析；CSV 为 UTF-8 BOM、CRLF、15 列、表头加 12 条，编号、触发、短句、分装资源、回退、打断、建议节流、摆放与数据草案比对通过。文档和 CSV 均收录每项两步、共 24 条**待执行**检查，未勾选。
- R01–R05 固定顺序 `pet / tap / wave / heart / move`，路径逐项核为包根 `icons/<id>.webp`。其余七项固定绑定为空；仅 R10、R11 有条件复用。路径契约通过，不代表并行制作的图标已验或已入包。

## 两份清单全量存在性复核（包含首批，不另相加）

|分装|基础层|姿态层|视线|片段帧|静景|WebM|缺件或空文件|文件大小和 B|
|---|---:|---:|---:|---:|---:|---:|---:|---:|
|D|118|184|5|495|4|6|0|35,107,418|
|X|118|183|0|0|2|0|0|11,979,548|

合计 1,109 张 WebP、6 个 WebM，47,086,966 B，不含清单、外部框图与新图标。数值来自文件元数据，不是下载、解码、显存或包体增量。

## 清单外与缺口

`02-ui.md` 指明的 `/workspace/assets/sg-phone/out/` 与 `/workspace/repos/amadeus-system-new/cmd/amadeus-nsgo/assets/` 均存在 `phone_frame.png`（77,414 B）和 `phone_frame_chat.png`（81,690 B）。两款文件，两处副本；本次未比对内容，不能以等长证明同字节。两份角色清单均未登记框图，不能把文件名当作角色 ID，也不能将规划 B、C 或现有贴纸算作本批新图标。宽框使用情况、组件底板、平台权限、热区阈值、实际刷新和动效表现待开发与 QA 确认。
