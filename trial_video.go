package main

import (
	"math"
	"slices"
)

type gapMode struct {
	mean, variance, weight float64
}

func (g gapMode) logDensity(x float64) float64 {
	d := x - g.mean
	return math.Log(g.weight) - (math.Log(g.variance)+d*d/g.variance)/2
}

func sortedMedian(values []float64) float64 {
	n := len(values)
	return (values[(n-1)/2] + values[n/2]) / 2
}

// One-sided Hampel fence on prior gaps only. Allow one sampling tick
// of jitter even when the player fetches on a perfectly fixed cadence.
func gapBounds(gaps []int64) (float64, float64) {
	x := make([]float64, len(gaps))
	for i, gap := range gaps {
		x[i] = float64(gap)
	}
	slices.Sort(x)
	median := sortedMedian(x)
	// With two alternating cadences the MAD may be zero on odd samples.
	// Do not call a longer cycle rare unless at least two thirds are shorter.
	frequent := x[len(x)-1-len(x)/3]
	for i, value := range x {
		x[i] = math.Abs(value - median)
	}
	slices.Sort(x)
	// A learned break cannot split a single throttled download window.
	return median, max(videoBurstWindow, frequent+1, median+3*1.4826*sortedMedian(x))
}

// Separate within-session and between-session gaps on a log scale. Fit
// only prior observations. Reject small, overlapping or collapsed modes.
func sessionCutoff(gaps []int64, limit int64) (int64, bool) {
	if len(gaps) < 12 {
		return limit, false
	}
	x := make([]float64, len(gaps))
	for i, gap := range gaps {
		x[i] = math.Log(float64(gap))
	}
	slices.Sort(x)
	lo := gapMode{x[2], 0.5, 0.5}
	hi := gapMode{x[len(x)-3], 0.5, 0.5}
	for range 16 {
		var mass, sum, square [2]float64
		for _, v := range x {
			p := 1 / (1 + math.Exp(hi.logDensity(v)-lo.logDensity(v)))
			for j, w := range [2]float64{p, 1 - p} {
				mass[j] += w
				sum[j] += w * v
				square[j] += w * v * v
			}
		}
		for j, mode := range []*gapMode{&lo, &hi} {
			if mass[j] < 2.5 {
				return limit, false
			}
			mode.weight = mass[j] / float64(len(x))
			mode.mean = sum[j] / mass[j]
			mode.variance = max(0.04, square[j]/mass[j]-mode.mean*mode.mean)
		}
	}
	if hi.mean-lo.mean < max(math.Log(2), 2*math.Sqrt(lo.variance+hi.variance)) ||
		lo.logDensity(lo.mean) <= hi.logDensity(lo.mean) || hi.logDensity(hi.mean) <= lo.logDensity(hi.mean) {
		return limit, false
	}
	a, b := lo.mean, hi.mean
	for range 16 {
		mid := (a + b) / 2
		if lo.logDensity(mid) > hi.logDensity(mid) {
			a = mid
		} else {
			b = mid
		}
	}
	cutoff := int64(math.Round(math.Exp((a + b) / 2)))
	// Two common download cadences need not represent separate sessions.
	_, upper := gapBounds(gaps)
	if cutoff >= limit || float64(cutoff) < upper {
		return limit, false
	}
	return cutoff, true
}

type trialVideo struct {
	first, last, bytes int64
	buffer             float64
	gaps               [24]int64
	count              int
	rates              [9]int64
	samples            int
	cutoff             int64
	learned            bool
	fraction           float64
}

// Inter-burst rates approximate consumption, not the encoded bitrate.
// Keep cold start explicit and bound the influence of both stalls and
// multi-megabyte preloads. Never use the next burst to fund an earlier gap.
func (v trialVideo) rate() int64 {
	if v.samples < 3 {
		return 128 << 10
	}
	rates := v.rates[:v.samples]
	slices.Sort(rates)
	// Low-resolution streams can consume less than 32 KiB/s. Keep a
	// floor even after learning so sparse transfers cannot fund long gaps.
	return max(16<<10, rates[len(rates)/2])
}

// A second burst closes a known gap. Shorter downloads in other cycles
// should not discount a regular interval that the old buffer can cover.
// A late return only supports a conservative prefix of a typical cycle.
func (v trialVideo) expected(span int64) float64 {
	seconds := min(span-1, int64(v.buffer))
	if seconds == 0 {
		return 0
	}
	// Use three recent pairs for pacing. Interleaved audio and video can
	// alternate, and earlier network conditions need not persist for all
	// 24 observations used to separate sessions.
	prior := make([]int64, 0, 6)
	for _, gap := range v.gaps[:v.count] {
		if gap <= v.cutoff {
			prior = append(prior, gap)
			if len(prior) == cap(prior) {
				break
			}
		}
	}
	if len(prior) >= 3 {
		median, upper := gapBounds(prior)
		if float64(span) <= upper {
			return float64(seconds)
		}
		seconds = min(seconds, int64(median)-1)
	} else if slices.Contains(prior, span) {
		return float64(seconds)
	}
	var sum float64
	for t := int64(1); t <= seconds; t++ {
		sum += 10 / float64(10+t)
	}
	return sum
}

// Coalesce adjacent download seconds. Consume the old buffer before
// refilling it and credit only an interval closed by a second strong burst.
func (v trialVideo) burst(at, bytes, limit int64) (trialVideo, int64) {
	span := at - v.last
	var extra int64
	var remaining float64
	if v.last > 0 && span > 0 && span <= limit && span <= v.cutoff {
		remaining = max(0, v.buffer-float64(span))
		expected := v.fraction + v.expected(span)
		extra = int64(expected)
		v.fraction = expected - float64(extra)
		if span > 1 {
			// A complete ON/OFF cycle starts at the first download second.
			// Only its idle suffix is eligible for retrospective credit.
			copy(v.rates[1:], v.rates[:])
			v.rates[0] = v.bytes / (at - v.first)
			v.samples = min(len(v.rates), v.samples+1)
		}
	} else {
		v.fraction = 0
	}
	if v.last > 0 && span > 1 {
		copy(v.gaps[1:], v.gaps[:])
		v.gaps[0] = span
		v.count = min(len(v.gaps), v.count+1)
		v.cutoff, v.learned = sessionCutoff(v.gaps[:v.count], limit)
	} else if v.last == 0 {
		v.cutoff = limit
	}
	if v.last > 0 && span == 1 {
		v.bytes += bytes
	} else {
		v.first, v.bytes = at, bytes
	}
	v.last = at
	v.buffer = min(float64(limit), remaining+float64(bytes)/float64(v.rate()))
	return v, extra
}
