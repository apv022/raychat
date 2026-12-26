#!/usr/bin/env bash
# Builds Raychat for Android (android/build/raychat.apk) with no Gradle, like Sol's android/build.sh:
# the Go program (../cmd/raychat) is cross-compiled and shipped as lib/<abi>/libraychat.so (Android
# runs programs only from an app's native library directory), the Java is built with javac + d8,
# and the APK is packed with aapt2 and zipalign and signed with apksigner.
#
#   android/build.sh               build/raychat.apk for arm64-v8a and x86_64 (debug key)
#   ABIS=arm64-v8a android/build.sh   phones only (smaller)
#   RELEASE=1 android/build.sh     build/raychat-release.apk, arm64-v8a, signed with RAYCHAT_KEYSTORE /
#                                  RAYCHAT_KEY_ALIAS / RAYCHAT_KEYSTORE_PASS (environment only, never argv)
#
# Needs Sol's Android toolchain (JDK 17, build-tools 35.0.0, android-35) in TC, default
# ~/sol-mobile/.toolchain. No downloads.
set -euo pipefail
cd "$(dirname "$0")"
HERE=$PWD
TC=${TC:-$HOME/sol-mobile/.toolchain}
OUT=$HERE/build
BUILD_TOOLS=${BUILD_TOOLS:-35.0.0}
PLATFORM=${PLATFORM:-android-35}
MIN_SDK=26
TARGET_SDK=34
VERSION_NAME=${RAYCHAT_VERSION:-0.1.0-dev}
VERSION_CODE=${RAYCHAT_VERSION_CODE:-1}
RELEASE=${RELEASE:-}
if [ -n "$RELEASE" ]; then
  ABIS=${ABIS:-arm64-v8a}
  for v in RAYCHAT_KEYSTORE RAYCHAT_KEY_ALIAS RAYCHAT_KEYSTORE_PASS; do
    [ -n "${!v:-}" ] || { echo "RELEASE=1 needs $v (passwords by env only)" >&2; exit 1; }
  done
  APK=$OUT/raychat-release.apk
else
  ABIS=${ABIS:-"arm64-v8a x86_64"}
  APK=$OUT/raychat.apk
fi

export JAVA_HOME=$TC/jdk PATH=$TC/jdk/bin:$PATH
bt=$TC/sdk/build-tools/$BUILD_TOOLS
jar=$TC/sdk/platforms/$PLATFORM/android.jar
[ -x "$bt/aapt2" ] && [ -f "$jar" ] || { echo "toolchain not found in $TC (set TC=...)" >&2; exit 1; }
if [ -z "$RELEASE" ] && [ ! -f "$TC/raychat-debug.keystore" ]; then
  keytool -genkeypair -keystore "$TC/raychat-debug.keystore" -storepass android -keypass android -alias raychat-debug \
    -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=Raychat debug build" >/dev/null 2>&1
  chmod 600 "$TC/raychat-debug.keystore"
fi

rm -rf "$OUT/gen" "$OUT/classes" "$OUT/dex" "$OUT/lib" "$APK" && mkdir -p "$OUT/gen" "$OUT/classes" "$OUT/dex"

for abi in $ABIS; do
  # Go's android/amd64 needs cgo and the NDK, so the x86_64 build (emulator only) is a static
  # linux/amd64 program, which Android's kernel runs as is. Phones get the real android/arm64 build.
  case $abi in arm64-v8a) os=android; arch=arm64;; x86_64) os=linux; arch=amd64;; *) echo "unsupported ABI $abi" >&2; exit 1;; esac
  mkdir -p "$OUT/lib/$abi"
  (cd .. && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "$OUT/lib/$abi/libraychat.so" ./cmd/raychat)
done

"$bt/aapt2" compile --dir res -o "$OUT/res.zip"
"$bt/aapt2" link -o "$OUT/unsigned.apk" -I "$jar" --manifest AndroidManifest.xml --java "$OUT/gen" \
  --min-sdk-version $MIN_SDK --target-sdk-version $TARGET_SDK --version-name "$VERSION_NAME" --version-code "$VERSION_CODE" "$OUT/res.zip"
# Only official release builds request trust in the production channel.
channel=false
if [ -n "$RELEASE" ]; then channel=true; fi
printf 'package app.raychat; final class BuildConfig { static final boolean CHANNEL = %s; }\n' "$channel" >"$OUT/gen/BuildConfig.java"
javac -Xlint:all -Xlint:-options -Xlint:-deprecation -source 11 -target 11 -classpath "$jar" -d "$OUT/classes" $(find src "$OUT/gen" -name '*.java')
"$bt/d8" --lib "$jar" --min-api $MIN_SDK --release --output "$OUT/dex" $(find "$OUT/classes" -name '*.class')

(cd "$OUT/dex" && zip -q "$OUT/unsigned.apk" classes.dex)
(cd "$OUT" && zip -q "$OUT/unsigned.apk" $(for abi in $ABIS; do echo lib/$abi/libraychat.so; done))
"$bt/zipalign" -f -p 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"
if [ -n "$RELEASE" ]; then
  "$bt/apksigner" sign --ks "$RAYCHAT_KEYSTORE" --ks-pass env:RAYCHAT_KEYSTORE_PASS --key-pass env:RAYCHAT_KEYSTORE_PASS \
    --ks-key-alias "$RAYCHAT_KEY_ALIAS" --out "$APK" "$OUT/aligned.apk"
else
  "$bt/apksigner" sign --ks "$TC/raychat-debug.keystore" --ks-pass pass:android --key-pass pass:android \
    --out "$APK" "$OUT/aligned.apk"
fi
"$bt/apksigner" verify "$APK"
if [ -n "$RELEASE" ]; then
  cert=$("$bt/apksigner" verify --print-certs "$APK" | awk '/certificate SHA-256 digest:/ { print $NF }')
  [[ $cert =~ ^[0-9a-f]{64}$ ]] && grep -Fq "\"cert\": \"$cert\"" res/raw/sol_connect.json || {
    echo "APK signer does not match the declared Sol update identity" >&2
    exit 1
  }
fi
rm -f "$OUT/unsigned.apk" "$OUT/aligned.apk" "$OUT/res.zip" "$APK.idsig"
echo "built $APK ($(du -h "$APK" | cut -f1))"
