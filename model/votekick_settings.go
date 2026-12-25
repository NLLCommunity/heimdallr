package model

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/NLLCommunity/heimdallr/config"
)

type VotekickSettings struct {
	GuildID           snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	Enabled           bool
	NewcomerMinutes   int
	MessageThreshold  int
	RequiredVotes     int
	VotingMinutes     int
	DisableGeneration uint64
	TrackingSinceMS   int64 `gorm:"not null;default:0"`
}

func GetVotekickSettings(guildID snowflake.ID) (VotekickSettings, error) {
	return getVotekickSettings(DB, guildID)
}

func getVotekickSettings(db *gorm.DB, guildID snowflake.ID) (VotekickSettings, error) {
	var settings VotekickSettings
	result := db.Find(&settings, "guild_id = ?", guildID)
	if result.Error == nil && result.RowsAffected == 0 {
		settings = VotekickSettings{GuildID: guildID, NewcomerMinutes: 1440, RequiredVotes: 2, VotingMinutes: 10}
	}
	// A lower operator limit applies to new joins without changing active snapshots.
	settings.MessageThreshold = min(settings.MessageThreshold, config.VotekickMaxMessageThreshold())
	return settings, result.Error
}

func (s VotekickSettings) NewcomerWindow() time.Duration {
	return time.Duration(s.NewcomerMinutes) * time.Minute
}

func (s VotekickSettings) VotingPeriod() time.Duration {
	return time.Duration(s.VotingMinutes) * time.Minute
}

func (s VotekickSettings) Validate() error {
	const maxMinutes = int64(math.MaxInt64) / int64(time.Minute)
	limit := config.VotekickMaxMessageThreshold()
	switch {
	case s.NewcomerMinutes <= 0 || int64(s.NewcomerMinutes) > maxMinutes:
		return errors.New("newcomer window must be a positive number of whole minutes")
	case s.MessageThreshold < 0 || s.MessageThreshold > limit:
		return fmt.Errorf("message threshold must be between 0 and %d", limit)
	case s.RequiredVotes < 2:
		return errors.New("a ballot requires at least two supporting votes")
	case s.VotingMinutes <= 0 || int64(s.VotingMinutes) > maxMinutes:
		return errors.New("voting period must be a positive number of whole minutes")
	}
	return nil
}

// SaveVotekickSettings preserves the latest voting period when the caller
// cannot edit it. Disabling invalidates ballots even if voting is re-enabled
// before another Discord interaction arrives.
func SaveVotekickSettings(settings VotekickSettings, updateVotingPeriod bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		previous, err := getVotekickSettings(tx, settings.GuildID)
		if err != nil {
			return err
		}
		if !updateVotingPeriod {
			settings.VotingMinutes = previous.VotingMinutes
		}
		if err := settings.Validate(); err != nil {
			return err
		}
		// Only a transition into message tracking starts a new period.
		// Never accept a timestamp supplied by a settings caller.
		settings.TrackingSinceMS = previous.TrackingSinceMS
		if !settings.Enabled || settings.MessageThreshold == 0 {
			settings.TrackingSinceMS = 0
		} else if settings.TrackingSinceMS == 0 {
			settings.TrackingSinceMS = tx.NowFunc().UnixMilli()
		}
		settings.DisableGeneration = previous.DisableGeneration
		if previous.Enabled && !settings.Enabled {
			settings.DisableGeneration++
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&settings).Error
	})
}
