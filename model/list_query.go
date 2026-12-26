package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// SQLite permits 500 terms per compound SELECT. Keep the same bound for
// IN lists to leave room for other predicates on older SQLite versions.
const listQueryBatchSize = 500

// Join with positions instead of bucketing in Go: database collations can
// match a tag or group whose spelling differs from the requested value.
func joinOrderedList(query *gorm.DB, column string, values []string) *gorm.DB {
	var list strings.Builder
	args := make([]any, len(values))
	for index, value := range values {
		if index > 0 {
			list.WriteString(" UNION ALL ")
		}
		fmt.Fprintf(&list, "SELECT ? AS requested_value, %d AS list_position", index)
		args[index] = value
	}
	return query.Joins("JOIN ("+list.String()+") AS requested ON "+column+" = requested.requested_value", args...).
		Order("requested.list_position")
}
