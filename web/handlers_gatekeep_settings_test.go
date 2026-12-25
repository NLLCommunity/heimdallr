package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/NLLCommunity/heimdallr/interactions/admin"
	"github.com/NLLCommunity/heimdallr/model"
)

func TestDashboardGatekeepSettingsRoundTrip(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	page := gatekeepSettingsRequest(client, nil)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), `value="21" selected`)
	require.Contains(t, page.Body.String(), `value="22" selected`)
	require.Contains(t, page.Body.String(), "Legacy approval message")

	form := url.Values{
		"pending_role": {"23"}, "approved_role": {"22"}, "approved_message": {"Plain approval message"},
	}
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), `value="23" selected`)
	require.Contains(t, page.Body.String(), "Plain approval message")
	shared, manual, err := model.GetGatekeepConfiguration(10)
	require.NoError(t, err)
	require.False(t, shared.Enabled)
	require.EqualValues(t, 23, shared.PendingRole)
	require.Equal(t, "Plain approval message", manual.ApprovedMessage)

	form.Set("approved_message_v2", "true")
	form.Set("approved_message_v2_json", `[{ "type": 10, "content": "V2 approval message" }]`)
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), "V2 approval message")
	manual, err = model.GetManualGatekeepSettings(10)
	require.NoError(t, err)
	require.True(t, manual.ApprovedMessageV2)
	require.Equal(t, `[{"type":10,"content":"V2 approval message"}]`, manual.ApprovedMessageV2JSON)

	form.Set("pending_role", "21")
	form.Set("approved_message_v2_json", `invalid`)
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), `role="alert"`)
	shared, manual, err = model.GetGatekeepConfiguration(10)
	require.NoError(t, err)
	require.EqualValues(t, 23, shared.PendingRole)
	require.Equal(t, `[{"type":10,"content":"V2 approval message"}]`, manual.ApprovedMessageV2JSON)
}

func TestGatekeepAdminAndDashboardShareSettings(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	reset := gatekeepAdminCommand(t, client, "gatekeep", `[{"name":"reset","type":3,"value":"pending-role"}]`, admin.AdminGatekeepHandler)
	require.Contains(t, reset.Content, "pending role has been reset")
	page := gatekeepSettingsRequest(client, nil)
	require.NotContains(t, page.Body.String(), `value="21" selected`)
	require.Contains(t, page.Body.String(), `value="22" selected`)

	page = gatekeepSettingsRequest(client, url.Values{
		"pending_role": {"23"}, "approved_role": {"22"}, "approved_message": {"Dashboard approval message"},
		"add_pending_role_on_join": {"true"},
	})
	require.Contains(t, page.Body.String(), "Dashboard approval message")
	summary := gatekeepAdminCommand(t, client, "gatekeep", `[]`, admin.AdminGatekeepHandler)
	require.Contains(t, summary.Content, "<@&23>")
	require.Contains(t, summary.Content, "Give pending role on join (Manual only):** yes")
	message := gatekeepAdminCommand(t, client, "gatekeep-message", `[]`, admin.AdminGatekeepMessageHandler)
	require.NotEmpty(t, message.Embeds)
	require.Equal(t, "Dashboard approval message", message.Embeds[0].Description)

	reset = gatekeepAdminCommand(t, client, "gatekeep-message", `[{"name":"reset","type":3,"value":"reset"}]`, admin.AdminGatekeepMessageHandler)
	require.Contains(t, reset.Content, "Manual Gatekeep approval message has been reset")
	page = gatekeepSettingsRequest(client, nil)
	require.Contains(t, page.Body.String(), "Welcome to the server, {{User.Mention}}!")
	require.Contains(t, page.Body.String(), `value="23" selected`)
}

func TestGatekeepDashboardPersistsApprovalAttribution(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	const checkbox = `type="checkbox" name="show_approval_attribution" role="switch"`
	require.Contains(t, gatekeepSettingsRequest(client, nil).Body.String(), checkbox+` checked`)

	form := url.Values{
		"method": {"conditional"}, "enabled": {"true"}, "pending_role": {"21"}, "approved_role": {"22"},
		"conditional_rules": {`[]`}, "show_approval_attribution": {"false"},
	}
	require.Contains(t, gatekeepSettingsRequest(client, form).Body.String(), "data-save-success")
	require.Contains(t, gatekeepSettingsRequest(client, nil).Body.String(), checkbox+` value="true"`)

	form.Set("method", "manual")
	form.Del("show_approval_attribution")
	require.Contains(t, gatekeepSettingsRequest(client, form).Body.String(), "data-save-success")
	require.Contains(t, gatekeepSettingsRequest(client, nil).Body.String(), checkbox+` value="true"`)

	form.Set("show_approval_attribution", "true")
	require.Contains(t, gatekeepSettingsRequest(client, form).Body.String(), "data-save-success")
	require.Contains(t, gatekeepSettingsRequest(client, nil).Body.String(), checkbox+` checked`)
}

func TestGatekeepV2ReservesRoomForApprovalAttribution(t *testing.T) {
	layout := "[" + strings.Repeat(`{"type":10,"content":"Welcome"},`, 39) + `{"type":10,"content":"Welcome"}]`
	for _, tc := range []struct {
		method model.GatekeepMethod
		form   url.Values
	}{
		{model.GatekeepManual, url.Values{"approved_message_v2": {"true"}, "approved_message_v2_json": {layout}}},
		{model.GatekeepConditional, url.Values{
			"conditional_rules": {`[]`}, "admission_notice_channel": {"25"},
			"admission_notice_v2": {"true"}, "admission_notice_v2_json": {layout},
		}},
	} {
		t.Run(string(tc.method), func(t *testing.T) {
			client := setupGatekeepSettingsTest(t)
			tc.form.Set("method", string(tc.method))
			tc.form.Set("pending_role", "21")
			tc.form.Set("approved_role", "22")
			require.Contains(t, gatekeepSettingsRequest(client, tc.form).Body.String(), "V2 message exceeds 40 components")

			tc.form.Set("show_approval_attribution", "false")
			require.Contains(t, gatekeepSettingsRequest(client, tc.form).Body.String(), "data-save-success")
			shared, manual, conditional, err := model.GetGatekeepPolicies(10)
			require.NoError(t, err)
			require.True(t, shared.HideApprovalAttribution)
			if tc.method == model.GatekeepConditional {
				require.Equal(t, layout, conditional.Admission.Components)
			} else {
				require.Equal(t, layout, manual.ApprovedMessageV2JSON)
			}
		})
	}
}

func TestConditionalGatekeepDashboardSettings(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	form := url.Values{
		"method": {"conditional"}, "enabled": {"true"}, "pending_role": {"21"}, "approved_role": {"22"},
		"conditional_rules":      {`[{"name":"Returning members","expression":"member.did_rejoin && infraction_count() < 2","enabled":true}]`},
		"pending_notice_channel": {"25"}, "pending_notice": {"Awaiting moderator review."},
		"admission_notice_channel": {"25"}, "admission_notice_v2": {"true"}, "admission_notice_v2_json": {`[{"type":10,"content":"Welcome"}]`},
		"show_failed_rules": {"true"}, "alert_on_kick_rule_failure": {"true"},
	}
	page := gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), "data-save-success")
	require.Contains(t, page.Body.String(), "View Audit Log")
	require.Contains(t, page.Body.String(), "member.is_timed_out")
	require.Contains(t, page.Body.String(), "member.timeout_until")
	require.Contains(t, page.Body.String(), "last_timeout_at()")
	require.Contains(t, page.Body.String(), "Alert moderators about failed kick-history or infraction-score rules")
	require.Contains(t, page.Body.String(), "Use template placeholders in both notices")
	require.Contains(t, page.Body.String(), "a Text Display in Components V2")
	require.Contains(t, page.Body.String(), "{{User.Mention}}, your join request for {{Server.Name}} is awaiting review.")
	require.Contains(t, page.Body.String(), "Welcome to {{Server.Name}}, {{User.Mention}}!")
	shared, manual, saved, err := model.GetGatekeepPolicies(10)
	require.NoError(t, err)
	require.Equal(t, model.GatekeepConditional, shared.Method)
	require.Equal(t, "Legacy approval message", manual.ApprovedMessage)
	require.Len(t, saved.Rules, 1)
	require.True(t, saved.ShowFailedRules)
	require.True(t, saved.AlertOnPrivateRuleFailure)
	require.EqualValues(t, 25, saved.Admission.Channel)

	invalid := url.Values{}
	for key, value := range form {
		invalid[key] = value
	}
	invalid.Set("conditional_rules", `[{"name":"Unknown field","expression":"member.id == 42","enabled":false}]`)
	page = gatekeepSettingsRequest(client, invalid)
	require.Contains(t, page.Body.String(), "Unknown field")
	require.Contains(t, page.Body.String(), `role="alert"`)
	require.Regexp(t, `(?s)<h4>Member notices</h4>.*Changes not saved\.`, page.Body.String())
	invalid.Set("save_from", "rules")
	page = gatekeepSettingsRequest(client, invalid)
	require.Regexp(t, `(?s)id="gatekeep-rule-actions">.*Changes not saved\..*<h4>Member notices</h4>`, page.Body.String())
	invalid.Del("save_from")

	invalid.Set("conditional_rules", form.Get("conditional_rules"))
	for _, layout := range []string{
		`[{"type":10,"content":42}]`,
		`[{"type":17,"components":[{"type":99}]}]`,
		`[{"type":17,"components":[{"type":1,"components":[{"type":99}]}]}]`,
		`[{"type":9,"components":[{"type":10,"content":"Welcome"}],"accessory":{"type":99}}]`,
	} {
		invalid.Set("admission_notice_v2_json", layout)
		page = gatekeepSettingsRequest(client, invalid)
		require.True(t, strings.Contains(page.Body.String(), "invalid admission notice"), "accepted %s", layout)
		require.Contains(t, page.Body.String(), `role="alert"`)
		_, _, unchanged, err := model.GetGatekeepPolicies(10)
		require.NoError(t, err)
		require.Equal(t, saved, unchanged)
	}

	layoutFull := "[" + strings.Repeat(`{"type":10,"content":"Welcome"},`, 39) + `{"type":10,"content":"Welcome"}]`
	invalid.Set("admission_notice_v2_json", layoutFull)
	page = gatekeepSettingsRequest(client, invalid)
	require.Contains(t, page.Body.String(), "V2 message exceeds 40 components")

	form.Set("approved_role", "29")
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), "choose an approved role Heimdallr can assign")
	form.Set("approved_role", "22")
	cmd := gatekeepAdminCommand(t, client, "gatekeep", `[{"name":"reset","type":3,"value":"pending-role"}]`, admin.AdminGatekeepHandler)
	require.Contains(t, cmd.Content, "choose distinct pending and approved roles")
	after, _, policy, err := model.GetGatekeepPolicies(10)
	require.NoError(t, err)
	require.Equal(t, shared, after)
	require.Equal(t, saved, policy)

	form.Set("admission_notice_v2_json", " [ ] ")
	form.Set("alert_on_private_rule_failure", "false")
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), "data-save-success")
	_, _, policy, err = model.GetGatekeepPolicies(10)
	require.NoError(t, err)
	require.Equal(t, "[]", policy.Admission.Components)
	require.Equal(t, saved.Pending, policy.Pending)
	require.False(t, policy.AlertOnPrivateRuleFailure)

	form.Set("conditional_rules", `[{"name":"Require onboarding role","expression":"has_role(\"123456789012345678\")","enabled":true}]`)
	page = gatekeepSettingsRequest(client, form)
	require.Contains(t, page.Body.String(), "data-save-success")
	_, _, policy, err = model.GetGatekeepPolicies(10)
	require.NoError(t, err)
	require.Equal(t, []model.GatekeepRule{{Name: "Require onboarding role", Expression: `has_role("123456789012345678")`, Enabled: true}}, policy.Rules)
	page = gatekeepSettingsRequest(client, nil)
	require.Contains(t, page.Body.String(), "Require onboarding role")
	require.NotContains(t, page.Body.String(), "Returning members")

	page = gatekeepSettingsRequest(client, url.Values{
		"method": {"manual"}, "enabled": {"true"}, "pending_role": {"21"}, "approved_role": {"22"},
		"add_pending_role_on_join": {"true"}, "approved_message": {"Legacy approval message"},
	})
	require.Contains(t, page.Body.String(), "data-save-success")
	shared, manual, current, err := model.GetGatekeepPolicies(10)
	require.NoError(t, err)
	require.Equal(t, model.GatekeepManual, shared.Method)
	require.Equal(t, policy, current)
	require.Equal(t, "Legacy approval message", manual.ApprovedMessage)
}

func TestGatekeepAdminDefersConditionalRoleChanges(t *testing.T) {
	client := setupGatekeepSettingsTest(t)
	api := &gatekeepAdminREST{t: t}
	client.Rest = api
	require.NoError(t, model.SaveGatekeepConfiguration(10, map[string]any{"method": model.GatekeepConditional}, nil, nil))

	interaction, err := discord.UnmarshalInteraction([]byte(`{
		"id":"100","application_id":"110","type":2,"token":"test","guild_id":"10",
		"channel":{"id":"24","type":0},"member":{"user":{"id":"20","username":"admin"}},
		"data":{"id":"120","name":"admin","type":1,"options":[{"name":"gatekeep","type":1,
			"options":[{"name":"approved-role","type":8,"value":"23"}]}],
			"resolved":{"roles":{"23":{"id":"23","name":"New approved role"}}}}
	}`))
	require.NoError(t, err)
	event := &handler.CommandEvent{ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
		GenericEvent:                  events.NewGenericEvent(client, 0, 0),
		ApplicationCommandInteraction: interaction.(discord.ApplicationCommandInteraction),
		Respond: func(kind discord.InteractionResponseType, message discord.InteractionResponseData, _ ...rest.RequestOpt) error {
			require.Equal(t, discord.InteractionResponseTypeDeferredCreateMessage, kind)
			require.True(t, message.(discord.MessageCreate).Flags.Has(discord.MessageFlagEphemeral))
			api.deferred = true
			return nil
		},
	}, Ctx: context.Background()}
	require.NoError(t, admin.AdminGatekeepHandler(event))
	require.Contains(t, api.followup, "approved role set")
	shared, err := model.GetGatekeepSettings(10)
	require.NoError(t, err)
	require.EqualValues(t, 23, shared.ApprovedRole)
}

type gatekeepAdminREST struct {
	gatekeepSettingsREST
	t        *testing.T
	deferred bool
	followup string
}

func (r *gatekeepAdminREST) GetMember(guildID, botID snowflake.ID, opts ...rest.RequestOpt) (*discord.Member, error) {
	r.t.Helper()
	require.True(r.t, r.deferred)
	return r.gatekeepSettingsREST.GetMember(guildID, botID, opts...)
}

func (r *gatekeepAdminREST) CreateFollowupMessage(_ snowflake.ID, _ string, msg discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	r.followup = msg.Content
	return &discord.Message{}, nil
}

type gatekeepSettingsREST struct{ rest.Rest }

func (gatekeepSettingsREST) GetRoles(guildID snowflake.ID, _ ...rest.RequestOpt) ([]discord.Role, error) {
	return []discord.Role{
		{ID: guildID, Name: "@everyone"},
		{ID: 21, Position: 1}, {ID: 22, Position: 2}, {ID: 23, Position: 3},
		{ID: 29, Position: 8},
		{ID: 30, Position: 5, Managed: true, Permissions: discord.PermissionManageRoles},
	}, nil
}

func (gatekeepSettingsREST) GetMember(_ snowflake.ID, botID snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	return &discord.Member{User: discord.User{ID: botID}, RoleIDs: []snowflake.ID{30}}, nil
}

func setupGatekeepSettingsTest(t *testing.T) *bot.Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy-guild.db")
	legacy, err := gorm.Open(sqlite.Open(path))
	require.NoError(t, err)
	require.NoError(t, legacy.Exec(`CREATE TABLE guild_settings (
		guild_id INTEGER PRIMARY KEY, gatekeep_enabled NUMERIC, gatekeep_pending_role INTEGER,
		gatekeep_approved_role INTEGER, gatekeep_add_pending_role_on_join NUMERIC, gatekeep_approved_message TEXT
	)`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO guild_settings VALUES (10, 1, 21, 22, 1, 'Legacy approval message')`).Error)
	legacyConn, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, legacyConn.Close())

	original := model.DB
	db, err := model.InitDB(path)
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = original
		require.NoError(t, conn.Close())
	})
	caches := cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagRoles, cache.FlagChannels))
	caches.AddGuild(discord.Guild{ID: 10, Name: "Test Guild", OwnerID: 20})
	caches.AddRole(discord.Role{ID: 21, GuildID: 10, Name: "Pending"})
	caches.AddRole(discord.Role{ID: 22, GuildID: 10, Name: "Approved"})
	caches.AddRole(discord.Role{ID: 23, GuildID: 10, Name: "New pending"})
	var channel discord.GuildTextChannel
	require.NoError(t, channel.UnmarshalJSON([]byte(`{"id":"25","type":0,"guild_id":"10","name":"welcome"}`)))
	caches.AddChannel(channel)
	return &bot.Client{Caches: caches, Rest: gatekeepSettingsREST{}, ApplicationID: 100}
}

func gatekeepSettingsRequest(client *bot.Client, form url.Values) *httptest.ResponseRecorder {
	method, path := http.MethodGet, "/guild/10"
	serve := handleDashboard(client)
	if form != nil {
		method, path = http.MethodPost, "/guild/10/settings/gatekeep"
		serve = handleSaveGatekeep(client)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("id", "10")
	req = req.WithContext(setSession(req.Context(), &model.DashboardSession{UserID: 20}))
	resp := httptest.NewRecorder()
	serve(resp, req)
	return resp
}

func gatekeepAdminCommand(t *testing.T, client *bot.Client, command, options string, handle func(*handler.CommandEvent) error) discord.MessageCreate {
	t.Helper()
	interaction, err := discord.UnmarshalInteraction(fmt.Appendf(nil, `{
		"id":"100","application_id":"110","type":2,"token":"test","guild_id":"10",
		"channel":{"id":"24","type":0},"member":{"user":{"id":"20","username":"admin"}},
		"data":{"id":"120","name":"admin","type":1,"options":[{"name":%q,"type":1,"options":%s}]}
	}`, command, options))
	require.NoError(t, err)
	var response discord.MessageCreate
	event := &handler.CommandEvent{ApplicationCommandInteractionCreate: &events.ApplicationCommandInteractionCreate{
		GenericEvent:                  events.NewGenericEvent(client, 0, 0),
		ApplicationCommandInteraction: interaction.(discord.ApplicationCommandInteraction),
		Respond: func(_ discord.InteractionResponseType, message discord.InteractionResponseData, _ ...rest.RequestOpt) error {
			response = message.(discord.MessageCreate)
			return nil
		},
	}}
	require.NoError(t, handle(event))
	return response
}
