package listeners

import (
	"testing"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/stretchr/testify/require"
)

func TestGatekeepGatewayDispatchRetainsMembershipOrder(t *testing.T) {
	queue := gatekeepEventQueue{pending: make(map[[2]snowflake.ID]chan struct{})}
	block := make(chan struct{})
	defer func() {
		if block != nil {
			close(block)
		}
	}()
	sequence := make(chan string, 3)
	first := queue.submit(42, 23, func() { <-block; sequence <- "join" })
	second := queue.submit(42, 23, func() { sequence <- "leave" })
	other := queue.submit(43, 23, func() { sequence <- "other guild" })
	select {
	case <-other:
	case <-time.After(time.Second):
		t.Fatal("unrelated guild was blocked")
	}
	require.Equal(t, "other guild", <-sequence)
	close(block)
	<-first
	<-second
	block = nil
	require.Equal(t, "join", <-sequence)
	require.Equal(t, "leave", <-sequence)
	require.Empty(t, queue.pending)
}
