package web

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/disgoorg/disgo/bot"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

func handleSaveVotekick(client *bot.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		guildIDStr := r.PathValue("id")
		guildID, ok := checkGuildAdmin(w, r, client, guildIDStr)
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		store := model.VotekickStore{DB: model.DB}
		settings, err := store.EditSettings(r.Context(), guildID, func(updated *model.GuildSettings) {
			updated.VotekickEnabled = r.PostForm.Get("enabled") == "true"
			updated.VotekickAutoTimeout = r.PostForm.Get("auto_timeout") == "true"
			updated.VotekickNewcomerHours = parseInt(r.PostForm.Get("newcomer_hours"), 0)
			if r.PostForm.Has("newcomer_messages") {
				updated.VotekickActivityMessages = parseInt(r.PostForm.Get("newcomer_messages"), -1)
			}
			updated.VotekickDurationMinutes = parseInt(r.PostForm.Get("vote_minutes"), 0)
			if r.PostForm.Has("cutoff_minutes") {
				updated.VotekickCutoffMinutes = parseInt(r.PostForm.Get("cutoff_minutes"), -1)
				if updated.VotekickCutoffMinutes == 0 {
					updated.VotekickCutoffMinutes = -1
				}
			}
			updated.VotekickMinimumYes = parseInt(r.PostForm.Get("minimum_yes"), 0)
		})
		data := partials.VotekickData{GuildID: guildIDStr, Settings: settings}
		if err != nil {
			if _, ok := errors.AsType[model.VotekickSettingsError](err); !ok {
				slog.Error("failed to save votekick settings", "guild_id", guildID, "error", err)
				http.Error(w, "Failed to save votekick settings.", http.StatusInternalServerError)
				return
			}
			data.SaveError = err.Error()
			renderSafe(w, r, partials.SettingsVotekick(data))
			return
		}

		logSettingsUpdate(sessionFromContext(r.Context()), guildID, "votekick", map[string]any{
			"enabled": settings.VotekickEnabled, "auto_timeout": settings.VotekickAutoTimeout,
			"newcomer_hours": settings.VotekickNewcomerHours, "vote_minutes": settings.VotekickDurationMinutes,
			"minimum_yes":       settings.VotekickMinimumYes,
			"cutoff_minutes":    settings.VotekickCutoff(),
			"newcomer_messages": settings.VotekickActivityMessages,
		})
		data.SaveSuccess = true
		renderSafe(w, r, partials.SettingsVotekick(data))
	}
}
