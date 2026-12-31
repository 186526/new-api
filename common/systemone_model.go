package common

import (
	"strings"

	"github.com/186526/new-api/constant"
)

// IsSystemOneModel recognizes legacy Jev names. Decision capabilities for
// other names are resolved per channel by ResolveDecisionTarget.
func IsSystemOneModel(modelName string) bool {
	return strings.HasPrefix(modelName, constant.SystemOneModelPrefix)
}
