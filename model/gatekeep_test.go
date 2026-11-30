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

func TestGatekeepLegacyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	legacy, err := gorm.Open(sqlite.Open(path))
	require.NoError(t, err)
	require.NoError(t, legacy.Exec(`CREATE TABLE guild_settings (
		guild_id integer PRIMARY KEY, gatekeep_enabled numeric,
		gatekeep_pending_role integer, gatekeep_approved_role integer,
		gatekeep_add_pending_role_on_join numeric, gatekeep_approved_message text,
		gatekeep_approved_message_v2 numeric, gatekeep_approved_message_v2_json text
	)`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO guild_settings VALUES
		(42, 1, 101, 102, 1, 'Welcome {{User.Mention}}', 1, '[{"type":10,"content":"Welcome"}]')`).Error)
	sqlLegacy, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, sqlLegacy.Close())

	previous := DB
	db, err := InitDB(path)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = previous; _ = sqlDB.Close() })

	settings, err := GetGuildSettings(42)
	require.NoError(t, err)
	system, err := ResolveGatekeepSystem(settings.GatekeepSystem)
	require.NoError(t, err)
	require.Equal(t, GatekeepManual, system)
	require.True(t, settings.GatekeepEnabled)
	require.Equal(t, snowflake.ID(101), settings.GatekeepPendingRole)
	require.Equal(t, snowflake.ID(102), settings.GatekeepApprovedRole)
	require.True(t, settings.GatekeepAddPendingRoleOnJoin)
	require.Equal(t, "Welcome {{User.Mention}}", settings.GatekeepApprovedMessage)
	require.True(t, settings.GatekeepApprovedMessageV2)
	require.JSONEq(t, `[{"type":10,"content":"Welcome"}]`, settings.GatekeepApprovedMessageV2Json)

	var count int64
	require.NoError(t, db.Model(&GatekeepConditionalSettings{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&GatekeepRule{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestGatekeepTargetedWrites(t *testing.T) {
	db := openGatekeepTestDB(t)
	require.NoError(t, db.Create(&GuildSettings{GuildID: 42, ModeratorChannel: 99}).Error)
	manual := GatekeepConfig{GatekeepConfiguration: GatekeepConfiguration{
		PendingRole: 101, ApprovedRole: 102, ApprovedMessage: "manual",
	}, AddPendingOnJoin: true}
	conditional := GatekeepConfig{GatekeepConfiguration: GatekeepConfiguration{
		PendingRole: 201, ApprovedRole: 202, ApprovedMessageV2: true, ApprovedMessageV2JSON: `[]`,
	}}
	rules := []GatekeepRule{{ID: "second", Name: "Second", Expression: "true"}, {ID: "first", Name: "First", Expression: "false"}}
	store := GatekeepStore{DB: db}
	require.NoError(t, store.SaveConfig(42, GatekeepManual, manual, nil))
	require.Error(t, store.SaveConfig(42, "", manual, nil))
	require.ErrorIs(t, store.SaveConfig(42, GatekeepManual, manual, nil), ErrGatekeepStale)
	require.NoError(t, store.SaveConfig(42, GatekeepConditional, conditional, &rules))
	require.NoError(t, store.SaveConfig(43, GatekeepConditional, conditional, &rules))
	require.Error(t, store.SaveMaster(42, true, "future", 1))
	require.ErrorIs(t, store.SaveMaster(42, true, GatekeepConditional, 0), ErrGatekeepStale)
	require.NoError(t, store.SaveMaster(42, true, GatekeepConditional, 1))

	conditional.Revision = 1
	conditional.ApprovedMessage = "must roll back"
	duplicate := []GatekeepRule{rules[0], rules[0]}
	require.Error(t, store.SaveConfig(42, GatekeepConditional, conditional, &duplicate))
	got, oldRules, err := store.Config(42, GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Revision)
	require.Empty(t, got.ApprovedMessage)
	require.True(t, got.ApprovedMessageV2)
	require.Equal(t, []string{"second", "first"}, []string{oldRules[0].ID, oldRules[1].ID})

	manual.Revision = 1
	manual.ApprovedMessage = "updated manual"
	require.NoError(t, store.SaveConfig(42, GatekeepManual, manual, nil))
	gotManual, _, err := store.Config(42, GatekeepManual)
	require.NoError(t, err)
	require.Equal(t, uint64(2), gotManual.Revision)
	require.Equal(t, manual.ApprovedMessage, gotManual.ApprovedMessage)
	require.True(t, gotManual.AddPendingOnJoin)
	got, oldRules, err = store.Config(42, GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, uint64(1), got.Revision)
	require.Len(t, oldRules, 2)

	settings, err := store.Settings(42)
	require.NoError(t, err)
	require.Equal(t, snowflake.ID(99), settings.ModeratorChannel)
	require.True(t, settings.GatekeepEnabled)
	require.Equal(t, GatekeepConditional, settings.GatekeepSystem)
	require.NoError(t, store.SaveMaster(42, false, "", 0))
	settings, err = store.Settings(42)
	require.NoError(t, err)
	resolved, err := ResolveGatekeepSystem(settings.GatekeepSystem)
	require.NoError(t, err)
	require.Equal(t, GatekeepManual, resolved)

	noRules := []GatekeepRule{}
	require.NoError(t, store.SaveConfig(42, GatekeepConditional, conditional, &noRules))
	_, oldRules, err = store.Config(42, GatekeepConditional)
	require.NoError(t, err)
	require.Empty(t, oldRules)
	other, otherRules, err := store.Config(43, GatekeepConditional)
	require.NoError(t, err)
	require.Zero(t, other.ApprovedMessage)
	require.Equal(t, uint64(1), other.Revision)
	require.Len(t, otherRules, 2)
}

func openGatekeepTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	previous := DB
	db, err := InitDB(filepath.Join(t.TempDir(), "gatekeep.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = previous; _ = sqlDB.Close() })
	return db
}

func TestGatekeepAdmissionMembership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "admissions.db")
	oldDB := DB
	defer func() { DB = oldDB }()
	db, err := InitDB(path)
	require.NoError(t, err)
	store := GatekeepStore{DB: db}
	joined := time.Date(2026, 11, 20, 10, 30, 0, 123000000, time.UTC)
	admission := GatekeepAdmission{
		GuildID: 42, UserID: 43, JoinedAt: joined, System: GatekeepConditional,
		PolicyRevision: 7, Status: AdmissionReview,
		GatekeepConfiguration: GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102, ApprovedMessage: "Welcome"},
		Reasons:               []GatekeepReason{{RuleID: "a", RuleName: "Too new"}, {RuleID: "b", RuleName: "Flag check", Error: "flags unavailable"}},
		ReviewMessage:         NotificationAttempted, WelcomeMessage: NotificationSkipped,
	}
	got, created, err := store.StartAdmission(admission)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, admission, got)

	duplicate := admission
	duplicate.Reasons = nil
	duplicate.System = GatekeepManual
	got, created, err = store.StartAdmission(duplicate)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, admission, got)
	older := duplicate
	older.JoinedAt = joined.Add(-time.Minute)
	got, created, err = store.StartAdmission(older)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, admission, got)

	otherGuild := duplicate
	otherGuild.GuildID = 44
	_, created, err = store.StartAdmission(otherGuild)
	require.NoError(t, err)
	require.True(t, created)

	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	db, err = InitDB(path)
	require.NoError(t, err)
	sqlDB, err = db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	store.DB = db
	found, err := store.Admission(42, 43)
	require.NoError(t, err)
	require.Equal(t, &admission, found)

	newer := duplicate
	newer.JoinedAt = joined.Add(time.Minute)
	newer.ReviewMessage = ""
	_, created, err = store.StartAdmission(newer)
	require.NoError(t, err)
	require.True(t, created)
	require.ErrorIs(t, store.UpdateAdmission(admission), ErrGatekeepAdmissionChanged)
	require.NoError(t, store.DeleteAdmission(42, 43, joined))
	found, err = store.Admission(42, 43)
	require.NoError(t, err)
	require.Equal(t, &newer, found)
	require.NoError(t, store.DeleteAdmission(42, 43, newer.JoinedAt))
	found, err = store.Admission(42, 43)
	require.NoError(t, err)
	require.Nil(t, found)
	found, err = store.Admission(44, 43)
	require.NoError(t, err)
	require.Equal(t, &otherGuild, found)
}

func TestGatekeepCommandSettingsAreAtomic(t *testing.T) {
	store := GatekeepStore{DB: openGatekeepTestDB(t)}
	const guild = 42
	manual := GatekeepConfig{GatekeepConfiguration: GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12}}
	conditional := GatekeepConfig{GatekeepConfiguration: GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22}}
	require.NoError(t, store.SaveConfig(guild, GatekeepManual, manual, nil))
	require.NoError(t, store.SaveConfig(guild, GatekeepConditional, conditional, nil))
	require.NoError(t, store.SaveMaster(guild, true, GatekeepConditional, 1))
	master := &GatekeepMasterChange{PreviousEnabled: true, PreviousSystem: GatekeepConditional, System: GatekeepManual}
	require.ErrorIs(t, store.SaveSettings(guild, GatekeepManual, &manual, master), ErrGatekeepStale)
	settings, err := store.Settings(guild)
	require.NoError(t, err)
	require.True(t, settings.GatekeepEnabled)
	require.Equal(t, GatekeepConditional, settings.GatekeepSystem)
	manual.Revision = 1
	manual.PendingRole = 31
	require.NoError(t, store.SaveSettings(guild, GatekeepManual, &manual, nil))
	settings, err = store.Settings(guild)
	require.NoError(t, err)
	require.True(t, settings.GatekeepEnabled)
	require.Equal(t, GatekeepConditional, settings.GatekeepSystem)
	require.Equal(t, snowflake.ID(31), settings.GatekeepPendingRole)
	other, _, err := store.Config(guild, GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, conditional.GatekeepConfiguration, other.GatekeepConfiguration)
}

func TestGatekeepUnknownJoinCanBeResolvedOrReplaced(t *testing.T) {
	store := GatekeepStore{DB: openGatekeepTestDB(t)}
	observed := time.Now().UTC()
	old := GatekeepAdmission{GuildID: 42, UserID: 11, ObservedAt: observed, System: GatekeepConditional, Status: AdmissionReview}
	_, started, err := store.StartAdmission(old)
	require.NoError(t, err)
	require.True(t, started)
	current := old
	current.System = GatekeepManual
	current.JoinedAt = observed.Add(time.Minute)
	got, started, err := store.StartAdmission(current)
	require.NoError(t, err)
	require.True(t, started)
	require.Equal(t, GatekeepManual, got.System)

	old.UserID++
	_, started, err = store.StartAdmission(old)
	require.NoError(t, err)
	require.True(t, started)
	current.UserID = old.UserID
	current.JoinedAt = observed.Add(-time.Minute)
	got, started, err = store.StartAdmission(current)
	require.NoError(t, err)
	require.False(t, started)
	require.Equal(t, GatekeepConditional, got.System)
	require.Equal(t, current.JoinedAt, got.JoinedAt)
}

// legacyGatekeepSettings projects the pre-upgrade Gatekeep columns of the
// guild settings table as the old bot would read and save them.
type legacyGatekeepSettings struct {
	GuildID                       snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	GatekeepEnabled               bool
	GatekeepPendingRole           snowflake.ID
	GatekeepApprovedRole          snowflake.ID
	GatekeepAddPendingRoleOnJoin  bool
	GatekeepApprovedMessage       string
	GatekeepApprovedMessageV2     bool
	GatekeepApprovedMessageV2Json string
}

func (legacyGatekeepSettings) TableName() string { return "guild_settings" }

func TestGatekeepRollbackCompatibility(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollback.db")
	legacyDB, err := gorm.Open(sqlite.Open(path))
	require.NoError(t, err)
	require.NoError(t, legacyDB.AutoMigrate(&legacyGatekeepSettings{}))
	legacy := legacyGatekeepSettings{GuildID: 42, GatekeepEnabled: true, GatekeepPendingRole: 11, GatekeepApprovedRole: 12, GatekeepAddPendingRoleOnJoin: true, GatekeepApprovedMessage: "manual"}
	require.NoError(t, legacyDB.Create(&legacy).Error)
	oldDB := DB
	upgraded, err := InitDB(path)
	require.NoError(t, err)
	t.Cleanup(func() {
		DB = oldDB
		for _, db := range []*gorm.DB{legacyDB, upgraded} {
			sqlDB, err := db.DB()
			if err == nil {
				_ = sqlDB.Close()
			}
		}
	})
	store := GatekeepStore{DB: upgraded}
	settings, selected, manual, _, err := store.Active(42)
	require.NoError(t, err)
	require.Equal(t, GatekeepManual, selected)
	require.True(t, settings.GatekeepEnabled)
	require.True(t, manual.AddPendingOnJoin)
	require.Equal(t, legacy.GatekeepApprovedMessage, manual.ApprovedMessage)
	conditional := GatekeepConfig{GatekeepConfiguration: GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22}}
	require.NoError(t, store.SaveConfig(42, GatekeepConditional, conditional, nil))
	require.NoError(t, store.SaveMaster(42, true, GatekeepConditional, 1))
	joined := time.Now().UTC()
	review := GatekeepAdmission{GuildID: 42, UserID: 23, JoinedAt: joined, System: GatekeepConditional, Status: AdmissionReview, GatekeepConfiguration: conditional.GatekeepConfiguration}
	_, _, err = store.StartAdmission(review)
	require.NoError(t, err)
	require.NoError(t, store.SaveMaster(42, false, GatekeepConditional, 0))
	found, err := store.Admission(42, 23)
	require.NoError(t, err)
	require.Equal(t, &review, found, "disabling joins leaves conditional reviews to be resolved before rollback")
	found.Status = AdmissionApproved
	require.NoError(t, store.UpdateAdmission(*found))
	require.NoError(t, store.SaveMaster(42, false, GatekeepManual, 0))

	require.NoError(t, legacyDB.AutoMigrate(&legacyGatekeepSettings{}))
	var restored legacyGatekeepSettings
	require.NoError(t, legacyDB.First(&restored, "guild_id = ?", 42).Error)
	require.False(t, restored.GatekeepEnabled)
	require.True(t, restored.GatekeepAddPendingRoleOnJoin && restored.GatekeepPendingRole != 0,
		"the legacy listener still assigns the role when its join-assignment flag is enabled")
	require.Equal(t, legacy.GatekeepApprovedMessage, restored.GatekeepApprovedMessage)
	restored.GatekeepAddPendingRoleOnJoin = false
	require.NoError(t, legacyDB.Save(&restored).Error)
	settings, err = store.Settings(42)
	require.NoError(t, err)
	require.False(t, settings.GatekeepAddPendingRoleOnJoin)
	require.Equal(t, GatekeepManual, settings.GatekeepSystem)
	preserved, _, err := store.Config(42, GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, conditional.GatekeepConfiguration, preserved.GatekeepConfiguration)
	require.True(t, legacyDB.Migrator().HasTable(&GatekeepAdmission{}))
	require.True(t, legacyDB.Migrator().HasTable(&GatekeepRule{}))
}
