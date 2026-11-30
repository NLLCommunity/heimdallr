package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

func handleGatekeepPreview(client *bot.Client, limiter *keyedRateLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		guild, ok := checkGuildAdmin(w, r, client, r.PathValue("id"))
		if !ok {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		data := partials.GatekeepPreviewData{}
		fail := func(status int, message string) {
			data.Error = message
			renderSafeStatus(w, r, status, partials.GatekeepPreview(data))
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxGatekeepFormBytes)
		if err := r.ParseForm(); err != nil {
			fail(http.StatusBadRequest, "Invalid Gatekeep preview form.")
			return
		}
		user, err := snowflake.Parse(r.PostForm.Get("preview_member"))
		if err != nil || user == 0 {
			fail(http.StatusUnprocessableEntity, "Enter a Discord member ID.")
			return
		}
		var rules []model.GatekeepRule
		if err := json.Unmarshal([]byte(r.PostForm.Get("rules")), &rules); err != nil || rules == nil {
			fail(http.StatusUnprocessableEntity, "Invalid rule list.")
			return
		}
		policy := gatekeep.CompileRules(rules)
		if data.Issues = policy.Issues(); len(data.Issues) != 0 {
			fail(http.StatusUnprocessableEntity, "Correct the rules before previewing this draft.")
			return
		}
		if !limiter.getLimiter(sessionFromContext(r.Context()).UserID.String()).Allow() {
			fail(http.StatusTooManyRequests, "Preview limit reached. Try again in a moment.")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		builder := gatekeep.SnapshotBuilder{Lookup: gatekeep.RESTLookup{Client: client.Rest}}
		input, err := builder.BuildMember(ctx, guild, user, policy.NeededInputs())
		if err != nil {
			fail(http.StatusUnprocessableEntity, "Could not verify that member in this server.")
			return
		}
		data.MemberID = user.String()
		data.Result = policy.Evaluate(input)
		for _, field := range gatekeep.InputFields() {
			if field.Path != "available" && !input.Available[field.Path] {
				data.Unavailable = append(data.Unavailable, field.Path)
			}
		}
		sort.Strings(data.Unavailable)
		data.AccountAge = input.AccountAge.String()
		var snapshot bytes.Buffer
		encoder := json.NewEncoder(&snapshot)
		encoder.SetIndent("", "  ")
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(input); err != nil {
			fail(http.StatusInternalServerError, "Could not display the member snapshot.")
			return
		}
		data.Snapshot = snapshot.String()
		renderSafe(w, r, partials.GatekeepPreview(data))
	}
}
