package listeners

import (
	"log/slog"

	"github.com/disgoorg/disgo/events"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

func OnGatekeepUserJoin(e *events.GuildMemberJoin) {
	shared, manual, err := model.GetGatekeepConfiguration(e.GuildID)
	if err != nil {
		slog.Warn("failed to load Gatekeep settings", "guild_id", e.GuildID, "error", err)
		return
	}

	method, err := gatekeep.ResolveJoinMethod(shared, manual)
	if err != nil {
		slog.Warn("failed to resolve Gatekeep method", "guild_id", e.GuildID, "error", err)
		return
	}
	decision := method.DecideJoin(e.Member)
	if decision.PendingRole == 0 {
		return
	}

	err = e.Client().Rest.AddMemberRole(e.GuildID, e.Member.User.ID, decision.PendingRole)
	if err != nil {
		slog.Warn(
			"failed to add pending role to user",
			"guild_id", e.GuildID,
			"user_id", e.Member.User.ID,
			"role_id", decision.PendingRole,
		)
	}
}
