package listeners

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestConditionalGatekeepOnboarding(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "onboarding.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })

	const guildID = 10
	settings, err := model.GetGuildSettings(guildID)
	require.NoError(t, err)
	settings.ModeratorChannel = 43
	settings.NotifyOnWarnedUserJoin = true
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel", "NotifyOnWarnedUserJoin"))
	policy := model.ConditionalGatekeepSettings{
		Admission: model.GatekeepNotice{Channel: 41, Text: "Welcome!"},
		Pending:   model.GatekeepNotice{Channel: 42, UseV2: true, Components: `[{"type":10,"content":"Requires review"}]`},
		Rules: []model.GatekeepRule{
			{Name: "Onboarding role", Expression: `has_role("100")`, Enabled: true},
			{Name: "Infraction severity", Expression: `infraction_score() <= 1`, Enabled: true},
		},
		ShowFailedRules:           true,
		AlertOnPrivateRuleFailure: true,
	}
	require.NoError(t, model.SaveGatekeepConfiguration(guildID, map[string]any{
		"method": model.GatekeepConditional, "enabled": true, "pending_role": 20, "approved_role": 30,
	}, nil, &policy))

	for _, tc := range []struct {
		name            string
		userID          snowflake.ID
		screening       bool
		warned          bool
		leaves          bool
		missingJoinedAt bool
		millisecondJoin bool
		unavailable     bool
		alreadyApproved bool
		staleApproval   bool
		want            []string
	}{
		{name: "approval removed since completion update", userID: 87, staleApproval: true, want: []string{"add 20", "add 30", "remove 20", "message 41"}},
		{name: "with rules screening", userID: 80, screening: true, want: []string{"add 20", "add 30", "remove 20", "message 41"}},
		{name: "without rules screening, combines moderator alerts", userID: 81, warned: true, want: []string{"add 20", "message 42", "message 43"}},
		{name: "leave cancels waiting", userID: 82, leaves: true, want: []string{"add 20"}},
		{name: "completion without a cached join timestamp", userID: 83, missingJoinedAt: true, want: []string{"add 20", "add 30", "remove 20", "message 41"}},
		{name: "retry after a policy lookup error", userID: 84, unavailable: true, want: []string{"add 20", "add 30", "remove 20", "message 41"}},
		{name: "moderator approval supersedes a queued update", userID: 85, alreadyApproved: true, want: []string{"add 20"}},
		{name: "completion at millisecond precision includes the failed rule", userID: 86, millisecondJoin: true,
			want: []string{"add 20", "message 42"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.warned {
				_, err := model.CreateInfraction(guildID, tc.userID, 500, "test infraction", 2, false)
				require.NoError(t, err)
			}
			api := &gatekeepJoinREST{}
			joinedAt := new(time.Now().UTC().Truncate(time.Millisecond).Add(127 * time.Microsecond))
			event := &events.GenericGuildMember{
				GenericEvent: events.NewGenericEvent(&bot.Client{Rest: api, Caches: cache.New()}, 0, 0), GuildID: guildID,
				Member: discord.Member{
					User: discord.User{ID: tc.userID}, JoinedAt: joinedAt, Pending: tc.screening,
					Flags: discord.MemberFlagDidRejoin | discord.MemberFlagStartedOnboarding,
				},
			}
			OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: event})
			require.Equal(t, []string{"add 20"}, api.actions)
			update := &events.GuildMemberUpdate{GenericGuildMember: event}
			event.Member.RoleIDs = []snowflake.ID{20}
			OnGatekeepOnboardingUpdate(update)
			event.Member.Pending = false
			OnGatekeepOnboardingUpdate(update)
			require.Equal(t, []string{"add 20"}, api.actions)
			if !tc.leaves {
				// A repeated add with completed flags must not consume the wait.
				duplicate := *event
				duplicate.Member.Flags |= discord.MemberFlagCompletedOnboarding
				duplicate.Member.JoinedAt = new(joinedAt.Truncate(time.Millisecond))
				OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: &duplicate})
				require.Equal(t, []string{"add 20"}, api.actions)
			}
			if tc.leaves {
				OnGatekeepMemberLeave(&events.GuildMemberLeave{GuildID: guildID, User: event.Member.User})
			}

			event.Member.Flags |= discord.MemberFlagCompletedOnboarding
			event.Member.RoleIDs = []snowflake.ID{20, 100}
			// The current membership supplies identity and approval status. The rule uses the update's roles.
			api.member = &discord.Member{User: event.Member.User, JoinedAt: joinedAt, Flags: event.Member.Flags, RoleIDs: []snowflake.ID{20}}
			if tc.staleApproval {
				event.Member.RoleIDs = append(event.Member.RoleIDs, 30)
			}
			if tc.alreadyApproved {
				api.member.RoleIDs = []snowflake.ID{30}
			}
			event.Member.JoinedAt = new(joinedAt.Add(-time.Hour))
			OnGatekeepOnboardingUpdate(update)
			require.Equal(t, []string{"add 20"}, api.actions, "an update from an earlier membership must not claim the waiting join")

			event.Member.JoinedAt = joinedAt
			if tc.missingJoinedAt {
				event.Member.JoinedAt = nil
			}
			if tc.millisecondJoin {
				event.Member.JoinedAt = new(joinedAt.Truncate(time.Millisecond))
				api.member.JoinedAt = event.Member.JoinedAt
				event.Member.RoleIDs = []snowflake.ID{20}
			}
			if tc.unavailable {
				require.NoError(t, db.Migrator().DropTable(&model.ConditionalGatekeepSettings{}))
				OnGatekeepOnboardingUpdate(update)
				require.Equal(t, []string{"add 20"}, api.actions)
				require.NoError(t, db.AutoMigrate(&model.ConditionalGatekeepSettings{}))
				require.NoError(t, model.SaveGatekeepConfiguration(guildID, nil, nil, &policy))
			}
			OnGatekeepOnboardingUpdate(update)
			OnGatekeepOnboardingUpdate(update)
			require.Equal(t, tc.want, api.actions)
			if tc.millisecondJoin {
				require.Equal(t, []discord.LayoutComponent{
					discord.NewTextDisplay("Requires review"),
					discord.NewTextDisplay("-# Failed checks: Onboarding role"),
				}, api.messages[0].Components)
			}
			if tc.warned {
				require.Len(t, api.messages, 2)
				require.Equal(t, []discord.LayoutComponent{discord.NewTextDisplay("Requires review")}, api.messages[0].Components)
				require.Contains(t, api.messages[1].Content, "severity score 2.00")
				require.Contains(t, api.messages[1].Content, "Failed checks: Infraction severity")
				require.NotContains(t, api.messages[1].Content, "Onboarding role")
			}
		})
	}
}
