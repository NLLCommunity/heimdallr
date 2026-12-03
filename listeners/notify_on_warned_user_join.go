package listeners

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

func sendModeratorJoinAlert(e *events.GenericGuildMember, failedChecks []string) {
	guildSettings, err := model.GetGuildSettings(e.GuildID)
	if err != nil {
		slog.Warn("failed to load moderator join alert settings", "guild_id", e.GuildID, "error", err)
		return
	}

	var details []string
	if guildSettings.NotifyOnWarnedUserJoin {
		const threshold = 1.0
		score, err := model.GetUserTotalInfractionWeight(e.GuildID, e.Member.User.ID, guildSettings.InfractionHalfLifeDays)
		if err != nil {
			slog.Warn("failed to load infraction score for join alert", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
		} else if score >= threshold {
			details = append(details, fmt.Sprintf("Infraction severity score %.2f (alert threshold %.1f).", score, threshold))
		}
	}
	status := "joined the server."
	if len(failedChecks) != 0 {
		status = "entered manual review."
		details = append(details, "Failed checks: "+gatekeep.RuleLabels(failedChecks))
	}
	if len(details) == 0 {
		return
	}

	content := e.Member.Mention() + " " + status + "\n" + strings.Join(details, "\n")
	if err := deliverModeratorJoinAlert(e, guildSettings.ModeratorChannel, content); err != nil {
		slog.Warn("failed to send moderator join alert", "guild_id", e.GuildID, "user_id", e.Member.User.ID, "error", err)
	}
}

func deliverModeratorJoinAlert(e *events.GenericGuildMember, channel snowflake.ID, content string) error {
	if channel == 0 {
		guild, err := e.Client().Rest.GetGuild(e.GuildID, false)
		if err != nil {
			return err
		}
		dm, err := e.Client().Rest.CreateDMChannel(guild.OwnerID)
		if err != nil {
			return err
		}
		channel = dm.ID()
		content += "\n(as the moderator channel has not been set, this message was sent you as the owner of the server)"
	}
	_, err := e.Client().Rest.CreateMessage(channel, discord.MessageCreate{
		Content:         content,
		AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{e.Member.User.ID}},
	})
	return err
}
