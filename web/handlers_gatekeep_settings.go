package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
	"github.com/NLLCommunity/heimdallr/web/templates/components"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

func gatekeepSettingsData(guildID string, shared model.GatekeepSettings, manual model.ManualGatekeepSettings, conditional model.ConditionalGatekeepSettings, roles []components.RoleInfo, channels []components.ChannelGroup) partials.GatekeepData {
	rulesJSON := "[]"
	if len(conditional.Rules) != 0 {
		rules, _ := json.Marshal(conditional.Rules)
		rulesJSON = string(rules)
	}
	return partials.GatekeepData{
		GuildID:                 guildID,
		Method:                  shared.Method,
		Enabled:                 shared.Enabled,
		PendingRole:             idStr(shared.PendingRole),
		ApprovedRole:            idStr(shared.ApprovedRole),
		HideApprovalAttribution: shared.HideApprovalAttribution,
		AddPendingRoleOnJoin:    manual.AddPendingRoleOnJoin,
		ApprovedMessage:         manual.ApprovedMessage,
		ApprovedMessageV2:       manual.ApprovedMessageV2,
		ApprovedMessageV2Json:   manual.ApprovedMessageV2JSON,
		Conditional:             conditional,
		RulesJSON:               rulesJSON,
		Roles:                   roles,
		Channels:                channels,
		Placeholders:            utils.MessageTemplatePlaceholders,
	}
}

func handleSaveGatekeep(client *bot.Client) http.HandlerFunc {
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
		current, manual, conditional, err := model.GetGatekeepPolicies(guildID)
		if err != nil {
			slog.Error("failed to load gatekeep settings", "guild_id", guildID, "error", err)
			renderSafe(w, r, partials.SettingsGatekeep(partials.GatekeepData{
				GuildID: guildIDStr, SaveError: "Failed to load settings.", RulesJSON: "[]",
			}))
			return
		}

		shared := current
		form := r.PostForm
		hideApprovalAttribution := current.HideApprovalAttribution
		if form.Has("show_approval_attribution") {
			hideApprovalAttribution = form.Get("show_approval_attribution") != "true"
		}
		roles := guildRoles(client, guildID)
		channels := guildChannels(client, guildID)
		render := func(message string) {
			data := gatekeepSettingsData(guildIDStr, shared, manual, conditional, roles, channels)
			data.HideApprovalAttribution = hideApprovalAttribution
			data.SaveError = message
			data.SaveErrorAtRules = shared.Method == model.GatekeepConditional && form.Get("save_from") == "rules"
			data.SaveSuccess = message == ""
			renderSafe(w, r, partials.SettingsGatekeep(data))
		}

		if form.Has("method") {
			switch model.GatekeepMethod(form.Get("method")) {
			case model.GatekeepManual, model.GatekeepConditional:
				shared.Method = model.GatekeepMethod(form.Get("method"))
			default:
				render("Choose a valid Gatekeep method.")
				return
			}
		}
		shared.Enabled = form.Get("enabled") == "true"
		shared.PendingRole, err = parseSnowflakeOrZero(form.Get("pending_role"))
		if err != nil {
			render("Invalid pending role ID.")
			return
		}
		shared.ApprovedRole, err = parseSnowflakeOrZero(form.Get("approved_role"))
		if err != nil {
			render("Invalid approved role ID.")
			return
		}
		var manualChanges map[string]any
		var conditionalChanges *model.ConditionalGatekeepSettings
		switch {
		case !form.Has("method") || shared.Method == model.GatekeepManual:
			manual, err = readManualGatekeepForm(form, manual, hideApprovalAttribution)
			if err != nil {
				render("Approved message: " + err.Error())
				return
			}
			manualChanges = map[string]any{
				"add_pending_role_on_join": manual.AddPendingRoleOnJoin,
				"approved_message":         manual.ApprovedMessage,
				"approved_message_v2":      manual.ApprovedMessageV2,
				"approved_message_v2_json": manual.ApprovedMessageV2JSON,
			}
		case form.Has("conditional_rules"):
			conditional, err = readConditionalGatekeepForm(form, conditional, client, guildID, hideApprovalAttribution)
			conditionalChanges = &conditional
		}
		if err != nil {
			render(err.Error())
			return
		}

		if shared != current {
			if err := gatekeep.ValidateConditionalRoles(r.Context(), client, guildID, shared); err != nil {
				render(err.Error())
				return
			}
		}
		sharedChanges := map[string]any{
			"enabled": shared.Enabled, "pending_role": shared.PendingRole, "approved_role": shared.ApprovedRole,
		}
		if form.Has("method") {
			sharedChanges["method"] = shared.Method
		}
		if form.Has("show_approval_attribution") {
			sharedChanges["hide_approval_attribution"] = hideApprovalAttribution
		}
		if err := model.SaveGatekeepConfigurationIfCurrent(guildID, sharedChanges, manualChanges, conditionalChanges, current); err != nil {
			if errors.Is(err, model.ErrGatekeepSettingsChanged) {
				render("Gatekeep settings changed during the update. Reload the page and try again.")
				return
			}
			slog.Error("failed to save gatekeep settings", "guild_id", guildID, "error", err)
			render("Failed to save settings.")
			return
		}
		logSettingsUpdate(sessionFromContext(r.Context()), guildID, "gatekeep", map[string]any{
			"method":                    gatekeepMethodValue(shared.Method),
			"enabled":                   shared.Enabled,
			"pending_role":              idStr(shared.PendingRole),
			"approved_role":             idStr(shared.ApprovedRole),
			"show_approval_attribution": !hideApprovalAttribution,
			"add_pending_role_on_join":  manual.AddPendingRoleOnJoin,
			"approved_message_v2":       manual.ApprovedMessageV2,
			"conditional_rule_count":    len(conditional.Rules),
		})
		render("")
	}
}

func gatekeepMethodValue(method model.GatekeepMethod) model.GatekeepMethod {
	if method == "" {
		return model.GatekeepManual
	}
	return method
}

func readManualGatekeepForm(form url.Values, manual model.ManualGatekeepSettings, hideApprovalAttribution bool) (model.ManualGatekeepSettings, error) {
	manual.AddPendingRoleOnJoin = form.Get("add_pending_role_on_join") == "true"
	manual.ApprovedMessage = form.Get("approved_message")
	manual.ApprovedMessageV2 = form.Get("approved_message_v2") == "true"
	raw := form.Get("approved_message_v2_json")
	manual.ApprovedMessageV2JSON = raw
	if !manual.ApprovedMessageV2 {
		manual.ApprovedMessageV2JSON = preserveV2Json(raw)
		return manual, nil
	}
	var annotation string
	if !hideApprovalAttribution {
		// Reserve room for the longest possible moderator mention.
		annotation = gatekeep.ModeratorApprovalLabel(^snowflake.ID(0))
	}
	value, err := validateAndCompactV2JSON(raw, annotation)
	if err != nil {
		return manual, err
	}
	manual.ApprovedMessageV2JSON = value
	return manual, nil
}

func readConditionalGatekeepForm(form url.Values, policy model.ConditionalGatekeepSettings, client *bot.Client, guildID snowflake.ID, hideApprovalAttribution bool) (model.ConditionalGatekeepSettings, error) {
	var rules []model.GatekeepRule
	rulesErr := json.Unmarshal([]byte(form.Get("conditional_rules")), &rules)
	if rulesErr == nil && rules != nil {
		policy.Rules = rules
	}
	policy.ShowFailedRules = form.Get("show_failed_rules") == "true"
	alertField := "alert_on_private_rule_failure"
	if !form.Has(alertField) {
		alertField = "alert_on_kick_rule_failure"
	}
	policy.AlertOnPrivateRuleFailure = form.Get(alertField) == "true"

	var pendingErr, admissionErr error
	policy.Pending, pendingErr = readGatekeepNotice(form, "pending_notice", client, guildID)
	policy.Admission, admissionErr = readGatekeepNotice(form, "admission_notice", client, guildID)
	switch {
	case rulesErr != nil || rules == nil:
		return policy, errors.New("admission rules must be a list")
	case pendingErr != nil:
		return policy, fmt.Errorf("invalid pending-review notice: %w", pendingErr)
	case admissionErr != nil:
		return policy, fmt.Errorf("invalid admission notice: %w", admissionErr)
	}
	memberFacingNames, err := gatekeep.ValidateRules(rules)
	if err != nil {
		return policy, err
	}
	var pendingAnnotation string
	if policy.ShowFailedRules {
		pendingAnnotation = gatekeep.FailedRuleAnnotation(memberFacingNames)
	}
	if err := gatekeep.ValidateNoticeSize(policy.Pending, pendingAnnotation); err != nil {
		return policy, fmt.Errorf("invalid pending-review notice: %w", err)
	}
	// The automatic label is longer than any moderator label.
	admissionAnnotation := gatekeep.AutomaticApprovalLabel(hideApprovalAttribution)
	if err := gatekeep.ValidateNoticeSize(policy.Admission, admissionAnnotation); err != nil {
		return policy, fmt.Errorf("invalid admission notice: %w", err)
	}
	return policy, nil
}

func readGatekeepNotice(form url.Values, prefix string, client *bot.Client, guildID snowflake.ID) (model.GatekeepNotice, error) {
	notice := model.GatekeepNotice{
		Text: form.Get(prefix), UseV2: form.Get(prefix+"_v2") == "true", Components: form.Get(prefix + "_v2_json"),
	}
	channel, err := parseSnowflakeOrZero(form.Get(prefix + "_channel"))
	if err != nil {
		return notice, errors.New("invalid channel ID")
	}
	notice.Channel = channel
	if channel != 0 {
		cached, ok := client.Caches.Channel(channel)
		if !ok || cached.GuildID() != guildID || !components.IsTextChannel(cached.Type()) {
			return notice, errors.New("choose a text or announcement channel in this server")
		}
	}

	raw := strings.TrimSpace(notice.Components)
	if raw == "" {
		notice.Components = ""
		return notice, nil
	}
	compact, err := compactV2JSON(raw, true)
	if err != nil {
		return notice, err
	}
	notice.Components = compact
	return notice, nil
}
