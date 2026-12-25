package votekick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

type moderatorNotice struct {
	channelID, messageID snowflake.ID

	mu          sync.Mutex
	latestVotes int
}

func openingNoticeContent(b ballot) string {
	return fmt.Sprintf("Vote kick opened for <@%s> by <@%s>. Voting ends <t:%d:F>.",
		b.targetID, b.openerID, b.expiresAt.Unix())
}

func notifyModerators(api rest.Rest, b ballot) (*moderatorNotice, error) {
	settings, err := model.GetGuildSettings(b.guildID)
	if err != nil {
		return nil, err
	}
	channelID := settings.ModeratorChannel
	if channelID == 0 {
		return nil, errors.New("no moderator channel is configured")
	}

	channel, err := api.GetChannel(channelID)
	if err != nil {
		return nil, err
	}
	guildChannel, ok := channel.(discord.GuildChannel)
	if !ok || guildChannel.GuildID() != b.guildID ||
		(channel.Type() != discord.ChannelTypeGuildText && channel.Type() != discord.ChannelTypeGuildNews) {
		return nil, errors.New("configured moderator channel is not a text channel in this guild")
	}

	message, err := api.CreateMessage(channelID, discord.NewMessageCreate().
		WithContent(openingNoticeContent(b)).
		WithAllowedMentions(noMentions()))
	if err != nil {
		return nil, err
	}
	if message == nil || message.ID == 0 {
		return nil, errors.New("moderator notice response did not include a message ID")
	}
	return &moderatorNotice{channelID: channelID, messageID: message.ID}, nil
}

func (n *moderatorNotice) update(api rest.Rest, b ballot, voters []snowflake.ID) {
	n.mu.Lock()
	defer n.mu.Unlock()

	// A timeout can mean Discord applied the edit before we got the reply.
	// An older vote snapshot must never overwrite a newer attempted update.
	if len(voters) <= n.latestVotes {
		return
	}
	n.latestVotes = len(voters)
	n.edit(api, b, moderatorVoteUpdate(b, voters))
}

// Only unactivated ballots can be cancelled, so no tally edits can race this edit.
func (n *moderatorNotice) cancel(api rest.Rest, b ballot) {
	content := fmt.Sprintf("Vote kick for <@%s> requested by <@%s> was cancelled before voting began.", b.targetID, b.openerID)
	n.edit(api, b, discord.NewMessageUpdate().WithContent(content).WithAllowedMentions(noMentions()))
}

func (n *moderatorNotice) edit(api rest.Rest, b ballot, update discord.MessageUpdate) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := api.UpdateMessage(n.channelID, n.messageID, update, rest.WithCtx(ctx))
	if err != nil {
		slog.Warn("failed to update votekick moderator notice", "guild_id", b.guildID, "message_id", n.messageID, "error", err)
	}
}

func moderatorVoteUpdate(b ballot, voters []snowflake.ID) discord.MessageUpdate {
	const maxMessageContent = 2000
	header := fmt.Sprintf("%s\nVotes (%d/%d): ", openingNoticeContent(b), len(voters), b.requiredVotes)
	update := discord.NewMessageUpdate().WithAllowedMentions(noMentions())

	mentions := make([]string, 0, len(voters))
	for _, voter := range voters {
		mentions = append(mentions, fmt.Sprintf("<@%s>", voter))
	}
	content := header + strings.Join(mentions, ", ")
	if len(content) <= maxMessageContent {
		return update.WithContent(content)
	}

	var ids strings.Builder
	for _, voter := range voters {
		fmt.Fprintln(&ids, voter)
	}
	return update.WithContent(header+"See the attached voter list.").
		AddFile("voters.txt", "Supporting voter IDs", strings.NewReader(ids.String()))
}

func (n *moderatorNotice) kickReason(guildID snowflake.ID, voters []snowflake.ID) string {
	const maxEncodedReason = 512
	header := fmt.Sprintf("Vote kick passed with %d votes. Voter IDs: ", len(voters))
	ids := make([]string, 0, len(voters))
	for _, voter := range voters {
		ids = append(ids, voter.String())
	}
	reason := header + strings.Join(ids, ", ")
	if len(url.QueryEscape(reason)) <= maxEncodedReason {
		return reason
	}

	suffix := " ... Full voter list: " + discord.MessageURL(guildID, n.channelID, n.messageID)
	reason = header
	for i, id := range ids {
		if i != 0 {
			id = ", " + id
		}
		if len(url.QueryEscape(reason+id+suffix)) > maxEncodedReason {
			break
		}
		reason += id
	}
	return reason + suffix
}
