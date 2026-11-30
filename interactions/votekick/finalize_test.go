package votekick

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

type fakeDiscord struct {
	guild         *discord.RestGuild
	target        *discord.Member
	lookupErr     error
	kickErr       error
	kickStatus    int
	updateErr     error
	postErr       error
	beforeRemove  func()
	atKickRequest func()
	beforeTimeout func()
	posts         []discord.MessageCreate
	postChannels  []snowflake.ID
	timeouts      []time.Time
	kicks         []snowflake.ID
	updates       []discord.MessageUpdate
}

func (f *fakeDiscord) GetGuild(snowflake.ID, bool, ...rest.RequestOpt) (*discord.RestGuild, error) {
	return f.guild, nil
}

func (f *fakeDiscord) GetRoles(snowflake.ID, ...rest.RequestOpt) ([]discord.Role, error) {
	return f.guild.Roles, nil
}

func (f *fakeDiscord) GetMember(_ snowflake.ID, userID snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	if userID == 900 {
		return &discord.Member{User: discord.User{ID: 900, Bot: true}, RoleIDs: []snowflake.ID{900}}, nil
	}
	return f.target, f.lookupErr
}

func (f *fakeDiscord) CreateMessage(channelID snowflake.ID, message discord.MessageCreate, _ ...rest.RequestOpt) (*discord.Message, error) {
	f.posts = append(f.posts, message)
	f.postChannels = append(f.postChannels, channelID)
	if f.postErr != nil {
		return nil, f.postErr
	}
	return &discord.Message{ID: 77}, nil
}

func (f *fakeDiscord) RemoveMember(guildID snowflake.ID, targetID snowflake.ID, opts ...rest.RequestOpt) error {
	if f.beforeRemove != nil {
		f.beforeRemove()
	}
	client := rest.NewClient("test-token",
		rest.WithRateLimiter(rest.NewNoopRateLimiter()),
		rest.WithHTTPClient(&http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			if f.atKickRequest != nil {
				f.atKickRequest()
			}
			f.kicks = append(f.kicks, targetID)
			if f.kickErr != nil {
				return nil, f.kickErr
			}
			if f.kickStatus != 0 {
				return &http.Response{StatusCode: f.kickStatus, Header: make(http.Header)}, nil
			}
			return &http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header)}, nil
		})}),
	)
	return rest.NewMembers(client).RemoveMember(guildID, targetID, opts...)
}

func TestVotekickRecordsRejoinBeforeRequestAndCancelsKnownRejection(t *testing.T) {
	for _, status := range []int{0, http.StatusForbidden} {
		t.Run(http.StatusText(max(status, http.StatusNoContent)), func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC()
			s, api, _ := newVoteTestService(t, now)
			vote := seedVote(t, s, *api.target.JoinedAt, now, 5, 0)
			store := model.GatekeepStore{DB: s.store.DB}
			api.kickStatus = status
			api.atKickRequest = func() {
				hold, err := store.VotekickRejoin(vote.GuildID, vote.TargetID)
				require.NoError(t, err)
				require.Equal(t, vote.ID, hold.VoteID)
				require.True(t, hold.KickedJoinedAt.Equal(vote.TargetJoinedAt))
				require.Equal(t, snowflake.ID(101), hold.PendingRole)
			}
			require.NoError(t, s.process(ctx))
			require.Len(t, api.kicks, 1)
			hold, err := store.VotekickRejoin(vote.GuildID, vote.TargetID)
			require.NoError(t, err)
			if status == 0 {
				require.NotNil(t, hold)
			} else {
				require.Nil(t, hold)
			}
		})
	}
}

func TestVotekickRequiresUsableRejoinRolesBeforeKick(t *testing.T) {
	now := time.Now().UTC()
	s, api, _ := newVoteTestService(t, now)
	vote := seedVote(t, s, *api.target.JoinedAt, now, 5, 0)
	api.guild.Roles = api.guild.Roles[:2]
	require.NoError(t, s.process(context.Background()))
	require.Empty(t, api.kicks)
	require.Contains(t, *api.updates[0].Content, "could not verify the Gatekeep roles")
	store := model.GatekeepStore{DB: s.store.DB}
	hold, err := store.VotekickRejoin(vote.GuildID, vote.TargetID)
	require.NoError(t, err)
	require.Nil(t, hold)
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func (f *fakeDiscord) UpdateMessage(_, _ snowflake.ID, update discord.MessageUpdate, _ ...rest.RequestOpt) (*discord.Message, error) {
	f.updates = append(f.updates, update)
	return nil, f.updateErr
}

func newVoteTestService(t *testing.T, now time.Time) (service, *fakeDiscord, *model.GuildSettings) {
	t.Helper()
	previous := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "votes.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = previous
		_ = sqlDB.Close()
	})
	settings, err := model.GetGuildSettings(42)
	require.NoError(t, err)
	settings.VotekickEnabled = true
	settings.GatekeepPendingRole = 101
	settings.GatekeepApprovedRole = 102
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickEnabled", "GatekeepPendingRole", "GatekeepApprovedRole"))
	api := &fakeDiscord{
		guild: &discord.RestGuild{
			Guild: discord.Guild{ID: 42, OwnerID: 400},
			Roles: []discord.Role{
				{ID: 42}, {ID: 401, Permissions: discord.PermissionKickMembers},
				{ID: 101, Position: 1}, {ID: 102, Position: 2},
				{ID: 900, Position: 3, Permissions: discord.PermissionManageRoles},
			},
		},
		target: memberAt(100, now.Add(-time.Hour)),
	}
	return service{store: model.VotekickStore{DB: db}, discord: api, botID: 900}, api, settings
}

func TestVotekickFinalization(t *testing.T) {
	for _, tc := range []struct {
		name    string
		yes, no int
		change  func(*fakeDiscord, *model.GuildSettings, time.Time) error
		kicks   int
		result  string
	}{
		{name: "vote passes at exactly two-thirds", yes: 6, no: 3, kicks: 1, result: "was kicked"},
		{name: "below two-thirds", yes: 5, no: 3, result: "did not pass"},
		{name: "below minimum yes votes", yes: 4, result: "did not pass"},
		{name: "target rejoined", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, now time.Time) error {
			api.target = memberAt(100, now.Add(-time.Minute))
			return nil
		}, result: "after the vote opened"},
		{name: "target rejoined during kick request preparation", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, now time.Time) error {
			api.beforeRemove = func() { api.target = memberAt(100, now.Add(-time.Minute)) }
			return nil
		}, result: "after the vote opened"},
		{name: "target became staff", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, _ time.Time) error {
			api.target.RoleIDs = []snowflake.ID{401}
			return nil
		}, result: "protected"},
		{name: "target aged out", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, now time.Time) error {
			api.target.JoinedAt = new(now.Add(-24 * time.Hour))
			return nil
		}, result: "outside the newcomer window"},
		{name: "feature disabled", yes: 5, change: func(_ *fakeDiscord, settings *model.GuildSettings, _ time.Time) error {
			settings.VotekickEnabled = false
			return model.UpdateGuildSettingsColumns(settings, "VotekickEnabled")
		}, result: "disabled"},
		{name: "target could not be verified", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, _ time.Time) error {
			api.lookupErr = errors.New("lookup interrupted")
			return nil
		}, result: "Could not verify"},
		{name: "kick outcome uncertain", yes: 5, change: func(api *fakeDiscord, _ *model.GuildSettings, _ time.Time) error {
			api.kickErr = errors.New("kick request timed out")
			return nil
		}, kicks: 1, result: "could not be confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC()
			s, api, settings := newVoteTestService(t, now)
			vote := seedVote(t, s, *api.target.JoinedAt, now, tc.yes, tc.no)
			if tc.change != nil {
				require.NoError(t, tc.change(api, settings, now))
			}
			require.NoError(t, s.process(ctx))
			require.Len(t, api.kicks, tc.kicks)
			require.Len(t, api.updates, 1)
			require.Contains(t, *api.updates[0].Content, tc.result)
			payload, err := json.Marshal(api.updates[0])
			require.NoError(t, err)
			require.Contains(t, string(payload), `"components":[]`)
			_, err = s.store.Find(ctx, vote.GuildID, vote.ChannelID, vote.MessageID)
			require.ErrorIs(t, err, model.ErrVotekickClosed)
			require.NoError(t, s.process(ctx))
			require.Len(t, api.kicks, tc.kicks)
			require.Len(t, api.updates, 1)
		})
	}
}

func TestVotekickRestartsAndPublicationRetries(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, _ := newVoteTestService(t, now)
	vote := seedVote(t, s, *api.target.JoinedAt, now.Add(-3*time.Minute), 5, 0)
	_, err := s.store.Claim(ctx, vote.ID, now.Add(-3*time.Minute))
	require.NoError(t, err)
	api.updateErr = errors.New("temporary editing failure")
	require.NoError(t, s.process(ctx))
	require.Empty(t, api.kicks)
	require.Len(t, api.updates, 1)
	require.Contains(t, *api.updates[0].Content, "5 Yes")
	require.Contains(t, *api.updates[0].Content, "interrupted")
	api.updateErr = nil
	require.NoError(t, s.process(ctx))
	require.NoError(t, s.process(ctx))
	require.Empty(t, api.kicks)
	require.Len(t, api.updates, 2)
}

func TestVotekickStartAndBallot(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	starter := memberAt(200, now.Add(-48*time.Hour))
	api.postErr = errors.New("could not post")
	_, err := s.start(ctx, settings, 10, 100, starter)
	require.Error(t, err)
	api.postErr = nil
	message, err := s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	require.Contains(t, message, "Vote posted")
	require.Empty(t, api.posts[1].Components)
	require.Len(t, api.updates, 1)
	require.Len(t, *api.updates[0].Components, 1)
	require.Contains(t, *api.updates[0].Content, "5 Yes votes")
	message, err = s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	require.Contains(t, message, "already active")
	message, err = s.cast(ctx, 42, 10, 77, api.target, true)
	require.NoError(t, err)
	require.Contains(t, message, "Only members")
	message, err = s.cast(ctx, 42, 10, 77, starter, true)
	require.NoError(t, err)
	require.Contains(t, message, "recorded")
	message, err = s.cast(ctx, 42, 10, 77, starter, false)
	require.NoError(t, err)
	require.Contains(t, message, "original ballot")
	for _, id := range []snowflake.ID{201, 202, 203, 204} {
		message, err = s.cast(ctx, 42, 10, 77, memberAt(id, now.Add(-48*time.Hour)), true)
		require.NoError(t, err)
		require.Contains(t, message, "recorded")
	}
	require.NoError(t, s.process(ctx))
	require.Empty(t, api.kicks)
	require.Len(t, api.updates, 1)
}

func seedVote(t *testing.T, s service, joined, now time.Time, yes, no int) model.VotekickVote {
	t.Helper()
	ctx := context.Background()
	vote := model.VotekickVote{
		GuildID: 42, TargetID: 100, ChannelID: 10, MessageID: 77, TargetJoinedAt: joined,
		NewcomerHours: 24, VoterCutoff: now.Add(-24 * time.Hour), MinimumYes: 5, Deadline: now.Add(-time.Second),
	}
	require.NoError(t, s.store.Reserve(ctx, &vote))
	require.NoError(t, s.store.Open(ctx, vote, vote.MessageID))
	require.NoError(t, s.store.ConfirmPublication(ctx, vote.ID, now))
	for i := range yes + no {
		require.NoError(t, s.store.Cast(ctx, 42, 10, 77, snowflake.ID(1000+i), i < yes, now.Add(-time.Minute)))
	}
	return vote
}

func TestVotekickUsesMessageWindowForDormantTargets(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	s, api, settings := newVoteTestService(t, now)
	joined := now.Add(-400 * 24 * time.Hour)
	api.target = memberAt(100, joined)
	starter := memberAt(200, now.Add(-48*time.Hour))
	message, err := s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	require.Contains(t, message, "outside the newcomer window")

	settings.VotekickActivityMessages = 2
	settings.VotekickAutoTimeout = true
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "VotekickActivityMessages", "VotekickAutoTimeout"))
	_, err = s.store.RecordActivity(ctx, 42, 100, joined, snowflake.New(now.Add(-49*time.Hour)))
	require.NoError(t, err)
	message, err = s.start(ctx, settings, 10, 100, starter)
	require.NoError(t, err)
	require.Contains(t, message, "Vote posted")
	vote, err := s.store.Find(ctx, 42, 10, 77)
	require.NoError(t, err)
	require.Equal(t, 2, vote.ActivityMessages)
	_, rejection := s.targetForAction(ctx, vote)
	require.Empty(t, rejection)
	for id := range 5 {
		voter := memberAt(snowflake.ID(200+id), *starter.JoinedAt)
		reply, err := s.cast(ctx, 42, 10, 77, voter, true)
		require.NoError(t, err)
		require.Contains(t, reply, "recorded")
	}
	require.Len(t, api.timeouts, 1)
	require.NoError(t, s.process(ctx))
	require.Len(t, api.timeouts, 1)

	_, err = s.store.RecordActivity(ctx, 42, 100, joined, snowflake.New(now.Add(-25*time.Hour)))
	require.NoError(t, err)
	_, rejection = s.targetForAction(ctx, vote)
	require.Contains(t, rejection, "outside the newcomer window")
}
