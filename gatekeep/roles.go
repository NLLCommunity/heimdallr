package gatekeep

import (
	"fmt"

	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
)

// ApproveMember adds the approved role before cleaning up the pending role.
// It reports whether approval succeeded even if pending-role cleanup failed.
func ApproveMember(api rest.Rest, guildID, userID snowflake.ID, settings model.GatekeepSettings, removePending bool, reason string) (bool, error) {
	opts := rest.WithReason(reason)
	if settings.ApprovedRole != 0 {
		if err := api.AddMemberRole(guildID, userID, settings.ApprovedRole, opts); err != nil {
			return false, fmt.Errorf("add approved role %s: %w", settings.ApprovedRole, err)
		}
	}
	if removePending && settings.PendingRole != 0 {
		if err := api.RemoveMemberRole(guildID, userID, settings.PendingRole, opts); err != nil {
			return true, fmt.Errorf("remove pending role %s: %w", settings.PendingRole, err)
		}
	}
	return true, nil
}
