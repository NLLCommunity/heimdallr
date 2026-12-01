package votekick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

const requestTimeout = 10 * time.Second

var Command = rave.Slash("votekick", "Start a vote to kick a member in their newcomer window").
	AddContexts(discord.InteractionContextTypeGuild).
	AddIntegrationTypes(discord.ApplicationIntegrationTypeGuildInstall).
	AddOptions(rave.OptionUser("member", "The member to vote on").WithRequired(true)).
	Handle(startHandler)

var (
	yesButton    = rave.Component("/votekick/yes").Handle(yesHandler)
	noButton     = rave.Component("/votekick/no").Handle(noHandler)
	Interactions = rave.Bundle(Command, yesButton, noButton)
)

type voteDiscord interface {
	GetGuild(snowflake.ID, bool, ...rest.RequestOpt) (*discord.RestGuild, error)
	GetRoles(snowflake.ID, ...rest.RequestOpt) ([]discord.Role, error)
	GetMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Member, error)
	CreateMessage(snowflake.ID, discord.MessageCreate, ...rest.RequestOpt) (*discord.Message, error)
	UpdateMessage(snowflake.ID, snowflake.ID, discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error)
	UpdateMember(snowflake.ID, snowflake.ID, discord.MemberUpdate, ...rest.RequestOpt) (*discord.Member, error)
	RemoveMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) error
}

type service struct {
	store   model.VotekickStore
	discord voteDiscord
	botID   snowflake.ID
}

func startHandler(e *handler.CommandEvent) error {
	if e.GuildID() == nil || e.Member() == nil {
		return e.CreateMessage(discord.NewMessageCreate().WithEphemeral(true).
			WithContent("Votekick is available to server members."))
	}
	utils.LogInteraction("votekick", e)
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, requestTimeout)
	defer cancel()
	settings, err := model.GetGuildSettings(*e.GuildID())
	message := "Could not start the vote."
	if err == nil {
		s := service{store: model.VotekickStore{DB: model.DB}, discord: e.Client().Rest}
		message, err = s.start(ctx, settings, e.Channel().ID(), e.SlashCommandInteractionData().User("member").ID, &e.Member().Member)
	}
	if err != nil {
		slog.Warn("could not start votekick", "guild_id", *e.GuildID(), "error", err)
	}
	return reply(e.Ctx, e, message)
}

func (s service) start(ctx context.Context, settings *model.GuildSettings, channelID, targetID snowflake.ID, starter *discord.Member) (string, error) {
	if !settings.VotekickEnabled {
		return "Votekick is disabled in this server.", nil
	}
	now := time.Now().UTC()
	cutoff := newcomerCutoff(now, settings.VotekickNewcomerHours)
	if !eligibleVoter(starter, targetID, cutoff) {
		return "Only established server members can start a vote, and you cannot target yourself.", nil
	}
	if _, _, err := s.rejoinConfiguration(ctx, settings.GuildID); err != nil {
		return "Votekick needs configured pending and approved Gatekeep roles for returning members.", err
	}
	target, rejection, err := s.checkTarget(ctx, settings.GuildID, targetID, settings.VotekickNewcomerHours, settings.VotekickActivityMessages)
	if rejection != "" || err != nil {
		return rejection, err
	}
	enabled, err := s.store.Enabled(ctx, settings.GuildID)
	if err != nil {
		return "Could not verify that votekick is enabled.", err
	}
	if !enabled {
		return "Votekick is disabled in this server.", nil
	}

	duration := time.Duration(settings.VotekickCutoff()) * time.Minute
	vote := model.VotekickVote{
		GuildID: settings.GuildID, ChannelID: channelID, TargetID: targetID,
		TargetJoinedAt: target.JoinedAt.UTC(), NewcomerHours: settings.VotekickNewcomerHours,
		ActivityMessages: settings.VotekickActivityMessages,
		Deadline:         time.Now().UTC().Add(duration), MinimumYes: settings.VotekickMinimumYes,
		MinimumVotingMinutes: settings.VotekickDurationMinutes, VotingCutoffMinutes: settings.VotekickCutoff(),
	}
	if err := s.store.Reserve(ctx, &vote); err != nil {
		if errors.Is(err, model.ErrVotekickActive) {
			return "A vote is already active for that member.", nil
		}
		return "Could not start the vote.", err
	}

	// Publish the controls only once the vote is linked to a durable message ID.
	message, err := s.discord.CreateMessage(channelID, discord.NewMessageCreate().
		WithContentf("Opening a votekick for <@%s>…", targetID).
		WithAllowedMentions(&discord.AllowedMentions{}), rest.WithCtx(ctx))
	if err == nil && (message == nil || message.ID == 0) {
		err = errors.New("no vote message ID returned by Discord")
	}
	if err == nil {
		openedAt := time.Now().UTC()
		vote.Deadline = openedAt.Add(duration)
		vote.VoterCutoff = newcomerCutoff(openedAt, vote.NewcomerHours)
		err = s.store.Open(ctx, vote, message.ID)
	}
	if err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
		defer cancel()
		if cleanupErr := s.store.ReleaseReservation(cleanupCtx, vote.ID); cleanupErr != nil {
			slog.Warn("could not release votekick reservation", "vote_id", vote.ID, "error", cleanupErr)
		}
		if message != nil && message.ID != 0 {
			_, _ = s.discord.UpdateMessage(channelID, message.ID, resultMessage(vote, "The vote could not be opened."), rest.WithCtx(cleanupCtx))
		}
		if errors.Is(err, model.ErrVotekickDisabled) {
			return "Votekick is disabled in this server.", nil
		}
		return "Could not publish the vote in this channel.", err
	}
	vote.MessageID = message.ID
	if err := s.publishControls(ctx, vote); err != nil {
		return "Could not confirm publication of the voting controls. Check the vote message for updates.", err
	}
	return fmt.Sprintf("Vote posted at <https://discord.com/channels/%s/%s/%s>.", vote.GuildID, vote.ChannelID, message.ID), nil
}

func (s service) publishControls(ctx context.Context, vote model.VotekickVote) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	ctx, stop := context.WithDeadline(ctx, vote.Deadline)
	defer stop()
	_, err := s.discord.UpdateMessage(vote.ChannelID, vote.MessageID, openMessage(vote), rest.WithCtx(ctx))
	if status := discordStatus(err); status == http.StatusNotFound || status == http.StatusForbidden {
		if cancelErr := s.store.CancelPublication(ctx, vote.ID); cancelErr != nil {
			return errors.Join(err, cancelErr)
		}
	}
	if err != nil {
		return err
	}
	return s.store.ConfirmPublication(ctx, vote.ID, time.Now())
}

func yesHandler(e *handler.ComponentEvent) error {
	return castHandler(e, true)
}

func noHandler(e *handler.ComponentEvent) error {
	return castHandler(e, false)
}

func castHandler(e *handler.ComponentEvent, yes bool) error {
	if e.GuildID() == nil || e.Member() == nil {
		return e.CreateMessage(discord.NewMessageCreate().WithEphemeral(true).
			WithContent("Only established server members can vote."))
	}
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(e.Ctx, requestTimeout)
	defer cancel()
	s := service{store: model.VotekickStore{DB: model.DB}, discord: e.Client().Rest}
	message, err := s.cast(ctx, *e.GuildID(), e.Channel().ID(), e.Message.ID, &e.Member().Member, yes)
	if err != nil {
		slog.Warn("could not record votekick ballot", "guild_id", *e.GuildID(), "message_id", e.Message.ID, "error", err)
	}
	return reply(e.Ctx, e, message)
}

func (s service) cast(ctx context.Context, guildID, channelID, messageID snowflake.ID, voter *discord.Member, yes bool) (string, error) {
	vote, err := s.store.Find(ctx, guildID, channelID, messageID)
	if errors.Is(err, model.ErrVotekickClosed) {
		return "This vote is closed.", nil
	}
	if err != nil {
		return "Could not record your vote.", err
	}
	if !eligibleVoter(voter, vote.TargetID, vote.VoterCutoff) {
		return "Only members who were established when the vote opened can vote.", nil
	}
	switch err := s.store.Cast(ctx, guildID, channelID, messageID, voter.User.ID, yes, time.Now().UTC()); {
	case errors.Is(err, model.ErrVotekickDuplicate):
		return "You already voted. Your original ballot still counts.", nil
	case errors.Is(err, model.ErrVotekickClosed):
		return "This vote is closed.", nil
	case errors.Is(err, model.ErrVotekickDisabled):
		return "Votekick is disabled in this server.", nil
	case err != nil:
		return "Could not record your vote.", err
	default:
		if yes {
			s.tryAutoTimeout(ctx, vote.ID)
		}
		return "Your vote was recorded.", nil
	}
}

func reply(ctx context.Context, e interface {
	UpdateInteractionResponse(discord.MessageUpdate, ...rest.RequestOpt) (*discord.Message, error)
}, message string) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	_, err := e.UpdateInteractionResponse(discord.NewMessageUpdate().WithContent(message).
		WithAllowedMentions(&discord.AllowedMentions{}), rest.WithCtx(ctx))
	return err
}

func openMessage(vote model.VotekickVote) discord.MessageUpdate {
	timing := fmt.Sprintf("A kick can happen from <t:%d:t>. The vote expires <t:%d:R>.", vote.EarliestKick().Unix(), vote.Deadline.Unix())
	if vote.MinimumVotingMinutes > 0 {
		timing = fmt.Sprintf("A kick can happen after %d minutes. The vote expires after %d minutes if it hasn't passed.",
			vote.MinimumVotingMinutes, vote.VotingCutoffMinutes)
	}
	return discord.NewMessageUpdate().
		WithContentf("**Votekick for <@%s>**\n%s Passage requires at least %d Yes votes and two-thirds support. Established members can vote once.",
			vote.TargetID, timing, vote.MinimumYes).
		WithAllowedMentions(&discord.AllowedMentions{}).
		AddActionRow(
			discord.NewSuccessButton("Yes", yesButton.StaticCustomID()),
			discord.NewDangerButton("No", noButton.StaticCustomID()),
		)
}

func resultMessage(vote model.VotekickVote, result string) discord.MessageUpdate {
	return discord.NewMessageUpdate().
		WithContentf("**Votekick for <@%s> closed**\n%d Yes · %d No\n%s", vote.TargetID, vote.Yes, vote.No, result).
		WithAllowedMentions(&discord.AllowedMentions{}).
		ClearComponents()
}

func newcomerCutoff(now time.Time, hours int) time.Time {
	return now.Add(-time.Duration(hours) * time.Hour)
}

func eligibleVoter(member *discord.Member, targetID snowflake.ID, cutoff time.Time) bool {
	return humanMember(member) && member.User.ID != targetID && !member.JoinedAt.After(cutoff)
}

func humanMember(member *discord.Member) bool {
	return member != nil && member.User.ID != 0 && !member.User.Bot && !member.User.System &&
		member.JoinedAt != nil && !member.JoinedAt.IsZero()
}

func (s service) checkTarget(ctx context.Context, guildID, targetID snowflake.ID, newcomerHours, activityMessages int) (*discord.Member, string, error) {
	guild, err := s.discord.GetGuild(guildID, false, rest.WithCtx(ctx))
	if err != nil {
		return nil, "Could not verify the server's ownership and roles.", err
	}
	member, err := s.discord.GetMember(guildID, targetID, rest.WithCtx(ctx))
	if err != nil {
		if discordStatus(err) == http.StatusNotFound {
			return nil, "The target is no longer in this server.", nil
		}
		return nil, "Could not verify the target's membership.", err
	}
	if guild == nil || guild.ID != guildID || member == nil || member.User.ID != targetID {
		return nil, "Could not verify the target's membership.", nil
	}
	var started time.Time
	if humanMember(member) {
		started, err = s.store.ActivityStart(ctx, guildID, targetID, *member.JoinedAt, activityMessages)
		if err != nil {
			return nil, "Could not verify the target's newcomer window.", err
		}
	}
	now := time.Now().UTC()
	return member, targetRejection(guild, member, started, newcomerCutoff(now, newcomerHours), now), nil
}

func targetRejection(guild *discord.RestGuild, member *discord.Member, started, cutoff, now time.Time) string {
	if !humanMember(member) || member.JoinedAt.After(now) {
		return "Only current human members can be targeted."
	}
	if !started.IsZero() && !started.After(cutoff) {
		return "The target is outside the newcomer window."
	}
	if guild.OwnerID == 0 {
		return "Could not verify the server's ownership."
	}
	if member.User.ID == guild.OwnerID {
		return "The server owner is protected from votekick."
	}
	roles := make(map[snowflake.ID]discord.Permissions, len(guild.Roles))
	for _, role := range guild.Roles {
		roles[role.ID] = role.Permissions
	}
	permissions, ok := roles[guild.ID]
	if !ok {
		return "Could not verify the target's role permissions."
	}
	for _, roleID := range member.RoleIDs {
		role, ok := roles[roleID]
		if !ok {
			return "Could not verify the target's role permissions."
		}
		permissions |= role
	}
	const staffPermissions = discord.PermissionAdministrator | discord.PermissionManageGuild |
		discord.PermissionManageRoles | discord.PermissionManageMessages | discord.PermissionKickMembers |
		discord.PermissionBanMembers | discord.PermissionModerateMembers | discord.PermissionManageThreads |
		discord.PermissionManageNicknames
	if permissions&staffPermissions != 0 {
		return "Members with server management or moderation permissions are protected from votekick."
	}
	return ""
}

func discordStatus(err error) int {
	var apiError *rest.Error
	if errors.As(err, &apiError) && apiError.Response != nil {
		return apiError.Response.StatusCode
	}
	return 0
}
