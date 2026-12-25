package listeners

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestVotekickActivityStartsAtDistinctThresholdMessage(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "activity.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close(); model.DB = original })

	joined := time.Date(2026, 11, 1, 12, 0, 0, 123456000, time.UTC)
	db.NowFunc = func() time.Time { return joined.Add(-time.Hour) }
	user := discord.User{ID: 100}
	member := discord.Member{User: user, JoinedAt: &joined}
	settings := model.VotekickSettings{GuildID: 10, Enabled: true, NewcomerMinutes: 1440, MessageThreshold: 2, RequiredVotes: 2, VotingMinutes: 10}
	require.NoError(t, model.SaveVotekickSettings(settings, true))
	OnVotekickMemberJoin(&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{GuildID: 10, Member: member}})

	messageJoin := joined.Truncate(time.Millisecond)
	member.JoinedAt = &messageJoin
	dormantUntil := joined.AddDate(0, 0, 14)
	eligible := func(userID snowflake.ID, join, now time.Time) bool {
		got, err := model.IsVotekickNewcomer(10, userID, join, now, 24*time.Hour)
		require.NoError(t, err)
		return got
	}
	require.True(t, eligible(user.ID, joined, dormantUntil))
	require.True(t, eligible(user.ID, messageJoin, dormantUntil))
	require.False(t, eligible(99, joined, dormantUntil))
	require.True(t, eligible(99, joined, joined.Add(time.Hour)))

	settings.MessageThreshold = 4
	require.NoError(t, model.SaveVotekickSettings(settings, true))
	record := func(message discord.Message) {
		OnVotekickMessageCreate(&events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{GuildID: 10, Message: message}})
	}

	first := discord.Message{ID: 1, Author: user, Member: &member, CreatedAt: dormantUntil, Type: discord.MessageTypeDefault}
	record(first)
	record(first)
	for i, mutate := range []func(*discord.Message){
		func(m *discord.Message) { m.Author.Bot = true },
		func(m *discord.Message) { m.Author.System = true },
		func(m *discord.Message) { m.WebhookID = &user.ID },
		func(m *discord.Message) { m.Type = discord.MessageTypeUserJoin },
	} {
		message := first
		message.ID = snowflake.ID(2 + i)
		mutate(&message)
		record(message)
	}
	require.True(t, eligible(user.ID, joined, dormantUntil.AddDate(0, 0, 3)))

	second := first
	second.ID = 6
	second.CreatedAt = dormantUntil.Add(time.Hour)
	second.Type = discord.MessageTypeReply
	record(second)
	require.True(t, eligible(user.ID, joined, second.CreatedAt.Add(23*time.Hour)))
	require.False(t, eligible(user.ID, joined, second.CreatedAt.Add(24*time.Hour)))
	record(second)
	require.False(t, eligible(user.ID, joined, second.CreatedAt.Add(48*time.Hour)))

	rejoined := second.CreatedAt.Add(48 * time.Hour)
	newMembership := member
	newMembership.JoinedAt = &rejoined
	OnVotekickMemberJoin(&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{GuildID: 10, Member: newMembership}})
	OnVotekickMemberLeave(&events.GuildMemberLeave{GuildID: 10, User: user, Member: member})
	record(second)
	require.True(t, eligible(user.ID, rejoined, rejoined.AddDate(0, 0, 14)))

	OnVotekickMemberLeave(&events.GuildMemberLeave{GuildID: 10, User: user})
	require.False(t, eligible(user.ID, rejoined, rejoined.AddDate(0, 0, 14)))
}
