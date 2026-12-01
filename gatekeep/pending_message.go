package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

const MaxPendingMessageLength = 2000

type pendingMessagePartials struct{}

func (pendingMessagePartials) Get(string) (string, error) {
	return "", errors.New("partials are unavailable in pending message templates")
}

func RenderPendingMessage(template string, data utils.MessageTemplateData) (string, error) {
	return mustache.RenderPartialsRaw(template, pendingMessagePartials{}, true, data)
}

func (s Service) notifyReviewMessages(ctx context.Context, guild discord.Guild, channel snowflake.ID, record model.GatekeepAdmission, pendingRoleReady bool) error {
	var reviewErr error
	if record.System == model.GatekeepConditional || record.VotekickVoteID != 0 {
		reviewErr = s.notifyReview(ctx, channel, record)
	}
	if record.System != model.GatekeepConditional || record.VotekickVoteID != 0 || !pendingRoleReady ||
		record.PendingMessageChannel == 0 || record.PendingMessage == "" ||
		record.PendingMemberMessage != "" || record.JoinedAt.IsZero() || record.PendingRole == 0 || s.Members == nil ||
		errors.Is(ctx.Err(), context.Canceled) {
		return reviewErr
	}

	// The optional member send has its own bounded budget after the moderator notice.
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	member, err := s.Members.Member(sendCtx, record.GuildID, record.UserID)
	if err != nil {
		return errors.Join(reviewErr, fmt.Errorf("could not verify Gatekeep pending membership: %w", err))
	}
	if member == nil || member.User.ID != record.UserID || (member.GuildID != 0 && member.GuildID != record.GuildID) ||
		!sameDiscordJoinTime(membershipTime(*member), record.JoinedAt) ||
		!hasRole(*member, record.PendingRole) {
		return reviewErr
	}
	return errors.Join(reviewErr, s.notifyPendingMember(sendCtx, guild, *member, record))
}

func (s Service) notifyPendingMember(ctx context.Context, guild discord.Guild, member discord.Member, record model.GatekeepAdmission) error {
	content, err := RenderPendingMessage(record.PendingMessage, utils.NewMessageTemplateData(member, guild))
	if err != nil || utf8.RuneCountInString(content) > MaxPendingMessageLength {
		if err == nil {
			err = errors.New("rendered pending message exceeds the Discord message limit")
		}
		_, storeErr := s.Store.ChangePendingMemberMessage(record, "", model.NotificationFailed)
		return errors.Join(fmt.Errorf("could not render Gatekeep pending message: %w", err), storeErr)
	}
	if strings.TrimSpace(content) == "" {
		_, err := s.Store.ChangePendingMemberMessage(record, "", model.NotificationSkipped)
		return err
	}

	// Claim delivery before contacting Discord so the membership gets one attempt.
	claimed, err := s.Store.ChangePendingMemberMessage(record, "", model.NotificationAttempted)
	if err != nil || !claimed {
		return err
	}
	err = s.Discord.Send(ctx, record.PendingMessageChannel, discord.MessageCreate{
		Content: content, AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{record.UserID}},
	})
	state := model.NotificationSent
	if err != nil {
		state = model.NotificationFailed
		err = fmt.Errorf("could not send Gatekeep pending message: %w", err)
	}
	_, storeErr := s.Store.ChangePendingMemberMessage(record, model.NotificationAttempted, state)
	return errors.Join(err, storeErr)
}
