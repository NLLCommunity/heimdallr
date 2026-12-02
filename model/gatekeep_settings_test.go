package model

import (
	"path/filepath"
	"testing"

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

	before := DB
	t.Cleanup(func() { DB = before })
	open := func() *gorm.DB {
		t.Helper()
		db, err := InitDB(path)
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		return db
	}
	db := open()

	var shared struct {
		Enabled      bool
		Method       string
		PendingRole  uint64
		ApprovedRole uint64
	}
	var manual struct {
		AddPendingRoleOnJoin  bool
		ApprovedMessage       string
		ApprovedMessageV2     bool
		ApprovedMessageV2JSON string
	}
	require.NoError(t, db.Table("gatekeep_settings").Where("guild_id = 1").Take(&shared).Error)
	require.NoError(t, db.Table("manual_gatekeep_settings").Where("guild_id = 1").Take(&manual).Error)
	require.True(t, shared.Enabled)
	require.Equal(t, "manual", shared.Method)
	require.EqualValues(t, 20, shared.PendingRole)
	require.EqualValues(t, 30, shared.ApprovedRole)
	require.True(t, manual.AddPendingRoleOnJoin)
	require.Equal(t, "Welcome, {{User.Mention}}!", manual.ApprovedMessage)
	require.True(t, manual.ApprovedMessageV2)
	require.Equal(t, payload, manual.ApprovedMessageV2JSON)
	for _, id := range []int{2, 3} {
		require.NoError(t, db.Table("gatekeep_settings").Where("guild_id = ?", id).Take(&shared).Error)
		require.NoError(t, db.Table("manual_gatekeep_settings").Where("guild_id = ?", id).Take(&manual).Error)
		require.False(t, shared.Enabled)
		require.Zero(t, shared.PendingRole)
		require.Zero(t, shared.ApprovedRole)
		require.False(t, manual.AddPendingRoleOnJoin)
		require.Empty(t, manual.ApprovedMessage)
		require.False(t, manual.ApprovedMessageV2)
		require.Empty(t, manual.ApprovedMessageV2JSON)
	}

	require.NoError(t, db.Exec(`UPDATE gatekeep_settings SET pending_role = 0 WHERE guild_id = 1`).Error)
	require.NoError(t, db.Exec(`UPDATE manual_gatekeep_settings SET approved_message = '' WHERE guild_id = 1`).Error)
	db = open()
	require.NoError(t, db.Table("gatekeep_settings").Where("guild_id = 1").Take(&shared).Error)
	require.NoError(t, db.Table("manual_gatekeep_settings").Where("guild_id = 1").Take(&manual).Error)
	require.Zero(t, shared.PendingRole)
	require.Empty(t, manual.ApprovedMessage)

	var legacyPendingRole uint64
	require.NoError(t, db.Raw(`SELECT gatekeep_pending_role FROM guild_settings WHERE guild_id = 1`).Scan(&legacyPendingRole).Error)
	require.EqualValues(t, 20, legacyPendingRole)
}

func TestUpdateGatekeepSettingsUsesTargetedAtomicWrites(t *testing.T) {
	originalDB := DB
	db, err := InitDB(filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB = originalDB
		require.NoError(t, conn.Close())
	})

	const guildID = 10
	require.False(t, db.Migrator().HasColumn("guild_settings", "gatekeep_enabled"))
	shared, manual, err := GetGatekeepConfiguration(guildID)
	require.NoError(t, err)
	require.Empty(t, shared.Method)
	require.False(t, shared.Enabled)
	require.Zero(t, shared.PendingRole)
	require.False(t, manual.AddPendingRoleOnJoin)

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
