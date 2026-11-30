package listeners

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
)

// Consume the raw join payload because the typed event loses the distinction
// between omitted fields and explicit nil or zero values.
func OnGatekeepUserJoin(e *events.Raw) {
	if e.EventType != gateway.EventTypeGuildMemberAdd {
		return
	}
	payload, err := io.ReadAll(e.Payload)
	if err != nil {
		slog.Warn("could not read Gatekeep join payload", "error", err)
		return
	}
	var member discord.Member
	if err := json.Unmarshal(payload, &member); err != nil || member.GuildID == 0 || member.User.ID == 0 {
		slog.Warn("invalid Gatekeep join payload", "error", err)
		return
	}
	gatekeepEvents.submit(member.GuildID, member.User.ID, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		effects := gatekeep.DiscordEffects{Client: e.Client()}
		service := gatekeep.Service{
			Store: model.GatekeepStore{DB: model.DB}, Discord: effects, Members: effects,
			Snapshots: gatekeep.SnapshotBuilder{Lookup: gatekeep.RESTLookup{Client: e.Client().Rest}},
		}
		guild, ok := e.Client().Caches.Guild(member.GuildID)
		if !ok {
			guild = discord.Guild{ID: member.GuildID}
		}
		if err := service.Join(ctx, guild, member, payload); err != nil {
			slog.WarnContext(ctx, "Gatekeep join processing failed", "guild_id", member.GuildID, "user_id", member.User.ID, "error", err)
		}
	})
}

func OnGatekeepUserLeave(e *events.GuildMemberLeave) {
	gatekeepEvents.submit(e.GuildID, e.User.ID, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		service := gatekeep.Service{Store: model.GatekeepStore{DB: model.DB}, Members: gatekeep.DiscordEffects{Client: e.Client()}}
		var joined time.Time
		if e.Member.JoinedAt != nil {
			joined = *e.Member.JoinedAt
		}
		if !joined.IsZero() {
			votes := model.VotekickStore{DB: model.DB}
			if err := votes.ClearMembershipActivity(ctx, e.GuildID, e.User.ID, joined); err != nil {
				slog.WarnContext(ctx, "could not clear departed votekick activity", "guild_id", e.GuildID, "user_id", e.User.ID, "error", err)
			}
		}
		if err := service.Departure(ctx, e.GuildID, e.User.ID, joined); err != nil {
			slog.WarnContext(ctx, "Gatekeep departure cleanup failed", "guild_id", e.GuildID, "user_id", e.User.ID, "error", err)
		}
	})
}

// OnGatekeepGuildReady reapplies votekick holds for joins missed during downtime.
func OnGatekeepGuildReady(e *events.GuildReady) {
	go reconcileVotekickRejoins(e.GuildID, gatekeep.DiscordEffects{Client: e.Client()})
}

func OnGatekeepGuildAvailable(e *events.GuildAvailable) {
	go reconcileVotekickRejoins(e.GuildID, gatekeep.DiscordEffects{Client: e.Client()})
}

func reconcileVotekickRejoins(guildID snowflake.ID, effects gatekeep.DiscordEffects) {
	store := model.GatekeepStore{DB: model.DB}
	users, err := store.VotekickRejoinUsers(guildID)
	if err != nil {
		slog.Warn("could not load votekick rejoin holds", "guild_id", guildID, "error", err)
		return
	}
	service := gatekeep.Service{Store: store, Discord: effects, Members: effects}
	for _, userID := range users {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err := service.RecheckVotekickRejoin(ctx, guildID, userID)
		cancel()
		if err != nil {
			slog.Warn("could not reconcile votekick rejoin hold", "guild_id", guildID, "user_id", userID, "error", err)
		}
	}
}

var gatekeepEvents = gatekeepEventQueue{pending: make(map[[2]snowflake.ID]chan struct{})}

// Queue Gatekeep's network effects off the gateway read loop. Events for one
// guild member retain gateway order, including a departure queued during a join.
type gatekeepEventQueue struct {
	mu      sync.Mutex
	pending map[[2]snowflake.ID]chan struct{}
}

func (q *gatekeepEventQueue) submit(guild, user snowflake.ID, handle func()) <-chan struct{} {
	key := [2]snowflake.ID{guild, user}
	done := make(chan struct{})
	q.mu.Lock()
	previous := q.pending[key]
	q.pending[key] = done
	q.mu.Unlock()
	go func() {
		if previous != nil {
			<-previous
		}
		defer func() {
			q.mu.Lock()
			if q.pending[key] == done {
				delete(q.pending, key)
			}
			q.mu.Unlock()
			close(done)
		}()
		handle()
	}()
	return done
}
