package gatekeep

import (
	"fmt"
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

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

func approvedInnerHandler(e *handler.CommandEvent, guild discord.Guild, member discord.ResolvedMember) error {
	release, _ := admission.TryBeginMemberApproval(guild.ID, member.User.ID)
	if release == nil {
		return e.CreateMessage(
			interactions.EphemeralMessageContentf(
				"%s is already being approved.", member.Mention(),
			),
		)
	}
	defer release()

	slog.InfoContext(e.Ctx, "Entered approvedInnerHandler")
	// If the deferred ack fails, every subsequent CreateFollowupMessage
	// call will also fail — Discord only accepts followups after an
	// acknowledged interaction. Bail early instead of silently performing
	// role changes the admin can never confirm via the bot's response.
	err := e.DeferCreateMessage(true)
	if err != nil {
		slog.Error("Failed to defer message; aborting approval.", "err", err)
		return err
	}

	settings, manual, policy, err := model.GetGatekeepPolicies(guild.ID)
	isConditional := settings.Method == model.GatekeepConditional
	var guildSettings *model.GuildSettings
	if err == nil && settings.Enabled && !isConditional {
		guildSettings, err = model.GetGuildSettings(guild.ID)
	}
	if err != nil {
		slog.ErrorContext(
			e.Ctx, "Failed to get guild settings.",
			"guild_id", guild.ID,
			"err", err,
		)
		_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("Failed to get guild information."))
		return err
	}

	if !settings.Enabled {
		_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("Gatekeep is not enabled in this server."))
		return err
	}

	if isConditional && !settings.HasDistinctRoles() {
		_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("Conditional Gatekeep requires distinct pending and approved roles."))
		return err
	}
	if isConditional {
		current, err := e.Client().Rest.GetMember(guild.ID, member.User.ID)
		if err != nil {
			slog.Warn("failed to refresh Gatekeep approval member", "guild_id", guild.ID, "user_id", member.User.ID, "error", err)
			_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("Failed to get the member’s current roles."))
			return err
		}
		member.RoleIDs = current.RoleIDs
	}

	hasApprovedRole := false
	hasPendingRole := false
	for _, roleID := range member.RoleIDs {
		switch roleID {
		case settings.ApprovedRole:
			hasApprovedRole = true
		case settings.PendingRole:
			hasPendingRole = true
		}
	}

	if hasApprovedRole && !hasPendingRole {
		_, err = e.CreateFollowupMessage(
			interactions.EphemeralMessageContentf(
				"User %s is already approved.", member.Mention(),
			),
		)
		return err
	}

	reason := fmt.Sprintf("Gatekeep approved by: %s (%s)", e.User().Username, e.User().ID)
	removePending := !isConditional || hasPendingRole
	if _, err := admission.ApproveMember(e.Client().Rest, guild.ID, member.User.ID, settings, removePending, reason); err != nil {
		slog.Warn("failed to complete Gatekeep approval", "guild_id", guild.ID, "user_id", member.User.ID, "error", err)
		if isConditional {
			_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("Could not complete the approval role changes."))
		}
		return err
	}

	slog.InfoContext(e.Ctx, "user has been approved", "guild_id", guild.ID)

	var annotation string
	if !settings.HideApprovalAttribution {
		annotation = fmt.Sprintf("-# Approved by %s", e.User().Mention())
	}
	if isConditional {
		if err := admission.SendNotice(e.Client(), guild.ID, member.Member, policy.Admission, annotation); err != nil {
			slog.Warn("failed to send Gatekeep admission notice", "guild_id", guild.ID, "user_id", member.User.ID, "error", err)
			_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("User approved, but the admission notice could not be sent."))
			return err
		}
		_, err = e.CreateFollowupMessage(interactions.EphemeralMessageContent("User has been approved!"))
		return err
	}

	hasV2 := manual.ApprovedMessageV2 && manual.ApprovedMessageV2JSON != ""
	hasPlain := manual.ApprovedMessage != ""

	if !hasV2 && !hasPlain {
		slog.Info("No approved message set; not sending message.")
		_, err = e.CreateFollowupMessage(
			interactions.EphemeralMessageContent(
				"No approved message set; not sending message. Roles have been set.",
			),
		)
		return err
	}

	channel, channelOk := resolveApprovedMessageChannel(guildSettings, guild)
	if !channelOk {
		slog.Warn(
			"No channel configured for approved message; skipping send.",
			"guild_id", guild.ID,
			"user_id", member.User.ID,
		)
		_, err = e.CreateFollowupMessage(
			interactions.EphemeralMessageContent(
				"User approved, but no channel is configured for the welcome message. Set a Join/Leave channel in settings (or a system channel for this server).",
			),
		)
		return err
	}

	notice := model.GatekeepNotice{
		Channel: channel, Text: manual.ApprovedMessage, UseV2: hasV2, Components: manual.ApprovedMessageV2JSON,
	}
	err = admission.SendMessage(e.Client(), guild, member.Member, notice, annotation)
	if err != nil {
		_, err = e.CreateFollowupMessage(
			interactions.EphemeralMessageContent(
				"Failed to send message to approved user.",
			),
		)
		return err
	}

	_, err = e.CreateFollowupMessage(
		interactions.EphemeralMessageContent(
			"User has been approved!",
		),
	)
	return err
}

// resolveApprovedMessageChannel picks the channel to send the approval
// message in: the configured Join/Leave channel, falling back to the guild's
// system channel. Returns (0, false) if neither is set so callers can surface
// a clear error instead of failing on CreateMessage with channel ID 0.
func resolveApprovedMessageChannel(settings *model.GuildSettings, guild discord.Guild) (snowflake.ID, bool) {
	if settings.JoinLeaveChannel != 0 {
		return settings.JoinLeaveChannel, true
	}
	if guild.SystemChannelID != nil {
		return *guild.SystemChannelID, true
	}
	return 0, false
}
