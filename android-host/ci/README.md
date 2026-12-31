# Android CI Smoke Keystore

`smoke.keystore` 是一个**公开、固定**的 Android PKCS12 测试签名密钥库，仅用于 CI 冒烟构建（`workflow_dispatch` 且 `allow_unsigned=true`）和本地测试验证。

> [!CAUTION]
> **安全声明**：此密钥库及其口令已公开提交到代码仓库，**绝不可用于正式发布、应用商店上架或生产环境自动更新**。正式发布必须配置 GitHub Secrets（`ANDROID_KEYSTORE_BASE64`、`ANDROID_STORE_PASSWORD`、`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD`）；当仓库配置了正式签名 secrets 时，CI 流水线绝不会使用此文件。

## 固定参数（公开测试用）

- **路径**：`android-host/ci/smoke.keystore`
- **格式**：PKCS12（RSA 2048，有效期 10000 天）
- **Alias**：`amadeus-smoke`
- **Store / Key Password**：`amadeus-smoke`
- **DN**：`CN=Amadeus CI Smoke, O=Amadeus, C=CN`
- **证书 SHA-256**：`63:27:6B:97:B8:83:38:3D:78:8F:A2:2E:64:09:9E:00:B4:59:A4:D6:5F:62:1F:F5:0B:EB:4B:CD:CE:F1:A7:CB`

保持密钥固定是为了让测试人员在真机上可以直接覆盖安装后续的冒烟测试 APK，避免每次冒烟构建都需要先卸载重装。
