package gatekeep

import (
	"path/filepath"
	"strings"

	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestCompileRulesValidation(t *testing.T) {
	id := uuid.NewString()
	rules := []model.GatekeepRule{
		{ID: id, Name: " Real Rule ", Enabled: true, Expression: `username == "example"`},
		{Name: "real rule", Expression: `true`},
		{Name: "Syntax", Expression: `username ==`},
		{Name: "Field", Expression: `member.pending == true`},
		{Name: "Type", Expression: `"no"`},
		{Name: "Dynamic", Expression: `get([true, "no"], 1)`},
		{Name: "Disabled blank", Enabled: false},
	}
	compiled := CompileRules(rules)
	require.Equal(t, id, compiled.rules[0].Rule.ID)
	require.Equal(t, "Real Rule", compiled.rules[0].Rule.Name)
	require.NotNil(t, compiled.rules[0].program)
	_, err := uuid.Parse(compiled.rules[1].Rule.ID)
	require.NoError(t, err)
	require.Len(t, compiled.issues, len(rules)-1)
	for i, issue := range compiled.issues {
		require.Equal(t, compiled.rules[i+1].Rule.Name, issue.RuleName)
		require.Equal(t, i+2, issue.RuleNumber)
		if i >= 1 && i <= 4 {
			require.Positive(t, issue.Line)
			require.Positive(t, issue.Column)
		}
	}
}

func TestRuleLimitsAndReferences(t *testing.T) {
	source := `any(names, lower(#) matches "^example$") || account_age < duration("720h") || did_rejoin`
	compiled := CompileRules([]model.GatekeepRule{{Name: "Supported", Enabled: true, Expression: source}})
	require.Empty(t, compiled.issues)
	require.Equal(t, []string{"account_age", "did_rejoin", "names"}, compiled.rules[0].inputs)
	matched, err := compiled.rules[0].run(Input{Names: []string{"EXAMPLE"}})
	require.NoError(t, err)
	require.True(t, matched)
	for _, source := range []string{
		`user[names[0]] == "bob"`, `user.username == "bob"`, `member.role_ids != nil`,
		`role_ids != nil`, `collectibles != nil`, `flags_raw > 0`, `joined_at != nil`, `evaluated_at != nil`, `available[names[0]]`, `"xxx" == repeat("x", 3)`,
		`len(0..4) > 0`, `now() > date("2026-01-01")`, `user.created_at.IsZero()`,
		`any(names, any(names, any(names, # == "x")))`,
		strings.Repeat(" ", MaxExpressionBytes) + "false", strings.Repeat("!", MaxExpressionNodes+1) + "true",
	} {
		policy := CompileRules([]model.GatekeepRule{{Name: "Rejected", Enabled: true, Expression: source}})
		require.Len(t, policy.issues, 1, "should reject %.80q", source)
	}
	require.Len(t, CompileRules(make([]model.GatekeepRule, MaxRules+1)).issues, 1)

	bounded := CompileRules([]model.GatekeepRule{{Name: "Budget", Enabled: true, Expression: `len(map(names, map(names, #))) == 0`}})
	require.Empty(t, bounded.issues)
	_, err = bounded.rules[0].run(Input{Names: make([]string, 350)})
	require.ErrorContains(t, err, "memory budget")
}

func TestEvaluateRulesInOrder(t *testing.T) {
	rules := []model.GatekeepRule{
		{Name: "First", Enabled: true, Expression: `username == "example"`},
		{Name: "Missing tag", Enabled: true, Expression: `false && server_tag != nil`},
		{Name: "Second", Enabled: true, Expression: `account_age < duration("720h")`},
		{Name: "Disabled", Enabled: false, Expression: `true`},
		{Name: "Runtime error", Enabled: true, Expression: `names[10] == "example"`},
	}
	policy := CompileRules(rules)
	require.Empty(t, policy.issues)
	input := Input{Username: "example", Available: map[string]bool{"username": true, "account_age": true, "names": true}}
	result := policy.Evaluate(input)
	require.False(t, result.Approve)
	require.Len(t, result.Outcomes, 4)
	require.True(t, result.Outcomes[0].Matched)
	require.ErrorContains(t, result.Outcomes[1].Err, "server_tag")
	require.True(t, result.Outcomes[2].Matched)
	require.Error(t, result.Outcomes[3].Err)
	require.Equal(t, []string{"account_age", "names", "server_tag", "username"}, policy.NeededInputs())

	clean := CompileRules([]model.GatekeepRule{{Name: "Young account", Enabled: true, Expression: `account_age < duration("720h")`}})
	input.AccountAge = 720 * time.Hour
	require.True(t, clean.Evaluate(input).Approve)
	input.AccountAge--
	require.False(t, clean.Evaluate(input).Approve)
	for _, rules := range [][]model.GatekeepRule{nil, {rules[3]}} {
		result := CompileRules(rules).Evaluate(input)
		require.False(t, result.Approve)
		require.Empty(t, result.Outcomes)
		require.Equal(t, "no enabled rules", result.Reasons[0].Error)
	}
}

func TestCommittedRuleCache(t *testing.T) {
	cache := newPolicyCache(2)
	rule := model.GatekeepRule{ID: uuid.NewString(), Name: "Saved", Enabled: true, Expression: "false"}
	first := cache.committed(42, 1, []model.GatekeepRule{rule})
	require.True(t, first.Evaluate(Input{}).Approve)
	require.Same(t, first.rules[0].program, cache.committed(42, 1, []model.GatekeepRule{rule}).rules[0].program)
	draft := rule
	draft.Expression = "true"
	require.False(t, CompileRules([]model.GatekeepRule{draft}).Evaluate(Input{}).Approve)
	require.True(t, cache.committed(42, 1, []model.GatekeepRule{rule}).Evaluate(Input{}).Approve)

	cache.invalidate(42, 2)
	second := cache.committed(42, 2, []model.GatekeepRule{draft})
	require.False(t, second.Evaluate(Input{}).Approve)
	require.NotSame(t, first.rules[0].program, second.rules[0].program)
	cache.committed(43, 1, nil)
	cache.committed(44, 1, nil)
	require.Len(t, cache.byGuild, 2)

	bad := rule
	bad.Expression = `user.username == "example"`
	recovered := newPolicyCache(2).committed(42, 3, []model.GatekeepRule{bad})
	require.False(t, recovered.Evaluate(Input{}).Approve)
	require.ErrorContains(t, recovered.Evaluate(Input{}).Outcomes[0].Err, "user.username")
}

func TestPolicySaveInvalidatesCommittedCache(t *testing.T) {
	const guild = 43121
	previous := model.DB
	t.Cleanup(func() { model.DB = previous })
	db, err := model.InitDB(filepath.Join(t.TempDir(), "policy.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	store := model.GatekeepStore{DB: db}
	rules := []model.GatekeepRule{{ID: uuid.NewString(), Name: "Saved", Enabled: true, Expression: "false"}}
	require.NoError(t, SaveConfiguration(store, guild, model.GatekeepConditional, model.GatekeepConfig{}, &rules))
	config, saved, err := store.Config(guild, model.GatekeepConditional)
	require.NoError(t, err)
	committedPolicies.committed(guild, config.Revision, saved)
	require.Contains(t, committedPolicies.byGuild, snowflake.ID(guild))

	rules[0].Expression = "true"
	require.ErrorIs(t, SaveConfiguration(store, guild, model.GatekeepConditional, model.GatekeepConfig{}, &rules), model.ErrGatekeepStale)
	require.Contains(t, committedPolicies.byGuild, snowflake.ID(guild))
	require.NoError(t, SaveConfiguration(store, guild, model.GatekeepConditional, config, &rules))
	require.NotContains(t, committedPolicies.byGuild, snowflake.ID(guild))
	config, saved, err = store.Config(guild, model.GatekeepConditional)
	require.NoError(t, err)
	require.False(t, committedPolicies.committed(guild, config.Revision, saved).Evaluate(Input{}).Approve)
}

func TestDocumentedRules(t *testing.T) {
	policy := CompileRules(ExampleRules())
	require.Empty(t, policy.Issues())
	input := Input{
		Names: []string{"ordinary member"}, AccountAge: 721 * time.Hour,
		Available: map[string]bool{"names": true, "account_age": true, "automod_quarantined_username": true},
	}
	require.True(t, policy.Evaluate(input).Approve)
	input.AccountAge = 719 * time.Hour
	input.Names = append(input.Names, "FREE_Nitro")
	input.AutoModQuarantinedUsername = true
	result := policy.Evaluate(input)
	require.False(t, result.Approve)
	require.Len(t, result.Reasons, len(ExampleRules()))
	for i, rule := range ExampleRules() {
		require.Equal(t, rule.Name, result.Reasons[i].RuleName)
		require.Empty(t, result.Reasons[i].Error)
	}
}

func TestEvaluateTagAndMembershipSignals(t *testing.T) {
	policy := CompileRules([]model.GatekeepRule{
		{Name: "Server tag", Enabled: true, Expression: `server_tag == "NLL"`},
		{Name: "Rejoin", Enabled: true, Expression: `did_rejoin`},
		{Name: "Blocked tag", Enabled: true, Expression: `automod_quarantined_guild_tag`},
	})
	require.Empty(t, policy.Issues())
	tag := "NLL"
	input := Input{ServerTag: &tag, DidRejoin: true, AutoModQuarantinedGuildTag: true,
		Available: map[string]bool{"server_tag": true, "did_rejoin": true, "automod_quarantined_guild_tag": true}}
	result := policy.Evaluate(input)
	require.Len(t, result.Reasons, 3)
	for _, outcome := range result.Outcomes {
		require.NoError(t, outcome.Err)
		require.True(t, outcome.Matched)
	}

	input.ServerTag = nil
	input.DidRejoin = false
	input.AutoModQuarantinedGuildTag = false
	require.True(t, policy.Evaluate(input).Approve)
}
