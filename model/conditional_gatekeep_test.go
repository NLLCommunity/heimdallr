package model

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestConditionalGatekeepSettingsRoundTrip(t *testing.T) {
	openGatekeepTestDB(t, filepath.Join(t.TempDir(), "conditional.db"))
	require.NoError(t, UpdateGatekeepSettings(1, nil, map[string]any{"approved_message": "Manual welcome"}))
	policy := ConditionalGatekeepSettings{
		GuildID: 1,
		Rules: []GatekeepRule{{Name: "Account age", Expression: "member.account_age_days > 30", Enabled: true},
			{Name: "Previous kick", Expression: "!has_recorded_kick()"}},
		Pending:                   GatekeepNotice{Channel: 2, Text: "Pending"},
		Admission:                 GatekeepNotice{Channel: 3, UseV2: true, Components: `[{"type":10,"content":"Welcome"}]`},
		ShowFailedRules:           true,
		AlertOnPrivateRuleFailure: true,
	}
	require.NoError(t, SaveGatekeepConfiguration(1, map[string]any{"method": GatekeepConditional}, nil, &policy))
	shared, manual, got, err := GetGatekeepPolicies(1)
	require.NoError(t, err)
	require.Equal(t, GatekeepConditional, shared.Method)
	require.Equal(t, "Manual welcome", manual.ApprovedMessage)
	require.Equal(t, policy, got)

	require.NoError(t, DB.Exec(`CREATE TRIGGER reject_conditional BEFORE UPDATE ON conditional_gatekeep_settings
		BEGIN SELECT RAISE(ABORT, 'conditional settings rejected'); END`).Error)
	require.ErrorContains(t, SaveGatekeepConfiguration(1, map[string]any{"method": GatekeepManual}, nil, &policy), "conditional settings rejected")
	shared, err = GetGatekeepSettings(1)
	require.NoError(t, err)
	require.Equal(t, GatekeepConditional, shared.Method)
}

func TestRecordedKicksSurviveRetentionAndInitialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kicks.db")
	db := openGatekeepTestDB(t, path)
	now := time.Date(2026, 6, 1, 12, 0, 0, 123000000, time.UTC)
	target := snowflake.ID(10)
	for _, timestamp := range []time.Time{now.Add(-time.Hour), now} {
		require.NoError(t, db.Create(&AuditLogEntry{GuildID: 1, TargetID: &target, EventType: "guild.kick", CreatedAt: timestamp}).Error)
	}
	db = openGatekeepTestDB(t, path)
	kick, err := GetLastRecordedKick(1, target)
	require.NoError(t, err)
	require.NotNil(t, kick)
	require.True(t, now.Equal(*kick), "%s", kick)
	require.NoError(t, db.Where("1 = 1").Delete(&AuditLogEntry{}).Error)
	later := now.Add(time.Hour)
	require.NoError(t, RecordGatekeepKick(1, target, later))
	require.NoError(t, RecordGatekeepKick(1, target, now))
	openGatekeepTestDB(t, path)
	kick, err = GetLastRecordedKick(1, target)
	require.NoError(t, err)
	require.NotNil(t, kick)
	require.True(t, later.Equal(*kick))
	kick, err = GetLastRecordedKick(2, target)
	require.NoError(t, err)
	require.Nil(t, kick)
}

func TestLatestAuditTargetEventOrdersAbsoluteTime(t *testing.T) {
	db := openGatekeepTestDB(t, filepath.Join(t.TempDir(), "timeout.db"))
	member := snowflake.ID(4)
	earlier := time.Date(2026, 10, 25, 2, 45, 0, 0, time.FixedZone("CEST", 2*60*60))
	later := time.Date(2026, 10, 25, 2, 5, 0, 0, time.FixedZone("CET", 60*60))
	require.True(t, later.After(earlier))
	for _, at := range []time.Time{later, earlier} {
		require.NoError(t, db.Create(&AuditLogEntry{
			GuildID: 1, TargetID: &member, EventType: "member.timeout_add", CreatedAt: at,
		}).Error)
	}
	timeout, err := LatestAuditTargetEvent(1, member, "member.timeout_add")
	require.NoError(t, err)
	require.NotNil(t, timeout)
	require.True(t, timeout.Equal(later))
}

func TestGatekeepJoinReplayAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.db")
	db := openGatekeepTestDB(t, path)
	now := time.Now().UTC().Truncate(time.Millisecond)
	db.NowFunc = func() time.Time { return now }
	require.NoError(t, UpdateGatekeepSettings(1, map[string]any{"enabled": true, "method": GatekeepConditional}, nil))
	joined := now.Add(time.Second + 123*time.Microsecond)
	claimed, err := ClaimGatekeepJoin(1, 2, joined, true)
	require.NoError(t, err)
	require.True(t, claimed)
	openGatekeepTestDB(t, path)
	settings, err := GetGatekeepSettings(1)
	require.NoError(t, err)
	require.Equal(t, now.UnixMilli(), settings.ConditionalSinceMS)
	claimed, err = ClaimGatekeepJoin(1, 2, joined.Truncate(time.Millisecond), false)
	require.NoError(t, err)
	require.False(t, claimed)
	waiting, err := GetGatekeepOnboarding(1, 2)
	require.NoError(t, err)
	require.Equal(t, joined.UnixMicro(), waiting.JoinedAtMicros)
	_, _, claimed, err = CompleteGatekeepOnboarding(waiting)
	require.NoError(t, err)
	require.True(t, claimed)
	openGatekeepTestDB(t, path)
	claimed, err = ClaimGatekeepJoin(1, 2, joined, true)
	require.NoError(t, err)
	require.False(t, claimed)
	_, _, claimed, err = CompleteGatekeepOnboarding(waiting)
	require.NoError(t, err)
	require.False(t, claimed)
	require.NoError(t, UpdateGatekeepSettings(1, map[string]any{"enabled": false}, nil))
	settings, err = GetGatekeepSettings(1)
	require.NoError(t, err)
	require.Zero(t, settings.ConditionalSinceMS)
}
