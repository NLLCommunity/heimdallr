package votekick

import (
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestVotekickCommandRegistration(t *testing.T) {
	command := Command.Build().(discord.SlashCommandCreate)
	require.Equal(t, "votekick", command.Name)
	require.Equal(t, []discord.InteractionContextType{discord.InteractionContextTypeGuild}, command.Contexts)
	require.Nil(t, command.DefaultMemberPermissions.Value)
	require.Len(t, command.Options, 1)
	member := command.Options[0].(discord.ApplicationCommandOptionUser)
	require.Equal(t, "member", member.Name)
	require.True(t, member.Required)

	router := handler.New()
	Interactions(router)
	require.True(t, router.Match("/votekick/yes", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
	require.True(t, router.Match("/votekick/no", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
}

func TestVotekickMembershipEligibility(t *testing.T) {
	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	cutoff := now.Add(-24 * time.Hour)
	require.True(t, eligibleVoter(memberAt(101, cutoff), 102, cutoff))
	require.False(t, eligibleVoter(memberAt(101, cutoff.Add(time.Nanosecond)), 102, cutoff))
	require.False(t, eligibleVoter(memberAt(102, cutoff), 102, cutoff))
	require.False(t, eligibleVoter(nil, 102, cutoff))
	bot := memberAt(110, cutoff)
	bot.User.Bot = true
	require.False(t, eligibleVoter(bot, 102, cutoff))

	guild := &discord.RestGuild{
		Guild: discord.Guild{ID: 42, OwnerID: 200},
		Roles: []discord.Role{
			{ID: 42}, {ID: 400, Permissions: discord.PermissionKickMembers},
			{ID: 401, Permissions: discord.PermissionAdministrator},
		},
	}
	rejection := func(member *discord.Member) string {
		return targetRejection(guild, member, *member.JoinedAt, cutoff, now)
	}
	newcomer := memberAt(102, cutoff.Add(time.Nanosecond))
	require.Empty(t, rejection(newcomer))
	require.NotEmpty(t, rejection(memberAt(102, cutoff)))
	require.NotEmpty(t, rejection(memberAt(102, now.Add(time.Nanosecond))))
	require.NotEmpty(t, rejection(memberAt(200, now)))
	for _, roleID := range []snowflake.ID{400, 401, 999} {
		newcomer.RoleIDs = []snowflake.ID{roleID}
		require.NotEmpty(t, rejection(newcomer))
	}
	newcomer.RoleIDs = nil
	newcomer.User.Bot = true
	require.NotEmpty(t, rejection(newcomer))
}

func memberAt(id snowflake.ID, joined time.Time) *discord.Member {
	return &discord.Member{User: discord.User{ID: id}, JoinedAt: &joined}
}
