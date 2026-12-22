package me.czx.ikuainexus.lab;

import android.app.AppOpsManager;
import android.app.KeyguardManager;
import android.app.usage.UsageEvents.Event;
import android.app.usage.UsageStatsManager;
import android.content.Context;
import android.content.Intent;
import android.content.pm.ActivityInfo;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.ResolveInfo;
import android.app.AlertDialog;
import android.os.Bundle;
import android.os.PowerManager;
import android.os.Process;
import android.os.UserManager;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;

import org.junit.Before;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.shadow.api.Shadow;
import org.robolectric.shadows.ShadowAppOpsManager;
import org.robolectric.shadows.ShadowKeyguardManager;
import org.robolectric.shadows.ShadowPowerManager;
import org.robolectric.shadows.ShadowPackageManager;
import org.robolectric.shadows.ShadowActivity;
import org.robolectric.shadows.ShadowAlertDialog;
import org.robolectric.android.controller.ActivityController;
import org.robolectric.shadows.ShadowSystemClock;
import org.robolectric.shadows.ShadowUsageStatsManager;
import org.robolectric.shadows.ShadowUserManager;

import java.time.Duration;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.assertThrows;
import static org.junit.Assert.assertTrue;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35, manifest = Config.NONE)
public final class TrialMeterTest {
    private static final String VIDEO = "fixture.player";
    private Context context;
    private ShadowUsageStatsManager feed;
    private ShadowKeyguardManager keyguard;

    @Before public void setup() {
        context = RuntimeEnvironment.getApplication();
        feed = Shadow.extract(context.getSystemService(UsageStatsManager.class));
        keyguard = Shadow.extract(context.getSystemService(KeyguardManager.class));
        Shadow.<ShadowUserManager>extract(context.getSystemService(UserManager.class)).setUserUnlocked(true);
        Shadow.<ShadowPowerManager>extract(context.getSystemService(PowerManager.class)).setIsInteractive(true);
        keyguard.setKeyguardLocked(false);
        permission(AppOpsManager.MODE_ALLOWED);
    }

    private void permission(int mode) {
        Shadow.<ShadowAppOpsManager>extract(context.getSystemService(AppOpsManager.class))
                .setMode(AppOpsManager.OPSTR_GET_USAGE_STATS, Process.myUid(), context.getPackageName(), mode);
    }

    private void event(long time, int type) {
        feed.addEvent(ShadowUsageStatsManager.EventBuilder.buildEvent().setTimeStamp(time)
                .setEventType(type).setPackage(VIDEO).setClass("Player").build());
    }

    // Robolectric advances Android elapsed time but the JVM wall clock runs in
    // real time. Recreate the matching simulated start timestamp explicitly.
    private TrialMeter elapsedTrial(long seconds) {
        TrialMeter trial = TrialMeter.begin(context, VIDEO);
        Bundle snapshot = trial.save();
        ShadowSystemClock.advanceBy(Duration.ofSeconds(seconds));
        snapshot.putLong("start", System.currentTimeMillis() - seconds * 1000L);
        return TrialMeter.restore(snapshot);
    }

    @Test public void rejectsWallClockJump() {
        TrialMeter trial = TrialMeter.begin(context, VIDEO);
        Bundle snapshot = trial.save();
        snapshot.putLong("start", System.currentTimeMillis() - 120000L);
        assertThrows(IllegalStateException.class, () -> TrialMeter.restore(snapshot).read(context));
    }

    @Test public void foregroundPauseAndReturnToTrial() {
        TrialMeter trial = elapsedTrial(605);
        long start = trial.save().getLong("start");
        event(start + 50, Event.ACTIVITY_RESUMED);
        event(start + 12050, Event.USER_INTERACTION);
        event(start + 600050, Event.ACTIVITY_PAUSED);
        assertEquals(600000L, trial.read(context));
        TrialMeter restored = TrialMeter.restore(trial.save());
        assertEquals(600000L, restored.read(context));
        assertEquals(605000L, restored.elapsedMillis());
        permission(AppOpsManager.MODE_IGNORED);
        assertThrows(SecurityException.class, () -> restored.read(context));
    }

    @Test public void stopsWhenHiddenOrLocked() {
        TrialMeter trial = elapsedTrial(600);
        long start = trial.save().getLong("start");
        event(start + 1, Event.ACTIVITY_RESUMED);
        event(start + 12001, Event.USER_INTERACTION);
        event(start + 120001, Event.ACTIVITY_PAUSED);
        event(start + 180001, Event.ACTIVITY_RESUMED);
        event(start + 300001, Event.KEYGUARD_SHOWN);
        event(start + 301001, Event.SCREEN_NON_INTERACTIVE);
        assertEquals(240000L, trial.read(context));
    }

    @Test public void requiresPermissionAndUnlockedStart() {
        keyguard.setKeyguardLocked(true);
        assertThrows(IllegalStateException.class, () -> TrialMeter.begin(context, VIDEO));
        keyguard.setKeyguardLocked(false);
        permission(AppOpsManager.MODE_ERRORED);
        assertThrows(SecurityException.class, () -> TrialMeter.begin(context, VIDEO));
    }

    private static TextView text(View view, String name) {
        if (view instanceof TextView && ((TextView) view).getText().toString().equals(name)) return (TextView) view;
        if (view instanceof ViewGroup) {
            ViewGroup group = (ViewGroup) view;
            for (int i = 0; i < group.getChildCount(); i++) {
                TextView found = text(group.getChildAt(i), name);
                if (found != null) return found;
            }
        }
        return null;
    }

    @Test public void selectStartPauseReturnStopAndClear() {
        PackageInfo info = new PackageInfo();
        info.packageName = VIDEO;
        info.applicationInfo = new ApplicationInfo();
        info.applicationInfo.packageName = VIDEO;
        info.applicationInfo.enabled = true;
        info.applicationInfo.nonLocalizedLabel = "Trial video";
        ActivityInfo player = new ActivityInfo();
        player.applicationInfo = info.applicationInfo;
        player.packageName = VIDEO;
        player.name = VIDEO + ".Player";
        player.enabled = true;
        player.exported = true;
        info.activities = new ActivityInfo[]{player};
        ResolveInfo entry = new ResolveInfo();
        entry.activityInfo = player;
        entry.nonLocalizedLabel = "Trial video";
        ShadowPackageManager pm = Shadow.extract(context.getPackageManager());
        pm.installPackage(info);
        Intent launcher = new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER);
        pm.addResolveInfoForIntent(launcher, entry);
        pm.addResolveInfoForIntent(new Intent(launcher).setPackage(VIDEO),entry);
        ActivityController<TrialActivity> controller = Robolectric.buildActivity(TrialActivity.class).setup();
        TrialActivity screen = controller.get();
        View root = screen.getWindow().getDecorView();
        assertTrue(text(root,"选择应用").performClick());
        AlertDialog chooser = ShadowAlertDialog.getLatestAlertDialog();
        assertNotNull(chooser);
        int index = -1;
        for (int i = 0; i < chooser.getListView().getCount(); i++) {
            if (chooser.getListView().getItemAtPosition(i).toString().contains(VIDEO)) index = i;
        }
        assertTrue(index >= 0);
        chooser.getListView().performItemClick(null, index, index);
        assertTrue(text(root,"开始核对").isEnabled());
        assertTrue(text(root,"开始核对").performClick());
        Intent launched = Shadow.<ShadowActivity>extract(screen).getNextStartedActivity();
        assertNotNull(launched);
        assertEquals(VIDEO, launched.getComponent().getPackageName());
        assertNotNull(text(root,"核对中"));
        controller.pause().stop();
        Bundle snapshot = new Bundle();
        controller.saveInstanceState(snapshot);
        Bundle active = snapshot.getBundle("session");
        long start = System.currentTimeMillis() - 61000;
        active.putLong("start",start);
        event(start + 1, Event.ACTIVITY_RESUMED);
        event(start + 12001, Event.USER_INTERACTION);
        event(start + 60001, Event.ACTIVITY_PAUSED);
        ShadowSystemClock.advanceBy(Duration.ofSeconds(61));
        controller.destroy();
        TrialActivity resumed = Robolectric.buildActivity(TrialActivity.class).setup(snapshot).get();
        root = resumed.getWindow().getDecorView();
        assertNotNull(text(root,"01:00"));
        assertTrue(text(root,"停止核对").performClick());
        assertNotNull(text(root,"已停止"));
        assertTrue(text(root,"清除").performClick());
        assertNotNull(text(root,"待选择"));
        assertFalse(text(root,"开始核对").isEnabled());
    }

    @Test public void noAutomaticCollectionOnStartup() {
        permission(AppOpsManager.MODE_IGNORED);
        TrialActivity screen = Robolectric.buildActivity(TrialActivity.class).setup().get();
        View root = screen.getWindow().getDecorView();
        assertNotNull(text(root, "待授权"));
        assertFalse(text(root,"开始核对").isEnabled());
        assertTrue(text(root, "打开授权设置").isEnabled());
        assertTrue(text(root,"清除").performClick());
        assertNotNull(text(root,"00:00"));
        assertNotNull(text(root,"视频暂停也计时，息屏、锁屏或切到后台停表。"));
    }
}
