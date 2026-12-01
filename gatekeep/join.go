package gatekeep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

const joinLookupTimeout = 5 * time.Second

func (s Service) Join(ctx context.Context, guild discord.Guild, member discord.Member, payload json.RawMessage) error {
	return Coordinate(guild.ID, member.User.ID, func() error {
		handled, err := s.joinVotekickRejoin(ctx, guild.ID, member)
		if handled || err != nil {
			return err
		}
		settings, system, config, rules, err := s.Store.Active(guild.ID)
		if err != nil || !settings.GatekeepEnabled {
			return err
		}
		existing, err := s.Store.Admission(guild.ID, member.User.ID)
		if err != nil {
			return err
		}
		if existing != nil && member.JoinedAt != nil && !existing.JoinedAt.IsZero() {
			joined := membershipTime(member)
			if joined.Before(existing.JoinedAt) {
				return nil
			}
			if joined.Equal(existing.JoinedAt) {
				return s.recoverJoin(ctx, guild, settings.ModeratorChannel, *existing)
			}
		}
		switch system {
		case model.GatekeepManual:
			if config.PendingRole == 0 || (!config.AddPendingOnJoin && !hasRole(member, config.PendingRole)) {
				return nil
			}
		case model.GatekeepConditional:
			return s.conditionalJoin(ctx, guild, member, payload, settings, config, rules)
		}
		return s.manualJoin(ctx, guild, member, settings.ModeratorChannel, config)
	})
}

func (s Service) manualJoin(ctx context.Context, guild discord.Guild, member discord.Member, channel snowflake.ID, config model.GatekeepConfig) error {
	observedAt := time.Now().UTC()
	if member.JoinedAt == nil && s.Members != nil {
		lookup, cancel := context.WithTimeout(ctx, joinLookupTimeout)
		defer cancel()
		if actual, err := s.Members.Member(lookup, guild.ID, member.User.ID); err == nil && actual != nil && actual.User.ID == member.User.ID {
			member.JoinedAt = actual.JoinedAt
		}
	}
	initial := newAdmission(guild.ID, member, model.GatekeepManual, config)
	initial.ObservedAt = observedAt
	record, started, err := s.Store.StartAdmission(initial)
	if err != nil {
		return err
	}
	if !started {
		if membershipTime(member).Equal(record.JoinedAt) {
			return s.recoverJoin(ctx, guild, channel, record)
		}
		return nil
	}
	if !hasRole(member, config.PendingRole) {
		if err := s.Discord.AddRole(ctx, guild.ID, member.User.ID, config.PendingRole, "Gatekeep manual review"); err != nil {
			record.Status = model.AdmissionReview
			record.OperationalError = "could not assign the pending role"
			if storeErr := s.Store.UpdateAdmission(record); storeErr != nil {
				return storeErr
			}
			return fmt.Errorf("could not assign the pending role: %w", err)
		}
	}
	record.Status = model.AdmissionReview
	if record.JoinedAt.IsZero() {
		record.OperationalError = "membership join time is unavailable"
		return errors.Join(errors.New(record.OperationalError), s.Store.UpdateAdmission(record))
	}
	return s.Store.UpdateAdmission(record)
}

func (s Service) conditionalJoin(ctx context.Context, guild discord.Guild, member discord.Member, payload json.RawMessage, settings model.GuildSettings, config model.GatekeepConfig, rules []model.GatekeepRule) error {
	observedAt := time.Now().UTC()
	policy := committedPolicies.committed(guild.ID, config.Revision, rules)
	lookup, cancel := context.WithTimeout(ctx, joinLookupTimeout)
	defer cancel()
	var input Input
	if membershipTime(member).IsZero() {
		input, member.JoinedAt = s.Snapshots.Build(lookup, guild.ID, member, payload, policy.NeededInputs())
	}
	initial := newAdmission(guild.ID, member, model.GatekeepConditional, config)
	initial.ObservedAt = observedAt
	record, started, err := s.Store.StartAdmission(initial)
	if err != nil {
		return err
	}
	if !started {
		if membershipTime(member).Equal(record.JoinedAt) {
			return s.recoverJoin(ctx, guild, settings.ModeratorChannel, record)
		}
		return nil
	}
	if input.Available == nil {
		input, _ = s.Snapshots.Build(lookup, guild.ID, member, payload, policy.NeededInputs())
	}
	result := policy.Evaluate(input)
	record.Reasons = result.Reasons
	if record.JoinedAt.IsZero() {
		result.Approve = false
		record.Reasons = append(record.Reasons, model.GatekeepReason{Error: "membership join time is unavailable"})
	}
	if !config.HasDistinctRoles(guild.ID) {
		result.Approve = false
		record.Reasons = append(record.Reasons, model.GatekeepReason{Error: "conditional Gatekeep needs distinct pending and approved roles"})
	}
	if result.Approve {
		approval, err := s.approveLocked(ctx, guild, member, settings, record, ApprovalActor{Automatic: true})
		if err != nil {
			return err
		}
		if approval.Roles.Err == nil {
			return nil
		}
		current, err := s.Store.Admission(guild.ID, member.User.ID)
		if err != nil {
			return err
		}
		if current == nil {
			return model.ErrGatekeepAdmissionChanged
		}
		return errors.Join(approval.Roles.Err, s.assignReview(ctx, guild, settings.ModeratorChannel, member, *current))
	}
	return s.assignReview(ctx, guild, settings.ModeratorChannel, member, record)
}

func (s Service) assignReview(ctx context.Context, guild discord.Guild, channel snowflake.ID, member discord.Member, record model.GatekeepAdmission) error {
	record.Status = model.AdmissionAssigningReview
	if err := s.Store.UpdateAdmission(record); err != nil {
		return err
	}
	var roleErr error
	if !hasRole(member, record.PendingRole) {
		if record.PendingRole == 0 || record.PendingRole == record.GuildID || record.PendingRole == record.ApprovedRole {
			roleErr = errors.New("no valid conditional pending role is configured")
		} else {
			roleErr = s.Discord.AddRole(ctx, record.GuildID, record.UserID, record.PendingRole, "Gatekeep conditional review")
		}
		if roleErr != nil {
			record.Reasons = append(record.Reasons, model.GatekeepReason{Error: "could not assign the pending role"})
		}
	}
	record.Status = model.AdmissionReview
	if err := s.Store.UpdateAdmission(record); err != nil {
		return errors.Join(roleErr, err)
	}
	return errors.Join(roleErr, s.notifyReviewMessages(ctx, guild, channel, record, roleErr == nil))
}

func (s Service) recoverJoin(ctx context.Context, guild discord.Guild, channel snowflake.ID, record model.GatekeepAdmission) error {
	switch record.Status {
	case model.AdmissionReview:
		return s.notifyReviewMessages(ctx, guild, channel, record, true)
	case model.AdmissionApproved:
		if record.System == model.GatekeepManual && record.WelcomeMessage == model.NotificationAttempted {
			return ErrWelcomeDeliveryUncertain
		}
		return nil
	case model.AdmissionProcessing, model.AdmissionAssigningReview, model.AdmissionApproving:
	default:
		return nil
	}
	var member discord.Member
	if s.Members != nil {
		current, err := s.Members.Member(ctx, record.GuildID, record.UserID)
		if err == nil && current != nil && current.User.ID == record.UserID {
			if joined := membershipTime(*current); joined.IsZero() || sameDiscordJoinTime(joined, record.JoinedAt) {
				member = *current
			}
		}
	}
	if record.Status == model.AdmissionApproving {
		if err := s.recoverApproval(&record, member); err != nil {
			return err
		}
	} else {
		record.Status = model.AdmissionReview
		if !hasRole(member, record.PendingRole) {
			record.OperationalError = "admission was interrupted; a moderator must verify the roles"
		}
		if err := s.Store.UpdateAdmission(record); err != nil {
			return err
		}
	}
	if record.Status == model.AdmissionReview && (record.System == model.GatekeepConditional || record.VotekickVoteID != 0) {
		return s.notifyReviewMessages(ctx, guild, channel, record, hasRole(member, record.PendingRole))
	}
	if record.OperationalError != "" {
		return errors.New(record.OperationalError)
	}
	return nil
}
