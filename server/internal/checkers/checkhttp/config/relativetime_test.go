package config

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestResolveRelativeTime(t *testing.T) {
	t.Parallel()

	now := time.UnixMilli(1_730_000_000_500)

	tests := []struct {
		value string
		want  string
		ok    bool
	}{
		{value: "$now", want: "1730000000", ok: true},
		{value: "$nowMs", want: "1730000000500", ok: true},
		{value: "$nowMs - 2h", want: "1729992800500", ok: true},
		{value: "$nowMs-2h", want: "1729992800500", ok: true},
		{value: " $now + 1h30m ", want: "1730005400", ok: true},
		{value: "$nowMs - 250ms", want: "1730000000250", ok: true},
		{value: "1730000000"},
		{value: ""},
		{value: "$"},
		{value: "$nowish"},
		{value: "$now - "},
		{value: "$now 2h"},
		{value: "$now - 2"},
		{value: "$now - 2d"},
		{value: "$now - -2h"},
		{value: "$now - 2h - 1h"},
		{value: "$now * 2"},
		{value: "2h - $now"},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			got, ok := resolveRelativeTime(tt.value, now)
			r.Equal(tt.ok, ok)
			r.Equal(tt.want, got)

			node := AssertionNode{Type: NodeTypeAssertion, Path: "$.last_seen", Operator: OpGte, Value: tt.value}
			if tt.ok || tt.value == "1730000000" {
				r.NoError(node.Validate())
			} else {
				r.ErrorIs(node.Validate(), errNumericValueRequired)
			}
		})
	}
}

func TestEvaluateRelativeTime(t *testing.T) {
	t.Parallel()

	now := time.UnixMilli(1_730_000_000_000)
	eval := func(t *testing.T, operator, value, body string) AssertionResult {
		t.Helper()

		var data any
		require.NoError(t, json.Unmarshal([]byte(body), &data))

		node := AssertionNode{Type: NodeTypeAnd, Children: []AssertionNode{
			{Type: NodeTypeAssertion, Path: "$.last_seen", Operator: operator, Value: value},
		}}

		return node.evaluateAt(data, now).Children[0]
	}

	t.Run("fresh milliseconds pass", func(t *testing.T) {
		t.Parallel()
		require.True(t, eval(t, OpGte, "$nowMs - 2h", `{"last_seen":1729999400000}`).Pass)
	})

	t.Run("stale milliseconds fail and show both numbers in full", func(t *testing.T) {
		t.Parallel()

		r := require.New(t)
		result := eval(t, OpGte, "$nowMs - 2h", `{"last_seen":1729989200000}`)
		r.False(result.Pass)
		r.Equal("1729992800000", result.Expected)
		r.Equal("1729989200000", result.Actual)
	})

	t.Run("seconds", func(t *testing.T) {
		t.Parallel()
		require.True(t, eval(t, OpGt, "$now - 1m", `{"last_seen":1729999970}`).Pass)
		require.False(t, eval(t, OpGt, "$now - 1m", `{"last_seen":1729999900}`).Pass)
	})

	t.Run("a textual operator compares the text as written", func(t *testing.T) {
		t.Parallel()

		r := require.New(t)
		result := eval(t, OpEq, "$now", `{"last_seen":"$now"}`)
		r.True(result.Pass)
		r.Equal("$now", result.Expected)
	})
}

func TestUsesRelativeTime(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.True((&AssertionNode{Operator: OpGte, Value: "$nowMs - 2h"}).UsesRelativeTime())
	r.False((&AssertionNode{Operator: OpGte, Value: "5"}).UsesRelativeTime())
	r.False((&AssertionNode{Operator: OpEq, Value: "$now"}).UsesRelativeTime())
}
