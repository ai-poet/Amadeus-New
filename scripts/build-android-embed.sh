#!/usr/bin/env bash
# CI and Release both stage the just-built AAR at Gradle's implementation(files(...)) path.
set -euo pipefail
cd "$(dirname "$0")/.."
python3 scripts/build_inputs.py fork
project=cmd/amadeus-nsgo
version=$(awk '/^version:/{print $2}' "$project/nsgo.yaml")
build=$(awk '/^build_number:/{print $2}' "$project/nsgo.yaml")
args=(-embed -target android_arm64 -release -channel "${1:?channel required}" -version "$version" -build-number "$build")
if [[ -n "${RELEASE_CHANNEL:-}" ]]; then
  args+=(-release-channel "$RELEASE_CHANNEL")
fi
aar="$project/dist/Amadeus-$version-android_arm64/Amadeus.aar"
rm -f "$aar"
(cd "$project" && go tool nsgo build "${args[@]}")
dest=android-host/app/libs/Amadeus.aar
mkdir -p "$(dirname "$dest")"
cp "$aar" "$dest"
python3 scripts/build_inputs.py aar "$dest"
