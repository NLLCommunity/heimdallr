package votekick

import (
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestVoterTenureAtOpening(t *testing.T) {
	opened := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	established := opened.Add(-24 * time.Hour)
	recent := established.Add(time.Second)
	rejoined := opened.Add(time.Minute)
	for _, test := range []struct {
		name            string
		guildID, userID snowflake.ID
		joinedAt        *time.Time
		want            bool
	}{
		{"at boundary", 10, 21, &established, true},
		{"not established at opening", 10, 21, &recent, false},
		{"joined after opening", 10, 21, &rejoined, false},
		{"target", 10, 22, &established, false},
		{"other guild", 11, 21, &established, false},
		{"unknown membership", 10, 21, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			member := &discord.Member{GuildID: test.guildID, User: discord.User{ID: test.userID}, JoinedAt: test.joinedAt}
			require.Equal(t, test.want, voterEligible(member, 10, 22, opened, 24*time.Hour))
		})
	}
}

func TestVotekickProtectsMembersWithGuildModerationPermissions(t *testing.T) {
	guild := &discord.RestGuild{Guild: discord.Guild{ID: 10, OwnerID: 20}, Roles: []discord.Role{{ID: 10}, {ID: 30}}}
	target := &discord.Member{GuildID: 10, User: discord.User{ID: 21}, RoleIDs: []snowflake.ID{30}}
	require.True(t, targetUnprotected(guild, target))
	for _, permission := range []discord.Permissions{
		discord.PermissionAdministrator, discord.PermissionKickMembers, discord.PermissionBanMembers, discord.PermissionModerateMembers,
	} {
		guild.Roles[1].Permissions = permission
		require.False(t, targetUnprotected(guild, target))
	}
	guild.Roles[1].Permissions = 0
	guild.Roles[0].Permissions = discord.PermissionKickMembers
	require.False(t, targetUnprotected(guild, target))
	guild.Roles[0].Permissions = 0

	target.User.Bot = true
	require.False(t, targetUnprotected(guild, target))
	target.User.Bot = false
	target.User.ID = 20
	require.False(t, targetUnprotected(guild, target))
	target.User.ID = 21
	target.RoleIDs = []snowflake.ID{31}
	require.False(t, targetUnprotected(guild, target))
}
