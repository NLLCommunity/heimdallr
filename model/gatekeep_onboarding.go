package model

import (
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepOnboarding struct {
	GuildID        snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID         snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	JoinedAtMicros int64
	Processed      bool `gorm:"not null;default:false"`
}

func GetGatekeepOnboarding(guildID, userID snowflake.ID) (GatekeepOnboarding, error) {
	var waiting GatekeepOnboarding
	err := DB.Find(&waiting, "guild_id = ? AND user_id = ? AND processed = false", guildID, userID).Error
	return waiting, err
}

// ClaimGatekeepJoin keeps one membership marker, including after onboarding.
// Discord can replay the same join with its timestamp truncated to milliseconds.
func ClaimGatekeepJoin(guildID, userID snowflake.ID, joinedAt time.Time, waiting bool) (bool, error) {
	result := DB.Clauses(clause.OnConflict{
		UpdateAll: true,
		Where: clause.Where{Exprs: []clause.Expression{clause.Expr{
			SQL: "gatekeep_onboardings.joined_at_micros / 1000 < excluded.joined_at_micros / 1000",
		}}},
	}).Create(&GatekeepOnboarding{GuildID: guildID, UserID: userID, JoinedAtMicros: joinedAt.UnixMicro(), Processed: !waiting})
	return result.RowsAffected == 1, result.Error
}

// CompleteGatekeepOnboarding claims a waiting join and loads its policy in the
// same transaction. Match the original record exactly so a replacement join
// cannot be claimed by an earlier update.
func CompleteGatekeepOnboarding(waiting GatekeepOnboarding) (GatekeepSettings, ConditionalGatekeepSettings, bool, error) {
	var settings GatekeepSettings
	var policy ConditionalGatekeepSettings
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&GatekeepOnboarding{}).
			Where("guild_id = ? AND user_id = ? AND joined_at_micros = ? AND processed = false",
				waiting.GuildID, waiting.UserID, waiting.JoinedAtMicros).UpdateColumn("processed", true)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		claimed = true
		if err := tx.Find(&settings, "guild_id = ?", waiting.GuildID).Error; err != nil || settings.Method != GatekeepConditional || !settings.Enabled {
			return err
		}
		return tx.Find(&policy, "guild_id = ?", waiting.GuildID).Error
	})
	return settings, policy, claimed && err == nil, err
}

func CancelGatekeepOnboarding(guildID, userID snowflake.ID, joinedAt *time.Time) error {
	query := DB.Where("guild_id = ? AND user_id = ?", guildID, userID)
	if joinedAt != nil && !joinedAt.IsZero() {
		query = query.Where("joined_at_micros / 1000 = ?", joinedAt.UnixMilli())
	}
	return query.Delete(&GatekeepOnboarding{}).Error
}
