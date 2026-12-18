#ifndef LAN_STEWARD_SESSION_H
#define LAN_STEWARD_SESSION_H

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

enum { LS_MAX_HITS = 500, LS_MAX_SECONDS = 90 };

typedef struct {
    int64_t ids[LS_MAX_HITS];
    size_t count;
    unsigned seconds;
    bool paid;
} ls_interval;

typedef struct {
    ls_interval older, last;
} ls_history;

enum ls_error { LS_OK, LS_SECONDS, LS_COUNT, LS_ID, LS_DUPLICATE };

typedef struct {
    ls_history next;
    unsigned added;
    enum ls_error error;
} ls_result;

// Inputs are sorted and unique, so both cursors only advance.
static bool ls_intersects(const ls_interval *a, const ls_interval *b) {
    size_t i = 0, j = 0;
    while (i < a->count && j < b->count) {
        if (a->ids[i] == b->ids[j]) return true;
        if (a->ids[i] < b->ids[j]) i++;
        else j++;
    }
    return false;
}

// A stable byte pass keeps the work linear even for adversarial IDs. All
// storage is bounded and local. No pointer into the input survives the call.
static ls_result ls_step(ls_history h, int64_t seconds, const int64_t *hits, size_t count) {
    if (seconds < 1 || seconds > LS_MAX_SECONDS)
        return (ls_result){.error = LS_SECONDS};
    if (count > LS_MAX_HITS || (count && !hits) ||
        h.last.count > LS_MAX_HITS || h.older.count > LS_MAX_HITS)
        return (ls_result){.error = LS_COUNT};

    ls_interval now = {.seconds = (unsigned)seconds, .count = count};
    for (size_t i = 0; i < count; i++) {
        if (hits[i] <= 0) return (ls_result){.error = LS_ID};
        now.ids[i] = hits[i];
    }
    if (count > 1) {
        int64_t scratch[LS_MAX_HITS];
        for (unsigned shift = 0; shift < 64; shift += 8) {
            const int64_t *from = (shift & 8) ? scratch : now.ids;
            int64_t *to = (shift & 8) ? now.ids : scratch;
            size_t offsets[257] = {0};
            for (size_t i = 0; i < count; i++)
                offsets[1 + (((uint64_t)from[i] >> shift) & 255)]++;
            for (size_t i = 1; i < 256; i++)
                offsets[i] += offsets[i - 1];
            for (size_t i = 0; i < count; i++)
                to[offsets[((uint64_t)from[i] >> shift) & 255]++] = from[i];
        }
        for (size_t i = 1; i < count; i++)
            if (now.ids[i] == now.ids[i - 1])
                return (ls_result){.error = LS_DUPLICATE};
    }

    // A repeated ID can bridge one quiet interval. If it was also present
    // last time, older has already been paid. Union across concurrent apps.
    const bool bridge = ls_intersects(&now, &h.older);
    now.paid = bridge || ls_intersects(&now, &h.last);
    const unsigned added = (now.paid ? now.seconds : 0)
        + (now.paid && !h.last.paid ? h.last.seconds : 0)
        + (bridge && !h.older.paid ? h.older.seconds : 0);
    ls_interval last = h.last;
    last.paid = last.paid || now.paid;
    return (ls_result){.next = {last, now}, .added = added, .error = LS_OK};
}

#endif
