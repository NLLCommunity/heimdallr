package admin

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

const conditionalMessageSettings = "Set the pending member message in the dashboard under Settings → Gatekeep → Conditional."

type gatekeepMessageTarget struct {
	System model.GatekeepSystem `rave:"system"`
}

type gatekeepModalTarget struct {
	System   model.GatekeepSystem `rave:"system"`
	Revision uint64               `rave:"revision"`
}

var (
	adminTargetGatekeepMessageButtonRoute = rave.ComponentOf[gatekeepMessageTarget]("/admin/gatekeep-message/button/{system}").Handle(AdminGatekeepMessageButtonHandler)
	adminTargetGatekeepMessageModalRoute  = rave.ModalOf[gatekeepModalTarget]("/admin/gatekeep-message/modal/{system}/{revision}").Handle(AdminGatekeepMessageModalHandler)
)

func AdminGatekeepMessageHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)
	if e.GuildID() == nil {
		return interactions.ErrEventNoGuildID
	}
	guild := *e.GuildID()
	data := e.SlashCommandInteractionData()
	target, err := model.ResolveGatekeepSystem(model.GatekeepSystem(data.String("system")))
	if err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	if target == model.GatekeepConditional {
		return e.CreateMessage(interactions.EphemeralMessageContent(conditionalMessageSettings))
	}
	store := model.GatekeepStore{DB: model.DB}
	config, _, err := store.Config(guild, target)
	if err != nil {
		return err
	}
	settings, err := store.Settings(guild)
	if err != nil {
		return err
	}
	selected, err := model.ResolveGatekeepSystem(settings.GatekeepSystem)
	if err != nil {
		selected = "invalid selection"
	}
	status := fmt.Sprintf("Editing **%s**. Active system is **%s**.", target, selected)

	if data.String("reset") == "reset" {
		if err := saveGatekeepMessage(store, guild, target, config.Revision, "Welcome to the server, {{User.Mention}}!"); err != nil {
			return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
		}
		logGatekeepMessageUpdate(store, guild, target, e.User())
		return e.CreateMessage(interactions.EphemeralMessageContent(status + " The approval message was reset."))
	}
	if config.ApprovedMessageV2 {
		return e.CreateMessage(interactions.EphemeralMessageContent(status + " The approval message uses **Components V2**. Edit it in the dashboard or use `reset` to return to plain text."))
	}
	button, err := adminTargetGatekeepMessageButtonRoute.CustomID(gatekeepMessageTarget{System: target})
	if err != nil {
		return err
	}
	return e.CreateMessage(interactions.EphemeralMessageContent(status).
		WithEmbeds(
			discord.NewEmbed().WithTitle("Gatekeep approval message").WithDescription(config.ApprovedMessage),
			discord.NewEmbed().WithTitle("Placeholder values").WithDescription(utils.MessageTemplateInfo()),
		).
		AddActionRow(discord.NewPrimaryButton("Edit message", button)))
}

func AdminGatekeepMessageButtonHandler(e *handler.ComponentEvent) error {
	utils.LogInteraction("admin", e)
	if e.GuildID() == nil {
		return interactions.ErrEventNoGuildID
	}
	if !canEditGatekeepMessage(e.Member()) {
		return e.CreateMessage(interactions.EphemeralMessageContent("You need Administrator permission to edit Gatekeep settings."))
	}
	target, err := model.ResolveGatekeepSystem(model.GatekeepSystem(e.Vars["system"]))
	if err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	if target == model.GatekeepConditional {
		return e.CreateMessage(interactions.EphemeralMessageContent(conditionalMessageSettings))
	}
	store := model.GatekeepStore{DB: model.DB}
	config, _, err := store.Config(*e.GuildID(), target)
	if err != nil {
		return err
	}
	if config.ApprovedMessageV2 {
		return e.CreateMessage(interactions.EphemeralMessageContent("This message uses Components V2. Edit it in the dashboard."))
	}
	modalID, err := adminTargetGatekeepMessageModalRoute.CustomID(gatekeepModalTarget{System: target, Revision: config.Revision})
	if err != nil {
		return err
	}
	return e.Modal(messageModal(modalID, fmt.Sprintf("%s Gatekeep approval message", target), config.ApprovedMessage))
}

func AdminGatekeepMessageModalHandler(e *handler.ModalEvent) error {
	utils.LogInteraction("admin", e)
	if e.GuildID() == nil {
		return interactions.ErrEventNoGuildID
	}
	if !canEditGatekeepMessage(e.Member()) {
		return e.CreateMessage(interactions.EphemeralMessageContent("You need Administrator permission to edit Gatekeep settings."))
	}
	target, revision, err := parseGatekeepModalTarget(e.Vars)
	if err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	if target == model.GatekeepConditional {
		return e.CreateMessage(interactions.EphemeralMessageContent(conditionalMessageSettings))
	}
	store := model.GatekeepStore{DB: model.DB}
	if err := saveGatekeepMessage(store, *e.GuildID(), target, revision, e.Data.Text("message")); err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	logGatekeepMessageUpdate(store, *e.GuildID(), target, e.User())
	return e.CreateMessage(interactions.EphemeralMessageContentf("The **%s** Gatekeep approval message was updated.", target))
}

func canEditGatekeepMessage(member *discord.ResolvedMember) bool {
	return member != nil && member.Permissions.Has(discord.PermissionAdministrator)
}

func parseGatekeepModalTarget(vars map[string]string) (model.GatekeepSystem, uint64, error) {
	target, err := model.ResolveGatekeepSystem(model.GatekeepSystem(vars["system"]))
	if err != nil {
		return "", 0, err
	}
	revision, err := strconv.ParseUint(vars["revision"], 10, 64)
	if err != nil {
		return target, 0, model.ErrGatekeepStale
	}
	return target, revision, nil
}

func saveGatekeepMessage(store model.GatekeepStore, guild snowflake.ID, target model.GatekeepSystem, revision uint64, message string) error {
	config, _, err := store.Config(guild, target)
	if err != nil {
		return err
	}
	if config.Revision != revision {
		return model.ErrGatekeepStale
	}
	if _, err := mustache.RenderRaw(message, true, utils.MessageTemplateData{}); err != nil {
		return errors.New("the message contains invalid template syntax or placeholders")
	}
	config.ApprovedMessage = message
	config.ApprovedMessageV2 = false
	config.ApprovedMessageV2JSON = ""
	return gatekeep.SaveConfiguration(store, guild, target, config, nil)
}

func logGatekeepMessageUpdate(store model.GatekeepStore, guild snowflake.ID, target model.GatekeepSystem, actor discord.User) {
	_, rules, _ := store.Config(guild, target)
	fields := gatekeep.SettingsAuditFields(target, rules)
	fields["operation"] = "message"
	fields["approved_message_v2"] = false
	logSettingsCommandUpdate(guild, actor, "gatekeep", fields)
}
