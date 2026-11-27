package listeners

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTruncateContent_AsciiUnderLimit(t *testing.T) {
	got := truncateContent("hello", 10)
	assert.Equal(t, "hello", got)
}

func TestTruncateContent_AsciiOverLimit(t *testing.T) {
	got := truncateContent("abcdefghij", 5)
	// Marker counts toward the 5-rune budget: 4 content runes + "…" = 5 runes.
	assert.Equal(t, "abcd"+truncationMarker, got)
	assert.Equal(t, 5, utf8.RuneCountInString(got))
}

// A long string of 4-byte runes (𝓐 = U+1D4D0) — byte-slicing at an arbitrary
// index would corrupt the codepoint. truncateContent must cut on a rune
// boundary.
func TestTruncateContent_MultiByteRune_CutsOnBoundary(t *testing.T) {
	const r = "𝓐" // 4 bytes
	var in strings.Builder
	for range 10 {
		in.WriteString(r)
	}
	got := truncateContent(in.String(), 5)
	assert.Equal(t, 5, utf8.RuneCountInString(got), "result must not exceed maxRunes")
	assert.True(t, utf8.ValidString(got), "result must be valid UTF-8")
}

// When maxRunes is smaller than the truncation marker (currently 1 rune, so
// only maxRunes == 0 hits this), truncateContent must still honour its
// "at most maxRunes runes" contract rather than returning the over-limit
// input unchanged.
func TestTruncateContent_MaxRunesSmallerThanMarker(t *testing.T) {
	got := truncateContent("abcdefghij", 0)
	assert.LessOrEqual(t, utf8.RuneCountInString(got), 0, "result must not exceed maxRunes")
	assert.True(t, utf8.ValidString(got), "result must be valid UTF-8")
}

func timeoutReportForTest(msgs []*messageDetails) discord.MessageCreate {
	e := &events.GuildMessageCreate{GenericGuildMessage: &events.GenericGuildMessage{
		Message: discord.Message{Author: discord.User{Username: "spammer"}},
	}}
	return createTimeoutMessage(e, msgs, len(msgs))
}

func reportEntryForTest(t *testing.T, component discord.LayoutComponent) (string, string) {
	t.Helper()
	container, ok := component.(discord.ContainerComponent)
	require.True(t, ok, "expected a message group, got %T", component)
	require.Len(t, container.Components, 2)
	content, ok := container.Components[0].(discord.TextDisplayComponent)
	require.True(t, ok)
	channels, ok := container.Components[1].(discord.TextDisplayComponent)
	require.True(t, ok)
	return content.Content, channels.Content
}

func TestCreateTimeoutMessage_GroupsRepeatedText(t *testing.T) {
	msgs := []*messageDetails{
		{Content: "Buy our wonderful products today!", ChannelID: 20},
		{Content: "Buy our wonderful products today!", ChannelID: 10},
		{Content: "Buy our wonderful products today!", ChannelID: 20},
		{Content: "A completely unrelated message.", ChannelID: 30},
		{Content: "Buy our wonderful products today!", ChannelID: 10},
	}
	report := timeoutReportForTest(msgs)
	require.Len(t, report.Components, 3, "summary plus two distinct texts")
	summary := report.Components[0].(discord.TextDisplayComponent).Content
	assert.Contains(t, summary, "Deleted 5 messages.")
	content, channels := reportEntryForTest(t, report.Components[1])
	assert.Equal(t, ">>> Buy our wonderful products today!", content)
	assert.Equal(t, "-# Channels: <#20> ×2, <#10> ×2", channels)
	content, channels = reportEntryForTest(t, report.Components[2])
	assert.Equal(t, ">>> A completely unrelated message.", content)
	assert.Equal(t, "-# Channels: <#30> ×1", channels)
}

func TestCreateTimeoutMessage_GroupsOnlyIdenticalText(t *testing.T) {
	cases := []struct {
		name    string
		first   string
		second  string
		grouped bool
	}{
		{name: "identical long text", first: "abcdefghijklmnopqrst", second: "abcdefghijklmnopqrst", grouped: true},
		{name: "one edit within threshold", first: "abcdefghijklmnopqrst", second: "abcdefghijklmnopqrs!"},
		{name: "whitespace variation", first: "abcdefghij klmnopqrst", second: "abc\tdef\u00a0ghi\u202fjkl\u200bmnopqrst"},
		{name: "outside threshold", first: "abcdefghijklmnopqrst", second: "abcdefghijklmnopqr!!"},
		{name: "identical short text", first: "hello", second: "hello", grouped: true},
		{name: "distinct short text", first: "hello", second: "hell!"},
		{name: "identical empty text", grouped: true},
		{name: "unicode rune threshold", first: "你好世界你好世界你好世界你好世界你好世界", second: "你好世界你好世界你好世界你好世界你好世！"},
		{name: "compare before truncation", first: strings.Repeat("a", 500) + strings.Repeat("b", 100), second: strings.Repeat("a", 500) + strings.Repeat("c", 100)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report := timeoutReportForTest([]*messageDetails{
				{Content: tc.first, ChannelID: 1},
				{Content: tc.second, ChannelID: 2},
			})
			if tc.grouped {
				require.Len(t, report.Components, 2)
				content, channels := reportEntryForTest(t, report.Components[1])
				assert.Equal(t, ">>> "+tc.first, content, "keep the first original text as representative")
				assert.Equal(t, "-# Channels: <#1> ×1, <#2> ×1", channels)
			} else {
				require.Len(t, report.Components, 3, "distinct texts must remain separate")
			}
		})
	}
}

func TestCreateTimeoutMessage_PreservesVariantTextAndChannelCounts(t *testing.T) {
	report := timeoutReportForTest([]*messageDetails{
		{Content: "Buy our wonderful products today!", ChannelID: 10},
		{Content: "Buy our wonderful products today?", ChannelID: 20},
		{Content: "Buy our wonderful products today!", ChannelID: 10},
		{Content: "Buy our wonderful products today?", ChannelID: 10},
		{Content: "Buy our wonderful products today!", ChannelID: 30},
		{Content: "Buy our wonderful products today?", ChannelID: 20},
	})
	require.Len(t, report.Components, 3, "each unique variant should be displayed once")
	content, channels := reportEntryForTest(t, report.Components[1])
	assert.Equal(t, ">>> Buy our wonderful products today!", content)
	assert.Equal(t, "-# Channels: <#10> ×2, <#30> ×1", channels)
	content, channels = reportEntryForTest(t, report.Components[2])
	assert.Equal(t, ">>> Buy our wonderful products today?", content)
	assert.Equal(t, "-# Channels: <#20> ×2, <#10> ×1", channels)
}

func TestCreateTimeoutMessage_DuplicatesDoNotConsumeReportBudget(t *testing.T) {
	msgs := make([]*messageDetails, 0, 20)
	for range 19 {
		msgs = append(msgs, &messageDetails{Content: strings.Repeat("spam", 150), ChannelID: 1})
	}
	msgs = append(msgs, &messageDetails{Content: "A completely different message", ChannelID: 2})
	report := timeoutReportForTest(msgs)
	require.Len(t, report.Components, 3)
	content, channels := reportEntryForTest(t, report.Components[1])
	assert.Equal(t, 504, utf8.RuneCountInString(content), "quote prefix plus 500-rune truncated content")
	assert.True(t, strings.HasSuffix(content, "…"))
	assert.Equal(t, "-# Channels: <#1> ×19", channels)
	content, _ = reportEntryForTest(t, report.Components[2])
	assert.Equal(t, ">>> A completely different message", content)
}

func TestCreateTimeoutMessage_ListsEveryChannelInGroup(t *testing.T) {
	msgs := make([]*messageDetails, 20)
	for i := range msgs {
		msgs[i] = &messageDetails{Content: "Repeated message text", ChannelID: snowflake.ID(i + 1)}
	}
	report := timeoutReportForTest(msgs)
	require.Len(t, report.Components, 2)
	_, channels := reportEntryForTest(t, report.Components[1])
	for i := range msgs {
		assert.Contains(t, channels, fmt.Sprintf("<#%d> ×1", i+1))
	}
}

func TestCreateTimeoutMessage_OmissionCountsGroups(t *testing.T) {
	var msgs []*messageDetails
	for i := range 10 {
		for range 2 {
			msgs = append(msgs, &messageDetails{Content: fmt.Sprintf("text %d", i), ChannelID: 1})
		}
	}
	report := timeoutReportForTest(msgs)
	require.Len(t, report.Components, 10, "summary, eight groups, and omission notice")
	notice := report.Components[9].(discord.TextDisplayComponent).Content
	assert.Contains(t, notice, "2 more message group(s) omitted.")
}

func TestCreateTimeoutMessage_RespectsDiscordLimits(t *testing.T) {
	msgs := make([]*messageDetails, 20)
	for i := range msgs {
		msgs[i] = &messageDetails{Content: strings.Repeat(string(rune('界'+i)), 600), ChannelID: snowflake.ID(i + 1)}
	}
	report := timeoutReportForTest(msgs)
	assert.LessOrEqual(t, len(report.Components), 10)
	totalComponents, totalText := 0, 0
	for _, component := range report.Components {
		totalComponents++
		switch c := component.(type) {
		case discord.TextDisplayComponent:
			totalText += utf8.RuneCountInString(c.Content)
		case discord.ContainerComponent:
			for _, child := range c.Components {
				totalComponents++
				text := child.(discord.TextDisplayComponent).Content
				assert.True(t, utf8.ValidString(text))
				totalText += utf8.RuneCountInString(text)
			}
		}
	}
	assert.LessOrEqual(t, totalComponents, 40)
	assert.LessOrEqual(t, totalText, 4000)
	notice := report.Components[len(report.Components)-1].(discord.TextDisplayComponent).Content
	assert.Contains(t, notice, "13 more message group(s) omitted.")
}

func TestCompareToPreviousMessages_SimilarityRules(t *testing.T) {
	cases := []struct {
		name     string
		current  string
		previous string
		want     bool
	}{
		{name: "identical", current: "abcdefghijklmnopqrst", previous: "abcdefghijklmnopqrst", want: true},
		{name: "one edit", current: "abcdefghijklmnopqrs!", previous: "abcdefghijklmnopqrst", want: true},
		{name: "two edits", current: "abcdefghijklmnopqr!!", previous: "abcdefghijklmnopqrst"},
		{name: "short identical messages do not trigger", current: "hello", previous: "hello"},
		{name: "whitespace removed", current: "abc def ghi j", previous: "abcdefghij", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := compareToPreviousMessages(&messageDetails{Content: tc.current}, userMessagesInfo{
				Messages: []*messageDetails{{Content: tc.previous}},
			})
			assert.Equal(t, tc.want, got)
		})
	}
}
