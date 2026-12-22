package me.czx.ikuainexus.lab;

import android.app.KeyguardManager;
import android.content.Context;
import android.os.Bundle;
import android.os.PowerManager;
import android.os.SystemClock;

/** A single opt-in, on-device comparison. Never backfill across clock changes. */
final class TrialMeter {
    private final String selected;
    private final long start;
    private final long bootMillis;

    private TrialMeter(String selected, long start, long bootMillis) {
        if (selected == null || selected.isEmpty() || start <= 0 || bootMillis < 0) {
            throw new IllegalStateException("本次记录不完整，请重新开始");
        }
        this.selected = selected;
        this.start = start;
        this.bootMillis = bootMillis;
    }

    static boolean authorized(Context context) {
        return AndroidUsage.authorized(context);
    }

    static TrialMeter begin(Context context, String packageName) {
        if (!authorized(context)) throw new SecurityException("请先授权使用情况访问");
        PowerManager screen = context.getSystemService(PowerManager.class);
        KeyguardManager lock = context.getSystemService(KeyguardManager.class);
        if (screen == null || !screen.isInteractive() || lock == null || lock.isKeyguardLocked()) {
            throw new IllegalStateException("请亮屏解锁后开始核对");
        }
        if (context.getPackageName().equals(packageName)) {
            throw new IllegalStateException("请选择要核对的其他应用");
        }
        return new TrialMeter(packageName, System.currentTimeMillis(), SystemClock.elapsedRealtime());
    }

    long elapsedMillis() {
        long elapsed = SystemClock.elapsedRealtime() - bootMillis;
        long wall = System.currentTimeMillis() - start;
        if (elapsed < 0 || wall < 0 || Math.abs(wall - elapsed) > 2000) {
            throw new IllegalStateException("系统时间发生变化，请重新开始");
        }
        if (elapsed > 86400000L) throw new IllegalStateException("核对已超过一天，请重新开始");
        return elapsed;
    }

    long read(Context context) {
        if (!authorized(context)) throw new SecurityException("使用情况访问权限已关闭");
        long elapsed = elapsedMillis();
        if (elapsed == 0) return 0;
        try {
            return AndroidUsage.fromUnlockedStart(context, selected, start, start + elapsed);
        } catch (IllegalArgumentException e) {
            throw new IllegalStateException("系统使用记录不连续，请重新开始", e);
        }
    }

    Bundle save() {
        Bundle state = new Bundle();
        state.putString("selected", selected);
        state.putLong("start", start);
        state.putLong("bootMillis", bootMillis);
        return state;
    }

    static TrialMeter restore(Bundle state) {
        return new TrialMeter(state.getString("selected"), state.getLong("start"),
                state.getLong("bootMillis", -1));
    }
}
