package gatekeep

import (
	"fmt"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

type JoinMethod interface {
	DecideJoin(discord.Member) JoinDecision
}

// JoinDecision describes a join that requires moderator review and the role
// to assign while the member waits, if one is configured.
type JoinDecision struct {
	PendingRole snowflake.ID
}

func ResolveJoinMethod(shared model.GatekeepSettings, manual model.ManualGatekeepSettings) (JoinMethod, error) {
	switch shared.Method {
	case "", model.GatekeepManual:
		return manualMethod{pendingRole: shared.PendingRole, assignPending: manual.AddPendingRoleOnJoin}, nil
	default:
		return nil, fmt.Errorf("unsupported Gatekeep method %q", shared.Method)
	}
}

type manualMethod struct {
	pendingRole   snowflake.ID
	assignPending bool
}

func (m manualMethod) DecideJoin(discord.Member) JoinDecision {
	if m.assignPending {
		return JoinDecision{PendingRole: m.pendingRole}
	}
	return JoinDecision{}
}
