package session

import (
	"math"
	"slices"
	"testing"
)

func TestSessionReplay(t *testing.T) {
	if !Available() {
		if _, n, err := Step(History{}, 60, []int64{1}); err == nil || n != 0 {
			t.Fatal("unavailable engine must reject input")
		}
		return
	}

	var h History
	apply := func(seconds, want int64, ids ...int64) {
		t.Helper()
		original := slices.Clone(ids)
		next, added, err := Step(h, seconds, ids)
		if err != nil || added != want || !slices.Equal(original, ids) {
			t.Fatalf("interval %d with %d IDs: added %d, want %d, error %v", seconds, len(ids), added, want, err)
		}
		h = next
	}
	apply(60, 0, 7)
	apply(61, 0, 8)
	apply(60, 181, 8, 7)
	apply(60, 60, 7, 8)
	apply(50, 0)
	apply(61, 111, 7)
	apply(90, 0)
	apply(90, 0)
	apply(90, 0, 7)
	apply(90, 0)
	apply(90, 270, 7)

	ids := make([]int64, 500)
	for i := range ids {
		ids[i] = math.MaxInt64 - int64(i)*0x01010101010101
	}
	apply(1, 0, ids...)
	apply(90, 91, math.MaxInt64)
	for _, invalid := range []struct {
		seconds int64
		hits    []int64
	}{
		{0, nil}, {91, nil}, {-1, nil}, {math.MaxInt64, nil},
		{1, []int64{0}}, {1, []int64{-1}}, {60, []int64{17, 9, 17}},
		{90, append(ids, 5)},
	} {
		if next, n, err := Step(h, invalid.seconds, invalid.hits); err == nil || n != 0 || next != h {
			t.Fatal("invalid observation changed the session")
		}
	}
}
