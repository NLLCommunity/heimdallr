package votekick

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/audit"
	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/listeners"
	"github.com/NLLCommunity/heimdallr/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type discordGuildFixture struct {
	t               *testing.T
	mu              sync.Mutex
	now             time.Time
	members         map[string]time.Time
	router          handler.Router
	client          *bot.Client
	notices         []discord.MessageCreate
	noticeEdits     map[string][]discord.MessageUpdate
	noticeFails     bool
	noticeEditFails bool
	kickStatus      int
	kicks           []string
	kickReasons     []string
	responses       map[string]discord.MessageUpdate
	beforeRequest   func(string, *http.Request)
}

func newDiscordGuildFixture(t *testing.T) *discordGuildFixture {
	t.Helper()
	previousDB := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "guild.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close(); model.DB = previousDB })

	settings, err := model.GetGuildSettings(10)
	require.NoError(t, err)
	settings.ModeratorChannel = 200
	require.NoError(t, model.UpdateGuildSettingsColumns(settings, "ModeratorChannel"))
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	db.NowFunc = func() time.Time { return now.AddDate(0, 0, -8) }
	require.NoError(t, model.SaveVotekickSettings(model.VotekickSettings{
		GuildID: 10, Enabled: true, NewcomerMinutes: 1440, MessageThreshold: 2, RequiredVotes: 2, VotingMinutes: 10,
	}, true))

	g := &discordGuildFixture{
		t: t, now: now, router: handler.New(), responses: make(map[string]discord.MessageUpdate),
		noticeEdits: make(map[string][]discord.MessageUpdate),
		members: map[string]time.Time{
			"21": now.AddDate(0, 0, -60), "22": now.AddDate(0, 0, -30), "23": now.AddDate(0, 0, -10),
			"31": now.AddDate(0, 0, -7), "32": now.Add(-time.Hour),
		},
	}
	g.client = &bot.Client{Logger: slog.Default()}
	g.useDiscordREST()
	service := newService(func() time.Time { return g.now })
	commands := service.interactions()(g.router)
	require.Len(t, commands, 1)
	command := commands[0].(discord.SlashCommandCreate)
	require.Equal(t, "votekick", command.Name)
	require.Equal(t, []discord.InteractionContextType{discord.InteractionContextTypeGuild}, command.Contexts)
	require.Len(t, command.Options, 1)
	require.False(t, command.Options[0].(discord.ApplicationCommandOptionUser).Required)
	return g
}

func (g *discordGuildFixture) discordRequest(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v10")
	if g.beforeRequest != nil {
		g.beforeRequest(path, r)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	status, body := http.StatusOK, "{}"
	switch {
	case r.Method == "GET" && path == "/guilds/10":
		body = `{"id":"10","owner_id":"20","roles":[{"id":"10","permissions":"0"}]}`
	case r.Method == "GET" && strings.HasPrefix(path, "/guilds/10/members/"):
		userID := strings.TrimPrefix(path, "/guilds/10/members/")
		joined, found := g.members[userID]
		if found {
			body = fmt.Sprintf(`{"user":{"id":%q,"username":"member"},"joined_at":%q,"roles":[]}`, userID, joined.Format(time.RFC3339Nano))
		} else {
			status, body = http.StatusNotFound, `{"message":"Unknown Member","code":10007}`
		}
	case r.Method == "GET" && path == "/channels/200":
		body = `{"id":"200","guild_id":"10","type":0,"name":"moderators"}`
	case r.Method == "GET" && path == "/users/32":
		body = `{"id":"32","username":"newcomer"}`
	case r.Method == "POST" && path == "/channels/200/messages":
		var notice discord.MessageCreate
		if err := json.NewDecoder(r.Body).Decode(&notice); err != nil {
			return nil, err
		}
		g.notices = append(g.notices, notice)
		body = fmt.Sprintf(`{"id":"%d","channel_id":"200"}`, 2000+len(g.notices))
		if g.noticeFails {
			status, body = http.StatusForbidden, `{"message":"Missing Permissions","code":50013}`
		}
	case r.Method == "PATCH" && strings.HasPrefix(path, "/channels/200/messages/"):
		var update discord.MessageUpdate
		if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
			return nil, err
		}
		id := strings.TrimPrefix(path, "/channels/200/messages/")
		g.noticeEdits[id] = append(g.noticeEdits[id], update)
		if g.noticeEditFails {
			status, body = http.StatusNotFound, `{"message":"Unknown Message","code":10008}`
		}
	case r.Method == "PATCH" && strings.HasPrefix(path, "/webhooks/2/") && strings.HasSuffix(path, "/messages/@original"):
		token := strings.TrimSuffix(strings.TrimPrefix(path, "/webhooks/2/"), "/messages/@original")
		var message discord.MessageUpdate
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			return nil, err
		}
		g.responses[token] = message
	case r.Method == "DELETE" && strings.HasPrefix(path, "/guilds/10/members/"):
		userID := strings.TrimPrefix(path, "/guilds/10/members/")
		g.kicks = append(g.kicks, userID)
		reason, err := url.QueryUnescape(r.Header.Get("X-Audit-Log-Reason"))
		if err != nil {
			return nil, err
		}
		g.kickReasons = append(g.kickReasons, reason)
		if _, present := g.members[userID]; !present {
			status, body = http.StatusNotFound, `{"message":"Unknown Member","code":10007}`
		} else if g.kickStatus != 0 {
			status, body = g.kickStatus, `{"message":"Removal rejected"}`
		} else {
			delete(g.members, userID)
			status, body = http.StatusNoContent, ""
		}
	default:
		g.t.Errorf("unexpected Discord request %s %s", r.Method, path)
		status = http.StatusNotFound
	}
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (g *discordGuildFixture) dispatch(token, userID, data string, kind discord.InteractionType) discord.MessageUpdate {
	g.t.Helper()
	raw := fmt.Sprintf(`{"id":"1","application_id":"2","type":%d,"token":%q,"version":1,
		"guild_id":"10","channel":{"id":"100","guild_id":"10","type":0,"name":"general"},
		"member":{"user":{"id":%q,"username":"member"},"roles":[]},"message":{"flags":64},"data":%s}`, kind, token, userID, data)
	interaction, err := discord.UnmarshalInteraction([]byte(raw))
	require.NoError(g.t, err)
	acknowledged := false
	g.router.OnEvent(&events.InteractionCreate{
		GenericEvent: events.NewGenericEvent(g.client, 0, 0), Interaction: interaction,
		Respond: func(kind discord.InteractionResponseType, data discord.InteractionResponseData, _ ...rest.RequestOpt) error {
			if strings.Contains(token, "page-") {
				require.Equal(g.t, discord.InteractionResponseTypeDeferredUpdateMessage, kind)
				require.Nil(g.t, data)
			} else {
				require.Equal(g.t, discord.InteractionResponseTypeDeferredCreateMessage, kind)
				require.Equal(g.t, discord.MessageFlagEphemeral, data.(discord.MessageCreate).Flags)
			}
			acknowledged = true
			return nil
		},
	})
	require.True(g.t, acknowledged, token)
	g.mu.Lock()
	defer g.mu.Unlock()
	message, found := g.responses[token]
	require.True(g.t, found, token)
	return message
}

func (g *discordGuildFixture) command(token, userID, targetID string) discord.MessageUpdate {
	g.t.Helper()
	data := `{"id":"3","name":"votekick","type":1}`
	if targetID != "" {
		data = fmt.Sprintf(`{"id":"3","name":"votekick","type":1,"options":[{"name":"target","type":6,"value":%q}]}`, targetID)
	}
	return g.dispatch(token, userID, data, discord.InteractionTypeApplicationCommand)
}

func (g *discordGuildFixture) click(token, userID, customID string) discord.MessageUpdate {
	g.t.Helper()
	return g.dispatch(token, userID, fmt.Sprintf(`{"component_type":2,"custom_id":%q}`, customID), discord.InteractionTypeComponent)
}

func voteButton(t *testing.T, message discord.MessageUpdate) discord.ButtonComponent {
	t.Helper()
	require.NotNil(t, message.Components)
	require.NotEmpty(t, *message.Components)
	return (*message.Components)[0].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent)
}

func TestVotekickCommandAndButtonKeepBallotsPrivate(t *testing.T) {
	g := newDiscordGuildFixture(t)
	require.NoError(t, model.StartVotekickActivity(10, 31, g.members["31"]))

	recent := g.command("recent-open", "32", "31")
	require.Nil(t, recent.Components)
	require.Empty(t, g.notices)
	opened := g.command("open", "21", "31")
	require.Contains(t, *opened.Content, "<@31>")
	require.Contains(t, *opened.Content, fmt.Sprintf("<t:%d:R>", g.now.Add(10*time.Minute).Unix()))
	require.Contains(t, *opened.Content, "Your vote was recorded")
	require.Nil(t, opened.Components)
	require.Len(t, g.notices, 1)
	require.Empty(t, g.kicks)

	openerList := g.command("list-opener", "21", "")
	require.Contains(t, *openerList.Content, "Your vote was recorded")
	require.Nil(t, openerList.Components)
	reopened := g.command("reopen-opener", "21", "31")
	require.Contains(t, *reopened.Content, "Your vote was recorded")
	require.Nil(t, reopened.Components)

	list := g.command("list", "22", "")
	button := voteButton(t, list)
	existing := g.command("look-up-existing", "22", "31")
	require.Equal(t, button.CustomID, voteButton(t, existing).CustomID)
	require.Len(t, g.notices, 1)
	require.Empty(t, g.kicks)

	for _, user := range []string{"31", "32", "99"} {
		filtered := g.command("list-"+user, user, "")
		require.NotContains(t, *filtered.Content, "<@31>")
		require.Nil(t, filtered.Components)
		rejected := g.click("vote-"+user, user, button.CustomID)
		require.NotContains(t, *rejected.Content, "<@31>")
		require.Nil(t, rejected.Components)
	}
	duplicate := g.click("vote-21", "21", button.CustomID)
	require.Contains(t, *duplicate.Content, "already voted")
	require.Empty(t, g.kicks)
	confirmation := g.click("vote-22", "22", button.CustomID)
	require.Contains(t, *confirmation.Content, "<@31> was kicked")
	require.Equal(t, []string{"31"}, g.kicks)
}

func TestVotekickRequiresSuccessfulModeratorNotice(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.noticeFails = true
	failed := g.command("notice-failed", "21", "32")
	require.Nil(t, failed.Components)
	require.Contains(t, *failed.Content, "moderator channel")
	require.Nil(t, g.command("list-after-failure", "22", "").Components)

	g.noticeFails = false
	sending := make(chan struct{})
	release := make(chan struct{})
	g.beforeRequest = func(path string, _ *http.Request) {
		if path == "/channels/200/messages" {
			close(sending)
			<-release
		}
	}
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	open := make(chan discord.MessageUpdate, 1)
	go func() { open <- g.command("notice-retried", "22", "32") }()
	defer unblock()
	select {
	case <-sending:
	case <-time.After(5 * time.Second):
		t.Fatal("opening did not reach the moderator channel")
	}
	require.Nil(t, g.command("list-before-notice", "21", "").Components)
	require.Nil(t, g.command("duplicate-during-notice", "23", "32").Components)
	unblock()
	select {
	case opened := <-open:
		require.Contains(t, *opened.Content, "Your vote was recorded")
		require.Nil(t, opened.Components)
	case <-time.After(5 * time.Second):
		t.Fatal("opening did not finish after the notice")
	}
	require.Len(t, g.notices, 2)
	notice := g.notices[1]
	require.Contains(t, notice.Content, "<@32>")
	require.Contains(t, notice.Content, "<@22>")
	require.Contains(t, notice.Content, fmt.Sprintf("<t:%d:F>", g.now.Add(10*time.Minute).Unix()))
	require.Empty(t, notice.AllowedMentions.Parse)
	require.Empty(t, g.kicks)
	button := voteButton(t, g.command("list-after-notice", "21", ""))
	result := g.click("vote-after-notice", "21", button.CustomID)
	require.Contains(t, *result.Content, "<@32> was kicked")
}

func TestVotekickOpenerMustStillBeEligibleAfterModeratorNotice(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.beforeRequest = func(path string, _ *http.Request) {
		if path == "/channels/200/messages" {
			g.members["21"] = g.now
		}
	}

	opened := g.command("open", "21", "32")
	require.Contains(t, *opened.Content, "not eligible")
	require.Nil(t, opened.Components)
	require.Len(t, g.notices, 1)
	requireCancelledNotice(t, g)
	require.Nil(t, g.command("list", "22", "").Components)
	require.Empty(t, g.kicks)
}

func requireCancelledNotice(t *testing.T, g *discordGuildFixture) {
	t.Helper()
	edits := g.noticeEdits["2001"]
	require.Len(t, edits, 1)
	require.Equal(t, "Vote kick for <@32> requested by <@21> was cancelled before voting began.", *edits[0].Content)
	require.NotNil(t, edits[0].AllowedMentions)
	require.Empty(t, edits[0].AllowedMentions.Parse)
	require.Empty(t, edits[0].AllowedMentions.Users)
}

func TestVotekickReservationExpiresDuringNoticeDelivery(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.noticeEditFails = true
	g.beforeRequest = func(path string, _ *http.Request) {
		if path == "/channels/200/messages" {
			g.now = g.now.Add(10 * time.Minute)
		}
	}
	require.Contains(t, *g.command("open", "21", "32").Content, "unavailable")
	requireCancelledNotice(t, g)
	require.Nil(t, g.command("list", "22", "").Components)
	require.Empty(t, g.kicks)
}

func TestVotekickClaimAttemptsOneRemovalAndRecordsHistory(t *testing.T) {
	g := newDiscordGuildFixture(t)
	join := g.members["31"]
	gateway := events.NewGenericEvent(g.client, 0, 0)
	user := discord.User{ID: 31}
	member := discord.Member{GuildID: 10, User: user, JoinedAt: &join}
	listeners.OnVotekickMemberJoin(&events.GuildMemberJoin{GenericGuildMember: &events.GenericGuildMember{
		GenericEvent: gateway, GuildID: 10, Member: member,
	}})
	for i, messageType := range []discord.MessageType{discord.MessageTypeDefault, discord.MessageTypeReply} {
		sentAt := g.now.Add(time.Duration(i-2) * time.Minute)
		listeners.OnVotekickMessageCreate(&events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
			GenericEvent: gateway, GuildID: 10,
			Message: discord.Message{ID: snowflake.New(sentAt), Author: user, Member: &member, Type: messageType, CreatedAt: sentAt},
		}})
	}

	rules := []model.GatekeepRule{{Name: "Prior kick", Expression: "!has_recorded_kick()", Enabled: true}}
	require.True(t, gatekeep.EvaluateRules(10, member, rules).Admit)
	require.Contains(t, *g.command("open", "21", "31").Content, "Your vote was recorded")
	button := voteButton(t, g.command("list", "22", ""))

	results := make(chan discord.MessageUpdate, 2)
	var voters sync.WaitGroup
	for _, voter := range []string{"22", "23"} {
		voters.Go(func() { results <- g.click("vote-"+voter, voter, button.CustomID) })
	}
	voters.Wait()
	close(results)
	var kicked, closed int
	for result := range results {
		if strings.Contains(*result.Content, "was kicked") {
			kicked++
		} else if strings.Contains(*result.Content, "unavailable") {
			closed++
		}
	}
	require.Equal(t, 1, kicked)
	require.Equal(t, 1, closed)
	require.Equal(t, []string{"31"}, g.kicks)
	require.Nil(t, g.command("list-closed", "21", "").Components)

	rejoined := g.now.Add(time.Hour)
	member.JoinedAt = &rejoined
	decision := gatekeep.EvaluateRules(10, member, rules)
	require.Empty(t, decision.Errors)
	require.False(t, decision.Admit)
	require.Equal(t, []string{"Prior kick"}, decision.FailedPrivateRules)
}

func TestVotekickDoesNotRecordFailedOrExpiredRemoval(t *testing.T) {
	tests := []struct {
		name     string
		prepare  func(*testing.T, *discordGuildFixture, discord.ButtonComponent)
		want     string
		attempts int
	}{
		{"expired", func(_ *testing.T, g *discordGuildFixture, _ discord.ButtonComponent) {
			g.now = g.now.Add(10 * time.Minute)
		}, "unavailable", 0},
		{"aged out", func(_ *testing.T, g *discordGuildFixture, _ discord.ButtonComponent) {
			g.now = g.now.Add(2 * time.Minute)
		}, "no longer eligible", 0},
		{"unconfirmed absence", func(_ *testing.T, g *discordGuildFixture, _ discord.ButtonComponent) {
			g.kickStatus = http.StatusNotFound
		}, "Discord could not kick", 1},
		{"Discord denial", func(_ *testing.T, g *discordGuildFixture, _ discord.ButtonComponent) {
			g.kickStatus = http.StatusForbidden
		}, "Discord could not kick", 1},
		{"disabled during recheck", func(t *testing.T, g *discordGuildFixture, _ discord.ButtonComponent) {
			g.beforeRequest = func(path string, _ *http.Request) {
				if path == "/guilds/10/members/32" {
					settings, err := model.GetVotekickSettings(10)
					require.NoError(t, err)
					settings.Enabled = false
					require.NoError(t, model.SaveVotekickSettings(settings, false))
				}
			}
		}, "unavailable", 0},
		{"disabled and re-enabled", func(t *testing.T, _ *discordGuildFixture, _ discord.ButtonComponent) {
			settings, err := model.GetVotekickSettings(10)
			require.NoError(t, err)
			settings.Enabled = false
			require.NoError(t, model.SaveVotekickSettings(settings, false))
			settings.Enabled = true
			require.NoError(t, model.SaveVotekickSettings(settings, false))
		}, "unavailable", 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newDiscordGuildFixture(t)
			if test.name == "aged out" {
				g.members["32"] = g.now.Add(-24*time.Hour + time.Minute)
			}
			require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
			button := voteButton(t, g.command("list", "22", ""))

			test.prepare(t, g, button)
			result := g.click("last-vote", "22", button.CustomID)
			require.Contains(t, *result.Content, test.want)
			require.Len(t, g.kicks, test.attempts)
			kicks, err := model.GetLastRecordedKick(10, 32)
			require.NoError(t, err)
			require.Nil(t, kicks)
		})
	}
}

func TestVotekickPaginatesPrivateBallotLists(t *testing.T) {
	g := newDiscordGuildFixture(t)
	for id := 40; id <= 45; id++ {
		target := fmt.Sprint(id)
		g.members[target] = g.now.Add(-time.Hour)
		require.Contains(t, *g.command("open-"+target, "21", target).Content, "Your vote was recorded")
		g.now = g.now.Add(time.Second)
	}

	first := g.command("list", "22", "")
	require.Contains(t, *first.Content, "<@40>")
	require.NotContains(t, *first.Content, "<@45>")
	require.Len(t, *first.Components, 5)
	next := (*first.Components)[4].(discord.ActionRowComponent).Components[0].(discord.ButtonComponent)
	require.Equal(t, "Next", next.Label)
	second := g.click("page-next", "22", next.CustomID)
	require.Contains(t, *second.Content, "<@45>")
	require.NotContains(t, *second.Content, "<@40>")

	filtered := g.click("page-ineligible", "32", next.CustomID)
	require.NotContains(t, *filtered.Content, "<@45>")
	require.Nil(t, filtered.Components)
}

func (g *discordGuildFixture) useDiscordREST(options ...rest.ClientConfigOpt) {
	g.client.Rest = rest.New(rest.NewClient("test", append(options, rest.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(g.discordRequest),
	}))...))
}

type rateLimiterBeforeRemoval struct {
	rest.RateLimiter
	beforeRemove func()
}

func (l rateLimiterBeforeRemoval) Wait(ctx context.Context, endpoint *rest.CompiledEndpoint) error {
	if endpoint.Endpoint == rest.RemoveMember {
		l.beforeRemove()
	}
	return l.RateLimiter.Wait(ctx, endpoint)
}

func TestVotekickSurvivesTargetRejoin(t *testing.T) {
	g := newDiscordGuildFixture(t)
	require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
	list := g.command("list", "22", "")
	button := voteButton(t, list)
	delete(g.members, "32")
	require.Equal(t, button.CustomID, voteButton(t, g.command("away", "22", "")).CustomID)
	g.now = g.now.Add(time.Minute)
	g.members["32"] = g.now
	lookup := g.command("lookup", "22", "32")
	require.Equal(t, button.CustomID, voteButton(t, lookup).CustomID)
	require.Equal(t, *list.Content, *lookup.Content)
	require.Len(t, g.notices, 1)
	require.Contains(t, *g.click("deciding", "22", button.CustomID).Content, "was kicked")
	require.Equal(t, []string{"32"}, g.kicks)
	kick, err := model.GetLastRecordedKick(10, 32)
	require.NoError(t, err)
	require.NotNil(t, kick)
}

func TestVotekickRechecksAfterWaitingToSendRemoval(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.members["32"] = g.now.Add(-24*time.Hour + time.Minute)
	require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
	button := voteButton(t, g.command("list", "22", ""))

	g.useDiscordREST(rest.WithRateLimiter(rateLimiterBeforeRemoval{
		RateLimiter: rest.NewRateLimiter(),
		beforeRemove: func() {
			g.now = g.now.Add(2 * time.Minute)
		},
	}))
	result := g.click("last-vote", "22", button.CustomID)
	require.Contains(t, *result.Content, "no longer eligible")
	require.Empty(t, g.kicks)
}

func TestVotekickDoesNotRetryRemoval(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.kickStatus = http.StatusTooManyRequests
	require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
	button := voteButton(t, g.command("list", "22", ""))
	result := g.click("last-vote", "22", button.CustomID)
	require.Contains(t, *result.Content, "Discord could not kick")
	require.Equal(t, []string{"32"}, g.kicks)
}

func TestVotekickVotersAppearInModeratorNoticeAndKickAudit(t *testing.T) {
	g := newDiscordGuildFixture(t)
	settings, err := model.GetVotekickSettings(10)
	require.NoError(t, err)
	settings.RequiredVotes = 3
	require.NoError(t, model.SaveVotekickSettings(settings, true))

	guildSettings, err := model.GetGuildSettings(10)
	require.NoError(t, err)
	guildSettings.AuditLogEnabled = true
	require.NoError(t, model.UpdateGuildSettingsColumns(guildSettings, "AuditLogEnabled"))
	audit.InvalidateShouldLogCache(10)
	t.Cleanup(func() { audit.InvalidateShouldLogCache(10) })

	require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
	button := voteButton(t, g.command("list", "22", ""))
	tallies := func(want ...string) {
		t.Helper()
		edits := g.noticeEdits["2001"]
		require.Len(t, edits, len(want))
		for i, roster := range want {
			require.Contains(t, *edits[i].Content, roster)
			require.Contains(t, *edits[i].Content, "Vote kick opened for <@32> by <@21>")
			require.Contains(t, *edits[i].Content, "Voting ends ")
			require.NotNil(t, edits[i].AllowedMentions)
			require.Empty(t, edits[i].AllowedMentions.Parse)
			require.Empty(t, edits[i].AllowedMentions.Users)
		}
	}
	tallies("Votes (1/3): <@21>")
	require.Contains(t, *g.click("vote-22", "22", button.CustomID).Content, "Your vote was recorded")
	require.Contains(t, *g.click("retry-22", "22", button.CustomID).Content, "already voted")
	tallies("Votes (1/3): <@21>", "Votes (2/3): <@21>, <@22>")
	require.Contains(t, *g.click("vote-23", "23", button.CustomID).Content, "<@32> was kicked")
	require.Len(t, g.notices, 1)
	tallies("Votes (1/3): <@21>", "Votes (2/3): <@21>, <@22>", "Votes (3/3): <@21>, <@22>, <@23>")

	require.Equal(t, []string{"32"}, g.kicks)
	require.Equal(t, []string{"Vote kick passed with 3 votes. Voter IDs: 21, 22, 23"}, g.kickReasons)
	g.client.Caches = cache.New(cache.WithCaches(cache.FlagMembers))
	g.client.Caches.AddMember(discord.Member{GuildID: 10, User: discord.User{ID: 20, Username: "heimdallr"}})
	targetID := snowflake.ID(32)
	listeners.OnAuditNativeEnrichment(&events.GuildAuditLogEntryCreate{
		GenericGuild: &events.GenericGuild{
			GenericEvent: events.NewGenericEvent(g.client, 0, 0), GuildID: 10,
		},
		AuditLogEntry: discord.AuditLogEntry{
			ID: snowflake.New(g.now), UserID: 20, TargetID: &targetID,
			ActionType: discord.AuditLogEventMemberKick, Reason: &g.kickReasons[0],
		},
	})
	var rows []model.AuditLogEntry
	require.NoError(t, model.DB.Find(&rows, "guild_id = ?", 10).Error)
	require.Len(t, rows, 1)
	require.Equal(t, string(audit.EventGuildKick), rows[0].EventType)
	require.Equal(t, g.kickReasons[0], rows[0].Reason)
}

func TestVotekickSurvivesModeratorNoticeEditFailure(t *testing.T) {
	g := newDiscordGuildFixture(t)
	g.noticeEditFails = true
	require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")

	button := voteButton(t, g.command("list", "22", ""))
	require.Contains(t, *g.click("vote-22", "22", button.CustomID).Content, "<@32> was kicked")
	require.Equal(t, []string{"32"}, g.kicks)
	require.Len(t, g.noticeEdits["2001"], 2)
}

func TestVotekickDecidingVoteDoesNotWaitForSlowNoticeEdit(t *testing.T) {
	g := newDiscordGuildFixture(t)
	settings, err := model.GetVotekickSettings(10)
	require.NoError(t, err)
	settings.RequiredVotes = 3
	require.NoError(t, model.SaveVotekickSettings(settings, true))
	g.command("open", "21", "32")
	button := voteButton(t, g.command("list", "22", ""))

	editStarted := make(chan struct{})
	releaseEdit := make(chan struct{})
	kickStarted := make(chan struct{})
	var blockFirstEdit sync.Once
	g.beforeRequest = func(path string, r *http.Request) {
		switch {
		case path == "/channels/200/messages/2001" && r.Method == http.MethodPatch:
			blockFirstEdit.Do(func() {
				close(editStarted)
				<-releaseEdit
			})
		case path == "/guilds/10/members/32" && r.Method == http.MethodDelete:
			close(kickStarted)
		}
	}
	var unblock sync.Once
	resumeEditing := func() { unblock.Do(func() { close(releaseEdit) }) }

	var votes sync.WaitGroup
	defer func() {
		resumeEditing()
		votes.Wait()
	}()
	votes.Go(func() { g.click("vote-22", "22", button.CustomID) })
	select {
	case <-editStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("second vote did not start editing the moderator notice")
	}
	votes.Go(func() { g.click("vote-23", "23", button.CustomID) })
	select {
	case <-kickStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("deciding vote did not attempt removal while the edit was pending")
	}
	resumeEditing()
	votes.Wait()

	require.Equal(t, []string{"32"}, g.kicks)
	edits := g.noticeEdits["2001"]
	require.Len(t, edits, 3)
	require.Contains(t, *edits[2].Content, "Votes (3/3): <@21>, <@22>, <@23>")
}

func TestVotekickLookupUsesOriginalWindow(t *testing.T) {
	for _, minutes := range []int{7 * 24 * 60, 30} {
		t.Run(fmt.Sprint(minutes), func(t *testing.T) {
			g := newDiscordGuildFixture(t)
			g.members["22"] = g.now.Add(-48 * time.Hour)
			require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
			settings, err := model.GetVotekickSettings(10)
			require.NoError(t, err)
			settings.NewcomerMinutes = minutes
			require.NoError(t, model.SaveVotekickSettings(settings, false))

			button := voteButton(t, g.command("list", "22", ""))
			lookup := voteButton(t, g.command("lookup", "22", "32"))
			require.Equal(t, button.CustomID, lookup.CustomID)
			require.Len(t, g.notices, 1)
			require.Contains(t, *g.click("vote", "22", lookup.CustomID).Content, "was kicked")
		})
	}
}

func TestVotekickRecordsDepartedTargetForGatekeep(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			g := newDiscordGuildFixture(t)
			require.Contains(t, *g.command("open", "21", "32").Content, "Your vote was recorded")
			button := voteButton(t, g.command("list", "22", ""))
			g.beforeRequest = func(path string, r *http.Request) {
				if path == "/guilds/10/members/32" && r.Method == method {
					delete(g.members, "32")
				}
			}

			result := g.click("vote", "22", button.CustomID)
			require.Contains(t, *result.Content, "already left")
			if method == http.MethodGet {
				require.Empty(t, g.kicks)
			} else {
				require.Equal(t, []string{"32"}, g.kicks)
			}
			require.Nil(t, g.command("closed", "22", "").Components)
			rejoined := g.now.Add(time.Hour)
			member := discord.Member{GuildID: 10, User: discord.User{ID: 32}, JoinedAt: &rejoined}
			rules := []model.GatekeepRule{{Name: "Prior kick", Expression: "!has_recorded_kick()", Enabled: true}}
			decision := gatekeep.EvaluateRules(10, member, rules)
			require.Empty(t, decision.Errors)
			require.False(t, decision.Admit)
			require.Equal(t, []string{"Prior kick"}, decision.FailedPrivateRules)
		})
	}
}
