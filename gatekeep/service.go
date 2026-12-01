package gatekeep

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

type membershipKey struct{ guild, user snowflake.ID }
type membershipLock struct {
	mu   sync.Mutex
	refs int
}

var membershipLocks = struct {
	sync.Mutex
	locks map[membershipKey]*membershipLock
}{locks: make(map[membershipKey]*membershipLock)}

// Coordinate serializes Discord effects for one membership within this process.
func Coordinate(guild, user snowflake.ID, action func() error) error {
	key := membershipKey{guild, user}
	membershipLocks.Lock()
	lock := membershipLocks.locks[key]
	if lock == nil {
		lock = new(membershipLock)
		membershipLocks.locks[key] = lock
	}
	lock.refs++
	membershipLocks.Unlock()
	lock.mu.Lock()
	defer func() {
		lock.mu.Unlock()
		membershipLocks.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(membershipLocks.locks, key)
		}
		membershipLocks.Unlock()
	}()
	return action()
}

type AdmissionStore interface {
	ConfigurationReader
	Active(snowflake.ID) (model.GuildSettings, model.GatekeepSystem, model.GatekeepConfig, []model.GatekeepRule, error)
	Settings(snowflake.ID) (model.GuildSettings, error)
	Admission(snowflake.ID, snowflake.ID) (*model.GatekeepAdmission, error)
	VotekickRejoin(snowflake.ID, snowflake.ID) (*model.VotekickRejoinHold, error)
	ScheduleVotekickRejoin(model.VotekickRejoinHold, *time.Time) error
	StartAdmission(model.GatekeepAdmission) (model.GatekeepAdmission, bool, error)
	UpdateAdmission(model.GatekeepAdmission) error
	ChangePendingMemberMessage(model.GatekeepAdmission, model.GatekeepNotificationStatus, model.GatekeepNotificationStatus) (bool, error)
	DeleteAdmission(snowflake.ID, snowflake.ID, time.Time) error
}

type MemberReader interface {
	Member(context.Context, snowflake.ID, snowflake.ID) (*discord.Member, error)
}

func (d DiscordEffects) Member(ctx context.Context, guild, user snowflake.ID) (*discord.Member, error) {
	return d.Client.Rest.GetMember(guild, user, rest.WithCtx(ctx))
}

type Service struct {
	Store     AdmissionStore
	Discord   ApprovalEffects
	Members   MemberReader
	Snapshots SnapshotBuilder
}

type ApprovalResult struct {
	AlreadyApproved    bool
	NeedsReview        bool
	Roles              RoleOutcome
	Welcome            MessageOutcome
	ReviewReasons      []model.GatekeepReason
	ReviewNotification model.GatekeepNotificationStatus
	OperationalError   string
}

var (
	ErrGatekeepDisabled  = errors.New("this server has Gatekeep disabled")
	ErrConflictingSystem = errors.New("the chosen system conflicts with the member's review")
)

func (s Service) Approve(ctx context.Context, guild discord.Guild, user snowflake.ID, target model.GatekeepSystem, actor ApprovalActor) (result ApprovalResult, err error) {
	if user == 0 {
		return result, errors.New("could not verify the member")
	}
	err = Coordinate(guild.ID, user, func() error {
		member, err := s.Members.Member(ctx, guild.ID, user)
		if err != nil {
			return fmt.Errorf("could not retrieve the member: %w", err)
		}
		if member == nil || member.User.ID != user || (member.GuildID != 0 && member.GuildID != guild.ID) {
			return errors.New("could not verify the member")
		}
		settings, err := s.Store.Settings(guild.ID)
		if err != nil {
			return err
		}
		record, err := s.Store.Admission(guild.ID, user)
		if err != nil {
			return err
		}
		joined := membershipTime(*member)
		if record != nil && !sameDiscordJoinTime(joined, record.JoinedAt) {
			if joined.Before(record.JoinedAt) {
				return model.ErrGatekeepAdmissionChanged
			}
			if record.SupersededBy(joined) {
				record = nil
			}
		}
		hold, err := s.Store.VotekickRejoin(guild.ID, user)
		if err != nil {
			return err
		}
		if hold != nil && joined.After(hold.KickedJoinedAt) && (record == nil || record.VotekickVoteID != hold.VoteID) {
			saved, _, err := s.Store.StartAdmission(votekickAdmission(*hold, *member))
			if err != nil {
				return err
			}
			record = &saved
		}
		if record == nil {
			if !settings.GatekeepEnabled {
				return ErrGatekeepDisabled
			}
			system, config, err := ResolveLegacyReview(s.Store, guild.ID, *member, target)
			if err == nil && system == "" {
				system, config, err = ResolveConfiguration(s.Store, settings, "")
				if err == nil && target != "" && system != target {
					return ErrConflictingSystem
				}
			}
			if err != nil {
				return err
			}
			if hasRole(*member, config.ApprovedRole) && !hasRole(*member, config.PendingRole) {
				result.AlreadyApproved = true
				return nil
			}
			initial := newAdmission(guild.ID, *member, system, config)
			saved, _, err := s.Store.StartAdmission(initial)
			if err != nil {
				return err
			}
			record = &saved
		}
		if target != "" && record.System != target {
			return ErrConflictingSystem
		}
		result, err = s.approveLocked(ctx, guild, *member, settings, *record, actor)
		return err
	})
	return result, err
}

func newAdmission(guild snowflake.ID, member discord.Member, system model.GatekeepSystem, config model.GatekeepConfig) model.GatekeepAdmission {
	return model.GatekeepAdmission{
		GuildID: guild, UserID: member.User.ID, JoinedAt: membershipTime(member),
		System: system, PolicyRevision: config.Revision, GatekeepConfiguration: config.GatekeepConfiguration,
		GatekeepPendingNotice: config.GatekeepPendingNotice, Status: model.AdmissionProcessing,
	}
}

func (s Service) approveLocked(ctx context.Context, guild discord.Guild, member discord.Member, settings model.GuildSettings, record model.GatekeepAdmission, actor ApprovalActor) (ApprovalResult, error) {
	result := ApprovalResult{ReviewReasons: record.Reasons, ReviewNotification: record.ReviewMessage}
	if actor.Automatic && record.VotekickVoteID != 0 {
		result.NeedsReview = true
		return result, nil
	}
	if record.Status == model.AdmissionApproving {
		if err := s.recoverApproval(&record, member); err != nil {
			return result, err
		}
	}
	result.OperationalError = record.OperationalError
	if record.Status == model.AdmissionApproved && (actor.Automatic || approvalRolesPresent(member, record.GatekeepConfiguration)) {
		result.AlreadyApproved = true
		if record.System == model.GatekeepManual {
			result.Welcome.State = record.WelcomeMessage
			if record.WelcomeMessage == model.NotificationAttempted {
				result.Welcome.Err = ErrWelcomeDeliveryUncertain
			}
		}
		return result, nil
	}
	if actor.Automatic && record.Status == model.AdmissionReview {
		result.NeedsReview = true
		return result, nil
	}
	if record.System == model.GatekeepConditional && !record.HasDistinctRoles(guild.ID) {
		record.Status = model.AdmissionReview
		record.OperationalError = "conditional approval requires distinct pending and approved roles"
		result.Roles = RoleOutcome{State: ApprovalRoleFailed, Err: errors.New(record.OperationalError)}
		result.NeedsReview = true
		return result, s.Store.UpdateAdmission(record)
	}
	if record.VotekickVoteID != 0 {
		current, err := s.votekickApprovalMember(ctx, record)
		if err != nil {
			return result, err
		}
		member = current
	}
	operations := ApprovalOperations{Discord: s.Discord}
	record.Status = model.AdmissionApproving
	if err := s.Store.UpdateAdmission(record); err != nil {
		return result, err
	}
	result.Roles = operations.ApplyRoles(ctx, guild.ID, member, record.GatekeepConfiguration, actor)
	if result.Roles.Err != nil {
		record.Status = model.AdmissionReview
		record.OperationalError = "could not add the approved role"
		if result.Roles.State == ApprovalPendingRemovalFailed {
			record.OperationalError = "could not remove the pending role after applying approval"
		}
		result.NeedsReview = true
		return result, s.Store.UpdateAdmission(record)
	}
	if record.VotekickVoteID != 0 {
		if _, err := s.votekickApprovalMember(ctx, record); err != nil {
			record.Status = model.AdmissionReview
			record.OperationalError = "could not verify that the member is still in the reviewed membership"
			retryErr := s.Store.ScheduleVotekickRejoin(model.VotekickRejoinHold{
				GuildID: record.GuildID, UserID: record.UserID, VoteID: record.VotekickVoteID,
			}, new(time.Now().UTC()))
			return result, errors.Join(err, s.Store.UpdateAdmission(record), retryErr)
		}
	}

	record.Status = model.AdmissionApproved
	record.OperationalError = ""
	if record.System == model.GatekeepConditional {
		return result, s.Store.UpdateAdmission(record)
	}
	if record.WelcomeMessage != "" {
		result.Welcome.State = record.WelcomeMessage
		return result, s.Store.UpdateAdmission(record)
	}
	record.WelcomeMessage = model.NotificationAttempted
	if err := s.Store.UpdateAdmission(record); err != nil {
		return result, err
	}
	result.Welcome = operations.SendWelcome(ctx, guild, member, settings, record.GatekeepConfiguration, actor)
	record.WelcomeMessage = result.Welcome.State
	return result, s.Store.UpdateAdmission(record)
}

func (s Service) recoverApproval(record *model.GatekeepAdmission, member discord.Member) error {
	if hasRole(member, record.ApprovedRole) && !hasRole(member, record.PendingRole) {
		record.Status = model.AdmissionApproved
		record.OperationalError = "approval was interrupted after the roles changed"
		if record.WelcomeMessage == "" {
			record.WelcomeMessage = model.NotificationSkipped
		}
	} else {
		record.Status = model.AdmissionReview
		record.OperationalError = "approval was interrupted; a moderator must verify the roles"
	}
	return s.Store.UpdateAdmission(*record)
}

func membershipTime(member discord.Member) time.Time {
	if member.JoinedAt == nil {
		return time.Time{}
	}
	return member.JoinedAt.UTC()
}

// Discord REST can truncate join times that the gateway sends with microsecond precision.
func sameDiscordJoinTime(first, second time.Time) bool {
	return first.Equal(second) || first.Truncate(time.Millisecond).Equal(second) || first.Equal(second.Truncate(time.Millisecond))
}

func hasRole(member discord.Member, role snowflake.ID) bool {
	return role != 0 && slices.Contains(member.RoleIDs, role)
}

func approvalRolesPresent(member discord.Member, config model.GatekeepConfiguration) bool {
	return (config.ApprovedRole == 0 || hasRole(member, config.ApprovedRole)) && !hasRole(member, config.PendingRole)
}
