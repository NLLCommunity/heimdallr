package gatekeep

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

type effectRecorder struct {
	calls                      []string
	channel                    snowflake.ID
	message                    discord.MessageCreate
	addErr, removeErr, sendErr error
	afterRemove                func()
}

func (d *effectRecorder) AddRole(_ context.Context, _, _, role snowflake.ID, _ string) error {
	d.calls = append(d.calls, "add:"+role.String())
	return d.addErr
}

func (d *effectRecorder) RemoveRole(_ context.Context, _, _, role snowflake.ID, _ string) error {
	d.calls = append(d.calls, "remove:"+role.String())
	if d.removeErr == nil && d.afterRemove != nil {
		d.afterRemove()
	}
	return d.removeErr
}

func (d *effectRecorder) Send(_ context.Context, channel snowflake.ID, message discord.MessageCreate) error {
	d.calls = append(d.calls, "message")
	d.channel, d.message = channel, message
	return d.sendErr
}

func (d *effectRecorder) EmojiMap(snowflake.ID) map[string]discord.Emoji { return nil }

func TestApprovalEffects(t *testing.T) {
	for _, v2 := range []bool{false, true} {
		ctx := context.Background()
		effects := &effectRecorder{}
		operations := ApprovalOperations{Discord: effects}
		channel := snowflake.ID(99)
		guild := discord.Guild{ID: 42, SystemChannelID: &channel}
		member := discord.Member{User: discord.User{ID: 23, Username: "Member", Discriminator: "0"}, RoleIDs: []snowflake.ID{101}}
		configuration := model.GatekeepConfiguration{
			PendingRole: 101, ApprovedRole: 102, ApprovedMessage: "Welcome {{User.Mention}} @everyone",
			ApprovedMessageV2: v2, ApprovedMessageV2JSON: `[{"type":10,"content":"Welcome {{User.Mention}} @everyone"}]`,
		}
		actor := ApprovalActor{Moderator: discord.User{ID: 12, Username: "Moderator"}}
		require.NoError(t, operations.ApplyRoles(ctx, guild.ID, member, configuration, actor).Err)
		require.NoError(t, operations.SendWelcome(ctx, guild, member, model.GuildSettings{}, configuration, actor).Err)
		require.Equal(t, []string{"add:102", "remove:101", "message"}, effects.calls)
		require.Equal(t, channel, effects.channel)
		require.Equal(t, []snowflake.ID{23}, effects.message.AllowedMentions.Users)
		require.Empty(t, effects.message.AllowedMentions.Parse)
		if v2 {
			require.True(t, effects.message.Flags.Has(discord.MessageFlagIsComponentsV2))
			require.Len(t, effects.message.Components, 2)
		} else {
			require.Contains(t, effects.message.Content, "Welcome <@23>")
			require.Contains(t, effects.message.Content, "Approved by <@12>")
		}
	}
}

func TestApprovalPartialOutcomes(t *testing.T) {
	ctx := context.Background()
	member := discord.Member{User: discord.User{ID: 42}, RoleIDs: []snowflake.ID{43}}
	config := model.GatekeepConfiguration{PendingRole: 43, ApprovedRole: 44, ApprovedMessage: "Welcome"}
	actor := ApprovalActor{Automatic: true}
	guild := discord.Guild{ID: 41}
	discordErr := errors.New("permission denied")
	effects := &effectRecorder{addErr: discordErr}
	operations := ApprovalOperations{Discord: effects}
	roleResult := operations.ApplyRoles(ctx, guild.ID, member, config, actor)
	require.ErrorIs(t, roleResult.Err, discordErr)
	require.Equal(t, ApprovalRoleFailed, roleResult.State)
	require.Equal(t, []string{"add:44"}, effects.calls)

	effects.calls, effects.addErr, effects.removeErr = nil, nil, discordErr
	roleResult = operations.ApplyRoles(ctx, guild.ID, member, config, actor)
	require.ErrorIs(t, roleResult.Err, discordErr)
	require.Equal(t, ApprovalPendingRemovalFailed, roleResult.State)
	require.Equal(t, []string{"add:44", "remove:43"}, effects.calls)

	effects.calls, effects.removeErr, effects.sendErr = nil, nil, discordErr
	roleResult = operations.ApplyRoles(ctx, guild.ID, member, config, actor)
	require.Equal(t, ApprovalRolesComplete, roleResult.State)
	welcome := operations.SendWelcome(ctx, guild, member, model.GuildSettings{}, config, actor)
	require.Equal(t, model.NotificationSkipped, welcome.State)
	require.ErrorIs(t, welcome.Err, ErrWelcomeChannel)
	welcome = operations.SendWelcome(ctx, guild, member, model.GuildSettings{JoinLeaveChannel: 50}, config, actor)
	require.Equal(t, model.NotificationFailed, welcome.State)
	require.ErrorIs(t, welcome.Err, discordErr)
	require.Contains(t, effects.message.Content, "Approved automatically")
}

func TestApprovalCoordination(t *testing.T) {
	store := approvalTestStore(t)
	joined := time.Now().UTC().Add(-time.Hour)
	member := discord.Member{User: discord.User{ID: 23}, RoleIDs: []snowflake.ID{101}, JoinedAt: &joined}
	config := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102, ApprovedMessage: "Welcome"}}
	for _, guild := range []snowflake.ID{42, 43} {
		require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, config, nil))
		require.NoError(t, store.SaveMaster(guild, true, model.GatekeepManual, 0))
	}
	channel := snowflake.ID(51)
	effects := &effectRecorder{afterRemove: func() { member.RoleIDs = []snowflake.ID{102} }}
	service := Service{Store: store, Discord: effects, Members: memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		return &member, nil
	})}
	ctx := context.Background()
	guild := discord.Guild{ID: 42, SystemChannelID: &channel}
	var wg sync.WaitGroup
	outcomes := make(chan ApprovalResult, 2)
	errors := make(chan error, 2)
	for _, actor := range []ApprovalActor{{Automatic: true}, {Moderator: discord.User{ID: 11}}} {
		wg.Go(func() {
			result, err := service.Approve(ctx, guild, member.User.ID, "", actor)
			outcomes <- result
			errors <- err
		})
	}
	wg.Wait()
	require.NoError(t, <-errors)
	require.NoError(t, <-errors)
	require.NotEqual(t, (<-outcomes).AlreadyApproved, (<-outcomes).AlreadyApproved)
	require.Equal(t, []string{"add:102", "remove:101", "message"}, effects.calls)

	record := model.GatekeepAdmission{
		GuildID: 43, UserID: 23, JoinedAt: joined, System: model.GatekeepManual,
		Status: model.AdmissionApproving, GatekeepConfiguration: config.GatekeepConfiguration,
	}
	_, _, err := store.StartAdmission(record)
	require.NoError(t, err)
	guild.ID = 43
	member.RoleIDs = []snowflake.ID{101}
	result, err := service.Approve(ctx, guild, member.User.ID, "", ApprovalActor{Automatic: true})
	require.NoError(t, err)
	require.True(t, result.NeedsReview)
	require.Len(t, effects.calls, 3)
	persisted, err := store.Admission(43, 23)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionReview, persisted.Status)
	require.NotEmpty(t, persisted.OperationalError)
	result, err = service.Approve(ctx, guild, member.User.ID, "", ApprovalActor{Moderator: discord.User{ID: 11}})
	require.NoError(t, err)
	require.Equal(t, ApprovalRolesComplete, result.Roles.State)
	require.Len(t, effects.calls, 6)
	member.RoleIDs = []snowflake.ID{101}
	result, err = service.Approve(ctx, guild, member.User.ID, "", ApprovalActor{Moderator: discord.User{ID: 11}})
	require.NoError(t, err)
	require.Equal(t, ApprovalRolesComplete, result.Roles.State)
	require.Equal(t, []string{"add:102", "remove:101"}, effects.calls[6:])
}

func approvalTestStore(t *testing.T) model.GatekeepStore {
	t.Helper()
	previous := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "approval.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = previous; _ = sqlDB.Close() })
	return model.GatekeepStore{DB: db}
}

type memberLookupFunc func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error)

func (f memberLookupFunc) Member(ctx context.Context, guild, user snowflake.ID) (*discord.Member, error) {
	return f(ctx, guild, user)
}

func TestApproveResolvesOriginAndLegacyRoles(t *testing.T) {
	store := approvalTestStore(t)
	ctx := context.Background()
	guild := discord.Guild{ID: 42}
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102}}
	conditional := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 201, ApprovedRole: 202}}
	require.NoError(t, store.SaveConfig(42, model.GatekeepManual, manual, nil))
	require.NoError(t, store.SaveConfig(42, model.GatekeepConditional, conditional, nil))
	require.NoError(t, store.SaveMaster(42, true, model.GatekeepConditional, 1))
	joined := time.Now().UTC()
	member := discord.Member{User: discord.User{ID: 23}, JoinedAt: &joined, RoleIDs: []snowflake.ID{101}}
	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects, Members: memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		return &member, nil
	})}
	actor := ApprovalActor{Moderator: discord.User{ID: 99}}
	_, err := service.Approve(ctx, guild, member.User.ID, "", actor)
	require.NoError(t, err)
	require.Equal(t, []string{"add:102", "remove:101"}, effects.calls)

	member.User.ID = 24
	member.RoleIDs = []snowflake.ID{101, 201}
	_, err = service.Approve(ctx, guild, member.User.ID, "", actor)
	require.ErrorIs(t, err, ErrAmbiguousReview)
	require.Len(t, effects.calls, 2)
	_, err = service.Approve(ctx, guild, member.User.ID, model.GatekeepManual, actor)
	require.NoError(t, err)
	require.Equal(t, []string{"add:102", "remove:101"}, effects.calls[2:])

	member.User.ID = 25
	member.RoleIDs = []snowflake.ID{201}
	record := newAdmission(42, member, model.GatekeepConditional, conditional)
	record.Status = model.AdmissionReview
	record.Reasons = []model.GatekeepReason{{RuleName: "Matched review rule"}}
	_, _, err = store.StartAdmission(record)
	require.NoError(t, err)
	require.NoError(t, store.SaveMaster(42, true, model.GatekeepManual, 0))
	_, err = service.Approve(ctx, guild, member.User.ID, model.GatekeepManual, actor)
	require.ErrorIs(t, err, ErrConflictingSystem)
	result, err := service.Approve(ctx, guild, member.User.ID, "", actor)
	require.NoError(t, err)
	require.Equal(t, record.Reasons, result.ReviewReasons)
	require.Equal(t, []string{"add:202", "remove:201"}, effects.calls[4:])
}

func TestExplicitApprovalCannotUseAnUnconfiguredConditionalSystem(t *testing.T) {
	store := approvalTestStore(t)
	const guildID = 42
	guild := discord.Guild{ID: guildID}
	member := discord.Member{User: discord.User{ID: 23}}
	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects, Members: memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		return &member, nil
	})}
	require.NoError(t, store.SaveMaster(guildID, true, model.GatekeepManual, 0))
	_, err := service.Approve(context.Background(), guild, member.User.ID, model.GatekeepConditional, ApprovalActor{})
	require.ErrorIs(t, err, ErrConflictingSystem)
	record, err := store.Admission(guildID, member.User.ID)
	require.NoError(t, err)
	require.Nil(t, record)

	invalid := newAdmission(guildID, member, model.GatekeepConditional, model.GatekeepConfig{})
	invalid.Status = model.AdmissionReview
	_, _, err = store.StartAdmission(invalid)
	require.NoError(t, err)
	result, err := service.Approve(context.Background(), guild, member.User.ID, "", ApprovalActor{})
	require.NoError(t, err)
	require.Equal(t, ApprovalRoleFailed, result.Roles.State)
	require.Empty(t, effects.calls)
	record, err = store.Admission(guildID, member.User.ID)
	require.NoError(t, err)
	require.Equal(t, model.AdmissionReview, record.Status)
}
