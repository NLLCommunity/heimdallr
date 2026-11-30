package listeners

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/jellydator/ttlcache/v3"

	"github.com/NLLCommunity/heimdallr/model"
)

type activityMembership struct {
	guildID  snowflake.ID
	userID   snowflake.ID
	joinedAt time.Time
}

var votekickActivityThrough = ttlcache.New[activityMembership, snowflake.ID](
	ttlcache.WithTTL[activityMembership, snowflake.ID](time.Hour),
	ttlcache.WithCapacity[activityMembership, snowflake.ID](10_000),
)

func trackVotekickActivity(e *events.GuildMessageCreate) {
	message := e.Message
	if message.Author.Bot || message.Author.System || message.WebhookID != nil ||
		(message.Type != discord.MessageTypeDefault && message.Type != discord.MessageTypeReply) {
		return
	}
	member := message.Member
	if member == nil || member.JoinedAt == nil {
		cached, ok := e.Client().Caches.Member(e.GuildID, message.Author.ID)
		if !ok || cached.JoinedAt == nil {
			return
		}
		member = &cached
	}

	membership := activityMembership{e.GuildID, message.Author.ID, member.JoinedAt.UTC()}
	if bound := votekickActivityThrough.Get(membership); bound != nil && message.ID >= bound.Value() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	store := model.VotekickStore{DB: model.DB}
	through, err := store.RecordActivity(ctx, membership.guildID, membership.userID, membership.joinedAt, message.ID)
	if err != nil {
		slog.WarnContext(ctx, "could not track votekick activity", "guild_id", e.GuildID, "user_id", message.Author.ID, "error", err)
		return
	}
	if through != 0 {
		votekickActivityThrough.Set(membership, through, ttlcache.DefaultTTL)
	}
}
