package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

func TestVotekickSettingsSaveAndOwnerOnlyPeriod(t *testing.T) {
	t.Setenv("HEIMDALLR_VOTEKICK_MAX_MESSAGE_THRESHOLD", "10")
	client := setupBirthdayWebTest(t)
	client.Caches = cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagRoles, cache.FlagMembers))
	client.Caches.AddGuild(discord.Guild{ID: 10, OwnerID: 20})
	client.Caches.AddRole(discord.Role{ID: 30, GuildID: 10, Permissions: discord.PermissionAdministrator})
	client.Caches.AddMember(discord.Member{GuildID: 10, User: discord.User{ID: 21}, RoleIDs: []snowflake.ID{30}})
	discordGuild := &votekickDashboardREST{ownerID: 20}
	client.Rest = discordGuild

	get := func(guildID snowflake.ID) model.VotekickSettings {
		settings, err := model.GetVotekickSettings(guildID)
		require.NoError(t, err)
		return settings
	}
	defaults := get(10)
	require.False(t, defaults.Enabled)
	require.Equal(t, 10, defaults.VotingMinutes)

	var html strings.Builder
	require.NoError(t, partials.SettingsVotekick(partials.VotekickData{Settings: defaults}).Render(context.Background(), &html))
	require.Contains(t, html.String(), `name="message_threshold" type="number" min="0" max="10"`)
	require.Contains(t, html.String(), "readonly")
	require.NotContains(t, html.String(), `name="voting_minutes"`)
	require.Contains(t, html.String(), `name="newcomer_amount" type="number" min="1" required value="24"`)
	require.Contains(t, html.String(), `value="hours" selected`)

	save := func(userID snowflake.ID, overrides map[string]string) *httptest.ResponseRecorder {
		values := url.Values{
			"enabled": {"true"}, "newcomer_amount": {"36"}, "newcomer_unit": {"hours"},
			"message_threshold": {"10"}, "required_votes": {"3"},
		}
		for field, value := range overrides {
			values.Set(field, value)
		}
		req := httptest.NewRequest(http.MethodPost, "/guild/10/settings/votekick", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "10")
		req = req.WithContext(setSession(req.Context(), &model.DashboardSession{UserID: userID}))
		w := httptest.NewRecorder()
		handleSaveVotekick(client).ServeHTTP(w, req)
		return w
	}

	rejected := save(21, map[string]string{"voting_minutes": "15"})
	require.Contains(t, rejected.Body.String(), "Only the server owner")
	require.Equal(t, defaults, get(10))

	admin := save(21, nil)
	require.Equal(t, http.StatusOK, admin.Code)
	saved := get(10)
	require.True(t, saved.Enabled)
	require.Equal(t, 2160, saved.NewcomerMinutes)
	require.Equal(t, 10, saved.MessageThreshold)
	require.Equal(t, 3, saved.RequiredVotes)
	require.Equal(t, 10, saved.VotingMinutes)

	for _, invalid := range [][2]string{
		{"newcomer_amount", "0"}, {"newcomer_amount", "-2"}, {"newcomer_amount", "1.5"},
		{"newcomer_amount", "3000000"}, {"newcomer_amount", "99999999999999999999"},
		{"newcomer_unit", ""}, {"newcomer_unit", "weeks"},
		{"message_threshold", "-1"}, {"message_threshold", "11"}, {"required_votes", "1"},
		{"voting_minutes", "0"}, {"voting_minutes", "1.5"}, {"voting_minutes", "9999999999999999"},
	} {
		response := save(20, map[string]string{invalid[0]: invalid[1]})
		require.Contains(t, response.Body.String(), `role="alert"`, invalid)
		require.Equal(t, saved, get(10))
	}

	owner := save(20, map[string]string{"voting_minutes": "15"})
	require.Equal(t, http.StatusOK, owner.Code)
	require.Contains(t, owner.Body.String(), `name="voting_minutes"`)
	require.Equal(t, 15, get(10).VotingMinutes)

	minutes := save(21, map[string]string{"newcomer_amount": "90", "newcomer_unit": "minutes"})
	require.Equal(t, http.StatusOK, minutes.Code)
	require.Contains(t, minutes.Body.String(), `name="newcomer_amount" type="number" min="1" required value="90"`)
	require.Contains(t, minutes.Body.String(), `value="minutes" selected`)
	require.Equal(t, 90, get(10).NewcomerMinutes)

	discordGuild.ownerID = 21
	formerOwner := save(20, map[string]string{"voting_minutes": "30"})
	require.Contains(t, formerOwner.Body.String(), "Only the server owner")
	require.Equal(t, 15, get(10).VotingMinutes)
	require.False(t, get(11).Enabled)
}

type votekickDashboardREST struct {
	rest.Rest
	ownerID snowflake.ID
}

func (r *votekickDashboardREST) GetGuild(guildID snowflake.ID, _ bool, _ ...rest.RequestOpt) (*discord.RestGuild, error) {
	return &discord.RestGuild{Guild: discord.Guild{ID: guildID, OwnerID: r.ownerID}}, nil
}
