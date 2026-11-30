package model

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestVotekickPersistenceAndDeadline(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "votekick.db")
	previous := DB
	t.Cleanup(func() { DB = previous })
	db, err := InitDB(path)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	store := VotekickStore{DB: db}
	settings, err := GetGuildSettings(42)
	require.NoError(t, err)
	require.False(t, settings.VotekickEnabled)
	require.False(t, settings.VotekickAutoTimeout)
	require.Equal(t, 24, settings.VotekickNewcomerHours)
	require.Equal(t, 5, settings.VotekickDurationMinutes)
	require.Equal(t, 5, settings.VotekickMinimumYes)
	settings.VotekickEnabled = true
	require.NoError(t, UpdateGuildSettingsColumns(settings, "VotekickEnabled"))

	now := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	vote := VotekickVote{
		GuildID: 42, ChannelID: 10, TargetID: 100, TargetJoinedAt: now.Add(-time.Hour),
		VoterCutoff: now.Add(-24 * time.Hour), Deadline: now.Add(5 * time.Minute), MinimumYes: 5,
	}
	duplicate := vote
	require.NoError(t, store.Reserve(ctx, &vote))
	require.ErrorIs(t, store.Reserve(ctx, &duplicate), ErrVotekickActive)
	otherGuild := duplicate
	otherGuild.GuildID = 43
	require.NoError(t, store.Reserve(ctx, &otherGuild))
	require.ErrorIs(t, store.Open(ctx, otherGuild, 21), ErrVotekickDisabled)
	require.NoError(t, store.ReleaseReservation(ctx, otherGuild.ID))
	require.NoError(t, store.Open(ctx, vote, 20))
	require.ErrorIs(t, store.Cast(ctx, 42, 10, 20, 300, true, now), ErrVotekickClosed)
	require.NoError(t, store.ConfirmPublication(ctx, vote.ID, now))

	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for _, yes := range []bool{true, false} {
		wg.Go(func() { errors <- store.Cast(ctx, 42, 10, 20, 300, yes, now) })
	}
	wg.Wait()
	close(errors)
	var accepted, duplicates int
	for err := range errors {
		if err == nil {
			accepted++
		} else {
			require.ErrorIs(t, err, ErrVotekickDuplicate)
			duplicates++
		}
	}
	require.Equal(t, 1, accepted)
	require.Equal(t, 1, duplicates)
	require.ErrorIs(t, store.Cast(ctx, 43, 10, 20, 301, true, now), ErrVotekickClosed)
	require.ErrorIs(t, store.Cast(ctx, 42, 11, 20, 301, true, now), ErrVotekickClosed)
	require.ErrorIs(t, store.Cast(ctx, 42, 10, 20, 301, true, vote.Deadline), ErrVotekickClosed)
	require.NoError(t, store.Cast(ctx, 42, 10, 20, 301, true, now))
	require.NoError(t, store.Cast(ctx, 42, 10, 20, 302, false, now))
	settings.VotekickEnabled = false
	require.NoError(t, UpdateGuildSettingsColumns(settings, "VotekickEnabled"))
	require.ErrorIs(t, store.Cast(ctx, 42, 10, 20, 303, true, now), ErrVotekickDisabled)
	require.NoError(t, sqlDB.Close())

	db, err = InitDB(path)
	require.NoError(t, err)
	reopened, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })
	store = VotekickStore{DB: db}
	_, err = store.Claim(ctx, vote.ID, vote.Deadline.Add(-time.Nanosecond))
	require.ErrorIs(t, err, ErrVotekickNotDue)
	claimed, err := store.Claim(ctx, vote.ID, vote.Deadline)
	require.NoError(t, err)
	require.True(t, claimed.TargetJoinedAt.Equal(vote.TargetJoinedAt))
	require.Equal(t, 3, claimed.Yes+claimed.No)
	require.Positive(t, claimed.Yes)
	require.Positive(t, claimed.No)
	_, err = store.Claim(ctx, vote.ID, vote.Deadline)
	require.ErrorIs(t, err, ErrVotekickNotDue)

	require.NoError(t, store.Finish(ctx, claimed.ID, "Vote closed."))
	results, err := store.PendingDeliveries(ctx, vote.Deadline)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, "Vote closed.", results[0].Result)
	var ballots int64
	require.NoError(t, db.Model(&VotekickBallot{}).Where("vote_id = ?", claimed.ID).Count(&ballots).Error)
	require.Zero(t, ballots)
	require.NoError(t, store.SaveDeliveries(ctx, claimed.ID, VotekickDeliveries{
		OpeningNotice: true, ClosingNotice: true, PublicResult: true,
	}))
	_, err = store.Find(ctx, 42, 10, 20)
	require.ErrorIs(t, err, ErrVotekickClosed)

	require.NoError(t, store.Reserve(ctx, &duplicate))
}

func TestVotekickStaysOpenAfterMinimumUntilQuorumOrCutoff(t *testing.T) {
	db := openGatekeepTestDB(t)
	store := VotekickStore{DB: db}
	require.NoError(t, db.Create(&GuildSettings{GuildID: 42, VotekickEnabled: true}).Error)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	minimum := now.Add(5 * time.Minute)
	cutoff := now.Add(15 * time.Minute)

	open := func(target snowflake.ID) VotekickVote {
		vote := VotekickVote{GuildID: 42, ChannelID: 10, TargetID: target, MinimumYes: 2, ActionAfter: &minimum, Deadline: cutoff}
		require.NoError(t, store.Reserve(ctx, &vote))
		require.NoError(t, store.Open(ctx, vote, target))
		require.NoError(t, store.ConfirmPublication(ctx, vote.ID, now))
		return vote
	}
	vote := open(200)
	_, err := store.Claim(ctx, vote.ID, minimum)
	require.ErrorIs(t, err, ErrVotekickNotDue)
	require.NoError(t, store.Cast(ctx, 42, 10, 200, 101, true, minimum))
	require.NoError(t, store.Cast(ctx, 42, 10, 200, 102, true, minimum.Add(time.Minute)))
	claimed, err := store.Claim(ctx, vote.ID, minimum.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, claimed.Passed())

	expiring := open(201)
	require.NoError(t, store.Cast(ctx, 42, 10, 201, 102, true, minimum))
	require.ErrorIs(t, store.Cast(ctx, 42, 10, 201, 103, true, cutoff), ErrVotekickClosed)
	claimed, err = store.Claim(ctx, expiring.ID, cutoff)
	require.NoError(t, err)
	require.False(t, claimed.Passed())

	early := open(202)
	require.NoError(t, store.Cast(ctx, 42, 10, 202, 101, true, now))
	require.NoError(t, store.Cast(ctx, 42, 10, 202, 102, true, now))
	_, err = store.Claim(ctx, early.ID, minimum.Add(-time.Nanosecond))
	require.ErrorIs(t, err, ErrVotekickNotDue)
	_, err = store.Claim(ctx, early.ID, minimum)
	require.NoError(t, err)
}

func TestVotekickStartsClockWhenPublicationIsConfirmed(t *testing.T) {
	db := openGatekeepTestDB(t)
	store := VotekickStore{DB: db}
	require.NoError(t, db.Create(&GuildSettings{GuildID: 42, VotekickEnabled: true}).Error)
	ctx := context.Background()
	now := time.Now().UTC()
	vote := VotekickVote{
		GuildID: 42, ChannelID: 10, TargetID: 200, Deadline: now.Add(15 * time.Minute),
		MinimumVotingMinutes: 5, VotingCutoffMinutes: 15, NewcomerHours: 24, MinimumYes: 5,
	}
	require.NoError(t, store.Reserve(ctx, &vote))
	require.NoError(t, store.Open(ctx, vote, 201))
	opened := now.Add(6 * time.Minute)
	require.NoError(t, store.ConfirmPublication(ctx, vote.ID, opened))
	active, err := store.Find(ctx, 42, 10, 201)
	require.NoError(t, err)
	require.True(t, active.EarliestKick().Equal(opened.Add(5*time.Minute)))
	require.True(t, active.Deadline.Equal(opened.Add(15*time.Minute)))
	require.True(t, active.VoterCutoff.Equal(opened.Add(-24*time.Hour)))
}

func TestVotekickSettingsEditsKeepCutoffAtOrAfterMinimum(t *testing.T) {
	db := openGatekeepTestDB(t)
	store := VotekickStore{DB: db}
	ctx := context.Background()
	require.NoError(t, db.Create(&GuildSettings{GuildID: 42, VotekickCutoffMinutes: 15}).Error)
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, edit := range []func(*GuildSettings){
		func(s *GuildSettings) { s.VotekickDurationMinutes = 12 },
		func(s *GuildSettings) { s.VotekickCutoffMinutes = 8 },
	} {
		wg.Go(func() {
			_, err := store.EditSettings(ctx, 42, edit)
			results <- err
		})
	}
	wg.Wait()
	close(results)
	failures := 0
	for err := range results {
		if err != nil {
			require.ErrorContains(t, err, "the cutoff must be at least the minimum voting time")
			failures++
		}
	}
	require.Equal(t, 1, failures)
	settings, err := (GatekeepStore{DB: db}).Settings(42)
	require.NoError(t, err)
	require.GreaterOrEqual(t, settings.VotekickCutoff(), settings.VotekickDurationMinutes)
}
