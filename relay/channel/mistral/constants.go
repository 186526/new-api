package mistral

// ModelList is the chat catalogue the channel offers when an administrator adds
// it. Every entry follows the Mistral model catalogue
// (https://docs.mistral.ai/models) and the alias forms its lifecycle policy
// documents (https://docs.mistral.ai/inference/model-lifecycle):
//
//   - mistral-small-latest and mistral-large-latest are the documented
//     model-name-latest aliases of Mistral Small 4 and Mistral Large 4.
//   - mistral-large-4-0 is Mistral Large 4's own identifier and the model Vibe
//     3.2.9 starts on (vibe/core/config/vibe_schema.py, DEFAULT_ACTIVE_MODEL_CONFIG).
//   - mistral-medium-latest currently points to mistral-medium-3-5. The alias
//     can move. Medium 3.5 is deprecated and retires on 2027-04-30. Free and
//     Pro keys may receive 403 (vibe/core/config/_retired_medium_3_5.py).
//     Keep the alias for API keys with access.
//   - mistral-embed is the embedding model, kept for the embedding endpoint.
//
// open-mistral-7b and open-mixtral-8x7b were retired on 2025-03-30 and are no
// longer listed.
var ModelList = []string{
	"mistral-small-latest",
	"mistral-medium-latest",
	"mistral-large-latest",
	"mistral-large-4-0",
	"mistral-embed",
}

var ChannelName = "mistral"
