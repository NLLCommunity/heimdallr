package posts

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/NLLCommunity/heimdallr/utils"
)

func parseAny(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("invalid test JSON: %v", err)
	}
	return v
}

func TestValidateComponent_OkForSmallText(t *testing.T) {
	tx := parseAny(t, `{"type":10,"content":"short"}`)
	_, err := Plan([]any{tx})
	assert.NoError(t, err)
}

func TestValidateComponent_RejectsOversizedTextDisplay(t *testing.T) {
	big := make([]byte, utils.MaxV2TextChars+1)
	for i := range big {
		big[i] = 'x'
	}
	tx := parseAny(t, `{"type":10,"content":"`+string(big)+`"}`)
	_, err := Plan([]any{tx})
	assert.Error(t, err)
}

func TestValidateComponent_RejectsMissingType(t *testing.T) {
	tx := parseAny(t, `{"content":"hi"}`)
	_, err := Plan([]any{tx})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "type")
	}
}

func TestValidateComponent_RejectsUnknownType(t *testing.T) {
	tx := parseAny(t, `{"type":999,"content":"hi"}`)
	_, err := Plan([]any{tx})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "999")
	}
}

func TestValidateComponent_RejectsTopLevelButton(t *testing.T) {
	// Buttons are only valid nested in an action_row or as a section
	// accessory. A top-level button would be silently dropped by disgo at
	// publish; reject at save instead.
	tx := parseAny(t, `{"type":2,"label":"x","style":5,"url":"https://e.com"}`)
	_, err := Plan([]any{tx})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "top-level")
	}
}

func TestValidateComponent_RejectsNestedUnknownType(t *testing.T) {
	c := parseAny(t, `{"type":17,"components":[{"type":42,"content":"weird"}]}`)
	_, err := Plan([]any{c})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "42")
	}
}

func TestValidateComponent_RejectsUnknownTypeNestedInAccessory(t *testing.T) {
	// A malformed accessory carrying its own "components" array with an
	// unknown nested type must still be rejected — walkNestedTypes recurses
	// into accessories.
	s := parseAny(t, `{"type":9,"components":[{"type":10,"content":"x"}],"accessory":{"type":11,"components":[{"type":42,"content":"weird"}]}}`)
	_, err := Plan([]any{s})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "42")
	}
}

func TestValidateComponent_RejectsFractionalType(t *testing.T) {
	// 10.9 must not be silently truncated to 10 (text_display).
	tx := parseAny(t, `{"type":10.9,"content":"hi"}`)
	_, err := Plan([]any{tx})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "integer")
	}
}

func TestValidateComponent_RejectsFractionalNestedType(t *testing.T) {
	c := parseAny(t, `{"type":17,"components":[{"type":10.5,"content":"hi"}]}`)
	_, err := Plan([]any{c})
	if assert.Error(t, err) {
		assert.Contains(t, err.Error(), "integer")
	}
}

func TestValidateComponent_RejectsTooManyMediaInGallery(t *testing.T) {
	items := make([]map[string]any, utils.MaxV2MediaItems+1)
	for i := range items {
		items[i] = map[string]any{"media": map[string]any{"url": "http://e.com/x.png"}}
	}
	g := map[string]any{"type": float64(typeMediaGallery), "items": toAnySlice(items)}
	_, err := Plan([]any{g})
	assert.Error(t, err)
}

// toAnySlice converts a typed slice to []any for parity with json.Unmarshal output.
func toAnySlice[T any](in []T) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func TestPlan_EmptyInputReturnsEmpty(t *testing.T) {
	chunks, err := Plan(nil)
	assert.NoError(t, err)
	assert.Empty(t, chunks)
}

func TestPlan_SingleSmallComponentFitsInOneMessage(t *testing.T) {
	in := []any{parseAny(t, `{"type":10,"content":"hi"}`)}
	chunks, err := Plan(in)
	assert.NoError(t, err)
	assert.Len(t, chunks, 1)
	assert.Len(t, chunks[0], 1)
}

func TestPlan_PacksMultipleComponentsIntoOneMessage(t *testing.T) {
	in := []any{
		parseAny(t, `{"type":10,"content":"a"}`),
		parseAny(t, `{"type":10,"content":"b"}`),
		parseAny(t, `{"type":10,"content":"c"}`),
	}
	chunks, err := Plan(in)
	assert.NoError(t, err)
	assert.Len(t, chunks, 1)
	assert.Len(t, chunks[0], 3)
}

func TestPlan_SplitsOnCharLimit(t *testing.T) {
	half := make([]byte, utils.MaxV2TextChars/2+10)
	for i := range half {
		half[i] = 'x'
	}
	mk := func() any {
		return map[string]any{"type": float64(typeTextDisplay), "content": string(half)}
	}
	in := []any{mk(), mk(), mk()}
	chunks, err := Plan(in)
	assert.NoError(t, err)
	assert.Len(t, chunks, 3)
}

func TestPlan_SplitsOnComponentCountLimit(t *testing.T) {
	mk := func() any { return map[string]any{"type": float64(typeTextDisplay), "content": "a"} }
	in := make([]any, utils.MaxV2Components+1)
	for i := range in {
		in[i] = mk()
	}
	chunks, err := Plan(in)
	assert.NoError(t, err)
	assert.Len(t, chunks, 2)
	assert.Len(t, chunks[0], utils.MaxV2Components)
	assert.Len(t, chunks[1], 1)
}

func TestPlan_RejectsSingleOversizedComponent(t *testing.T) {
	big := make([]byte, utils.MaxV2TextChars+1)
	for i := range big {
		big[i] = 'x'
	}
	in := []any{map[string]any{"type": float64(typeTextDisplay), "content": string(big)}}
	_, err := Plan(in)
	assert.Error(t, err)
}
