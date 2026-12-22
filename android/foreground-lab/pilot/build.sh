#!/bin/sh
# Build an unsigned local-only pilot. Keep signing material off the builder.
set -eu
: "${ANDROID_HOME:?Android SDK required}"
output=$(mktemp -d)
trap 'rm -rf "$output"' EXIT
platform="$ANDROID_HOME/platforms/android-35/android.jar"
test -s "$platform"
mkdir -p "$output/classes" "$output/dex"
aapt2 compile --dir pilot/res -o "$output/resources.zip"
aapt2 link -I "$platform" --manifest pilot/AndroidManifest.xml -o "$output/main.apk" "$output/resources.zip"
javac -encoding UTF-8 --release 8 -Xlint:-options -classpath "$platform" -d "$output/classes" \
    AndroidUsage.java Foreground.java pilot/TrialMeter.java pilot/TrialActivity.java
jar cf "$output/classes.jar" -C "$output/classes" .
d8 --release --min-api 29 --lib "$platform" --output "$output/dex" "$output/classes.jar"
jar uf "$output/main.apk" -C "$output/dex" classes.dex
zipalign -f 4 "$output/main.apk" "$output/aligned.apk"
zipalign -c 4 "$output/aligned.apk"
aapt dump badging "$output/aligned.apk" |grep -E '^(package:|sdkVersion:|application-label:|launchable-activity:|targetSdkVersion:)'
aapt dump permissions "$output/aligned.apk" > "$output/permissions"
cat "$output/permissions"
test "$(grep -c 'uses-permission:' "$output/permissions")" -eq 1
grep -Fq 'android.permission.PACKAGE_USAGE_STATS' "$output/permissions"
cp "$output/aligned.apk" trial-unsigned.apk

