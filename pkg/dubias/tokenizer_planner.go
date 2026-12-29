package dubias

import (
	"math"
	"slices"
)

// Atom 2*i models an exact tokenizer, 2*i+1 an unlisted relative. The
// final atom models a tokenizer unrelated to any class in the bank.
type probePlan struct {
	scale   float64
	overlap [][]float64
}

func (bank *tokenizerBank) plan(probe int) probePlan {
	counts := make([]int, len(bank.Classes))
	for index, class := range bank.Classes {
		counts[index] = class.Counts[probe]
		if alternatives := class.Alternatives[probe]; len(alternatives) > 0 {
			counts[index] = alternatives[0]
		}
	}
	low, high := slices.Min(counts)-24, slices.Max(counts)+24
	roots := make([][]float64, 0, 2*len(counts)+1)
	for _, count := range counts {
		for _, rate := range [...]float64{0.06, 0.4} {
			roots = append(roots, rootDensity(low, high, func(value int) float64 { return residual(float64(value-count), rate) }))
		}
	}
	medians := make([]int, len(bank.Classes))
	for index, class := range bank.Classes {
		medians[index] = class.Counts[probe]
	}
	slices.Sort(medians)
	scale := math.Exp(-1 / math.Max(1.5, 0.15*float64(medians[len(medians)/2])))
	roots = append(roots, rootDensity(low, high, func(value int) float64 {
		var sum float64
		for _, count := range counts {
			sum += geometric(float64(value-count), scale)
		}
		return sum
	}))
	return probePlan{scale: scale, overlap: overlapMatrix(roots)}
}

func rootDensity(low, high int, density func(int) float64) []float64 {
	values := make([]float64, high-low+1)
	var sum float64
	for index := range values {
		values[index] = density(index + low)
		sum += values[index]
	}
	for index := range values {
		values[index] = math.Sqrt(values[index] / sum)
	}
	return values
}

// The Bhattacharyya overlap of a pair does not depend on previous answers.
// Store the lower triangle once so subsequent rounds only reweight pairs.
func overlapMatrix(roots [][]float64) [][]float64 {
	matrix := make([][]float64, len(roots))
	for row, left := range roots {
		matrix[row] = make([]float64, row)
		for column, right := range roots[:row] {
			var dot float64
			for index, value := range left {
				dot += value * right[index]
			}
			matrix[row][column] = dot
		}
	}
	return matrix
}

type weightedAtom struct {
	index   int
	weight  float64
	unknown bool
}
type atomPair struct {
	row, column int
	remaining   float64
}

func (bank *tokenizerBank) pairs(result *posterior) []atomPair {
	var atoms []weightedAtom
	if result == nil {
		for index := range bank.Classes {
			atoms = append(atoms, weightedAtom{index * 2, 1, false})
		}
	} else {
		for _, score := range result.classes[:min(24, len(result.classes))] {
			atoms = append(atoms, weightedAtom{score.index * 2, score.exact, false}, weightedAtom{score.index*2 + 1, score.related, true})
		}
		atoms = append(atoms, weightedAtom{len(bank.Classes) * 2, result.alien, true})
	}
	var total float64
	for _, atom := range atoms {
		total += atom.weight
	}
	var pairs []atomPair
	for index, left := range atoms {
		for _, right := range atoms[index+1:] {
			if left.unknown && right.unknown {
				continue
			}
			weight := math.Sqrt(left.weight*right.weight) / total
			pairs = append(pairs, atomPair{max(left.index, right.index), min(left.index, right.index), weight})
		}
	}
	return pairs
}

func (bank *tokenizerBank) next(result *posterior, asked []bool, count int) []int {
	pairs := bank.pairs(result)
	chosen := make([]int, 0, count)
	for len(chosen) < count {
		best, bestGain := -1, 0.0
		for index, plan := range bank.plans {
			if asked[index] || slices.Contains(chosen, index) {
				continue
			}
			var gain float64
			for _, pair := range pairs {
				gain += pair.remaining * (1 - plan.overlap[pair.row][pair.column])
			}
			if gain > bestGain {
				best, bestGain = index, gain
			}
		}
		if bestGain < 1e-4 {
			break
		}
		chosen = append(chosen, best)
		for index, pair := range pairs {
			pairs[index].remaining *= bank.plans[best].overlap[pair.row][pair.column]
		}
	}
	return chosen
}
