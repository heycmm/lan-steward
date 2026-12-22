package me.czx.ikuainexus.lab;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;

/**
 * Offline replay of an ordered, locally supplied event stream. This measures
 * selected foreground activities. Playback, attention and traffic are unknown.
 * Supply trusted initial screen, keyguard and activity events at time zero.
 * Insert GAP at the first untrusted instant, including permission revocation.
 * Each concurrently resumed activity needs a stable identifier within its app.
 */
public final class Foreground {
    private Foreground() {}

    public enum Kind {
        ACTIVITY_RESUMED, ACTIVITY_PAUSED, ACTIVITY_STOPPED,
        SCREEN_INTERACTIVE, SCREEN_NON_INTERACTIVE, KEYGUARD_HIDDEN, KEYGUARD_SHOWN,
        DEVICE_SHUTDOWN, DEVICE_STARTUP, GAP
    }

    public static final class Event {
        public final long at;
        public final Kind kind;
        private final String app;
        private final String page;

        private Event(long at, Kind kind, String app, String page) {
            this.at = at;
            this.kind = Objects.requireNonNull(kind);
            this.app = app;
            this.page = page;
        }

        public static Event activity(long at, Kind kind, String app, String page) {
            if (!lifecycle(kind) || app == null || app.isEmpty() || page == null || page.isEmpty()) {
                throw new IllegalArgumentException("An activity needs both application and page identifiers");
            }
            return new Event(at, kind, app, page);
        }

        public static Event device(long at, Kind kind) {
            if (lifecycle(kind)) throw new IllegalArgumentException("Expected a device event");
            return new Event(at, kind, "", "");
        }

        private static boolean lifecycle(Kind kind) {
            return kind == Kind.ACTIVITY_RESUMED || kind == Kind.ACTIVITY_PAUSED || kind == Kind.ACTIVITY_STOPPED;
        }
    }

    /** Half-open milliseconds, relative to the start of this replay. */
    public static final class Clip {
        public final long start;
        public final long end;

        private Clip(long start, long end) {
            this.start = start;
            this.end = end;
        }
    }

    public static List<Clip> replay(Set<String> selected, List<Event> events, long observedUntil) {
        if (observedUntil < 0 || selected.isEmpty()) throw new IllegalArgumentException("Invalid replay bounds or scope");
        List<Clip> clips = new ArrayList<>();
        Set<List<String>> resumed = new HashSet<>();
        boolean interactive = false;
        boolean unlocked = false;
        boolean running = true;
        long at = 0;
        long start = -1;
        for (Event event : events) {
            if (event.at < at || event.at > observedUntil) {
                throw new IllegalArgumentException("Event time outside ordered observation window");
            }
            at = event.at;
            if (!running && event.kind != Kind.DEVICE_STARTUP) continue;
            switch (event.kind) {
                case ACTIVITY_RESUMED:
                    if (selected.contains(event.app)) resumed.add(Arrays.asList(event.app, event.page));
                    break;
                case ACTIVITY_PAUSED:
                case ACTIVITY_STOPPED:
                    resumed.remove(Arrays.asList(event.app, event.page));
                    break;
                case SCREEN_INTERACTIVE: interactive = true; break;
                case SCREEN_NON_INTERACTIVE: interactive = false; break;
                case KEYGUARD_HIDDEN: unlocked = true; break;
                case KEYGUARD_SHOWN: unlocked = false; break;
                case DEVICE_SHUTDOWN:
                case DEVICE_STARTUP:
                case GAP:
                    running = event.kind != Kind.DEVICE_SHUTDOWN;
                    interactive = false;
                    unlocked = false;
                    resumed.clear();
                    break;
            }
            boolean visible = interactive && unlocked && !resumed.isEmpty();
            if (visible && start < 0) {
                start = at;
                int last = clips.size() - 1;
                if (last >= 0 && clips.get(last).end == at) start = clips.remove(last).start;
            } else if (!visible && start >= 0) {
                if (start < at) clips.add(new Clip(start, at));
                start = -1;
            }
        }
        if (start >= 0 && start < observedUntil) clips.add(new Clip(start, observedUntil));
        return Collections.unmodifiableList(clips);
    }
}
