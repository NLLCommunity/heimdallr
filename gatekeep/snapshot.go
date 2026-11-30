package gatekeep

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
)

// RESTLookup reuses disgo's bot authentication and rate-limited REST client.
type RESTLookup struct {
	Client interface {
		Do(*rest.CompiledEndpoint, any, any, ...rest.RequestOpt) error
	}
}

func (l RESTLookup) PublicUser(ctx context.Context, user snowflake.ID) (json.RawMessage, error) {
	var payload json.RawMessage
	err := l.Client.Do(rest.GetUser.Compile(nil, user), nil, &payload, rest.WithCtx(ctx))
	return payload, err
}

func (l RESTLookup) GuildMember(ctx context.Context, guild, user snowflake.ID) (json.RawMessage, error) {
	var payload json.RawMessage
	err := l.Client.Do(rest.GetMember.Compile(nil, guild, user), nil, &payload, rest.WithCtx(ctx))
	return payload, err
}

type SnapshotBuilder struct {
	Lookup DiscordLookup
	Now    Clock
}

type rawObject map[string]json.RawMessage

func object(raw json.RawMessage) rawObject {
	var payload rawObject
	_ = json.Unmarshal(raw, &payload)
	return payload
}

func (payload rawObject) belongsTo(user snowflake.ID) bool {
	var id snowflake.ID
	return json.Unmarshal(payload["id"], &id) == nil && id == user && id != 0
}

func (payload rawObject) matchesGuild(guild snowflake.ID) bool {
	if raw, present := payload["guild_id"]; present {
		var actual snowflake.ID
		return json.Unmarshal(raw, &actual) == nil && actual == guild
	}
	return true // The Discord endpoint itself is scoped to the guild.
}

type snapshot struct {
	input    Input
	joinedAt *time.Time
}

func (b SnapshotBuilder) initial(user snowflake.ID) snapshot {
	now := b.Now
	if now == nil {
		now = time.Now
	}
	s := snapshot{input: Input{Available: make(map[string]bool)}}
	if user != 0 {
		s.input.AccountAge = now().Sub(user.Time())
		s.input.Available["account_age"] = true
	}
	return s
}

// Build fills the rule inputs from a join. The separate join time is used
// for admission identity and stays outside the rule environment.
func (b SnapshotBuilder) Build(ctx context.Context, guild snowflake.ID, member discord.Member, raw json.RawMessage, paths []string) (Input, *time.Time) {
	user := member.User.ID
	s := b.initial(user)
	if member.JoinedAt != nil && !member.JoinedAt.IsZero() {
		joined := member.JoinedAt.UTC()
		s.joinedAt = &joined
	}
	if len(raw) == 0 {
		s.seedMember(member)
	} else {
		s.mergeMember(object(raw), guild, user)
	}
	b.enrich(ctx, guild, user, &s, paths, false)
	return s.input, s.joinedAt
}

// BuildMember verifies guild membership before fetching any additional data.
func (b SnapshotBuilder) BuildMember(ctx context.Context, guild, user snowflake.ID, paths []string) (Input, error) {
	raw, err := b.Lookup.GuildMember(ctx, guild, user)
	if err != nil {
		return Input{}, err
	}
	s := b.initial(user)
	if !s.mergeMember(object(raw), guild, user) {
		return Input{}, errors.New("could not verify the requested guild member")
	}
	b.enrich(ctx, guild, user, &s, paths, true)
	return s.input, nil
}

func (b SnapshotBuilder) enrich(ctx context.Context, guild, user snowflake.ID, s *snapshot, paths []string, fetchedMember bool) {
	nameChecks := slices.Contains(paths, "names")
	needs := func(field string) bool {
		return !s.input.Available[field] && slices.Contains(paths, field)
	}

	if b.Lookup != nil {
		needsNickname := !s.input.Available["nickname"] && nameChecks
		if !fetchedMember && (s.joinedAt == nil || needsNickname || needs("nickname") ||
			needs("did_rejoin") || needs("automod_quarantined_username") || needs("automod_quarantined_guild_tag")) {
			if raw, err := b.Lookup.GuildMember(ctx, guild, user); err == nil {
				s.mergeMember(object(raw), guild, user)
			}
		}
		if needs("username") || needs("display_name") || needs("bot") || needs("server_tag") ||
			(nameChecks && (!s.input.Available["username"] || !s.input.Available["display_name"])) {
			if raw, err := b.Lookup.PublicUser(ctx, user); err == nil {
				payload := object(raw)
				if payload.belongsTo(user) {
					s.mergeUser(payload)
				}
			}
		}
	}
	s.input.Names = make([]string, 0, 3)
	if s.input.Username != "" {
		s.input.Names = append(s.input.Names, s.input.Username)
	}
	for _, name := range []*string{s.input.DisplayName, s.input.Nickname} {
		if name != nil && *name != "" && !slices.Contains(s.input.Names, *name) {
			s.input.Names = append(s.input.Names, *name)
		}
	}
	s.input.Available["names"] = s.input.Available["username"] && s.input.Available["display_name"] && s.input.Available["nickname"]
}

func (s *snapshot) seedMember(member discord.Member) {
	// A typed member alone cannot distinguish an omitted nickname, profile
	// field, or flags value from its zero value.
	input := &s.input
	input.Username = member.User.Username
	input.Available["username"] = input.Username != ""
	if member.User.ID != 0 {
		input.Bot = member.User.Bot
		input.Available["bot"] = true
	}
	if member.User.GlobalName != nil {
		name := *member.User.GlobalName
		input.DisplayName = &name
		input.Available["display_name"] = true
	}
	if member.Nick != nil {
		name := *member.Nick
		input.Nickname = &name
		input.Available["nickname"] = true
	}
	if member.Flags != 0 {
		s.setMemberSignals(member.Flags)
	}
}

func (s *snapshot) mergeMember(payload rawObject, guild, user snowflake.ID) bool {
	profile := object(payload["user"])
	if !payload.matchesGuild(guild) || !profile.belongsTo(user) {
		return false
	}
	s.mergeUser(profile)
	input := &s.input
	if !input.Available["nickname"] {
		input.Nickname, input.Available["nickname"] = nullableString(payload["nick"])
	}
	if s.joinedAt == nil {
		var joined *time.Time
		if json.Unmarshal(payload["joined_at"], &joined) == nil && joined != nil && !joined.IsZero() {
			s.joinedAt = joined
		}
	}
	if !input.Available["did_rejoin"] {
		var flags *discord.MemberFlags
		if json.Unmarshal(payload["flags"], &flags) == nil && flags != nil {
			s.setMemberSignals(*flags)
		}
	}
	return true
}

func (s *snapshot) mergeUser(profile rawObject) {
	input := &s.input
	if !input.Available["username"] {
		if err := json.Unmarshal(profile["username"], &input.Username); err == nil && input.Username != "" {
			input.Available["username"] = true
		}
	}
	if !input.Available["display_name"] {
		input.DisplayName, input.Available["display_name"] = nullableString(profile["global_name"])
	}
	if !input.Available["bot"] {
		if raw, exists := profile["bot"]; !exists {
			input.Available["bot"] = true
		} else {
			var bot *bool
			if json.Unmarshal(raw, &bot) == nil && bot != nil {
				input.Bot = *bot
				input.Available["bot"] = true
			}
		}
	}
	if !input.Available["server_tag"] {
		input.ServerTag, input.Available["server_tag"] = displayedServerTag(profile["primary_guild"])
	}
}

func (s *snapshot) setMemberSignals(flags discord.MemberFlags) {
	input := &s.input
	input.DidRejoin = flags.Has(discord.MemberFlagDidRejoin)
	input.AutoModQuarantinedUsername = flags.Has(discord.MemberFlagAutomodQuarantinedUsername)
	input.AutoModQuarantinedGuildTag = flags.Has(discord.MemberFlagAutomodQuarantinedGuildTag)
	input.Available["did_rejoin"] = true
	input.Available["automod_quarantined_username"] = true
	input.Available["automod_quarantined_guild_tag"] = true
}

func nullableString(raw json.RawMessage) (*string, bool) {
	var value *string
	if json.Unmarshal(raw, &value) != nil {
		return nil, false
	}
	return value, true
}

func displayedServerTag(raw json.RawMessage) (*string, bool) {
	if string(raw) == "null" {
		return nil, true
	}
	identity := object(raw)
	tag, tagKnown := nullableString(identity["tag"])
	if tagKnown && tag == nil {
		return nil, true
	}
	var enabled *bool
	if err := json.Unmarshal(identity["identity_enabled"], &enabled); err != nil {
		return nil, false
	}
	if enabled == nil || !*enabled {
		return nil, true
	}
	return tag, tagKnown
}
