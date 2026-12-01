package web

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
	"github.com/NLLCommunity/heimdallr/web/templates/components"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
)

const maxGatekeepFormBytes = 4 << 20

func gatekeepMasterData(settings model.GuildSettings) partials.GatekeepMasterData {
	selected, _ := model.ResolveGatekeepSystem(settings.GatekeepSystem)
	return partials.GatekeepMasterData{GuildID: settings.GuildID.String(), System: selected, SavedSystem: selected, StoredSystem: settings.GatekeepSystem, Enabled: settings.GatekeepEnabled, SavedEnabled: settings.GatekeepEnabled}
}

func gatekeepPanelData(guild snowflake.ID, system model.GatekeepSystem, roles []components.RoleInfo, config model.GatekeepConfig) partials.GatekeepPanelData {
	return partials.GatekeepPanelData{
		GuildID: guild.String(), System: system, Roles: roles, Revision: config.Revision,
		PendingRole: idStr(config.PendingRole), ApprovedRole: idStr(config.ApprovedRole), AddPendingRoleOnJoin: config.AddPendingOnJoin,
		ApprovedMessage: config.ApprovedMessage, ApprovedMessageV2: config.ApprovedMessageV2, ApprovedMessageV2Json: config.ApprovedMessageV2JSON,
		PendingMessageChannel: idStr(config.PendingMessageChannel), PendingMessage: config.PendingMessage,
		Placeholders: utils.MessageTemplatePlaceholders,
	}
}

func loadGatekeepData(settings model.GuildSettings, roles []components.RoleInfo, channels []components.ChannelGroup) (partials.GatekeepData, error) {
	store := model.GatekeepStore{DB: model.DB}
	manual, _, err := store.Config(settings.GuildID, model.GatekeepManual)
	if err != nil {
		return partials.GatekeepData{}, err
	}
	conditional, rules, err := store.Config(settings.GuildID, model.GatekeepConditional)
	if err != nil {
		return partials.GatekeepData{}, err
	}
	conditionalPanel := gatekeepPanelData(settings.GuildID, model.GatekeepConditional, roles, conditional)
	conditionalPanel.Rules = rules
	conditionalPanel.Channels = channels
	return partials.GatekeepData{
		Master:      gatekeepMasterData(settings),
		Manual:      gatekeepPanelData(settings.GuildID, model.GatekeepManual, roles, manual),
		Conditional: conditionalPanel,
	}, nil
}

func handleSaveGatekeep(client *bot.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		guild, ok := checkGuildAdmin(w, r, client, r.PathValue("id"))
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxGatekeepFormBytes)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid Gatekeep form data", http.StatusBadRequest)
			return
		}
		store := model.GatekeepStore{DB: model.DB}
		settings, err := store.Settings(guild)
		if err != nil {
			http.Error(w, "failed to load Gatekeep settings", http.StatusInternalServerError)
			return
		}
		switch r.PostForm.Get("operation") {
		case "master":
			saveGatekeepMaster(w, r, client, store, settings)
		case "configuration":
			saveGatekeepPanel(w, r, client, store, settings)
		default:
			http.Error(w, "choose a Gatekeep settings action", http.StatusBadRequest)
		}
	}
}

func saveGatekeepMaster(w http.ResponseWriter, r *http.Request, client *bot.Client, store model.GatekeepStore, settings model.GuildSettings) {
	data := gatekeepMasterData(settings)
	data.System = model.GatekeepSystem(r.PostForm.Get("system"))
	data.Enabled = r.PostForm.Get("enabled") == "true"
	fail := func(message string) {
		data.SaveError = message
		renderSafeStatus(w, r, http.StatusUnprocessableEntity, partials.GatekeepMaster(data))
	}
	if data.System != model.GatekeepManual && data.System != model.GatekeepConditional {
		data.System = ""
		fail("Choose Manual or Conditional.")
		return
	}
	previousEnabled, err := strconv.ParseBool(r.PostForm.Get("previous_enabled"))
	if err != nil || !r.PostForm.Has("previous_system") {
		fail("Reload Gatekeep settings before saving the selection.")
		return
	}
	master := model.GatekeepMasterChange{
		System: data.System, Enabled: data.Enabled,
		PreviousSystem: model.GatekeepSystem(r.PostForm.Get("previous_system")), PreviousEnabled: previousEnabled,
	}
	if master.PreviousSystem != settings.GatekeepSystem || master.PreviousEnabled != settings.GatekeepEnabled {
		data.SaveError = model.ErrGatekeepStale.Error()
		renderSafeStatus(w, r, http.StatusConflict, partials.GatekeepMaster(data))
		return
	}
	var rules []model.GatekeepRule
	if data.System == model.GatekeepConditional {
		config, savedRules, err := store.Config(settings.GuildID, data.System)
		if err != nil {
			fail("Could not read the conditional Gatekeep settings.")
			return
		}
		if data.Enabled {
			if err := gatekeep.ValidateConditionalRoles(r.Context(), client.Rest, client.ID(), settings.GuildID, config.GatekeepConfiguration, true); err != nil {
				fail(err.Error())
				return
			}
		}
		master.ConditionalRevision, rules = config.Revision, savedRules
	}
	if err := store.SaveSettings(settings.GuildID, "", nil, &master); err != nil {
		fail(gatekeepSaveError(err))
		return
	}
	fields := gatekeep.SettingsAuditFields(data.System, rules)
	fields["operation"], fields["enabled"] = "selection", data.Enabled
	logSettingsUpdate(sessionFromContext(r.Context()), settings.GuildID, "gatekeep", fields)
	data.SavedSystem, data.StoredSystem, data.SavedEnabled = data.System, data.System, data.Enabled
	data.SaveSuccess = true
	renderSafe(w, r, partials.GatekeepMaster(data))
}

func saveGatekeepPanel(w http.ResponseWriter, r *http.Request, client *bot.Client, store model.GatekeepStore, settings model.GuildSettings) {
	system := model.GatekeepSystem(r.PostForm.Get("system"))
	if system != model.GatekeepManual && system != model.GatekeepConditional {
		http.Error(w, "choose a Gatekeep configuration target", http.StatusBadRequest)
		return
	}
	current, rules, err := store.Config(settings.GuildID, system)
	if err != nil {
		http.Error(w, "failed to load Gatekeep configuration", http.StatusInternalServerError)
		return
	}
	data := gatekeepPanelData(settings.GuildID, system, guildRoles(client, settings.GuildID), current)
	prefix := ""
	if system == model.GatekeepConditional {
		prefix = "conditional_"
	}
	data.PendingRole = r.PostForm.Get(prefix + "pending_role")
	data.ApprovedRole = r.PostForm.Get(prefix + "approved_role")
	data.AddPendingRoleOnJoin = system == model.GatekeepManual && r.PostForm.Get("add_pending_role_on_join") == "true"
	if system == model.GatekeepConditional {
		data.Channels = guildChannels(client, settings.GuildID)
		data.PendingMessageChannel = r.PostForm.Get("conditional_pending_message_channel")
		data.PendingMessage = strings.TrimSpace(r.PostForm.Get("conditional_pending_message"))
	} else {
		data.ApprovedMessage = r.PostForm.Get("approved_message")
		data.ApprovedMessageV2 = r.PostForm.Get("approved_message_v2") == "true"
		data.ApprovedMessageV2Json = r.PostForm.Get("approved_message_v2_json")
	}
	fail := func(status int, message string) {
		data.SaveError = message
		renderSafeStatus(w, r, status, partials.GatekeepPanel(data))
	}
	var savedRules *[]model.GatekeepRule
	if system == model.GatekeepConditional {
		if err := json.Unmarshal([]byte(r.PostForm.Get("rules")), &data.Rules); err != nil || data.Rules == nil {
			data.Rules = rules
			fail(http.StatusUnprocessableEntity, "Invalid rule list.")
			return
		}
		policy := gatekeep.CompileRules(data.Rules)
		data.RuleIssues = policy.Issues()
		if len(data.RuleIssues) != 0 {
			message := "Correct the highlighted rule expressions before saving."
			if data.RuleIssues[0].RuleNumber == 0 {
				message = data.RuleIssues[0].Message
			}
			fail(http.StatusUnprocessableEntity, message)
			return
		}
		rules = policy.NormalizedRules()
		savedRules = &rules
	}
	revision, err := strconv.ParseUint(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision != current.Revision {
		data.Revision = revision // Preserve the stale revision until the editor is reloaded.
		fail(http.StatusConflict, model.ErrGatekeepStale.Error())
		return
	}
	pending, err := parseSnowflakeOrZero(data.PendingRole)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "Invalid pending role.")
		return
	}
	approved, err := parseSnowflakeOrZero(data.ApprovedRole)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "Invalid approved role.")
		return
	}
	config := current
	config.PendingRole, config.ApprovedRole = pending, approved
	config.AddPendingOnJoin = data.AddPendingRoleOnJoin
	if system == model.GatekeepConditional {
		channel, err := parseSnowflakeOrZero(data.PendingMessageChannel)
		if err != nil || channel == 0 && data.PendingMessage != "" {
			fail(http.StatusUnprocessableEntity, "Choose a channel for the pending member message.")
			return
		}
		if channel != 0 {
			cached, exists := client.Caches.Channel(channel)
			if !exists || cached.GuildID() != settings.GuildID || !components.IsTextChannel(cached.Type()) {
				fail(http.StatusUnprocessableEntity, "Choose a text channel from this server.")
				return
			}
		}
		if utf8.RuneCountInString(data.PendingMessage) > gatekeep.MaxPendingMessageLength {
			fail(http.StatusUnprocessableEntity, "The pending member message must be 2,000 characters or fewer.")
			return
		}
		if _, err := gatekeep.RenderPendingMessage(data.PendingMessage, utils.MessageTemplateData{}); err != nil {
			fail(http.StatusUnprocessableEntity, "The pending member message contains an invalid template.")
			return
		}
		config.GatekeepPendingNotice = model.GatekeepPendingNotice{PendingMessageChannel: channel, PendingMessage: data.PendingMessage}
		active := settings.GatekeepEnabled && settings.GatekeepSystem == system
		if err := gatekeep.ValidateConditionalRoles(r.Context(), client.Rest, client.ID(), settings.GuildID, config.GatekeepConfiguration, active); err != nil {
			fail(http.StatusUnprocessableEntity, err.Error())
			return
		}
	} else {
		config.ApprovedMessage, config.ApprovedMessageV2 = data.ApprovedMessage, data.ApprovedMessageV2
		if data.ApprovedMessageV2 {
			config.ApprovedMessageV2JSON, err = validateAndCompactV2JSON(data.ApprovedMessageV2Json)
			if err != nil {
				fail(http.StatusUnprocessableEntity, "Approval message: "+err.Error())
				return
			}
		} else {
			config.ApprovedMessageV2JSON = preserveV2Json(data.ApprovedMessageV2Json)
		}
	}
	if err := gatekeep.SaveConfiguration(store, settings.GuildID, system, config, savedRules); err != nil {
		fail(http.StatusConflict, gatekeepSaveError(err))
		return
	}
	fields := gatekeep.SettingsAuditFields(system, rules)
	fields["operation"] = "configuration"
	fields["pending_role"], fields["approved_role"] = idStr(pending), idStr(approved)
	if system == model.GatekeepConditional {
		fields["pending_message_channel"] = idStr(config.PendingMessageChannel)
		fields["pending_message_configured"] = config.PendingMessage != ""
	} else {
		fields["add_pending_role_on_join"], fields["approved_message_v2"] = config.AddPendingOnJoin, config.ApprovedMessageV2
	}
	logSettingsUpdate(sessionFromContext(r.Context()), settings.GuildID, "gatekeep", fields)
	config.Revision++
	saved := gatekeepPanelData(settings.GuildID, system, data.Roles, config)
	saved.Channels, saved.Rules = data.Channels, rules
	saved.SaveSuccess = true
	renderSafe(w, r, partials.GatekeepPanel(saved))
}

func gatekeepSaveError(err error) string {
	if errors.Is(err, model.ErrGatekeepStale) {
		return err.Error()
	}
	slog.Warn("could not save Gatekeep settings", "error", err)
	return "Could not save Gatekeep settings."
}
