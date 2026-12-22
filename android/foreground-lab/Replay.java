package me.czx.ikuainexus.lab;

import static me.czx.ikuainexus.lab.Foreground.Event.activity;
import static me.czx.ikuainexus.lab.Foreground.Event.device;
import static me.czx.ikuainexus.lab.Foreground.Kind.*;

import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import me.czx.ikuainexus.lab.Foreground.Clip;
import me.czx.ikuainexus.lab.Foreground.Event;

/**
 * Synthetic traces only. No Android permissions, network access or real app identifiers.
 * Compile with javac --release 8 -d classes Foreground.java Replay.java and run
 * java -cp classes me.czx.ikuainexus.lab.Replay with stdout and stderr separate.
 * Stdout contains the quota fixtures. Stderr reports scenario checks.
 */
public final class Replay {
    private Replay() {}

    private static List<Clip> check(String name, long end, long expected, Event... input) {
        Set<String> selected = new HashSet<>(Arrays.asList("a", "b"));
        List<Clip> clips = Foreground.replay(selected, Arrays.asList(input), end);
        long total = 0;
        long last = -1;
        for (Clip c : clips) {
            if (c.start <= last || c.start >= c.end || c.end > end) throw new AssertionError(name);
            total += c.end - c.start;
            last = c.end;
        }
        if (total != expected) throw new AssertionError(name + " expected " + expected + " got " + total);
        System.err.println(name + "," + end + "," + expected + "," + total + ",PASS");
        return clips;
    }

    private static void emit(String name, List<Clip> clips) {
        for (Clip clip : clips) System.out.println(name + "," + clip.start + "," + clip.end);
    }

    public static void main(String[] args) {
        Event on = device(0, SCREEN_INTERACTIVE);
        Event unlock = device(0, KEYGUARD_HIDDEN);
        Event first = activity(0, ACTIVITY_RESUMED, "a", "1");
        System.err.println("case,elapsed_ms,expected_ms,actual_ms,result");
        System.out.println("case,start_ms,end_ms");
        emit("continuous", check("continuous", 600000, 600000, on, unlock, first));
        emit("mixed", check("mixed", 750000, 600000, on, unlock, first,
                activity(90000, ACTIVITY_PAUSED, "a", "1"), activity(90000, ACTIVITY_RESUMED, "x", "1"),
                activity(120000, ACTIVITY_RESUMED, "a", "2"), device(210000, SCREEN_NON_INTERACTIVE),
                device(211000, KEYGUARD_SHOWN), activity(213000, ACTIVITY_STOPPED, "a", "2"),
                device(250000, SCREEN_INTERACTIVE), activity(255000, ACTIVITY_RESUMED, "b", "1"),
                device(260000, KEYGUARD_HIDDEN), activity(380000, ACTIVITY_PAUSED, "b", "1"),
                activity(450000, ACTIVITY_RESUMED, "a", "1"), activity(500000, ACTIVITY_RESUMED, "b", "1"),
                activity(510000, ACTIVITY_STOPPED, "a", "1"), activity(750000, ACTIVITY_STOPPED, "b", "1")));
        check("same_page_replay", 10000, 6000, on, unlock, first, first,
                activity(3000, ACTIVITY_RESUMED, "a", "2"), activity(3100, ACTIVITY_PAUSED, "a", "1"),
                activity(4000, ACTIVITY_PAUSED, "a", "2"), activity(4000, ACTIVITY_RESUMED, "a", "3"),
                activity(6000, ACTIVITY_STOPPED, "a", "3"));
        check("screen_and_lock", 60000, 16000, on, unlock, first, device(12000, SCREEN_NON_INTERACTIVE),
                device(12500, KEYGUARD_SHOWN), device(44000, SCREEN_INTERACTIVE), device(56000, KEYGUARD_HIDDEN));
        check("restart", 60000, 15000, on, unlock, first, device(10000, DEVICE_SHUTDOWN),
                activity(15000, ACTIVITY_RESUMED, "b", "1"), device(25000, DEVICE_STARTUP),
                device(30000, SCREEN_INTERACTIVE), device(31000, KEYGUARD_HIDDEN),
                activity(55000, ACTIVITY_RESUMED, "b", "1"));
        check("gap", 40000, 8000, on, unlock, first, device(3000, GAP), device(10000, SCREEN_INTERACTIVE),
                device(11000, KEYGUARD_HIDDEN), activity(35000, ACTIVITY_RESUMED, "b", "2"));
        check("subsecond", 2500, 1000, on, unlock, activity(750, ACTIVITY_RESUMED, "a", "1"),
                activity(1250, ACTIVITY_PAUSED, "a", "1"), activity(2000, ACTIVITY_RESUMED, "a", "1"));
        check("no_screen_evidence", 600000, 0, first);
        check("background_only", 600000, 0, on, unlock, activity(1, ACTIVITY_RESUMED, "x", "1"));
        check("same_prefetch_exit", 600000, 10000, on, unlock, first, activity(10000, ACTIVITY_PAUSED, "a", "1"));
        // Pausing the player at 12 s leaves the activity resumed. Only a
        // lifecycle transition, screen state or lock can end this interval.
        List<Clip> paused = check("paused_in_foreground", 600000, 600000, on, unlock, first);
        if (paused.size() != 1 || paused.get(0).start != 0 || paused.get(0).end != 600000) {
            throw new AssertionError("Player pause split the foreground interval");
        }
        emit("paused_in_foreground", paused);
        List<Clip> away = check("paused_then_background", 600000, 240000, on, unlock, first,
                activity(120000, ACTIVITY_PAUSED, "a", "1"),
                activity(180000, ACTIVITY_RESUMED, "a", "1"),
                device(300000, KEYGUARD_SHOWN), device(301000, SCREEN_NON_INTERACTIVE));
        if (away.size() != 2 || away.get(0).start != 0 || away.get(0).end != 120000
                || away.get(1).start != 180000 || away.get(1).end != 300000) {
            throw new AssertionError("Background or lock changed the expected foreground boundaries");
        }
        emit("paused_then_background", away);
        try {
            check("out_of_order", 20000, 0, on, unlock, first, device(12000, GAP), device(9000, KEYGUARD_SHOWN));
            throw new AssertionError("out-of-order event accepted");
        } catch (IllegalArgumentException expected) {
            System.err.println("out_of_order,20000,reject,reject,PASS");
        }
    }
}
