package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/interactions/gatekeep"
	"github.com/NLLCommunity/heimdallr/listeners"
)

type gatekeepFlowREST struct {
	gatekeepSettingsREST
	memberRoles map[snowflake.ID][]snowflake.ID
	notices     []string
	followup    string
}

func (r *gatekeepFlowREST) GetMember(guildID, id snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	if roles, exists := r.memberRoles[id]; exists {
		return &discord.Member{User: discord.User{ID: id}, RoleIDs: roles}, nil
	}
	return r.gatekeepSettingsREST.GetMember(guildID, id, opts...)
}

func (r *gatekeepFlowREST) AddMemberRole(_, member, role snowflake.ID, _ ...rest.RequestOpt) error {
	if !slices.Contains(r.memberRoles[member], role) {
		r.memberRoles[member] = append(r.memberRoles[member], role)
	}
	return nil
}

func (r *gatekeepFlowREST) RemoveMemberRole(_, member, role snowflake.ID, _ ...rest.RequestOpt) error {
	r.memberRoles[member] = slices.DeleteFunc(r.memberRoles[member], func(id snowflake.ID) bool { return id == role })
	return nil
}

func (r *gatekeepFlowREST) CreateMessage(_ snowflake.ID, msg discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.notices = append(r.notices, msg.Content)
	return &discord.Message{}, nil
}

func (r *gatekeepFlowREST) CreateFollowupMessage(_ snowflake.ID, _ string, msg discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.followup = msg.Content
	return &discord.Message{}, nil
}

func TestMigratedGatekeepGuildChangesMethodsAndAdmitsMembers(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	api := &gatekeepFlowREST{memberRoles: make(map[snowflake.ID][]snowflake.ID)}
	client.Rest = api
	join := func(userID snowflake.ID, name string) {
		listeners.OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{
			GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: 10,
			Member: discord.Member{User: discord.User{ID: userID, Username: name}, JoinedAt: new(time.Now())},
		}})
	}
	join(40, "before-switch")
	require.Equal(t, []snowflake.ID{21}, api.memberRoles[40])

	form := url.Values{
		"method": {"conditional"}, "enabled": {"true"}, "pending_role": {"21"}, "approved_role": {"22"},
		"conditional_rules":      {`[{"name":"Known account","expression":"member.username == 'known'","enabled":true}]`},
		"pending_notice_channel": {"25"}, "pending_notice": {"{{User.Mention}}, your join request for {{Server.Name}} is awaiting review."},
		"admission_notice_channel": {"25"}, "admission_notice": {"Welcome to {{Server.Name}}, {{User.Mention}}!"},
	}
	response := gatekeepSettingsRequest(client, form)
	require.Contains(t, response.Body.String(), "data-save-success")

	join(41, "unknown")
	require.Equal(t, []snowflake.ID{21}, api.memberRoles[41])
	require.Equal(t, []string{"<@41>, your join request for Test Guild is awaiting review."}, api.notices)
	join(42, "known")
	require.Equal(t, []snowflake.ID{22}, api.memberRoles[42])
	require.Equal(t, "Welcome to Test Guild, <@42>!\n\n-# Approved automatically by Conditional Gatekeep", api.notices[1])

	approve := func(userID snowflake.ID, commandType discord.ApplicationCommandType, handle func(*handler.CommandEvent) error, snapshotRoles ...snowflake.ID) {
		t.Helper()
		if snapshotRoles == nil {
			snapshotRoles = api.memberRoles[userID]
		}
		roles, err := json.Marshal(snapshotRoles)
		require.NoError(t, err)
		id := userID.String()
		interaction, err := discord.UnmarshalInteraction(fmt.Appendf(nil, `{
			"id":"100","application_id":"110","type":2,"token":"test","guild_id":"10",
			"channel":{"id":"25","type":0},"member":{"user":{"id":"20","username":"admin"}},
			"data":{"id":"120","name":"approve","type":%d,"target_id":%q,
				"options":[{"name":"user","type":6,"value":%q}],
				"resolved":{"users":{%q:{"id":%q,"username":"unknown"}},"members":{%q:{"roles":%s}}}}
		}`, commandType, id, id, id, id, id, roles))
		require.NoError(t, err)
		event := &handler.CommandEvent{ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
			GenericEvent:                  events.NewGenericEvent(client, 0, 0),
			ApplicationCommandInteraction: interaction.(discord.ApplicationCommandInteraction),
			Respond: func(kind discord.InteractionResponseType, _ discord.InteractionResponseData, _ ...rest.RequestOpt) error {
				require.Equal(t, discord.InteractionResponseTypeDeferredCreateMessage, kind)
				return nil
			},
		}, Ctx: context.Background()}
		require.NoError(t, handle(event))
		require.Equal(t, []snowflake.ID{22}, api.memberRoles[userID])
	}
	for _, tc := range []struct {
		id          snowflake.ID
		commandType discord.ApplicationCommandType
		handler     func(*handler.CommandEvent) error
	}{
		{40, discord.ApplicationCommandTypeSlash, gatekeep.ApproveSlashCommandHandler},
		{41, discord.ApplicationCommandTypeUser, gatekeep.ApproveUserCommandHandler},
	} {
		require.Equal(t, []snowflake.ID{21}, api.memberRoles[tc.id])
		approve(tc.id, tc.commandType, tc.handler)
		require.Contains(t, api.followup, "has been approved")
		require.Equal(t, "Welcome to Test Guild, <@"+tc.id.String()+">!\n\n-# Approved by <@20>", api.notices[len(api.notices)-1])
	}
	require.Len(t, api.notices, 4)
	approve(42, discord.ApplicationCommandTypeSlash, gatekeep.ApproveSlashCommandHandler, 21)
	require.Contains(t, api.followup, "already approved")
	require.Len(t, api.notices, 4)

	form.Set("show_approval_attribution", "false")
	require.Contains(t, gatekeepSettingsRequest(client, form).Body.String(), "data-save-success")
	join(44, "known")
	require.Equal(t, []snowflake.ID{22}, api.memberRoles[44])
	require.Len(t, api.notices, 5)
	require.Equal(t, "Welcome to Test Guild, <@44>!", api.notices[4])

	response = gatekeepSettingsRequest(client, url.Values{
		"method": {"manual"}, "enabled": {"true"}, "pending_role": {"21"}, "approved_role": {"22"},
	})
	require.Contains(t, response.Body.String(), "data-save-success")
	api.memberRoles[43] = []snowflake.ID{21, 22}
	approve(43, discord.ApplicationCommandTypeSlash, gatekeep.ApproveSlashCommandHandler)
}
