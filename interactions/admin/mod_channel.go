package admin

import (
	"fmt"

	"github.com/disgoorg/disgo/handler"

	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func AdminModChannelHandler(e *handler.CommandEvent) error {
	data := e.SlashCommandInteractionData()
	guild, isGuild := e.Guild()
	if !isGuild {
		return interactions.ErrEventNoGuildID
	}

	channel, hasChannel := data.OptChannel("channel")
	resetOption, hasReset := data.OptString("reset")
	settings, err := model.GetGuildSettings(guild.ID)
	if err != nil {
		return err
	}

	if !hasChannel && !hasReset {
		return e.CreateMessage(interactions.EphemeralMessageContent(modChannelInfo(settings)))
	}

	message := ""

	if hasReset && resetOption == "reset" {
		settings.ModeratorChannel = 0
		message = "Moderator channel has been reset."
	} else if hasChannel {
		settings.ModeratorChannel = channel.ID
		message = fmt.Sprintf("Moderator channel set to <#%d>", channel.ID)
	}

	err = model.UpdateGuildSettingsColumns(settings, "ModeratorChannel")
	if err != nil {
		return err
	}
	logSettingsCommandUpdate(guild.ID, e.User(), "mod_channel", map[string]any{
		"moderator_channel": settings.ModeratorChannel.String(),
	})

	return e.CreateMessage(
		interactions.EphemeralMessageContent(message),
	)
}

func modChannelInfo(settings *model.GuildSettings) string {
	modChannelInfo := "> This is the channel in which notifications and other information for moderators and administrators are sent."
	return fmt.Sprintf(
		"**Moderator channel:** %s\n%s",
		utils.MentionChannelOrDefault(&settings.ModeratorChannel, "not set"),
		modChannelInfo,
	)
}
