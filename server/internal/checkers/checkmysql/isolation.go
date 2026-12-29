package checkmysql

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/go-sql-driver/mysql"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

//nolint:gochecknoinits // The driver's logger is process-global, and the child entry point runs before main.
func init() {
	// SetLogger only fails on a nil logger.
	_ = mysql.SetLogger(mysqlLogger{})

	// Last: in the child it does not return.
	isolation.Serve(checkerdef.CheckTypeMySQL, runIsolated)
}

// runIsolated runs the check in the child.
func runIsolated(ctx context.Context, config json.RawMessage) (*checkerdef.Result, error) {
	cfg := &MySQLConfig{}
	if err := json.Unmarshal(config, cfg); err != nil {
		return nil, fmt.Errorf("decoding the config: %w", err)
	}

	return (&MySQLChecker{}).execute(ctx, cfg)
}
