package votekick

import (
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestVotekickLongRosterFitsDiscordLimits(t *testing.T) {
	b := ballot{guildID: 10, targetID: 32, openerID: 21, requiredVotes: 100}
	n := moderatorNotice{channelID: 200, messageID: 2001}
	voters := make([]snowflake.ID, 100)
	for i := range voters {
		voters[i] = 1000000000000000000 + snowflake.ID(i)
	}

	update := moderatorVoteUpdate(b, voters)
	require.LessOrEqual(t, len(*update.Content), 2000)
	require.Contains(t, *update.Content, "Votes (100/100)")
	require.Len(t, update.Files, 1)
	data, err := io.ReadAll(update.Files[0].Reader)
	require.NoError(t, err)
	ids := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.Len(t, ids, 100)
	require.Equal(t, "1000000000000000000", ids[0])
	require.Equal(t, "1000000000000000099", ids[99])

	reason := n.kickReason(b.guildID, voters)
	require.LessOrEqual(t, len(url.QueryEscape(reason)), 512)
	require.Contains(t, reason, "100 votes")
	require.Contains(t, reason, ids[0])
	require.Contains(t, reason, "https://discord.com/channels/10/200/2001")
}

func TestVotekickNoticeIgnoresOlderVoteSnapshots(t *testing.T) {
	g := newDiscordGuildFixture(t)
	b := ballot{guildID: 10, targetID: 32, openerID: 21, requiredVotes: 3, expiresAt: g.now}
	n := moderatorNotice{channelID: 200, messageID: 2001}

	n.update(g.client.Rest, b, []snowflake.ID{21, 22, 23})
	n.update(g.client.Rest, b, []snowflake.ID{21, 22})
	edits := g.noticeEdits["2001"]
	require.Len(t, edits, 1)
	require.Contains(t, *edits[0].Content, "Votes (3/3): <@21>, <@22>, <@23>")
}
