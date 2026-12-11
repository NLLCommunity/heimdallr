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

func (s *service) list(api rest.Rest, guildID, userID snowflake.ID) ([]ballot, string) {
	settings, problem := votingSettings(guildID)
	if problem != "" {
		return nil, problem
	}
	member := currentMember(api, guildID, userID)
	settings, problem = votingSettings(guildID)
	if problem != "" {
		return nil, problem
	}
	return s.ballots.list(settings, member, s.now()), ""
}

func (s *service) open(api rest.Rest, guildID, userID, targetID snowflake.ID) (ballot, string) {
	settings, problem := votingSettings(guildID)
	if problem != "" {
		return ballot{}, problem
	}

	opener := currentMember(api, guildID, userID)
	const openerIneligible = "You are not eligible to open a vote kick for that member."
	if !voterEligible(opener, guildID, targetID, s.now(), settings.NewcomerWindow()) {
		return ballot{}, openerIneligible
	}

	target := currentTarget(api, guildID, targetID)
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
	b, created, active := s.ballots.reserve(settings, targetID, userID, *target.JoinedAt, now)
	if !created {
		if active && b.allows(opener) {
			return b, ""
		}
		return ballot{}, unavailableBallot
	}

	if err := notifyModerators(api, b); err != nil {
		s.ballots.close(b.id)
		slog.Warn("failed to send votekick opening notice", "guild_id", guildID, "target_id", targetID, "error", err)
		return ballot{}, "The vote could not open because the moderator channel could not be notified."
	}
	if !b.allows(currentMember(api, guildID, b.openerID)) {
		s.ballots.close(b.id)
		return ballot{}, openerIneligible
	}
	settings, problem = votingSettings(guildID)
	if problem != "" || !s.ballots.activate(settings, b.id, s.now()) {
		s.ballots.close(b.id)
		return ballot{}, unavailable
	}
	return b, ""
}

func currentTarget(api rest.Rest, guildID, userID snowflake.ID, opts ...rest.RequestOpt) *discord.Member {
	guild, err := api.GetGuild(guildID, false, opts...)
	if err != nil {
		slog.Warn("could not verify votekick target protections", "guild_id", guildID, "error", err)
		return nil
	}
	target := currentMember(api, guildID, userID, opts...)
	if !targetUnprotected(guild, target) {
		return nil
	}
	return target
}

func isNewcomer(guildID snowflake.ID, target *discord.Member, now time.Time, window time.Duration) bool {
	eligible, err := model.IsVotekickNewcomer(guildID, target.User.ID, *target.JoinedAt, now, window)
	if err != nil {
		slog.Error("failed to verify votekick target eligibility", "guild_id", guildID, "target_id", target.User.ID, "error", err)
		return false
	}
	return eligible
}

func notifyModerators(api rest.Rest, b ballot) error {
	settings, err := model.GetGuildSettings(b.guildID)
	if err != nil {
		return err
	}
	if settings.ModeratorChannel == 0 {
		return fmt.Errorf("no moderator channel is configured")
	}

	channel, err := api.GetChannel(settings.ModeratorChannel)
	if err != nil {
		return err
	}
	guildChannel, ok := channel.(discord.GuildChannel)
	if !ok || guildChannel.GuildID() != b.guildID ||
		(channel.Type() != discord.ChannelTypeGuildText && channel.Type() != discord.ChannelTypeGuildNews) {
		return fmt.Errorf("configured moderator channel is not a text channel in this guild")
	}

	_, err = api.CreateMessage(settings.ModeratorChannel, discord.NewMessageCreate().
		WithContentf("Vote kick opened for <@%s> by <@%s>. Voting ends <t:%d:F>.",
			b.targetID, b.openerID, b.expiresAt.Unix()).
		WithAllowedMentions(noMentions()))
	return err
}

func (s *service) vote(api rest.Rest, guildID, userID snowflake.ID, id string) string {
	_, problem := votingSettings(guildID)
	if problem != "" {
		return problem
	}
	member := currentMember(api, guildID, userID)
	settings, problem := votingSettings(guildID)
	if problem != "" {
		return problem
	}

	result := s.ballots.cast(settings, id, member, s.now())
	switch result.status {
	case voteRecorded:
		return "Your vote was recorded."
	case voteDuplicate:
		return "You already voted on this ballot."
	case voteClaimed:
		return s.kick(api, result.ballot)
	default:
		return unavailableBallot
	}
}

func (s *service) kick(api rest.Rest, b ballot) string {
	defer s.ballots.close(b.id)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Disgo runs this check after it obtains the DELETE rate-limit bucket.
	// Membership reads use separate GET buckets. Refuse a second dispatch
	// if the client tries to retry a rate-limited removal.
	var blocked string
	attempted := false
	check := rest.WithCheck(func() bool {
		if attempted {
			return false
		}
		blocked = s.kickBlockedReason(api, b, rest.WithCtx(ctx))
		attempted = blocked == ""
		return attempted
	})
	err := api.RemoveMember(b.guildID, b.targetID, rest.WithReason("Vote kick ballot reached the required support"), rest.WithCtx(ctx), check)
	if blocked != "" {
		return blocked
	}
	if err != nil {
		slog.Warn("Discord rejected votekick removal", "guild_id", b.guildID, "target_id", b.targetID, "error", err)
		return "The vote passed, but Discord could not kick the member."
	}
	if err := model.RecordGatekeepKick(b.guildID, b.targetID, s.now()); err != nil {
		slog.Error("failed to record successful votekick", "guild_id", b.guildID, "target_id", b.targetID, "error", err)
	}
	return fmt.Sprintf("The vote passed and <@%s> was kicked.", b.targetID)
}

func (s *service) kickBlockedReason(api rest.Rest, b ballot, requestOpt rest.RequestOpt) string {
	target := currentTarget(api, b.guildID, b.targetID, requestOpt)
	if target == nil || !target.JoinedAt.Equal(b.joinedAt) || !isNewcomer(b.guildID, target, s.now(), b.window) {
		return ineligibleTarget
	}
	settings, problem := votingSettings(b.guildID)
	if problem != "" || settings.DisableGeneration != b.disableGeneration {
		return unavailable
	}
	return ""
}
