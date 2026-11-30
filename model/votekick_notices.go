package model

import (
	"context"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
)

func (s VotekickStore) PendingDeliveries(ctx context.Context, now time.Time) ([]VotekickVote, error) {
	var votes []VotekickVote
	err := s.DB.WithContext(ctx).
		Where("((opening_notice_pending OR closing_notice_pending) AND (notice_retry_at IS NULL OR notice_retry_at <= ?)) OR (status = ? AND NOT result_published)",
			now.UTC(), votekickClosed).
		Order("id").Find(&votes).Error
	return votes, err
}

func (s VotekickStore) DelayNotices(ctx context.Context, id uint64, retryAt time.Time) error {
	return s.DB.WithContext(ctx).Model(&VotekickVote{}).Where("id = ?", id).
		Update("notice_retry_at", retryAt.UTC()).Error
}

func (v VotekickVote) Closed() bool {
	return v.Status == votekickClosed
}

func (s VotekickStore) ModeratorChannel(ctx context.Context, guildID snowflake.ID) (snowflake.ID, error) {
	var settings GuildSettings
	err := s.DB.WithContext(ctx).Select("moderator_channel").Where("guild_id = ?", guildID).Limit(1).Find(&settings).Error
	return settings.ModeratorChannel, err
}

type VotekickDeliveries struct {
	OpeningNotice bool
	ClosingNotice bool
	PublicResult  bool
}

func (s VotekickStore) SaveDeliveries(ctx context.Context, id uint64, delivered VotekickDeliveries) error {
	updates := map[string]any{}
	if delivered.OpeningNotice {
		updates["opening_notice_pending"] = false
	}
	if delivered.ClosingNotice {
		updates["closing_notice_pending"] = false
	}
	if delivered.PublicResult {
		updates["result_published"] = true
	}
	if len(updates) == 0 {
		return nil
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&VotekickVote{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND status = ? AND result_published AND NOT opening_notice_pending AND NOT closing_notice_pending",
			id, votekickClosed).Delete(&VotekickVote{}).Error
	})
}
