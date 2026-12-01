//go:build ignore

// Render real templates for offline browser integration tests.
package main

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/NLLCommunity/heimdallr/gatekeep"
	"github.com/NLLCommunity/heimdallr/model"
	"github.com/NLLCommunity/heimdallr/web/templates/components"
	"github.com/NLLCommunity/heimdallr/web/templates/layouts"
	"github.com/NLLCommunity/heimdallr/web/templates/pages"
	"github.com/NLLCommunity/heimdallr/web/templates/partials"
	"github.com/a-h/templ"
)

func main() {
	ctx := context.Background()
	write := func(name string, component templ.Component) {
		f, err := os.Create(filepath.Join(os.Args[1], name+".html"))
		if err != nil {
			panic(err)
		}
		defer f.Close()
		if err := component.Render(ctx, f); err != nil {
			panic(err)
		}
	}
	channels := []components.ChannelGroup{{Channels: []components.ChannelInfo{{ID: "123", Name: "announcements"}}}}
	write("post", pages.PostEditor(layouts.NavData{ExtraScripts: []string{"post-editor.js"}}, pages.PostEditorData{
		GuildID: "1", Channels: channels,
		Post: model.Post{ID: 1, Version: 2, Name: "Test post", ChannelID: 123,
			ComponentsJSON: `{"version":1,"messages":[{"components":[{"type":10,"content":"First message","id":15}]},{"components":[{"type":10,"content":"Second message"}]}]}`},
	}))
	write("sandbox", pages.Sandbox(layouts.NavData{}, pages.SandboxData{GuildID: "1", Channels: channels}))
	manual := partials.GatekeepPanelData{GuildID: "1", System: model.GatekeepManual, ApprovedMessageV2: true, ApprovedMessageV2Json: `[{"type":10,"content":"Hello {{user}}","id":17}]`}
	conditional := partials.GatekeepPanelData{GuildID: "1", System: model.GatekeepConditional, PendingMessage: "Please wait for manual review.", PendingMessageChannel: "123", Channels: channels}
	settings := partials.SettingsGatekeep(partials.GatekeepData{
		Master: partials.GatekeepMasterData{GuildID: "1", System: model.GatekeepManual, SavedSystem: model.GatekeepManual}, Manual: manual,
		Conditional: conditional,
	})
	birthday := partials.SettingsBirthday(partials.BirthdayData{GuildID: "1", MessageV2: false, MessageV2Json: "[]", Channels: channels})
	votekick := model.GuildSettings{VotekickNewcomerHours: 24, VotekickDurationMinutes: 5, VotekickMinimumYes: 5}
	write("votekick", pages.Dashboard(layouts.NavData{GuildID: "1", IsAdmin: true}, "1", templ.Join(
		partials.SettingsModChannel(partials.ModChannelData{GuildID: "1", Channels: channels}),
		partials.SettingsVotekick(partials.VotekickData{GuildID: "1", Settings: &votekick}),
	)))
	votekick.VotekickEnabled = true
	votekick.VotekickAutoTimeout = true
	votekick.VotekickNewcomerHours = 48
	votekick.VotekickActivityMessages = 10
	votekick.VotekickCutoffMinutes = 25
	write("votekick-saved", partials.SettingsVotekick(partials.VotekickData{GuildID: "1", Settings: &votekick, SaveSuccess: true}))
	write("settings-fragment", partials.GatekeepPanel(manual))
	write("gatekeep-master", partials.GatekeepMaster(partials.GatekeepMasterData{
		GuildID: "1", System: model.GatekeepConditional, SavedSystem: model.GatekeepConditional, Enabled: true, SaveSuccess: true,
	}))
	updated := conditional
	updated.PendingMessage = "Updated pending review instructions"
	updated.SaveSuccess = true
	write("gatekeep-conditional", partials.GatekeepPanel(updated))
	invalid := conditional
	invalid.SaveError = "Correct the highlighted rule expressions before saving."
	invalid.RuleIssues = []gatekeep.RuleIssue{{RuleNumber: 2, Line: 1, Column: 8, Message: "expected expression"}}
	write("gatekeep-invalid-rules", partials.GatekeepPanel(invalid))
	write("gatekeep-preview", partials.GatekeepPreview(partials.GatekeepPreviewData{
		MemberID: "23", AccountAge: "720h0m0s", Snapshot: `{ "username": "<script>profile</script>", "server_tag": "NLL" }`,
		Result:      gatekeep.Evaluation{Outcomes: []gatekeep.RuleOutcome{{RuleName: "<b>Review name</b>", Matched: true}}},
		Unavailable: []string{"nickname"},
	}))
	write("birthday-fragment", birthday)
	// Supply the settings fragments as children through the templ context.
	f, err := os.Create(filepath.Join(os.Args[1], "settings.html"))
	if err != nil {
		panic(err)
	}
	defer f.Close()
	child := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		if err := settings.Render(ctx, w); err != nil {
			return err
		}
		return birthday.Render(ctx, w)
	})
	if err := layouts.Base("Settings", layouts.NavData{ExtraScripts: []string{"gatekeep-rules.js"}}).Render(templ.WithChildren(ctx, child), f); err != nil {
		panic(err)
	}
}
