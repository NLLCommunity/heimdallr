package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/disgoorg/disgo/discord"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/components"
)

func TestValidateAndCompactV2JSON(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{
			name: "compacts whitespace and preserves order",
			in:   `[ { "type": 10, "content": "hi" }, { "type": 1 } ]`,
			want: `[{"type":10,"content":"hi"},{"type":1}]`,
		},
		{
			name: "trims leading/trailing whitespace",
			in:   "   [ {\"type\":10} ]\n",
			want: `[{"type":10}]`,
		},
		{
			name:    "empty string is rejected",
			in:      "",
			wantErr: true,
		},
		{
			name:    "whitespace-only is rejected",
			in:      "   \n\t  ",
			wantErr: true,
		},
		{
			name:    "empty array is rejected",
			in:      "[]",
			wantErr: true,
		},
		{
			name:    "object at top level is rejected (handler expects array)",
			in:      `{"type":10}`,
			wantErr: true,
		},
		{
			name:    "malformed JSON is rejected",
			in:      `[{"type":10`,
			wantErr: true,
		},
		{
			name:    "non-JSON garbage is rejected",
			in:      "not json at all",
			wantErr: true,
		},
		{
			name:    "invalid Text Display is rejected",
			in:      `[{"type":10,"content":42}]`,
			wantErr: true,
		},
		{
			name:    "oversized Text Display is rejected",
			in:      `[{"type":10,"content":"` + strings.Repeat("x", 4001) + `"}]`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateAndCompactV2JSON(tc.in, "")
			if tc.wantErr {
				assert.Error(t, err)
				assert.Empty(t, got)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// JSON numbers decoded into []any would coerce snowflakes (large 64-bit ints)
// to float64 and silently lose precision. Decoding into []json.RawMessage —
// what validateAndCompactV2JSON does — must round-trip them verbatim.
func TestValidateAndCompactV2JSON_PreservesLargeIntegers(t *testing.T) {
	in := `[{"type":10,"content":"hello","id":1234567890123456789}]`
	got, err := validateAndCompactV2JSON(in, "")
	assert.NoError(t, err)
	assert.Equal(t, in, got, "snowflake-sized integers must round-trip without precision loss")
}

func TestJoinLeaveSettingsRejectInvalidV2Components(t *testing.T) {
	client := setupBirthdayWebTest(t)
	handler := handleSaveJoinLeave(client)
	for _, field := range []string{"join_message", "leave_message"} {
		t.Run(field, func(t *testing.T) {
			invalid := url.Values{
				"join_message":     {"Should not be saved"},
				field + "_v2":      {"true"},
				field + "_v2_json": {`[{"type":10,"content":42}]`},
			}
			request := httptest.NewRequest(http.MethodPost, "/guild/10/settings/join-leave", strings.NewReader(invalid.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request.SetPathValue("id", "10")
			request = request.WithContext(setSession(request.Context(), &model.DashboardSession{UserID: 20}))
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			require.Contains(t, response.Body.String(), `role="alert"`)
			settings, err := model.GetGuildSettings(10)
			require.NoError(t, err)
			require.NotEqual(t, invalid.Get("join_message"), settings.JoinMessage)
		})
	}
}

func TestPreserveV2Json(t *testing.T) {
	t.Run("empty input returns empty", func(t *testing.T) {
		assert.Equal(t, "", preserveV2Json(""))
	})

	t.Run("oversized input returns empty", func(t *testing.T) {
		// One byte over the cap, syntactically valid otherwise — must still
		// be discarded so the size cap is the gate, not parsing.
		oversized := "[" + strings.Repeat(" ", maxV2JsonStored) + "]"
		assert.Equal(t, "", preserveV2Json(oversized))
	})

	t.Run("malformed input returns empty", func(t *testing.T) {
		assert.Equal(t, "", preserveV2Json("[{not json"))
	})

	t.Run("empty array returns empty", func(t *testing.T) {
		// validateAndCompactV2JSON rejects [], so preserveV2Json must too —
		// otherwise the toggle-off path would persist drafts the toggle-on
		// path refuses to save.
		assert.Equal(t, "", preserveV2Json("[]"))
	})

	t.Run("valid array is compacted", func(t *testing.T) {
		got := preserveV2Json(`[ { "type": 10 } ]`)
		assert.Equal(t, `[{"type":10}]`, got)
	})
}

func TestParseSnowflakeOrZero(t *testing.T) {
	t.Run("empty is treated as unset", func(t *testing.T) {
		id, err := parseSnowflakeOrZero("")
		assert.NoError(t, err)
		assert.Equal(t, uint64(0), uint64(id))
	})

	t.Run("valid snowflake parses", func(t *testing.T) {
		id, err := parseSnowflakeOrZero("123456789012345678")
		assert.NoError(t, err)
		assert.Equal(t, uint64(123456789012345678), uint64(id))
	})

	t.Run("non-numeric input errors", func(t *testing.T) {
		_, err := parseSnowflakeOrZero("not-a-snowflake")
		assert.Error(t, err)
	})
}

func TestParseInt(t *testing.T) {
	cases := []struct {
		name string
		in   string
		def  int
		want int
	}{
		{"valid integer", "42", 5, 42},
		{"trims whitespace", "  7\n", 5, 7},
		{"empty falls back to default", "", 5, 5},
		{"non-numeric falls back to default", "abc", 99, 99},
		{"float falls back to default", "3.14", 1, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, parseInt(tc.in, tc.def))
		})
	}
}

func TestParseFloat(t *testing.T) {
	t.Run("valid float", func(t *testing.T) {
		v, err := parseFloat("3.14")
		assert.NoError(t, err)
		assert.InDelta(t, 3.14, v, 0.0001)
	})
	t.Run("integer parses as float", func(t *testing.T) {
		v, err := parseFloat("42")
		assert.NoError(t, err)
		assert.InDelta(t, 42.0, v, 0.0001)
	})
	t.Run("trims whitespace", func(t *testing.T) {
		v, err := parseFloat("  2.5\n")
		assert.NoError(t, err)
		assert.InDelta(t, 2.5, v, 0.0001)
	})
	t.Run("empty errors", func(t *testing.T) {
		_, err := parseFloat("")
		assert.Error(t, err)
	})
	t.Run("non-numeric errors", func(t *testing.T) {
		_, err := parseFloat("abc")
		assert.Error(t, err)
	})
}

// Sanity check: the bound constants in this file must stay in sync with the
// human-readable error messages in handleSaveAntiSpam / handleSaveInfractions.
// If someone bumps maxAntiSpamCount to 20 but forgets to update the "between
// 2 and 10" error text, this test fails loudly.
func TestSettingsBoundsMatchErrorMessages(t *testing.T) {
	assert.Equal(t, 2, minAntiSpamCount, "anti-spam error text says 'between 2 and 10'")
	assert.Equal(t, 10, maxAntiSpamCount, "anti-spam error text says 'between 2 and 10'")
	assert.Equal(t, 1, minAntiSpamCooldownSeconds, "cooldown error text says 'between 1 and 60'")
	assert.Equal(t, 60, maxAntiSpamCooldownSeconds, "cooldown error text says 'between 1 and 60'")
	assert.Equal(t, 0.0, minInfractionHalfLifeDays, "half-life error text says 'between 0 and 365'")
	assert.Equal(t, 365.0, maxInfractionHalfLifeDays, "half-life error text says 'between 0 and 365'")
	assert.Equal(t, 0.0, minNotifyWarnSeverityThreshold, "severity error text says 'between 0 and 100'")
	assert.Equal(t, 100.0, maxNotifyWarnSeverityThreshold, "severity error text says 'between 0 and 100'")
}

func TestGroupChannels(t *testing.T) {
	const (
		text     = discord.ChannelTypeGuildText
		news     = discord.ChannelTypeGuildNews
		voice    = discord.ChannelTypeGuildVoice
		category = discord.ChannelTypeGuildCategory
	)

	cases := []struct {
		name string
		in   []components.ChannelInfo
		want []components.ChannelGroup
	}{
		{
			name: "empty input returns no groups",
			in:   nil,
			want: []components.ChannelGroup{},
		},
		{
			name: "top-level only, sorted by position",
			in: []components.ChannelInfo{
				{ID: "b", Name: "beta", Type: text, Position: 1},
				{ID: "a", Name: "alpha", Type: text, Position: 0},
			},
			want: []components.ChannelGroup{
				{Channels: []components.ChannelInfo{
					{ID: "a", Name: "alpha", Type: text, Position: 0},
					{ID: "b", Name: "beta", Type: text, Position: 1},
				}},
			},
		},
		{
			name: "duplicate positions break tie by name",
			in: []components.ChannelInfo{
				{ID: "z", Name: "zebra", Type: text, Position: 0},
				{ID: "a", Name: "alpha", Type: text, Position: 0},
			},
			want: []components.ChannelGroup{
				{Channels: []components.ChannelInfo{
					{ID: "a", Name: "alpha", Type: text, Position: 0},
					{ID: "z", Name: "zebra", Type: text, Position: 0},
				}},
			},
		},
		{
			name: "categories interleaved with top-level: top-level rendered first, categories ordered by position",
			in: []components.ChannelInfo{
				{ID: "cat2", Name: "second", Type: category, Position: 1},
				{ID: "cat1", Name: "first", Type: category, Position: 0},
				{ID: "ch_top", Name: "top", Type: text, Position: 5},
				{ID: "ch_b", Name: "bravo", Type: text, Position: 1, ParentID: "cat1"},
				{ID: "ch_a", Name: "alpha", Type: text, Position: 0, ParentID: "cat1"},
				{ID: "ch_c", Name: "charlie", Type: text, Position: 0, ParentID: "cat2"},
			},
			want: []components.ChannelGroup{
				{Channels: []components.ChannelInfo{
					{ID: "ch_top", Name: "top", Type: text, Position: 5},
				}},
				{Name: "first", Channels: []components.ChannelInfo{
					{ID: "ch_a", Name: "alpha", Type: text, Position: 0, ParentID: "cat1"},
					{ID: "ch_b", Name: "bravo", Type: text, Position: 1, ParentID: "cat1"},
				}},
				{Name: "second", Channels: []components.ChannelInfo{
					{ID: "ch_c", Name: "charlie", Type: text, Position: 0, ParentID: "cat2"},
				}},
			},
		},
		{
			name: "category appearing after its child in input is still found",
			in: []components.ChannelInfo{
				{ID: "ch", Name: "ch", Type: text, Position: 0, ParentID: "cat1"},
				{ID: "cat1", Name: "late", Type: category, Position: 0},
			},
			want: []components.ChannelGroup{
				{Name: "late", Channels: []components.ChannelInfo{
					{ID: "ch", Name: "ch", Type: text, Position: 0, ParentID: "cat1"},
				}},
			},
		},
		{
			name: "channel with ParentID matching no category falls back to top-level",
			in: []components.ChannelInfo{
				{ID: "orphan", Name: "orphan", Type: text, Position: 5, ParentID: "ghost"},
			},
			want: []components.ChannelGroup{
				{Channels: []components.ChannelInfo{
					{ID: "orphan", Name: "orphan", Type: text, Position: 5, ParentID: "ghost"},
				}},
			},
		},
		{
			name: "non-text channels are filtered out",
			in: []components.ChannelInfo{
				{ID: "v", Name: "voice", Type: voice, Position: 0},
				{ID: "t", Name: "text", Type: text, Position: 1},
				{ID: "n", Name: "news", Type: news, Position: 2},
			},
			want: []components.ChannelGroup{
				{Channels: []components.ChannelInfo{
					{ID: "t", Name: "text", Type: text, Position: 1},
					{ID: "n", Name: "news", Type: news, Position: 2},
				}},
			},
		},
		{
			name: "category with no text channels is omitted",
			in: []components.ChannelInfo{
				{ID: "cat1", Name: "voice-only", Type: category, Position: 0},
				{ID: "cat2", Name: "with-text", Type: category, Position: 1},
				{ID: "v", Name: "v", Type: voice, Position: 0, ParentID: "cat1"},
				{ID: "t", Name: "t", Type: text, Position: 0, ParentID: "cat2"},
			},
			want: []components.ChannelGroup{
				{Name: "with-text", Channels: []components.ChannelInfo{
					{ID: "t", Name: "t", Type: text, Position: 0, ParentID: "cat2"},
				}},
			},
		},
		{
			name: "two categories at the same position break tie by name",
			in: []components.ChannelInfo{
				{ID: "cat_z", Name: "zulu", Type: category, Position: 0},
				{ID: "cat_a", Name: "alpha", Type: category, Position: 0},
				{ID: "cz", Name: "cz", Type: text, Position: 0, ParentID: "cat_z"},
				{ID: "ca", Name: "ca", Type: text, Position: 0, ParentID: "cat_a"},
			},
			want: []components.ChannelGroup{
				{Name: "alpha", Channels: []components.ChannelInfo{
					{ID: "ca", Name: "ca", Type: text, Position: 0, ParentID: "cat_a"},
				}},
				{Name: "zulu", Channels: []components.ChannelInfo{
					{ID: "cz", Name: "cz", Type: text, Position: 0, ParentID: "cat_z"},
				}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := groupChannels(tc.in)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRolesWithoutEveryone(t *testing.T) {
	const guildID = "99"

	// @everyone's role ID equals the guild ID. It must be filtered out
	// of role-pickers used to gate access by member.RoleIDs — picking
	// it would silently grant access to no one.
	roles := []components.RoleInfo{
		{ID: "100", Name: "Moderator"},
		{ID: guildID, Name: "@everyone"},
		{ID: "200", Name: "Helper"},
	}

	got := rolesWithoutEveryone(roles, guildID)

	assert.Len(t, got, 2)
	for _, r := range got {
		assert.NotEqual(t, guildID, r.ID, "@everyone role must not appear in the result")
	}
}

func TestRolesWithoutEveryone_NoEveryonePresent(t *testing.T) {
	// Inputs that don't contain the @everyone marker round-trip through
	// the filter unchanged.
	roles := []components.RoleInfo{
		{ID: "100", Name: "Moderator"},
	}
	got := rolesWithoutEveryone(roles, "99")
	assert.Equal(t, roles, got)

	got = rolesWithoutEveryone(nil, "99")
	assert.Empty(t, got)
}

// The whole point of grouping is to be deterministic across page loads:
// shuffling the input (simulating a different cache iteration order) must
// not change the output.
func TestGroupChannels_OrderIndependentOfInput(t *testing.T) {
	const (
		text     = discord.ChannelTypeGuildText
		category = discord.ChannelTypeGuildCategory
	)
	canonical := []components.ChannelInfo{
		{ID: "cat1", Name: "general", Type: category, Position: 0},
		{ID: "cat2", Name: "voice", Type: category, Position: 1},
		{ID: "top1", Name: "rules", Type: text, Position: 0},
		{ID: "top2", Name: "announcements", Type: text, Position: 1},
		{ID: "g1", Name: "chat", Type: text, Position: 0, ParentID: "cat1"},
		{ID: "g2", Name: "memes", Type: text, Position: 1, ParentID: "cat1"},
		{ID: "v1", Name: "voice-text", Type: text, Position: 0, ParentID: "cat2"},
	}
	want := groupChannels(canonical)

	shuffled := []components.ChannelInfo{
		canonical[6], canonical[0], canonical[3], canonical[5],
		canonical[1], canonical[4], canonical[2],
	}
	got := groupChannels(shuffled)
	assert.Equal(t, want, got, "output must not depend on input order")
}
