package listeners

import (
	"log/slog"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"

	"github.com/NLLCommunity/heimdallr/model"
)

func OnVotekickMemberJoin(e *events.GuildMemberJoin) {
	member := e.Member
	if member.User.Bot || member.User.System || member.JoinedAt == nil || member.JoinedAt.IsZero() {
		return
	}
	if err := model.StartVotekickActivity(e.GuildID, member.User.ID, *member.JoinedAt); err != nil {
		slog.Warn("failed to start votekick activity tracking", "guild_id", e.GuildID, "user_id", member.User.ID, "error", err)
	}
}

func OnVotekickMemberLeave(e *events.GuildMemberLeave) {
	if err := model.EndVotekickActivity(e.GuildID, e.User.ID, e.Member.JoinedAt); err != nil {
		slog.Warn("failed to end votekick activity tracking", "guild_id", e.GuildID, "user_id", e.User.ID, "error", err)
	}
}

func OnVotekickMessageCreate(e *events.GuildMessageCreate) {
	message := e.Message
	if message.Author.Bot || message.Author.System || message.WebhookID != nil ||
		(message.Type != discord.MessageTypeDefault && message.Type != discord.MessageTypeReply) {
		return
	}

	member := message.Member
	if member == nil || member.JoinedAt == nil || member.JoinedAt.IsZero() {
		cached, ok := e.Client().Caches.Member(e.GuildID, message.Author.ID)
		if !ok || cached.JoinedAt == nil || cached.JoinedAt.IsZero() {
			return
		}
		member = &cached
	}
	if err := model.RecordVotekickMessage(e.GuildID, message.Author.ID, *member.JoinedAt, message.ID, message.CreatedAt); err != nil {
		slog.Warn("failed to record votekick activity", "guild_id", e.GuildID, "user_id", message.Author.ID, "error", err)
	}
}
