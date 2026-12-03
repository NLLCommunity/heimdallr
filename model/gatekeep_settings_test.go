package model

import (
	"path/filepath"
	"testing"

	"github.com/disgoorg/snowflake/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInitDBMigratesLegacyGatekeepSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := gorm.Open(sqlite.Open(path))
	require.NoError(t, err)
	require.NoError(t, legacy.Exec(`CREATE TABLE guild_settings (
		guild_id INTEGER PRIMARY KEY, gatekeep_enabled NUMERIC,
		gatekeep_pending_role INTEGER, gatekeep_approved_role INTEGER,
		gatekeep_add_pending_role_on_join NUMERIC, gatekeep_approved_message TEXT,
		gatekeep_approved_message_v2 NUMERIC, gatekeep_approved_message_v2_json TEXT
	)`).Error)
	const payload = `[{"type":10,"content":"Welcome!"}]`
	require.NoError(t, legacy.Exec(`INSERT INTO guild_settings VALUES
		(1, 1, 20, 30, 1, 'Welcome, {{User.Mention}}!', 1, ?),
		(2, 0, 0, 0, 0, '', 0, ''), (3, NULL, NULL, NULL, NULL, NULL, NULL, NULL)`, payload).Error)
	legacyConn, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, legacyConn.Close())

	openGatekeepTestDB(t, path)
	shared, manual, err := GetGatekeepConfiguration(1)
	require.NoError(t, err)
	require.Equal(t, GatekeepSettings{
		GuildID: 1, Method: GatekeepManual, Enabled: true, PendingRole: 20, ApprovedRole: 30,
	}, shared)
	require.Equal(t, ManualGatekeepSettings{
		GuildID:               1,
		AddPendingRoleOnJoin:  true,
		ApprovedMessage:       "Welcome, {{User.Mention}}!",
		ApprovedMessageV2:     true,
		ApprovedMessageV2JSON: payload,
	}, manual)
	for _, id := range []snowflake.ID{2, 3} {
		shared, manual, err := GetGatekeepConfiguration(id)
		require.NoError(t, err)
		require.Equal(t, GatekeepSettings{GuildID: id, Method: GatekeepManual}, shared)
		require.Equal(t, ManualGatekeepSettings{GuildID: id}, manual)
	}

	require.NoError(t, UpdateGatekeepSettings(1, map[string]any{"pending_role": 0}, map[string]any{"approved_message": ""}))
	db := openGatekeepTestDB(t, path)
	shared, manual, err = GetGatekeepConfiguration(1)
	require.NoError(t, err)
	require.Zero(t, shared.PendingRole)
	require.Empty(t, manual.ApprovedMessage)

	var legacyPendingRole uint64
	require.NoError(t, db.Raw(`SELECT gatekeep_pending_role FROM guild_settings WHERE guild_id = 1`).Scan(&legacyPendingRole).Error)
	require.EqualValues(t, 20, legacyPendingRole)
}

func TestUpdateGatekeepSettingsUsesTargetedAtomicWrites(t *testing.T) {
	db := openGatekeepTestDB(t, filepath.Join(t.TempDir(), "fresh.db"))

	const guildID = 10
	require.False(t, db.Migrator().HasColumn("guild_settings", "gatekeep_enabled"))
	shared, manual, err := GetGatekeepConfiguration(guildID)
	require.NoError(t, err)
	require.Equal(t, GatekeepSettings{}, shared)
	require.Equal(t, ManualGatekeepSettings{}, manual)

	guild, err := GetGuildSettings(guildID)
	require.NoError(t, err)
	guild.JoinLeaveChannel = 50
	require.NoError(t, UpdateGuildSettingsColumns(guild, "JoinLeaveChannel"))
	require.NoError(t, UpdateGatekeepSettings(guildID, map[string]any{
		"enabled": true, "pending_role": 20, "approved_role": 30,
	}, map[string]any{"add_pending_role_on_join": true, "approved_message": "Welcome!"}))
	require.NoError(t, UpdateGatekeepSettings(guildID, map[string]any{"pending_role": 0}, nil))
	guild, err = GetGuildSettings(guildID)
	require.NoError(t, err)
	require.EqualValues(t, 50, guild.JoinLeaveChannel)
	shared, manual, err = GetGatekeepConfiguration(guildID)
	require.NoError(t, err)
	require.Equal(t, GatekeepManual, shared.Method)
	require.True(t, shared.Enabled)
	require.Zero(t, shared.PendingRole)
	require.EqualValues(t, 30, shared.ApprovedRole)
	require.True(t, manual.AddPendingRoleOnJoin)
	require.Equal(t, "Welcome!", manual.ApprovedMessage)

	require.NoError(t, db.Exec(`CREATE TRIGGER reject_approval_message
		BEFORE UPDATE OF approved_message ON manual_gatekeep_settings
		BEGIN SELECT RAISE(ABORT, 'cannot change the approval message'); END`).Error)
	require.ErrorContains(t, UpdateGatekeepSettings(guildID,
		map[string]any{"pending_role": 40}, map[string]any{"approved_message": "Changed"},
	), "cannot change the approval message")
	shared, manual, err = GetGatekeepConfiguration(guildID)
	require.NoError(t, err)
	require.Zero(t, shared.PendingRole)
	require.Equal(t, "Welcome!", manual.ApprovedMessage)
}

func openGatekeepTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	originalDB := DB
	db, err := InitDB(path)
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB = originalDB
		require.NoError(t, conn.Close())
	})
	return db
}
