# D17 离线清单与发布门禁

从仓库根目录运行。需要 Python 3.11+、PyYAML、与 go.mod 一致的 Go、已缓存的模块和按冻结锁文件安装的 web/node_modules。清单工具不安装依赖。缺缓存时恢复对应构建环境，不能把未知许可证改成宽松许可证。

```sh
python3 -B scripts/generate_oss_notices.py --write
python3 -B scripts/generate_oss_notices.py --check
bash scripts/verify-release-artifacts.test.sh
```

审阅根目录的 SBOM.json 和 THIRD_PARTY_NOTICES.md。仓库目前只有 core/LICENSE，声明中保留其全文，适用范围为 core。依赖清单按以下规则生成。

- Go 按五个目标的应用入口执行离线 go list，取 nsgo_release 下导入的模块并集。核对 go.sum 与受控 fork，读取模块许可、NOTICE 和 Go 运行时许可。构建工具和测试专用模块不计入。
- Web 从 pnpm 6.0 格式锁文件的生产入口递归遍历，解析别名和 peer 变体，忽略只为开发工具安装的可选 peer。此范围可能包含被 Vite 消除的代码。直接复制的 libopus.js 和 MediaPipe 运行文件另核摘要。opus-decoder 内的 libopus 以包装包版本和 EmscriptenWasm.js 摘要标识，独立上游提交尚待供应方确认。
- Android 源码检查复用 scripts/oss-gradle.lock.json。该快照记录 releaseRuntimeClasspath 选定的坐标、图、归档哈希、POM 许可与继承来源。标为 metadata only 的节点只参与解析。新增原生库、归档内 NOTICE 或未识别的 POM 许可会阻塞更新，需要先补采集和核对规则。
- AAR 缺席时只可核对源码清单与嵌入脚本。已有 AAR 必须先过 build_inputs.verify_aar。缺少 libnsgo.so 时应在构建环境从同 SHA 的 web/dist 重新执行 scripts/build-android-embed.sh。源码清单不能作为发行件。
- 许可策略见 oss_inventory.py 的 POLICY。未知、相互矛盾或需要复核的许可默认阻断，未设例外。上游文本按原字节核摘要，完整文本在发行时附入声明。有些 npm 包仅提供 SPDX 标识，需由维护者复核上游署名和补充声明要求。

## 更新 Android 快照

在已有 Gradle 8.10.2、JDK 17、Android SDK 和完整依赖缓存的环境执行。使用真实本轮 AAR。只在依赖或构建输入确实变动并完成复核时更新快照。

```sh
work=$(mktemp -d)
gradle --offline --no-daemon -p android-host -I "$PWD/scripts/oss-runtime.gradle" \
  -PossOutput="$work/runtime.json" :app:ossRuntime
python3 -B scripts/generate_oss_notices.py --lock-gradle "$work/runtime.json"
python3 -B scripts/generate_oss_notices.py --write
python3 -B scripts/generate_oss_notices.py --check --gradle-report "$work/runtime.json"
```

## 发布复核

Web 作业用 --export-web 从冻结安装导出证据，后续作业按同一 SHA 下载。Android 发布作业在构建 APK/AAB 的同一次 Gradle 调用中提取运行图，复查归档、POM 与源码快照。--build-output 只在源码检查通过、AAR 和本轮运行图齐备时生成 oss-build.json。它由 Android 作业的文件树摘要覆盖，留在内部。

publish 使用 --release-input 生成两份发行文件。暂存与 --finalize 同时核对构建证据、完整声明和 APK/AAB 内 libnsgo.so 的摘要。若打包工具重写了原生库，需要先查明差异。正式发布继续使用原有 SHA256SUMS.txt 分离签名和 Draft 流程。

复验下载件时，在发行对应的可信源码检出目录运行 verify-release-artifacts.py，沿用原有签名环境、版本和渠道参数。无需构建缓存。此时 AAR 和 classes.jar 摘要来自发行清单，真实性依赖正式签名，不能代替对原始 AAR 的构建期检查。
