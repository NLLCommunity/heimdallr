package model

import (
	"context"
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
)

const MaxVotekickActivityMessages = 100

// VotekickActivity keeps only the first message IDs needed for current or
// future thresholds. Snowflake order handles duplicate and delayed events.
type VotekickActivity struct {
	GuildID  snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID   snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	JoinedAt time.Time
	Messages []snowflake.ID `gorm:"serializer:json"`
}

// RecordActivity returns the newest retained ID once the membership hits the
// tracking limit. Later IDs can be skipped while older arrivals remain eligible.
func (s VotekickStore) RecordActivity(ctx context.Context, guildID, userID snowflake.ID, joinedAt time.Time, messageID snowflake.ID) (snowflake.ID, error) {
	if guildID == 0 || userID == 0 || joinedAt.IsZero() || messageID == 0 || messageID.Time().Before(joinedAt.Truncate(time.Millisecond)) {
		return 0, nil
	}
	joinedAt = joinedAt.UTC()
	var through snowflake.ID
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var activity VotekickActivity
		found := tx.Where("guild_id = ? AND user_id = ?", guildID, userID).Limit(1).Find(&activity)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 {
			return tx.Create(&VotekickActivity{
				GuildID: guildID, UserID: userID, JoinedAt: joinedAt, Messages: []snowflake.ID{messageID},
			}).Error
		}
		if joinedAt.Before(activity.JoinedAt) {
			return nil
		}
		if joinedAt.After(activity.JoinedAt) {
			activity.JoinedAt = joinedAt
			activity.Messages = nil
		}
		index, duplicate := slices.BinarySearch(activity.Messages, messageID)
		if !duplicate && index < MaxVotekickActivityMessages {
			activity.Messages = slices.Insert(activity.Messages, index, messageID)
			activity.Messages = activity.Messages[:min(len(activity.Messages), MaxVotekickActivityMessages)]
			if err := tx.Model(&activity).Select("JoinedAt", "Messages").Updates(&activity).Error; err != nil {
				return err
			}
		}
		if len(activity.Messages) == MaxVotekickActivityMessages {
			through = activity.Messages[MaxVotekickActivityMessages-1]
		}
		return nil
	})
	return through, err
}

func (s VotekickStore) ActivityStart(ctx context.Context, guildID, userID snowflake.ID, joinedAt time.Time, threshold int) (time.Time, error) {
	if threshold <= 0 {
		return joinedAt, nil
	}
	var activity VotekickActivity
	err := s.DB.WithContext(ctx).Where("guild_id = ? AND user_id = ? AND joined_at = ?", guildID, userID, joinedAt.UTC()).
		Limit(1).Find(&activity).Error
	if err != nil || len(activity.Messages) < threshold {
		return time.Time{}, err
	}
	// Discord snowflakes carry millisecond timestamps. The join timestamp
	// can be slightly more precise when a member posts immediately.
	started := activity.Messages[threshold-1].Time().UTC()
	if started.Before(joinedAt) {
		return joinedAt.UTC(), nil
	}
	return started, nil
}

func (s VotekickStore) ActivityTrackingEnabled(ctx context.Context, guildID snowflake.ID) (bool, error) {
	var settings GuildSettings
	err := s.DB.WithContext(ctx).Select("votekick_activity_messages").Where("guild_id = ?", guildID).Limit(1).Find(&settings).Error
	return settings.VotekickActivityMessages > 0, err
}

func (s VotekickStore) ClearMembershipActivity(ctx context.Context, guildID, userID snowflake.ID, joinedAt time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("guild_id = ? AND user_id = ? AND joined_at = ?", guildID, userID, joinedAt.UTC()).
			Delete(&VotekickActivity{}).Error; err != nil {
			return err
		}
		return tx.Where("guild_id = ? AND target_id = ? AND joined_at = ?", guildID, userID, joinedAt.UTC()).
			Delete(&VotekickTimeout{}).Error
	})
}
