package votekick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/task"
)

const abandonedClaimAge = 2 * time.Minute

func StartFinalizer(discord rest.Rest, botID snowflake.ID) task.Task {
	s := service{store: model.VotekickStore{DB: model.DB}, discord: discord, botID: botID}
	t := task.New("votekick-finalizer", func(ctx context.Context) {
		if err := s.process(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("could not process votekicks", "error", err)
		}
	}, nil, 5*time.Second, true)
	t.Start()
	return t
}

func (s service) process(ctx context.Context) error {
	now := time.Now().UTC()
	if err := s.store.Recover(ctx, now, now.Add(-abandonedClaimAge)); err != nil {
		return err
	}
	ids, err := s.store.Due(ctx, now)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.resolve(ctx, id); err != nil {
			slog.Warn("could not finalize votekick", "vote_id", id, "error", err)
		}
	}
	publications, err := s.store.PendingPublications(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	for _, vote := range publications {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.publishControls(ctx, vote); err != nil {
			slog.Warn("could not publish votekick controls", "vote_id", vote.ID, "error", err)
		}
	}
	timeouts, err := s.store.TimeoutCandidates(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	for _, id := range timeouts {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.tryAutoTimeout(ctx, id)
	}
	return s.deliverUpdates(ctx)
}

func (s service) resolve(ctx context.Context, id uint64) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	vote, err := s.store.Claim(ctx, id, time.Now().UTC())
	if errors.Is(err, model.ErrVotekickNotDue) {
		return nil
	}
	if err != nil {
		return err
	}

	result := s.outcome(ctx, vote)
	// Persist the result even if Discord used the request budget or shutdown
	// canceled the request. An unfinished claim is never kicked again.
	saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
	defer stop()
	return s.store.Finish(saveCtx, id, result)
}

func (s service) outcome(ctx context.Context, vote model.VotekickVote) string {
	if !vote.Passed() {
		return "The vote did not pass."
	}

	reason := fmt.Sprintf("Votekick %d passed with %d Yes and %d No", vote.ID, vote.Yes, vote.No)
	var rejection string
	// Disgo runs this after waiting for the DELETE rate limit bucket, including
	// on a retry after a 429 response.
	check := rest.WithCheck(func() bool {
		system, config, err := s.rejoinConfiguration(ctx, vote.GuildID)
		if err == nil {
			err = gatekeep.ValidateConditionalRoles(ctx, s.discord, s.botID, vote.GuildID, config.GatekeepConfiguration, true)
		}
		if err != nil {
			slog.Warn("could not verify votekick rejoin roles", "vote_id", vote.ID, "error", err)
			rejection = "The vote passed, but Heimdallr could not verify the Gatekeep roles needed to review a rejoin."
			return false
		}
		rejection = s.kickRejection(ctx, vote)
		if rejection != "" {
			return false
		}
		err = s.store.PrepareRejoin(ctx, model.VotekickRejoinHold{
			GuildID: vote.GuildID, UserID: vote.TargetID, VoteID: vote.ID, KickedJoinedAt: vote.TargetJoinedAt,
			System: system, PolicyRevision: config.Revision, GatekeepConfiguration: config.GatekeepConfiguration,
		})
		if err != nil {
			slog.Warn("could not record votekick rejoin hold", "vote_id", vote.ID, "error", err)
			rejection = "The vote passed, but Heimdallr could not record the rejoin review."
			return false
		}
		return true
	})
	err := gatekeep.Coordinate(vote.GuildID, vote.TargetID, func() error {
		err := s.discord.RemoveMember(vote.GuildID, vote.TargetID, rest.WithCtx(ctx), rest.WithReason(reason), check)
		status := discordStatus(err)
		if errors.Is(err, discord.ErrCheckFailed) || (status >= 400 && status < 500) {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), requestTimeout)
			defer cancel()
			if cleanupErr := s.store.CancelRejoin(cleanupCtx, vote.GuildID, vote.TargetID, vote.ID); cleanupErr != nil {
				slog.Warn("could not cancel votekick rejoin hold", "vote_id", vote.ID, "error", cleanupErr)
			}
		}
		return err
	})
	if errors.Is(err, discord.ErrCheckFailed) && rejection != "" {
		return rejection
	}
	if err != nil {
		slog.Warn("votekick request failed", "vote_id", vote.ID, "error", err)
		if status := discordStatus(err); status >= 400 && status < 500 {
			return "The vote passed, but Discord rejected the kick."
		}
		return "The vote passed. The kick outcome could not be confirmed."
	}
	return "The vote passed and the member was kicked. A rejoin will require moderator approval."
}

func (s service) rejoinConfiguration(ctx context.Context, guildID snowflake.ID) (model.GatekeepSystem, model.GatekeepConfig, error) {
	store := model.GatekeepStore{DB: s.store.DB.WithContext(ctx)}
	settings, err := store.Settings(guildID)
	if err != nil {
		return "", model.GatekeepConfig{}, err
	}
	system, config, err := gatekeep.ResolveConfiguration(store, settings, "")
	if err == nil && !config.HasDistinctRoles(guildID) {
		err = errors.New("distinct pending and approved Gatekeep roles are required")
	}
	return system, config, err
}

func (s service) kickRejection(ctx context.Context, vote model.VotekickVote) string {
	if _, rejection := s.targetForAction(ctx, vote); rejection != "" {
		return rejection
	}
	enabled, err := s.store.Enabled(ctx, vote.GuildID)
	if err != nil {
		slog.Warn("could not check votekick settings", "vote_id", vote.ID, "error", err)
		return "Could not verify that votekick is enabled."
	}
	if !enabled {
		return "Votekick is disabled in this server."
	}
	return ""
}

func (s service) targetForAction(ctx context.Context, vote model.VotekickVote) (*discord.Member, string) {
	activityMessages := vote.ActivityMessages
	if activityMessages > 0 {
		enabled, err := s.store.ActivityTrackingEnabled(ctx, vote.GuildID)
		if err != nil {
			slog.Warn("could not verify votekick activity setting", "vote_id", vote.ID, "error", err)
			return nil, "Could not verify that message tracking is enabled."
		}
		if !enabled {
			activityMessages = 0
		}
	}
	target, rejection, err := s.checkTarget(ctx, vote.GuildID, vote.TargetID, vote.NewcomerHours, activityMessages)
	if err != nil {
		slog.Warn("could not verify votekick target", "vote_id", vote.ID, "error", err)
	}
	if rejection != "" {
		return nil, rejection
	}
	if !vote.TargetJoinedAt.Equal(*target.JoinedAt) {
		return nil, "The target rejoined after the vote opened."
	}
	return target, ""
}

func (s service) publishResult(ctx context.Context, vote model.VotekickVote) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	_, err := s.discord.UpdateMessage(vote.ChannelID, vote.MessageID, resultMessage(vote, vote.Result), rest.WithCtx(ctx))
	switch discordStatus(err) {
	case http.StatusNotFound, http.StatusForbidden:
		// The message is gone or has become inaccessible to the bot.
	default:
		if err != nil {
			return err
		}
	}
	return nil
}
