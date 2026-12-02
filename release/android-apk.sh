#!/bin/bash
# Builds the signed Android APK for sideloading from GitHub Releases.
#
#   ./release/android-apk.sh
#
# Signs with the release key described by ~/.config/mytunes-android/signing.properties
# (storeFile, storePassword, keyAlias, keyPassword), or the file named by
# MYTUNES_ANDROID_SIGNING. Keep that key backed up: Android installs an update
# only when it is signed with the same key as the copy already installed.
#
# Writes build/myTunes-<version>.apk and its .sha256 next to it.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SIGNING="${MYTUNES_ANDROID_SIGNING:-$HOME/.config/mytunes-android/signing.properties}"
[ -f "$SIGNING" ] || { echo "no signing file at $SIGNING" >&2; exit 1; }

export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
BUILD_TOOLS="$(ls -d "$ANDROID_HOME"/build-tools/* | sort -V | tail -1)"

cd "$ROOT/android"
./gradlew --console=plain -q clean lintRelease assembleRelease -Pmytunes.signing="$SIGNING"

VERSION=$(sed -n 's/.*versionName = "\(.*\)".*/\1/p' app/build.gradle.kts)
OUT="$ROOT/build/myTunes-$VERSION.apk"
mkdir -p "$ROOT/build"
cp app/build/outputs/apk/release/app-release.apk "$OUT"

echo "==> Verifying the signature"
"$BUILD_TOOLS/apksigner" verify --print-certs "$OUT" | grep -E "Signer.*certificate (DN|SHA-256)"
(cd "$ROOT/build" && shasum -a 256 "$(basename "$OUT")" > "$(basename "$OUT").sha256")
echo "==> $OUT ($(du -h "$OUT" | cut -f1))"
cat "$OUT.sha256"
