package admin

import (
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	ix "github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func AdminBanFooterHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)
	guild, isGuild := e.Guild()
	if !isGuild {
		return ix.ErrEventNoGuildID
	}

	data := e.SlashCommandInteractionData()
	resetOption, hasReset := data.OptString("reset")
	alwaysSend, hasAlwaysSend := data.OptBool("always-send")

	settings, err := model.GetGuildSettings(guild.ID)
	if err != nil {
		return err
	}

	if hasAlwaysSend {
		settings.AlwaysSendBanFooter = alwaysSend
		err = model.UpdateGuildSettingsColumns(settings, "AlwaysSendBanFooter")
		if err != nil {
			return e.CreateMessage(ix.EphemeralMessageContent("Failed to save settings."))
		}
		logSettingsCommandUpdate(guild.ID, e.User(), "ban_footer", map[string]any{
			"footer":      settings.BanFooter,
			"always_send": settings.AlwaysSendBanFooter,
		})
		return e.CreateMessage(ix.EphemeralMessageContent("Settings saved."))
	}

	if hasReset && resetOption == "reset" {
		settings.BanFooter = ""
		settings.AlwaysSendBanFooter = false
		err = model.UpdateGuildSettingsColumns(settings, "BanFooter", "AlwaysSendBanFooter")
		if err != nil {
			return err
		}
		logSettingsCommandUpdate(guild.ID, e.User(), "ban_footer", map[string]any{
			"footer":      settings.BanFooter,
			"always_send": settings.AlwaysSendBanFooter,
		})
		return e.CreateMessage(ix.EphemeralMessageContent("Ban footer has been reset."))
	}

	embed := discord.NewEmbed().
		WithTitle("Ban footer").
		WithDescription(utils.Iif(settings.BanFooter == "", "*no footer set*", settings.BanFooter))

	return e.CreateMessage(
		ix.EphemeralMessageContentf(
			"**Always send ban DM:** %s",
			utils.Iif(settings.AlwaysSendBanFooter, "yes", "no"),
		).
			WithEmbeds(embed).
			AddActionRow(discord.NewPrimaryButton("Edit message", adminBanFooterButtonRoute.StaticCustomID())),
	)
}

func AdminBanFooterButtonHandler(e *handler.ComponentEvent) error {
	utils.LogInteraction("admin", e)

	guild, isGuild := e.Guild()
	if !isGuild {
		return ix.ErrEventNoGuildID
	}

	settings, err := model.GetGuildSettings(guild.ID)
	if err != nil {
		return err
	}

	return e.Modal(
		messageModal(
			adminBanFooterModalRoute.StaticCustomID(),
			"Ban footer",
			settings.BanFooter,
		),
	)
}

func AdminBanFooterModalHandler(e *handler.ModalEvent) error {
	utils.LogInteraction("admin", e)
	guild, isGuild := e.Guild()
	if !isGuild {
		return ix.ErrEventNoGuildID
	}

	message := e.Data.Text("message")

	settings, err := model.GetGuildSettings(guild.ID)
	if err != nil {
		return err
	}

	settings.BanFooter = message

	err = model.UpdateGuildSettingsColumns(settings, "BanFooter")
	if err != nil {
		return e.CreateMessage(ix.EphemeralMessageContent("Failed to update ban footer"))
	}
	logSettingsCommandUpdate(guild.ID, e.User(), "ban_footer", map[string]any{
		"footer":      settings.BanFooter,
		"always_send": settings.AlwaysSendBanFooter,
	})

	return e.CreateMessage(ix.EphemeralMessageContent("Ban footer updated."))
}
