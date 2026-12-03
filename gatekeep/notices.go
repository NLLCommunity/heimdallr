package gatekeep

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/cbroglie/mustache"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/utils"
)

const AutomaticApprovalLabel = "-# Approved automatically by Conditional Gatekeep"

func SendNotice(client *bot.Client, guildID snowflake.ID, member discord.Member, notice model.GatekeepNotice, annotation string) error {
	if notice.Channel == 0 || !noticeHasContent(notice) {
		return nil
	}
	guild, ok := client.Caches.Guild(guildID)
	if !ok {
		resolved, err := client.Rest.GetGuild(guildID, false)
		if err != nil {
			return fmt.Errorf("resolve notice guild: %w", err)
		}
		guild = resolved.Guild
	}
	return sendMessage(client, guild, member, notice, annotation, true)
}

func noticeHasContent(notice model.GatekeepNotice) bool {
	if notice.UseV2 {
		components := strings.TrimSpace(notice.Components)
		return components != "" && (!strings.HasPrefix(components, "[") || !strings.HasSuffix(components, "]") ||
			strings.TrimSpace(components[1:len(components)-1]) != "")
	}
	return strings.TrimSpace(notice.Text) != ""
}

// SendMessage renders the selected format and appends generated text after
// rendering, so annotations are never interpreted as template input.
func SendMessage(client *bot.Client, guild discord.Guild, member discord.Member, notice model.GatekeepNotice, annotation string) error {
	return sendMessage(client, guild, member, notice, annotation, false)
}

func sendMessage(client *bot.Client, guild discord.Guild, member discord.Member, notice model.GatekeepNotice, annotation string, checkLimits bool) error {
	data := utils.NewMessageTemplateData(member, guild)
	message := discord.MessageCreate{AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{member.User.ID}}}
	if notice.UseV2 {
		layout, err := utils.BuildV2Message(notice.Components, data, utils.BuildEmojiMap(client, guild.ID))
		if err != nil {
			return fmt.Errorf("render Components V2: %w", err)
		}
		if annotation != "" {
			layout = append(layout, discord.NewTextDisplay(annotation))
		}
		message.Flags = discord.MessageFlagIsComponentsV2
		message.Components = layout
	} else {
		text, err := mustache.RenderRaw(notice.Text, true, data)
		if err != nil {
			return fmt.Errorf("render notice text: %w", err)
		}
		if annotation != "" {
			text += "\n\n" + annotation
		}
		message.Content = text
	}
	if checkLimits {
		if err := validateNoticeSize(message.Content, message.Components, ""); err != nil {
			return err
		}
	}
	_, err := client.Rest.CreateMessage(notice.Channel, message)
	return err
}

// ValidateNoticeSize reserves room for the supplied annotation in the
// configured format. Rendered notices are checked again before sending.
func ValidateNoticeSize(notice model.GatekeepNotice, annotation string) error {
	if !noticeHasContent(notice) {
		return nil
	}
	if !notice.UseV2 {
		return validateNoticeSize(notice.Text, nil, annotation)
	}
	layout, err := utils.ParseComponents(notice.Components)
	if err != nil {
		return err
	}
	if len(layout) == 0 {
		return fmt.Errorf("V2 components must include a message layout")
	}
	return validateNoticeSize("", layout, annotation)
}

func validateNoticeSize(text string, layout []discord.LayoutComponent, annotation string) error {
	const maxPlainText = 2000
	const maxV2Text = 4000
	const maxV2Components = 40
	const maxV2MediaItems = 10

	if len(layout) == 0 {
		size := utf8.RuneCountInString(text)
		if annotation != "" {
			size += 2 + utf8.RuneCountInString(annotation)
		}
		if size > maxPlainText {
			return fmt.Errorf("message exceeds %d characters including any generated text", maxPlainText)
		}
		return nil
	}

	var size noticeLayoutSize
	for _, component := range layout {
		size.add(component)
	}
	if annotation != "" {
		size.add(discord.NewTextDisplay(annotation))
	}
	switch {
	case size.components > maxV2Components:
		return fmt.Errorf("V2 message exceeds %d components including any generated text display", maxV2Components)
	case size.text > maxV2Text:
		return fmt.Errorf("V2 message exceeds %d text display characters including any generated text", maxV2Text)
	case size.mediaItems > maxV2MediaItems:
		return fmt.Errorf("V2 message exceeds %d media items", maxV2MediaItems)
	default:
		return nil
	}
}

type noticeLayoutSize struct {
	components int
	text       int
	mediaItems int
}

func (size *noticeLayoutSize) add(component discord.Component) {
	size.components++
	switch c := component.(type) {
	case discord.TextDisplayComponent:
		size.text += utf8.RuneCountInString(c.Content)
	case discord.MediaGalleryComponent:
		size.mediaItems += len(c.Items)
	}
	if container, ok := component.(discord.ComponentIter); ok {
		for child := range container.SubComponents() {
			size.add(child)
		}
	}
}

func FailedRuleAnnotation(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "-# Failed checks: " + RuleLabels(names)
}

var escapeLabel = strings.NewReplacer(
	`\`, `\\`, `*`, `\*`, `_`, `\_`, "`", "\\`", `~`, `\~`, `|`, `\|`, `>`, `\>`,
	`<`, `\<`, `[`, `\[`, `]`, `\]`, `(`, `\(`, `)`, `\)`, "@", "@\u200b", "\n", " ", "\r", " ",
)

func RuleLabels(names []string) string {
	labels := make([]string, 0, len(names))
	for _, name := range names {
		labels = append(labels, escapeLabel.Replace(name))
	}
	return strings.Join(labels, ", ")
}
