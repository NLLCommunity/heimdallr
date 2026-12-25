package gatekeep

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

type approvalREST struct {
	rest.Rest
	roleChanges []string
	channelID   snowflake.ID
	message     discord.MessageCreate
	followup    string
}

func (r *approvalREST) AddMemberRole(guild, user, role snowflake.ID, _ ...rest.RequestOpt) error {
	r.roleChanges = append(r.roleChanges, fmt.Sprintf("add %d/%d/%d", guild, user, role))
	return nil
}

func (r *approvalREST) RemoveMemberRole(guild, user, role snowflake.ID, _ ...rest.RequestOpt) error {
	r.roleChanges = append(r.roleChanges, fmt.Sprintf("remove %d/%d/%d", guild, user, role))
	return nil
}

func (r *approvalREST) CreateMessage(channel snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.channelID, r.message = channel, message
	return &discord.Message{}, nil
}

func (r *approvalREST) GetMember(_, id snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	return &discord.Member{User: discord.User{ID: id}, RoleIDs: []snowflake.ID{20}}, nil
}

func (r *approvalREST) CreateFollowupMessage(_ snowflake.ID, _ string, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.followup = message.Content
	return &discord.Message{}, nil
}

func TestApprovalUsesDedicatedGatekeepSettings(t *testing.T) {
	originalDB := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "approval.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = originalDB
		require.NoError(t, sqlDB.Close())
	})
	guildSettings, err := model.GetGuildSettings(200)
	require.NoError(t, err)
	guildSettings.JoinLeaveChannel = 201
	require.NoError(t, model.UpdateGuildSettingsColumns(guildSettings, "JoinLeaveChannel"))

	for _, tc := range []struct {
		name            string
		commandType     int
		handle          func(*handler.CommandEvent) error
		enabled         bool
		v2              bool
		conditional     bool
		hideAttribution bool
	}{
		{"slash command with plain message", 1, ApproveSlashCommandHandler, true, false, false, false},
		{"user action with Components V2", 2, ApproveUserCommandHandler, true, true, false, false},
		{"Manual approval with attribution hidden", 1, ApproveSlashCommandHandler, true, false, false, true},
		{"Conditional slash command", 1, ApproveSlashCommandHandler, true, false, true, false},
		{"Conditional user action with Components V2", 2, ApproveUserCommandHandler, true, true, true, false},
		{"Conditional approval with attribution hidden", 2, ApproveUserCommandHandler, true, true, true, true},
		{"approval disabled", 1, ApproveSlashCommandHandler, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, model.UpdateGatekeepSettings(200, map[string]any{
				"enabled": tc.enabled, "pending_role": 20, "approved_role": 30,
				"hide_approval_attribution": tc.hideAttribution,
			}, map[string]any{
				"approved_message": "Welcome, {{User.Mention}}!", "approved_message_v2": tc.v2,
				"approved_message_v2_json": `[{"type":10,"content":"Welcome, {{User.Mention}}!"}]`,
			}))
			if tc.conditional {
				policy := model.ConditionalGatekeepSettings{Admission: model.GatekeepNotice{
					Channel: 202, Text: "Welcome, {{User.Mention}}!", UseV2: tc.v2,
					Components: `[{"type":10,"content":"Welcome, {{User.Mention}}!"}]`,
				}, Rules: []model.GatekeepRule{{Name: "Would fail on join", Expression: "false", Enabled: true}}}
				require.NoError(t, model.SaveGatekeepConfiguration(200, map[string]any{"method": model.GatekeepConditional}, nil, &policy))
			}
			// Approval never evaluates rules, even when Conditional is selected.
			require.NoError(t, db.Exec("INSERT INTO conditional_gatekeep_settings (guild_id, rules) VALUES (200, 'invalid') ON CONFLICT(guild_id) DO UPDATE SET rules = 'invalid'").Error)
			interaction, err := discord.UnmarshalInteraction(fmt.Appendf(nil, `{
				"id":"175928847299117063","application_id":"300","type":2,"token":"test","guild_id":"200",
				"channel":{"id":"210","type":0},"member":{"user":{"id":"100","username":"moderator"}},
				"data":{"id":"301","name":"approve","type":%d,"target_id":"400",
					"options":[{"name":"user","type":6,"value":"400"}],
					"resolved":{"users":{"400":{"id":"400","username":"member"}},"members":{"400":{"roles":["20"]}}}}
			}`, tc.commandType))
			require.NoError(t, err)
			caches := cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagEmojis))
			caches.AddGuild(discord.Guild{ID: 200, Name: "Test Guild"})
			api := &approvalREST{}
			client := &bot.Client{Caches: caches, Rest: api}
			event := &handler.CommandEvent{ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
				GenericEvent:                  events.NewGenericEvent(client, 0, 0),
				ApplicationCommandInteraction: interaction.(discord.ApplicationCommandInteraction),
				Respond: func(response discord.InteractionResponseType, _ discord.InteractionResponseData, _ ...rest.RequestOpt) error {
					require.Equal(t, discord.InteractionResponseTypeDeferredCreateMessage, response)
					return nil
				},
			}, Ctx: context.Background()}
			require.NoError(t, tc.handle(event))
			if !tc.enabled {
				require.Empty(t, api.roleChanges)
				require.Zero(t, api.channelID)
				require.Contains(t, api.followup, "not enabled")
				return
			}
			require.Equal(t, []string{"add 200/400/30", "remove 200/400/20"}, api.roleChanges)
			expectedChannel := 201
			if tc.conditional {
				expectedChannel = 202
			}
			require.EqualValues(t, expectedChannel, api.channelID)
			require.Contains(t, api.followup, "has been approved")
			const welcome = "Welcome, <@400>!"
			const attribution = "-# Approved by <@100>"
			if tc.v2 {
				require.True(t, api.message.Flags.Has(discord.MessageFlagIsComponentsV2))
				expected := []discord.LayoutComponent{discord.NewTextDisplay(welcome)}
				if !tc.hideAttribution {
					expected = append(expected, discord.NewTextDisplay(attribution))
				}
				require.Equal(t, expected, api.message.Components)
			} else {
				expected := welcome
				if !tc.hideAttribution {
					expected += "\n\n" + attribution
				}
				require.Equal(t, expected, api.message.Content)
			}
		})
	}
}
