package middleware

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

func TestLongRoutingStringBoundaries(t *testing.T) {
	for offset := range 16 {
		for value := range 256 {
			token := []byte(`"` + strings.Repeat("字", 32) + strings.Repeat("x", offset))
			token = append(token, byte(value))
			token = append(token, `more characters"`...)
			end, ok := scanJSONString(token, 0)
			if (ok && end == len(token)) != gjson.ValidBytes(token) {
				t.Fatalf("offset %d, byte %x, parsed %d/%d", offset, value, end, len(token))
			}
		}
	}
}
