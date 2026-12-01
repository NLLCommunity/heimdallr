package gatekeep

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

func TestPendingMessageFollowsThePendingRoleAndDoesNotRepeat(t *testing.T) {
	ctx := context.Background()
	store := approvalTestStore(t)
	guild := discord.Guild{ID: 42, Name: "Test Guild"}
	joined := time.Date(2026, 11, 30, 20, 51, 28, 527143000, time.UTC)
	member := discord.Member{User: discord.User{ID: 12}, JoinedAt: &joined}
	config := model.GatekeepConfig{
		GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102},
		GatekeepPendingNotice: model.GatekeepPendingNotice{PendingMessageChannel: 77, PendingMessage: "Hi {{User.Mention}}. Your membership in {{Server.Name}} is pending."},
	}
	rules := []model.GatekeepRule{{ID: "review", Enabled: true, Name: "Review", Expression: "true"}}
	require.NoError(t, store.SaveConfig(guild.ID, model.GatekeepConditional, config, &rules))
	require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepConditional, 1))
	require.NoError(t, store.DB.Model(&model.GuildSettings{GuildID: guild.ID}).Update("moderator_channel", 99).Error)

	effects := &effectRecorder{}
	service := Service{Store: store, Discord: effects, Members: pendingMemberReader(&member, effects)}
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:101", "message", "message"}, effects.calls)
	require.Equal(t, snowflake.ID(77), effects.channel)
	require.Equal(t, "Hi <@12>. Your membership in Test Guild is pending.", effects.message.Content)
	require.Equal(t, []snowflake.ID{12}, effects.message.AllowedMentions.Users)
	require.Empty(t, effects.message.AllowedMentions.Parse)

	restarted := Service{Store: store, Discord: effects, Members: pendingMemberReader(&member, effects)}
	require.NoError(t, restarted.Join(ctx, guild, member, nil))
	require.Len(t, effects.calls, 3)

	member.User.ID = 13
	effects.addErr = errors.New("could not apply role")
	require.ErrorIs(t, service.Join(ctx, guild, member, nil), effects.addErr)
	require.Equal(t, []string{"add:101", "message", "message", "add:101", "message"}, effects.calls)

	member.User.ID = 14
	effects.addErr = nil
	service.Members = memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		current := member
		current.JoinedAt = new(member.JoinedAt.Truncate(time.Millisecond).Add(time.Millisecond))
		current.RoleIDs = []snowflake.ID{101}
		return &current, nil
	})
	require.NoError(t, service.Join(ctx, guild, member, nil))
	require.Equal(t, []string{"add:101", "message", "message", "add:101", "message", "add:101", "message"}, effects.calls)
}

type reviewMessageRecorder struct {
	effectRecorder
	messages map[snowflake.ID]discord.MessageCreate
}

func (r *reviewMessageRecorder) Send(ctx context.Context, channel snowflake.ID, message discord.MessageCreate) error {
	r.messages[channel] = message
	return r.effectRecorder.Send(ctx, channel, message)
}

func TestPendingMessageOnlyForConditionalGatekeepReviews(t *testing.T) {
	for _, flow := range []string{"conditional", "votekick"} {
		t.Run(flow, func(t *testing.T) {
			ctx := context.Background()
			store := approvalTestStore(t)
			guild := discord.Guild{ID: 42, Name: "Test Guild"}
			now := time.Date(2026, 11, 30, 20, 51, 28, 527143000, time.UTC)
			member := discord.Member{User: discord.User{ID: 12}, JoinedAt: &now}
			config := model.GatekeepConfiguration{PendingRole: 101, ApprovedRole: 102}
			rules := []model.GatekeepRule{{ID: "rule", Enabled: true, Name: "Private rule reason", Expression: "true"}}
			require.NoError(t, store.SaveConfig(guild.ID, model.GatekeepConditional, model.GatekeepConfig{
				GatekeepConfiguration: config,
				GatekeepPendingNotice: model.GatekeepPendingNotice{PendingMessageChannel: 77, PendingMessage: "You're pending review, {{User.Mention}}."},
			}, &rules))
			require.NoError(t, store.SaveMaster(guild.ID, true, model.GatekeepConditional, 1))
			require.NoError(t, store.DB.Model(&model.GuildSettings{GuildID: guild.ID}).Update("moderator_channel", 99).Error)
			if flow == "votekick" {
				require.NoError(t, model.VotekickStore(store).PrepareRejoin(ctx, model.VotekickRejoinHold{
					GuildID: guild.ID, UserID: member.User.ID, VoteID: 17, KickedJoinedAt: now.Add(-time.Hour),
					System: model.GatekeepConditional, GatekeepConfiguration: config,
				}))
			}
			effects := &reviewMessageRecorder{messages: map[snowflake.ID]discord.MessageCreate{}}
			service := Service{Store: store, Discord: effects, Members: pendingMemberReader(&member, &effects.effectRecorder)}
			require.NoError(t, service.Join(ctx, guild, member, nil))
			require.Contains(t, effects.messages[99].Content, "review required")
			record, err := store.Admission(guild.ID, member.User.ID)
			require.NoError(t, err)
			require.Equal(t, model.NotificationSent, record.ReviewMessage)
			if flow == "conditional" {
				require.Equal(t, []string{"add:101", "message", "message"}, effects.calls)
				require.Equal(t, "You're pending review, <@12>.", effects.messages[77].Content)
				require.Equal(t, model.NotificationSent, record.PendingMemberMessage)
			} else {
				require.Equal(t, []string{"add:101", "message"}, effects.calls)
				require.NotContains(t, effects.messages, snowflake.ID(77))
				require.Empty(t, record.PendingMemberMessage)
			}
		})
	}
}

func pendingMemberReader(member *discord.Member, effects *effectRecorder) MemberReader {
	return memberLookupFunc(func(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error) {
		reader := *member
		reader.JoinedAt = new(member.JoinedAt.Truncate(time.Millisecond))
		if effects.addErr == nil && slices.Contains(effects.calls, "add:101") {
			reader.RoleIDs = []snowflake.ID{101}
		}
		return &reader, nil
	})
}

func TestPendingMessageRejectsTemplatePartials(t *testing.T) {
	_, err := RenderPendingMessage("Hello {{> shared-greeting}}", utils.MessageTemplateData{})
	require.ErrorContains(t, err, "partials are unavailable")
}
