package gatekeep

import (
	"sync"

	"github.com/disgoorg/snowflake/v2"
)

type memberApprovalKey struct {
	guildID snowflake.ID
	userID  snowflake.ID
}

var memberApprovals sync.Map

// TryBeginMemberApproval reserves the member's admission flow. If it is
// already running, the channel closes when the current flow finishes.
func TryBeginMemberApproval(guildID, userID snowflake.ID) (release func(), finished <-chan struct{}) {
	key := memberApprovalKey{guildID: guildID, userID: userID}
	done := make(chan struct{})
	if active, loaded := memberApprovals.LoadOrStore(key, done); loaded {
		return nil, active.(chan struct{})
	}
	return func() {
		memberApprovals.Delete(key)
		close(done)
	}, nil
}

func LockMemberApproval(guildID, userID snowflake.ID) func() {
	for {
		release, finished := TryBeginMemberApproval(guildID, userID)
		if release != nil {
			return release
		}
		<-finished
	}
}
