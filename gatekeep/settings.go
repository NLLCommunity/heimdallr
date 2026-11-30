package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

type RoleSource interface {
	GetRoles(snowflake.ID, ...rest.RequestOpt) ([]discord.Role, error)
	GetMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Member, error)
}

// ValidateConditionalRoles checks live role membership and the bot's ability
// to assign the roles. Inactive drafts may omit either role.
func ValidateConditionalRoles(ctx context.Context, source RoleSource, botID, guild snowflake.ID, config model.GatekeepConfiguration, active bool) error {
	if active && !config.HasDistinctRoles(guild) {
		return errors.New("conditional Gatekeep requires distinct pending and approved roles")
	}
	if config.PendingRole != 0 && config.PendingRole == config.ApprovedRole {
		return errors.New("conditional pending and approved roles must be distinct")
	}
	if config.PendingRole == guild || config.ApprovedRole == guild {
		return errors.New("@everyone cannot be a Gatekeep role")
	}
	if config.PendingRole == 0 && config.ApprovedRole == 0 {
		return nil
	}
	roles, err := source.GetRoles(guild, rest.WithCtx(ctx))
	if err != nil {
		return fmt.Errorf("could not verify guild roles: %w", err)
	}
	bot, err := source.GetMember(guild, botID, rest.WithCtx(ctx))
	if err != nil || bot == nil {
		return errors.New("could not verify the bot's role permissions")
	}
	return validateRoleHierarchy(guild, config, roles, *bot)
}

func validateRoleHierarchy(guild snowflake.ID, config model.GatekeepConfiguration, roles []discord.Role, bot discord.Member) error {
	byID := make(map[snowflake.ID]discord.Role, len(roles))
	var highest discord.Role
	var permissions discord.Permissions
	for _, role := range roles {
		byID[role.ID] = role
		if role.ID == guild || slices.Contains(bot.RoleIDs, role.ID) {
			permissions |= role.Permissions
			if higherRole(role, highest) {
				highest = role
			}
		}
	}
	if !permissions.Has(discord.PermissionManageRoles) && !permissions.Has(discord.PermissionAdministrator) {
		return errors.New("the bot needs the Manage Roles permission")
	}
	for _, id := range []snowflake.ID{config.PendingRole, config.ApprovedRole} {
		if id == 0 {
			continue
		}
		role, ok := byID[id]
		if !ok || role.Managed || !higherRole(highest, role) {
			return fmt.Errorf("the bot cannot assign Gatekeep role %s", id)
		}
	}
	return nil
}

func higherRole(a, b discord.Role) bool {
	return a.Position > b.Position || (a.Position == b.Position && (b.ID == 0 || a.ID < b.ID))
}

func SaveSettings(store model.GatekeepStore, guild snowflake.ID, target model.GatekeepSystem, config *model.GatekeepConfig, master *model.GatekeepMasterChange) error {
	if err := store.SaveSettings(guild, target, config, master); err != nil {
		return err
	}
	if config != nil && target == model.GatekeepConditional {
		committedPolicies.invalidate(guild, config.Revision+1)
	}
	return nil
}

// SettingsAuditFields records the target and rule identities without storing
// rule source or approval message text in the audit log.
func SettingsAuditFields(target model.GatekeepSystem, rules []model.GatekeepRule) map[string]any {
	fields := map[string]any{"system": string(target)}
	if target == model.GatekeepConditional {
		type ruleIdentity struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		identities := make([]ruleIdentity, 0, len(rules))
		for _, rule := range rules {
			identities = append(identities, ruleIdentity{ID: rule.ID, Name: rule.Name})
		}
		fields["rules"] = identities
	}
	return fields
}
