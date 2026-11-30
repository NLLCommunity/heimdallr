package votekick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"

	"github.com/NLLCommunity/heimdallr/model"
)

func (s service) tryAutoTimeout(ctx context.Context, id uint64) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	vote, err := s.store.PendingAutoTimeout(ctx, id, time.Now().UTC())
	if errors.Is(err, model.ErrVotekickTimeoutIneligible) {
		return
	}
	if err != nil {
		slog.Warn("could not check pending votekick timeout", "vote_id", id, "error", err)
		return
	}

	until := vote.EarliestKick()
	ctx, stop := context.WithDeadline(ctx, until)
	defer stop()
	claimed := false
	check := rest.WithCheck(func() bool {
		member, rejection := s.targetForAction(ctx, vote)
		if rejection != "" || (member.CommunicationDisabledUntil != nil && member.CommunicationDisabledUntil.After(time.Now())) {
			return false
		}
		now := time.Now().UTC()
		var err error
		if claimed {
			err = s.store.RecheckAutoTimeout(ctx, id, now)
		} else {
			err = s.store.ClaimAutoTimeout(ctx, id, now)
			claimed = err == nil
		}
		if err != nil && !errors.Is(err, model.ErrVotekickTimeoutIneligible) {
			slog.Warn("could not recheck votekick timeout", "vote_id", id, "error", err)
		}
		return err == nil
	})
	_, err = s.discord.UpdateMember(vote.GuildID, vote.TargetID, discord.MemberUpdate{
		CommunicationDisabledUntil: omit.NewPtr(until),
	}, rest.WithCtx(ctx), rest.WithReason(fmt.Sprintf("Votekick %d reached the threshold before its deadline", id)), check)
	if err != nil && !errors.Is(err, discord.ErrCheckFailed) {
		slog.Warn("could not apply votekick timeout", "vote_id", id, "error", err)
	}
}
