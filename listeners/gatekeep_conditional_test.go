package listeners

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

type gatekeepJoinREST struct {
	rest.Rest
	actions     []string
	messages    []discord.MessageCreate
	failAddRole snowflake.ID
	failCleanup bool
	failSend    bool
	member      *discord.Member
}

func (r *gatekeepJoinREST) AddMemberRole(_, _, role snowflake.ID, _ ...rest.RequestOpt) error {
	r.actions = append(r.actions, fmt.Sprintf("add %d", role))
	if r.failAddRole == role {
		return errors.New("role denied")
	}
	return nil
}

func (r *gatekeepJoinREST) RemoveMemberRole(_, _, role snowflake.ID, _ ...rest.RequestOpt) error {
	r.actions = append(r.actions, fmt.Sprintf("remove %d", role))
	if r.failCleanup {
		return errors.New("cleanup denied")
	}
	return nil
}

func (r *gatekeepJoinREST) CreateMessage(channel snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.actions = append(r.actions, fmt.Sprintf("message %d", channel))
	r.messages = append(r.messages, message)
	if r.failSend {
		return nil, errors.New("cannot send")
	}
	return &discord.Message{}, nil
}

func (r *gatekeepJoinREST) GetGuild(guildID snowflake.ID, _ bool, _ ...rest.RequestOpt) (*discord.RestGuild, error) {
	return &discord.RestGuild{Guild: discord.Guild{ID: guildID, OwnerID: 500, Name: "Test Guild"}}, nil
}

func (r *gatekeepJoinREST) GetMember(_, _ snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	if r.member == nil {
		return nil, errors.New("member not found")
	}
	return r.member, nil
}

func (r *gatekeepJoinREST) CreateDMChannel(owner snowflake.ID, _ ...rest.RequestOpt) (*discord.DMChannel, error) {
	r.actions = append(r.actions, fmt.Sprintf("DM %d", owner))
	var dm discord.DMChannel
	err := dm.UnmarshalJSON([]byte(`{"id":"600"}`))
	return &dm, err
}

func TestConditionalGatekeepJoinOutcomes(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "joins.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })

	const guildID = 10
	rule := model.GatekeepRule{Name: "Ordinary *rule*", Expression: `true`, Enabled: true}
	kickRule := model.GatekeepRule{Name: "Private kick rule", Expression: `false && !has_recorded_kick()`, Enabled: true}
	scoreRule := model.GatekeepRule{Name: "Infraction severity", Expression: `infraction_score() <= 1`, Enabled: true}
	_, err = model.CreateInfraction(guildID, 80, 500, "test infraction", 2, false)
	require.NoError(t, err)
	policy := model.ConditionalGatekeepSettings{
		Admission:       model.GatekeepNotice{Channel: 41, UseV2: true, Components: `[{"type":10,"content":"Welcome to {{Server.Name}}, {{User.Mention}}!"}]`},
		Pending:         model.GatekeepNotice{Channel: 42, Text: "Review {{User.Mention}}"},
		ShowFailedRules: true, AlertOnPrivateRuleFailure: true,
	}
	guildSettings, err := model.GetGuildSettings(guildID)
	require.NoError(t, err)
	for i, tc := range []struct {
		name             string
		disabled         bool
		rules            []model.GatekeepRule
		roles            []snowflake.ID
		flags            discord.MemberFlags
		api              gatekeepJoinREST
		moderatorChannel snowflake.ID
		noPendingNotice  bool
		noModeratorAlert bool
		warnedJoinAlert  bool
		wantFailedChecks bool
		pendingV2        bool
		hideAttribution  bool
		wantAdmission    []discord.LayoutComponent
		actions          []string
	}{
		{name: "automatic approval", rules: []model.GatekeepRule{rule}, roles: []snowflake.ID{20},
			actions: []string{"add 30", "remove 20", "message 41"}, wantAdmission: []discord.LayoutComponent{
				discord.NewTextDisplay("Welcome to Test Guild, <@80>!"),
				discord.NewTextDisplay("-# Approved automatically by Conditional Gatekeep"),
			}},
		{name: "automatic approval with attribution disabled", rules: []model.GatekeepRule{rule}, hideAttribution: true,
			actions: []string{"add 30", "message 41"}, wantAdmission: []discord.LayoutComponent{
				discord.NewTextDisplay("Welcome to Test Guild, <@80>!"),
			}},
		{name: "unfinished onboarding assigns pending before evaluating", rules: []model.GatekeepRule{rule},
			flags: discord.MemberFlagStartedOnboarding, actions: []string{"add 20"}},
		{name: "already completed onboarding evaluates at join", rules: []model.GatekeepRule{rule},
			flags: discord.MemberFlagStartedOnboarding | discord.MemberFlagCompletedOnboarding, actions: []string{"add 30", "message 41"}},
		{name: "failed approval falls back to review", rules: []model.GatekeepRule{rule}, api: gatekeepJoinREST{failAddRole: 30}, actions: []string{"add 30", "add 20", "message 42"}},
		{name: "cleanup failure leaves outcome for moderator retry", rules: []model.GatekeepRule{rule}, roles: []snowflake.ID{20},
			api: gatekeepJoinREST{failCleanup: true}, actions: []string{"add 30", "remove 20"}},
		{name: "already approved", rules: []model.GatekeepRule{kickRule}, roles: []snowflake.ID{30}},
		{name: "empty policy", actions: []string{"add 20", "message 42"}},
		{name: "moderator alert survives pending delivery failure", rules: []model.GatekeepRule{kickRule, scoreRule, {Name: rule.Name, Expression: "false", Enabled: true}},
			api: gatekeepJoinREST{failSend: true}, moderatorChannel: 43, actions: []string{"add 20", "message 42", "message 43"}},
		{name: "combine warning and review alert", rules: []model.GatekeepRule{scoreRule},
			warnedJoinAlert: true, wantFailedChecks: true, moderatorChannel: 43, actions: []string{"add 20", "message 42", "message 43"}},
		{name: "owner DM when moderator channel is unset", rules: []model.GatekeepRule{scoreRule},
			noPendingNotice: true, warnedJoinAlert: true, wantFailedChecks: true, actions: []string{"add 20", "DM 500", "message 600"}},
		{name: "moderator alert is optional", rules: []model.GatekeepRule{kickRule, scoreRule},
			noModeratorAlert: true, actions: []string{"add 20", "message 42"}},
		{name: "warned join alert stays independent of review alert", rules: []model.GatekeepRule{scoreRule},
			noModeratorAlert: true, warnedJoinAlert: true, moderatorChannel: 43, actions: []string{"add 20", "message 42", "message 43"}},
		{name: "warned join alert without Conditional Gatekeep", disabled: true,
			warnedJoinAlert: true, moderatorChannel: 43, actions: []string{"message 43"}},
		{name: "warned join alert when the pending role fails", rules: []model.GatekeepRule{scoreRule},
			warnedJoinAlert: true, moderatorChannel: 43, api: gatekeepJoinREST{failAddRole: 20}, actions: []string{"add 20", "message 43"}},
		{name: "V2 review annotation", rules: []model.GatekeepRule{scoreRule, {Name: "Example", Expression: "false", Enabled: true}},
			pendingV2: true, moderatorChannel: 43, actions: []string{"add 20", "message 42", "message 43"}},
		{name: "disabled", disabled: true, rules: []model.GatekeepRule{rule}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guildSettings.ModeratorChannel = tc.moderatorChannel
			guildSettings.NotifyOnWarnedUserJoin = tc.warnedJoinAlert
			require.NoError(t, model.UpdateGuildSettingsColumns(guildSettings, "ModeratorChannel", "NotifyOnWarnedUserJoin"))
			configured := policy
			configured.Rules = tc.rules
			configured.AlertOnPrivateRuleFailure = !tc.noModeratorAlert
			if tc.noPendingNotice {
				configured.Pending = model.GatekeepNotice{Channel: 42, UseV2: true, Components: " [ ] "}
			}
			if tc.pendingV2 {
				configured.Pending = model.GatekeepNotice{Channel: 42, UseV2: true,
					Components: `[{"type":10,"content":"{{User.Mention}}, your join request for {{Server.Name}} is awaiting review."}]`}
			}
			require.NoError(t, model.SaveGatekeepConfiguration(guildID, map[string]any{
				"method": model.GatekeepConditional, "enabled": !tc.disabled, "pending_role": 20, "approved_role": 30,
				"hide_approval_attribution": tc.hideAttribution,
			}, nil, &configured))
			caches := cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagEmojis))
			caches.AddGuild(discord.Guild{ID: guildID, OwnerID: 500, Name: "Test Guild"})
			client := &bot.Client{Caches: caches, Rest: &tc.api}
			OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{
				GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: guildID,
				Member: discord.Member{User: discord.User{ID: 80}, RoleIDs: tc.roles, Flags: tc.flags, JoinedAt: new(time.Now().Add(time.Duration(i+1) * time.Second))},
			}})
			require.Equal(t, tc.actions, tc.api.actions)
			for _, message := range tc.api.messages {
				require.Equal(t, []snowflake.ID{80}, message.AllowedMentions.Users)
			}
			if tc.warnedJoinAlert {
				alert := tc.api.messages[len(tc.api.messages)-1].Content
				require.Contains(t, alert, "severity score 2.00")
				require.Equal(t, 1, strings.Count(alert, "<@80>"))
				if tc.wantFailedChecks {
					require.Contains(t, alert, "entered manual review")
					require.Contains(t, alert, "Failed checks: "+scoreRule.Name)
				} else {
					require.NotContains(t, alert, "Failed checks")
				}
			}
			if tc.name == "moderator alert survives pending delivery failure" {
				require.Contains(t, tc.api.messages[0].Content, `Ordinary \*rule\*`)
				require.NotContains(t, tc.api.messages[0].Content, kickRule.Name)
				require.Contains(t, tc.api.messages[1].Content, kickRule.Name)
				require.NotContains(t, tc.api.messages[0].Content, scoreRule.Name)
				require.Contains(t, tc.api.messages[1].Content, scoreRule.Name)
			}
			if tc.pendingV2 {
				require.Contains(t, tc.api.messages[1].Content, scoreRule.Name)
				require.Equal(t, []discord.LayoutComponent{
					discord.NewTextDisplay("<@80>, your join request for Test Guild is awaiting review."),
					discord.NewTextDisplay("-# Failed checks: Example"),
				}, tc.api.messages[0].Components)
			}
			if tc.noPendingNotice {
				require.Contains(t, tc.api.messages[0].Content, scoreRule.Name)
			}
			if tc.noModeratorAlert {
				require.NotContains(t, tc.api.messages[0].Content, kickRule.Name)
				require.NotContains(t, tc.api.messages[0].Content, scoreRule.Name)
			}
			if tc.wantAdmission != nil {
				require.True(t, tc.api.messages[0].Flags.Has(discord.MessageFlagIsComponentsV2))
				require.Equal(t, tc.wantAdmission, tc.api.messages[0].Components)
			}
		})
	}
}

func TestJoinWithUnreadableConditionalRules(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "invalid.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })
	require.NoError(t, db.Exec("INSERT INTO conditional_gatekeep_settings (guild_id, rules) VALUES (10, 'invalid')").Error)
	for i, method := range []model.GatekeepMethod{model.GatekeepManual, model.GatekeepConditional} {
		require.NoError(t, model.UpdateGatekeepSettings(10, map[string]any{"method": method, "enabled": true, "pending_role": 20, "approved_role": 30}, map[string]any{"add_pending_role_on_join": true}))
		api := &gatekeepJoinREST{}
		event := &events.GenericGuildMember{GenericEvent: events.NewGenericEvent(&bot.Client{Rest: api, Caches: cache.New()}, 0, 0), GuildID: 10,
			Member: discord.Member{User: discord.User{ID: snowflake.ID(90 + i)}, JoinedAt: new(time.Now().Add(time.Second))}}
		OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: event})
		require.Equal(t, []string{"add 20"}, api.actions, method)
	}
}

func TestGatekeepReplayAfterMethodSwitch(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "replay.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })
	api := &gatekeepJoinREST{}
	joined := time.Now().UTC().Add(-24 * time.Hour)
	event := &events.GenericGuildMember{GenericEvent: events.NewGenericEvent(&bot.Client{Rest: api, Caches: cache.New()}, 0, 0), GuildID: 10,
		Member: discord.Member{User: discord.User{ID: 80}, JoinedAt: &joined}}
	join := func() { OnModerationUserJoin(&events.GuildMemberJoin{GenericGuildMember: event}) }
	require.NoError(t, model.UpdateGatekeepSettings(10, map[string]any{"method": model.GatekeepManual, "enabled": true, "pending_role": 20, "approved_role": 30}, map[string]any{"add_pending_role_on_join": true}))
	join()
	require.Equal(t, []string{"add 20"}, api.actions)
	event.Member.RoleIDs = []snowflake.ID{20}
	policy := model.ConditionalGatekeepSettings{Rules: []model.GatekeepRule{{Name: "Pass", Enabled: true, Expression: "true"}}}
	require.NoError(t, model.SaveGatekeepConfiguration(10, map[string]any{"method": model.GatekeepConditional}, nil, &policy))
	join()
	event.Member.User.ID = 81 // Membership predates the bot. No record exists.
	join()
	require.Equal(t, []string{"add 20"}, api.actions)
	event.Member.User.ID = 80
	event.Member.RoleIDs = nil
	later := time.Now().UTC().Add(time.Hour)
	event.Member.JoinedAt = &later
	join()
	event.Member.JoinedAt = new(later.Truncate(time.Millisecond))
	join()
	event.Member.JoinedAt = &joined
	join()
	require.Equal(t, []string{"add 20", "add 30"}, api.actions)
}
