package gatekeep

import (
	"strings"
	"testing"
	"time"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/stretchr/testify/require"
)

func TestRuleHelpExamples(t *testing.T) {
	tag := "NLL"
	input := Input{
		Username: "fixture", Names: []string{"fixture", "promotional"},
		AccountAge: 10 * 24 * time.Hour, DidRejoin: true, ServerTag: &tag,
		Available: map[string]bool{
			"username": true, "names": true, "account_age": true, "bot": true,
			"did_rejoin": true, "display_name": true, "server_tag": true,
			"automod_quarantined_username": true,
		},
	}
	var documentedFunctions []string
	for _, function := range RuleFunctionHelp() {
		name, _, _ := strings.Cut(function.Label, "(")
		documentedFunctions = append(documentedFunctions, name)
	}
	require.ElementsMatch(t, ruleBuiltins, documentedFunctions)
	for _, help := range append(RuleSyntaxHelp(), RuleFunctionHelp()...) {
		t.Run(help.Label, func(t *testing.T) {
			policy := CompileRules([]model.GatekeepRule{{Name: help.Label, Expression: help.Example, Enabled: true}})
			require.Empty(t, policy.Issues(), help.Example)
			outcome := policy.Evaluate(input).Outcomes[0]
			require.NoError(t, outcome.Err, help.Example)
			require.True(t, outcome.Matched, help.Example)
		})
	}
}
