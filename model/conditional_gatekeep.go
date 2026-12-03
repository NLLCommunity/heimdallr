package model

import (
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepRule struct {
	Name       string `json:"name"`
	Expression string `json:"expression"`
	Enabled    bool   `json:"enabled"`
}

type GatekeepNotice struct {
	Channel    snowflake.ID
	Text       string
	UseV2      bool
	Components string
}

type ConditionalGatekeepSettings struct {
	GuildID         snowflake.ID   `gorm:"primaryKey;autoIncrement:false"`
	Rules           []GatekeepRule `gorm:"serializer:json;type:text"`
	Pending         GatekeepNotice `gorm:"embedded;embeddedPrefix:pending_"`
	Admission       GatekeepNotice `gorm:"embedded;embeddedPrefix:admission_"`
	ShowFailedRules bool
	// Preserve the stored opt-in from when alerts covered kick history alone.
	AlertOnPrivateRuleFailure bool `gorm:"column:alert_on_kick_rule_failure"`
}

type GatekeepKick struct {
	GuildID    snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID     snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	OccurredMS int64
}

func RecordGatekeepKick(guildID, userID snowflake.ID, at time.Time) error {
	kick := GatekeepKick{GuildID: guildID, UserID: userID, OccurredMS: at.UnixMilli()}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "guild_id"}, {Name: "user_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"occurred_ms": gorm.Expr("MAX(gatekeep_kicks.occurred_ms, excluded.occurred_ms)"),
		}),
	}).Create(&kick).Error
}

func GetLastRecordedKick(guildID, userID snowflake.ID) (*time.Time, error) {
	var kick GatekeepKick
	result := DB.Find(&kick, "guild_id = ? AND user_id = ?", guildID, userID)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	at := time.UnixMilli(kick.OccurredMS).UTC()
	return &at, nil
}

func backfillGatekeepKicks(db *gorm.DB) error {
	// The INSERT is atomic and can be retried. Existing rows already include
	// the backfill or a more precise native event timestamp.
	return db.Exec(`INSERT INTO gatekeep_kicks (guild_id, user_id, occurred_ms)
		SELECT guild_id, target_id, ROUND(MAX(unixepoch(created_at, 'subsec')) * 1000)
		FROM audit_log_entries
		WHERE event_type = 'guild.kick' AND target_id > 0 AND unixepoch(created_at) IS NOT NULL
		GROUP BY guild_id, target_id
		ON CONFLICT(guild_id, user_id) DO NOTHING`).Error
}

func GetGatekeepInfractionDates(guildID, userID snowflake.ID, limit int) ([]time.Time, error) {
	dates := make([]time.Time, 0)
	err := DB.Model(&Infraction{}).Where("guild_id = ? AND user_id = ?", guildID, userID).
		Order("timestamp DESC").Limit(limit+1).Pluck("timestamp", &dates).Error
	if err == nil && len(dates) > limit {
		err = fmt.Errorf("infraction history exceeds the limit of %d dates", limit)
	}
	return dates, err
}
