package model

import (
	"context"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestVotekickActivityStartsAtThresholdForCurrentMembership(t *testing.T) {
	ctx := context.Background()
	store := VotekickStore{DB: openGatekeepTestDB(t)}
	joined := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	first := snowflake.New(joined.Add(time.Minute))
	second := snowflake.New(joined.Add(2 * time.Minute))
	third := snowflake.New(joined.Add(3 * time.Minute))
	for _, message := range []snowflake.ID{third, second, third} {
		_, err := store.RecordActivity(ctx, 42, 23, joined, message)
		require.NoError(t, err)
	}
	started, err := store.ActivityStart(ctx, 42, 23, joined, 3)
	require.NoError(t, err)
	require.True(t, started.IsZero())

	_, err = store.RecordActivity(ctx, 42, 23, joined, first)
	require.NoError(t, err)
	started, err = store.ActivityStart(ctx, 42, 23, joined, 2)
	require.NoError(t, err)
	require.True(t, started.Equal(second.Time()))
	started, err = store.ActivityStart(ctx, 43, 23, joined, 2)
	require.NoError(t, err)
	require.True(t, started.IsZero())

	rejoined := joined.Add(time.Hour)
	_, err = store.RecordActivity(ctx, 42, 23, rejoined, snowflake.New(rejoined.Add(time.Minute)))
	require.NoError(t, err)
	_, err = store.RecordActivity(ctx, 42, 23, joined, third)
	require.NoError(t, err)
	require.NoError(t, store.ClearMembershipActivity(ctx, 42, 23, joined))
	started, err = store.ActivityStart(ctx, 42, 23, rejoined, 2)
	require.NoError(t, err)
	require.True(t, started.IsZero())
	started, err = store.ActivityStart(ctx, 42, 23, rejoined, 1)
	require.NoError(t, err)
	require.True(t, started.Equal(rejoined.Add(time.Minute)))
}

func TestVotekickActivityCapStillAcceptsEarlierMessages(t *testing.T) {
	ctx := context.Background()
	store := VotekickStore{DB: openGatekeepTestDB(t)}
	joined := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	var through snowflake.ID
	for i := 1; i <= MaxVotekickActivityMessages; i++ {
		var err error
		through, err = store.RecordActivity(ctx, 42, 23, joined, snowflake.New(joined.Add(time.Duration(i)*time.Second)))
		require.NoError(t, err)
	}
	require.Equal(t, snowflake.New(joined.Add(MaxVotekickActivityMessages*time.Second)), through)
	skipped, err := store.RecordActivity(ctx, 42, 23, joined, snowflake.New(joined.Add(time.Minute*10)))
	require.NoError(t, err)
	require.Equal(t, through, skipped)
	revised, err := store.RecordActivity(ctx, 42, 23, joined, snowflake.New(joined))
	require.NoError(t, err)
	require.Equal(t, snowflake.New(joined.Add((MaxVotekickActivityMessages-1)*time.Second)), revised)
}
