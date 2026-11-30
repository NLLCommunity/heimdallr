package gatekeep

import (
	"context"
	"errors"
	"time"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// Departure removes an admission only for the departed membership. A leave
// event without the cached join identity must be confirmed through Discord.
func (s Service) Departure(ctx context.Context, guild, user snowflake.ID, joined time.Time) error {
	return Coordinate(guild, user, func() error {
		record, err := s.Store.Admission(guild, user)
		if err != nil || record == nil {
			return err
		}
		if !joined.IsZero() && !record.JoinedAt.IsZero() {
			return s.Store.DeleteAdmission(guild, user, joined)
		}
		if _, err := s.Members.Member(ctx, guild, user); err != nil {
			if !errors.Is(err, &rest.Error{Code: rest.JSONErrorCodeUnknownMember}) {
				return err
			}
			return s.Store.DeleteAdmission(guild, user, record.JoinedAt)
		}
		return nil // The user is currently in the guild.
	})
}
