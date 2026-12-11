package votekick

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"

	"github.com/NLLCommunity/heimdallr/rave"
)

const (
	votePrefix     = "/votekick/vote/"
	pagePrefix     = "/votekick/page/"
	ballotsPerPage = 4
)

var Interactions = newService(time.Now).interactions()

func (s *service) interactions() rave.BundledInteractions {
	return rave.Bundle(
		rave.Slash("votekick", "Open a vote to kick a newcomer or see votes you can join").
			AddContexts(discord.InteractionContextTypeGuild).
			AddIntegrationTypes(discord.ApplicationIntegrationTypeGuildInstall).
			AddOptions(rave.OptionUser("target", "The newcomer to open a ballot for. Opening a ballot casts your vote.")).
			HandleSlash(s.handleCommand),
		rave.Component(votePrefix+"{id}").HandleButton(s.handleVote),
		rave.Component(pagePrefix+"{page}").HandleButton(s.handlePage),
	)
}

func (s *service) handleCommand(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	response := ballotMessage(unavailable)
	if guildID := e.GuildID(); guildID != nil {
		api, userID := e.Client().Rest, e.User().ID
		if targetID, ok := data.OptSnowflake("target"); ok {
			b, problem := s.open(api, *guildID, userID, targetID)
			if problem != "" {
				response = ballotMessage(problem)
			} else {
				response = renderBallots([]ballot{b}, userID, 0)
			}
		} else {
			ballots, problem := s.list(api, *guildID, userID)
			if problem != "" {
				response = ballotMessage(problem)
			} else {
				response = renderBallots(ballots, userID, 0)
			}
		}
	}
	_, err := e.UpdateInteractionResponse(response)
	return err
}

func (s *service) handleVote(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}
	message := unavailable
	if guildID := e.GuildID(); guildID != nil {
		message = s.vote(e.Client().Rest, *guildID, e.User().ID, e.Vars["id"])
	}
	_, err := e.UpdateInteractionResponse(ballotMessage(message))
	return err
}

func (s *service) handlePage(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	if !e.Message.Flags.Has(discord.MessageFlagEphemeral) {
		return e.CreateMessage(discord.NewMessageCreate().WithContent(unavailable).WithFlags(discord.MessageFlagEphemeral))
	}
	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}
	response := ballotMessage(unavailable).WithComponents()
	if guildID := e.GuildID(); guildID != nil {
		page, err := strconv.Atoi(e.Vars["page"])
		if err == nil {
			ballots, problem := s.list(e.Client().Rest, *guildID, e.User().ID)
			if problem != "" {
				response = ballotMessage(problem).WithComponents()
			} else {
				response = renderBallots(ballots, e.User().ID, page)
			}
		}
	}
	_, err := e.UpdateInteractionResponse(response)
	return err
}

func noMentions() *discord.AllowedMentions {
	return &discord.AllowedMentions{Parse: []discord.AllowedMentionType{}}
}

func ballotMessage(content string) discord.MessageUpdate {
	return discord.NewMessageUpdate().WithContent(content).WithAllowedMentions(noMentions())
}

func renderBallots(ballots []ballot, userID snowflake.ID, page int) discord.MessageUpdate {
	if len(ballots) == 0 {
		return ballotMessage("There are no open vote-kick ballots you can participate in.").WithComponents()
	}
	slices.SortFunc(ballots, func(a, b ballot) int {
		if order := a.expiresAt.Compare(b.expiresAt); order != 0 {
			return order
		}
		return cmp.Compare(a.id, b.id)
	})

	lastPage := (len(ballots) - 1) / ballotsPerPage
	page = min(max(page, 0), lastPage)
	start := page * ballotsPerPage
	selected := ballots[start:min(start+ballotsPerPage, len(ballots))]
	rows := make([]discord.LayoutComponent, 0, len(selected)+1)
	var content strings.Builder
	for i, b := range selected {
		label := "Vote to kick"
		if len(selected) > 1 {
			fmt.Fprintf(&content, "%d. ", i+1)
			label += fmt.Sprintf(" #%d", i+1)
		}
		fmt.Fprintf(&content, "<@%s> · voting ends <t:%d:R>", b.targetID, b.expiresAt.Unix())
		if b.openerID == userID {
			content.WriteString(" · Your vote was recorded.\n")
			continue
		}
		content.WriteByte('\n')
		rows = append(rows, discord.NewActionRow(discord.NewDangerButton(label, votePrefix+b.id)))
	}

	var navigation []discord.InteractiveComponent
	if page > 0 {
		navigation = append(navigation, discord.NewSecondaryButton("Previous", pagePrefix+strconv.Itoa(page-1)))
	}
	if page < lastPage {
		navigation = append(navigation, discord.NewSecondaryButton("Next", pagePrefix+strconv.Itoa(page+1)))
	}
	if len(navigation) > 0 {
		rows = append(rows, discord.NewActionRow(navigation...))
	}
	return ballotMessage(content.String()).WithComponents(rows...)
}
