package advisor

import "slices"

// HighBand fits two one-dimensional clusters by finding the minimum total
// within-group squared error. A weak separation or a tiny sample is not a signal.
func HighBand(facts []Fact) int64 {
	var values []int64
	for _, f := range facts {
		if f.Queries > 0 {
			values = append(values, f.Queries)
		}
	}
	if len(values) < 4 {
		return 0
	}
	slices.Sort(values)
	var sum float64
	for _, v := range values {
		sum += float64(v)
	}
	var best, partial float64
	var threshold int64
	for i, v := range values[:len(values)-1] {
		partial += float64(v)
		if values[i+1] == v {
			continue
		}
		left, right := float64(i+1), float64(len(values)-i-1)
		lo, hi := partial/left, (sum-partial)/right
		// Maximizing between-cluster variance minimizes the residual variance.
		score := left * right * (hi - lo) * (hi - lo)
		if score > best {
			best = score
			threshold = 0
			if hi >= 2*lo {
				threshold = values[i+1]
			}
		}
	}
	return threshold
}
