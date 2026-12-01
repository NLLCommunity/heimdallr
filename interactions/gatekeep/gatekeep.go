package gatekeep

import (
	"errors"
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	admission "github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
)

var Interactions = rave.Bundle(
	ApproveSlash,
	ApproveUserCommand,
)

func getGuild(e *handler.CommandEvent) (guild discord.Guild, success bool, inGuild bool) {
	if e.GuildID() == nil {
		return
	}
	inGuild = true
	guild, success = e.Guild()

	if success {
		return
	}

	restGuild, err := e.Client().Rest.GetGuild(*e.GuildID(), false)
	if err != nil {
		slog.Warn("Failed to get guild", "guild_id", *e.GuildID(), "err", err)
		return
	}

	guild = restGuild.Guild
	success = true
	return
}

func approvedInnerHandler(e *handler.CommandEvent, guild discord.Guild, member discord.ResolvedMember, target model.GatekeepSystem) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	effects := admission.DiscordEffects{Client: e.Client()}
	service := admission.Service{Store: model.GatekeepStore{DB: model.DB}, Discord: effects, Members: effects}
	result, err := service.Approve(e.Ctx, guild, member.User.ID, target, admission.ApprovalActor{Moderator: e.User()})
	response := "User has been approved!"
	switch {
	case errors.Is(err, admission.ErrGatekeepDisabled):
		response = "Gatekeep is disabled in this server."
	case errors.Is(err, admission.ErrConflictingSystem), errors.Is(err, admission.ErrAmbiguousReview):
		response = err.Error()
	case err != nil:
		response = "Gatekeep could not finish processing the approval. Check the member's roles before retrying."
		slog.WarnContext(e.Ctx, "Gatekeep approval could not be processed", "guild_id", guild.ID, "user_id", member.User.ID, "error", err)
	case result.AlreadyApproved:
		response = "This member is already approved."
		switch result.Welcome.State {
		case model.NotificationAttempted:
			response += " Delivery of the previous welcome could not be confirmed."
		case model.NotificationFailed:
			response += " The previous welcome failed to send."
		}
	case result.Roles.State == admission.ApprovalPendingRemovalFailed:
		response = "The approved role was applied, but the pending role could not be removed. Retry approval to finish the role changes."
	case result.Roles.Err != nil:
		response = "Gatekeep could not grant the approved role."
	case errors.Is(result.Welcome.Err, admission.ErrWelcomeUnset):
		response = "User approved. No welcome message is configured."
	case errors.Is(result.Welcome.Err, admission.ErrWelcomeChannel):
		response = "User approved. Set a Join/Leave channel or system channel to send welcome messages."
	case result.Welcome.Err != nil:
		response = "User approved, but the welcome message could not be sent."
		slog.WarnContext(e.Ctx, "Gatekeep welcome failed", "guild_id", guild.ID, "user_id", member.User.ID, "error", result.Welcome.Err)
	}
	switch result.ReviewNotification {
	case model.NotificationAttempted:
		response += " Delivery of the review notification could not be confirmed."
	case model.NotificationFailed:
		response += " The review notification failed to send."
	case model.NotificationSkipped:
		response += " The review notification had no moderator channel."
	}
	for _, message := range admission.ReviewReasonMessages(response, result.ReviewReasons, result.OperationalError) {
		if _, err := e.CreateFollowupMessage(interactions.EphemeralMessageContent(message)); err != nil {
			return err
		}
	}
	return nil
}
