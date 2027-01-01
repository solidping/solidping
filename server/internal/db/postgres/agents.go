package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// SetAgentParameters stores an agent's connection parameters on its agent
// row and, when workerUID is set, on its worker row. Nil or empty stores NULL.
func (s *Service) SetAgentParameters(
	ctx context.Context, agentUID, workerUID string, params *models.AgentParameters,
) error {
	var stored *string

	if !params.IsEmpty() {
		encoded, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("failed to encode agent parameters: %w", err)
		}

		value := string(encoded)
		stored = &value
	}

	if _, err := s.db.NewUpdate().
		Model((*models.Agent)(nil)).
		Set("parameters = ?::jsonb", stored).
		Where("uid = ?", agentUID).
		Where("deleted_at IS NULL").
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to update agent parameters: %w", err)
	}

	if workerUID == "" {
		return nil
	}

	if _, err := s.db.NewUpdate().
		Model((*models.Worker)(nil)).
		Set("parameters = ?::jsonb", stored).
		Where("uid = ?", workerUID).
		Exec(ctx); err != nil {
		return fmt.Errorf("failed to update worker parameters: %w", err)
	}

	return nil
}
