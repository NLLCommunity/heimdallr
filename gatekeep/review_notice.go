package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

var (
	ErrReviewChannel            = errors.New("review is pending, but no moderator channel is configured for Gatekeep")
	ErrReviewDeliveryUncertain  = errors.New("delivery of the previous Gatekeep review notification could not be confirmed")
	ErrWelcomeDeliveryUncertain = errors.New("delivery of the previous Gatekeep welcome could not be confirmed")
)

func (s Service) notifyReview(ctx context.Context, channel snowflake.ID, record model.GatekeepAdmission) error {
	if record.ReviewMessage == model.NotificationAttempted {
		return ErrReviewDeliveryUncertain
	}
	if record.ReviewMessage != "" {
		return nil
	}
	if channel == 0 {
		record.ReviewMessage = model.NotificationSkipped
		return errors.Join(ErrReviewChannel, s.Store.UpdateAdmission(record))
	}
	record.ReviewMessage = model.NotificationAttempted
	if err := s.Store.UpdateAdmission(record); err != nil {
		return err
	}
	intro := fmt.Sprintf("**Gatekeep review required for <@%s>.** Use `/approve user:%s` to review and approve this member", record.UserID, record.UserID)
	var sendErr error
	for _, text := range ReviewReasonMessages(intro, record.Reasons, record.OperationalError) {
		sendErr = s.Discord.Send(ctx, channel, discord.MessageCreate{
			Content: text, AllowedMentions: &discord.AllowedMentions{},
		})
		if sendErr != nil {
			break
		}
	}
	record.ReviewMessage = model.NotificationSent
	if sendErr != nil {
		record.ReviewMessage = model.NotificationFailed
		sendErr = fmt.Errorf("could not send Gatekeep review notification: %w", sendErr)
	}
	return errors.Join(sendErr, s.Store.UpdateAdmission(record))
}

// ReviewReasonMessages formats stored reasons as safe Discord content.
func ReviewReasonMessages(intro string, reasons []model.GatekeepReason, operational string) []string {
	var text strings.Builder
	text.WriteString(intro)
	for _, reason := range reasons {
		line := reason.RuleName
		if reason.Error != "" {
			if line != "" {
				line += ": "
			}
			line += reason.Error
		}
		if line != "" {
			text.WriteString("\n- " + wrapReviewLine(escapeReviewText(line)))
		}
	}
	if operational != "" {
		text.WriteString("\n- " + wrapReviewLine(escapeReviewText(operational)))
	}
	return utils.SplitStringToLengthByLine(text.String(), 1950)
}

var reviewEscapes = strings.NewReplacer(
	"\\", `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`,
	"[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`, "@", "@\u200b",
)

func escapeReviewText(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}
		return r
	}, value)
	return reviewEscapes.Replace(value)
}

func wrapReviewLine(line string) string {
	var out strings.Builder
	start := 0
	for i := range line {
		if i-start >= 1700 {
			out.WriteString(line[start:i] + "\n")
			start = i
		}
	}
	out.WriteString(line[start:])
	return out.String()
}
