package modelname

// ModelEnum returns the agy model label when its mapping is known. Discovery
// can also return models that did not ship with this CLI version.
func ModelEnum(model string) string {
	switch model {
	case "gemini-4-neon-medium":
		return "MODEL_PLACEHOLDER_M533"
	case "claude-opus-5-5-low":
		return "MODEL_PLACEHOLDER_M400"
	case "claude-opus-5-5-medium":
		return "MODEL_PLACEHOLDER_M401"
	case "claude-opus-5-5-high":
		return "MODEL_PLACEHOLDER_M402"
	case "claude-sonnet-5-5-low":
		return "MODEL_PLACEHOLDER_M403"
	case "claude-sonnet-5-5-medium":
		return "MODEL_PLACEHOLDER_M404"
	case "claude-sonnet-5-5-high":
		return "MODEL_PLACEHOLDER_M405"
	default:
		return "MODEL_UNSPECIFIED"
	}
}
