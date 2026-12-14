package admin

import (
	"fmt"
	"maps"

	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func AdminGatekeepHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)

	data := e.SlashCommandInteractionData()
	guild, isGuild := e.Guild()
	if !isGuild {
		return interactions.ErrEventNoGuildID
	}

	message := ""
	sharedChanges := make(map[string]any)
	manualChanges := make(map[string]any)

	resetOption, hasReset := data.OptString("reset")
	if hasReset {
		switch resetOption {
		case "enabled":
			sharedChanges["enabled"] = false
			message += "Gatekeep enabled has been reset.\n"
		case "pending-role":
			sharedChanges["pending_role"] = snowflake.ID(0)
			message += "Gatekeep pending role has been reset.\n"
		case "approved-role":
			sharedChanges["approved_role"] = snowflake.ID(0)
			message += "Gatekeep approved role has been reset.\n"
		case "use-pending-role":
			manualChanges["add_pending_role_on_join"] = false
			message += "Give pending role on join has been reset.\n"
		case "all":
			sharedChanges["enabled"] = false
			sharedChanges["pending_role"] = snowflake.ID(0)
			sharedChanges["approved_role"] = snowflake.ID(0)
			manualChanges["add_pending_role_on_join"] = false
			message += "All gatekeep settings have been reset.\n"
		}
	}

	enabled, hasEnabled := data.OptBool("enabled")
	if hasEnabled {
		sharedChanges["enabled"] = enabled
		message += fmt.Sprintf("Gatekeep enabled set to %s\n", utils.Iif(enabled, "yes", "no"))
	}

	pendingRole, hasPendingRole := data.OptRole("pending-role")
	if hasPendingRole {
		sharedChanges["pending_role"] = pendingRole.ID
		message += fmt.Sprintf("Gatekeep pending role set to <@&%d>\n", pendingRole.ID)
	}

	approvedRole, hasApprovedRole := data.OptRole("approved-role")
	if hasApprovedRole {
		sharedChanges["approved_role"] = approvedRole.ID
		message += fmt.Sprintf("Gatekeep approved role set to <@&%d>\n", approvedRole.ID)
	}

	usePendingRole, hasUsePendingRole := data.OptBool("use-pending-role")
	if hasUsePendingRole {
		manualChanges["add_pending_role_on_join"] = usePendingRole
		message += fmt.Sprintf("Give pending role on join set to %s\n", utils.Iif(usePendingRole, "yes", "no"))
	}

	if !hasReset && len(sharedChanges) == 0 && len(manualChanges) == 0 {
		settings, manual, err := model.GetGatekeepConfiguration(guild.ID)
		if err != nil {
			return err
		}
		return e.CreateMessage(interactions.EphemeralMessageContent(gatekeepInfo(settings, manual)))
	}

	if err := model.UpdateGatekeepSettings(guild.ID, sharedChanges, manualChanges); err != nil {
		return err
	}
	auditChanges := maps.Clone(sharedChanges)
	maps.Copy(auditChanges, manualChanges)
	for field, value := range auditChanges {
		if role, ok := value.(snowflake.ID); ok {
			auditChanges[field] = role.String()
		}
	}
	logSettingsCommandUpdate(guild.ID, e.User(), "gatekeep", auditChanges)

	return e.CreateMessage(interactions.EphemeralMessageContent(message))
}

func gatekeepInfo(settings model.GatekeepSettings, manual model.ManualGatekeepSettings) string {
	gatekeepEnabledInfo := "> This determines whether to enable the gatekeep system."
	gatekeepEnabled := fmt.Sprintf(
		"**Gatekeep enabled:** %s\n%s",
		utils.Iif(settings.Enabled, "yes", "no"), gatekeepEnabledInfo,
	)

	gatekeepPendingRoleInfo := "> This is the role given to users pending approval."
	gatekeepPendingRole := fmt.Sprintf(
		"**Gatekeep pending role:** %s\n%s",
		utils.MentionRoleOrDefault(&settings.PendingRole, "not set"),
		gatekeepPendingRoleInfo,
	)

	gatekeepApprovedRoleInfo := "> This is the role given to approved users."
	gatekeepApprovedRole := fmt.Sprintf(
		"**Gatekeep approved role:** %s\n%s",
		utils.MentionRoleOrDefault(&settings.ApprovedRole, "not set"),
		gatekeepApprovedRoleInfo,
	)

	gatekeepAddPendingRoleOnJoinInfo := "> This determines whether to give the pending role to users when they join."
	gatekeepAddPendingRoleOnJoin := fmt.Sprintf(
		"**Give pending role on join:** %s\n%s",
		utils.Iif(manual.AddPendingRoleOnJoin, "yes", "no"), gatekeepAddPendingRoleOnJoinInfo,
	)

	gatekeepApprovedMessageInfo := "Approved message can be viewed by using the `/admin gatekeep-message` command."

	return fmt.Sprintf(
		"## Gatekeep settings\n%s\n\n%s\n\n%s\n\n%s\n\n*%s*",
		gatekeepEnabled, gatekeepPendingRole, gatekeepApprovedRole, gatekeepAddPendingRoleOnJoin,
		gatekeepApprovedMessageInfo,
	)
}
