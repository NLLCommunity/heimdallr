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

func AutomaticApprovalLabel(hideAttribution bool) string {
	if hideAttribution {
		return ""
	}
	return "-# Approved automatically by Conditional Gatekeep"
}

func ModeratorApprovalLabel(userID snowflake.ID) string {
	return "-# Approved by " + discord.UserMention(userID)
}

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
		return hasNoticeLayout(notice.Components)
	}
	return strings.TrimSpace(notice.Text) != ""
}

func hasNoticeLayout(components string) bool {
	components = strings.TrimSpace(components)
	return components != "" && (!strings.HasPrefix(components, "[") || !strings.HasSuffix(components, "]") ||
		strings.TrimSpace(components[1:len(components)-1]) != "")
}

// SendMessage renders the selected format and appends generated text after
// rendering, so annotations are never interpreted as template input.
func SendMessage(client *bot.Client, guild discord.Guild, member discord.Member, notice model.GatekeepNotice, annotation string) error {
	return sendMessage(client, guild, member, notice, annotation, false)
}

func sendMessage(client *bot.Client, guild discord.Guild, member discord.Member, notice model.GatekeepNotice, annotation string, checkPlainTextLimit bool) error {
	data := utils.NewMessageTemplateData(member, guild)
	message := discord.MessageCreate{AllowedMentions: &discord.AllowedMentions{Users: []snowflake.ID{member.User.ID}}}
	if notice.UseV2 {
		layout, err := utils.BuildV2Message(notice.Components, data, utils.BuildEmojiMap(client, guild.ID), annotation)
		if err != nil {
			return fmt.Errorf("render Components V2: %w", err)
		}
		message.Flags = discord.MessageFlagIsComponentsV2
		message.Components = layout
	} else {
		text, err := mustache.RenderRaw(notice.Text, true, data)
		if err != nil {
			return fmt.Errorf("render notice text: %w", err)
		}
		message.Content = appendNoticeText(text, annotation)
		if checkPlainTextLimit {
			if err := validateNoticeTextSize(message.Content); err != nil {
				return err
			}
		}
	}
	_, err := client.Rest.CreateMessage(notice.Channel, message)
	return err
}

// ValidateNoticeSize reserves room for the supplied annotation in the
// configured format. Rendered notices are checked again before sending.
func ValidateNoticeSize(notice model.GatekeepNotice, annotation string) error {
	if hasNoticeLayout(notice.Components) {
		v2Annotation := ""
		if notice.UseV2 {
			v2Annotation = annotation
		}
		if err := utils.ValidateV2ComponentsJSON(notice.Components, v2Annotation); err != nil {
			return err
		}
	}
	if !notice.UseV2 && noticeHasContent(notice) {
		return validateNoticeTextSize(appendNoticeText(notice.Text, annotation))
	}
	return nil
}

func appendNoticeText(text, annotation string) string {
	if annotation == "" {
		return text
	}
	return text + "\n\n" + annotation
}

func validateNoticeTextSize(text string) error {
	const maxPlainText = 2000
	if utf8.RuneCountInString(text) > maxPlainText {
		return fmt.Errorf("message exceeds %d characters including any generated text", maxPlainText)
	}
	return nil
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
