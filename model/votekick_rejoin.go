package model

import (
	"context"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// VotekickRejoinHold lasts until the account's return is explicitly approved.
type VotekickRejoinHold struct {
	GuildID               snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID                snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	VoteID                uint64
	KickedJoinedAt        time.Time
	RetryAt               *time.Time `gorm:"index"`
	System                GatekeepSystem
	PolicyRevision        uint64
	GatekeepConfiguration `gorm:"embedded"`
}

func (s VotekickStore) PrepareRejoin(ctx context.Context, hold VotekickRejoinHold) error {
	hold.KickedJoinedAt = hold.KickedJoinedAt.UTC()
	return s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&hold).Error
}

func (s VotekickStore) CancelRejoin(ctx context.Context, guildID, userID snowflake.ID, voteID uint64) error {
	return deleteVotekickRejoin(s.DB.WithContext(ctx), guildID, userID, voteID)
}

func deleteVotekickRejoin(db *gorm.DB, guildID, userID snowflake.ID, voteID uint64) error {
	return db.Where("guild_id = ? AND user_id = ? AND vote_id = ?", guildID, userID, voteID).
		Delete(&VotekickRejoinHold{}).Error
}

func (s GatekeepStore) VotekickRejoin(guildID, userID snowflake.ID) (*VotekickRejoinHold, error) {
	var hold VotekickRejoinHold
	found := s.DB.Where("guild_id = ? AND user_id = ?", guildID, userID).Limit(1).Find(&hold)
	if found.Error != nil || found.RowsAffected == 0 {
		return nil, found.Error
	}
	return &hold, nil
}

func (s GatekeepStore) VotekickRejoinUsers(guildID snowflake.ID) ([]snowflake.ID, error) {
	var users []snowflake.ID
	err := s.DB.Model(&VotekickRejoinHold{}).Where("guild_id = ?", guildID).Pluck("user_id", &users).Error
	return users, err
}

func (s GatekeepStore) ScheduleVotekickRejoin(hold VotekickRejoinHold, retryAt *time.Time) error {
	return s.DB.Model(&hold).Where("vote_id = ?", hold.VoteID).Update("retry_at", retryAt).Error
}

func (s GatekeepStore) DueVotekickRejoins(ctx context.Context, now time.Time) ([]VotekickRejoinHold, error) {
	var holds []VotekickRejoinHold
	err := s.DB.WithContext(ctx).Select("guild_id", "user_id").
		Where("retry_at <= ?", now.UTC()).Order("retry_at").Find(&holds).Error
	return holds, err
}
