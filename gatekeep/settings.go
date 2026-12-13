package gatekeep

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

func ValidateConditionalRoles(ctx context.Context, client *bot.Client, guildID snowflake.ID, settings model.GatekeepSettings) error {
	if settings.Method != model.GatekeepConditional || !settings.Enabled {
		return nil
	}
	if !settings.HasDistinctRoles() {
		return fmt.Errorf("choose distinct pending and approved roles to enable Conditional Gatekeep")
	}
	botID := client.ID()
	if botID == 0 {
		botID = client.ApplicationID
	}
	if botID == 0 || client.Rest == nil {
		return fmt.Errorf("could not verify Heimdallr's roles in this server")
	}
	member, err := client.Rest.GetMember(guildID, botID, rest.WithCtx(ctx))
	if err != nil {
		slog.Warn("failed to verify Gatekeep role assignments", "guild_id", guildID, "error", err)
		return fmt.Errorf("could not verify Heimdallr's roles in this server")
	}
	roles, err := client.Rest.GetRoles(guildID, rest.WithCtx(ctx))
	if err != nil {
		slog.Warn("failed to load guild roles for Gatekeep", "guild_id", guildID, "error", err)
		return fmt.Errorf("could not load this server's roles")
	}
	return validateAssignableRoles(guildID, member.RoleIDs, roles, settings)
}

func validateAssignableRoles(guildID snowflake.ID, botRoles []snowflake.ID, roles []discord.Role, settings model.GatekeepSettings) error {
	var highest discord.Role
	var permissions discord.Permissions
	byID := make(map[snowflake.ID]discord.Role, len(roles))
	for _, role := range roles {
		byID[role.ID] = role
		if role.ID == guildID {
			permissions |= role.Permissions
		} else if slices.Contains(botRoles, role.ID) {
			permissions |= role.Permissions
			if highest.ID == 0 || ranksAbove(role, highest) {
				highest = role
			}
		}
	}
	if !permissions.Has(discord.PermissionAdministrator) && !permissions.Has(discord.PermissionManageRoles) {
		return fmt.Errorf("using Conditional Gatekeep requires Heimdallr to have the Manage Roles permission")
	}
	pending := byID[settings.PendingRole]
	if !assignableRole(guildID, highest, pending) {
		return fmt.Errorf("choose a pending role Heimdallr can assign")
	}
	approved := byID[settings.ApprovedRole]
	if !assignableRole(guildID, highest, approved) {
		return fmt.Errorf("choose an approved role Heimdallr can assign")
	}
	return nil
}

func assignableRole(guildID snowflake.ID, highest, role discord.Role) bool {
	return role.ID != 0 && role.ID != guildID && !role.Managed && highest.ID != 0 && ranksAbove(highest, role)
}

// Discord uses the older snowflake as the higher role when positions tie.
func ranksAbove(a, b discord.Role) bool {
	return a.Position > b.Position || (a.Position == b.Position && a.ID < b.ID)
}
