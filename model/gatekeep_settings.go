package model

import (
	"errors"
	"fmt"
	"maps"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepMethod string

const (
	GatekeepManual      GatekeepMethod = "manual"
	GatekeepConditional GatekeepMethod = "conditional"
)

type GatekeepSettings struct {
	GuildID                 snowflake.ID   `gorm:"primaryKey;autoIncrement:false"`
	Method                  GatekeepMethod `gorm:"default:manual"`
	Enabled                 bool
	PendingRole             snowflake.ID
	ApprovedRole            snowflake.ID
	ConditionalSinceMS      int64 `gorm:"not null;default:0"`
	HideApprovalAttribution bool  `gorm:"not null;default:false"`
}

func (s GatekeepSettings) HasDistinctRoles() bool {
	return s.PendingRole != 0 && s.ApprovedRole != 0 && s.PendingRole != s.ApprovedRole
}

type ManualGatekeepSettings struct {
	GuildID               snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	AddPendingRoleOnJoin  bool
	ApprovedMessage       string
	ApprovedMessageV2     bool
	ApprovedMessageV2JSON string
}

func GetGatekeepSettings(guildID snowflake.ID) (GatekeepSettings, error) {
	var settings GatekeepSettings
	err := DB.Find(&settings, "guild_id = ?", guildID).Error
	return settings, err
}

func GetManualGatekeepSettings(guildID snowflake.ID) (ManualGatekeepSettings, error) {
	var settings ManualGatekeepSettings
	err := DB.Find(&settings, "guild_id = ?", guildID).Error
	return settings, err
}

// GetGatekeepConfiguration reads the shared and Manual settings from the same snapshot.
func GetGatekeepConfiguration(guildID snowflake.ID) (GatekeepSettings, ManualGatekeepSettings, error) {
	shared, manual, _, err := getGatekeepPolicies(guildID, manualPolicy)
	return shared, manual, err
}

// GetGatekeepPolicies reads the selector and both policies from the same snapshot.
func GetGatekeepPolicies(guildID snowflake.ID) (GatekeepSettings, ManualGatekeepSettings, ConditionalGatekeepSettings, error) {
	return getGatekeepPolicies(guildID, allPolicies)
}

type gatekeepReadMode int

const (
	manualPolicy gatekeepReadMode = iota
	allPolicies
	joinPolicy
	approvalPolicy
)

// GetGatekeepJoinPolicy loads only the selected method. On a policy read error
// the caller can still use successfully loaded shared roles to hold a join.
func GetGatekeepJoinPolicy(guildID snowflake.ID) (GatekeepSettings, ManualGatekeepSettings, ConditionalGatekeepSettings, error) {
	return getGatekeepPolicies(guildID, joinPolicy)
}

// GetGatekeepApprovalPolicy skips rule decoding because moderators bypass rules.
func GetGatekeepApprovalPolicy(guildID snowflake.ID) (GatekeepSettings, ManualGatekeepSettings, ConditionalGatekeepSettings, error) {
	return getGatekeepPolicies(guildID, approvalPolicy)
}

func getGatekeepPolicies(guildID snowflake.ID, mode gatekeepReadMode) (GatekeepSettings, ManualGatekeepSettings, ConditionalGatekeepSettings, error) {
	var shared GatekeepSettings
	var manual ManualGatekeepSettings
	var conditional ConditionalGatekeepSettings
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Find(&shared, "guild_id = ?", guildID).Error; err != nil {
			shared = GatekeepSettings{}
			return err
		}
		if mode == manualPolicy || mode == allPolicies || shared.Method != GatekeepConditional {
			if err := tx.Find(&manual, "guild_id = ?", guildID).Error; err != nil || mode != allPolicies {
				return err
			}
		}
		if mode == approvalPolicy {
			tx = tx.Omit("Rules")
		}
		return tx.Find(&conditional, "guild_id = ?", guildID).Error
	})
	return shared, manual, conditional, err
}

// UpdateGatekeepSettings writes only the supplied database columns, including
// zero values. Pass nil for a row that should be left alone.
func UpdateGatekeepSettings(guildID snowflake.ID, shared, manual map[string]any) error {
	return SaveGatekeepConfiguration(guildID, shared, manual, nil)
}

// SaveGatekeepConfiguration applies the supplied settings together.
func SaveGatekeepConfiguration(guildID snowflake.ID, shared, manual map[string]any, conditional *ConditionalGatekeepSettings) error {
	return saveGatekeepConfiguration(guildID, shared, manual, conditional, nil)
}

var ErrGatekeepSettingsChanged = errors.New("gatekeep settings changed during the update")

// SaveGatekeepConfigurationIfCurrent applies an update only if the shared
// settings used to validate it still match the stored settings.
func SaveGatekeepConfigurationIfCurrent(guildID snowflake.ID, shared, manual map[string]any, conditional *ConditionalGatekeepSettings, expected GatekeepSettings) error {
	return saveGatekeepConfiguration(guildID, shared, manual, conditional, &expected)
}

func saveGatekeepConfiguration(guildID snowflake.ID, shared, manual map[string]any, conditional *ConditionalGatekeepSettings, expected *GatekeepSettings) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if expected != nil {
			var current GatekeepSettings
			if err := tx.Find(&current, "guild_id = ?", guildID).Error; err != nil {
				return err
			}
			if current != *expected {
				return ErrGatekeepSettingsChanged
			}
		}
		if err := upsertGatekeepSettings(tx.Model(&GatekeepSettings{}), guildID, shared); err != nil {
			return err
		}
		if len(shared) > 0 {
			if err := syncConditionalSince(tx.Where("guild_id = ?", guildID)); err != nil {
				return err
			}
		}
		if err := upsertGatekeepSettings(tx.Model(&ManualGatekeepSettings{}), guildID, manual); err != nil || conditional == nil {
			return err
		}
		policy := *conditional
		policy.GuildID = guildID
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&policy).Error
	})
}

func upsertGatekeepSettings(db *gorm.DB, guildID snowflake.ID, columns map[string]any) error {
	if len(columns) == 0 {
		return nil
	}
	values := maps.Clone(columns)
	values["guild_id"] = guildID
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "guild_id"}},
		DoUpdates: clause.Assignments(columns),
	}).Create(values).Error
}

// Keep the original activation time through policy edits and restarts.
// Upgraded guilds have no history of memberships before this boundary.
func syncConditionalSince(db *gorm.DB) error {
	return db.Model(&GatekeepSettings{}).
		Where("(method = ? AND enabled = 1) <> (conditional_since_ms > 0)", GatekeepConditional).
		UpdateColumn("conditional_since_ms", gorm.Expr(
			"CASE WHEN conditional_since_ms = 0 THEN ? ELSE 0 END", db.NowFunc().UnixMilli())).Error
}

func backfillGatekeepSettings(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var columns []struct{ Name string }
		if err := tx.Raw("PRAGMA table_info(guild_settings)").Scan(&columns).Error; err != nil {
			return err
		}
		legacy := make(map[string]bool, len(columns))
		for _, column := range columns {
			legacy[column.Name] = true
		}
		if !legacy["gatekeep_enabled"] {
			return nil
		}

		// Older schemas may lack the Components V2 columns or contain NULLs.
		value := func(column, fallback string) string {
			if !legacy[column] {
				return fallback
			}
			return fmt.Sprintf("COALESCE(%s, %s)", column, fallback)
		}
		if err := tx.Exec(fmt.Sprintf(`INSERT INTO gatekeep_settings
			(guild_id, method, enabled, pending_role, approved_role)
			SELECT guild_id, ?, %s, %s, %s FROM guild_settings WHERE true
			ON CONFLICT(guild_id) DO NOTHING`,
			value("gatekeep_enabled", "0"),
			value("gatekeep_pending_role", "0"),
			value("gatekeep_approved_role", "0"),
		), GatekeepManual).Error; err != nil {
			return err
		}
		return tx.Exec(fmt.Sprintf(`INSERT INTO manual_gatekeep_settings
			(guild_id, add_pending_role_on_join, approved_message, approved_message_v2, approved_message_v2_json)
			SELECT guild_id, %s, %s, %s, %s FROM guild_settings WHERE true
			ON CONFLICT(guild_id) DO NOTHING`,
			value("gatekeep_add_pending_role_on_join", "0"),
			value("gatekeep_approved_message", "''"),
			value("gatekeep_approved_message_v2", "0"),
			value("gatekeep_approved_message_v2_json", "''"),
		)).Error
	})
}
