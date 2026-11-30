package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestDashboardShowsVotekickSettings(t *testing.T) {
	client := setupBirthdayWebTest(t)
	req := httptest.NewRequest(http.MethodGet, "/guild/10", nil)
	req.SetPathValue("id", "10")
	req = req.WithContext(setSession(req.Context(), &model.DashboardSession{UserID: 20}))
	res := httptest.NewRecorder()
	handleDashboard(client).ServeHTTP(res, req)
	require.Equal(t, http.StatusOK, res.Code)
	body := res.Body.String()
	for _, fragment := range []string{
		`href="#votekick"`, `<section id="votekick"`,
		`hx-post="/guild/10/settings/votekick"`, `name="auto_timeout"`,
		`name="newcomer_hours" value="24"`, `name="vote_minutes" value="5"`,
		`name="newcomer_messages" value="0"`,
		`name="cutoff_minutes" value="15"`,
		`name="minimum_yes" value="5"`, `href="#mod-channel"`,
	} {
		require.Contains(t, body, fragment)
	}
}

func TestSaveVotekickSettingsValidatesAndPersists(t *testing.T) {
	client := setupBirthdayWebTest(t)
	settings, err := model.GetGuildSettings(10)
	require.NoError(t, err)
	settings.ModeratorChannel = 100
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel"))

	values := url.Values{
		"enabled": {"true", "false"}, "auto_timeout": {"true", "false"},
		"newcomer_hours": {"48"}, "newcomer_messages": {"10"}, "vote_minutes": {"15"}, "cutoff_minutes": {"20"}, "minimum_yes": {"7"},
	}
	save := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/guild/10/settings/votekick", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("id", "10")
		req = req.WithContext(setSession(req.Context(), &model.DashboardSession{UserID: 20}))
		res := httptest.NewRecorder()
		handleSaveVotekick(client).ServeHTTP(res, req)
		return res
	}

	values.Set("minimum_yes", "invalid")
	res := save()
	require.Contains(t, res.Body.String(), `role="alert"`)
	stored, err := model.GetGuildSettings(10)
	require.NoError(t, err)
	require.False(t, stored.VotekickEnabled)
	require.Equal(t, 24, stored.VotekickNewcomerHours)

	values.Set("minimum_yes", "7")
	values.Set("cutoff_minutes", "10")
	res = save()
	require.Contains(t, res.Body.String(), "the cutoff must be at least the minimum voting time")
	values.Set("cutoff_minutes", "20")
	res = save()
	require.Equal(t, http.StatusOK, res.Code)
	require.Contains(t, res.Body.String(), "data-save-success")
	stored, err = model.GetGuildSettings(10)
	require.NoError(t, err)
	require.True(t, stored.VotekickEnabled)
	require.True(t, stored.VotekickAutoTimeout)
	require.Equal(t, 48, stored.VotekickNewcomerHours)
	require.Equal(t, 10, stored.VotekickActivityMessages)
	require.Equal(t, 15, stored.VotekickDurationMinutes)
	require.Equal(t, 20, stored.VotekickCutoff())
	require.Equal(t, 7, stored.VotekickMinimumYes)
	require.Equal(t, settings.ModeratorChannel, stored.ModeratorChannel)

	values.Set("auto_timeout", "false")
	res = save()
	require.Contains(t, res.Body.String(), "data-save-success")
	stored, err = model.GetGuildSettings(10)
	require.NoError(t, err)
	require.True(t, stored.VotekickEnabled)
	require.False(t, stored.VotekickAutoTimeout)
}

func TestSaveVotekickSettingsRequiresSession(t *testing.T) {
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/guild/10/settings/votekick", nil)
	handleSaveVotekick(nil).ServeHTTP(res, req)
	require.Equal(t, http.StatusSeeOther, res.Code)
}

func TestSaveVotekickSettingsRejectsNonAdmin(t *testing.T) {
	caches := cache.New(cache.WithCaches(cache.FlagGuilds, cache.FlagMembers))
	caches.AddGuild(discord.Guild{ID: 10, OwnerID: 20})
	caches.AddMember(discord.Member{GuildID: 10, User: discord.User{ID: 30}})
	req := httptest.NewRequest(http.MethodPost, "/guild/10/settings/votekick", nil)
	req.SetPathValue("id", "10")
	req = req.WithContext(setSession(req.Context(), &model.DashboardSession{UserID: 30}))
	res := httptest.NewRecorder()
	handleSaveVotekick(&bot.Client{Caches: caches}).ServeHTTP(res, req)
	require.Equal(t, http.StatusForbidden, res.Code)
}
