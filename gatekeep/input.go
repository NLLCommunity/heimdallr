package gatekeep

import (
	"context"
	"encoding/json"
	"time"

	"github.com/disgoorg/snowflake/v2"
)

const InputSchemaVersion = 2

type Input struct {
	Username                   string          `expr:"username" json:"username" help:"Discord account username"`
	DisplayName                *string         `expr:"display_name" json:"display_name" help:"Global display name"`
	Nickname                   *string         `expr:"nickname" json:"nickname" help:"Nickname in this server"`
	Names                      []string        `expr:"names" json:"names" help:"Username, display name, and nickname in order with duplicates and empty names removed"`
	AccountAge                 time.Duration   `expr:"account_age" json:"account_age" help:"Time since the Discord account was created"`
	Bot                        bool            `expr:"bot" json:"bot" help:"Whether the account belongs to a bot"`
	ServerTag                  *string         `expr:"server_tag" json:"server_tag" help:"Text of the primary-server tag the member is displaying"`
	DidRejoin                  bool            `expr:"did_rejoin" json:"did_rejoin" help:"Whether the member has left and rejoined this server"`
	AutoModQuarantinedUsername bool            `expr:"automod_quarantined_username" json:"automod_quarantined_username" help:"Whether AutoMod blocked the username, display name, or nickname"`
	AutoModQuarantinedGuildTag bool            `expr:"automod_quarantined_guild_tag" json:"automod_quarantined_guild_tag" help:"Whether AutoMod blocked the server tag"`
	Available                  map[string]bool `expr:"available" json:"available" help:"Whether Discord supplied each input or confirmed it was unset"`
}

type Clock func() time.Time

// DiscordLookup returns the public payloads with JSON presence intact.
type DiscordLookup interface {
	PublicUser(context.Context, snowflake.ID) (json.RawMessage, error)
	GuildMember(context.Context, snowflake.ID, snowflake.ID) (json.RawMessage, error)
}
