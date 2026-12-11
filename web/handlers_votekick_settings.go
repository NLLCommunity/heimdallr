package web

import (
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/rest"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

func handleSaveVotekick(client *bot.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		guildID, ok := checkGuildAdmin(w, r, client, r.PathValue("id"))
		if !ok {
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form data", http.StatusBadRequest)
			return
		}
		session := sessionFromContext(r.Context())
		guild, ok := client.Caches.Guild(guildID)
		canEditPeriod := ok && guild.OwnerID == session.UserID

		stored, err := model.GetVotekickSettings(guildID)
		if err != nil {
			http.Error(w, "failed to load votekick settings", http.StatusInternalServerError)
			return
		}
		data := partials.VotekickData{Settings: stored, CanEditPeriod: canEditPeriod}
		renderError := func(message string) {
			data.SaveError = message
			renderSafe(w, r, partials.SettingsVotekick(data))
		}
		updateVotingPeriod := r.PostForm.Has("voting_minutes")
		if updateVotingPeriod {
			currentGuild, err := client.Rest.GetGuild(guildID, false, rest.WithCtx(r.Context()))
			data.CanEditPeriod = false
			if err != nil || currentGuild == nil || currentGuild.ID != guildID {
				renderError("Could not verify the server owner. Try again.")
				return
			}
			if currentGuild.OwnerID != session.UserID {
				renderError("Only the server owner can change the voting period.")
				return
			}
			data.CanEditPeriod = true
		}

		settings := stored
		settings.Enabled = r.PostForm.Get("enabled") == "true"
		settings.NewcomerMinutes, err = parseNewcomerMinutes(r.PostForm.Get("newcomer_amount"), r.PostForm.Get("newcomer_unit"))
		if err != nil {
			renderError(err.Error())
			return
		}
		type formField struct {
			name  string
			value *int
		}
		fields := []formField{
			{"message_threshold", &settings.MessageThreshold},
			{"required_votes", &settings.RequiredVotes},
		}
		if updateVotingPeriod {
			fields = append(fields, formField{"voting_minutes", &settings.VotingMinutes})
		}
		for _, field := range fields {
			*field.value, err = strconv.Atoi(r.PostForm.Get(field.name))
			if err != nil {
				renderError("Enter a whole number in each settings field.")
				return
			}
		}
		if err := settings.Validate(); err != nil {
			renderError(err.Error())
			return
		}
		if err := model.SaveVotekickSettings(settings, updateVotingPeriod); err != nil {
			slog.Error("failed to save votekick settings", "guild_id", guildID, "error", err)
			renderError("Failed to save settings.")
			return
		}
		changes := map[string]any{
			"enabled": settings.Enabled, "newcomer_minutes": settings.NewcomerMinutes,
			"message_threshold": settings.MessageThreshold, "required_votes": settings.RequiredVotes,
		}
		if updateVotingPeriod {
			changes["voting_minutes"] = settings.VotingMinutes
		}
		logSettingsUpdate(session, guildID, "votekick", changes)
		data.Settings, err = model.GetVotekickSettings(guildID)
		if err != nil {
			http.Error(w, "failed to reload votekick settings", http.StatusInternalServerError)
			return
		}
		data.SaveSuccess = true
		renderSafe(w, r, partials.SettingsVotekick(data))
	}
}

func parseNewcomerMinutes(rawAmount, unit string) (int, error) {
	var duration time.Duration
	switch unit {
	case "hours":
		duration = time.Hour
	case "minutes":
		duration = time.Minute
	default:
		return 0, errors.New("Choose hours or minutes for the newcomer window.")
	}
	amount, err := strconv.ParseInt(rawAmount, 10, 64)
	if err != nil || amount <= 0 {
		return 0, errors.New("Enter a positive whole number for the newcomer window.")
	}
	if amount > math.MaxInt64/int64(duration) {
		return 0, errors.New("The newcomer window is too long.")
	}
	return int(amount * int64(duration/time.Minute)), nil
}
