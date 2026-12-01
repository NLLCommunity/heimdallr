package admin

import (
	"strings"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/rave"
	"github.com/NLLCommunity/heimdallr/utils"
)

var Interactions = rave.Bundle(
	adminShowAllRoute,
	adminGatekeepMessageButtonRoute,
	adminGatekeepMessageModalRoute,
	adminTargetGatekeepMessageButtonRoute,
	adminTargetGatekeepMessageModalRoute,
	adminJoinMessageButtonRoute,
	adminJoinMessageModalRoute,
	adminLeaveMessageButtonRoute,
	adminLeaveMessageModalRoute,
	adminBirthdayMessageButtonRoute,
	adminBirthdayMessageModalRoute,
	adminBanFooterButtonRoute,
	adminBanFooterModalRoute,
	Admin,
)

var (
	adminShowAllRoute               = rave.Component("/admin/show-all-button").Handle(AdminShowAllButtonHandler)
	adminGatekeepMessageButtonRoute = rave.Component("/admin/gatekeep-message/button").Handle(AdminGatekeepMessageButtonHandler)
	adminGatekeepMessageModalRoute  = rave.Modal("/admin/gatekeep-message/modal").Handle(AdminGatekeepMessageModalHandler)
	adminJoinMessageButtonRoute     = rave.Component("/admin/join-message/button").Handle(AdminJoinMessageButtonHandler)
	adminJoinMessageModalRoute      = rave.Modal("/admin/join-message/modal").Handle(AdminJoinMessageModalHandler)
	adminLeaveMessageButtonRoute    = rave.Component("/admin/leave-message/button").Handle(AdminLeaveMessageButtonHandler)
	adminLeaveMessageModalRoute     = rave.Modal("/admin/leave-message/modal").Handle(AdminLeaveMessageModalHandler)
	adminBirthdayMessageButtonRoute = rave.Component("/admin/birthday-message/button").Handle(AdminBirthdayMessageButtonHandler)
	adminBirthdayMessageModalRoute  = rave.Modal("/admin/birthday-message/modal").Handle(AdminBirthdayMessageModalHandler)
	adminBanFooterButtonRoute       = rave.Component("/admin/ban-footer/button").Handle(AdminBanFooterButtonHandler)
	adminBanFooterModalRoute        = rave.Modal("/admin/ban-footer/modal").Handle(AdminBanFooterModalHandler)
)

var Admin = rave.Slash("admin", "admin commands").
	AddContexts(discord.InteractionContextTypeGuild).
	AddIntegrationTypes(discord.ApplicationIntegrationTypeGuildInstall).
	WithDefaultMemberPermissions(discord.PermissionAdministrator).
	AddOptions(
		rave.SubCommand("info", "Show information about server configuration").
			Handle(AdminInfoHandler),

		rave.SubCommand("mod-channel", "Configure the moderator channel").
			AddOptions(
				rave.OptionChannel("channel", "The channel to set as the moderator channel").
					AddChannelTypes(discord.ChannelTypeGuildText),
				rave.OptionString("reset", "Reset the moderator channel").
					AddChoice("Reset", "reset"),
			).Handle(AdminModChannelHandler),

		rave.SubCommand("infractions", "View or set infraction-related settings").
			AddOptions(
				rave.OptionFloat("half-life", "The half-life of infractions in days (0 = no half-life)").
					WithMinValue(0.0).
					WithMaxValue(365.0),
				rave.OptionBool("notify-warned-user-join", "Whether to notify moderator channel when warned user (re)joins the server"),
				rave.OptionFloat("notify-threshold", "The minimum severity of infractions to notify on (0 = always)").
					WithMinValue(0.0).
					WithMaxValue(100.0),
				rave.OptionString("reset", "Reset a setting to its default value").
					AddChoice("Half-life", "half-life").
					AddChoice("Notify on warned user join", "notify-warned-user-join").
					AddChoice("Notify threshold", "notify-threshold").
					AddChoice("All", "all"),
			).Handle(AdminInfractionsHandler),

		rave.SubCommand("gatekeep", "View or set gatekeep-related settings").
			AddOptions(
				rave.OptionBool("enabled", "Enable or disable Gatekeep globally"),
				gatekeepSystemOption("system", "The system to edit (defaults to manual)"),
				gatekeepSystemOption("select", "Select the active Gatekeep system"),
				rave.OptionRole("pending-role", "The role to give to users pending approval"),
				rave.OptionRole("approved-role", "The role to give to approved users"),
				rave.OptionBool("use-pending-role", "Whether to give the pending role to users when they join"),
				rave.OptionString("reset", "Reset a setting to its default value").
					AddChoice("Enabled", "enabled").
					AddChoice("Pending role", "pending-role").
					AddChoice("Approved role", "approved-role").
					AddChoice("Use pending role", "use-pending-role").
					AddChoice("All", "all"),
			).Handle(AdminGatekeepHandler),

		rave.SubCommand("gatekeep-message", "View or set the Manual Gatekeep approval message").
			AddOptions(
				gatekeepSystemOption("system", "The system to edit (defaults to manual)"),
				rave.OptionString("reset", "Reset the gatekeep message to its default value").
					AddChoice("Reset", "reset"),
			).Handle(AdminGatekeepMessageHandler),

		rave.SubCommand("votekick", "View or set timed votekick settings").
			AddOptions(
				rave.OptionBool("enabled", "Allow established members to start and vote in votekicks"),
				rave.OptionBool("auto-timeout", "Time out eligible targets until the earliest kick time if the vote passes early"),
				rave.OptionInt("newcomer-hours", "Hours during which a member can be targeted after their newcomer window starts").
					WithMinValue(model.MinVotekickNewcomerHours).WithMaxValue(model.MaxVotekickNewcomerHours),
				rave.OptionInt("newcomer-messages", "Messages before the newcomer window starts (0 starts it on join)").
					WithMinValue(0).WithMaxValue(model.MaxVotekickActivityMessages),
				rave.OptionInt("vote-minutes", "Minimum voting time in minutes before a kick").
					WithMinValue(model.MinVotekickDurationMinutes).WithMaxValue(model.MaxVotekickDurationMinutes),
				rave.OptionInt("cutoff-minutes", "Maximum time in minutes for a vote to reach its threshold").
					WithMinValue(model.MinVotekickDurationMinutes).WithMaxValue(model.MaxVotekickDurationMinutes),
				rave.OptionInt("minimum-yes", "Minimum Yes votes required in addition to two-thirds support").
					WithMinValue(model.MinVotekickMinimumYes).WithMaxValue(model.MaxVotekickMinimumYes),
			).Handle(AdminVotekickHandler),

		rave.SubCommand("join-leave", "View or set join/leave-related settings").
			AddOptions(
				rave.OptionBool("join-enabled", "Whether to enable join messages"),
				rave.OptionBool("leave-enabled", "Whether to enable leave messages"),
				rave.OptionChannel("channel", "The channel to send join and leave messages").
					AddChannelTypes(discord.ChannelTypeGuildText),
				rave.OptionString("reset", "Reset a setting to its default value").
					AddChoice("Join enabled", "join-enabled").
					AddChoice("Leave enabled", "leave-enabled").
					AddChoice("Channel", "channel").
					AddChoice("All", "all"),
			).Handle(AdminJoinLeaveHandler),

		rave.SubCommand("join-message", "View or set the join message").
			AddOptions(
				rave.OptionString("reset", "Reset the message to its default value.").
					AddChoice("Reset", "reset"),
			).Handle(AdminJoinMessageHandler),
		rave.SubCommand("leave-message", "View or set the leave message").
			AddOptions(
				rave.OptionString("reset", "Reset the message to its default value.").
					AddChoice("Reset", "reset"),
			).Handle(AdminLeaveMessageHandler),

		rave.SubCommand("birthday", "View or set birthday announcement settings").
			AddOptions(
				rave.OptionBool("enabled", "Whether to enable birthday announcements"),
				rave.OptionChannel("channel", "The channel for birthday announcements").
					AddChannelTypes(discord.ChannelTypeGuildText),
				rave.OptionString("time", "Announcement time in the configured timezone").
					Autocomplete(BirthdayTimeAutocomplete),
				rave.OptionString("timezone", "Canonical IANA timezone").
					Autocomplete(BirthdayTimezoneAutocomplete),
				rave.OptionString("reset", "Reset a birthday setting to its default").
					AddChoice("Enabled", "enabled").
					AddChoice("Channel", "channel").
					AddChoice("Time", "time").
					AddChoice("Timezone", "timezone").
					AddChoice("All", "all"),
			).Handle(AdminBirthdayHandler),

		rave.SubCommand("birthday-message", "View or set the birthday announcement message").
			AddOptions(
				rave.OptionString("reset", "Reset the message to its default value").
					AddChoice("Reset", "reset"),
			).Handle(AdminBirthdayMessageHandler),

		rave.SubCommand("anti-spam", "View or set anti-spam settings").
			AddOptions(
				rave.OptionBool("enabled", "Whether to enable the anti-spam system"),
				rave.OptionInt("count", "The number of messages allowed before Heimdallr takes action (within the cooldown period)").
					WithMinValue(1).
					WithMaxValue(15),
				rave.OptionInt("cooldown", "The time in seconds to wait before resetting the message count").
					WithMinValue(1).
					WithMaxValue(60),
				rave.OptionInt("timeout", "The time in minutes to timeout a user who has exceeded the message count").
					WithMinValue(1).
					WithMaxValue(10080), // 7 days
				rave.OptionString("reset", "Reset a setting to its default value").
					AddChoice("Enabled", "enabled").
					AddChoice("Count", "count").
					AddChoice("Cooldown", "cooldown").
					AddChoice("Timeout", "timeout").
					AddChoice("All", "all"),
			).Handle(AdminAntiSpamHandler),

		rave.SubCommand("ban-footer", "View or set the ban footer message").
			AddOptions(
				rave.OptionBool("always-send", "Whether to always send the footer, even if there is no ban message."),
				rave.OptionString("reset", "Reset the message to its default value.").
					AddChoice("Reset", "reset"),
			).Handle(AdminBanFooterHandler),

		rave.SubCommand("posts", "View or set posts-related settings").
			AddOptions(
				rave.OptionRole("mod-role", "Role allowed to manage posts in the dashboard (admins always have access)."),
				rave.OptionString("reset", "Reset a setting to its default value").
					AddChoice("Mod role", "mod-role").
					AddChoice("All", "all"),
			).Handle(AdminPostsHandler),

		rave.SubCommand("audit-log", "View or set audit log settings").
			AddOptions(
				rave.OptionBool("enabled", "Whether to record audit log events for this guild."),
				rave.OptionInt("message-retention", "Override message-event retention in days. 0 = forever (only if bot ceiling is 0).").
					WithMinValue(0),
				rave.OptionInt("member-retention", "Override member-event retention in days. 0 = forever (only if bot ceiling is 0).").
					WithMinValue(0),
				rave.OptionInt("guild-retention", "Override guild-event retention in days. 0 = forever (only if bot ceiling is 0).").
					WithMinValue(0),
				rave.OptionString("reset", "Reset a setting to use the bot-operator default.").
					AddChoice("Enabled", "enabled").
					AddChoice("Message retention", "message-retention").
					AddChoice("Member retention", "member-retention").
					AddChoice("Guild retention", "guild-retention").
					AddChoice("All", "all"),
			).Handle(AdminAuditLogHandler),
	)

func AdminInfoHandler(e *handler.CommandEvent) error {
	utils.LogInteraction("admin", e)

	guild, inGuild := e.Guild()
	if !inGuild {
		return nil
	}

	settings, err := model.GetGuildSettings(guild.ID)
	if err != nil {
		return err
	}

	// Each *Info helper returns a self-contained Markdown chunk. When
	// concatenated as a single message body, the assembled result blew
	// past Discord's 2000-char content limit and made /admin info
	// unusable. Render each section as its own embed instead: embed
	// bodies have a 4096-char description cap and a 6000-char total
	// across all embeds in one message, which gives the seven sections
	// comfortable headroom.
	//
	// Titles are passed explicitly here rather than parsed out of the
	// helper output — two helpers (mod_channel, infractions) don't lead
	// with a "## Title" line, and threading a title through the existing
	// Markdown returns would also change the standalone subcommand
	// views, which we're deliberately leaving alone.
	embeds := []discord.Embed{
		sectionEmbed("Moderator channel", modChannelInfo(settings)),
		sectionEmbed("Infractions", infractionInfo(settings)),
		sectionEmbed("Gatekeep", gatekeepInfo(settings)),
		sectionEmbed("Votekick", votekickInfo(settings)),
		sectionEmbed("Join/Leave", joinLeaveInfo(settings)),
		sectionEmbed("Birthday", birthdayInfo(settings)),
		sectionEmbed("Anti-spam", antiSpamInfo(settings)),
		sectionEmbed("Posts", postsInfo(settings)),
		sectionEmbed("Audit log", auditLogInfo(settings)),
	}

	return e.CreateMessage(
		discord.NewMessageCreate().
			WithEphemeral(true).
			WithAllowedMentions(&discord.AllowedMentions{}).
			WithEmbeds(embeds...).
			AddActionRow(discord.NewPrimaryButton("Display for everyone", adminShowAllRoute.StaticCustomID())),
	)
}

// sectionEmbed converts a single *Info helper's Markdown output into an
// embed with the caller-supplied title. If the body itself begins with a
// "## Section heading" line (most helpers do), that line is stripped so
// the heading isn't rendered twice — once in the embed title bar and
// once at the top of the description.
func sectionEmbed(title, rendered string) discord.Embed {
	body := strings.TrimSpace(rendered)
	if rest, ok := strings.CutPrefix(body, "## "); ok {
		if idx := strings.Index(rest, "\n"); idx >= 0 {
			body = strings.TrimSpace(rest[idx+1:])
		} else {
			body = ""
		}
	}
	return discord.Embed{Title: title, Description: body}
}

func AdminShowAllButtonHandler(e *handler.ComponentEvent) error {
	utils.LogInteraction("admin", e)

	return e.CreateMessage(
		discord.NewMessageCreate().
			WithContent(e.Message.Content).
			WithEmbeds(e.Message.Embeds...).
			WithAllowedMentions(&discord.AllowedMentions{}),
	)
}

func messageModal(customID, title, contents string) discord.ModalCreate {
	return discord.NewModalCreate(customID, title).
		AddLabel(title, discord.NewParagraphTextInput("message").WithValue(contents))
}
