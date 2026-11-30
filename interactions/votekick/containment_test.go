package votekick

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func (f *fakeDiscord) UpdateMember(guildID, targetID snowflake.ID, update discord.MemberUpdate, opts ...rest.RequestOpt) (*discord.Member, error) {
	if f.beforeTimeout != nil {
		f.beforeTimeout()
	}
	client := rest.NewClient("test-token", rest.WithRateLimiter(rest.NewNoopRateLimiter()),
		rest.WithHTTPClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			f.timeouts = append(f.timeouts, *update.CommunicationDisabledUntil.Value)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"user":{"id":"100"}}`)),
			}, nil
		})}),
	)
	return rest.NewMembers(client).UpdateMember(guildID, targetID, update, opts...)
}

func TestVotekickTimeoutCanRetryIfSupportReturnsBeforeDeadline(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	settings.VotekickAutoTimeout = true
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickAutoTimeout"))
	starter := memberAt(200, now.Add(-72*time.Hour))
	_, err := s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	api.beforeTimeout = func() {
		for id := range 3 {
			require.NoError(t, s.store.Cast(ctx, 42, 10, 77, snowflake.ID(300+id), false, time.Now().UTC()))
		}
		api.beforeTimeout = nil
	}
	for id := range 5 {
		_, err := s.cast(ctx, 42, 10, 77, memberAt(snowflake.ID(200+id), *starter.JoinedAt), true)
		require.NoError(t, err)
	}
	require.Empty(t, api.timeouts)
	_, err = s.cast(ctx, 42, 10, 77, memberAt(205, *starter.JoinedAt), true)
	require.NoError(t, err)
	require.Len(t, api.timeouts, 1)
}

func TestVotekickModeratorsAreNotNotifiedBeforePublication(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	settings.ModeratorChannel = 99
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel"))
	api.updateErr = errors.New("controls could not be published")
	starter := memberAt(200, now.Add(-72*time.Hour))
	_, _ = s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, s.process(ctx))
	require.Equal(t, []snowflake.ID{10}, api.postChannels)
	api.updateErr = nil
	require.NoError(t, s.process(ctx))
	require.Equal(t, []snowflake.ID{10, 99}, api.postChannels)
	require.Contains(t, api.posts[1].Content, "Votekick opened")
}

func TestVotekickModeratorNoticeRetriesAfterPermissionRestored(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	settings.ModeratorChannel = 99
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel"))
	_, err := s.start(ctx, settings, 10, 100, memberAt(200, now.Add(-72*time.Hour)))
	require.NoError(t, err)
	vote, err := s.store.Find(ctx, 42, 10, 77)
	require.NoError(t, err)
	api.postErr = &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}}
	require.NoError(t, s.process(ctx))
	require.Len(t, api.posts, 2)
	require.True(t, api.posts[1].EnforceNonce)

	api.postErr = nil
	require.NoError(t, s.process(ctx))
	require.Len(t, api.posts, 2)
	require.NoError(t, s.store.DB.Model(&vote).Update("notice_retry_at", now).Error)
	require.NoError(t, s.process(ctx))
	require.Len(t, api.posts, 3)
	require.Equal(t, api.posts[1].Nonce, api.posts[2].Nonce)
}

func TestVotekickAutomaticallyTimesOutUntilDeadlineAndKeepsVotingOpen(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	settings.VotekickAutoTimeout = true
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickAutoTimeout"))
	starter := memberAt(200, now.Add(-72*time.Hour))
	_, err := s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	vote, err := s.store.Find(ctx, 42, 10, 77)
	require.NoError(t, err)

	for id := range 4 {
		_, err = s.cast(ctx, 42, 10, 77, memberAt(snowflake.ID(201+id), *starter.JoinedAt), true)
		require.NoError(t, err)
	}
	require.Empty(t, api.timeouts)
	_, err = s.cast(ctx, 42, 10, 77, starter, true)
	require.NoError(t, err)
	require.Equal(t, []time.Time{vote.EarliestKick()}, api.timeouts)
	require.Empty(t, api.kicks)
	for id := range 3 {
		response, err := s.cast(ctx, 42, 10, 77, memberAt(snowflake.ID(301+id), *starter.JoinedAt), false)
		require.NoError(t, err)
		require.Contains(t, response, "recorded")
	}
	require.NoError(t, s.store.DB.Model(&vote).Update("deadline", now).Error)
	require.NoError(t, s.process(ctx))
	require.Empty(t, api.kicks)
	require.Contains(t, *api.updates[len(api.updates)-1].Content, "did not pass")

	_, err = s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	for id := range 5 {
		_, err = s.cast(ctx, 42, 10, 77, memberAt(snowflake.ID(501+id), *starter.JoinedAt), true)
		require.NoError(t, err)
	}
	require.Len(t, api.timeouts, 1)
}

func TestVotekickTimeoutRecoveryProtectsCurrentMembershipAndExistingTimeouts(t *testing.T) {
	for _, name := range []string{"still eligible", "rejoined", "existing timeout", "disabled", "below support"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC()
			s, api, settings := newVoteTestService(t, now)
			settings.VotekickAutoTimeout = name != "disabled"
			require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickAutoTimeout"))
			vote := model.VotekickVote{
				GuildID: 42, TargetID: 100, ChannelID: 10, TargetJoinedAt: *api.target.JoinedAt,
				NewcomerHours: 24, Deadline: now.Add(time.Minute), MinimumYes: 5,
			}
			require.NoError(t, s.store.Reserve(ctx, &vote))
			require.NoError(t, s.store.Open(ctx, vote, 77))
			require.NoError(t, s.store.ConfirmPublication(ctx, vote.ID, now))
			for id := range 5 {
				require.NoError(t, s.store.Cast(ctx, 42, 10, 77, snowflake.ID(200+id), true, now))
			}
			switch name {
			case "rejoined":
				api.target = memberAt(100, now.Add(-time.Minute))
			case "existing timeout":
				api.target.CommunicationDisabledUntil = new(now.Add(2 * time.Hour))
			case "below support":
				for id := range 3 {
					require.NoError(t, s.store.Cast(ctx, 42, 10, 77, snowflake.ID(300+id), false, now))
				}
			}
			require.NoError(t, s.process(ctx))
			if name == "still eligible" {
				require.Equal(t, []time.Time{vote.EarliestKick()}, api.timeouts)
			} else {
				require.Empty(t, api.timeouts)
			}
			require.Empty(t, api.kicks)
		})
	}
}

func TestVotekickModeratorNoticesSurvivePublicEditFailure(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	settings.ModeratorChannel = 99
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel"))
	starter := memberAt(200, now.Add(-72*time.Hour))
	_, err := s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	require.NoError(t, s.process(ctx))
	require.Equal(t, []snowflake.ID{10, 99}, api.postChannels)
	require.Contains(t, api.posts[1].Content, "Votekick opened")
	require.Contains(t, api.posts[1].Content, "/42/10/77")

	vote, err := s.store.Find(ctx, 42, 10, 77)
	require.NoError(t, err)
	require.NoError(t, s.store.DB.Model(&vote).Update("deadline", now).Error)
	api.updateErr = errors.New("public update failed")
	require.NoError(t, s.process(ctx))
	require.Equal(t, []snowflake.ID{10, 99, 99}, api.postChannels)
	require.Contains(t, api.posts[2].Content, "Votekick closed")
	require.Contains(t, api.posts[2].Content, "0 Yes")
	require.NoError(t, s.process(ctx))
	require.Len(t, api.posts, 3)
}
