package constant

const (
	// MistralVibeVersion is the Vibe CLI release the relay's request picture
	// copies. The Mistral adaptor and the upstream probe both spell their
	// User-Agent from it, so the probe measures the same request picture the
	// relay sends.
	MistralVibeVersion = "3.2.0"

	// MistralVibeUserAgent is the User-Agent the Vibe CLI sends for model calls.
	MistralVibeUserAgent = "mistral-client-python/Mistral-Vibe/" + MistralVibeVersion
)
