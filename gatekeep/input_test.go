package gatekeep

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestInputContract(t *testing.T) {
	encoded, err := json.Marshal(Input{})
	require.NoError(t, err)
	var data map[string]any
	require.NoError(t, json.Unmarshal(encoded, &data))
	fields := []string{
		"username", "display_name", "nickname", "names", "account_age", "bot", "server_tag",
		"did_rejoin", "automod_quarantined_username", "automod_quarantined_guild_tag", "available",
	}
	require.Len(t, data, len(fields))
	var reference []string
	for _, field := range InputFields() {
		reference = append(reference, field.Path)
	}
	require.ElementsMatch(t, fields, reference)
	for _, field := range fields {
		require.Contains(t, data, field)
	}
	require.Nil(t, data["server_tag"])
}

func TestSnapshotEnrichment(t *testing.T) {
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	userID := snowflake.New(at.Add(-720 * time.Hour))
	lookup := &snapshotLookup{
		member: `{"user":{"id":"` + userID.String() + `","username":"changed","global_name":null},"nick":"Nickname","flags":129,"joined_at":"2026-11-29T11:00:00Z"}`,
		user:   `{"id":"` + userID.String() + `","primary_guild":{"identity_enabled":true,"tag":"TAG"}}`,
	}
	clockCalls := 0
	builder := SnapshotBuilder{Lookup: lookup, Now: func() time.Time { clockCalls++; return at }}
	member := discord.Member{GuildID: 42, User: discord.User{ID: userID, Username: "Original"}}
	input, joined := builder.Build(context.Background(), 42, member, nil, []string{"names", "server_tag", "account_age", "did_rejoin"})
	require.Equal(t, 1, lookup.members)
	require.Equal(t, 1, lookup.users)
	require.Equal(t, 1, clockCalls)
	require.Equal(t, 720*time.Hour, input.AccountAge)
	require.Equal(t, at.Add(-time.Hour), *joined)
	require.Equal(t, "Original", input.Username)
	require.Empty(t, input.DisplayName)
	require.Equal(t, []string{"Original", "Nickname"}, input.Names)
	require.True(t, input.Available["names"])
	require.True(t, input.Available["server_tag"])
	require.Equal(t, "TAG", *input.ServerTag)
	require.True(t, input.DidRejoin)
	require.True(t, input.AutoModQuarantinedUsername)
	require.False(t, input.AutoModQuarantinedGuildTag)

	lookup.members, lookup.users = 0, 0
	member.JoinedAt = joined
	input, _ = builder.Build(context.Background(), 42, member, nil, []string{"account_age"})
	require.Zero(t, lookup.members)
	require.Zero(t, lookup.users)
	require.False(t, input.Available["server_tag"])
}

func TestSnapshotNamesAndSignalsFromGateway(t *testing.T) {
	now := time.Now()
	member := discord.Member{GuildID: 42, User: discord.User{ID: 23}, JoinedAt: &now}
	lookup := &snapshotLookup{}
	builder := SnapshotBuilder{Lookup: lookup}
	payload := json.RawMessage(`{"guild_id":"42","user":{"id":"23","username":"same","global_name":"Display"},"nick":"same","flags":1024}`)
	input, _ := builder.Build(context.Background(), 42, member, payload, []string{"names", "bot", "did_rejoin", "automod_quarantined_guild_tag"})
	require.Zero(t, lookup.members)
	require.Zero(t, lookup.users)
	require.Equal(t, []string{"same", "Display"}, input.Names)
	require.True(t, input.Available["names"])
	require.True(t, input.Available["bot"])
	require.False(t, input.Bot)
	require.True(t, input.Available["did_rejoin"])
	require.False(t, input.DidRejoin)
	require.True(t, input.AutoModQuarantinedGuildTag)

	lookup.member = `{"user":{"id":"23"},"flags":0}`
	input, _ = builder.Build(context.Background(), 42, member, json.RawMessage(`{"user":{"id":"23","bot":true}}`), []string{"did_rejoin"})
	require.Equal(t, 1, lookup.members)
	require.True(t, input.Bot)
	require.True(t, input.Available["did_rejoin"])
	require.False(t, input.DidRejoin)
}

func TestSnapshotTagAvailability(t *testing.T) {
	for _, tc := range []struct {
		payload   string
		available bool
		wantTag   string
	}{
		{`"primary_guild":{"identity_enabled":true,"tag":"NLL"}`, true, "NLL"},
		{`"primary_guild":{"identity_enabled":false,"tag":"NLL"}`, true, ""},
		{`"primary_guild":{"identity_enabled":null}`, true, ""},
		{`"primary_guild":null`, true, ""},
		{`"primary_guild":{"identity_enabled":true}`, false, ""},
		{`"primary_guild":{}`, false, ""},
		{`"other":null`, false, ""},
	} {
		t.Run(tc.payload, func(t *testing.T) {
			lookup := &snapshotLookup{
				member: `{"user":{"id":"23","global_name":null},"nick":null}`,
				user:   `{"id":"23",` + tc.payload + `}`,
			}
			input, err := (SnapshotBuilder{Lookup: lookup}).BuildMember(context.Background(), 42, 23, []string{"server_tag", "nickname"})
			require.NoError(t, err)
			require.Equal(t, 1, lookup.members)
			require.Equal(t, 1, lookup.users)
			require.True(t, input.Available["display_name"])
			require.True(t, input.Available["nickname"])
			require.Equal(t, tc.available, input.Available["server_tag"])
			if tc.wantTag == "" {
				require.Nil(t, input.ServerTag)
			} else {
				require.Equal(t, tc.wantTag, *input.ServerTag)
			}
		})
	}
}

type snapshotLookup struct {
	member  string
	user    string
	members int
	users   int
}

func (l *snapshotLookup) PublicUser(context.Context, snowflake.ID) (json.RawMessage, error) {
	l.users++
	return json.RawMessage(l.user), nil
}

func (l *snapshotLookup) GuildMember(context.Context, snowflake.ID, snowflake.ID) (json.RawMessage, error) {
	l.members++
	return json.RawMessage(l.member), nil
}
