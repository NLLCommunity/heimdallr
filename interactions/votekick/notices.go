package votekick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

func (s service) deliverUpdates(ctx context.Context) error {
	now := time.Now().UTC()
	votes, err := s.store.PendingDeliveries(ctx, now)
	if err != nil {
		return err
	}
	for _, vote := range votes {
		if err := ctx.Err(); err != nil {
			return err
		}
		if (vote.OpeningNoticePending || vote.ClosingNoticePending) && (vote.NoticeRetryAt == nil || !vote.NoticeRetryAt.After(now)) {
			if err := s.deliverNotices(ctx, vote); err != nil {
				slog.Warn("could not deliver votekick moderator notices", "vote_id", vote.ID, "error", err)
			}
		}
		if vote.Closed() && !vote.ResultPublished {
			if err := s.publishResult(ctx, vote); err != nil {
				slog.Warn("could not publish votekick result", "vote_id", vote.ID, "error", err)
			} else if err := s.store.SaveDeliveries(ctx, vote.ID, model.VotekickDeliveries{PublicResult: true}); err != nil {
				slog.Warn("could not save votekick result delivery", "vote_id", vote.ID, "error", err)
			}
		}
	}
	return nil
}

func (s service) deliverNotices(ctx context.Context, vote model.VotekickVote) error {
	channel, err := s.store.ModeratorChannel(ctx, vote.GuildID)
	if err != nil {
		return err
	}
	if vote.OpeningNoticePending {
		if err := s.notifyModerators(ctx, vote, channel, false); err != nil {
			return errors.Join(err, s.store.DelayNotices(ctx, vote.ID, time.Now().Add(time.Minute)))
		}
		if err := s.store.SaveDeliveries(ctx, vote.ID, model.VotekickDeliveries{OpeningNotice: true}); err != nil {
			return err
		}
	}
	if vote.ClosingNoticePending {
		if err := s.notifyModerators(ctx, vote, channel, true); err != nil {
			return errors.Join(err, s.store.DelayNotices(ctx, vote.ID, time.Now().Add(time.Minute)))
		}
		return s.store.SaveDeliveries(ctx, vote.ID, model.VotekickDeliveries{ClosingNotice: true})
	}
	return nil
}

func (s service) notifyModerators(ctx context.Context, vote model.VotekickVote, channel snowflake.ID, closed bool) error {
	if channel == 0 {
		return nil
	}
	link := fmt.Sprintf("<https://discord.com/channels/%s/%s/%s>", vote.GuildID, vote.ChannelID, vote.MessageID)
	phase := "o"
	content := fmt.Sprintf("**Votekick opened for <@%s>**\nEarliest kick <t:%d:f> · Cutoff <t:%d:f> (%s)",
		vote.TargetID, vote.EarliestKick().Unix(), vote.Deadline.Unix(), link)
	if closed {
		phase = "c"
		content = fmt.Sprintf("**Votekick closed for <@%s>**\n%d Yes · %d No\n%s\n%s", vote.TargetID, vote.Yes, vote.No, vote.Result, link)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	_, err := s.discord.CreateMessage(channel, discord.NewMessageCreate().
		WithContent(content).
		WithAllowedMentions(&discord.AllowedMentions{}).
		WithNonce(fmt.Sprintf("vk%d%s", vote.ID, phase)).
		WithEnforceNonce(true), rest.WithCtx(ctx))
	if err != nil {
		return fmt.Errorf("post to moderator channel %s: %w", channel, err)
	}
	return nil
}
