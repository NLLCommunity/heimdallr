package votekick

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

const (
	unavailable       = "Vote kick is unavailable in this server."
	unavailableBallot = "That vote-kick ballot is unavailable to you."
	ineligibleTarget  = "That member is no longer eligible for a vote kick."
)

type service struct {
	ballots *ballotStore
	now     func() time.Time
}

func newService(now func() time.Time) *service {
	return &service{ballots: newBallotStore(), now: now}
}

func votingSettings(guildID snowflake.ID) (model.VotekickSettings, string) {
	settings, err := model.GetVotekickSettings(guildID)
	if err != nil {
		slog.Error("failed to load votekick settings", "guild_id", guildID, "error", err)
		return settings, unavailable
	}
	if !settings.Enabled {
		return settings, unavailable
	}
	return settings, ""
}

func currentVoter(api rest.Rest, guildID, userID snowflake.ID) (*discord.Member, model.VotekickSettings, string) {
	if settings, problem := votingSettings(guildID); problem != "" {
		return nil, settings, problem
	}
	member, _ := currentMember(api, guildID, userID)
	settings, problem := votingSettings(guildID)
	return member, settings, problem
}

func (s *service) list(api rest.Rest, guildID, userID snowflake.ID) ([]ballot, string) {
	member, settings, problem := currentVoter(api, guildID, userID)
	if problem != "" {
		return nil, problem
	}
	return s.ballots.list(settings, member, s.now()), ""
}

func (s *service) open(api rest.Rest, guildID, userID, targetID snowflake.ID) (ballot, string) {
	opener, settings, problem := currentVoter(api, guildID, userID)
	if problem != "" {
		return ballot{}, problem
	}

	// Existing ballots use their opening window, just like listing and voting.
	for _, b := range s.ballots.list(settings, opener, s.now()) {
		if b.targetID == targetID {
			return b, ""
		}
	}

	const openerIneligible = "You are not eligible to open a vote kick for that member."
	if !voterEligible(opener, guildID, targetID, s.now(), settings.NewcomerWindow()) {
		return ballot{}, openerIneligible
	}

	target, _ := currentTarget(api, guildID, targetID)
	if target == nil {
		return ballot{}, "That member is not eligible for a vote kick."
	}

	settings, problem = votingSettings(guildID)
	if problem != "" {
		return ballot{}, problem
	}
	now := s.now()
	if !voterEligible(opener, guildID, targetID, now, settings.NewcomerWindow()) {
		return ballot{}, openerIneligible
	}
	if !isNewcomer(guildID, target, now, settings.NewcomerWindow()) {
		return ballot{}, "That member is not eligible for a vote kick."
	}
	b, created, active := s.ballots.reserve(settings, targetID, userID, now)
	if !created {
		if active && b.allows(opener) {
			return b, ""
		}
		return ballot{}, unavailableBallot
	}

	notice, err := notifyModerators(api, b)
	if err != nil {
		s.ballots.close(b.id)
		slog.Warn("failed to send votekick opening notice", "guild_id", guildID, "target_id", targetID, "error", err)
		return ballot{}, "The vote could not open because the moderator channel could not be notified."
	}
	opener, _ = currentMember(api, guildID, b.openerID)
	if !b.allows(opener) {
		s.ballots.close(b.id)
		notice.cancel(api, b)
		return ballot{}, openerIneligible
	}
	settings, problem = votingSettings(guildID)
	if problem != "" || !s.ballots.activate(settings, b.id, notice, s.now()) {
		s.ballots.close(b.id)
		notice.cancel(api, b)
		return ballot{}, unavailable
	}
	notice.update(api, b, []snowflake.ID{b.openerID})
	return b, ""
}

func currentTarget(api rest.Rest, guildID, userID snowflake.ID, opts ...rest.RequestOpt) (member *discord.Member, departed bool) {
	guild, err := api.GetGuild(guildID, false, opts...)
	if err != nil {
		slog.Warn("could not verify votekick target protections", "guild_id", guildID, "error", err)
		return nil, false
	}
	target, departed := currentMember(api, guildID, userID, opts...)
	if !targetUnprotected(guild, target) {
		return nil, departed
	}
	return target, false
}

func isNewcomer(guildID snowflake.ID, target *discord.Member, now time.Time, window time.Duration) bool {
	eligible, err := model.IsVotekickNewcomer(guildID, target.User.ID, *target.JoinedAt, now, window)
	if err != nil {
		slog.Error("failed to verify votekick target eligibility", "guild_id", guildID, "target_id", target.User.ID, "error", err)
		return false
	}
	return eligible
}

func (s *service) vote(api rest.Rest, guildID, userID snowflake.ID, id string) string {
	member, settings, problem := currentVoter(api, guildID, userID)
	if problem != "" {
		return problem
	}

	result := s.ballots.cast(settings, id, member, s.now())
	var response string
	switch result.status {
	case voteRecorded:
		response = "Your vote was recorded."
	case voteDuplicate:
		return "You already voted on this ballot."
	case voteClaimed:
		reason := result.notice.kickReason(guildID, result.voterIDs)
		response = s.kick(api, result.ballot, reason)
	default:
		return unavailableBallot
	}
	result.notice.update(api, result.ballot, result.voterIDs)
	return response
}

func (s *service) kick(api rest.Rest, b ballot, reason string) string {
	defer s.ballots.close(b.id)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Disgo runs this check after it obtains the DELETE rate-limit bucket.
	// Membership reads use separate GET buckets. Refuse a second dispatch
	// if the client tries to retry a rate-limited removal.
	var blocked string
	var attempted, departed bool
	check := rest.WithCheck(func() bool {
		if attempted {
			return false
		}
		blocked, departed = s.checkKick(api, b, rest.WithCtx(ctx))
		attempted = blocked == "" && !departed
		return attempted
	})
	err := api.RemoveMember(b.guildID, b.targetID, rest.WithReason(reason), rest.WithCtx(ctx), check)
	if blocked != "" {
		return blocked
	}
	// The target can leave between the final membership check and DELETE.
	// Only Discord's explicit Unknown Member response confirms a departure.
	departed = departed || (attempted && rest.IsJSONErrorCode(err, rest.JSONErrorCodeUnknownMember))
	if err != nil && !departed {
		slog.Warn("Discord rejected votekick removal", "guild_id", b.guildID, "target_id", b.targetID, "error", err)
		return "The vote passed, but Discord could not kick the member."
	}
	if err := model.RecordGatekeepKick(b.guildID, b.targetID, s.now()); err != nil {
		slog.Error("failed to record passed votekick", "guild_id", b.guildID, "target_id", b.targetID, "error", err)
		if departed {
			return "The vote passed, but the member had already left and Gatekeep could not record the kick."
		}
	}
	if departed {
		return "The vote passed. The member had already left, so the kick was recorded for Gatekeep."
	}
	return fmt.Sprintf("The vote passed and <@%s> was kicked.", b.targetID)
}

func (s *service) checkKick(api rest.Rest, b ballot, requestOpt rest.RequestOpt) (blocked string, departed bool) {
	target, departed := currentTarget(api, b.guildID, b.targetID, requestOpt)
	if !departed && (target == nil || !isNewcomer(b.guildID, target, s.now(), b.window)) {
		return ineligibleTarget, false
	}
	settings, problem := votingSettings(b.guildID)
	if problem != "" || settings.DisableGeneration != b.disableGeneration {
		return unavailable, false
	}
	return "", departed
}
