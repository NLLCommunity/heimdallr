package gatekeep

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestValidateRules(t *testing.T) {
	for _, expression := range []string{"member.id == 1", `user.username != ""`, "member.pending", "infraction_weights() != nil",
		"member.username", "true &&", "has_recorded_kick(1)", "has_role(1)", "member.username matches \"[\"", "$env != nil",
		"member.joined_at < now()", `"early_supporter" in member.public_flags`, "member.created_at.IsZero()",
		"let method = member.timeout_until.IsZero; method()"} {
		_, err := ValidateRules([]model.GatekeepRule{{Name: "Join policy", Expression: expression}})
		require.ErrorContains(t, err, "Join policy", expression)
	}
	_, err := ValidateRules(make([]model.GatekeepRule, MaxRules+1))
	require.Error(t, err)
	_, err = ValidateRules([]model.GatekeepRule{{Name: "Long rule", Expression: strings.Repeat(" ", MaxExpressionBytes) + "true"}})
	require.Error(t, err)
}

func TestRoleRuleRequiresValidRoleID(t *testing.T) {
	member := discord.Member{RoleIDs: []snowflake.ID{100}}
	for _, tc := range []struct {
		expression string
		admit      bool
		invalidID  bool
	}{
		{expression: `has_role("100")`, admit: true},
		{expression: `has_role("200")`},
		{expression: `!has_role("invalid")`, invalidID: true},
	} {
		t.Run(tc.expression, func(t *testing.T) {
			decision := EvaluateRules(10, member, []model.GatekeepRule{{Name: "Role check", Expression: tc.expression, Enabled: true}})
			require.Equal(t, tc.admit, decision.Admit)
			if tc.invalidID {
				require.Len(t, decision.Errors, 1)
				require.ErrorContains(t, decision.Errors[0], "has_role requires a Discord role ID")
			} else {
				require.Empty(t, decision.Errors)
			}
		})
	}
}

func TestValidateRejectsNestedPredicatesWithinExpressionBudget(t *testing.T) {
	expression := strings.Repeat("all([1], ", 24) + "true" + strings.Repeat(")", 24)
	_, err := ValidateRules([]model.GatekeepRule{{Name: "Nested", Expression: expression}})
	require.ErrorContains(t, err, "nested collection predicates")
}

func TestEvaluateRulesCollectsFailuresAndUpdatesVisibility(t *testing.T) {
	database := openRuleTestDB(t)
	member := discord.Member{User: discord.User{ID: 20}}
	const guildID = 10
	rules := []model.GatekeepRule{
		{Name: "Account name", Expression: `member.username != ""`, Enabled: true},
		{Name: "Kick rule", Expression: `false && !has_recorded_kick()`, Enabled: true},
		{Name: "Disabled", Expression: `false`},
	}
	decision := EvaluateRules(guildID, member, rules)
	require.False(t, decision.Admit)
	require.Equal(t, []string{"Account name"}, decision.FailedPublicRules)
	require.Equal(t, []string{"Kick rule"}, decision.FailedPrivateRules)

	rules[1].Expression = "false"
	decision = EvaluateRules(guildID, member, rules)
	require.Empty(t, decision.FailedPrivateRules)
	require.Equal(t, []string{"Account name", "Kick rule"}, decision.FailedPublicRules)

	require.False(t, EvaluateRules(guildID, member, rules[2:]).Admit)
	require.True(t, EvaluateRules(guildID, member, []model.GatekeepRule{
		{Name: "No kicks", Expression: "last_kick_at() == nil && !has_recorded_kick()", Enabled: true},
	}).Admit)

	require.NoError(t, database.Migrator().DropTable(&model.GatekeepKick{}))
	decision = EvaluateRules(guildID, member, []model.GatekeepRule{
		{Name: "No kicks", Expression: "!has_recorded_kick()", Enabled: true},
		{Name: "Other rule", Expression: "false", Enabled: true},
	})
	require.False(t, decision.Admit)
	require.Equal(t, []string{"Other rule"}, decision.FailedPublicRules)
	require.Equal(t, []string{"No kicks"}, decision.FailedPrivateRules)
	require.Len(t, decision.Errors, 1)
	require.True(t, EvaluateRules(guildID, member, []model.GatekeepRule{
		{Name: "Short circuit", Expression: "true || !has_recorded_kick()", Enabled: true},
	}).Admit)
}

func TestRuleContextUsesGuildHistoryAndJoinTime(t *testing.T) {
	db := openRuleTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	userID := snowflake.New(now.Add(-30 * 24 * time.Hour))
	member := discord.Member{
		User:  discord.User{ID: userID, Username: "Example"},
		Flags: discord.MemberFlagDidRejoin, JoinedAt: &now,
	}
	const guildID = 10
	for _, guild := range []snowflake.ID{guildID, 11} {
		require.NoError(t, db.Create(&model.Infraction{GuildID: guild, UserID: userID, Weight: 2,
			Timestamp: now.Add(-10 * 24 * time.Hour)}).Error)
	}
	require.NoError(t, db.Create(&model.Infraction{GuildID: guildID, UserID: userID, Timestamp: now.Add(-100 * 24 * time.Hour)}).Error)
	settings, err := model.GetGuildSettings(guildID)
	require.NoError(t, err)
	settings.InfractionHalfLifeDays = 10
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "InfractionHalfLifeDays"))
	require.NoError(t, db.Create(&model.AuditLogEntry{GuildID: guildID, TargetID: &userID, EventType: "member.timeout_add", CreatedAt: now}).Error)
	require.NoError(t, model.RecordGatekeepKick(11, userID, now))

	passes := func(expression string) bool {
		rules := []model.GatekeepRule{{Name: "Policy", Expression: expression, Enabled: true}}
		_, err := ValidateRules(rules)
		require.NoError(t, err)
		decision := EvaluateRules(guildID, member, rules)
		require.Empty(t, decision.Errors)
		return decision.Admit
	}
	require.True(t, passes(`member.did_rejoin && count(infraction_dates(), # > now() - duration("2160h")) < 2`))
	require.True(t, passes(`infraction_count() == 2 && infraction_score() > 0.95 && infraction_score() <= 1.05`))
	require.True(t, passes(`member.did_rejoin && member.created_at < now() && !member.has_custom_avatar`))
	require.True(t, passes(`last_timeout_at() == date("`+now.Format(time.RFC3339)+`") && !member.is_timed_out && !has_recorded_kick()`))
	require.NoError(t, db.Where("guild_id = ?", guildID).Delete(&model.AuditLogEntry{}).Error)
	member.CommunicationDisabledUntil = new(now.Add(time.Hour))
	require.True(t, passes(`last_timeout_at() == nil && member.is_timed_out && member.timeout_until > now()`))

	for i, admit := range []bool{false, false, false, true, true} {
		template := RuleTemplates[i]
		require.Equal(t, admit, passes(template.Expression), template.Name)
	}
	require.True(t, passes(strings.Replace(RuleTemplates[0].Expression, "30", "29.9", 1)))
	require.False(t, passes(strings.Replace(RuleTemplates[3].Expression, "1", "0.95", 1)))
	exact, pattern := RuleTemplates[1].Expression, RuleTemplates[2].Expression
	require.True(t, passes(strings.Replace(exact, `"example"`, `"example's \"friend\""`, 1)))
	require.True(t, passes(strings.Replace(pattern, `"(?i)^example$"`, `"^EXAMPLE$"`, 1)))
	member.User.GlobalName = new("Different")
	member.Nick = new("Guild name")
	require.False(t, passes(strings.Replace(exact, `"example"`, `"different"`, 1)))
	require.False(t, passes(strings.Replace(pattern, `"(?i)^example$"`, `"^Guild"`, 1)))
	member.User.GlobalName = new("Οδυσσεύς")
	require.False(t, passes(strings.Replace(exact, `"example"`, `"ΟΔΥΣΣΕΎΣ"`, 1)))
	require.NoError(t, model.RecordGatekeepKick(guildID, userID, now))
	require.False(t, passes(RuleTemplates[4].Expression))
}

func TestScoreRuleNamesAreReservedForModerators(t *testing.T) {
	openRuleTestDB(t)
	const guildID, userID = 10, 20
	member := discord.Member{User: discord.User{ID: userID}}
	_, err := model.CreateInfraction(guildID, userID, 30, "test infraction", 2, false)
	require.NoError(t, err)
	rules := []model.GatekeepRule{
		{Name: "Severity", Expression: "infraction_score() <= 1", Enabled: true},
		{Name: "Compound score", Expression: "false && infraction_score() <= 1", Enabled: true},
		{Name: "Ordinary", Expression: `member.username == "infraction_score()"`, Enabled: true},
	}
	memberFacing, err := ValidateRules(rules)
	require.NoError(t, err)
	require.Equal(t, []string{"Ordinary"}, memberFacing)
	decision := EvaluateRules(guildID, member, rules)
	require.False(t, decision.Admit)
	require.Empty(t, decision.Errors)
	require.Equal(t, []string{"Ordinary"}, decision.FailedPublicRules)
	require.Equal(t, []string{"Severity", "Compound score"}, decision.FailedPrivateRules)
}

func TestRuleContextTreatsOnlyFutureTimeoutsAsActive(t *testing.T) {
	evaluatedAt := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		expiry *time.Time
		active bool
	}{
		{"unset", nil, false},
		{"expired", new(evaluatedAt.Add(-time.Second)), false},
		{"expires now", &evaluatedAt, false},
		{"active", new(evaluatedAt.Add(time.Second)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := newRuleEnvironment(10, discord.Member{CommunicationDisabledUntil: tc.expiry}, evaluatedAt).Member
			require.Equal(t, tc.active, input.IsTimedOut)
			if tc.active {
				require.Equal(t, tc.expiry, input.TimeoutUntil)
			} else {
				require.Nil(t, input.TimeoutUntil)
			}
		})
	}
}

func openRuleTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "rules.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })
	return db
}
