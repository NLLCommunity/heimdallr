package utils

import (
	"fmt"
	"unicode/utf8"

	"github.com/disgoorg/disgo/discord"
)

const (
	MaxV2Components = 40
	MaxV2TextChars  = 4000
	MaxV2MediaItems = 10
)

// V2MessageSize tracks Discord's message-wide limits.
type V2MessageSize struct {
	Components int
	TextChars  int
	MediaItems int
}

// Count adds a decoded component and its descendants to the message size.
func (size *V2MessageSize) Count(component any) error {
	return size.count(component, 0)
}

func (size *V2MessageSize) count(component any, depth int) error {
	if depth > maxComponentDepth {
		return errComponentTooDeep
	}
	obj, ok := component.(map[string]any)
	if !ok {
		return nil // Component shape is checked by the parser.
	}
	size.Components++
	switch obj["type"] {
	case float64(discord.ComponentTypeTextDisplay):
		if content, ok := obj["content"].(string); ok {
			size.TextChars += utf8.RuneCountInString(content)
		}
	case float64(discord.ComponentTypeMediaGallery):
		if items, ok := obj["items"].([]any); ok {
			size.MediaItems += len(items)
		}
	}
	if children, ok := obj["components"].([]any); ok {
		for _, child := range children {
			if err := size.count(child, depth+1); err != nil {
				return err
			}
		}
	}
	if accessory, ok := obj["accessory"].(map[string]any); ok {
		return size.count(accessory, depth+1)
	}
	return nil
}

func (size V2MessageSize) Validate() error {
	switch {
	case size.Components > MaxV2Components:
		return fmt.Errorf("V2 message exceeds %d components", MaxV2Components)
	case size.TextChars > MaxV2TextChars:
		return fmt.Errorf("V2 message exceeds %d text display characters", MaxV2TextChars)
	case size.MediaItems > MaxV2MediaItems:
		return fmt.Errorf("V2 message exceeds %d media items", MaxV2MediaItems)
	default:
		return nil
	}
}
