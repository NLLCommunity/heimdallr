// Package posts contains the pure splitting algorithm that packs an array
// of V2 components into Discord-message-sized chunks, plus the sync engine
// that drives Discord-side updates from a Post's stored state.
package posts

import (
	"fmt"

	"github.com/NLLCommunity/heimdallr/utils"
)

// Discord component type codes (mirrors message-builder.js).
const (
	typeActionRow    = 1
	typeButton       = 2
	typeSection      = 9
	typeTextDisplay  = 10
	typeThumbnail    = 11
	typeMediaGallery = 12
	typeSeparator    = 14
	typeContainer    = 17
)

// componentTypeNames lists every V2 component type the splitter recognizes.
// Anything outside this set is rejected at save time so a malformed payload
// can't sit in the DB and only blow up at publish.
var componentTypeNames = map[int]string{
	typeActionRow:    "action_row",
	typeButton:       "button",
	typeSection:      "section",
	typeTextDisplay:  "text_display",
	typeThumbnail:    "thumbnail",
	typeMediaGallery: "media_gallery",
	typeSeparator:    "separator",
	typeContainer:    "container",
}

// topLevelComponentTypes is the subset of component types Discord allows at
// the top level of a V2 message. Buttons and thumbnails only appear nested
// (action_row children, section accessories), and rejecting them up-front is
// cheaper and clearer than letting disgo's parser drop them silently.
var topLevelComponentTypes = map[int]bool{
	typeActionRow:    true,
	typeSection:      true,
	typeTextDisplay:  true,
	typeMediaGallery: true,
	typeSeparator:    true,
	typeContainer:    true,
}

// validateStructure checks the basic V2-component shape so malformed input
// fails at save time instead of at publish:
//
//   - The root must be a JSON object with a numeric "type" field.
//   - That type must be valid at the top level (no bare buttons/thumbnails).
//   - Any nested object under "components" or as a section "accessory" must
//     have a known type code.
//
// Position-specific rules deeper in the tree (an action_row may only contain
// buttons; a section's accessory must be a thumbnail or button) are
// intentionally not enforced here — disgo's parser already rejects those at
// publish, and duplicating the rules here risks drift.
func validateStructure(v any) error {
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("component is not a JSON object")
	}
	typeF, ok := obj["type"].(float64)
	if !ok {
		return fmt.Errorf(`component is missing a numeric "type" field`)
	}
	if typeF != float64(int(typeF)) {
		return fmt.Errorf(`component "type" %v is not an integer`, typeF)
	}
	t := int(typeF)
	if !topLevelComponentTypes[t] {
		if name, known := componentTypeNames[t]; known {
			return fmt.Errorf("type %d (%s) is not valid as a top-level component", t, name)
		}
		return fmt.Errorf("unknown component type %d", t)
	}
	return walkNestedTypes(obj)
}

// walkNestedTypes recurses through "components" arrays and "accessory"
// objects, requiring each to carry a known type code. Used by validateStructure
// after the top-level check has succeeded.
func walkNestedTypes(obj map[string]any) error {
	if children, ok := obj["components"].([]any); ok {
		for _, c := range children {
			childObj, ok := c.(map[string]any)
			if !ok {
				return fmt.Errorf("nested component is not a JSON object")
			}
			if err := requireKnownType(childObj, "nested component"); err != nil {
				return err
			}
			if err := walkNestedTypes(childObj); err != nil {
				return err
			}
		}
	}
	if acc, ok := obj["accessory"].(map[string]any); ok {
		if err := requireKnownType(acc, "section accessory"); err != nil {
			return err
		}
		if err := walkNestedTypes(acc); err != nil {
			return err
		}
	}
	return nil
}

func requireKnownType(obj map[string]any, label string) error {
	typeF, ok := obj["type"].(float64)
	if !ok {
		return fmt.Errorf(`%s is missing a numeric "type" field`, label)
	}
	if typeF != float64(int(typeF)) {
		return fmt.Errorf(`%s "type" %v is not an integer`, label, typeF)
	}
	if _, known := componentTypeNames[int(typeF)]; !known {
		return fmt.Errorf("unknown %s type %d", label, int(typeF))
	}
	return nil
}

// Plan packs a top-level component array into the smallest number of
// Discord-message-sized chunks, splitting only at top-level boundaries.
func Plan(components []any) ([][]any, error) {
	var chunks [][]any
	var current []any
	var size utils.V2MessageSize
	for _, component := range components {
		var next utils.V2MessageSize
		if err := next.Count(component); err != nil {
			return nil, err
		}
		if err := validateStructure(component); err != nil {
			return nil, err
		}
		if err := next.Validate(); err != nil {
			return nil, err
		}
		combined := utils.V2MessageSize{
			Components: size.Components + next.Components,
			TextChars:  size.TextChars + next.TextChars,
			MediaItems: size.MediaItems + next.MediaItems,
		}
		if combined.Validate() != nil {
			chunks = append(chunks, current)
			current = nil
			combined = next
		}
		current = append(current, component)
		size = combined
	}
	if len(current) != 0 {
		chunks = append(chunks, current)
	}
	return chunks, nil
}
