# Amadeus Android Embedded Host (Hybrid WebView + NSGo)

本工程使用 NSGo 嵌入式构建（`nsgo build -embed -target android_arm64`）将混合模式 Amadeus（NSGo WebView 嵌 Vue 前端 + 本地 `core/appserver` + 跨端原生桥）打包为 `Amadeus.aar`，并挂载到支持以下 Android 系统能力的原生 Kotlin 宿主中：

- **本地 loopback 清文本白名单**：`res/xml/network_security_config.xml` 仅放行 `127.0.0.1` / `localhost`（供 WebView 访问进程内 `core/appserver`），外部网络保持强制 HTTPS。
- **锁屏全屏来电**：`AlarmReceiver` + `USE_FULL_SCREEN_INTENT` + `IncomingCallActivity`（接听后直达 `amadeus://call?...`，经 Go 壳转发至 Vue 路由）。
- **精确定时闹钟与重启重排**：`AlarmScheduler` + `BootReceiver`（Android 12+ 自动探测 `canScheduleExactAlarms()` 并安全降级至 `setAndAllowWhileIdle`）。
- **Android 15 两阶段后台录音保活与 16kHz PCM 推流**：`AudioBackgroundService`（`startBackground` 常驻 standby -> 可见态 `activateCapture` 升级 `FOREGROUND_SERVICE_TYPE_MICROPHONE` 并采集 16kHz/60ms PCM16 经 `audioBg.pcmFrame` 推送至 WebView `NativeAudioRecorder`）。
- **国产厂商保活与后台弹窗直达**：`OemSettingsHelper`（覆盖小米/Redmi/POCO、华为、荣耀、OPPO/realme、一加、vivo/iQOO、魅族、三星）。

## 构建步骤

### 1. 构建 NSGo 嵌入式 AAR
```bash
cd ../cmd/amadeus-nsgo
go tool nsgo build -embed -target android_arm64
mkdir -p ../../android-host/app/libs
cp dist/Amadeus-2.0.0-alpha-2-android_arm64/Amadeus.aar ../../android-host/app/libs/Amadeus.aar
```

### 2. 使用 Android Studio 或 Gradle 打包 APK
```bash
cd ../../android-host
gradle assembleDebug   # Debug 签名，可直接安装测试（或在 Android Studio 中打开 android-host/ 直接 Run）
```

### 3. Release 构建与签名说明

- **未传签名环境变量时的 `assembleRelease`**：默认仅产出未签名的 `app/build/outputs/apk/release/app-release-unsigned.apk`，**不可直接在 Android 真机安装**（Android 11+ / 小米 HyperOS 安装器会直接报错，如 `packageInfo is null`）。本地测试请使用 `gradle assembleDebug`，或显式传入 keystore 环境变量构建已签名的 `app-release.apk`。
- **本地/CI 冒烟测试签名（公开固定密钥）**：仓库内置公开测试密钥 `android-host/ci/smoke.keystore`（PKCS12，alias `amadeus-smoke`，口令 `amadeus-smoke`，证书 SHA-256 `63:27:6B:97:B8:83:38:3D:78:8F:A2:2E:64:09:9E:00:B4:59:A4:D6:5F:62:1F:F5:0B:EB:4B:CD:CE:F1:A7:CB`）。仅用于 CI 冒烟构建（`allow_unsigned=true`）与本地冒烟测试（固定密钥可覆盖安装），**绝不可用于正式发布或商店上架**。本地冒烟构建示例：
  ```bash
  cd ../../android-host
  ANDROID_KEYSTORE_PATH="$(pwd)/ci/smoke.keystore" \
  ANDROID_STORE_PASSWORD=amadeus-smoke \
  ANDROID_KEY_ALIAS=amadeus-smoke \
  ANDROID_KEY_PASSWORD=amadeus-smoke \
  AMADEUS_REQUIRE_RELEASE_SIGNING=1 \
  gradle --no-daemon assembleRelease bundleRelease
  ```
- **正式发布签名**：必须在 GitHub Secrets 配置 `ANDROID_KEYSTORE_BASE64`、`ANDROID_STORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`，并设置 `AMADEUS_REQUIRE_RELEASE_SIGNING=1`（由 `.github/workflows/release.yml` 强制启用；只要配置了正式 secrets，CI 绝不会使用 `smoke.keystore`，并对全部 APK/AAB 无条件执行 `zipalign -c -v 4`、`apksigner verify --verbose --print-certs` 与 `jarsigner -verify`）。

> **注意**：`app/build.gradle.kts` 已按 NSGo v0.7.0 嵌入 AAR 清单要求将 `minSdk` 设为 `28`（Android 9+），并启用 `packaging { jniLibs { useLegacyPackaging = true } }` 以确保 `libnsgo.so` 可正常提取加载。
