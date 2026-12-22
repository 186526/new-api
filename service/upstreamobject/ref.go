package upstreamobject

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const (
	objectRefTTL       = 30 * 24 * time.Hour
	objectRefNamespace = "newapi:upstream_object:"
	maxRewriteBytes    = 8 << 20
)

// wrappedPattern splits an id the gateway returned into its kind, channel and
// upstream id.
var wrappedPattern = regexp.MustCompile(`^(file|batch)-([0-9]+)-(.+)$`)

// nestedPattern matches an id that already carries a gateway prefix, which a
// second wrapping must not repeat.
var nestedPattern = regexp.MustCompile(`^(file|batch)-[0-9]+-(.+)$`)

func stripWrapping(id string) string {
	if match := nestedPattern.FindStringSubmatch(id); match != nil {
		return match[2]
	}
	return id
}

// WrapID returns the id the gateway shows for an upstream object.
func WrapID(kind string, upstreamID string, channelID int) string {
	if upstreamID == "" || channelID <= 0 {
		return upstreamID
	}
	return fmt.Sprintf("%s-%d-%s", kind, channelID, stripWrapping(upstreamID))
}

// Remember records that the object lives on the channel. The wrapped id already
// names the channel; the record keeps a listing entry readable after the caller
// drops the prefix.
func Remember(kind string, upstreamID string, channelID int) {
	if upstreamID == "" || channelID <= 0 || common.RDB == nil {
		return
	}
	_ = common.RedisSet(objectRefNamespace+kind+":"+upstreamID, strconv.Itoa(channelID), objectRefTTL)
}

// ChannelOf answers the channel recorded for the object.
func ChannelOf(kind string, upstreamID string) (int, bool) {
	if common.RDB == nil {
		return 0, false
	}
	value, err := common.RedisGet(objectRefNamespace + kind + ":" + upstreamID)
	if err != nil {
		return 0, false
	}
	channelID, convErr := strconv.Atoi(strings.TrimSpace(value))
	if convErr != nil || channelID <= 0 {
		return 0, false
	}
	return channelID, true
}

// Resolve answers the channel that made an object named in path, and the path
// with the gateway prefix removed. resolved is false when the path names no
// prefixed id.
func Resolve(path string) (channelID int, upstreamPath string, resolved bool) {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	for index, segment := range segments {
		match := wrappedPattern.FindStringSubmatch(segment)
		if match == nil {
			continue
		}
		id, err := strconv.Atoi(match[2])
		if err != nil {
			continue
		}
		segments[index] = stripWrapping(match[3])
		return id, "/" + strings.Join(segments, "/"), true
	}
	return 0, path, false
}

// Rewrite replaces every object id the JSON names with the wrapped form and
// records the mapping. A body that names none, exceeds the listing cap or is
// not JSON is returned unchanged.
func Rewrite(body []byte, channelID int) []byte {
	if len(body) == 0 || len(body) > maxRewriteBytes || channelID <= 0 {
		return body
	}
	var document any
	if err := common.Unmarshal(body, &document); err != nil {
		return body
	}
	if !rewriteValue(document, channelID) {
		return body
	}
	rewritten, err := common.Marshal(document)
	if err != nil {
		return body
	}
	return rewritten
}

func rewriteValue(value any, channelID int) bool {
	switch typed := value.(type) {
	case map[string]any:
		changed := false
		objectKind := ""
		if object, ok := typed["object"].(string); ok {
			objectKind = kindOfObject(object)
		}
		if objectKind != "" {
			if id, ok := typed["id"].(string); ok && id != "" {
				mapped := WrapID(objectKind, id, channelID)
				Remember(objectKind, stripWrapping(id), channelID)
				if mapped != id {
					typed["id"] = mapped
					changed = true
				}
			}
		}
		for _, member := range []string{"input_file_id", "output_file_id", "error_file_id"} {
			if id, ok := typed[member].(string); ok && id != "" {
				mapped := WrapID("file", id, channelID)
				Remember("file", stripWrapping(id), channelID)
				if mapped != id {
					typed[member] = mapped
					changed = true
				}
			}
		}
		for _, child := range typed {
			if rewriteValue(child, channelID) {
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for _, child := range typed {
			if rewriteValue(child, channelID) {
				changed = true
			}
		}
		return changed
	default:
		return false
	}
}

func kindOfObject(object string) string {
	switch object {
	case "file":
		return "file"
	case "batch":
		return "batch"
	default:
		return ""
	}
}
