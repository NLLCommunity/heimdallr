package listeners

import (
	"fmt"
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

func OnGatekeepUserJoin(e *events.GuildMemberJoin) {
	shared, manual, err := model.GetGatekeepConfiguration(e.GuildID)
	if err != nil {
		slog.Warn("failed to load Gatekeep settings", "guild_id", e.GuildID, "error", err)
		return
	}

	method, err := resolveGatekeepJoinMethod(shared, manual)
	if err != nil {
		slog.Warn("failed to resolve Gatekeep method", "guild_id", e.GuildID, "error", err)
		return
	}
	decision := method.decideJoin(e.Member)
	if decision.pendingRole == 0 {
		return
	}

	err = e.Client().Rest.AddMemberRole(e.GuildID, e.Member.User.ID, decision.pendingRole)
	if err != nil {
		slog.Warn(
			"failed to add pending role to user",
			"guild_id", e.GuildID,
			"user_id", e.Member.User.ID,
			"role_id", decision.pendingRole,
		)
	}
}

type gatekeepJoinMethod interface {
	decideJoin(discord.Member) gatekeepJoinDecision
}

// Each join requires review. The pending role is optional.
type gatekeepJoinDecision struct {
	pendingRole snowflake.ID
}

func resolveGatekeepJoinMethod(shared model.GatekeepSettings, manual model.ManualGatekeepSettings) (gatekeepJoinMethod, error) {
	switch shared.Method {
	case "", model.GatekeepManual:
		return manualGatekeep{pendingRole: shared.PendingRole, assignPending: manual.AddPendingRoleOnJoin}, nil
	default:
		return nil, fmt.Errorf("unsupported Gatekeep method %q", shared.Method)
	}
}

type manualGatekeep struct {
	pendingRole   snowflake.ID
	assignPending bool
}

func (m manualGatekeep) decideJoin(discord.Member) gatekeepJoinDecision {
	if m.assignPending {
		return gatekeepJoinDecision{pendingRole: m.pendingRole}
	}
	return gatekeepJoinDecision{}
}
