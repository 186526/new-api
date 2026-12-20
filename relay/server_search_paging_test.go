package relay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	websearchrequest "github.com/QuantumNous/new-api/service/websearch/request"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// fetchReply is one assistant turn that reads pages: a batch of web_fetch calls
// shaped the way an upstream answers a hosted-tool call.
func fetchReply(t *testing.T, round int, calls ...dto.ToolCallRequest) string {
	t.Helper()
	encoded, err := json.Marshal(calls)
	require.NoError(t, err)
	return fmt.Sprintf(`{"id":"paged-%d","model":"mistral-test","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":%s},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3,"total_tokens":13}}`, round, encoded)
}

// fetchRanges is one round of a model paging through a document: one call per
// slot the round allows, each asking for a range of the same address. The
// offsets stay inside the page the fixture serves, so every range carries text
// and every call that runs is billable.
func fetchRanges(round int, address string, anchors []string) []dto.ToolCallRequest {
	calls := make([]dto.ToolCallRequest, maxToolCallsPerRound)
	for index := range calls {
		url := address
		if len(anchors) > 0 {
			url += anchors[index]
		}
		calls[index] = dto.ToolCallRequest{
			ID: fmt.Sprintf("r%03dt%03d", round, index), Type: "function",
			Function: dto.FunctionRequest{Name: "web_fetch", Arguments: fmt.Sprintf(`{"url":%q,"offset":%d}`, url, index*4)},
		}
	}
	return calls
}

// fetchDocuments is one round of a model reading documents it has not read yet:
// one call per slot, each naming its own address.
func fetchDocuments(round int) []dto.ToolCallRequest {
	calls := make([]dto.ToolCallRequest, maxToolCallsPerRound)
	for index := range calls {
		name := string(rune('a' + round*maxToolCallsPerRound + index))
		calls[index] = dto.ToolCallRequest{
			ID: fmt.Sprintf("r%03dt%03d", round, index), Type: "function",
			Function: dto.FunctionRequest{Name: "web_fetch", Arguments: fmt.Sprintf(`{"url":"https://example.test/page-%s","offset":%d}`, name, index*4)},
		}
	}
	return calls
}

const refusedServerToolCall = `{"error":"server tool call limit reached"}`

// TestServerSearchPagingSharesOneCallBudget drives the relay's round loop and
// checks both directions of the budget it spends: reading on in a document the
// turn has already read costs nothing, while a document the turn has not read
// costs a slot, so the number of documents one turn reaches is what it was.
//
// The two directives meet here. The truncation footer asks the model to read the
// rest of a long page in ranges, and the call budget ends the turn after six
// calls; a slot per range would end a long document after one or two of them.
// The same table checks the charge: a request pays a fetch for a document once,
// so paging a page does not price that page once per range read.
func TestServerSearchPagingSharesOneCallBudget(t *testing.T) {
	for _, test := range []struct {
		name string
		// round is the calls the model makes in one round of the conversation.
		round    func(round int) []dto.ToolCallRequest
		executed int
		refused  int
		charges  int
	}{
		{
			name:     "reading on in one document is not another call",
			round:    func(round int) []dto.ToolCallRequest { return fetchRanges(round, "https://example.test/guide", nil) },
			executed: 8, refused: 0, charges: 1,
		},
		{
			// The budget identifies a document by the normalised address, so two
			// anchors of one page share one slot. The fixture's provider keys its
			// fetch cache on the address as written, so each anchor was a separate
			// read of the source and was charged as one; a document answered from
			// the copy the first read stored is what is not charged twice.
			name: "two anchors of one document are one document",
			round: func(round int) []dto.ToolCallRequest {
				return fetchRanges(round, "https://example.test/guide", []string{"#install", "#configure", "#tokens", "#errors"})
			},
			executed: 8, refused: 0, charges: 4,
		},
		{
			name:     "a document the turn has not read still costs a slot",
			round:    fetchDocuments,
			executed: 6, refused: 2, charges: 6,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServerSearchFixture(t, func(round int) string {
				if round == maxSearchRounds-1 {
					return serverSearchFinalReply(round)
				}
				return fetchReply(t, round, test.round(round)...)
			})
			client, _, apiErr := fixture.run(t, `{"model":"mistral-test","messages":[{"role":"user","content":"Read the guide?"}],"tools":[{"type":"web_fetch"}],"web_search_options":{},"stream":false}`)
			require.Nil(t, apiErr)
			require.Equal(t, 200, client.Code)
			require.Len(t, fixture.chatRequests, maxSearchRounds)

			// The last round carries every tool result of the conversation, so the
			// calls that ran are read from what the model was actually told.
			var results map[string]string
			for round := 0; round < maxSearchRounds; round++ {
				results = map[string]string{}
				for _, message := range gjson.Get(<-fixture.chatRequests, "messages").Array() {
					if message.Get("role").String() == "tool" {
						results[message.Get("tool_call_id").String()] = message.Get("content").String()
					}
				}
			}
			require.Len(t, results, test.executed+test.refused)

			served := 0
			for _, result := range results {
				if result == refusedServerToolCall {
					continue
				}
				require.NotEmpty(t, gjson.Get(result, "content").String(), "a call the budget let through read no text")
				served++
			}
			require.Equal(t, test.executed, served, "calls the budget let through")
			require.Len(t, results, test.executed+test.refused)

			var log model.Log
			require.NoError(t, fixture.db.First(&log).Error)
			require.Len(t, gjson.Get(log.Other, "server_tool_charges").Array(), test.charges,
				"one document was priced once per range read")
		})
	}
}

// TestPagedFooterSaysAContinuationCostsNoCall checks the footer the model reads.
// It invites another range of the same page, so it also has to say that the
// invitation is free of the call budget and of a second charge; a model that
// believes every range costs a call stops reading the page it was invited to
// read, and the page it stops reading is the long one paging exists for.
func TestPagedFooterSaysAContinuationCostsNoCall(t *testing.T) {
	page := strings.Repeat("The body of this section, written long enough to page. ", 40)
	// The footer names what a continuation costs on the surface the fetch was
	// reached through, so this one is cut for the injected loop.
	paged := websearchrequest.SlicePageOn(websearchrequest.SurfaceInjected, "A long page", page, 0, 60)

	require.Contains(t, paged.Content, "[TRUNCATED: showing chars 0..60 of ")
	next := paged.Content[strings.Index(paged.Content, "Next: call web_fetch again"):]
	require.Contains(t, next, "same url and offset=60", "the footer does not name the range that continues the page")
	require.Contains(t, next, "takes no server tool call slot", "the footer does not say that reading on is free of the call budget")
	require.Contains(t, next, "not charged again", "the footer does not say that reading on is not charged again")
}
