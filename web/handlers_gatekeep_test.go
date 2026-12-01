package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

type fakeGatekeepREST struct {
	rest.Rest
	roles []discord.Role
}

func (d fakeGatekeepREST) GetRoles(_ snowflake.ID, _ ...rest.RequestOpt) ([]discord.Role, error) {
	return d.roles, nil
}

func (d fakeGatekeepREST) GetMember(guild, user snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	member := &discord.Member{GuildID: guild, User: discord.User{ID: user}}
	if user == 99 {
		member.RoleIDs = []snowflake.ID{90}
	}
	return member, nil
}

func postGatekeep(client *bot.Client, user snowflake.ID, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/guild/10/settings/gatekeep", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "10")
	r = r.WithContext(setSession(r.Context(), &model.DashboardSession{UserID: user}))
	w := httptest.NewRecorder()
	handleSaveGatekeep(client).ServeHTTP(w, r)
	return w
}

func TestGatekeepDashboardSettings(t *testing.T) {
	client := setupBirthdayWebTest(t)
	client.Caches.SetSelfUser(discord.OAuth2User{User: discord.User{ID: 99}})
	client.Rest = fakeGatekeepREST{roles: []discord.Role{
		{ID: 90, Position: 10, Permissions: discord.PermissionManageRoles},
		{ID: 11, Position: 1}, {ID: 12, Position: 2}, {ID: 13, Managed: true, Position: 1},
	}}
	store := model.GatekeepStore{DB: model.DB}
	manual := url.Values{"operation": {"configuration"}, "system": {"manual"}, "revision": {"0"}, "approved_message": {"Manual welcome"}}
	response := postGatekeep(client, 20, manual)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	conditional := url.Values{"operation": {"configuration"}, "system": {"conditional"}, "revision": {"0"}, "rules": {"[]"},
		"conditional_pending_role": {"11"}, "conditional_approved_role": {"13"},
		"conditional_pending_message_channel": {"100"}, "conditional_pending_message": {"Please wait for review."},
	}
	response = postGatekeep(client, 20, conditional)
	require.Equal(t, http.StatusUnprocessableEntity, response.Code)
	require.Contains(t, response.Body.String(), "cannot assign")
	require.Contains(t, response.Body.String(), "Please wait for review.")
	config, _, err := store.Config(10, model.GatekeepConditional)
	require.NoError(t, err)
	require.Zero(t, config.Revision)
	master := url.Values{"operation": {"master"}, "system": {"conditional"}, "enabled": {"true"}, "previous_system": {""}, "previous_enabled": {"false"}}
	require.Equal(t, http.StatusUnprocessableEntity, postGatekeep(client, 20, master).Code)
	conditional.Set("conditional_approved_role", "12")
	require.Equal(t, http.StatusForbidden, postGatekeep(client, 21, conditional).Code)
	response = postGatekeep(client, 20, conditional)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = postGatekeep(client, 20, master)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	settings, err := store.Settings(10)
	require.NoError(t, err)
	require.Equal(t, model.GatekeepConditional, settings.GatekeepSystem)
	require.Equal(t, "Manual welcome", settings.GatekeepApprovedMessage)
	master.Set("enabled", "false")
	master.Set("system", "manual")
	require.Equal(t, http.StatusConflict, postGatekeep(client, 20, master).Code)
	current, err := store.Settings(10)
	require.NoError(t, err)
	require.Equal(t, settings.GatekeepSystem, current.GatekeepSystem)
	require.True(t, current.GatekeepEnabled)
	data, err := loadGatekeepData(settings, nil, nil)
	require.NoError(t, err)
	var html strings.Builder
	require.NoError(t, partials.SettingsGatekeep(data).Render(context.Background(), &html))
	for _, value := range []string{`id="gatekeep-master"`, `id="conditional_pending_message"`, `id="gatekeep-manual"`, `id="gatekeep-conditional"`, "Please wait for review.", "Manual welcome"} {
		require.Contains(t, html.String(), value)
	}
	require.Equal(t, "Please wait for review.", data.Conditional.PendingMessage)
	require.NotContains(t, html.String(), "conditional_approved_message")
}

type gatekeepPreviewREST struct {
	fakeGatekeepREST
	member  string
	user    string
	lookups []string
}

func (d *gatekeepPreviewREST) Do(endpoint *rest.CompiledEndpoint, _ any, response any, _ ...rest.RequestOpt) error {
	path := endpoint.URL
	d.lookups = append(d.lookups, path)
	if strings.Contains(path, "/guilds/10/members/23") {
		*response.(*json.RawMessage) = json.RawMessage(d.member)
		return nil
	}
	if strings.HasSuffix(path, "/users/23") {
		*response.(*json.RawMessage) = json.RawMessage(d.user)
		return nil
	}
	return fmt.Errorf("unexpected path %s", path)
}

func previewGatekeep(client *bot.Client, rate *keyedRateLimiter, user snowflake.ID, rules string) *httptest.ResponseRecorder {
	form := url.Values{"preview_member": {"23"}, "rules": {rules}}
	r := httptest.NewRequest(http.MethodPost, "/guild/10/settings/gatekeep/preview", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "10")
	r = r.WithContext(setSession(r.Context(), &model.DashboardSession{UserID: user}))
	w := httptest.NewRecorder()
	handleGatekeepPreview(client, rate).ServeHTTP(w, r)
	return w
}

func TestGatekeepPreviewReadOnly(t *testing.T) {
	client := setupBirthdayWebTest(t)
	discordREST := &gatekeepPreviewREST{
		member: `{"guild_id":"10","user":{"id":"23","username":"<script>example</script>"},"roles":[],"nick":null}`,
		user:   `{"id":"23","primary_guild":null}`,
	}
	client.Rest = discordREST
	limiter := newKeyedRateLimiter(rate.Every(time.Hour), 2)
	store := model.GatekeepStore{DB: model.DB}
	before, err := store.Settings(10)
	require.NoError(t, err)
	model.DB = nil // The authorized preview needs no database writes or reads.
	t.Cleanup(func() { model.DB = store.DB })
	invalid := previewGatekeep(client, limiter, 20, `[{"name":"Broken <b>name</b>","enabled":true,"expression":"member.pending"}]`)
	require.Equal(t, http.StatusUnprocessableEntity, invalid.Code)
	require.Contains(t, invalid.Body.String(), "member.pending")
	require.Empty(t, discordREST.lookups)
	rules := `[{"name":"<b>Match</b>","enabled":true,"expression":"true"},{"name":"Available","enabled":true,"expression":"available[\"server_tag\"] && server_tag != nil"},{"name":"Missing","enabled":true,"expression":"automod_quarantined_username"}]`
	response := previewGatekeep(client, limiter, 20, rules)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	for _, text := range []string{"Would require review", "Matched", "No match", "unavailable inputs: automod_quarantined_username", "Input snapshot"} {
		require.Contains(t, response.Body.String(), text)
	}
	require.NotContains(t, response.Body.String(), "<b>Match</b>")
	require.NotContains(t, response.Body.String(), "<script>example</script>")
	for _, removed := range []string{"role_ids", "collectibles", "flags_raw", "guild_id", "joined_at"} {
		require.NotContains(t, response.Body.String(), removed)
	}
	require.Len(t, discordREST.lookups, 2)

	discordREST.member = `{"guild_id":"11","user":{"id":"23","username":"foreign"}}`
	response = previewGatekeep(client, limiter, 20, rules)
	require.Equal(t, http.StatusUnprocessableEntity, response.Code)
	require.NotContains(t, response.Body.String(), "foreign")
	require.Len(t, discordREST.lookups, 3)
	response = previewGatekeep(client, limiter, 20, rules)
	require.Equal(t, http.StatusTooManyRequests, response.Code)
	require.Len(t, discordREST.lookups, 3)
	response = previewGatekeep(client, limiter, 21, rules)
	require.Equal(t, http.StatusForbidden, response.Code)

	after, err := store.Settings(10)
	require.NoError(t, err)
	require.Equal(t, before, after)
	_, saved, err := store.Config(10, model.GatekeepConditional)
	require.NoError(t, err)
	require.Empty(t, saved)
}

func TestGatekeepDashboardValidatesConditionalPendingMessage(t *testing.T) {
	client := setupBirthdayWebTest(t)
	store := model.GatekeepStore{DB: model.DB}
	require.NoError(t, store.SaveConfig(10, model.GatekeepManual, model.GatekeepConfig{
		GatekeepConfiguration: model.GatekeepConfiguration{ApprovedMessage: "Existing welcome"},
	}, nil))
	form := url.Values{
		"operation": {"configuration"}, "system": {"conditional"}, "revision": {"0"}, "rules": {"[]"},
		"conditional_pending_message_channel": {"999"},
		"conditional_pending_message":         {"Hi {{User.Mention}}. Your membership is pending."},
	}
	require.Equal(t, http.StatusUnprocessableEntity, postGatekeep(client, 20, form).Code)

	form.Set("conditional_pending_message_channel", "100")
	res := postGatekeep(client, 20, form)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	require.Contains(t, res.Body.String(), "data-save-success")
	settings, err := store.Settings(10)
	require.NoError(t, err)
	config, _, err := store.Config(10, model.GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, snowflake.ID(100), config.PendingMessageChannel)
	require.Equal(t, form.Get("conditional_pending_message"), config.PendingMessage)
	require.Equal(t, "Existing welcome", settings.GatekeepApprovedMessage)

	form.Set("conditional_pending_message", " ")
	form.Set("revision", "1")
	require.Equal(t, http.StatusOK, postGatekeep(client, 20, form).Code)
	config, _, err = store.Config(10, model.GatekeepConditional)
	require.NoError(t, err)
	require.Empty(t, config.PendingMessage)
}
