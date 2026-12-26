package common

import (
	"cmp"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

// Keep only call identities and action eligibility, never queries or URLs.
type ResponsesSearchUsage struct {
	indexed           map[int]searchItem
	identified        map[string]bool
	anonymous         int
	anonymousSearches int
}

type searchItem struct {
	id     string
	search bool
}

func (usage *ResponsesSearchUsage) Observe(item *dto.ResponsesOutput, index *int) {
	status := strings.TrimSpace(item.Status)
	action := strings.TrimSpace(gjson.GetBytes(item.Action, "type").String())
	call := searchItem{
		id: cmp.Or(item.ID, item.CallId),
		search: (status == "" || strings.EqualFold(status, "completed")) &&
			(action == "" || strings.EqualFold(action, "search")),
	}
	if index == nil {
		usage.record(call)
		return
	}
	if usage.indexed == nil {
		usage.indexed = make(map[int]searchItem)
	}
	// Some transports supply the ID only on one copy of a repeated item.
	if call.id == "" {
		call.id = usage.indexed[*index].id
	}
	usage.indexed[*index] = call
	if call.id != "" {
		// Apply status updates in wire order, even if an ID moves between slots.
		usage.record(call)
	}
}

func (usage *ResponsesSearchUsage) record(call searchItem) {
	if call.id == "" {
		usage.anonymous++
		if call.search {
			usage.anonymousSearches++
		}
		return
	}
	if usage.identified == nil {
		usage.identified = make(map[string]bool)
	}
	usage.identified[call.id] = call.search
}

// A sparse snapshot can be supplemented by distinct IDs. If the terminal
// snapshot strips IDs, use its count to avoid billing both copies.
func (usage ResponsesSearchUsage) Commit(info *RelayInfo, answer []dto.ResponsesOutput) {
	for _, call := range usage.indexed {
		if call.id == "" {
			usage.record(call)
		}
	}
	var final ResponsesSearchUsage
	for i := range answer {
		if answer[i].Type == dto.BuildInCallWebSearchCall {
			final.Observe(&answer[i], nil)
		}
	}
	if final.anonymous > 0 {
		usage = final
	} else if len(final.identified) > 0 {
		for id, search := range usage.identified {
			if _, found := final.identified[id]; !found {
				final.identified[id] = search
			}
		}
		usage = final
	}
	count := usage.anonymous + len(usage.identified)
	switch info.WebSearchBillingKey {
	case dto.BuildInToolWebSearch, dto.BuildInToolWebSearchPreview:
		count = usage.anonymousSearches
		for _, search := range usage.identified {
			if search {
				count++
			}
		}
	}
	if count > 0 {
		info.SetBillableToolCount(info.WebSearchToolKey(), count)
	}
}
