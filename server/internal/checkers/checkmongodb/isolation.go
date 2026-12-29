package checkmongodb

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

//nolint:gochecknoinits // The child entry point must run before main.
func init() {
	isolation.Serve(checkerdef.CheckTypeMongoDB, runIsolated)
}

// runIsolated runs the check in the child.
func runIsolated(ctx context.Context, config json.RawMessage) (*checkerdef.Result, error) {
	cfg := &MongoDBConfig{}
	if err := json.Unmarshal(config, cfg); err != nil {
		return nil, fmt.Errorf("decoding the config: %w", err)
	}

	return (&MongoDBChecker{}).execute(ctx, cfg)
}
