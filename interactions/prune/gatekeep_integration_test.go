package prune

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

type integrationDiscord struct {
	guild           snowflake.ID
	members         map[snowflake.ID]discord.Member
	unavailableUser snowflake.ID
	messages        map[snowflake.ID][]discord.MessageCreate
}

func (d *integrationDiscord) Member(_ context.Context, guild, user snowflake.ID) (*discord.Member, error) {
	member, ok := d.members[user]
	if !ok || guild != d.guild {
		return nil, &rest.Error{Code: rest.JSONErrorCodeUnknownMember}
	}
	return &member, nil
}

func (d *integrationDiscord) GetMember(guild, user snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	return d.Member(context.Background(), guild, user)
}

func (d *integrationDiscord) RemoveMember(_ snowflake.ID, user snowflake.ID, _ ...rest.RequestOpt) error {
	delete(d.members, user)
	return nil
}

func (d *integrationDiscord) AddRole(_ context.Context, _, user, role snowflake.ID, _ string) error {
	member := d.members[user]
	member.RoleIDs = append(member.RoleIDs, role)
	d.members[user] = member
	return nil
}

func (d *integrationDiscord) RemoveRole(_ context.Context, _, user, role snowflake.ID, _ string) error {
	member := d.members[user]
	member.RoleIDs = slices.DeleteFunc(member.RoleIDs, func(r snowflake.ID) bool { return r == role })
	d.members[user] = member
	return nil
}

func (d *integrationDiscord) Send(_ context.Context, channel snowflake.ID, message discord.MessageCreate) error {
	d.messages[channel] = append(d.messages[channel], message)
	return nil
}

func (*integrationDiscord) EmojiMap(snowflake.ID) map[string]discord.Emoji { return nil }

func (d *integrationDiscord) PublicUser(_ context.Context, user snowflake.ID) (json.RawMessage, error) {
	if user == d.unavailableUser {
		return nil, errors.New("public profile retrieval failed")
	}
	return json.RawMessage(fmt.Sprintf(`{"id":%q,"primary_guild":null}`, user.String())), nil
}

func (*integrationDiscord) GuildMember(context.Context, snowflake.ID, snowflake.ID) (json.RawMessage, error) {
	return nil, errors.New("unexpected member enrichment")
}

func TestSelectableGatekeepLifecycle(t *testing.T) {
	store := pruneTestStore(t)
	const guildID = 87213
	const moderatorChannel = 51
	welcomeChannel := snowflake.ID(52)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	joined := now.Add(-48 * time.Hour)
	guild := discord.Guild{ID: guildID, SystemChannelID: &welcomeChannel}
	ctx := context.Background()
	api := &integrationDiscord{guild: guildID, members: map[snowflake.ID]discord.Member{}, messages: map[snowflake.ID][]discord.MessageCreate{}}
	service := gatekeep.Service{Store: store, Discord: api, Members: api, Snapshots: gatekeep.SnapshotBuilder{
		Lookup: api, Now: func() time.Time { return now },
	}}
	add := func(age time.Duration) discord.Member {
		id := snowflake.New(now.Add(-age))
		member := discord.Member{GuildID: guildID, JoinedAt: &joined, User: discord.User{ID: id, Username: "fixture"}}
		api.members[id] = member
		return member
	}
	admission := func(user snowflake.ID) *model.GatekeepAdmission {
		t.Helper()
		record, err := store.Admission(guildID, user)
		require.NoError(t, err)
		require.NotNil(t, record)
		return record
	}
	require.NoError(t, store.DB.Create(&model.GuildSettings{
		GuildID: guildID, ModeratorChannel: moderatorChannel,
		GatekeepEnabled: true, GatekeepAddPendingRoleOnJoin: true, GatekeepPendingRole: 11, GatekeepApprovedRole: 12,
		GatekeepApprovedMessage: "Manual welcome",
	}).Error)
	legacy := add(73 * 24 * time.Hour)
	require.NoError(t, service.Join(ctx, guild, legacy, nil))
	require.Equal(t, []snowflake.ID{11}, api.members[legacy.User.ID].RoleIDs)
	require.Equal(t, model.GatekeepManual, admission(legacy.User.ID).System)
	t.Log("Legacy configuration selected manual and assigned its pending role")

	config := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22, ApprovedMessage: "Conditional welcome {{User.Mention}}"}}
	policy := gatekeep.CompileRules([]model.GatekeepRule{
		{ID: uuid.NewString(), Name: "Too new", Enabled: true, Expression: `account_age < duration("720h")`},
		{ID: uuid.NewString(), Name: "Server tag check", Enabled: true, Expression: `server_tag != nil`},
	})
	require.Empty(t, policy.Issues())
	rules := policy.NormalizedRules()
	require.NoError(t, gatekeep.SaveConfiguration(store, guildID, model.GatekeepConditional, config, &rules))
	require.NoError(t, store.SaveMaster(guildID, true, model.GatekeepConditional, 1))
	passing := add(70 * 24 * time.Hour)
	review := add(10 * 24 * time.Hour)
	retrievalFailure := add(72 * 24 * time.Hour)
	api.unavailableUser = retrievalFailure.User.ID
	for _, member := range []discord.Member{passing, review, retrievalFailure} {
		require.NoError(t, service.Join(ctx, guild, member, nil))
	}
	require.Equal(t, []snowflake.ID{22}, api.members[passing.User.ID].RoleIDs)
	require.Equal(t, model.AdmissionApproved, admission(passing.User.ID).Status)
	require.Contains(t, api.messages[welcomeChannel][0].Content, "Approved automatically")
	require.Equal(t, []snowflake.ID{21}, api.members[review.User.ID].RoleIDs)
	require.Equal(t, "Too new", admission(review.User.ID).Reasons[0].RuleName)
	require.Equal(t, []snowflake.ID{21}, api.members[retrievalFailure.User.ID].RoleIDs)
	require.Contains(t, admission(retrievalFailure.User.ID).Reasons[0].Error, "server_tag")
	require.Len(t, api.messages[moderatorChannel], 2)
	t.Log("Conditional joins approved the passing member and recorded and notified on both match and retrieval error")

	require.NoError(t, store.SaveMaster(guildID, true, model.GatekeepManual, 0))
	config.Revision = 1
	config.PendingRole, config.ApprovedRole, config.ApprovedMessage = 31, 32, "New configuration"
	require.NoError(t, gatekeep.SaveConfiguration(store, guildID, model.GatekeepConditional, config, nil))
	require.NoError(t, service.Join(ctx, guild, review, nil))
	result, err := service.Approve(ctx, guild, review.User.ID, "", gatekeep.ApprovalActor{Moderator: discord.User{ID: 99, Username: "moderator"}})
	require.NoError(t, err)
	require.Equal(t, gatekeep.ApprovalRolesComplete, result.Roles.State)
	require.Equal(t, []snowflake.ID{22}, api.members[review.User.ID].RoleIDs)
	require.Contains(t, api.messages[welcomeChannel][1].Content, "Conditional welcome")
	require.Contains(t, api.messages[welcomeChannel][1].Content, "Approved by <@99>")
	t.Log("Switch-back and subsequent editing preserved the original conditional roles and welcome for moderator approval")

	candidate, eligible, err := makePruneCandidate(store, guildID, api.members[retrievalFailure.User.ID], now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.True(t, eligible)
	require.Equal(t, snowflake.ID(21), candidate.snapshot.PendingRole)
	id := uuid.New()
	_, err = preparePruneMembers(id, []pruneCandidate{candidate})
	require.NoError(t, err)
	candidate.snapshot.PruneID = id
	kicked, err := kickCandidate(ctx, api, store, candidate.snapshot)
	require.NoError(t, err)
	require.True(t, kicked)
	require.NotContains(t, api.members, retrievalFailure.User.ID)
	state, err := store.Admission(guildID, retrievalFailure.User.ID)
	require.NoError(t, err)
	require.Nil(t, state)
	t.Log("Prune confirmed against the originating conditional review and cleared the departed member's record")
}
