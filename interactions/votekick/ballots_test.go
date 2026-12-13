package votekick

import (
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestBallotReservationKeepsDeadlineAndCountsOneVotePerVoter(t *testing.T) {
	store := newBallotStore()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	oldJoin := now.Add(-48 * time.Hour)
	targetJoin := now.Add(-time.Hour)
	settings := model.VotekickSettings{GuildID: 10, Enabled: true, NewcomerMinutes: 1440, VotingMinutes: 6, RequiredVotes: 3}
	opener := &discord.Member{GuildID: 10, JoinedAt: &oldJoin, User: discord.User{ID: 21}}
	other := &discord.Member{GuildID: 10, JoinedAt: &oldJoin, User: discord.User{ID: 22}}
	third := &discord.Member{GuildID: 10, JoinedAt: &oldJoin, User: discord.User{ID: 23}}

	first, created, active := store.reserve(settings, 31, opener.User.ID, targetJoin, now)
	require.True(t, created)
	require.False(t, active)
	require.Equal(t, now.Add(6*time.Minute), first.expiresAt)
	require.Empty(t, store.list(settings, opener, now))
	require.Equal(t, voteUnavailable, store.cast(settings, first.id, opener, now).status)
	require.True(t, store.activate(settings, first.id, &moderatorNotice{}, now))

	settings.VotingMinutes = 15
	duplicate, created, active := store.reserve(settings, 31, other.User.ID, targetJoin, now.Add(time.Second))
	require.False(t, created)
	require.True(t, active)
	require.Equal(t, first, duplicate)

	second, created, _ := store.reserve(settings, 32, opener.User.ID, targetJoin, now)
	require.True(t, created)
	require.Equal(t, now.Add(15*time.Minute), second.expiresAt)
	require.Equal(t, voteDuplicate, store.cast(settings, first.id, opener, now).status)
	require.Equal(t, voteRecorded, store.cast(settings, first.id, other, now).status)
	require.Equal(t, voteDuplicate, store.cast(settings, first.id, other, now).status)
	require.Equal(t, voteClaimed, store.cast(settings, first.id, third, now).status)
	require.Equal(t, voteUnavailable, store.cast(settings, first.id, other, now).status)
}

func TestBallotControlsEndAtExpiryRestartOrDisable(t *testing.T) {
	store := newBallotStore()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	joinedAt := now.Add(-48 * time.Hour)
	voter := &discord.Member{GuildID: 10, JoinedAt: &joinedAt, User: discord.User{ID: 21}}
	settings := model.VotekickSettings{GuildID: 10, Enabled: true, NewcomerMinutes: 60, VotingMinutes: 10, RequiredVotes: 2}
	first, _, _ := store.reserve(settings, 31, voter.User.ID, now, now)
	require.True(t, store.activate(settings, first.id, &moderatorNotice{}, now))
	require.Equal(t, voteUnavailable, newBallotStore().cast(settings, first.id, voter, now).status)
	require.Equal(t, voteUnavailable, store.cast(settings, first.id, voter, first.expiresAt).status)
	require.Empty(t, store.list(settings, voter, first.expiresAt))

	second, created, _ := store.reserve(settings, 31, voter.User.ID, now, first.expiresAt)
	require.True(t, created)
	require.NotEqual(t, first.id, second.id)
	require.True(t, store.activate(settings, second.id, &moderatorNotice{}, first.expiresAt))
	foreign := settings
	foreign.GuildID = snowflake.ID(12)
	require.Equal(t, voteUnavailable, store.cast(foreign, second.id, voter, first.expiresAt).status)

	settings.Enabled = false
	settings.DisableGeneration++
	require.Equal(t, voteUnavailable, store.cast(settings, second.id, voter, first.expiresAt).status)
	settings.Enabled = true
	require.Empty(t, store.list(settings, voter, first.expiresAt))
	require.Equal(t, voteUnavailable, store.cast(settings, second.id, voter, first.expiresAt).status)
}
