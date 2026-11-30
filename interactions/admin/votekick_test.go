package admin

import (
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestAdminVotekickOptions(t *testing.T) {
	command := Admin.Build().(discord.SlashCommandCreate)
	sub := adminSubcommand(t, command, "votekick")
	require.Equal(t, []string{"enabled", "auto-timeout", "newcomer-hours", "newcomer-messages", "vote-minutes", "cutoff-minutes", "minimum-yes"}, adminOptionNames(sub.Options))
}

func TestAdminVotekickPersistsSettings(t *testing.T) {
	setupAdminBirthdayDatabase(t)
	enable, response := newAdminBirthdayCommandEvent(t, "votekick", `
		{"name":"enabled","type":5,"value":true},
		{"name":"auto-timeout","type":5,"value":true},
		{"name":"newcomer-hours","type":4,"value":72},
		{"name":"newcomer-messages","type":4,"value":10},
		{"name":"vote-minutes","type":4,"value":10},
		{"name":"minimum-yes","type":4,"value":7}
	`)
	require.NoError(t, AdminVotekickHandler(enable))
	requireAdminBirthdayEphemeral(t, response)
	require.Contains(t, response.message.Content, "72 hours")

	disable, response := newAdminBirthdayCommandEvent(t, "votekick", `{"name":"enabled","type":5,"value":false}`)
	require.NoError(t, AdminVotekickHandler(disable))
	requireAdminBirthdayEphemeral(t, response)
	require.Contains(t, response.message.Content, "Disabled")
	settings, err := model.GetGuildSettings(10)
	require.NoError(t, err)
	require.False(t, settings.VotekickEnabled)
	require.True(t, settings.VotekickAutoTimeout)
	require.Equal(t, 72, settings.VotekickNewcomerHours)
	require.Equal(t, 10, settings.VotekickActivityMessages)
	require.Equal(t, 10, settings.VotekickDurationMinutes)
	require.Equal(t, 7, settings.VotekickMinimumYes)
}
