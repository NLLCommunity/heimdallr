package model

import (
	"errors"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type GatekeepAdmissionStatus string

const (
	AdmissionProcessing      GatekeepAdmissionStatus = "processing"
	AdmissionAssigningReview GatekeepAdmissionStatus = "assigning_review"
	AdmissionReview          GatekeepAdmissionStatus = "review"
	AdmissionApproving       GatekeepAdmissionStatus = "approving"
	AdmissionApproved        GatekeepAdmissionStatus = "approved"
)

type GatekeepNotificationStatus string

const (
	NotificationAttempted GatekeepNotificationStatus = "attempted"
	NotificationSent      GatekeepNotificationStatus = "sent"
	NotificationFailed    GatekeepNotificationStatus = "failed"
	NotificationSkipped   GatekeepNotificationStatus = "skipped"
)

type GatekeepReason struct {
	RuleID   string `json:"rule_id,omitempty"`
	RuleName string `json:"rule_name,omitempty"`
	Error    string `json:"error,omitempty"`
}

// GatekeepAdmission retains the decisions and settings for a current
// membership. It stores no profile or rule input snapshot.
type GatekeepAdmission struct {
	GuildID               snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	UserID                snowflake.ID `gorm:"primaryKey;autoIncrement:false"`
	JoinedAt              time.Time
	ObservedAt            time.Time
	System                GatekeepSystem
	PolicyRevision        uint64
	VotekickVoteID        uint64 `gorm:"not null;default:0"`
	GatekeepConfiguration `gorm:"embedded"`
	GatekeepPendingNotice `gorm:"embedded"`
	Status                GatekeepAdmissionStatus
	Reasons               []GatekeepReason `gorm:"serializer:json"`
	OperationalError      string
	ReviewMessage         GatekeepNotificationStatus
	PendingMemberMessage  GatekeepNotificationStatus
	WelcomeMessage        GatekeepNotificationStatus
}

// SupersededBy also recognizes a join after a membership whose join time was
// unavailable, provided the join occurred after that membership was observed.
func (a GatekeepAdmission) SupersededBy(joined time.Time) bool {
	latest := a.JoinedAt
	if latest.IsZero() {
		latest = a.ObservedAt
	}
	return !latest.IsZero() && joined.After(latest)
}

var ErrGatekeepAdmissionChanged = errors.New("the Gatekeep admission no longer matches the current membership")

func (s GatekeepStore) Admission(guildID, userID snowflake.ID) (*GatekeepAdmission, error) {
	return findGatekeepAdmission(s.DB, guildID, userID)
}

func findGatekeepAdmission(db *gorm.DB, guildID, userID snowflake.ID) (*GatekeepAdmission, error) {
	var admission GatekeepAdmission
	result := db.Limit(1).Find(&admission, "guild_id = ? AND user_id = ?", guildID, userID)
	if result.Error != nil || result.RowsAffected == 0 {
		return nil, result.Error
	}
	return &admission, nil
}

// StartAdmission returns the existing record for a duplicate, an older event,
// or an event with an unknown join time. A previously unknown join time can
// be confirmed without discarding the current review state.
func (s GatekeepStore) StartAdmission(admission GatekeepAdmission) (GatekeepAdmission, bool, error) {
	admission.JoinedAt = admission.JoinedAt.UTC()
	if admission.JoinedAt.IsZero() && admission.ObservedAt.IsZero() {
		admission.ObservedAt = time.Now().UTC()
	}
	created := false
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		current, err := findGatekeepAdmission(tx, admission.GuildID, admission.UserID)
		if err != nil {
			return err
		}
		if current != nil && (current.SupersededBy(admission.JoinedAt) ||
			(admission.VotekickVoteID != 0 && current.VotekickVoteID != admission.VotekickVoteID &&
				current.JoinedAt.Equal(admission.JoinedAt))) {
			current = nil
		}
		if current != nil {
			if current.JoinedAt.IsZero() && !admission.JoinedAt.IsZero() {
				current.JoinedAt = admission.JoinedAt
				if err := tx.Model(current).Update("joined_at", current.JoinedAt).Error; err != nil {
					return err
				}
			}
			admission = *current
			return nil
		}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&admission).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return admission, created, err
}

func (s GatekeepStore) UpdateAdmission(admission GatekeepAdmission) error {
	if admission.VotekickVoteID != 0 && admission.Status == AdmissionApproved {
		return s.DB.Transaction(func(tx *gorm.DB) error {
			if err := updateGatekeepAdmission(tx, admission); err != nil {
				return err
			}
			return deleteVotekickRejoin(tx, admission.GuildID, admission.UserID, admission.VotekickVoteID)
		})
	}
	return updateGatekeepAdmission(s.DB, admission)
}

func updateGatekeepAdmission(db *gorm.DB, admission GatekeepAdmission) error {
	result := db.Model(&admission).Where("joined_at = ? AND votekick_vote_id = ?", admission.JoinedAt.UTC(), admission.VotekickVoteID).
		Select("Status", "Reasons", "OperationalError", "ReviewMessage", "WelcomeMessage").Updates(&admission)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrGatekeepAdmissionChanged
	}
	return nil
}

func (s GatekeepStore) ChangePendingMemberMessage(admission GatekeepAdmission, from, to GatekeepNotificationStatus) (bool, error) {
	result := s.DB.Model(&admission).
		Where("joined_at = ? AND votekick_vote_id = ? AND status = ?", admission.JoinedAt.UTC(), admission.VotekickVoteID, AdmissionReview).
		Where("COALESCE(pending_member_message, '') = ?", from).
		Update("pending_member_message", to)
	return result.RowsAffected == 1, result.Error
}

func (s GatekeepStore) DeleteAdmission(guildID, userID snowflake.ID, joinedAt time.Time) error {
	return s.DB.Where("guild_id = ? AND user_id = ? AND joined_at = ?", guildID, userID, joinedAt.UTC()).
		Delete(&GatekeepAdmission{}).Error
}
