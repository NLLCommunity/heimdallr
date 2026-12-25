package model

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func openVotekickDB(t *testing.T, path string) {
	t.Helper()
	original := DB
	db, err := InitDB(path)
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = original; require.NoError(t, conn.Close()) })
}

func TestVotekickThresholdLimit(t *testing.T) {
	openVotekickDB(t, filepath.Join(t.TempDir(), "limits.db"))
	t.Setenv("HEIMDALLR_VOTEKICK_MAX_MESSAGE_THRESHOLD", "")
	settings, err := GetVotekickSettings(1)
	require.NoError(t, err)
	settings.Enabled = true
	for _, n := range []int{0, 250} {
		settings.MessageThreshold = n
		require.NoError(t, SaveVotekickSettings(settings, true))
	}
	settings.MessageThreshold = 251
	require.Error(t, SaveVotekickSettings(settings, true))
	t.Setenv("HEIMDALLR_VOTEKICK_MAX_MESSAGE_THRESHOLD", "300")
	require.NoError(t, SaveVotekickSettings(settings, true))
	joined := time.Now().UTC()
	require.NoError(t, StartVotekickActivity(1, 1, joined))
	t.Setenv("HEIMDALLR_VOTEKICK_MAX_MESSAGE_THRESHOLD", "50")
	effective, err := GetVotekickSettings(1)
	require.NoError(t, err)
	require.Equal(t, 50, effective.MessageThreshold)
	require.NoError(t, StartVotekickActivity(1, 1, joined))
	require.NoError(t, StartVotekickActivity(1, 2, joined))
	var thresholds []int
	require.NoError(t, DB.Model(&VotekickActivity{}).Order("user_id").Pluck("threshold", &thresholds).Error)
	require.Equal(t, []int{251, 50}, thresholds)
}

func TestVotekickMessageMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	joined := time.Now().UTC().Truncate(time.Millisecond)
	clock := joined.Add(time.Hour)
	// Seed the schema used by the JSON-backed activity tracker.
	legacy, err := gorm.Open(sqlite.Open(path))
	require.NoError(t, err)
	require.NoError(t, legacy.Exec(`CREATE TABLE votekick_activities (
		guild_id integer, user_id integer, joined_at datetime, threshold integer,
		message_ids text, clock_start_at datetime, PRIMARY KEY(guild_id, user_id))`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO votekick_activities VALUES
		(1, 2, ?, 3, '["1400000000000000123"]', NULL),
		(1, 3, ?, 1, NULL, ?)`, joined, joined, clock).Error)
	conn, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	t.Run("upgrade", func(t *testing.T) {
		openVotekickDB(t, path)
		require.False(t, DB.Migrator().HasColumn("votekick_activities", "message_ids"))
		require.NoError(t, RecordVotekickMessage(1, 2, joined, 1400000000000000123, clock))
		require.NoError(t, RecordVotekickMessage(1, 2, joined, 42, clock))
		requireVotekickIDs(t, 2)
	})
	openVotekickDB(t, path)
	require.NoError(t, RecordVotekickMessage(1, 2, joined, 42, clock))
	requireVotekickIDs(t, 2)
	require.NoError(t, RecordVotekickMessage(1, 2, joined, 41, clock.Add(time.Minute)))
	requireVotekickIDs(t, 0)
	var rows []VotekickActivity
	require.NoError(t, DB.Order("user_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.NotNil(t, rows[0].ClockStartAt)
	require.NotNil(t, rows[1].ClockStartAt)
	require.Equal(t, clock.Add(time.Minute), rows[0].ClockStartAt.UTC())
	require.Equal(t, clock, rows[1].ClockStartAt.UTC())
}

func requireVotekickIDs(t *testing.T, want int64) {
	t.Helper()
	var count int64
	require.NoError(t, DB.Table("votekick_activity_messages").Count(&count).Error)
	require.Equal(t, want, count)
}

func TestVotekickMessageCleanup(t *testing.T) {
	openVotekickDB(t, filepath.Join(t.TempDir(), "cleanup.db"))
	joined := time.Now().UTC().Truncate(time.Millisecond)
	DB.NowFunc = func() time.Time { return joined.Add(-time.Hour) }
	next := joined.Add(time.Hour)
	settings := VotekickSettings{GuildID: 1, Enabled: true, MessageThreshold: 3, NewcomerMinutes: 10, RequiredVotes: 2, VotingMinutes: 10}
	require.NoError(t, SaveVotekickSettings(settings, true))
	require.NoError(t, StartVotekickActivity(1, 2, joined))
	require.NoError(t, RecordVotekickMessage(1, 2, joined, 11, joined))
	require.NoError(t, StartVotekickActivity(1, 2, joined))
	requireVotekickIDs(t, 1)
	require.NoError(t, StartVotekickActivity(1, 2, next))
	requireVotekickIDs(t, 0)
	require.NoError(t, RecordVotekickMessage(1, 2, next, 12, next))
	require.NoError(t, EndVotekickActivity(1, 2, &joined))
	requireVotekickIDs(t, 1)
	require.NoError(t, EndVotekickActivity(1, 2, nil))
	requireVotekickIDs(t, 0)
}

func TestVotekickThresholdRollback(t *testing.T) {
	openVotekickDB(t, filepath.Join(t.TempDir(), "rollback.db"))
	joined := time.Now().UTC().Truncate(time.Millisecond)
	require.NoError(t, DB.Create(&VotekickActivity{GuildID: 1, UserID: 2, JoinedAt: joined, Threshold: 2}).Error)
	require.NoError(t, RecordVotekickMessage(1, 2, joined, 11, joined))
	require.NoError(t, DB.Exec(`CREATE TRIGGER fail_clock BEFORE UPDATE ON votekick_activities
 WHEN NEW.clock_start_at IS NOT NULL BEGIN SELECT RAISE(ABORT, 'clock failure'); END`).Error)
	require.ErrorContains(t, RecordVotekickMessage(1, 2, joined, 12, joined), "clock failure")
	requireVotekickIDs(t, 1)
	require.NoError(t, DB.Exec("DROP TRIGGER fail_clock").Error)
	require.NoError(t, RecordVotekickMessage(1, 2, joined, 12, joined))
	requireVotekickIDs(t, 0)
	var activity VotekickActivity
	require.NoError(t, DB.Take(&activity).Error)
	require.Equal(t, 2, activity.MessageCount)
	require.NotNil(t, activity.ClockStartAt)
}

func TestVotekickReplayBeforeTracking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "replay.db")
	openVotekickDB(t, path)
	now := time.Now().UTC().Truncate(time.Millisecond)
	DB.NowFunc = func() time.Time { return now }
	joined := now.Add(-30 * 24 * time.Hour)
	settings := VotekickSettings{GuildID: 1, Enabled: true, NewcomerMinutes: 1440, RequiredVotes: 2, VotingMinutes: 10}
	require.NoError(t, SaveVotekickSettings(settings, true))
	require.NoError(t, StartVotekickActivity(1, 2, joined))
	settings.MessageThreshold = 10
	require.NoError(t, SaveVotekickSettings(settings, true))
	check := func(at time.Time, want bool) {
		t.Helper()
		require.NoError(t, StartVotekickActivity(1, 2, at))
		got, err := IsVotekickNewcomer(1, 2, at, at.Add(7*24*time.Hour), settings.NewcomerWindow())
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	check(joined, false)
	openVotekickDB(t, path)
	check(joined, false)
	rejoined := now.Add(time.Hour)
	check(rejoined, true)
	require.NoError(t, RecordVotekickMessage(1, 2, rejoined, 10, rejoined))
	settings.Enabled = false
	require.NoError(t, SaveVotekickSettings(settings, true))
	now = now.Add(48 * time.Hour)
	DB.NowFunc = func() time.Time { return now }
	settings.Enabled = true
	require.NoError(t, SaveVotekickSettings(settings, true))
	check(rejoined, true)
	requireVotekickIDs(t, 1)
	check(now.Add(-time.Hour), false)
	requireVotekickIDs(t, 0)
	check(now.Add(time.Hour), true)
}

func TestVotekickTrackingBoundaryOnUpgrade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tracking.db")
	joined := time.Now().UTC().Add(-7 * 24 * time.Hour).Truncate(time.Millisecond)
	t.Run("legacy settings", func(t *testing.T) {
		openVotekickDB(t, path)
		require.NoError(t, DB.Create(&VotekickSettings{GuildID: 1, Enabled: true, MessageThreshold: 10, NewcomerMinutes: 1440, RequiredVotes: 2, VotingMinutes: 10}).Error)
		require.NoError(t, DB.Create(&VotekickActivity{GuildID: 1, UserID: 2, JoinedAt: joined, Threshold: 10}).Error)
		require.NoError(t, RecordVotekickMessage(1, 2, joined, 11, joined))
		require.NoError(t, DB.Exec("ALTER TABLE votekick_settings DROP COLUMN tracking_since_ms").Error)
	})
	openVotekickDB(t, path)
	require.NoError(t, StartVotekickActivity(1, 2, joined))
	require.NoError(t, StartVotekickActivity(1, 3, joined))
	requireVotekickIDs(t, 1)
	for user, want := range map[snowflake.ID]bool{2: true, 3: false} {
		got, err := IsVotekickNewcomer(1, user, joined, time.Now(), 24*time.Hour)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}
