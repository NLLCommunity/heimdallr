package gatekeep

import (
	"context"
	"errors"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/stretchr/testify/require"
)

func TestApproveStopsAtFailedAcknowledgement(t *testing.T) {
	ackErr := errors.New("interaction acknowledgement failed")
	e := &handler.CommandEvent{
		ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
			Respond: func(typ discord.InteractionResponseType, _ discord.InteractionResponseData, _ ...rest.RequestOpt) error {
				require.Equal(t, discord.InteractionResponseTypeDeferredCreateMessage, typ)
				return ackErr
			},
		},
		Ctx: context.Background(),
	}
	require.ErrorIs(t, approvedInnerHandler(e, discord.Guild{ID: 42}, discord.ResolvedMember{}, ""), ackErr)
}

func TestApprovalCommandDefinitions(t *testing.T) {
	slash := ApproveSlash.Build().(discord.SlashCommandCreate)
	user := ApproveUserCommand.Build().(discord.UserCommandCreate)
	require.Equal(t, discord.PermissionKickMembers, *slash.DefaultMemberPermissions.Value)
	require.Equal(t, discord.PermissionKickMembers, *user.DefaultMemberPermissions.Value)
	require.Equal(t, []discord.InteractionContextType{discord.InteractionContextTypeGuild}, slash.Contexts)
	require.Equal(t, slash.Contexts, user.Contexts)
	system := slash.Options[1].(discord.ApplicationCommandOptionString)
	require.Equal(t, "system", system.Name)
	require.False(t, system.Required)
	require.Contains(t, system.Description, "both pending roles")
	require.Len(t, system.Choices, 2)
}
