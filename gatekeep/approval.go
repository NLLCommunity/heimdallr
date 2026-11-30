package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

type ConfigurationReader interface {
	Config(snowflake.ID, model.GatekeepSystem) (model.GatekeepConfig, []model.GatekeepRule, error)
}

type ApprovalEffects interface {
	AddRole(context.Context, snowflake.ID, snowflake.ID, snowflake.ID, string) error
	RemoveRole(context.Context, snowflake.ID, snowflake.ID, snowflake.ID, string) error
	Send(context.Context, snowflake.ID, discord.MessageCreate) error
	EmojiMap(snowflake.ID) map[string]discord.Emoji
}

type DiscordEffects struct{ Client *bot.Client }

func (d DiscordEffects) AddRole(ctx context.Context, guild, user, role snowflake.ID, reason string) error {
	return d.Client.Rest.AddMemberRole(guild, user, role, rest.WithCtx(ctx), rest.WithReason(reason))
}

func (d DiscordEffects) RemoveRole(ctx context.Context, guild, user, role snowflake.ID, reason string) error {
	return d.Client.Rest.RemoveMemberRole(guild, user, role, rest.WithCtx(ctx), rest.WithReason(reason))
}

func (d DiscordEffects) Send(ctx context.Context, channel snowflake.ID, message discord.MessageCreate) error {
	_, err := d.Client.Rest.CreateMessage(channel, message, rest.WithCtx(ctx))
	return err
}

func (d DiscordEffects) EmojiMap(guild snowflake.ID) map[string]discord.Emoji {
	return utils.BuildEmojiMap(d.Client, guild)
}

type ApprovalActor struct {
	Moderator discord.User
	Automatic bool
}

type ApprovalOperations struct{ Discord ApprovalEffects }

var (
	ErrWelcomeUnset   = errors.New("no welcome message is configured")
	ErrWelcomeChannel = errors.New("no Join/Leave or system channel is configured for the welcome message")
)

type ApprovalRoleState string

const (
	ApprovalRoleFailed           ApprovalRoleState = "approved_role_failed"
	ApprovalPendingRemovalFailed ApprovalRoleState = "pending_removal_failed"
	ApprovalRolesComplete        ApprovalRoleState = "roles_complete"
)

type RoleOutcome struct {
	State ApprovalRoleState
	Err   error
}

type MessageOutcome struct {
	State model.GatekeepNotificationStatus
	Err   error
}

func (a ApprovalActor) reason() string {
	if a.Automatic {
		return "Gatekeep approved automatically"
	}
	return fmt.Sprintf("Gatekeep approved by: %s (%s)", a.Moderator.Username, a.Moderator.ID)
}

func (a ApprovalActor) attribution() string {
	if a.Automatic {
		return "-# Approved automatically by Gatekeep"
	}
	return "-# Approved by " + a.Moderator.Mention()
}

func (o ApprovalOperations) ApplyRoles(ctx context.Context, guild snowflake.ID, member discord.Member, config model.GatekeepConfiguration, actor ApprovalActor) RoleOutcome {
	reason := actor.reason()
	if config.ApprovedRole != 0 && !slices.Contains(member.RoleIDs, config.ApprovedRole) {
		if err := o.Discord.AddRole(ctx, guild, member.User.ID, config.ApprovedRole, reason); err != nil {
			return RoleOutcome{ApprovalRoleFailed, fmt.Errorf("add approved role: %w", err)}
		}
	}
	if config.PendingRole != 0 && slices.Contains(member.RoleIDs, config.PendingRole) {
		if err := o.Discord.RemoveRole(ctx, guild, member.User.ID, config.PendingRole, reason); err != nil {
			return RoleOutcome{ApprovalPendingRemovalFailed, fmt.Errorf("remove pending role: %w", err)}
		}
	}
	return RoleOutcome{State: ApprovalRolesComplete}
}

func (o ApprovalOperations) SendWelcome(ctx context.Context, guild discord.Guild, member discord.Member, settings model.GuildSettings, config model.GatekeepConfiguration, actor ApprovalActor) MessageOutcome {
	hasV2 := config.ApprovedMessageV2 && config.ApprovedMessageV2JSON != ""
	if !hasV2 && config.ApprovedMessage == "" {
		return MessageOutcome{model.NotificationSkipped, ErrWelcomeUnset}
	}
	channel := settings.JoinLeaveChannel
	if channel == 0 && guild.SystemChannelID != nil {
		channel = *guild.SystemChannelID
	}
	if channel == 0 {
		return MessageOutcome{model.NotificationSkipped, ErrWelcomeChannel}
	}
	attribution := actor.attribution()
	template := utils.NewMessageTemplateData(member, guild)
	message := discord.MessageCreate{AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{member.User.ID}}}
	if hasV2 {
		components, err := utils.BuildV2Message(config.ApprovedMessageV2JSON, template, o.Discord.EmojiMap(guild.ID))
		if err != nil {
			return MessageOutcome{model.NotificationFailed, err}
		}
		message.Flags = discord.MessageFlagIsComponentsV2
		message.Components = append(components, discord.NewTextDisplay(attribution))
	} else {
		content, err := mustache.RenderRaw(config.ApprovedMessage, true, template)
		if err != nil {
			return MessageOutcome{model.NotificationFailed, err}
		}
		message.Content = content + "\n\n" + attribution
	}
	if err := o.Discord.Send(ctx, channel, message); err != nil {
		return MessageOutcome{model.NotificationFailed, err}
	}
	return MessageOutcome{State: model.NotificationSent}
}

func ResolveConfiguration(store ConfigurationReader, settings model.GuildSettings, target model.GatekeepSystem) (model.GatekeepSystem, model.GatekeepConfig, error) {
	if target == "" {
		target = settings.GatekeepSystem
	}
	system, err := model.ResolveGatekeepSystem(target)
	if err != nil {
		return "", model.GatekeepConfig{}, err
	}
	configuration, _, err := store.Config(settings.GuildID, system)
	return system, configuration, err
}
