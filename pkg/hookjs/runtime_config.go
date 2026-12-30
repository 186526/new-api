package hookjs

import (
	"fmt"
	"time"
)

// Config controls one Hook runtime. Zero values select the production defaults.
type Config struct {
	inputLimit  int
	actions     int
	memory      int
	Timeout     time.Duration
	PoolSize    int
	IdleTimeout time.Duration
	// now and timers are package-private test seams for idle reclamation and
	// timeout propagation. Production callers leave them nil.
	now func() time.Time
}

func normalizeConfig(config Config) (Config, error) {
	if config.Timeout == 0 {
		config.Timeout = DefaultTimeout
	}
	if config.Timeout <= 0 {
		return Config{}, fmt.Errorf("hookjs timeout must be positive")
	}
	if config.PoolSize == 0 {
		config.PoolSize = DefaultPoolSize
	}
	if config.PoolSize < 1 || config.PoolSize > 1024 {
		return Config{}, fmt.Errorf("hookjs pool size must be between 1 and 1024")
	}
	if config.IdleTimeout == 0 {
		config.IdleTimeout = DefaultIdleTimeout
	}
	if config.IdleTimeout <= 0 {
		return Config{}, fmt.Errorf("hookjs idle timeout must be positive")
	}
	if config.now == nil {
		config.now = time.Now
	}
	return config, nil
}
