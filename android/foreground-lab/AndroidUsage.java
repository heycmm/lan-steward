package me.czx.ikuainexus.lab;

import android.app.AppOpsManager;
import android.app.usage.UsageEvents;
import android.app.usage.UsageStatsManager;
import android.content.Context;
import android.os.Process;
import android.os.UserManager;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.List;
import java.util.Set;

/**
 * API 29+ test adapter for a bounded observation with explicit initial events.
 * Missing initial screen, keyguard or foreground evidence earns no credit.
 * Only the cumulative duration leaves this adapter.
 */
final class AndroidUsage {
    private AndroidUsage() {}

    static long milliseconds(Context context, Set<String> selected, long start, long end) {
        return measure(context, selected, start, end, Collections.emptyList());
    }

    // Only call from an explicitly started trial that verified both states.
    static long fromUnlockedStart(Context context, String selected, long start, long end) {
        return measure(context, Collections.singleton(selected), start, end, Arrays.asList(
                Foreground.Event.device(0, Foreground.Kind.SCREEN_INTERACTIVE),
                Foreground.Event.device(0, Foreground.Kind.KEYGUARD_HIDDEN)));
    }

    static boolean authorized(Context context) {
        AppOpsManager ops = context.getSystemService(AppOpsManager.class);
        return ops != null && ops.unsafeCheckOpNoThrow(AppOpsManager.OPSTR_GET_USAGE_STATS,
                Process.myUid(), context.getPackageName()) == AppOpsManager.MODE_ALLOWED;
    }

    private static long measure(Context context, Set<String> selected, long start, long end,
            List<Foreground.Event> initial) {
        if (start < 0 || start >= end || selected.isEmpty()) {
            throw new IllegalArgumentException("Invalid interval or application scope");
        }
        if (!authorized(context)) {
            throw new SecurityException("Usage access has not been granted");
        }
        UserManager users = context.getSystemService(UserManager.class);
        if (users == null || !users.isUserUnlocked()) {
            throw new IllegalStateException("User is locked");
        }
        UsageStatsManager service = context.getSystemService(UsageStatsManager.class);
        if (service == null) throw new IllegalStateException("Usage statistics unavailable");
        UsageEvents cursor = service.queryEvents(start, end);
        if (cursor == null) throw new IllegalStateException("Missing usage history");
        List<Foreground.Event> events = new ArrayList<>(initial);
        UsageEvents.Event row = new UsageEvents.Event();
        while (cursor.hasNextEvent()) {
            if (!cursor.getNextEvent(row)) throw new IllegalStateException("Incomplete event stream");
            Foreground.Kind kind = kind(row.getEventType());
            if (kind == null) continue;
            long time = row.getTimeStamp() - start;
            switch (kind) {
                case ACTIVITY_RESUMED:
                case ACTIVITY_PAUSED:
                case ACTIVITY_STOPPED:
                    if (selected.contains(row.getPackageName())) {
                        events.add(Foreground.Event.activity(time, kind, row.getPackageName(), row.getClassName()));
                    }
                    break;
                default:
                    events.add(Foreground.Event.device(time, kind));
            }
        }
        long elapsed = 0;
        for (Foreground.Clip clip : Foreground.replay(selected, events, end - start)) {
            elapsed += clip.end - clip.start;
        }
        return elapsed;
    }

    private static Foreground.Kind kind(int type) {
        switch (type) {
            case UsageEvents.Event.ACTIVITY_RESUMED: return Foreground.Kind.ACTIVITY_RESUMED;
            case UsageEvents.Event.ACTIVITY_PAUSED: return Foreground.Kind.ACTIVITY_PAUSED;
            case UsageEvents.Event.ACTIVITY_STOPPED: return Foreground.Kind.ACTIVITY_STOPPED;
            case UsageEvents.Event.SCREEN_INTERACTIVE: return Foreground.Kind.SCREEN_INTERACTIVE;
            case UsageEvents.Event.SCREEN_NON_INTERACTIVE: return Foreground.Kind.SCREEN_NON_INTERACTIVE;
            case UsageEvents.Event.KEYGUARD_HIDDEN: return Foreground.Kind.KEYGUARD_HIDDEN;
            case UsageEvents.Event.KEYGUARD_SHOWN: return Foreground.Kind.KEYGUARD_SHOWN;
            case UsageEvents.Event.DEVICE_SHUTDOWN: return Foreground.Kind.DEVICE_SHUTDOWN;
            case UsageEvents.Event.DEVICE_STARTUP: return Foreground.Kind.DEVICE_STARTUP;
            default: return null;
        }
    }
}
