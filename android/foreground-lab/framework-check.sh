#!/bin/sh
# Run mvn test with Android SDK 35 installed. Only use the dependencies
# selected by this project. The simulated user and activity data stay local.
set -eu
: "${ANDROID_HOME:?Android SDK required}"
: "${1:?Missing Maven test classpath}"
sdk="$ANDROID_HOME/platforms/android-35/android.jar"
test -s "$sdk"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/classes" "$work/sdk"
printf '%s\n' "$@" | tr ':' '\n' | awk '!seen[$0]++' > "$work/classpath"
libs="$work/classes"
while IFS= read -r item; do
    case "$item" in
        */android-all-instrumented-*.jar)
            ln -s "$item" "$work/sdk/"
            ;;
        *.aar)
            dest="$work/$(basename "$item" .aar)"
            mkdir -p "$dest"
            (cd "$dest" && jar xf "$item" classes.jar)
            libs="$libs:$dest/classes.jar"
            ;;
        *.jar) libs="$libs:$item" ;;
    esac
done < "$work/classpath"
test -s "$work/sdk/android-all-instrumented-15-robolectric-12650502-i7.jar"
javac -encoding UTF-8 --release 8 -Xlint:-options -classpath "$work/classes:$sdk:$libs" -d "$work/classes" \
    Foreground.java AndroidUsage.java Replay.java AndroidUsageTest.java pilot/TrialMeter.java pilot/TrialMeterTest.java pilot/TrialActivity.java
java -ea -cp "$work/classes" me.czx.ikuainexus.lab.Replay
java -Xmx960m -ea -Drobolectric.offline=true -Drobolectric.dependency.dir="$work/sdk" \
    -Drobolectric.graphicsMode=LEGACY -classpath "$libs:$work/sdk/*" \
    org.junit.runner.JUnitCore me.czx.ikuainexus.lab.AndroidUsageTest me.czx.ikuainexus.lab.TrialMeterTest

