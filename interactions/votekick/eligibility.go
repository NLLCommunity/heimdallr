package votekick

import (
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

func currentMember(api rest.Rest, guildID, userID snowflake.ID, opts ...rest.RequestOpt) (member *discord.Member, departed bool) {
	member, err := api.GetMember(guildID, userID, opts...)
	if err != nil {
		slog.Debug("could not verify votekick membership", "guild_id", guildID, "user_id", userID, "error", err)
		return nil, rest.IsJSONErrorCode(err, rest.JSONErrorCodeUnknownMember)
	}
	if member == nil || member.GuildID != guildID || member.User.ID != userID ||
		member.JoinedAt == nil || member.JoinedAt.IsZero() {
		return nil, false
	}
	return member, false
}

func voterEligible(member *discord.Member, guildID, targetID snowflake.ID, openedAt time.Time, window time.Duration) bool {
	return member != nil && member.GuildID == guildID && member.User.ID != 0 &&
		member.User.ID != targetID && !member.User.Bot && !member.User.System &&
		member.JoinedAt != nil && !member.JoinedAt.IsZero() && !member.JoinedAt.After(openedAt.Add(-window))
}

func targetUnprotected(guild *discord.RestGuild, target *discord.Member) bool {
	if guild == nil || guild.OwnerID == 0 || target == nil || target.GuildID != guild.ID ||
		target.User.ID == guild.OwnerID || target.User.Bot || target.User.System {
		return false
	}
	const protectedPermissions = discord.PermissionAdministrator | discord.PermissionKickMembers |
		discord.PermissionBanMembers | discord.PermissionModerateMembers
	permissionsByRole := make(map[snowflake.ID]discord.Permissions, len(guild.Roles))
	for _, role := range guild.Roles {
		permissionsByRole[role.ID] = role.Permissions
	}
	permissions, ok := permissionsByRole[guild.ID]
	if !ok {
		return false
	}
	for _, roleID := range target.RoleIDs {
		rolePermissions, ok := permissionsByRole[roleID]
		if !ok {
			return false
		}
		permissions |= rolePermissions
	}
	return permissions&protectedPermissions == 0
}
