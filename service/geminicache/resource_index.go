package geminicache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/go-redis/redis/v8"
)

func namePrefix(channelID int) string {
	return fmt.Sprintf("newapi:gemini_cache_name:%d:", channelID)
}

// A provider response can outlive the resource it refers to. Renew and touch
// must preserve each other's changes and never resurrect a replaced record.
const updateResourceScript = `
local raw = redis.call("GET",KEYS[1])
local mode = ARGV[1]
local value = ARGV[2]
local name = ARGV[3]
if raw then
  local old = cjson.decode(raw)
  if mode ~= "create" then
    if old.name ~= name then return 0 end
    local incoming = cjson.decode(value)
    if mode == "renew" then
      old.expireTime = incoming.expireTime
    else
      old.lastUsedAt = incoming.lastUsedAt
    end
    value = cjson.encode(old)
  elseif old.name and old.name ~= name then
    local previous = ARGV[4] .. old.name
    if redis.call("GET", previous) == KEYS[1] then redis.call("DEL", previous) end
  end
elseif mode ~= "create" then
  return 0
end
redis.call("SET", KEYS[1], value, "PX", ARGV[5])
redis.call("SET", KEYS[2], KEYS[1], "PX", ARGV[5])
return 1
`

func updateResource(ctx context.Context, key string, resource Resource, mode string) error {
	if common.RDB == nil {
		return redis.Nil
	}
	encoded, err := json.Marshal(resource)
	if err != nil {
		return fmt.Errorf("encode Gemini cache resource: %w", err)
	}
	prefix := namePrefix(channelIDFromKey(key))
	keys := []string{key, prefix + resource.Name}
	return common.RDB.Eval(ctx, updateResourceScript, keys, mode, encoded, resource.Name, prefix, recordTTL.Milliseconds()).Err()
}

const deleteResourceScript = `
local raw = redis.call("GET", KEYS[1])
if raw and cjson.decode(raw).name == ARGV[1] then
  redis.call("DEL",KEYS[1])
end
if redis.call("GET",KEYS[2]) == KEYS[1] then
  redis.call("DEL",KEYS[2])
end
return 1
`

func deleteRecordByName(ctx context.Context, key, name string) error {
	index := namePrefix(channelIDFromKey(key)) + name
	return common.RDB.Eval(ctx, deleteResourceScript, []string{key, index}, name).Err()
}

func deleteStoredResource(ctx context.Context, channelID int, name string) error {
	if common.RDB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, defaultCacheTimeout)
	defer cancel()
	key, err := common.RDB.Get(ctx, namePrefix(channelID)+name).Result()
	prefix := fmt.Sprintf("newapi:gemini_cache:%d:", channelID)
	if err == nil && strings.HasPrefix(key, prefix) {
		return deleteRecordByName(ctx, key, name)
	}
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	// Records from older nodes have no reverse index until their next touch.
	iter := common.RDB.Scan(ctx, 0, prefix+"*:*", 100).Iterator()
	for iter.Next(ctx) {
		record, readErr := readResource(ctx, iter.Val())
		if errors.Is(readErr, redis.Nil) {
			continue
		}
		if readErr != nil {
			return readErr
		}
		if record.Name == name {
			return deleteRecordByName(ctx, iter.Val(), name)
		}
	}
	return iter.Err()
}
