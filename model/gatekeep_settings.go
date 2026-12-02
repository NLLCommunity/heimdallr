package model

import (
	"fmt"
	"maps"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepMethod string

const GatekeepManual GatekeepMethod = "manual"

type GatekeepSettings struct {
	GuildID      snowflake.ID   `gorm:"primaryKey;autoIncrement:false"`
	Method       GatekeepMethod `gorm:"default:manual"`
	Enabled      bool
	PendingRole  snowflake.ID
	ApprovedRole snowflake.ID
}

type ManualGatekeepSettings struct {
	GuildID               snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	AddPendingRoleOnJoin  bool
	ApprovedMessage       string
	ApprovedMessageV2     bool
	ApprovedMessageV2JSON string
}

func GetGatekeepSettings(guildID snowflake.ID) (GatekeepSettings, error) {
	return getGatekeepSettings(DB, guildID)
}

func getGatekeepSettings(db *gorm.DB, guildID snowflake.ID) (GatekeepSettings, error) {
	var settings GatekeepSettings
	err := db.Find(&settings, "guild_id = ?", guildID).Error
	return settings, err
}

func GetManualGatekeepSettings(guildID snowflake.ID) (ManualGatekeepSettings, error) {
	return getManualGatekeepSettings(DB, guildID)
}

func getManualGatekeepSettings(db *gorm.DB, guildID snowflake.ID) (ManualGatekeepSettings, error) {
	var settings ManualGatekeepSettings
	err := db.Find(&settings, "guild_id = ?", guildID).Error
	return settings, err
}

// GetGatekeepConfiguration reads the shared and Manual settings from the same snapshot.
func GetGatekeepConfiguration(guildID snowflake.ID) (GatekeepSettings, ManualGatekeepSettings, error) {
	var shared GatekeepSettings
	var manual ManualGatekeepSettings
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		shared, err = getGatekeepSettings(tx, guildID)
		if err != nil {
			return err
		}
		manual, err = getManualGatekeepSettings(tx, guildID)
		return err
	})
	return shared, manual, err
}

// UpdateGatekeepSettings writes only the supplied database columns, including
// zero values. Pass nil for a row that should be left alone.
func UpdateGatekeepSettings(guildID snowflake.ID, shared, manual map[string]any) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := upsertGatekeepSettings(tx.Model(&GatekeepSettings{}), guildID, shared); err != nil {
			return err
		}
		return upsertGatekeepSettings(tx.Model(&ManualGatekeepSettings{}), guildID, manual)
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
