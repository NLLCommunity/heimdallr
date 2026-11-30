package scheduled_tasks

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/bot"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/task"
)

func VotekickRejoinsScheduledTask(client *bot.Client) task.Task {
	store := model.GatekeepStore{DB: model.DB}
	effects := gatekeep.DiscordEffects{Client: client}
	service := gatekeep.Service{Store: store, Discord: effects, Members: effects}
	t := task.New("votekick-rejoin-retries", func(ctx context.Context) {
		holds, err := store.DueVotekickRejoins(ctx, time.Now())
		if err != nil {
			slog.Warn("could not load due votekick rejoin holds", "error", err)
			return
		}
		for _, hold := range holds {
			if ctx.Err() != nil {
				return
			}
			checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			err := service.RecheckVotekickRejoin(checkCtx, hold.GuildID, hold.UserID)
			cancel()
			if err != nil {
				slog.Warn("could not apply votekick rejoin hold", "guild_id", hold.GuildID, "user_id", hold.UserID, "error", err)
			}
		}
	}, nil, 15*time.Second, true)
	t.Start()
	return t
}
