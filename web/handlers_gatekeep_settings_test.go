package web

import (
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
	require.Contains(t, summary.Content, "Give pending role on join:** yes")
	message := gatekeepAdminCommand(t, client, "gatekeep-message", `[]`, admin.AdminGatekeepMessageHandler)
	require.NotEmpty(t, message.Embeds)
	require.Equal(t, "Dashboard approval message", message.Embeds[0].Description)

	reset = gatekeepAdminCommand(t, client, "gatekeep-message", `[{"name":"reset","type":3,"value":"reset"}]`, admin.AdminGatekeepMessageHandler)
	require.Contains(t, reset.Content, "approved message has been reset")
	page = gatekeepSettingsRequest(client, nil)
	require.Contains(t, page.Body.String(), "Welcome to the server, {{User.Mention}}!")
	require.Contains(t, page.Body.String(), `value="23" selected`)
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
	caches := cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagRoles))
	caches.AddGuild(discord.Guild{ID: 10, Name: "Test Guild", OwnerID: 20})
	caches.AddRole(discord.Role{ID: 21, GuildID: 10, Name: "Pending"})
	caches.AddRole(discord.Role{ID: 22, GuildID: 10, Name: "Approved"})
	caches.AddRole(discord.Role{ID: 23, GuildID: 10, Name: "New pending"})
	return &bot.Client{Caches: caches}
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
