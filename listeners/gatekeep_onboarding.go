package listeners

import (
	"log/slog"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

func shouldWaitForOnboarding(settings model.GatekeepSettings, member discord.Member) bool {
	return settings.Method == model.GatekeepConditional && settings.Enabled && settings.HasDistinctRoles() &&
		!slices.Contains(member.RoleIDs, settings.ApprovedRole) &&
		member.Flags.Has(discord.MemberFlagStartedOnboarding) && !member.Flags.Has(discord.MemberFlagCompletedOnboarding)
}

func OnGatekeepOnboardingUpdate(e *events.GuildMemberUpdate) {
	if !e.Member.Flags.Has(discord.MemberFlagCompletedOnboarding) {
		return
	}
	userID := e.Member.User.ID
	waiting, err := model.GetGatekeepOnboarding(e.GuildID, userID)
	if err != nil {
		slog.Warn("failed to load waiting Gatekeep join", "guild_id", e.GuildID, "user_id", userID, "error", err)
		return
	}
	// Discord can truncate the same join timestamp to milliseconds.
	joinedAt := time.UnixMicro(waiting.JoinedAtMicros)
	if waiting.UserID == 0 || (e.Member.JoinedAt != nil && e.Member.JoinedAt.UnixMilli() != joinedAt.UnixMilli()) {
		return
	}

	release := gatekeep.LockMemberApproval(e.GuildID, userID)
	defer release()
	// The moderator may have approved this member since the update was emitted.
	// Keep the update's roles as rule inputs and read current roles for role changes.
	current, err := e.Client().Rest.GetMember(e.GuildID, userID)
	if err != nil {
		slog.Warn("failed to resolve completed Gatekeep membership", "guild_id", e.GuildID, "user_id", userID, "error", err)
		return
	}
	if current.JoinedAt == nil || current.JoinedAt.UnixMilli() != joinedAt.UnixMilli() ||
		(e.Member.JoinedAt == nil && !current.Flags.Has(discord.MemberFlagCompletedOnboarding)) {
		return
	}
	settings, policy, claimed, err := model.CompleteGatekeepOnboarding(waiting)
	if err != nil {
		slog.Warn("failed to claim completed Gatekeep onboarding", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
		return
	}
	if !claimed {
		return
	}
	var failedChecks []string
	if settings.Method == model.GatekeepConditional && settings.Enabled {
		updated := *e.GenericGuildMember
		updated.Member.JoinedAt = &joinedAt
		failedChecks = applyGatekeep(&updated, settings, model.ManualGatekeepSettings{}, policy, current.RoleIDs)
	}
	sendModeratorJoinAlert(e.GenericGuildMember, failedChecks)
}

func OnGatekeepMemberLeave(e *events.GuildMemberLeave) {
	if err := model.CancelGatekeepOnboarding(e.GuildID, e.User.ID, e.Member.JoinedAt); err != nil {
		slog.Warn("failed to cancel waiting Gatekeep join", "guild_id", e.GuildID, "user_id", e.User.ID, "error", err)
	}
}
