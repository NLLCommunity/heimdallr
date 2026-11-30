package gatekeep

import (
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

var ApproveSlash = rave.Slash("approve", "Approve a user into the server").
	WithDefaultMemberPermissions(discord.PermissionKickMembers).
	AddIntegrationTypes(discord.ApplicationIntegrationTypeGuildInstall).
	AddContexts(discord.InteractionContextTypeGuild).
	AddOptions(
		rave.OptionUser("user", "The user to approve").WithRequired(true),
		rave.OptionString("system", "Choose the review system when both pending roles match").
			AddChoice("Manual", string(model.GatekeepManual)).
			AddChoice("Conditional", string(model.GatekeepConditional)),
	).
	Handle(ApproveSlashCommandHandler)

var ApproveSlashCommand = ApproveSlash.Build().(discord.SlashCommandCreate)

func ApproveSlashCommandHandler(e *handler.CommandEvent) error {
	utils.LogInteractionContext("gatekeep", e, e.Ctx)

	guild, success, inGuild := getGuild(e)
	if !inGuild {
		slog.Warn("approve command supplied in DMs or guild ID is otherwise nil")
		return nil
	}
	if !success {
		slog.Warn("approve command: failed to get guild")
		return nil
	}

	data := e.SlashCommandInteractionData()
	return approvedInnerHandler(e, guild, data.Member("user"), model.GatekeepSystem(data.String("system")))
}
