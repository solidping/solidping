package checkworker

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkmqtt/mqtttest"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/resultscript"
)

func (e *listenE2E) setConfig(check *models.Check, key string, value any) {
	e.t.Helper()

	config := models.JSONMap{}
	for k, v := range check.Config {
		config[k] = v
	}

	config[key] = value
	check.Config = config

	// The job carries a copy of the config, which the API writes with it.
	require.NoError(e.t, e.env.db.UpdateCheck(e.env.ctx, check.UID, &models.CheckUpdate{Config: &config}))

	_, err := e.env.db.DB().NewUpdate().Model((*models.CheckJob)(nil)).
		Set("config = ?", config).Where("check_uid = ?", check.UID).Exec(e.env.ctx)
	require.NoError(e.t, err)
}

// Result scripts through a real worker (spec 2026-12-29-01): the broker check's
// own, then the one of a check listening through it, on the last message only.
//
//nolint:paralleltest // runs a whole worker and an evaluator on one database, step by step
func TestResultScriptsThroughTheWorker(t *testing.T) {
	r := require.New(t)

	broker := mqtttest.New()
	host, port := broker.Start(t, "127.0.0.1:0")
	e := newListenE2E(t, host, port)

	e.setConfig(e.broker, checkerdef.ResultScriptConfigKey,
		`return { status: "warning", output: { message: "always" }, metrics: { seen: 1 } };`)
	e.setConfig(e.listen, checkerdef.ResultScriptConfigKey,
		`return { status: value > 30 ? "down" : value > 25 ? "warning" : "up",
			output: { message: "it is " + value }, metrics: { temp: value } };`)

	first := e.runBroker()
	r.Equal(checkerdef.StatusWarning, statusOf(t, first), "output: %v", first.Output)
	r.Equal("always", first.Output[checkerdef.OutputKeyError])
	r.EqualValues(1, first.Metrics["seen"])

	for _, step := range []struct {
		messages []string
		want     checkerdef.Status
		temp     float64
		message  string
	}{
		{messages: []string{"40", "21"}, want: checkerdef.StatusUp, temp: 21, message: "Message on time"},
		{
			messages: []string{"27"}, want: checkerdef.StatusWarning, temp: 27,
			message: "Last message reported a warning: it is 27",
		},
		{
			messages: []string{"31"}, want: checkerdef.StatusDown, temp: 31,
			message: "Last message failed its assertions: it is 31",
		},
	} {
		for _, message := range step.messages {
			broker.Publish("plant/line1/temp", message)
		}

		e.runBroker()

		signals, err := e.runner.backend.LastSignals(e.env.ctx, e.env.org.UID, []string{e.listen.UID})
		r.NoError(err)

		signal := signals[e.listen.UID]
		r.NotNil(signal)
		r.Equal(step.want, statusOf(t, signal), "output: %v", signal.Output)
		r.InDelta(step.temp, signal.Metrics["temp"], 0.001)

		verdict := e.judgeListen()
		r.Equal(step.want, statusOf(t, verdict), "output: %v", verdict.Output)
		r.Equal(step.message, verdict.Output[outputKeyMessage])
		r.NotContains(verdict.Output, checkerdef.OutputKeyResultScript, "an evaluation is never judged")
	}
}

// A warning beat counts as received, until the period is over.
func TestPassiveEvaluatorWarningBeat(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		age     time.Duration
		want    models.ResultStatus
		message string
	}{
		"recent": {
			age: 10 * time.Second, want: models.ResultStatusWarning,
			message: "Last heartbeat reported a warning: few rows",
		},
		"overdue": {age: 50 * time.Minute, want: models.ResultStatusDown, message: "Heartbeat overdue"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			env, ctx := newPassiveEvalEnv(t)
			evaluator := env.evaluator(t, "jobs-node-a")

			check, _ := env.passiveCheck(t, checkerdef.CheckTypeHeartbeat)
			env.age(t, check, time.Hour)

			row := models.NewResult(env.org.UID, check.UID, models.ResultStatusWarning, 0)
			row.PeriodStart = time.Now().Add(-tt.age)
			row.Output = models.JSONMap{
				"message": "few rows", checkerdef.OutputKeyError: "few rows",
				checkerdef.OutputKeyResultScript: map[string]any{"status": "warning"},
			}
			r.NoError(env.db.CreateResult(ctx, row))

			_, _, err := evaluator.RunOnce(ctx)
			r.NoError(err)

			rows := env.evaluations(t, check.UID)
			r.Len(rows, 1)
			r.Equal(int(tt.want), *rows[0].Status, "output: %v", rows[0].Output)
			r.Equal(tt.message, rows[0].Output[outputKeyMessage])
		})
	}
}

// Many checks listening through one broker check are all judged: they wait for
// each other rather than fill the organization's queue, where those over the
// limit would be refused.
//
//nolint:paralleltest // changes the limits of the process
func TestSignalScriptsOfManyListeners(t *testing.T) {
	t.Cleanup(func() { resultscript.SetOneOrganization(false) })

	for name, oneOrganization := range map[string]bool{"shared process": false, "one organization": true} {
		t.Run(name, func(t *testing.T) {
			resultscript.SetOneOrganization(oneOrganization)
			requireManyListenersJudged(t)
		})
	}
}

func requireManyListenersJudged(t *testing.T) {
	t.Helper()

	const listeners = 40

	r := require.New(t)
	share := &checkerdef.BrokerShare{}
	signals := make([]checkerdef.BrokerSignal, 0, listeners)

	for i := range listeners {
		uid := "listener-" + strconv.Itoa(i)
		share.Listeners = append(share.Listeners, checkerdef.BrokerListener{
			CheckUID: uid,
			Config:   map[string]any{checkerdef.ResultScriptConfigKey: `return {status: "warning", metrics: {v: value}};`},
		})
		signals = append(signals, checkerdef.BrokerSignal{
			CheckUID: uid, Status: checkerdef.StatusUp, Payload: []byte(strconv.Itoa(i)),
		})
	}

	share.SetSignals(signals)
	// Without signalScriptsBudget: under the race detector each script process
	// takes about a second, and 40 of them more than the budget. This is about
	// the queue.
	applySignalScripts(t.Context(), "org-many-listeners", share)

	for i, signal := range share.Signals() {
		r.Equal(checkerdef.StatusWarning, signal.Status, "output: %v", signal.Output)
		r.EqualValues(i, signal.Metrics["v"])
	}
}
