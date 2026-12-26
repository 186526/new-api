// Package usageparams normalizes upstream token counts for pricing expressions.
package usageparams

import (
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/types"
)

func Counts(usage *dto.Usage) billingexpr.TokenParams {
	details := usage.PromptTokensDetails
	short, hour := details.CacheCreationTokensTotal(), 0
	if usage.UsageSemantic == dto.BillingUsageSemanticAnthropic {
		// Upstreams can report a total without a full 5m/1h split.
		short, hour = relayconvert.NormalizeCacheCreationSplit(short, usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens)
	}
	return billingexpr.TokenParams{
		P: float64(usage.PromptTokens), C: float64(usage.CompletionTokens),
		CR: float64(details.CachedTokens), CC: float64(short), CC1h: float64(hour),
		CC12h: float64(details.CacheWrite12hTokens()),
		Img:   float64(details.ImageTokens), AI: float64(details.AudioTokens),
		ImgO: float64(usage.CompletionTokenDetails.ImageTokens), AO: float64(usage.CompletionTokenDetails.AudioTokens),
	}
}

// Anthropic reports cache reads and writes outside its ordinary prompt count.
// The tier always sees real tokens, even when prices fold a long write into CC.
func Anthropic(counts billingexpr.TokenParams, priced map[string]bool) billingexpr.TokenParams {
	counts.Len = counts.P + counts.CR + counts.CC + counts.CC1h
	counts.CC12h = 0
	if !priced["cr"] {
		counts.P += counts.CR
	}
	if !priced["cc1h"] {
		counts.CC += counts.CC1h * types.ClaudeCacheCreation1hMultiplier
		counts.CC1h = 0
	}
	if !priced["cc"] {
		counts.P += counts.CC
		counts.CC = 0
	}
	counts.P = max(counts.P, 0)
	counts.C = max(counts.C, 0)
	return counts
}

// OpenAI includes every component in its totals. Subtract only components
// priced separately. Cache prefix counts may overlap, so clamp remainders.
func OpenAI(counts billingexpr.TokenParams, priced map[string]bool) billingexpr.TokenParams {
	counts.Len = counts.P
	if priced["cr"] {
		counts.P -= counts.CR
	}
	counts.CC -= counts.CC12h
	physicalWrites := counts.CC
	if priced["cc12h"] {
		counts.P -= counts.CC12h
	} else {
		physicalWrites += counts.CC12h
		counts.CC += counts.CC12h * types.OpenAICacheCreation12hMultiplier
		counts.CC12h = 0
	}
	if priced["cc"] {
		counts.P -= physicalWrites
	} else {
		counts.P += counts.CC - physicalWrites
		counts.CC = 0
	}
	if priced["cc1h"] {
		counts.P -= counts.CC1h
	}
	if priced["img"] {
		counts.P -= counts.Img
	}
	if priced["img_cr"] {
		counts.P -= counts.ImgCR
	}
	if priced["ai"] {
		counts.P -= counts.AI
	}
	if priced["img_o"] {
		counts.C -= counts.ImgO
	}
	if priced["ao"] {
		counts.C -= counts.AO
	}
	counts.P = max(counts.P, 0)
	counts.C = max(counts.C, 0)
	return counts
}
