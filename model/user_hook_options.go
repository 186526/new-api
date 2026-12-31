package model

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/setting/config"
	"github.com/186526/new-api/setting/user_hook"
)

type userHookOptions map[string]string

func isUserHookOption(key string) bool {
	return strings.HasPrefix(key, "user_hook.")
}

// The generic settings decoder skips invalid values. Reject the entire policy
// before a new switch can take effect with an old or unrestricted group list.
func (options userHookOptions) validate() error {
	for _, key := range []string{"user_hook.enabled", "user_hook.allow_decide"} {
		enabled, ok := options[key]
		if !ok {
			continue
		}
		if _, err := strconv.ParseBool(enabled); err != nil {
			return common.NewMessage("Invalid parameters")
		}
	}
	if raw, ok := options["user_hook.allowed_groups"]; ok {
		// Older configurations encode an unrestricted nil slice as JSON null.
		var groups []*string
		if err := json.Unmarshal([]byte(raw), &groups); err != nil {
			return common.NewMessage("Invalid parameters")
		}
		for _, group := range groups {
			if group == nil || strings.TrimSpace(*group) == "" {
				return common.NewMessage("Invalid parameters")
			}
		}
	}
	return nil
}

func (options userHookOptions) load() error {
	if err := options.validate(); err != nil {
		return err
	}
	return options.publish()
}

func (options userHookOptions) publish() error {
	if len(options) == 0 {
		return nil
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	if err := config.GlobalConfig.LoadFromDB(options); err != nil {
		return err
	}
	maps.Copy(common.OptionMap, options)
	user_hook.UpdateAndSync()
	return nil
}
