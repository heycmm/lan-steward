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
	return min(limit, int64(math.Round(math.Exp((a+b)/2)))), true
}

type trialVideo struct {
	last, bytes, buffer int64
	gaps                [24]int64
	count               int
	rates               [9]int64
	samples             int
	cutoff              int64
	learned             bool
	fraction            float64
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
	return max(32<<10, rates[len(rates)/2])
}

// Estimate E[min(watch time, available seconds)] from the survival curve
// of earlier within-session intervals. Sum each observation's contribution
// directly. Keep a ten-second half-survival prior only during cold start.
// Traffic gaps are proxies, not swipe labels.
func (v trialVideo) expected(seconds int64) float64 {
	var sum float64
	var total int
	for _, gap := range v.gaps[:v.count] {
		if gap <= v.cutoff {
			sum += float64(min(gap-1, seconds))
			total++
		}
	}
	if total < 3 {
		for t := int64(1); t <= seconds; t++ {
			sum += 10 / float64(10+t)
		}
		total++
	}
	return sum / float64(total)
}

// Coalesce adjacent download seconds. Consume the old buffer before
// refilling it and credit only an interval closed by a second strong burst.
func (v trialVideo) burst(at, bytes, limit int64) (trialVideo, int64) {
	span := at - v.last
	var extra, remaining int64
	if v.last > 0 && span > 0 && span <= limit && span <= v.cutoff {
		remaining = max(0, v.buffer-span)
		expected := v.fraction + v.expected(min(span-1, v.buffer))
		extra = int64(expected)
		v.fraction = expected - float64(extra)
		if span > 1 {
			copy(v.rates[1:], v.rates[:])
			v.rates[0] = v.bytes / span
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
	if span == 1 {
		v.bytes += bytes
	} else {
		v.bytes = bytes
	}
	v.last = at
	v.buffer = min(limit, remaining+bytes/v.rate())
	return v, extra
}
