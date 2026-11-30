package prune

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
)

func TestRegisterInstallsPruneRoutes(t *testing.T) {
	router := handler.New()
	Interactions(router)
	require.True(t, router.Match("/button/prune-members/confirm/id", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
	require.True(t, router.Match("/button/prune-members/cancel/id", discord.InteractionTypeComponent, int(discord.ComponentTypeButton)))
}

func makeMembers(n int) []discord.Member {
	members := make([]discord.Member, 0, n)
	for i := range n {
		members = append(members, discord.Member{
			User: discord.User{
				ID:       snowflake.ID(100000000000000000 + i),
				Username: fmt.Sprintf("member-with-a-long-username-%04d", i),
			},
		})
	}
	return members
}

func TestBuildPruneConfirmMessages(t *testing.T) {
	pruneID := uuid.New()

	t.Run("few members fit in a single list message plus prompt", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(3))
		require.NoError(t, err)
		require.Len(t, messages, 2)
	})

	t.Run("no message content exceeds the Discord limit", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		require.Greater(t, len(messages), 1)
		for i, msg := range messages {
			assert.LessOrEqual(t, len(msg.Content), 2000, "message %d exceeds 2000 chars", i)
		}
	})

	t.Run("every member is listed across the messages", func(t *testing.T) {
		members := makeMembers(500)
		messages, err := buildPruneConfirmMessages(pruneID, members)
		require.NoError(t, err)

		var all strings.Builder
		for _, msg := range messages {
			all.WriteString(msg.Content)
		}
		joined := all.String()

		for _, member := range members {
			assert.Contains(t, joined, member.User.ID.String())
		}
	})

	t.Run("only the last message has the confirm and cancel buttons", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)

		for i, msg := range messages[:len(messages)-1] {
			assert.Empty(t, msg.Components, "message %d should not have components", i)
		}

		last := messages[len(messages)-1]
		require.NotEmpty(t, last.Components)
		assert.Contains(t, componentCustomIDs(t, last), "/button/prune-members/confirm/"+pruneID.String())
		assert.Contains(t, componentCustomIDs(t, last), "/button/prune-members/cancel/"+pruneID.String())
	})

	t.Run("button message stays short enough to append to later", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		last := messages[len(messages)-1]
		// PruneCancelHandler appends to this message on cancel; it must have
		// plenty of headroom below the 2000 char limit.
		assert.Less(t, len(last.Content), 500)
	})

	t.Run("all messages are ephemeral", func(t *testing.T) {
		messages, err := buildPruneConfirmMessages(pruneID, makeMembers(500))
		require.NoError(t, err)
		for i, msg := range messages {
			assert.NotZero(t, msg.Flags&discord.MessageFlagEphemeral, "message %d is not ephemeral", i)
		}
	})
}

func componentCustomIDs(t *testing.T, msg discord.MessageCreate) []string {
	t.Helper()
	var ids []string
	for _, layout := range msg.Components {
		row, ok := layout.(discord.ActionRowComponent)
		if !ok {
			continue
		}
		for _, component := range row.Components {
			if button, ok := component.(discord.ButtonComponent); ok {
				ids = append(ids, button.CustomID)
			}
		}
	}
	return ids
}

func TestGatekeepPruneCandidatesRetainReviewOwner(t *testing.T) {
	store := pruneTestStore(t)
	const guild = 42
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12}}
	conditional := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22}}
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	require.NoError(t, store.SaveConfig(guild, model.GatekeepConditional, conditional, nil))
	require.NoError(t, store.SaveMaster(guild, true, model.GatekeepManual, 0))
	cutoff := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	member := discord.Member{User: discord.User{ID: 31}, JoinedAt: &cutoff, RoleIDs: []snowflake.ID{11}}
	legacy, eligible, err := makePruneCandidate(store, guild, member, cutoff)
	require.NoError(t, err)
	require.True(t, eligible)
	require.Equal(t, model.GatekeepManual, legacy.snapshot.System)
	member.User.ID++
	member.RoleIDs = []snowflake.ID{21}
	record := model.GatekeepAdmission{GuildID: guild, UserID: member.User.ID, JoinedAt: cutoff, System: model.GatekeepConditional, Status: model.AdmissionReview, GatekeepConfiguration: conditional.GatekeepConfiguration}
	_, _, err = store.StartAdmission(record)
	require.NoError(t, err)
	conditional.Revision = 1
	conditional.PendingRole = 23
	require.NoError(t, store.SaveConfig(guild, model.GatekeepConditional, conditional, nil))
	origin, eligible, err := makePruneCandidate(store, guild, member, cutoff)
	require.NoError(t, err)
	require.True(t, eligible)
	require.Equal(t, model.GatekeepConditional, origin.snapshot.System)
	require.Equal(t, snowflake.ID(21), origin.snapshot.PendingRole)
	require.Equal(t, snowflake.ID(22), origin.snapshot.ApprovedRole)
	pruneID := uuid.New()
	_, err = preparePruneMembers(pruneID, []pruneCandidate{legacy, origin})
	require.NoError(t, err)
	rows, err := model.GetMembersToPrune(pruneID, guild)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, cutoff, rows[1].JoinedAt)
	require.Equal(t, snowflake.ID(21), rows[1].PendingRole)

	member.RoleIDs = append(member.RoleIDs, 22)
	_, eligible, err = makePruneCandidate(store, guild, member, cutoff)
	require.NoError(t, err)
	require.False(t, eligible)
	fresh := cutoff.Add(time.Second)
	member.JoinedAt = &fresh
	member.User.ID++
	member.RoleIDs = []snowflake.ID{11}
	_, eligible, err = makePruneCandidate(store, guild, member, cutoff)
	require.NoError(t, err)
	require.False(t, eligible)
}

func pruneTestStore(t *testing.T) model.GatekeepStore {
	t.Helper()
	previous := model.DB
	db, err := model.InitDB(filepath.Join(t.TempDir(), "prune.db"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB = previous; _ = sqlDB.Close() })
	return model.GatekeepStore{DB: db}
}

type pruneConfirmationREST struct {
	member    *discord.Member
	lookupErr error
	removals  int
}

func (p *pruneConfirmationREST) GetMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) (*discord.Member, error) {
	return p.member, p.lookupErr
}

func (p *pruneConfirmationREST) RemoveMember(snowflake.ID, snowflake.ID, ...rest.RequestOpt) error {
	p.removals++
	return nil
}

func TestPruneRechecksCurrentMembership(t *testing.T) {
	store := pruneTestStore(t)
	const guild = 42
	manual := model.GatekeepConfig{GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 11, ApprovedRole: 12}}
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	joined := time.Now().UTC().Add(-time.Hour)
	member := discord.Member{GuildID: guild, User: discord.User{ID: 23}, RoleIDs: []snowflake.ID{11}, JoinedAt: &joined}
	candidate, eligible, err := makePruneCandidate(store, guild, member, time.Now())
	require.NoError(t, err)
	require.True(t, eligible)
	row := candidate.snapshot
	row.PruneID = uuid.New()
	require.NoError(t, model.AddPruneCandidates([]model.MemberPendingPrune{row}))
	client := &pruneConfirmationREST{member: &member}
	ctx := context.Background()

	member.RoleIDs = []snowflake.ID{11, 12}
	kicked, err := kickCandidate(ctx, client, store, row)
	require.NoError(t, err)
	require.False(t, kicked)
	member.RoleIDs = []snowflake.ID{11}
	rejoined := joined.Add(time.Minute)
	member.JoinedAt = &rejoined
	kicked, err = kickCandidate(ctx, client, store, row)
	require.NoError(t, err)
	require.False(t, kicked)
	member.JoinedAt = &joined
	client.lookupErr = errors.New("Discord unavailable")
	kicked, err = kickCandidate(ctx, client, store, row)
	require.ErrorIs(t, err, client.lookupErr)
	require.False(t, kicked)
	client.lookupErr = nil
	manual.Revision++
	manual.ApprovedRole = 13
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	kicked, err = kickCandidate(ctx, client, store, row)
	require.NoError(t, err)
	require.False(t, kicked)
	require.Zero(t, client.removals)

	manual.Revision++
	manual.ApprovedRole = 12
	require.NoError(t, store.SaveConfig(guild, model.GatekeepManual, manual, nil))
	kicked, err = kickCandidate(ctx, client, store, row)
	require.NoError(t, err)
	require.True(t, kicked)
	kicked, err = kickCandidate(ctx, client, store, row)
	require.NoError(t, err)
	require.False(t, kicked)
	require.Equal(t, 1, client.removals)
}

func TestPruneClearsRecordedReviewAndKeepsBookkeeping(t *testing.T) {
	store := pruneTestStore(t)
	const guild = 42
	joined := time.Now().UTC().Add(-48 * time.Hour)
	member := discord.Member{GuildID: guild, User: discord.User{ID: 23}, RoleIDs: []snowflake.ID{21}, JoinedAt: &joined}
	admission := model.GatekeepAdmission{GuildID: guild, UserID: member.User.ID, JoinedAt: joined,
		Status: model.AdmissionReview, System: model.GatekeepConditional,
		GatekeepConfiguration: model.GatekeepConfiguration{PendingRole: 21, ApprovedRole: 22},
	}
	_, _, err := store.StartAdmission(admission)
	require.NoError(t, err)
	candidate, eligible, err := makePruneCandidate(store, guild, member, time.Now().Add(-24*time.Hour))
	require.NoError(t, err)
	require.True(t, eligible)
	id := uuid.New()
	_, err = preparePruneMembers(id, []pruneCandidate{candidate})
	require.NoError(t, err)
	candidate.snapshot.PruneID = id
	client := &pruneConfirmationREST{member: &member}
	kicked, err := kickCandidate(context.Background(), client, store, candidate.snapshot)
	require.NoError(t, err)
	require.True(t, kicked)
	state, err := store.Admission(guild, member.User.ID)
	require.NoError(t, err)
	require.Nil(t, state)
	pruned, err := model.IsMemberPruned(guild, member.User.ID)
	require.NoError(t, err)
	require.True(t, pruned)
}
