package dubias

import (
	"cmp"
	"math"
	"slices"
)

// Adapted from Dubias shared/tokenizer-posterior.ts. See data/SOURCES.md.
const (
	noiseFloor  = 1e-6
	controlRate = 0.02
)

type observation struct{ index, tokens int }
type classScore struct {
	index          int
	exact, related float64
}
type posterior struct {
	classes        []classScore
	unknown, alien float64
}

func geometric(distance, decay float64) float64 {
	return (1 - decay) / (1 + decay) * math.Pow(decay, math.Abs(distance))
}

func residual(distance, rate float64) float64 {
	return (1-rate)*geometric(distance, 0.02) + rate*geometric(distance, 0.85) + noiseFloor
}

func (class *tokenizerClass) evidence(rows []observation) (float64, float64) {
	var exact, related float64
	// At most 22 factors, each >= 1e-6, so the direct likelihood products
	// remain representable. Every hypothesis has the same uniform offset prior.
	for offset := -3; offset <= 3; offset++ {
		weights := [6]float64{0.4, 0.4, 0.2, 0.3, 0.4, 0.3}
		for _, row := range rows {
			delta := float64(row.tokens-rows[0].tokens) - float64(offset)
			if row.index < 0 {
				control := residual(delta, controlRate)
				for index := range weights {
					weights[index] *= control
				}
				continue
			}
			distance := class.distance(row.index, delta)
			narrow, wide := geometric(distance, 0.02), geometric(distance, 0.85)
			for index, rate := range [...]float64{0.02, 0.06, 0.15, 0.2, 0.4, 0.7} {
				weights[index] *= (1-rate)*narrow + rate*wide + noiseFloor
			}
		}
		exact += weights[0] + weights[1] + weights[2]
		related += weights[3] + weights[4] + weights[5]
	}
	return exact, related
}

func (bank *tokenizerBank) alienEvidence(rows []observation) float64 {
	var evidence float64
	for offset := -3; offset <= 3; offset++ {
		probability := 1.0
		for _, row := range rows {
			delta := float64(row.tokens-rows[0].tokens) - float64(offset)
			if row.index < 0 {
				probability *= residual(delta, controlRate)
				continue
			}
			var density float64
			for index := range bank.Classes {
				distance := bank.Classes[index].distance(row.index, delta)
				density += geometric(distance, bank.plans[row.index].scale)
			}
			probability *= density/float64(len(bank.Classes)) + noiseFloor
		}
		evidence += probability
	}
	return evidence
}

func (bank *tokenizerBank) posterior(rows []observation) *posterior {
	size := float64(len(bank.Classes))
	result := &posterior{alien: 0.1 * bank.alienEvidence(rows)}
	total := result.alien
	for index := range bank.Classes {
		exact, related := bank.Classes[index].evidence(rows)
		score := classScore{index, 0.8 * exact / size, 0.1 * related / size}
		result.classes = append(result.classes, score)
		total += score.exact + score.related
	}
	result.alien /= total
	result.unknown = result.alien
	for index := range result.classes {
		score := &result.classes[index]
		score.exact /= total
		score.related /= total
		result.unknown += score.related
	}
	slices.SortStableFunc(result.classes, func(left, right classScore) int {
		return cmp.Compare(right.exact+right.related, left.exact+left.related)
	})
	return result
}

func (result *posterior) done(answered int) bool {
	return answered >= maxProbes || answered >= 4 && max(result.classes[0].exact, result.unknown) >= 0.99
}
