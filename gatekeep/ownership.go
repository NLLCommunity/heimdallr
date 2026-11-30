package gatekeep

import (
	"errors"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

var ErrAmbiguousReview = errors.New("this member has pending roles for both systems; use /approve with its system option")

// ResolveLegacyReview looks for matching pending roles in both configurations.
// An empty system means neither configuration established review ownership.
func ResolveLegacyReview(store ConfigurationReader, guild snowflake.ID, member discord.Member, target model.GatekeepSystem) (model.GatekeepSystem, model.GatekeepConfig, error) {
	var match model.GatekeepSystem
	var matchedConfig model.GatekeepConfig
	for _, system := range []model.GatekeepSystem{model.GatekeepManual, model.GatekeepConditional} {
		config, _, err := store.Config(guild, system)
		if err != nil {
			return "", model.GatekeepConfig{}, err
		}
		if !hasRole(member, config.PendingRole) {
			continue
		}
		if target == system {
			return system, config, nil
		}
		if match != "" {
			return "", model.GatekeepConfig{}, ErrAmbiguousReview
		}
		match, matchedConfig = system, config
	}
	if target != "" && match != "" && target != match {
		return "", model.GatekeepConfig{}, ErrConflictingSystem
	}
	return match, matchedConfig, nil
}

type ReviewReader interface {
	ConfigurationReader
	Admission(snowflake.ID, snowflake.ID) (*model.GatekeepAdmission, error)
}

type PendingReview struct {
	System       model.GatekeepSystem
	PendingRole  snowflake.ID
	ApprovedRole snowflake.ID
}

// PendingReviewFor finds the roles that make a membership eligible for prune
// preparation or confirmation. Ambiguous or incomplete state is ineligible.
func PendingReviewFor(store ReviewReader, guild snowflake.ID, member discord.Member) (PendingReview, error) {
	joined := membershipTime(member)
	if joined.IsZero() {
		return PendingReview{}, nil
	}
	record, err := store.Admission(guild, member.User.ID)
	if err != nil {
		return PendingReview{}, err
	}
	var review PendingReview
	if record != nil && !record.SupersededBy(joined) {
		if record.Status != model.AdmissionReview || !joined.Equal(record.JoinedAt) {
			return PendingReview{}, nil
		}
		review = PendingReview{System: record.System, PendingRole: record.PendingRole, ApprovedRole: record.ApprovedRole}
	} else {
		system, config, err := ResolveLegacyReview(store, guild, member, "")
		if errors.Is(err, ErrAmbiguousReview) {
			return PendingReview{}, nil
		}
		if err != nil {
			return PendingReview{}, err
		}
		review = PendingReview{System: system, PendingRole: config.PendingRole, ApprovedRole: config.ApprovedRole}
	}
	if review.System != model.GatekeepManual && review.System != model.GatekeepConditional {
		return PendingReview{}, nil
	}
	if !hasRole(member, review.PendingRole) || hasRole(member, review.ApprovedRole) {
		return PendingReview{}, nil
	}
	return review, nil
}
