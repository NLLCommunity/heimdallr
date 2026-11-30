package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	votekickPreparing = "preparing"
	votekickOpen      = "open"
	votekickClosing   = "closing"
	votekickClosed    = "closed"
)

const (
	MinVotekickNewcomerHours   = 1
	MaxVotekickNewcomerHours   = 365 * 24
	MinVotekickDurationMinutes = 1
	MaxVotekickDurationMinutes = 60
	DefaultVotekickCutoff      = 15
	MinVotekickMinimumYes      = 2
	MaxVotekickMinimumYes      = 100
)

type VotekickSettingsError string

func (err VotekickSettingsError) Error() string { return string(err) }

func (settings *GuildSettings) ValidateVotekickSettings() error {
	switch {
	case settings.VotekickNewcomerHours < MinVotekickNewcomerHours || settings.VotekickNewcomerHours > MaxVotekickNewcomerHours:
		return VotekickSettingsError(fmt.Sprintf("the newcomer window must be between %d and %d hours", MinVotekickNewcomerHours, MaxVotekickNewcomerHours))
	case settings.VotekickActivityMessages < 0 || settings.VotekickActivityMessages > MaxVotekickActivityMessages:
		return VotekickSettingsError(fmt.Sprintf("the message threshold must be between 0 and %d", MaxVotekickActivityMessages))
	case settings.VotekickDurationMinutes < MinVotekickDurationMinutes || settings.VotekickDurationMinutes > MaxVotekickDurationMinutes:
		return VotekickSettingsError(fmt.Sprintf("the minimum voting time must be between %d and %d minutes", MinVotekickDurationMinutes, MaxVotekickDurationMinutes))
	case settings.VotekickCutoffMinutes < 0 || settings.VotekickCutoffMinutes > MaxVotekickDurationMinutes ||
		(settings.VotekickCutoffMinutes != 0 && settings.VotekickCutoffMinutes < settings.VotekickDurationMinutes):
		return VotekickSettingsError(fmt.Sprintf("the cutoff must be at least the minimum voting time and at most %d minutes", MaxVotekickDurationMinutes))
	case settings.VotekickMinimumYes < MinVotekickMinimumYes || settings.VotekickMinimumYes > MaxVotekickMinimumYes:
		return VotekickSettingsError(fmt.Sprintf("the minimum Yes count must be between %d and %d", MinVotekickMinimumYes, MaxVotekickMinimumYes))
	}
	return nil
}

func (settings *GuildSettings) VotekickCutoff() int {
	if settings.VotekickCutoffMinutes == 0 {
		return max(DefaultVotekickCutoff, settings.VotekickDurationMinutes)
	}
	return settings.VotekickCutoffMinutes
}

var (
	ErrVotekickActive    = errors.New("a vote is already active for this member")
	ErrVotekickClosed    = errors.New("this vote is closed")
	ErrVotekickDisabled  = errors.New("votekick is disabled")
	ErrVotekickDuplicate = errors.New("this member has already voted")
	ErrVotekickNotDue    = errors.New("this vote is not due")
)

type VotekickVote struct {
	ID                   uint64
	GuildID              snowflake.ID `gorm:"uniqueIndex:votekick_active_target,where:status <> 'closed'"`
	TargetID             snowflake.ID `gorm:"uniqueIndex:votekick_active_target,where:status <> 'closed'"`
	ChannelID            snowflake.ID
	MessageID            snowflake.ID `gorm:"uniqueIndex:votekick_message,where:message_id <> 0"`
	TargetJoinedAt       time.Time
	NewcomerHours        int
	ActivityMessages     int `gorm:"not null;default:0"`
	VoterCutoff          time.Time
	MinimumVotingMinutes int
	VotingCutoffMinutes  int
	ActionAfter          *time.Time
	Deadline             time.Time `gorm:"index:votekick_deadline,priority:2"`
	MinimumYes           int
	Status               string `gorm:"index:votekick_deadline,priority:1"`
	ClaimedAt            *time.Time
	Yes                  int
	No                   int
	Result               string
	Publishing           bool `gorm:"not null;default:false"`
	OpeningNoticePending bool `gorm:"not null;default:false"`
	ClosingNoticePending bool `gorm:"not null;default:false"`
	ResultPublished      bool `gorm:"not null;default:false"`
	NoticeRetryAt        *time.Time
}

func (v VotekickVote) Passed() bool {
	return v.Yes >= v.MinimumYes && int64(v.Yes) >= 2*int64(v.No)
}

func (v VotekickVote) EarliestKick() time.Time {
	if v.ActionAfter != nil && v.ActionAfter.Before(v.Deadline) {
		return *v.ActionAfter
	}
	return v.Deadline
}

type VotekickBallot struct {
	VoteID uint64       `gorm:"primaryKey;autoIncrement:false"`
	UserID snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	Yes    bool
}

type VotekickStore struct {
	DB *gorm.DB
}

// EditSettings keeps the minimum voting time and cutoff consistent across edits.
func (s VotekickStore) EditSettings(ctx context.Context, guildID snowflake.ID, edit func(*GuildSettings)) (*GuildSettings, error) {
	var settings GuildSettings
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.FirstOrCreate(&settings, GuildSettings{GuildID: guildID}).Error; err != nil {
			return err
		}
		updated := settings
		edit(&updated)
		if err := updated.ValidateVotekickSettings(); err != nil {
			return err
		}
		if err := tx.Model(&updated).Select("VotekickEnabled", "VotekickAutoTimeout", "VotekickNewcomerHours",
			"VotekickActivityMessages", "VotekickDurationMinutes", "VotekickCutoffMinutes", "VotekickMinimumYes").Updates(&updated).Error; err != nil {
			return err
		}
		settings = updated
		return nil
	})
	return &settings, err
}

func (s VotekickStore) Reserve(ctx context.Context, vote *VotekickVote) error {
	vote.Status = votekickPreparing
	created := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(vote)
	if created.Error != nil {
		return created.Error
	}
	if created.RowsAffected == 0 {
		return ErrVotekickActive
	}
	return nil
}

func (s VotekickStore) ReleaseReservation(ctx context.Context, id uint64) error {
	return s.DB.WithContext(ctx).Where("id = ? AND status = ?", id, votekickPreparing).
		Delete(&VotekickVote{}).Error
}

func (s VotekickStore) Open(ctx context.Context, vote VotekickVote, messageID snowflake.ID) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		enabled, err := votekickEnabled(tx, vote.GuildID)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrVotekickDisabled
		}
		updated := tx.Model(&VotekickVote{}).
			Where("id = ? AND guild_id = ? AND status = ?", vote.ID, vote.GuildID, votekickPreparing).
			Updates(map[string]any{
				"status": votekickOpen, "message_id": messageID,
				"deadline": vote.Deadline, "action_after": vote.ActionAfter, "voter_cutoff": vote.VoterCutoff,
				"publishing": true,
			})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected == 0 {
			return ErrVotekickClosed
		}
		return nil
	})
}

func (s VotekickStore) PendingPublications(ctx context.Context, now time.Time) ([]VotekickVote, error) {
	var votes []VotekickVote
	err := s.DB.WithContext(ctx).Where("status = ? AND publishing AND deadline > ?", votekickOpen, now.UTC()).
		Order("deadline").Find(&votes).Error
	return votes, err
}

func (s VotekickStore) ConfirmPublication(ctx context.Context, id uint64, openedAt time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var vote VotekickVote
		found := tx.Where("id = ? AND status = ? AND publishing", id, votekickOpen).Limit(1).Find(&vote)
		if found.Error != nil || found.RowsAffected == 0 {
			return found.Error
		}
		updates := map[string]any{"publishing": false, "opening_notice_pending": true}
		if vote.MinimumVotingMinutes > 0 && vote.VotingCutoffMinutes >= vote.MinimumVotingMinutes {
			openedAt = openedAt.UTC()
			updates["action_after"] = openedAt.Add(time.Duration(vote.MinimumVotingMinutes) * time.Minute)
			updates["deadline"] = openedAt.Add(time.Duration(vote.VotingCutoffMinutes) * time.Minute)
			updates["voter_cutoff"] = openedAt.Add(-time.Duration(vote.NewcomerHours) * time.Hour)
		}
		return tx.Model(&vote).Updates(updates).Error
	})
}

func (s VotekickStore) Find(ctx context.Context, guildID, channelID, messageID snowflake.ID) (VotekickVote, error) {
	return findOpenVotekick(s.DB.WithContext(ctx), guildID, channelID, messageID)
}

func findOpenVotekick(db *gorm.DB, guildID, channelID, messageID snowflake.ID) (VotekickVote, error) {
	var vote VotekickVote
	err := db.Where("guild_id = ? AND channel_id = ? AND message_id = ? AND status = ? AND NOT publishing",
		guildID, channelID, messageID, votekickOpen).Take(&vote).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrVotekickClosed
	}
	return vote, err
}

func (s VotekickStore) Enabled(ctx context.Context, guildID snowflake.ID) (bool, error) {
	return votekickEnabled(s.DB.WithContext(ctx), guildID)
}

func votekickEnabled(db *gorm.DB, guildID snowflake.ID) (bool, error) {
	var settings GuildSettings
	err := db.Select("votekick_enabled").Where("guild_id = ?", guildID).Take(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return settings.VotekickEnabled, err
}

func (s VotekickStore) Cast(ctx context.Context, guildID, channelID, messageID, userID snowflake.ID, yes bool, now time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		vote, err := findOpenVotekick(tx, guildID, channelID, messageID)
		if err != nil {
			return err
		}
		if !now.Before(vote.Deadline) {
			return ErrVotekickClosed
		}
		enabled, err := votekickEnabled(tx, guildID)
		if err != nil {
			return err
		}
		if !enabled {
			return ErrVotekickDisabled
		}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&VotekickBallot{
			VoteID: vote.ID, UserID: userID, Yes: yes,
		})
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			return ErrVotekickDuplicate
		}
		return nil
	})
}

func (s VotekickStore) Due(ctx context.Context, now time.Time) ([]uint64, error) {
	var ids []uint64
	err := s.DB.WithContext(ctx).Model(&VotekickVote{}).
		Where("status = ? AND NOT publishing AND (deadline <= ? OR action_after <= ?)", votekickOpen, now.UTC(), now.UTC()).
		Order("deadline").Pluck("id", &ids).Error
	return ids, err
}

// Claim closes the ballot box and persists its final tally before the caller can act.
func (s VotekickStore) Claim(ctx context.Context, id uint64, now time.Time) (VotekickVote, error) {
	var vote VotekickVote
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		found := tx.Where("id = ? AND status = ? AND NOT publishing", id, votekickOpen).Limit(1).Find(&vote)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected == 0 || now.Before(vote.EarliestKick()) {
			return ErrVotekickNotDue
		}
		if err := tallyVotekick(tx, &vote); err != nil {
			return err
		}
		if now.Before(vote.Deadline) && !vote.Passed() {
			return ErrVotekickNotDue
		}
		return tx.Model(&vote).Updates(map[string]any{
			"status": votekickClosing, "claimed_at": now.UTC(), "yes": vote.Yes, "no": vote.No,
		}).Error
	})
	return vote, err
}

func tallyVotekick(tx *gorm.DB, vote *VotekickVote) error {
	var counts struct{ Yes, No int }
	err := tx.Model(&VotekickBallot{}).
		Select("COALESCE(SUM(CASE WHEN yes THEN 1 ELSE 0 END), 0) AS yes, COALESCE(SUM(CASE WHEN yes THEN 0 ELSE 1 END), 0) AS no").
		Where("vote_id = ?", vote.ID).Scan(&counts).Error
	vote.Yes, vote.No = counts.Yes, counts.No
	return err
}

func (s VotekickStore) Finish(ctx context.Context, id uint64, result string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updated := tx.Model(&VotekickVote{}).Where("id = ? AND status = ?", id, votekickClosing).
			Updates(map[string]any{"status": votekickClosed, "result": result, "closing_notice_pending": true})
		if updated.Error != nil || updated.RowsAffected == 0 {
			return updated.Error
		}
		return tx.Where("vote_id = ?", id).Delete(&VotekickBallot{}).Error
	})
}

func (s VotekickStore) CancelPublication(ctx context.Context, id uint64) error {
	return cancelVotekickPublication(s.DB.WithContext(ctx).Where("id = ?", id))
}

func cancelVotekickPublication(db *gorm.DB) error {
	return db.Model(&VotekickVote{}).Where("status = ? AND publishing", votekickOpen).
		Updates(map[string]any{"status": votekickClosed, "publishing": false, "result": "The voting controls could not be published."}).Error
}

func (s VotekickStore) Recover(ctx context.Context, now, abandonedBefore time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("status = ? AND deadline <= ?", votekickPreparing, now.UTC()).
			Delete(&VotekickVote{}).Error; err != nil {
			return err
		}
		if err := cancelVotekickPublication(tx.Where("deadline <= ?", now.UTC())); err != nil {
			return err
		}
		if err := tx.Model(&VotekickVote{}).Where("status = ? AND claimed_at <= ?", votekickClosing, abandonedBefore.UTC()).
			Updates(map[string]any{
				"status":                 votekickClosed,
				"result":                 "Processing was interrupted. The kick outcome could not be confirmed.",
				"closing_notice_pending": true,
			}).Error; err != nil {
			return err
		}
		closedVotes := tx.Model(&VotekickVote{}).Select("id").Where("status = ?", votekickClosed)
		return tx.Where("vote_id IN (?)", closedVotes).Delete(&VotekickBallot{}).Error
	})
}
