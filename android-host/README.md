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
cp dist/Amadeus-2.0.0-alpha-1-android_arm64/Amadeus.aar ../../android-host/app/libs/Amadeus.aar
```

### 2. 使用 Android Studio 或 Gradle 打包 APK
```bash
cd ../../android-host
gradle assembleDebug   # 或在 Android Studio 中打开 android-host/ 目录直接 Run
```

> **注意**：`app/build.gradle.kts` 已按 NSGo v0.7.0 嵌入 AAR 清单要求将 `minSdk` 设为 `28`（Android 9+），并启用 `packaging { jniLibs { useLegacyPackaging = true } }` 以确保 `libnsgo.so` 可正常提取加载。
