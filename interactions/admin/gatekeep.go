package admin

import (
	"errors"
	"fmt"

	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/interactions"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

func gatekeepSystemOption(name, help string) rave.CommandOption {
	return rave.OptionString(name, help).
		AddChoice("Manual", string(model.GatekeepManual)).
		AddChoice("Conditional", string(model.GatekeepConditional))
}

type gatekeepOptions struct {
	target, selected    model.GatekeepSystem
	enabled, addPending *bool
	pending, approved   *snowflake.ID
	reset               string
}

func AdminGatekeepHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)
	if e.GuildID() == nil {
		return interactions.ErrEventNoGuildID
	}
	guild := *e.GuildID()
	data := e.SlashCommandInteractionData()
	options := gatekeepOptions{target: model.GatekeepSystem(data.String("system")), selected: model.GatekeepSystem(data.String("select")), reset: data.String("reset")}
	if enabled, ok := data.OptBool("enabled"); ok {
		options.enabled = &enabled
	}
	if add, ok := data.OptBool("use-pending-role"); ok {
		options.addPending = &add
	}
	if role, ok := data.OptRole("pending-role"); ok {
		options.pending = &role.ID
	}
	if role, ok := data.OptRole("approved-role"); ok {
		options.approved = &role.ID
	}
	store := model.GatekeepStore{DB: model.DB}
	settings, err := store.Settings(guild)
	if err != nil {
		return err
	}
	target, err := model.ResolveGatekeepSystem(options.target)
	if err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	config, rules, err := store.Config(guild, target)
	if err != nil {
		return err
	}
	candidate, master, err := gatekeepCandidate(settings, target, config, options)
	if err != nil {
		return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
	}
	selected, _ := model.ResolveGatekeepSystem(settings.GatekeepSystem)
	enabled := settings.GatekeepEnabled
	if master != nil {
		selected, enabled = master.System, master.Enabled
	}
	if candidate != nil && target == model.GatekeepConditional {
		if err := gatekeep.ValidateConditionalRoles(e.Ctx, e.Client().Rest, e.Client().ID(), guild, candidate.GatekeepConfiguration, enabled && selected == target); err != nil {
			return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
		}
	}
	if master != nil && enabled && selected == model.GatekeepConditional {
		if candidate != nil && target == selected {
			master.ConditionalRevision = candidate.Revision + 1
		} else {
			conditional, _, err := store.Config(guild, selected)
			if err != nil {
				return err
			}
			if err := gatekeep.ValidateConditionalRoles(e.Ctx, e.Client().Rest, e.Client().ID(), guild, conditional.GatekeepConfiguration, true); err != nil {
				return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
			}
			master.ConditionalRevision = conditional.Revision
		}
	}
	masterRules := rules
	if master != nil && selected == model.GatekeepConditional && target != selected {
		_, masterRules, _ = store.Config(guild, selected)
	}
	if candidate != nil || master != nil {
		if err := gatekeep.SaveSettings(store, guild, target, candidate, master); err != nil {
			return e.CreateMessage(interactions.EphemeralMessageContent(err.Error()))
		}
	}
	if candidate != nil {
		config = *candidate
		fields := gatekeep.SettingsAuditFields(target, rules)
		fields["operation"] = "configuration"
		fields["pending_role"] = config.PendingRole.String()
		fields["approved_role"] = config.ApprovedRole.String()
		fields["add_pending_role_on_join"] = config.AddPendingOnJoin
		logSettingsCommandUpdate(guild, e.User(), "gatekeep", fields)
	}
	if master != nil {
		fields := gatekeep.SettingsAuditFields(selected, masterRules)
		fields["operation"] = "selection"
		fields["enabled"] = enabled
		logSettingsCommandUpdate(guild, e.User(), "gatekeep", fields)
	}
	return e.CreateMessage(interactions.EphemeralMessageContent(formatGatekeepInfo(selected, enabled, target, config)))
}

func gatekeepCandidate(settings model.GuildSettings, target model.GatekeepSystem, config model.GatekeepConfig, options gatekeepOptions) (*model.GatekeepConfig, *model.GatekeepMasterChange, error) {
	selected, err := model.ResolveGatekeepSystem(settings.GatekeepSystem)
	if options.selected != "" {
		selected, err = model.ResolveGatekeepSystem(options.selected)
	}
	enabled := settings.GatekeepEnabled
	if options.reset == "enabled" || (options.reset == "all" && options.target == "" && selected == model.GatekeepManual) {
		enabled = false
	}
	if options.enabled != nil {
		enabled = *options.enabled
	}
	var master *model.GatekeepMasterChange
	if options.selected != "" || options.enabled != nil || options.reset == "enabled" || enabled != settings.GatekeepEnabled {
		if err != nil {
			return nil, nil, errors.New("choose a supported active Gatekeep system")
		}
		master = &model.GatekeepMasterChange{PreviousSystem: settings.GatekeepSystem, PreviousEnabled: settings.GatekeepEnabled, System: selected, Enabled: enabled}
	}
	changesConfig := options.pending != nil || options.approved != nil || options.addPending != nil
	switch options.reset {
	case "pending-role", "approved-role", "use-pending-role", "all":
		changesConfig = true
	}
	if !changesConfig {
		return nil, master, nil
	}
	if target == model.GatekeepConditional && (options.addPending != nil || options.reset == "use-pending-role") {
		return nil, nil, errors.New("pending role on join is a manual Gatekeep setting")
	}
	if options.reset == "pending-role" || options.reset == "all" {
		config.PendingRole = 0
	}
	if options.reset == "approved-role" || options.reset == "all" {
		config.ApprovedRole = 0
	}
	if options.reset == "use-pending-role" || options.reset == "all" {
		config.AddPendingOnJoin = false
	}
	if options.pending != nil {
		config.PendingRole = *options.pending
	}
	if options.approved != nil {
		config.ApprovedRole = *options.approved
	}
	if options.addPending != nil {
		config.AddPendingOnJoin = *options.addPending
	}
	return &config, master, nil
}

func gatekeepInfo(settings *model.GuildSettings) string {
	selected, _ := model.ResolveGatekeepSystem(settings.GatekeepSystem)
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: settings.GatekeepPendingRole, ApprovedRole: settings.GatekeepApprovedRole}, AddPendingOnJoin: settings.GatekeepAddPendingRoleOnJoin}
	return formatGatekeepInfo(selected, settings.GatekeepEnabled, model.GatekeepManual, manual)
}

func formatGatekeepInfo(selected model.GatekeepSystem, enabled bool, target model.GatekeepSystem, config model.GatekeepConfig) string {
	if selected == "" {
		selected = "invalid selection"
	}
	message := fmt.Sprintf("**Gatekeep enabled globally:** %t\n**Active system:** %s\n\n**Configuration for %s**\n**Pending role:** %s\n**Approved role:** %s", enabled, selected, target,
		utils.MentionRoleOrDefault(&config.PendingRole, "not set"), utils.MentionRoleOrDefault(&config.ApprovedRole, "not set"))
	if target == model.GatekeepManual {
		message += fmt.Sprintf("\n**Give pending role on join:** %t", config.AddPendingOnJoin)
	}
	return message + "\n\nView approval messages with `/admin gatekeep-message`."
}
