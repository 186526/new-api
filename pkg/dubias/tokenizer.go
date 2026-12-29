package dubias

import (
	"context"
	"slices"
	"sync"
)

// Probe calls send with the complete user text, including the bank's fixed
// wrapper. The caller owns the request deadline, authentication and billing.
func Probe(ctx context.Context, model string, parallel int, send func(context.Context, string) ProbeUsage) ProbeResult {
	incomplete := ProbeResult{Status: "insufficient"}
	bank, err := offlineBank()
	if err != nil || ctx.Err() != nil {
		return incomplete
	}
	baseline := send(ctx, bank.text(-1))
	if baseline.Input == nil || *baseline.Input < 0 {
		return incomplete
	}
	observations := []observation{{-1, *baseline.Input}}
	asked := make([]bool, len(bank.Probes))
	parallel = min(3, max(1, parallel))
	result := bank.posterior(observations)
	for !result.done(len(observations) - 1) {
		if ctx.Err() != nil {
			return incomplete
		}
		batch := bank.next(result, asked, min(parallel, maxProbes+1-len(observations)))
		if len(batch) == 0 {
			break
		}
		replies := bank.batch(ctx, batch, send)
		for index, reply := range replies {
			if status := compareUsage(baseline, reply); status != "" {
				return ProbeResult{Status: status}
			}
			observations = append(observations, observation{batch[index], *reply.Input})
			asked[batch[index]] = true
		}
		result = bank.posterior(observations)
	}
	if ctx.Err() != nil || len(observations) < 5 {
		return incomplete
	}
	last := send(ctx, bank.text(-1))
	if status := compareUsage(baseline, last); status != "" {
		return ProbeResult{Status: status}
	}
	if *baseline.Input != *last.Input {
		return ProbeResult{Status: "drift"}
	}
	observations = append(observations, observation{-1, *last.Input})
	return bank.verdict(model, bank.posterior(observations))
}

func (bank *tokenizerBank) batch(ctx context.Context, indices []int, send func(context.Context, string) ProbeUsage) []ProbeUsage {
	var group sync.WaitGroup
	replies := make([]ProbeUsage, len(indices))
	for position, index := range indices {
		group.Go(func() {
			if ctx.Err() == nil {
				replies[position] = send(ctx, bank.text(index))
			}
		})
	}
	group.Wait()
	return replies
}

func compareUsage(baseline, reply ProbeUsage) string {
	if reply.Input == nil || *reply.Input < 0 {
		return "insufficient"
	}
	if baseline.Protocol != reply.Protocol || baseline.Model != reply.Model {
		return "inconsistent"
	}
	return ""
}

func (bank *tokenizerBank) verdict(model string, result *posterior) ProbeResult {
	top, relative := result.classes[0], result.classes[0]
	for _, score := range result.classes {
		if score.related > relative.related {
			relative = score
		}
		if score.exact > top.exact {
			top = score
		}
	}
	expected, firstParty := bank.expected(model)
	verdict := ProbeResult{Status: "unknown", Confidence: min(result.unknown, 1)}
	if top.exact >= result.unknown {
		verdict.Confidence = min(1, top.exact)
		verdict.Models = []string{bank.Classes[top.index].Series}
	} else if relative.related >= result.alien {
		verdict.Confidence = min(1, relative.related)
	}
	if len(expected) == 0 && !firstParty {
		return verdict
	}
	var compatible float64
	for _, score := range result.classes {
		if !slices.Contains(expected, bank.Classes[score.index].ID) {
			continue
		}
		compatible += score.exact
		if !firstParty {
			compatible += score.related
		}
	}
	if len(expected) == 0 {
		compatible = result.unknown
	}
	switch {
	case compatible <= 0.1:
		verdict.Status = "mismatch"
	case compatible < 0.9:
		verdict.Status = "insufficient"
	case top.exact < result.unknown:
		verdict.Status = "unknown"
	case len(expected) > 1 || len(bank.Classes[top.index].Members) > 1:
		verdict.Status = "shared"
	default:
		verdict.Status = "match"
	}
	return verdict
}
