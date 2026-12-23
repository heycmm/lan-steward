package main

import "math/rand/v2"

// Only features available from cumulative application and device counters.
// Counts include the current second. Share is a percentage, not a label.
type trialFeatures struct {
	bytes, peak, hits5, hits10, hits30, share int64
}

type predictors [6]int64

func (x trialFeatures) values() predictors {
	return predictors{x.bytes, x.peak, x.hits5, x.hits10, x.hits30, x.share}
}

type labeledWindow struct {
	x      predictors
	active bool
}

// Synthetic examples, deliberately including large isolated transfers,
// small interactive traffic, and competing downloads. No device identifiers,
// real foreground labels or accuracy claims. This model is comparison-only.
func trialExamples() []labeledWindow {
	return []labeledWindow{
		{predictors{80, 80, 1, 1, 2, 100}, false},
		{predictors{80, 120, 2, 3, 7, 99}, false},
		{predictors{200, 220, 5, 10, 30, 100}, false},
		{predictors{500, 800, 2, 3, 6, 10}, false},
		{predictors{1024, 1024, 1, 1, 1, 100}, false},
		{predictors{2048, 3072, 1, 2, 4, 95}, false},
		{predictors{4096, 4096, 1, 1, 2, 100}, false},
		{predictors{8192, 8192, 1, 1, 1, 50}, false},
		{predictors{16384, 16384, 1, 1, 1, 10}, false},
		{predictors{65536, 65536, 1, 1, 1, 2}, false},
		{predictors{500, 8192, 4, 6, 20, 1}, false},
		{predictors{1024, 1500, 5, 9, 25, 5}, false},
		{predictors{1024, 8192, 4, 8, 19, 90}, true},
		{predictors{2048, 4096, 5, 6, 18, 70}, true},
		{predictors{4096, 4096, 3, 4, 10, 85}, true},
		{predictors{8192, 8192, 2, 2, 2, 100}, true},
		{predictors{8192, 16384, 1, 3, 7, 60}, true},
		{predictors{16384, 16384, 2, 3, 6, 50}, true},
		{predictors{32768, 32768, 3, 3, 3, 90}, true},
		{predictors{32768, 65536, 4, 8, 19, 10}, true},
		{predictors{65536, 65536, 1, 1, 1, 100}, true},
		{predictors{131072, 131072, 1, 1, 2, 85}, true},
		{predictors{524288, 524288, 2, 3, 5, 40}, true},
		{predictors{1048576, 1048576, 5, 10, 30, 98}, true},
	}
}

type trialTree struct {
	feature     int
	cut         int64
	active      bool
	left, right *trialTree
}

func impurity(n, positive int) float64 {
	return float64(positive*(n-positive)) / float64(n)
}

// CART with two randomly selected features at each split and depth <= 4.
// The training set is tiny enough to evaluate each observed cut directly.
func fitTrialTree(rng *rand.Rand, rows []labeledWindow, depth int) *trialTree {
	positive := 0
	for _, row := range rows {
		if row.active {
			positive++
		}
	}
	n := len(rows)
	node := &trialTree{active: positive*2 > n}
	if depth == 0 || positive == 0 || positive == n {
		return node
	}
	parent := impurity(n, positive)
	best := parent
	for _, j := range rng.Perm(len(predictors{}))[:2] {
		for _, candidate := range rows {
			cut := candidate.x[j]
			size, pos := 0, 0
			for _, r := range rows {
				if r.x[j] <= cut {
					size++
					if r.active {
						pos++
					}
				}
			}
			if size == n {
				continue
			}
			score := impurity(size, pos) + impurity(n-size, positive-pos)
			if score < best {
				node.feature, node.cut, best = j, cut, score
			}
		}
	}
	if best == parent {
		return node
	}
	var left, right []labeledWindow
	for _, r := range rows {
		if r.x[node.feature] <= node.cut {
			left = append(left, r)
		} else {
			right = append(right, r)
		}
	}
	node.left = fitTrialTree(rng, left, depth-1)
	node.right = fitTrialTree(rng, right, depth-1)
	return node
}

type trialForest [15]*trialTree

func fitTrialForest(rows []labeledWindow) trialForest {
	rng := rand.New(rand.NewPCG(12, 2019))
	var forest trialForest
	sample := make([]labeledWindow, len(rows))
	for i := range forest {
		for j := range sample {
			sample[j] = rows[rng.IntN(len(rows))]
		}
		forest[i] = fitTrialTree(rng, sample, 4)
	}
	return forest
}

// Construct once. Prediction never mutates the trees or the training set.
var foregroundForest = fitTrialForest(trialExamples())

func (forest *trialForest) votes(x trialFeatures) int {
	values := x.values()
	count := 0
	for _, tree := range forest {
		for tree.left != nil {
			if values[tree.feature] <= tree.cut {
				tree = tree.left
			} else {
				tree = tree.right
			}
		}
		if tree.active {
			count++
		}
	}
	return count
}
