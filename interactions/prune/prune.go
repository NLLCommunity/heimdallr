package prune

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	ix "github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

var Interactions = rave.Bundle(
	Prune,
	pruneCancelRoute,
	pruneConfirmRoute,
)

type pruneRouteVars struct {
	PruneID uuid.UUID `rave:"pruneID"`
}

var pruneConfirmRoute = rave.ComponentOf[pruneRouteVars](
	"/button/prune-members/confirm/{pruneID}",
).Handle(PruneConfirmHandler)

var pruneCancelRoute = rave.ComponentOf[pruneRouteVars](
	"/button/prune-members/cancel/{pruneID}",
).Handle(PruneCancelHandler)

var Prune = rave.Slash("prune-pending-members", "Prune members.").
	AddNameLocalization(discord.LocaleNorwegian, "fjern-ventende-medlemmer").
	AddDescriptionLocalization(discord.LocaleNorwegian, "Fjern medlemmer.").
	AddContexts(discord.InteractionContextTypeGuild).
	AddIntegrationTypes(discord.ApplicationIntegrationTypeGuildInstall).
	WithDefaultMemberPermissions(discord.PermissionManageGuild).
	AddOptions(
		rave.OptionInt("days", "The number of days a member has been pending.").
			AddNameLocalization(discord.LocaleNorwegian, "dager").
			AddDescriptionLocalization(discord.LocaleNorwegian, "Antall dager en bruker har vært i serveren og ikke blitt godkjent.").
			WithRequired(true).
			WithMinValue(0).
			WithMaxValue(90),
	).
	Handle(PruneHandler)

func PruneConfirmHandler(e *handler.ComponentEvent) error {
	if e.GuildID() == nil {
		return ix.ErrEventNoGuildID
	}
	guildID := *e.GuildID()

	pruneIDString, ok := e.Vars["pruneID"]
	if !ok {
		return e.CreateMessage(ix.EphemeralMessageContent("An error occurred."))
	}

	pruneID, err := uuid.Parse(pruneIDString)
	if err != nil {
		slog.Warn(
			"failed to parse prune ID",
			"guild_id", guildID,
			"prune_id", pruneIDString,
		)
		return e.CreateMessage(ix.EphemeralMessageContent("An error occurred."))
	}

	if err := e.UpdateMessage(discord.NewMessageUpdate().WithComponents()); err != nil {
		return err
	}

	messages := kickMembers(e.Ctx, e.Client(), guildID, pruneID)

	err = removeKickedMembersAndNotify(e, guildID, pruneID, messages)

	return err
}

func removeKickedMembersAndNotify(e *handler.ComponentEvent, guildID snowflake.ID, pruneID uuid.UUID, messages string) (
	err error,
) {
	members, err := model.GetPrunedMembers(pruneID, guildID)
	if err != nil {
		err = fmt.Errorf("failed to retrieve pruned members: %w", err)
		return
	}

	if len(members) == 0 {
		for _, message := range utils.SplitStringToLengthByLine("No members were pruned.\n"+messages, 2000) {
			if _, err := e.CreateFollowupMessage(ix.EphemeralMessageContent(message)); err != nil {
				return err
			}
		}
		return model.RemoveMembersByPruneID(pruneID, guildID)
	}

	settings, err := model.GetGuildSettings(guildID)
	if err != nil {
		err = fmt.Errorf("failed to retrieve guild settings: %w", err)
		return
	}

	// Prepare the messages that will be shown to moderators and in the join/leave
	// channel if it is enabled.

	modChannelText := ""
	var joinleaveText strings.Builder

	for _, member := range members {

		modChannelText += fmt.Sprintf("-# %s\n", getUsernameOrID(e.Client(), guildID, member.UserID))
		text, err := renderLeaveMessage(e.Client(), guildID, member.UserID)
		if err == nil {
			joinleaveText.WriteString(text + "\n")
		} else {
			fmt.Fprintf(&joinleaveText, "-# `%s` (ID: `%s`) left the server.\n",
				getUsernameOrID(e.Client(), guildID, member.UserID),
				member.UserID)
		}
	}

	// Prepend a title and append any info messages if they exist.
	modChannelText = fmt.Sprintf(
		"## The following users have been pruned:\n%s\n\n%s",
		modChannelText,
		utils.Iif(messages == "", "", "### Messages:\n"+messages),
	)

	// Split messages up into parts, in case there is a long list of pruned members.
	modChannelTextSplit := utils.SplitStringToLengthByLine(modChannelText, 2000)
	joinleaveTextSplit := utils.SplitStringToLengthByLine(joinleaveText.String(), 2000)

	if settings.ModeratorChannel != 0 {
		// Handle moderator notification of pruned members if a moderator channel is defined.
		_, err := e.CreateFollowupMessage(
			ix.EphemeralMessageContent("Users have been pruned"),
		)
		if err != nil {
			slog.Warn(
				"failed to create prune confirmation message",
				"guild_id", guildID,
				"err", err,
			)
		}

		for _, text := range modChannelTextSplit {
			_, err = e.Client().Rest.CreateMessage(
				settings.ModeratorChannel,
				discord.NewMessageCreate().
					WithContent(text),
			)
			if err != nil {
				slog.Warn("failed to create mod prune message", "guild_id", guildID, "err", err)
			}
		}
	} else {
		// if no moderator channel is defined, create an ephemeral message with the
		// information instead
		for _, text := range modChannelTextSplit {
			_, err = e.CreateFollowupMessage(
				ix.EphemeralMessageContent(text),
			)
			if err != nil {
				slog.Warn("failed to create mod prune message", "guild_id", guildID, "err", err)
			}
		}
	}

	// Post leave messages if they are enabled.
	if settings.JoinLeaveChannel != 0 && settings.LeaveMessageEnabled {
		for _, text := range joinleaveTextSplit {
			_, err := e.Client().Rest.CreateMessage(
				settings.JoinLeaveChannel,
				discord.NewMessageCreate().
					WithContent(text),
			)
			if err != nil {
				slog.Warn("failed to create prune join/leave message", "guild_id", guildID, "err", err)
			}
		}
	}

	// Cleanup

	err = model.RemoveMembersByPruneID(pruneID, guildID)
	if err != nil {
		slog.Error("failed to remove members from prune table", "err", err)
	}

	return
}

type pruneStore interface {
	gatekeep.ReviewReader
	DeleteAdmission(snowflake.ID, snowflake.ID, time.Time) error
}

type pruneDiscord interface {
	GetMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Member, error)
	RemoveMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) error
}

func kickMembers(ctx context.Context, client *bot.Client, guildID snowflake.ID, pruneID uuid.UUID) string {
	members, err := model.GetMembersToPrune(pruneID, guildID)
	if err != nil {
		slog.Warn("failed to get members to prune", "guild_id", guildID, "prune_id", pruneID, "error", err)
		return "Could not read the pending prune list."
	}
	store := model.GatekeepStore{DB: model.DB}
	var messages strings.Builder
	for _, candidate := range members {
		kicked, err := kickCandidate(ctx, client.Rest, store, candidate)
		if err != nil {
			slog.Warn("prune processing failed", "guild_id", guildID, "user_id", candidate.UserID, "kicked", kicked, "error", err)
			if kicked {
				fmt.Fprintf(&messages, "Removed member %s but could not clear the Gatekeep record.\n", candidate.UserID)
			} else {
				fmt.Fprintf(&messages, "Could not verify or remove member %s.\n", candidate.UserID)
			}
		} else if !kicked {
			fmt.Fprintf(&messages, "Skipped member %s because the prepared review no longer applies.\n", candidate.UserID)
		}
	}
	return messages.String()
}

func kickCandidate(ctx context.Context, discordAPI pruneDiscord, store pruneStore, candidate model.MemberPendingPrune) (kicked bool, err error) {
	err = gatekeep.Coordinate(candidate.GuildID, candidate.UserID, func() error {
		if candidate.JoinedAt.IsZero() || candidate.System == "" {
			return nil
		}
		current, err := discordAPI.GetMember(candidate.GuildID, candidate.UserID, rest.WithCtx(ctx))
		if err != nil {
			return fmt.Errorf("verify membership: %w", err)
		}
		if current == nil || current.User.ID != candidate.UserID || (current.GuildID != 0 && current.GuildID != candidate.GuildID) ||
			current.JoinedAt == nil || !current.JoinedAt.Equal(candidate.JoinedAt) {
			return nil
		}
		review, err := gatekeep.PendingReviewFor(store, candidate.GuildID, *current)
		if err != nil {
			return err
		}
		if review.System != candidate.System || review.PendingRole != candidate.PendingRole || review.ApprovedRole != candidate.ApprovedRole {
			return nil
		}
		claimed, err := model.ClaimPruneCandidate(candidate)
		if err != nil || !claimed {
			return err
		}
		if err := discordAPI.RemoveMember(candidate.GuildID, candidate.UserID, rest.WithCtx(ctx)); err != nil {
			return errors.Join(err, model.SetMemberPruned(candidate.GuildID, candidate.PruneID, candidate.UserID, false))
		}
		kicked = true
		return store.DeleteAdmission(candidate.GuildID, candidate.UserID, candidate.JoinedAt)
	})
	return kicked, err
}

func PruneCancelHandler(e *handler.ComponentEvent) error {
	if e.GuildID() == nil {
		return ix.ErrEventNoGuildID
	}
	pruneIDString, ok := e.Vars["pruneID"]
	if !ok {
		return e.CreateMessage(ix.EphemeralMessageContent("An error occurred."))
	}

	pruneID, err := uuid.Parse(pruneIDString)
	if err != nil {
		slog.Warn(
			"failed to parse prune ID",
			"guild_id", *e.GuildID(),
			"prune_id", pruneIDString,
		)
		return e.CreateMessage(ix.EphemeralMessageContent("An error occurred."))
	}

	err = model.RemoveMembersByPruneID(pruneID, *e.GuildID())
	if err != nil {
		slog.Warn(
			"failed to discard members pending prune",
			"guild_id", *e.GuildID(),
			"pruneID", pruneID,
		)
		return e.CreateMessage(ix.EphemeralMessageContent("Failed to discard prune list"))
	}

	return e.UpdateMessage(
		discord.NewMessageUpdate().
			WithContent(e.Message.Content + "\n\n**Cancelled!**").WithComponents(),
	)
}

func PruneHandler(e *handler.CommandEvent) error {
	if e.GuildID() == nil {
		return ix.ErrEventNoGuildID
	}
	days := e.SlashCommandInteractionData().Int("days")

	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	prunableMembers, err := getPrunableMembers(e, days)
	if err != nil {
		_, err = e.CreateFollowupMessage(
			ix.EphemeralMessageContent(
				"Failed to prune members: could not get member list.",
			),
		)
		return err
	}

	if len(prunableMembers) == 0 {
		_, err := e.CreateFollowupMessage(ix.EphemeralMessageContent("No pending members meet the prune criteria."))
		return err
	}
	pruneID := uuid.New()
	messages, err := preparePruneMembers(pruneID, prunableMembers)
	if err != nil {
		slog.Error("Failed to prune members.", "err", err)
		_, err = e.CreateFollowupMessage(ix.EphemeralMessageContent("Failed to prune members: could not process list."))
		return err
	}

	for _, message := range messages {
		if _, err = e.CreateFollowupMessage(message); err != nil {
			return err
		}
	}

	return nil
}

type pruneCandidate struct {
	member   discord.Member
	snapshot model.MemberPendingPrune
}

func preparePruneMembers(pruneID uuid.UUID, candidates []pruneCandidate) ([]discord.MessageCreate, error) {
	members := make([]discord.Member, 0, len(candidates))
	rows := make([]model.MemberPendingPrune, 0, len(candidates))
	for _, candidate := range candidates {
		candidate.snapshot.PruneID = pruneID
		rows = append(rows, candidate.snapshot)
		members = append(members, candidate.member)
	}
	messages, err := buildPruneConfirmMessages(pruneID, members)
	if err != nil {
		return nil, err
	}
	if err := model.AddPruneCandidates(rows); err != nil {
		return nil, err
	}
	return messages, nil
}

// buildPruneConfirmMessages builds the confirmation messages for a prune. The
// member list can exceed Discord's 2000 character message limit, so it is
// split across as many messages as needed. The confirm/cancel buttons go on a
// separate short final message, which also leaves room for PruneCancelHandler
// to append to it on cancellation.
func buildPruneConfirmMessages(pruneID uuid.UUID, members []discord.Member) ([]discord.MessageCreate, error) {
	confirmID, err := pruneConfirmRoute.CustomID(pruneRouteVars{PruneID: pruneID})
	if err != nil {
		return nil, err
	}
	cancelID, err := pruneCancelRoute.CustomID(pruneRouteVars{PruneID: pruneID})
	if err != nil {
		return nil, err
	}

	var content strings.Builder
	fmt.Fprintf(&content, "## The following %d members will be pruned and kicked from the server\n", len(members))
	for _, member := range members {
		fmt.Fprintf(&content, "- `%s` (`%s`)\n", member.User.Username, member.User.ID)
	}

	var messages []discord.MessageCreate
	for _, part := range utils.SplitStringToLengthByLine(content.String(), 2000) {
		messages = append(messages, ix.EphemeralMessageContent(part))
	}

	prompt := ix.EphemeralMessageContentf("Prune the %d members listed above?", len(members)).
		AddActionRow(
			discord.NewDangerButton("Prune members", confirmID),
			discord.NewSecondaryButton("Cancel", cancelID),
		)

	return append(messages, prompt), nil
}

func getPrunableMembers(e *handler.CommandEvent, days int) ([]pruneCandidate, error) {
	guild := *e.GuildID()
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	store := model.GatekeepStore{DB: model.DB}
	var candidates []pruneCandidate
	for result := range utils.GetMembersIter(e.Client().Rest, guild) {
		if result.Error != nil {
			return nil, result.Error
		}
		candidate, ok, err := makePruneCandidate(store, guild, result.Value, cutoff)
		if err != nil {
			return nil, err
		}
		if ok {
			candidates = append(candidates, candidate)
		}
	}
	return candidates, nil
}

func makePruneCandidate(store gatekeep.ReviewReader, guild snowflake.ID, member discord.Member, cutoff time.Time) (pruneCandidate, bool, error) {
	if member.JoinedAt == nil || member.JoinedAt.IsZero() || member.JoinedAt.After(cutoff) {
		return pruneCandidate{}, false, nil
	}
	review, err := gatekeep.PendingReviewFor(store, guild, member)
	if err != nil || review.System == "" {
		return pruneCandidate{}, false, err
	}
	return pruneCandidate{member: member, snapshot: model.MemberPendingPrune{
		GuildID: guild, UserID: member.User.ID, JoinedAt: member.JoinedAt.UTC(),
		System: review.System, PendingRole: review.PendingRole, ApprovedRole: review.ApprovedRole,
	}}, true, nil
}

func getUsernameOrID(c *bot.Client, guildID, userID snowflake.ID) string {
	member, ok := c.Caches.Member(guildID, userID)
	if ok {
		return member.User.Username
	}
	user, err := c.Rest.GetUser(userID)
	if err != nil {
		return "ID:" + userID.String()
	}

	return user.Username
}
func renderLeaveMessage(client *bot.Client, guildID, userID snowflake.ID) (string, error) {
	guild, err := client.Rest.GetGuild(guildID, false)
	if err != nil || guild == nil {
		return "", fmt.Errorf("failed to get guild: %w", err)
	}

	settings, err := model.GetGuildSettings(guildID)
	if err != nil {
		return "", fmt.Errorf("failed to get guild settings: %w", err)
	}
	if !settings.LeaveMessageEnabled {
		return "", nil
	}

	user, err := client.Rest.GetUser(userID)
	if err != nil || user == nil {
		return "", fmt.Errorf("failed to get user: %w", err)
	}

	member, err := client.Rest.GetMember(guildID, userID)
	if err != nil || member == nil {
		member = new(discord.Member)
	}
	member.User = *user

	joinleaveInfo := utils.NewMessageTemplateData(*member, guild.Guild)
	contents, err := mustache.RenderRaw(settings.LeaveMessage, true, joinleaveInfo)
	if err != nil {
		return "", fmt.Errorf("failed to render template: %w", err)
	}

	return contents, nil
}
