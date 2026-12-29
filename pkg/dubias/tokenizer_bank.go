package dubias

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	probeHash    = "6dbf15a693deabfc36c4dfab9da64e9cdeee518f54eecf9cc69567ff5af26723"
	ProbeVersion = "tokenizer-v1-" + probeHash
	maxProbes    = 20
)

//go:embed data/tokenizer_bank.json
var tokenizerData []byte

var offlineBank = sync.OnceValues(func() (*tokenizerBank, error) {
	return loadTokenizerBank(tokenizerData)
})

type tokenizerBank struct {
	Schema   string
	Wrapper  struct{ Prefix, Suffix string }
	Probes   []struct{ ID, Text string }
	Classes  []tokenizerClass
	Models   []struct{ Pattern, Class string } `json:"api_models"`
	patterns []modelPattern
	plans    []probePlan
	preview  []string
}

type tokenizerClass struct {
	ID, Series       string
	Counts           []int
	Alternatives     map[int][]int
	Aliases, Members []string
}

type modelPattern struct {
	class            string
	firstParty       bool
	include, exclude *regexp.Regexp
}

func loadTokenizerBank(data []byte) (*tokenizerBank, error) {
	if fmt.Sprintf("%x", sha256.Sum256(data)) != probeHash {
		return nil, errors.New("Dubias tokenizer bank checksum mismatch")
	}
	var bank tokenizerBank
	if err := json.Unmarshal(data, &bank); err != nil {
		return nil, err
	}
	if bank.Schema != "tokenizer-bank-v1" || len(bank.Probes) < maxProbes || len(bank.Classes) < 2 {
		return nil, errors.New("invalid Dubias tokenizer bank")
	}
	for _, item := range bank.Models {
		if err := bank.addPattern(item.Pattern, item.Class, true); err != nil {
			return nil, err
		}
	}
	for _, class := range bank.Classes {
		if len(class.Counts) != len(bank.Probes) {
			return nil, errors.New("incomplete Dubias tokenizer profile")
		}
		for _, pattern := range class.Aliases {
			if err := bank.addPattern(pattern, class.ID, false); err != nil {
				return nil, err
			}
		}
	}
	for index := range bank.Probes {
		bank.plans = append(bank.plans, bank.plan(index))
	}
	var err error
	bank.preview, err = bank.previewTexts()
	if err != nil {
		return nil, err
	}
	return &bank, nil
}

func (bank *tokenizerBank) addPattern(expression, class string, firstParty bool) error {
	// The bank uses trailing negative lookahead for four aliases. Go's regexp
	// engine can perform the same check with a separate exclusion pattern.
	prefix, negative, hasExclusion := strings.Cut(expression, "(?!")
	include, err := regexp.Compile("(?i)" + prefix)
	if err != nil {
		return err
	}
	pattern := modelPattern{class: class, firstParty: firstParty, include: include}
	if hasExclusion {
		pattern.exclude, err = regexp.Compile("(?i)" + prefix + "(?:" + negative)
		if err != nil {
			return err
		}
	}
	bank.patterns = append(bank.patterns, pattern)
	return nil
}

func (bank *tokenizerBank) expected(model string) ([]string, bool) {
	model = strings.TrimSpace(model)
	model, _, _ = strings.Cut(model[strings.LastIndex(model, "/")+1:], ":")
	var aliases []string
	for _, pattern := range bank.patterns {
		if !pattern.include.MatchString(model) || pattern.exclude != nil && pattern.exclude.MatchString(model) {
			continue
		}
		if pattern.firstParty {
			if pattern.class == "" {
				return nil, true
			}
			return []string{pattern.class}, true
		}
		if !slices.Contains(aliases, pattern.class) {
			aliases = append(aliases, pattern.class)
		}
	}
	return aliases, false
}

func (class *tokenizerClass) distance(probe int, delta float64) float64 {
	alternatives := class.Alternatives[probe]
	if len(alternatives) == 0 {
		return math.Abs(delta - float64(class.Counts[probe]))
	}
	distance := math.Inf(1)
	for _, alternative := range alternatives {
		distance = min(distance, math.Abs(delta-float64(alternative)))
	}
	return distance
}

func (bank *tokenizerBank) text(index int) string {
	var content string
	if index >= 0 {
		content = bank.Probes[index].Text
	}
	return bank.Wrapper.Prefix + content + bank.Wrapper.Suffix
}

// ProbeTexts supplies a representative price sample. The exact selection after
// the first control depends on observations and cannot be known during preview.
func ProbeTexts() ([]string, error) {
	bank, err := offlineBank()
	if err != nil {
		return nil, err
	}
	return slices.Clone(bank.preview), nil
}

func (bank *tokenizerBank) previewTexts() ([]string, error) {
	texts := []string{bank.text(-1)}
	asked := make([]bool, len(bank.Probes))
	for len(texts) <= maxProbes {
		batch := bank.next(nil, asked, min(3, maxProbes+1-len(texts)))
		if len(batch) == 0 {
			return nil, errors.New("insufficient Dubias tokenizer probes")
		}
		for _, index := range batch {
			asked[index] = true
			texts = append(texts, bank.text(index))
		}
	}
	return append(texts, bank.text(-1)), nil
}
