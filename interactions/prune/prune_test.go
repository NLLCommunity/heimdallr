package prune

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

type pruneREST struct {
	rest.Rest
	members  []discord.Member
	followup []discord.MessageCreate
	removed  []snowflake.ID
}

func (r *pruneREST) GetMembers(_ snowflake.ID, _ int, _ snowflake.ID, _ ...rest.RequestOpt) ([]discord.Member, error) {
	return r.members, nil
}

func (r *pruneREST) GetMember(_, id snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	for _, member := range r.members {
		if member.User.ID == id {
			return &member, nil
		}
	}
	return nil, fmt.Errorf("unknown fixture member %d", id)
}

func (r *pruneREST) RemoveMember(_, id snowflake.ID, _ ...rest.RequestOpt) error {
	r.removed = append(r.removed, id)
	return nil
}

func (r *pruneREST) CreateFollowupMessage(_ snowflake.ID, _ string, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.followup = append(r.followup, message)
	return &discord.Message{}, nil
}

func TestPruneUsesDedicatedGatekeepRoles(t *testing.T) {
	originalDB := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "prune.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = originalDB
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, model.UpdateGatekeepSettings(10, map[string]any{"pending_role": 20, "approved_role": 30}, nil))

	interaction, err := discord.UnmarshalInteraction([]byte(`{
		"id":"100","application_id":"110","type":2,"token":"test","guild_id":"10",
		"data":{"id":"120","name":"prune-pending-members","type":1,"options":[{"name":"days","type":4,"value":2}]}
	}`))
	require.NoError(t, err)
	old := time.Now().Add(-72 * time.Hour)
	recent := time.Now().Add(-24 * time.Hour)
	api := &pruneREST{members: []discord.Member{
		{GuildID: 10, User: discord.User{ID: 101}, JoinedAt: &old, RoleIDs: []snowflake.ID{20}},
		{GuildID: 10, User: discord.User{ID: 102}, JoinedAt: &old, RoleIDs: []snowflake.ID{20}},
		{GuildID: 10, User: discord.User{ID: 103}, JoinedAt: &old, RoleIDs: []snowflake.ID{20, 30}},
		{GuildID: 10, User: discord.User{ID: 104}, JoinedAt: &old},
		{GuildID: 10, User: discord.User{ID: 105}, JoinedAt: &recent, RoleIDs: []snowflake.ID{20}},
	}}
	client := &bot.Client{Rest: api}
	event := &handler.CommandEvent{ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
		GenericEvent:                  events.NewGenericEvent(client, 0, 0),
		ApplicationCommandInteraction: interaction.(discord.ApplicationCommandInteraction),
		Respond: func(_ discord.InteractionResponseType, _ discord.InteractionResponseData, _ ...rest.RequestOpt) error {
			return nil
		},
	}}
	require.NoError(t, PruneHandler(event))
	require.Len(t, api.followup, 2)
	buttons := componentCustomIDs(t, api.followup[1])
	require.Len(t, buttons, 2)
	pruneID, err := uuid.Parse(strings.TrimPrefix(buttons[0], "/button/prune-members/confirm/"))
	require.NoError(t, err)
	candidates, err := model.GetMembersToPrune(pruneID, 10)
	require.NoError(t, err)
	require.Len(t, candidates, 2)
	require.ElementsMatch(t, []snowflake.ID{101, 102}, []snowflake.ID{candidates[0].UserID, candidates[1].UserID})

	api.members[1].RoleIDs = nil
	require.Empty(t, kickMembers(client, 10, pruneID))
	require.Equal(t, []snowflake.ID{101}, api.removed)
}

func TestRegisterInstallsPruneRoutes(t *testing.T) {
	router := handler.New()
	Interactions(router)
	require.True(t, router.Match("/button/prune-members/confirm/id", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
	require.True(t, router.Match("/button/prune-members/cancel/id", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
}

func makeMembers(n int) []discord.Member {
	members := make([]discord.Member, 0, n)
	for i := range n {
		members = append(members, discord.Member{
			User: discord.User{
				ID:       snowflake.ID(100000000000000000 + i),
				Username: fmt.Sprintf("member-with-a-long-username-%04d", i),
			},
		})
	}
	return members
}

func TestBuildPruneConfirmMessages(t *testing.T) {
	pruneID := uuid.New()

	t.Run("few members fit in a single list message plus prompt", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(3))
		require.NoError(t, err)
		require.Len(t, messages, 2)
	})

	t.Run("no message content exceeds the Discord limit", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		require.Greater(t, len(messages), 1)
		for i, msg := range messages {
			assert.LessOrEqual(t, len(msg.Content), 2000, "message %d exceeds 2000 chars", i)
		}
	})

	t.Run("every member is listed across the messages", func(t *testing.T) {
		members := makeMembers(500)
		messages, err := buildPruneConfirmMessages(pruneID, members)
		require.NoError(t, err)

		var all strings.Builder
		for _, msg := range messages {
			all.WriteString(msg.Content)
		}
		joined := all.String()

		for _, member := range members {
			assert.Contains(t, joined, member.User.ID.String())
		}
	})

	t.Run("only the last message has the confirm and cancel buttons", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)

		for i, msg := range messages[:len(messages)-1] {
			assert.Empty(t, msg.Components, "message %d should not have components", i)
		}

		last := messages[len(messages)-1]
		require.NotEmpty(t, last.Components)
		assert.Contains(t, componentCustomIDs(t, last), "/button/prune-members/confirm/"+pruneID.String())
		assert.Contains(t, componentCustomIDs(t, last), "/button/prune-members/cancel/"+pruneID.String())
	})

	t.Run("button message stays short enough to append to later", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		last := messages[len(messages)-1]
		// PruneCancelHandler appends to this message on cancel; it must have
		// plenty of headroom below the 2000 char limit.
		assert.Less(t, len(last.Content), 500)
	})

	t.Run("all messages are ephemeral", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		for i, msg := range messages {
			assert.NotZero(t, msg.Flags&discord.MessageFlagEphemeral, "message %d is not ephemeral", i)
		}
	})
}

func componentCustomIDs(t *testing.T, msg discord.MessageCreate) []string {
	t.Helper()
	var ids []string
	for _, layout := range msg.Components {
		row, ok := layout.(discord.ActionRowComponent)
		if !ok {
			continue
		}
		for _, component := range row.Components {
			if button, ok := component.(discord.ButtonComponent); ok {
				ids = append(ids, button.CustomID)
			}
		}
	}
	return ids
}
