package checkagent_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkagent"
	"github.com/fclairamb/solidping/server/internal/db/models"
)

func TestResultAgentUID(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	worker, private, cloud := "w1", "@home", "eu"
	row := func(periodType string, region, workerUID *string) *models.Result {
		return &models.Result{PeriodType: periodType, Region: region, WorkerUID: workerUID}
	}

	uid, ok := checkagent.ResultAgentUID(row(models.PeriodTypeRaw, &private, &worker))
	r.True(ok)
	r.Equal(worker, uid)

	for _, result := range []*models.Result{
		nil,
		row(models.PeriodTypeHour, &private, &worker),
		row(models.PeriodTypeRaw, &cloud, &worker),
		row(models.PeriodTypeRaw, nil, &worker),
		row(models.PeriodTypeRaw, &private, nil),
	} {
		_, ok = checkagent.ResultAgentUID(result)
		r.False(ok)
	}
}
