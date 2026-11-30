package model

import (
	"context"
	"log/slog"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type MemberPendingPrune struct {
	GuildID      snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	PruneID      uuid.UUID    `gorm:"primaryKey;autoIncrement:false"`
	UserID       snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	Timestamp    time.Time    `gorm:"autoCreateTime;index"`
	Pruned       bool         `gorm:"default:false"`
	JoinedAt     time.Time
	System       GatekeepSystem
	PendingRole  snowflake.ID
	ApprovedRole snowflake.ID
}

func AddMembersToBePruned(pruneID uuid.UUID, members []discord.Member) error {
	candidates := make([]MemberPendingPrune, 0, len(members))
	for _, member := range members {
		candidates = append(candidates, MemberPendingPrune{GuildID: member.GuildID, PruneID: pruneID, UserID: member.User.ID})
	}
	return AddPruneCandidates(candidates)
}

func AddPruneCandidates(candidates []MemberPendingPrune) error {
	if len(candidates) == 0 {
		return nil
	}
	if err := DB.CreateInBatches(&candidates, 100).Error; err != nil {
		slog.Warn("failed to add members to prune list", "error", err)
		return err
	}
	return nil
}

func GetMembersToPrune(pruneID uuid.UUID, guildID snowflake.ID) ([]MemberPendingPrune, error) {
	ctx := context.Background()
	session := DB.Session(
		&gorm.Session{SkipDefaultTransaction: true},
	)
	pendingPrunes, err := gorm.G[MemberPendingPrune](session).Where(
		"guild_id = ? AND prune_id = ? AND pruned <> 1", guildID, pruneID,
	).Find(ctx)
	if err != nil {
		return nil, err
	}

	return pendingPrunes, nil
}

func GetPrunedMembers(pruneID uuid.UUID, guildID snowflake.ID) ([]MemberPendingPrune, error) {
	ctx := context.Background()
	session := DB.Session(&gorm.Session{SkipDefaultTransaction: true})
	prunedMembers, err := gorm.G[MemberPendingPrune](session).Where(
		"guild_id = ? AND prune_id = ? AND pruned = 1", guildID, pruneID,
	).Find(ctx)

	return prunedMembers, err
}

func RemoveMembersByPruneID(pruneID uuid.UUID, guildID snowflake.ID) error {
	ctx := context.Background()
	session := DB.Session(&gorm.Session{SkipDefaultTransaction: true})
	_, err := gorm.G[MemberPendingPrune](session).Where("guild_id = ? AND prune_id = ?", guildID, pruneID).Delete(ctx)
	return err
}

// SetMemberPruned flips the pruned flag on a single member's row within one
// prune batch. It is scoped by prune_id because a user can appear in more than
// one pending batch at once (the primary key is guild+prune+user); scoping only
// by guild+user would mutate that user's rows in every other batch too.
func SetMemberPruned(guildID snowflake.ID, pruneID uuid.UUID, userID snowflake.ID, pruned bool) error {
	ctx := context.Background()
	session := DB.Session(&gorm.Session{SkipDefaultTransaction: true})
	_, err := gorm.G[MemberPendingPrune](session).
		Where("guild_id = ? AND prune_id = ? AND user_id = ?", guildID, pruneID, userID).
		Select("pruned").
		Updates(ctx, MemberPendingPrune{Pruned: pruned})
	return err
}

// IsMemberPruned reports whether the user is marked pruned in ANY pending batch
// for the guild. Callers (the leave and kick-audit listeners) only know the
// user, not which batch, so this deliberately spans batches. It checks for the
// existence of a pruned row rather than inspecting an arbitrary row, since a
// user may have several rows with mixed pruned states across batches.
func IsMemberPruned(guildID, userID snowflake.ID) (bool, error) {
	ctx := context.Background()
	session := DB.Session(&gorm.Session{SkipDefaultTransaction: true})
	members, err := gorm.G[MemberPendingPrune](session).
		Where("guild_id = ? AND user_id = ? AND pruned = 1", guildID, userID).
		Find(ctx)
	if err != nil {
		return false, err
	}
	return len(members) > 0, nil
}

func DeletePrunesBeforeTime(t time.Time) error {
	ctx := context.Background()
	_, err := gorm.G[MemberPendingPrune](DB).Where("timestamp < ?", t).Delete(ctx)
	return err
}

// ClaimPruneCandidate marks the candidate for the leave listener before
// Discord processes the kick. A repeated or canceled confirmation claims no row.
func ClaimPruneCandidate(candidate MemberPendingPrune) (bool, error) {
	result := DB.Model(&MemberPendingPrune{}).
		Where("guild_id = ? AND prune_id = ? AND user_id = ? AND pruned <> 1", candidate.GuildID, candidate.PruneID, candidate.UserID).
		Update("pruned", true)
	return result.RowsAffected == 1, result.Error
}
