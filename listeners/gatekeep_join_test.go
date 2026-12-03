package listeners

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestResolveGatekeepJoinMethod(t *testing.T) {
	tests := []struct {
		name          string
		shared        model.GatekeepSettings
		assignPending bool
		wantRole      snowflake.ID
		wantError     bool
	}{
		{name: "new guild uses Manual defaults"},
		{
			name:          "default method assigns pending role with approval disabled",
			shared:        model.GatekeepSettings{PendingRole: 20},
			assignPending: true, wantRole: 20,
		},
		{
			name:          "explicit Manual assigns configured pending role",
			shared:        model.GatekeepSettings{Method: "manual", Enabled: true, PendingRole: 20},
			assignPending: true, wantRole: 20,
		},
		{
			name:   "approval enabled with join assignment off",
			shared: model.GatekeepSettings{Method: "manual", Enabled: true, PendingRole: 20},
		},
		{name: "assignment enabled without a pending role", assignPending: true},
		{
			name:          "unsupported method rejects configured role assignment",
			shared:        model.GatekeepSettings{Method: "unknown", PendingRole: 20},
			assignPending: true, wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			method, err := resolveGatekeepJoinMethod(tt.shared, model.ManualGatekeepSettings{AddPendingRoleOnJoin: tt.assignPending}, model.ConditionalGatekeepSettings{})
			if tt.wantError {
				require.Error(t, err)
				require.Nil(t, method)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantRole, method.decideJoin(discord.Member{}).pendingRole)
		})
	}
}
