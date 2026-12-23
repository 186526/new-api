package relay

import (
	"bytes"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"

	"github.com/gin-gonic/gin"
)

// backgroundRequested reports whether the client's own body asks for
// background execution. The flag is read from the stored body because the
// request DTO leaves it unmodelled: it is forwarded verbatim to an upstream
// that can honour it, and refused locally on one that cannot. Only the
// top-level member counts; a nested "background" (metadata, tool arguments)
// does not turn the request into a background run.
func backgroundRequested(c *gin.Context) bool {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	body, err := storage.Bytes()
	if err != nil {
		return false
	}
	value, ok := topLevelMember(body, "background")
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(value)
	return bytes.Equal(trimmed, []byte("true"))
}

// topLevelMember returns the raw value of a top-level member of a JSON object.
func topLevelMember(body []byte, name string) ([]byte, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false
	}
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, false
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		if key == name {
			return value, true
		}
	}
	return nil, false
}
