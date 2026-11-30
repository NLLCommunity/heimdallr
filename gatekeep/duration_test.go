package gatekeep

import (
	"math"
	"testing"
	"time"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/stretchr/testify/require"
)

func TestGatekeepDuration(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"30d", 720 * time.Hour},
		{"1w2d12h", 228 * time.Hour},
		{"-1.5d30m", -36*time.Hour - 30*time.Minute},
		{"+.5w", 84 * time.Hour},
		{"1.d", 24 * time.Hour},
		{"0.0000000000001d", 8 * time.Nanosecond},
		{"1d3µs4ns", 24*time.Hour + 3*time.Microsecond + 4*time.Nanosecond},
		{"0", 0},
		{"-106751d23h47m16.854775808s", math.MinInt64},
	} {
		t.Run(tc.value, func(t *testing.T) {
			got, err := parseRuleDuration(tc.value)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
	for _, value := range []string{"5ns", "+1h2m3.5s", "0.0001µs", "-9223372036854775808ns"} {
		want, err := time.ParseDuration(value)
		require.NoError(t, err)
		got, err := parseRuleDuration(value)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	for _, value := range []string{"", "1mo", "1y", "1.2.3d", "1d-2h", "1d 2h", "d", "1week", "106752d", "1w9223372036854775807ns"} {
		_, err := parseRuleDuration(value)
		require.Error(t, err, "%q", value)
	}
}

func TestGatekeepDurationInRules(t *testing.T) {
	input := Input{AccountAge: 720 * time.Hour, Available: map[string]bool{"account_age": true, "username": true}}
	compiled := CompileRules([]model.GatekeepRule{
		{Name: "Days", Enabled: true, Expression: `account_age < duration("30d")`},
		{Name: "Hours", Enabled: true, Expression: `account_age < duration("720h")`},
		{Name: "Weeks", Enabled: true, Expression: `account_age < duration("4w2d")`},
	})
	require.Empty(t, compiled.Issues())
	require.True(t, compiled.Evaluate(input).Approve)
	input.AccountAge--
	for _, result := range compiled.Evaluate(input).Outcomes {
		require.True(t, result.Matched)
		require.NoError(t, result.Err)
	}
	for _, invalid := range []string{`duration("1mo")`, `duration("106752d")`, `duration(30)`} {
		result := CompileRules([]model.GatekeepRule{
			{Name: "Bad duration", Expression: "account_age < " + invalid},
		})
		require.Len(t, result.Issues(), 1)
		require.Positive(t, result.Issues()[0].Column)
	}
	dynamic := CompileRules([]model.GatekeepRule{
		{Name: "Dynamic duration", Enabled: true, Expression: `account_age < duration(username)`},
	})
	require.Empty(t, dynamic.Issues())
	input.Username = "30d"
	require.True(t, dynamic.Evaluate(input).Outcomes[0].Matched)
	input.Username = "invalid duration fixture"
	outcome := dynamic.Evaluate(input)
	require.False(t, outcome.Approve)
	require.ErrorContains(t, outcome.Outcomes[0].Err, "invalid duration")
	require.NotContains(t, outcome.Outcomes[0].Err.Error(), input.Username)
}
