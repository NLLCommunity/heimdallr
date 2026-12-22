package admin

import (
	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func AdminGatekeepMessageHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)

	guild, isGuild := e.Guild()
	if !isGuild {
		return interactions.ErrEventNoGuildID
	}

	data := e.SlashCommandInteractionData()
	resetOption, hasReset := data.OptString("reset")

	if hasReset && resetOption == "reset" {
		if err := saveGatekeepApprovalMessage(guild.ID, "Welcome to the server, {{User.Mention}}!"); err != nil {
			return err
		}
		logSettingsCommandUpdate(guild.ID, e.User(), "gatekeep", map[string]any{
			"approved_message_v2": false,
		})
		return e.CreateMessage(interactions.EphemeralMessageContent("Manual Gatekeep approval message has been reset."))
	}

	settings, err := model.GetManualGatekeepSettings(guild.ID)
	if err != nil {
		return err
	}
	if settings.ApprovedMessageV2 {
		return e.CreateMessage(
			interactions.EphemeralMessageContent(
				"The Manual Gatekeep approval message is currently using **Components V2** mode, which can only be edited from the web dashboard.\n\nUse the `reset` option to switch back to plain text mode.",
			),
		)
	}

	embed := discord.NewEmbed().
		WithTitle("Manual Gatekeep approval message").
		WithDescription(settings.ApprovedMessage)

	templateInfoEmbed := discord.NewEmbed().
		WithTitle("Placeholder values").
		WithDescription(utils.MessageTemplateInfo())

	return e.CreateMessage(
		interactions.EphemeralMessageContent("").
			WithEmbeds(embed, templateInfoEmbed).
			AddActionRow(discord.NewPrimaryButton("Edit message", adminGatekeepMessageButtonRoute.StaticCustomID())),
	)
}

func AdminGatekeepMessageButtonHandler(e *handler.ComponentEvent) error {
	utils.LogInteraction("admin", e)

	guild, isGuild := e.Guild()
	if !isGuild {
		return interactions.ErrEventNoGuildID
	}

	settings, err := model.GetManualGatekeepSettings(guild.ID)
	if err != nil {
		return err
	}

	if settings.ApprovedMessageV2 {
		return e.CreateMessage(
			interactions.EphemeralMessageContent(
				"The Manual Gatekeep approval message uses Components V2 and can only be edited from the web dashboard.",
			),
		)
	}

	return e.Modal(
		messageModal(
			adminGatekeepMessageModalRoute.StaticCustomID(),
			"Manual Gatekeep approval message",
			settings.ApprovedMessage,
		),
	)
}

func AdminGatekeepMessageModalHandler(e *handler.ModalEvent) error {
	utils.LogInteraction("admin", e)

	guild, inGuild := e.Guild()
	if !inGuild {
		return nil
	}
	message := e.Data.Text("message")

	_, err := mustache.RenderRaw(message, true, utils.MessageTemplateData{})
	if err != nil {
		return e.CreateMessage(
			interactions.EphemeralMessageContent("The message contains data that is invalid; this may be caused by invalid placeholders."),
		)
	}

	if err := saveGatekeepApprovalMessage(guild.ID, message); err != nil {
		return err
	}
	logSettingsCommandUpdate(guild.ID, e.User(), "gatekeep", map[string]any{
		"approved_message_v2": false,
	})

	return e.CreateMessage(interactions.EphemeralMessageContent("Manual Gatekeep approval message updated."))
}

func saveGatekeepApprovalMessage(guildID snowflake.ID, message string) error {
	return model.UpdateGatekeepSettings(guildID, nil, map[string]any{
		"approved_message":         message,
		"approved_message_v2":      false,
		"approved_message_v2_json": "",
	})
}
