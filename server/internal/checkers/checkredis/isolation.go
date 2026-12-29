package checkredis

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/redis/go-redis/v9"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

//nolint:gochecknoinits // The driver's logger is process-global, and the child entry point runs before main.
func init() {
	redis.SetLogger(redisLogger{})

	// Last: in the child it does not return.
	isolation.Serve(checkerdef.CheckTypeRedis, runIsolated)
}

// runIsolated runs the check in the child.
func runIsolated(ctx context.Context, config json.RawMessage) (*checkerdef.Result, error) {
	cfg := &RedisConfig{}
	if err := json.Unmarshal(config, cfg); err != nil {
		return nil, fmt.Errorf("decoding the config: %w", err)
	}

	return (&RedisChecker{}).execute(ctx, cfg)
}
