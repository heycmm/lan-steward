package me.czx.ikuainexus.lab;

import android.app.AppOpsManager;
import android.app.usage.UsageEvents.Event;
import android.app.usage.UsageStatsManager;
import android.content.Context;
import android.os.Process;
import android.os.UserManager;

import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.shadow.api.Shadow;
import org.robolectric.shadows.ShadowUserManager;
import org.robolectric.shadows.ShadowAppOpsManager;
import org.robolectric.annotation.Config;
import org.robolectric.shadows.ShadowUsageStatsManager;

import java.util.Collections;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertThrows;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35, manifest = Config.NONE)
public final class AndroidUsageTest {
    private static final long START = 1000000L;
    private static final String VIDEO = "lab.video";
    private Context context;
    private ShadowUsageStatsManager feed;

    @Before public void setup() {
        context = RuntimeEnvironment.getApplication();
        feed = Shadow.extract(context.getSystemService(UsageStatsManager.class));
        Shadow.<ShadowUserManager>extract(context.getSystemService(UserManager.class)).setUserUnlocked(true);
        permission(AppOpsManager.MODE_ALLOWED);
    }

    private void permission(int mode) {
        AppOpsManager ops = context.getSystemService(AppOpsManager.class);
        Shadow.<ShadowAppOpsManager>extract(ops).setMode(AppOpsManager.OPSTR_GET_USAGE_STATS, Process.myUid(),
                context.getPackageName(), mode);
    }

    private void event(long at, int type, String app) {
        feed.addEvent(ShadowUsageStatsManager.EventBuilder.buildEvent()
                .setTimeStamp(START + at).setEventType(type).setPackage(app).setClass("Player").build());
    }

    private long duration(long end) {
        return AndroidUsage.milliseconds(context, Collections.singleton(VIDEO), START, START + end);
    }

    private void ready() {
        event(0, Event.SCREEN_INTERACTIVE, "android");
        event(1, Event.KEYGUARD_HIDDEN, "android");
        event(2, Event.ACTIVITY_RESUMED, VIDEO);
    }

    @Test public void controlledApplicationWithNoNetwork() {
        ready();
        event(5500, Event.ACTIVITY_RESUMED, "lab.unrelated");
        event(5900, Event.ACTIVITY_PAUSED, "lab.unrelated");
        assertEquals(600000, duration(600002));
    }

    @Test public void playerPauseKeepsCountingWhileActivityRemainsResumed() {
        ready();
        // The pause tap is an interaction. It does not pause the activity.
        event(12002, Event.USER_INTERACTION, VIDEO);
        assertEquals(12000, duration(12002));
        assertEquals(600000, duration(600002));
    }

    @Test public void pausedPlayerCountsUntilBackgroundAndAgainUntilLock() {
        ready();
        event(12002, Event.USER_INTERACTION, VIDEO);
        event(120002, Event.ACTIVITY_PAUSED, VIDEO);
        event(180002, Event.ACTIVITY_RESUMED, VIDEO);
        event(300002, Event.KEYGUARD_SHOWN, "android");
        event(301002, Event.SCREEN_NON_INTERACTIVE, "android");
        assertEquals(120000, duration(180002));
        assertEquals(240000, duration(600002));
    }

    @Test public void backgroundAndLockAreExcluded() {
        ready();
        event(90002, Event.ACTIVITY_PAUSED, VIDEO);
        event(120002, Event.ACTIVITY_RESUMED, VIDEO);
        event(210002, Event.SCREEN_NON_INTERACTIVE, "android");
        event(211002, Event.KEYGUARD_SHOWN, "android");
        event(250002, Event.SCREEN_INTERACTIVE, "android");
        event(260002, Event.KEYGUARD_HIDDEN, "android");
        event(380002, Event.ACTIVITY_STOPPED, VIDEO);
        event(450002, Event.ACTIVITY_RESUMED, VIDEO);
        assertEquals(600000, duration(750002));
    }

    @Test public void missingScreenContextIsNotImputed() {
        event(0, Event.ACTIVITY_RESUMED, VIDEO);
        assertEquals(0, duration(600000));
    }

    @Test public void foregroundServiceAndBackgroundOnlyDoNotCount() {
        event(0, Event.SCREEN_INTERACTIVE, "android");
        event(1, Event.KEYGUARD_HIDDEN, "android");
        event(2, Event.FOREGROUND_SERVICE_START, VIDEO);
        event(3, Event.ACTIVITY_RESUMED, "lab.unrelated");
        assertEquals(0, duration(600000));
    }

    @Test public void permissionRevocationStopsAccess() {
        ready();
        permission(AppOpsManager.MODE_IGNORED);
        assertThrows(SecurityException.class, () -> duration(600002));
    }

    @Test public void lockedProfileIsUnavailable() {
        ready();
        Shadow.<ShadowUserManager>extract(context.getSystemService(UserManager.class)).setUserUnlocked(false);
        assertThrows(IllegalStateException.class, () -> duration(600002));
    }
}
