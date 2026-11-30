package listeners

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestModerationMessageTracksOnlyQualifyingVotekickActivity(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "votekick-activity.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; _ = sqlDB.Close() })

	joined := time.Now().UTC().Add(-time.Hour)
	first := snowflake.New(joined.Add(time.Minute))
	base := discord.Message{ID: first, Author: discord.User{ID: 23}, Member: &discord.Member{JoinedAt: &joined}}
	dispatch := func(message discord.Message) {
		OnModerationMessageCreate(&events.GuildMessageCreate{
			GenericGuildMessage: &events.GenericGuildMessage{GuildID: 42, Message: message},
		})
	}
	dispatch(base)
	store := model.VotekickStore{DB: db}
	started, err := store.ActivityStart(context.Background(), 42, 23, joined, 1)
	require.NoError(t, err)
	require.True(t, started.IsZero())

	settings, err := model.GetGuildSettings(42)
	require.NoError(t, err)
	settings.VotekickActivityMessages = 2
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickActivityMessages"))
	for _, mutate := range []func(*discord.Message){
		func(m *discord.Message) { m.Author.Bot = true },
		func(m *discord.Message) { m.Author.System = true },
		func(m *discord.Message) { m.WebhookID = new(snowflake.ID(88)) },
		func(m *discord.Message) { m.Type = discord.MessageTypeUserJoin },
	} {
		message := base
		mutate(&message)
		dispatch(message)
	}
	started, err = store.ActivityStart(context.Background(), 42, 23, joined, 1)
	require.NoError(t, err)
	require.True(t, started.IsZero())

	dispatch(base)
	dispatch(base)
	base.ID = snowflake.New(joined.Add(2 * time.Minute))
	base.Type = discord.MessageTypeReply
	dispatch(base)
	started, err = store.ActivityStart(context.Background(), 42, 23, joined, 2)
	require.NoError(t, err)
	require.True(t, started.Equal(base.ID.Time()))
}
