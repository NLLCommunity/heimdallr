package model

import (
	"context"
	"errors"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrVotekickTimeoutIneligible = errors.New("no automatic timeout is due")

type VotekickTimeout struct {
	GuildID  snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	TargetID snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	JoinedAt time.Time    `gorm:"primaryKey;index"`
}

func liveVotekickTimeouts(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Model(&VotekickVote{}).
		Joins("JOIN guild_settings ON guild_settings.guild_id = votekick_votes.guild_id").
		Where("votekick_votes.status = ? AND NOT votekick_votes.publishing AND votekick_votes.deadline > ? AND COALESCE(votekick_votes.action_after, votekick_votes.deadline) > ?",
			votekickOpen, now.UTC(), now.UTC()).
		Where("guild_settings.votekick_enabled AND guild_settings.votekick_auto_timeout")
}

func (s VotekickStore) TimeoutCandidates(ctx context.Context, now time.Time) ([]uint64, error) {
	var ids []uint64
	err := unclaimedVotekickTimeouts(liveVotekickTimeouts(s.DB.WithContext(ctx), now)).
		Where("(SELECT COUNT(*) FROM votekick_ballots WHERE vote_id = votekick_votes.id AND yes) >= votekick_votes.minimum_yes").
		Order("votekick_votes.deadline").Pluck("votekick_votes.id", &ids).Error
	return ids, err
}

func unclaimedVotekickTimeouts(db *gorm.DB) *gorm.DB {
	return db.Where(`NOT EXISTS (SELECT 1 FROM votekick_timeouts
		WHERE votekick_timeouts.guild_id = votekick_votes.guild_id
		  AND votekick_timeouts.target_id = votekick_votes.target_id
		  AND votekick_timeouts.joined_at = votekick_votes.target_joined_at)`)
}

func (s VotekickStore) PendingAutoTimeout(ctx context.Context, id uint64, now time.Time) (VotekickVote, error) {
	var vote VotekickVote
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		vote, err = eligibleVotekickTimeout(tx, id, now, true)
		return err
	})
	return vote, err
}

func (s VotekickStore) ClaimAutoTimeout(ctx context.Context, id uint64, now time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		vote, err := eligibleVotekickTimeout(tx, id, now, true)
		if err != nil {
			return err
		}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&VotekickTimeout{
			GuildID: vote.GuildID, TargetID: vote.TargetID, JoinedAt: vote.TargetJoinedAt.UTC(),
		})
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 0 {
			return ErrVotekickTimeoutIneligible
		}
		return nil
	})
}

func (s VotekickStore) RecheckAutoTimeout(ctx context.Context, id uint64, now time.Time) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, err := eligibleVotekickTimeout(tx, id, now, false)
		return err
	})
}

func eligibleVotekickTimeout(db *gorm.DB, id uint64, now time.Time, unclaimed bool) (VotekickVote, error) {
	var vote VotekickVote
	query := liveVotekickTimeouts(db, now)
	if unclaimed {
		query = unclaimedVotekickTimeouts(query)
	}
	found := query.Where("votekick_votes.id = ?", id).Limit(1).Find(&vote)
	if found.Error != nil {
		return vote, found.Error
	}
	if found.RowsAffected == 0 {
		return vote, ErrVotekickTimeoutIneligible
	}
	if err := tallyVotekick(db, &vote); err != nil {
		return vote, err
	}
	if !vote.Passed() {
		return vote, ErrVotekickTimeoutIneligible
	}
	return vote, nil
}
