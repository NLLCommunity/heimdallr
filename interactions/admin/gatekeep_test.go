package admin

import (
	"encoding/json"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/audit"
	"github.com/NLLCommunity/heimdallr/model"
)

func TestGatekeepAdminOptions(t *testing.T) {
	command := Admin.Build().(discord.SlashCommandCreate)
	for _, option := range command.Options {
		sub := option.(discord.ApplicationCommandOptionSubCommand)
		if sub.Name != "gatekeep" {
			continue
		}
		names := map[string]bool{}
		for _, field := range sub.Options {
			names[field.OptionName()] = true
			if field.OptionName() == "enabled" {
				require.Contains(t, field.(discord.ApplicationCommandOptionBool).Description, "globally")
			}
		}
		for _, name := range []string{"enabled", "system", "select", "pending-role", "approved-role", "use-pending-role", "reset"} {
			require.True(t, names[name], name)
		}
		return
	}
	t.Fatal("missing gatekeep subcommand")
}

func TestGatekeepInactiveReset(t *testing.T) {
	settings := model.GuildSettings{GuildID: 42, GatekeepEnabled: true, GatekeepSystem: model.GatekeepConditional}
	manual := model.GatekeepConfig{AddPendingOnJoin: true, GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12, ApprovedMessage: "Keep this message"}}
	candidate, master, err := gatekeepCandidate(settings, model.GatekeepManual, manual, gatekeepOptions{reset: "all"})
	require.NoError(t, err)
	require.Nil(t, master)
	require.Zero(t, candidate.PendingRole)
	require.Zero(t, candidate.ApprovedRole)
	require.False(t, candidate.AddPendingOnJoin)
	require.Equal(t, "Keep this message", candidate.ApprovedMessage)
	require.Contains(t, formatGatekeepInfo(settings.GatekeepSystem, settings.GatekeepEnabled, model.GatekeepManual, *candidate), "Active system:** conditional")

	role := snowflake.ID(23)
	candidate, master, err = gatekeepCandidate(settings, model.GatekeepManual, manual, gatekeepOptions{approved: &role, selected: model.GatekeepManual})
	require.NoError(t, err)
	require.Equal(t, role, candidate.ApprovedRole)
	require.Equal(t, model.GatekeepManual, master.System)
	require.Equal(t, model.GatekeepConditional, master.PreviousSystem)
}

func TestTargetedGatekeepMessageEditor(t *testing.T) {
	setupAdminBirthdayDatabase(t)
	store := model.GatekeepStore{DB: model.DB}
	const guild = 42
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{ApprovedMessage: "manual"}}
	conditional := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12, ApprovedMessage: "conditional"}}
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	require.NoError(t, store.SaveConfig(guild, model.GatekeepConditional, conditional, nil))
	target, _, err := parseGatekeepModalTarget(nil)
	require.Equal(t, model.GatekeepManual, target)
	require.ErrorIs(t, err, model.ErrGatekeepStale)
	id, err := adminTargetGatekeepMessageModalRoute.CustomID(gatekeepModalTarget{System: model.GatekeepManual, Revision: 1})
	require.NoError(t, err)
	require.Equal(t, "/admin/gatekeep-message/modal/manual/1", id)
	target, revision, err := parseGatekeepModalTarget(map[string]string{"system": "manual", "revision": "1"})
	require.NoError(t, err)
	require.NoError(t, store.SaveMaster(guild, true, model.GatekeepConditional, 1))
	require.NoError(t, saveGatekeepMessage(store, guild, target, revision, "new manual"))
	require.ErrorIs(t, saveGatekeepMessage(store, guild, target, revision, "stale"), model.ErrGatekeepStale)
	manual, _, err = store.Config(guild, target)
	require.NoError(t, err)
	require.Equal(t, "new manual", manual.ApprovedMessage)
	conditional, _, err = store.Config(guild, model.GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, "conditional", conditional.ApprovedMessage)
}

func TestGatekeepCommandAuditTargets(t *testing.T) {
	setupAdminBirthdayDatabase(t)
	const guild = 10
	store := model.GatekeepStore{DB: model.DB}
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12, ApprovedMessage: "manual"}}
	conditional := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22, ApprovedMessage: "conditional"}}
	rules := []model.GatekeepRule{{ID: uuid.NewString(), Name: "Fixture rule", Expression: "false", Enabled: true}}
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	require.NoError(t, store.SaveConfig(guild, model.GatekeepConditional, conditional, &rules))
	require.NoError(t, store.SaveMaster(guild, true, model.GatekeepConditional, 1))
	settings, err := model.GetGuildSettings(guild)
	require.NoError(t, err)
	settings.AuditLogEnabled, settings.ModeratorChannel = true, 99
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "AuditLogEnabled", "ModeratorChannel"))
	audit.InvalidateShouldLogCache(guild)
	t.Cleanup(func() { audit.InvalidateShouldLogCache(guild) })

	event, _ := newAdminBirthdayCommandEvent(t, "gatekeep", `{"name":"reset","type":3,"value":"pending-role"}`)
	require.NoError(t, AdminGatekeepHandler(event))
	event, response := newAdminBirthdayCommandEvent(t, "gatekeep-message", `{"name":"system","type":3,"value":"conditional"},{"name":"reset","type":3,"value":"reset"}`)
	require.NoError(t, AdminGatekeepMessageHandler(event))
	require.Contains(t, response.message.Content, "Settings → Gatekeep → Conditional")
	event, _ = newAdminBirthdayCommandEvent(t, "gatekeep-message", `{"name":"reset","type":3,"value":"reset"}`)
	require.NoError(t, AdminGatekeepMessageHandler(event))
	event, _ = newAdminBirthdayCommandEvent(t, "gatekeep", `{"name":"select","type":3,"value":"manual"}`)
	require.NoError(t, AdminGatekeepHandler(event))

	var entries []model.AuditLogEntry
	require.NoError(t, model.DB.Order("id").Find(&entries, "guild_id = ?", guild).Error)
	require.Len(t, entries, 3)
	for i, want := range []struct{ system, operation string }{{"manual", "configuration"}, {"manual", "message"}, {"manual", "selection"}} {
		var details map[string]any
		require.NoError(t, json.Unmarshal([]byte(entries[i].Details), &details))
		require.Equal(t, want.system, details["system"])
		require.Equal(t, want.operation, details["operation"])
	}
	settings, err = model.GetGuildSettings(guild)
	require.NoError(t, err)
	require.Equal(t, snowflake.ID(99), settings.ModeratorChannel)
	require.Equal(t, "Welcome to the server, {{User.Mention}}!", settings.GatekeepApprovedMessage)
	got, _, err := store.Config(guild, model.GatekeepConditional)
	require.NoError(t, err)
	require.Equal(t, conditional.PendingRole, got.PendingRole)
	require.Equal(t, conditional.ApprovedRole, got.ApprovedRole)
	require.Equal(t, conditional.ApprovedMessage, got.ApprovedMessage)
}
