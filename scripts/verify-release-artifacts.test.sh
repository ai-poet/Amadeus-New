#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
python3 -B scripts/test_oss_notices.py
python3 -B scripts/test_release_artifacts.py

# Exercise real signer output when an SDK is already installed. No SDK downloads.
sdk=${ANDROID_HOME:-${ANDROID_SDK_ROOT:-/opt/android-sdk}}
tools="$sdk/build-tools/35.0.0"
if [[ ! -x "$tools/apksigner" || ! -x "$tools/aapt" || ! -s "$sdk/platforms/android-35/android.jar" ]]; then
  echo "Skipping real smoke certificate fixture (local API 35 build tools unavailable)"
  exit 0
fi
export PATH="$tools:$PATH"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
version=2.0.0-alpha-6
rel="$tmp/releases"
apk="$rel/amadeus-$version-android-arm64.apk"
aab="${apk%.apk}.aab"
keystore=android-host/ci/smoke.keystore
echo '<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="com.amadeus.system"><uses-sdk android:minSdkVersion="28"/><application/></manifest>' > "$tmp/AndroidManifest.xml"
aapt package -M "$tmp/AndroidManifest.xml" -I "$sdk/platforms/android-35/android.jar" -F "$tmp/manifest.zip"
python3 -B - "$tmp" <<'PY'
import sys
sys.path.insert(0, "scripts")
from test_release_artifacts import APK, AAB, Path, ZipFile, elf, fixtures
work = Path(sys.argv[1])
root = work / "releases"
fixtures(root)
with ZipFile(work / "manifest.zip") as z:
    xml = z.read("AndroidManifest.xml")
with ZipFile(root / APK, "w") as z:
    z.writestr("AndroidManifest.xml", xml)
    z.writestr("classes.dex", b"dex")
    z.writestr("lib/arm64-v8a/libnsgo.so", elf(183))
PY
apksigner sign --ks "$keystore" --ks-pass pass:amadeus-smoke --v4-signing-enabled false "$apk"
jarsigner -keystore "$keystore" -storepass amadeus-smoke "$aab" amadeus-smoke >/dev/null
(cd "$rel" && sha256sum "${apk##*/}" > "${apk##*/}.sha256" && sha256sum "${aab##*/}" > "${aab##*/}.sha256")
gate=(python3 -B "$PWD/scripts/verify-release-artifacts.py" --dir "$rel" --version "$version")
cd "$tmp"
ANDROID_SIGNED=false "${gate[@]}" --mode smoke --finalize
if AMADEUS_REQUIRE_RELEASE_SIGNING=1 MACOS_SIGNED=true WINDOWS_SIGNED=true ANDROID_SIGNED=true \
    "${gate[@]}" --mode official >"$tmp/official.log" 2>&1; then
  echo "Official gate accepted public smoke key" >&2
  exit 1
fi
grep -F "Smoke/debug Android certificate forbidden" "$tmp/official.log"
echo "Real smoke key accepted in smoke and rejected in official mode"
