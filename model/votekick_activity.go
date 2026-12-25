package model

import (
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
	MessageCount int `gorm:"not null;default:0"`
	ClockStartAt *time.Time
}

// VotekickActivityMessage belongs to the single current membership for a guild/user.
// The composite key deduplicates messages and indexes per-membership cleanup.
type VotekickActivityMessage struct {
	GuildID   snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID    snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	MessageID snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
}

func migrateVotekickMessages(db *gorm.DB) error {
	var legacy bool
	err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('votekick_activities') WHERE name = 'message_ids')`).Scan(&legacy).Error
	if err != nil || !legacy {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Legacy snowflakes are JSON strings. Convert directly to integers to
		// preserve all digits, even for IDs above the exact range of float64.
		if err := tx.Exec(`INSERT INTO votekick_activity_messages (guild_id, user_id, message_id)
			SELECT DISTINCT a.guild_id, a.user_id, CAST(m.value AS INTEGER)
			FROM votekick_activities AS a, json_each(a.message_ids) AS m
			WHERE a.clock_start_at IS NULL AND m.value IS NOT NULL`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`UPDATE votekick_activities AS a SET message_count = (
			SELECT COUNT(*) FROM votekick_activity_messages AS m
			WHERE m.guild_id = a.guild_id AND m.user_id = a.user_id
		) WHERE a.clock_start_at IS NULL`).Error; err != nil {
			return err
		}
		return tx.Exec("ALTER TABLE votekick_activities DROP COLUMN message_ids").Error
	})
}

func clearVotekickMessages(tx *gorm.DB, guildID, userID snowflake.ID) error {
	return tx.Delete(&VotekickActivityMessage{}, "guild_id = ? AND user_id = ?", guildID, userID).Error
}

// StartVotekickActivity snapshots the settings at join. Replayed join events
// leave the same membership's progress intact.
func StartVotekickActivity(guildID, userID snowflake.ID, joinedAt time.Time) error {
	settings, err := GetVotekickSettings(guildID)
	if err != nil {
		return err
	}
	joinedAt = joinedAt.UTC().Truncate(time.Millisecond)
	return DB.Transaction(func(tx *gorm.DB) error {
		var result *gorm.DB
		// Discord may send another add for an established member. An absent
		// activity row for a pre-tracking join must keep its join-based clock.
		if !settings.Enabled || settings.MessageThreshold <= 0 || joinedAt.UnixMilli() < settings.TrackingSinceMS {
			result = tx.Delete(&VotekickActivity{}, "guild_id = ? AND user_id = ? AND joined_at < ?", guildID, userID, joinedAt)
		} else {
			activity := VotekickActivity{GuildID: guildID, UserID: userID, JoinedAt: joinedAt, Threshold: settings.MessageThreshold}
			result = tx.Clauses(clause.OnConflict{
				UpdateAll: true,
				Where: clause.Where{Exprs: []clause.Expression{
					clause.Expr{SQL: "votekick_activities.joined_at < excluded.joined_at"},
				}},
			}).Create(&activity)
		}
		// A replayed or older join must keep the current membership's IDs.
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return clearVotekickMessages(tx, guildID, userID)
	})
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
	return DB.Transaction(func(tx *gorm.DB) error {
		query := tx.Where("guild_id = ? AND user_id = ?", guildID, userID)
		if joinedAt != nil && !joinedAt.IsZero() {
			query = votekickMembership(tx, guildID, userID, *joinedAt)
		}
		result := query.Delete(&VotekickActivity{})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		return clearVotekickMessages(tx, guildID, userID)
	})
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
		message := VotekickActivityMessage{GuildID: guildID, UserID: userID, MessageID: messageID}
		result = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&message)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}

		activity.MessageCount++
		if activity.MessageCount >= activity.Threshold {
			start := sentAt.UTC()
			activity.ClockStartAt = &start
			if err := clearVotekickMessages(tx, guildID, userID); err != nil {
				return err
			}
		}
		return tx.Model(&activity).Select("MessageCount", "ClockStartAt").Updates(&activity).Error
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
