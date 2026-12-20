package model

import (
	"slices"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type VotekickActivity struct {
	GuildID      snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID       snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	JoinedAt     time.Time
	Threshold    int
	MessageIDs   []snowflake.ID `gorm:"serializer:json"`
	ClockStartAt *time.Time
}

// StartVotekickActivity snapshots the settings at join. Replayed join events
// leave the same membership's progress intact.
func StartVotekickActivity(guildID, userID snowflake.ID, joinedAt time.Time) error {
	settings, err := GetVotekickSettings(guildID)
	if err != nil {
		return err
	}
	joinedAt = joinedAt.UTC().Truncate(time.Millisecond)
	if !settings.Enabled || settings.MessageThreshold <= 0 {
		return DB.Delete(&VotekickActivity{}, "guild_id = ? AND user_id = ? AND joined_at < ?", guildID, userID, joinedAt).Error
	}
	activity := VotekickActivity{
		GuildID: guildID, UserID: userID, JoinedAt: joinedAt, Threshold: settings.MessageThreshold,
	}
	return DB.Clauses(clause.OnConflict{
		UpdateAll: true,
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "votekick_activities.joined_at < excluded.joined_at"},
		}},
	}).Create(&activity).Error
}

// Discord can truncate join times to milliseconds. Match the full millisecond
// so activity written with higher precision before normalization still counts.
func votekickMembership(db *gorm.DB, guildID, userID snowflake.ID, joinedAt time.Time) *gorm.DB {
	start := joinedAt.UTC().Truncate(time.Millisecond)
	return db.Where("guild_id = ? AND user_id = ? AND joined_at >= ? AND joined_at < ?",
		guildID, userID, start, start.Add(time.Millisecond))
}

// EndVotekickActivity uses the join time when the member was cached. A
// gateway leave without a cached member still identifies the departed user.
func EndVotekickActivity(guildID, userID snowflake.ID, joinedAt *time.Time) error {
	query := DB.Where("guild_id = ? AND user_id = ?", guildID, userID)
	if joinedAt != nil && !joinedAt.IsZero() {
		query = votekickMembership(DB, guildID, userID, *joinedAt)
	}
	return query.Delete(&VotekickActivity{}).Error
}

func RecordVotekickMessage(guildID, userID snowflake.ID, joinedAt time.Time, messageID snowflake.ID, sentAt time.Time) error {
	if messageID == 0 || sentAt.Before(joinedAt) {
		return nil
	}
	pending := func(db *gorm.DB) *gorm.DB {
		return votekickMembership(db, guildID, userID, joinedAt).Where("clock_start_at IS NULL")
	}
	var pendingActivity VotekickActivity
	// Ordinary traffic usually has no pending activity, so skip the
	// transaction unless there may be progress to write.
	result := pending(DB).Select("user_id").Find(&pendingActivity)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var activity VotekickActivity
		result := pending(tx).Find(&activity)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if slices.Contains(activity.MessageIDs, messageID) {
			return nil
		}

		activity.MessageIDs = append(activity.MessageIDs, messageID)
		if len(activity.MessageIDs) >= activity.Threshold {
			start := sentAt.UTC()
			activity.ClockStartAt = &start
			activity.MessageIDs = nil
		}
		return tx.Model(&activity).Select("MessageIDs", "ClockStartAt").Updates(&activity).Error
	})
}

// IsVotekickNewcomer uses the join clock for memberships without a matching
// activity record. A tracked membership remains eligible until its clock starts.
func IsVotekickNewcomer(guildID, userID snowflake.ID, joinedAt, now time.Time, window time.Duration) (bool, error) {
	if joinedAt.IsZero() || joinedAt.After(now) || window <= 0 {
		return false, nil
	}
	var activity VotekickActivity
	result := votekickMembership(DB, guildID, userID, joinedAt).Select("clock_start_at").Find(&activity)
	if result.Error != nil {
		return false, result.Error
	}
	start := joinedAt
	if result.RowsAffected != 0 {
		if activity.ClockStartAt == nil {
			return true, nil
		}
		start = *activity.ClockStartAt
	}
	return now.Before(start.Add(window)), nil
}
