package admin

import (
	"errors"
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func votekickInfo(settings *model.GuildSettings) string {
	status := "Disabled"
	if settings.VotekickEnabled {
		status = "Enabled"
	}
	windowStart := "when the member joins"
	if settings.VotekickActivityMessages > 0 {
		windowStart = fmt.Sprintf("after %d observed messages", settings.VotekickActivityMessages)
	}
	return fmt.Sprintf(
		"**%s**\nNewcomer window of %d hours starting %s\nMinimum voting time of %d minutes\nVotes expire after %d minutes\nPassage requires %d Yes votes and at least two-thirds support\nAutomatic timeout is %s\nModerator notices go to %s",
		status, settings.VotekickNewcomerHours, windowStart, settings.VotekickDurationMinutes, settings.VotekickCutoff(), settings.VotekickMinimumYes,
		utils.Iif(settings.VotekickAutoTimeout, "on", "off"),
		utils.MentionChannelOrDefault(&settings.ModeratorChannel, "the channel set by `/admin mod-channel`"),
	)
}

func AdminVotekickHandler(e *handler.CommandEvent) error {
	if e.GuildID() == nil {
		return interactions.ErrEventNoGuildID
	}
	if e.Member() == nil || !e.Member().Permissions.Has(discord.PermissionAdministrator) {
		return e.CreateMessage(interactions.EphemeralMessageContent("Only server administrators can configure votekick."))
	}
	utils.LogInteraction("admin", e)
	guildID := *e.GuildID()
	data := e.SlashCommandInteractionData()
	enabled, hasEnabled := data.OptBool("enabled")
	autoTimeout, hasAutoTimeout := data.OptBool("auto-timeout")
	hours, hasHours := data.OptInt("newcomer-hours")
	messages, hasMessages := data.OptInt("newcomer-messages")
	minutes, hasMinutes := data.OptInt("vote-minutes")
	cutoff, hasCutoff := data.OptInt("cutoff-minutes")
	minimum, hasMinimum := data.OptInt("minimum-yes")
	if !utils.Any(hasEnabled, hasAutoTimeout, hasHours, hasMessages, hasMinutes, hasCutoff, hasMinimum) {
		settings, err := model.GetGuildSettings(guildID)
		if err != nil {
			return err
		}
		return e.CreateMessage(interactions.EphemeralMessageContent(votekickInfo(settings)))
	}
	if hasCutoff && cutoff == 0 {
		cutoff = -1
	}

	store := model.VotekickStore{DB: model.DB}
	settings, err := store.EditSettings(e.Ctx, guildID, func(settings *model.GuildSettings) {
		if hasEnabled {
			settings.VotekickEnabled = enabled
		}
		if hasAutoTimeout {
			settings.VotekickAutoTimeout = autoTimeout
		}
		if hasHours {
			settings.VotekickNewcomerHours = hours
		}
		if hasMessages {
			settings.VotekickActivityMessages = messages
		}
		if hasMinutes {
			settings.VotekickDurationMinutes = minutes
		}
		if hasCutoff {
			settings.VotekickCutoffMinutes = cutoff
		}
		if hasMinimum {
			settings.VotekickMinimumYes = minimum
		}
	})
	if err != nil {
		if _, ok := errors.AsType[model.VotekickSettingsError](err); ok {
			return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
		}
		return err
	}
	logSettingsCommandUpdate(guildID, e.User(), "votekick", map[string]any{
		"enabled": settings.VotekickEnabled, "newcomer_hours": settings.VotekickNewcomerHours,
		"vote_minutes": settings.VotekickDurationMinutes, "minimum_yes": settings.VotekickMinimumYes,
		"cutoff_minutes": settings.VotekickCutoff(), "auto_timeout": settings.VotekickAutoTimeout,
		"newcomer_messages": settings.VotekickActivityMessages,
	})
	return e.CreateMessage(interactions.EphemeralMessageContent(votekickInfo(settings)))
}
