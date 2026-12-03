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
}

func GetGatekeepOnboarding(guildID, userID snowflake.ID) (GatekeepOnboarding, error) {
	var waiting GatekeepOnboarding
	err := DB.Find(&waiting, "guild_id = ? AND user_id = ?", guildID, userID).Error
	return waiting, err
}

func RecordGatekeepOnboarding(guildID, userID snowflake.ID, joinedAt time.Time) error {
	return DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&GatekeepOnboarding{
		GuildID: guildID, UserID: userID, JoinedAtMicros: joinedAt.UnixMicro(),
	}).Error
}

// CompleteGatekeepOnboarding claims a waiting join and loads its policy in the
// same transaction. Match the original record exactly so a replacement join
// cannot be claimed by an earlier update.
func CompleteGatekeepOnboarding(waiting GatekeepOnboarding) (GatekeepSettings, ConditionalGatekeepSettings, bool, error) {
	var settings GatekeepSettings
	var policy ConditionalGatekeepSettings
	claimed := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		result := tx.Delete(&GatekeepOnboarding{}, "guild_id = ? AND user_id = ? AND joined_at_micros = ?",
			waiting.GuildID, waiting.UserID, waiting.JoinedAtMicros)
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

func CancelGatekeepOnboarding(guildID, userID snowflake.ID) error {
	return DB.Delete(&GatekeepOnboarding{}, "guild_id = ? AND user_id = ?", guildID, userID).Error
}
