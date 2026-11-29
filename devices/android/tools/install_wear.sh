#!/bin/sh
# Build the watch app (devices/android/wear) and install it on a Wear OS watch over Wi-Fi ADB.
#
#   devices/android/tools/install_wear.sh <watch address:port> [--pair <address:port> <code>]
#
# The watch is a remote of the phone app: install the phone app first (install_phone.sh). The
# Data Layer connects only apps with the same package name (dev.jarvis.phone) and signing key, so
# build both on this computer: debug builds are signed with its ~/.android/debug.keystore.
#
# On the watch: Settings > About watch > Software, tap the software version seven times; then
# Settings > Developer options: "ADB debugging" and "Wireless debugging" on, the watch on the
# same Wi-Fi as this computer. Wireless debugging shows the address and port to connect to;
# "Pair new device" shows another address:port and a code for --pair (once per computer).
# Environment: ANDROID_HOME (default E:\Android\sdk), JAVA_HOME_17: a JDK 17 (default E:\Android\jdk17),
# SKIP_BUILD=1 to install the last build.
set -e
target='' pair='' code=''
while [ $# -gt 0 ]; do
    case $1 in
    --pair) pair=$2 code=$3; shift 2 ;;
    *) target=$1 ;;
    esac
    shift
done
if [ -z "$target" ]; then
    echo "usage: $0 <watch address:port> [--pair <address:port> <code>]" >&2
    exit 2
fi
here=$(cd "$(dirname "$0")/.." && pwd)
export ANDROID_HOME=${ANDROID_HOME:-'E:\Android\sdk'}
export JAVA_HOME=${JAVA_HOME_17:-'E:\Android\jdk17'}
adb="$(cygpath -u "$ANDROID_HOME" 2>/dev/null || echo "$ANDROID_HOME")/platform-tools/adb"
pkg=dev.jarvis.phone

if [ -z "$SKIP_BUILD" ]; then
    (cd "$here" && ./gradlew --quiet :wear:assembleDebug)
fi
apk="$here/wear/build/outputs/apk/debug/wear-debug.apk"
apk=$(cygpath -w "$apk" 2>/dev/null || echo "$apk")

if [ -n "$pair" ]; then "$adb" pair "$pair" "$code"; fi
"$adb" connect "$target" >/dev/null
"$adb" -s "$target" install -r "$apk"
# the conversation heard on the watch needs its microphone; granted here, the app need not ask
"$adb" -s "$target" shell pm grant $pkg android.permission.RECORD_AUDIO
echo "Installed. On the watch: add the tile (swipe to the tiles, long press, +) or the"
echo "complication (long press the watch face, Customize) named Assistent."
