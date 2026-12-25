package listeners

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/audit"
	"github.com/NLLCommunity/heimdallr/model"
)

func TestMemberUpdateEnrichmentTargets_TimeoutAddVsClear(t *testing.T) {
	cases := []struct {
		name    string
		changes []discord.AuditLogChange
		want    []audit.EventType
	}{
		{
			name: "timeout set produces timeout_add",
			changes: []discord.AuditLogChange{
				{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte(`"2025-01-01T00:00:00Z"`)},
			},
			want: []audit.EventType{audit.EventMemberTimeoutAdd},
		},
		{
			name: "timeout cleared (null new_value) produces timeout_clear",
			changes: []discord.AuditLogChange{
				{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte(`null`)},
			},
			want: []audit.EventType{audit.EventMemberTimeoutClear},
		},
		{
			name: "timeout cleared (empty new_value) produces timeout_clear",
			changes: []discord.AuditLogChange{
				{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: nil},
			},
			want: []audit.EventType{audit.EventMemberTimeoutClear},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := memberUpdateEnrichmentTargets(tc.changes)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestMemberUpdateEnrichmentTargets_NickChange(t *testing.T) {
	got := memberUpdateEnrichmentTargets([]discord.AuditLogChange{
		{Key: discord.AuditLogChangeKeyNick, NewValue: []byte(`"new nick"`)},
	})
	assert.Equal(t, []audit.EventType{audit.EventMemberNickChange}, got)
}

// Role add + remove in one native entry must produce exactly one
// EventMemberRoleChange, not two. The de-dup matters because a stray
// second TryEnrich(MatchFirst) would buffer an enrichment that could
// latch onto the next unrelated gateway event within pendingTTL.
func TestMemberUpdateEnrichmentTargets_RoleAddAndRemoveDedup(t *testing.T) {
	got := memberUpdateEnrichmentTargets([]discord.AuditLogChange{
		{Key: discord.AuditLogChangeKeyRoleAdd, NewValue: []byte(`[{"id":"1","name":"foo"}]`)},
		{Key: discord.AuditLogChangeKeyRoleRemove, NewValue: []byte(`[{"id":"2","name":"bar"}]`)},
	})
	assert.Equal(t, []audit.EventType{audit.EventMemberRoleChange}, got)
}

// A native entry with nick AND timeout in the same payload should produce
// both event types, in the order the changes appeared (nick first).
func TestMemberUpdateEnrichmentTargets_CombinedNickAndTimeout(t *testing.T) {
	got := memberUpdateEnrichmentTargets([]discord.AuditLogChange{
		{Key: discord.AuditLogChangeKeyNick, NewValue: []byte(`"new nick"`)},
		{Key: discord.AuditLogChangeKeyCommunicationDisabledUntil, NewValue: []byte(`"2025-01-01T00:00:00Z"`)},
	})
	assert.Equal(t, []audit.EventType{audit.EventMemberNickChange, audit.EventMemberTimeoutAdd}, got)
}

// Empty / unrecognised change keys fall back to the legacy EventMemberUpdate.
// Otherwise unmapped Discord changes would silently drop the actor
// attribution.
func TestMemberUpdateEnrichmentTargets_FallbackOnUnknownKeys(t *testing.T) {
	got := memberUpdateEnrichmentTargets([]discord.AuditLogChange{
		{Key: discord.AuditLogChangeKey("unmapped_field"), NewValue: []byte(`"x"`)},
	})
	assert.Equal(t, []audit.EventType{audit.EventMemberUpdate}, got)

	got = memberUpdateEnrichmentTargets(nil)
	assert.Equal(t, []audit.EventType{audit.EventMemberUpdate}, got)
}

func TestAuditEntryCount(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		name string
		in   *string
		want int
	}{
		{"nil", nil, 0},
		{"empty", str(""), 0},
		{"unparseable", str("not a number"), 0},
		{"negative", str("-5"), 0},
		{"zero", str("0"), 0},
		{"positive", str("42"), 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, auditEntryCount(tc.in))
		})
	}
}

type nativeKickREST struct{ rest.Rest }

func (nativeKickREST) GetUser(id snowflake.ID, _ ...rest.RequestOpt) (*discord.User, error) {
	return &discord.User{ID: id, Username: "member"}, nil
}

func (nativeKickREST) GetMember(_, id snowflake.ID, _ ...rest.RequestOpt) (*discord.Member, error) {
	return &discord.Member{User: discord.User{ID: id, Username: "moderator"}}, nil
}

func TestNativeKickRecordsHistoryWithoutAuditLogging(t *testing.T) {
	original := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "native-kick.db"))
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = original; require.NoError(t, conn.Close()) })
	const guildID = 1920
	audit.InvalidateShouldLogCache(guildID)
	t.Cleanup(func() { audit.InvalidateShouldLogCache(guildID) })

	target := snowflake.ID(2000)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	client := &bot.Client{Rest: nativeKickREST{}, Caches: cache.New(cache.WithCaches(cache.FlagMembers))}
	for _, timestamp := range []time.Time{now, now, now.Add(-time.Hour)} {
		OnAuditNativeEnrichment(&events.GuildAuditLogEntryCreate{
			GenericGuild: &events.GenericGuild{GenericEvent: events.NewGenericEvent(client, 0, 0), GuildID: guildID},
			AuditLogEntry: discord.AuditLogEntry{ID: snowflake.New(timestamp), UserID: 3000,
				TargetID: &target, ActionType: discord.AuditLogEventMemberKick},
		})
	}
	kick, err := model.GetLastRecordedKick(guildID, target)
	require.NoError(t, err)
	require.NotNil(t, kick)
	require.True(t, now.Equal(*kick))
	var auditCount int64
	require.NoError(t, db.Model(&model.AuditLogEntry{}).Count(&auditCount).Error)
	require.Zero(t, auditCount)
}
