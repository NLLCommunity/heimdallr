package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

func votekickAdmission(hold model.VotekickRejoinHold, member discord.Member) model.GatekeepAdmission {
	record := newAdmission(hold.GuildID, member, hold.System, model.GatekeepConfig{
		GatekeepConfiguration: hold.GatekeepConfiguration, Revision: hold.PolicyRevision,
	})
	record.VotekickVoteID = hold.VoteID
	record.Reasons = []model.GatekeepReason{{RuleName: fmt.Sprintf("Returned after votekick %d", hold.VoteID)}}
	return record
}

func (s Service) votekickApprovalMember(ctx context.Context, record model.GatekeepAdmission) (discord.Member, error) {
	member, err := s.Members.Member(ctx, record.GuildID, record.UserID)
	if err != nil {
		return discord.Member{}, err
	}
	if member == nil || member.User.ID != record.UserID || (member.GuildID != 0 && member.GuildID != record.GuildID) ||
		!membershipTime(*member).Equal(record.JoinedAt) {
		return discord.Member{}, model.ErrGatekeepAdmissionChanged
	}
	return *member, nil
}

// RecheckVotekickRejoin checks a recorded hold without running the ordinary join policy.
func (s Service) RecheckVotekickRejoin(ctx context.Context, guildID, userID snowflake.ID) error {
	return Coordinate(guildID, userID, func() error {
		_, err := s.joinVotekickRejoin(ctx, guildID, discord.Member{User: discord.User{ID: userID}})
		if errors.Is(err, &rest.Error{Code: rest.JSONErrorCodeUnknownMember}) {
			return nil
		}
		return err
	})
}

func (s Service) joinVotekickRejoin(ctx context.Context, guildID snowflake.ID, member discord.Member) (handled bool, err error) {
	hold, err := s.Store.VotekickRejoin(guildID, member.User.ID)
	if err != nil || hold == nil {
		return false, err
	}
	joined := membershipTime(member)
	if !joined.IsZero() && !joined.After(hold.KickedJoinedAt) {
		return true, nil
	}
	defer func() {
		var retryAt *time.Time
		if err != nil && !errors.Is(err, &rest.Error{Code: rest.JSONErrorCodeUnknownMember}) {
			retryAt = new(time.Now().UTC().Add(time.Minute))
		}
		if hold.RetryAt != nil || retryAt != nil {
			err = errors.Join(err, s.Store.ScheduleVotekickRejoin(*hold, retryAt))
		}
	}()
	// Confirm the actual membership before touching roles. A delayed join
	// event from an intermediate membership must not affect the current one.
	if s.Members != nil {
		current, err := s.Members.Member(ctx, guildID, member.User.ID)
		if err != nil {
			return true, err
		}
		if current == nil || current.User.ID != member.User.ID || (current.GuildID != 0 && current.GuildID != guildID) {
			return true, errors.New("could not verify the returning member")
		}
		if !joined.IsZero() && !sameDiscordJoinTime(joined, membershipTime(*current)) {
			return true, nil
		}
		member = *current
		joined = membershipTime(member)
	}
	if joined.IsZero() {
		return true, errors.New("could not verify when the returning member joined")
	}
	if !joined.After(hold.KickedJoinedAt) {
		return true, nil
	}
	settings, err := s.Store.Settings(guildID)
	if err != nil {
		return true, err
	}
	record, _, err := s.Store.StartAdmission(votekickAdmission(*hold, member))
	if err != nil || !record.JoinedAt.Equal(joined) {
		return true, err
	}
	if record.Status == model.AdmissionApproving || record.Status == model.AdmissionApproved {
		return true, s.recoverJoin(ctx, discord.Guild{ID: guildID}, settings.ModeratorChannel, record)
	}
	return true, s.assignVotekickReview(ctx, settings.ModeratorChannel, member, record)
}

func (s Service) assignVotekickReview(ctx context.Context, channel snowflake.ID, member discord.Member, record model.GatekeepAdmission) error {
	const reason = "Gatekeep review after votekick"
	record.Status = model.AdmissionAssigningReview
	if err := s.Store.UpdateAdmission(record); err != nil {
		return err
	}
	roleErr := s.applyVotekickReviewRoles(ctx, member, record, reason)
	record.Status = model.AdmissionReview
	record.OperationalError = ""
	if roleErr != nil {
		record.OperationalError = roleErr.Error()
	}
	if err := s.Store.UpdateAdmission(record); err != nil {
		return errors.Join(roleErr, err)
	}
	return errors.Join(roleErr, s.notifyReview(ctx, channel, record))
}

func (s Service) applyVotekickReviewRoles(ctx context.Context, member discord.Member, record model.GatekeepAdmission, reason string) error {
	if !record.HasDistinctRoles(record.GuildID) {
		return errors.New("votekick review requires distinct pending and approved roles")
	}
	var pendingErr, approvedErr error
	if !hasRole(member, record.PendingRole) {
		if err := s.Discord.AddRole(ctx, record.GuildID, record.UserID, record.PendingRole, reason); err != nil {
			pendingErr = fmt.Errorf("could not assign the pending role: %w", err)
		}
	}
	if hasRole(member, record.ApprovedRole) {
		if err := s.Discord.RemoveRole(ctx, record.GuildID, record.UserID, record.ApprovedRole, reason); err != nil {
			approvedErr = fmt.Errorf("could not remove the approved role from the returning member: %w", err)
		}
	}
	return errors.Join(pendingErr, approvedErr)
}
