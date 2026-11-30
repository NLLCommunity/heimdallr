package gatekeep

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestJoinDispatch(t *testing.T) {
	ctx := context.Background()
	store := approvalTestStore(t)
	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects}
	guild := discord.Guild{ID: 42}
	joined := time.Now().UTC()
	member := discord.Member{User: discord.User{ID: 23}, JoinedAt: &joined}
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102}}
	require.NoError(t, store.SaveConfig(42, model.GatekeepManual, manual, nil))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Empty(t, effects.calls)
	require.NoError(t, store.SaveMaster(42, true, model.GatekeepManual, 0))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Empty(t, effects.calls)
	manual.AddPendingOnJoin = true
	manual.Revision++
	require.NoError(t, store.SaveConfig(42, model.GatekeepManual, manual, nil))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:101"}, effects.calls)

	require.NoError(t, store.DB.Model(&model.GuildSettings{GuildID: 42}).Update("gatekeep_system", "future").Error)
	member.User.ID++
	require.ErrorContains(t, service.Join(ctx, guild, member, nil), "unknown Gatekeep system")
	require.Equal(t, []string{"add:101"}, effects.calls)
}

func TestConditionalJoin(t *testing.T) {
	ctx := context.Background()
	store := approvalTestStore(t)
	effects := &effectRecorder{}
	now := time.Date(2026, 11, 25, 1, 2, 3, 0, time.UTC)
	service := Service{Store: store, Discord: effects, Snapshots: SnapshotBuilder{Now: func() time.Time { return now }}}
	guild := discord.Guild{ID: 72141}
	config := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 201, ApprovedRole: 202}}
	rules := []model.GatekeepRule{{ID: uuid.NewString(), Name: "New account", Enabled: true, Expression: `account_age < duration("720h")`}}
	require.NoError(t, SaveConfiguration(store, guild.ID, model.GatekeepConditional, config, &rules))
	require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepConditional, 1))
	old := discord.Member{User: discord.User{ID: snowflake.New(now.Add(-721 * time.Hour))}, JoinedAt: &now}
	fresh := discord.Member{User: discord.User{ID: snowflake.New(now.Add(-719 * time.Hour))}, JoinedAt: &now}
	require.NoError(t, service.Join(ctx, guild, old, nil))
	require.ErrorIs(t, service.Join(ctx, guild, fresh, nil), ErrReviewChannel)
	require.NoError(t, service.Join(ctx, guild, old, nil))
	require.NoError(t, service.Join(ctx, guild, fresh, nil))
	require.Equal(t, []string{"add:202", "add:201"}, effects.calls)
	record, err := store.Admission(guild.ID, old.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionApproved, record.Status)
	record, err = store.Admission(guild.ID, fresh.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionReview, record.Status)
	require.Equal(t, model.GatekeepConditional, record.System)
	require.Equal(t, config.GatekeepConfiguration, record.GatekeepConfiguration)
	require.Equal(t, "New account", record.Reasons[0].RuleName)
}

func TestConditionalReviewNotification(t *testing.T) {
	store := approvalTestStore(t)
	effects := &effectRecorder{}
	ctx := context.Background()
	guild := discord.Guild{ID: 71142}
	now := time.Now().UTC()
	member := discord.Member{User: discord.User{ID: 23}, JoinedAt: &now}
	service := Service{Store: store, Discord: effects}
	rules := []model.GatekeepRule{
		{ID: uuid.NewString(), Enabled: true, Name: "One @everyone", Expression: "true"},
		{ID: uuid.NewString(), Enabled: true, Name: "Missing server tag", Expression: "server_tag != nil"},
		{ID: uuid.NewString(), Enabled: true, Name: "Two *match*", Expression: "true"},
	}
	config := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12}}
	require.NoError(t, SaveConfiguration(store, guild.ID, model.GatekeepConditional, config, &rules))
	require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepConditional, 1))
	require.ErrorIs(t, service.Join(ctx, guild, member, nil), ErrReviewChannel)
	record, err := store.Admission(guild.ID, member.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.NotificationSkipped, record.ReviewMessage)
	require.Len(t, record.Reasons, 3)

	settings := model.GuildSettings{GuildID: guild.ID}
	require.NoError(t, store.DB.Model(&settings).Update("moderator_channel", 99).Error)
	member.User.ID++
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:11", "add:11", "message"}, effects.calls)
	require.Equal(t, snowflake.ID(99), effects.channel)
	require.Empty(t, effects.message.AllowedMentions.Parse)
	require.Empty(t, effects.message.AllowedMentions.Users)
	require.Contains(t, effects.message.Content, "/approve")
	require.Contains(t, effects.message.Content, "One @\u200beveryone")
	require.Contains(t, effects.message.Content, `Missing server tag: unavailable inputs: server\_tag`)
	require.Contains(t, effects.message.Content, `Two \*match\*`)
	require.Less(t, strings.Index(effects.message.Content, "One"), strings.Index(effects.message.Content, "Missing server tag"))
	require.Less(t, strings.Index(effects.message.Content, "Missing server tag"), strings.Index(effects.message.Content, "Two"))

	member.User.ID++
	effects.sendErr = errors.New("send failed")
	require.ErrorIs(t, service.Join(ctx, guild, member, nil), effects.sendErr)
	record, err = store.Admission(guild.ID, member.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionReview, record.Status)
	require.Equal(t, model.NotificationFailed, record.ReviewMessage)
}

func TestDepartureAndRejoinUseCurrentSystem(t *testing.T) {
	store := approvalTestStore(t)
	ctx := context.Background()
	guild := discord.Guild{ID: 70313}
	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects}
	now := time.Now().UTC()
	member := discord.Member{User: discord.User{ID: 23}, JoinedAt: &now}
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102}, AddPendingOnJoin: true}
	conditional := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 201, ApprovedRole: 202}}
	rules := []model.GatekeepRule{{ID: uuid.NewString(), Enabled: true, Name: "Review", Expression: "true"}}
	require.NoError(t, SaveConfiguration(store, guild.ID, model.GatekeepConditional, conditional, &rules))
	require.NoError(t, store.SaveConfig(guild.ID, model.GatekeepManual, manual, nil))
	require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepConditional, 1))
	require.ErrorIs(t, service.Join(ctx, guild, member, nil), ErrReviewChannel)

	conditional.Revision = 1
	rules[0].Expression = "false"
	require.NoError(t, SaveConfiguration(store, guild.ID, model.GatekeepConditional, conditional, &rules))
	service = Service{Store: store, Discord: effects}
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:201"}, effects.calls)
	require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepManual, 0))
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:201"}, effects.calls)

	require.NoError(t, service.Departure(ctx, guild.ID, member.User.ID, now))
	record, err := store.Admission(guild.ID, member.User.ID)
	require.NoError(t, err)
	require.Nil(t, record)
	old := member
	newJoin := now.Add(time.Minute)
	member.JoinedAt = &newJoin
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.NoError(t, service.Departure(ctx, guild.ID, member.User.ID, now))
	require.NoError(t, service.Join(ctx, guild, old, nil))
	record, err = store.Admission(guild.ID, member.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.GatekeepManual, record.System)
	require.Equal(t, newJoin, record.JoinedAt)
	require.Equal(t, []string{"add:201", "add:101"}, effects.calls)
}

func TestVotekickReturnRequiresApprovalAcrossDepartures(t *testing.T) {
	ctx := context.Background()
	store := approvalTestStore(t)
	guild := discord.Guild{ID: 42}
	user := discord.User{ID: 23}
	joined := time.Now().UTC().Add(-time.Hour)
	returned := joined.Add(time.Minute)
	member := discord.Member{User: user, JoinedAt: &returned, RoleIDs: []snowflake.ID{102}}
	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects, Members: memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		return &member, nil
	})}
	require.NoError(t, store.DB.Create(&model.GuildSettings{GuildID: 42, ModeratorChannel: 99}).Error)
	votes := model.VotekickStore{DB: store.DB}
	require.NoError(t, votes.PrepareRejoin(ctx, model.VotekickRejoinHold{
		GuildID: guild.ID, UserID: user.ID, VoteID: 8, KickedJoinedAt: joined, System: model.GatekeepManual,
		GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102},
	}))

	stale := member
	stale.JoinedAt = &joined
	require.NoError(t, service.Join(ctx, guild, stale, nil))
	require.Empty(t, effects.calls)
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:101", "remove:102", "message"}, effects.calls)
	require.Contains(t, effects.message.Content, "votekick")
	member.RoleIDs = []snowflake.ID{101}
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Len(t, effects.calls, 3)
	record, err := store.Admission(guild.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionReview, record.Status)
	require.Equal(t, uint64(8), record.VotekickVoteID)
	require.NoError(t, service.Departure(ctx, guild.ID, user.ID, returned))

	secondJoin := returned.Add(time.Minute)
	member.JoinedAt = &secondJoin
	member.RoleIDs = nil
	require.NoError(t, service.RecheckVotekickRejoin(ctx, guild.ID, user.ID))
	require.Equal(t, []string{"add:101", "message"}, effects.calls[3:])
	member.RoleIDs = []snowflake.ID{101}
	approval, err := service.Approve(ctx, guild, user.ID, "", ApprovalActor{Moderator: discord.User{ID: 55}})
	require.NoError(t, err)
	require.Equal(t, ApprovalRolesComplete, approval.Roles.State)
	hold, err := store.VotekickRejoin(guild.ID, user.ID)
	require.NoError(t, err)
	require.Nil(t, hold)
	require.NoError(t, service.Departure(ctx, guild.ID, user.ID, secondJoin))
	member.JoinedAt = new(secondJoin.Add(time.Minute))
	member.RoleIDs = nil
	before := len(effects.calls)
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Len(t, effects.calls, before)
}

func TestVotekickRejoinRetriesRoleFailureAndKeepsHoldOnApprovalRace(t *testing.T) {
	ctx := context.Background()
	store := approvalTestStore(t)
	guild := discord.Guild{ID: 42}
	user := discord.User{ID: 23}
	joined := time.Now().UTC().Add(-time.Hour)
	returned := joined.Add(time.Minute)
	member := discord.Member{User: user, JoinedAt: &returned}
	effects := &effectRecorder{addErr: errors.New("Discord unavailable")}
	service := Service{Store: store, Discord: effects, Members: memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		return &member, nil
	})}
	require.NoError(t, store.DB.Create(&model.GuildSettings{GuildID: guild.ID, ModeratorChannel: 99}).Error)
	votes := model.VotekickStore{DB: store.DB}
	require.NoError(t, votes.PrepareRejoin(ctx, model.VotekickRejoinHold{
		GuildID: guild.ID, UserID: user.ID, VoteID: 8, KickedJoinedAt: joined, System: model.GatekeepManual,
		GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102},
	}))
	require.ErrorIs(t, service.Join(ctx, guild, member, nil), effects.addErr)
	retries, err := store.DueVotekickRejoins(ctx, time.Now().Add(2*time.Minute))
	require.NoError(t, err)
	require.Len(t, retries, 1)

	effects.addErr = nil
	require.NoError(t, service.RecheckVotekickRejoin(ctx, guild.ID, user.ID))
	retries, err = store.DueVotekickRejoins(ctx, time.Now().Add(2*time.Minute))
	require.NoError(t, err)
	require.Empty(t, retries)

	member.RoleIDs = []snowflake.ID{101}
	effects.afterRemove = func() {
		member.JoinedAt = new(returned.Add(time.Minute))
		member.RoleIDs = []snowflake.ID{102}
	}
	_, err = service.Approve(ctx, guild, user.ID, "", ApprovalActor{Moderator: discord.User{ID: 55}})
	require.ErrorIs(t, err, model.ErrGatekeepAdmissionChanged)
	hold, err := store.VotekickRejoin(guild.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, uint64(8), hold.VoteID)
	require.NoError(t, service.RecheckVotekickRejoin(ctx, guild.ID, user.ID))
	record, err := store.Admission(guild.ID, user.ID)
	require.NoError(t, err)
	require.True(t, record.JoinedAt.Equal(*member.JoinedAt))
	require.Equal(t, model.AdmissionReview, record.Status)
}
