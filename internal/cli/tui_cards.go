package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gb/internal/api"
)

type chatCardResult struct {
	key string
	err error
}

type cardSelection struct {
	option int
	picks  map[int]bool
}

func (s cardSelection) chosen(i int, multi bool) bool {
	if multi {
		return s.picks[i]
	}
	return s.option == i
}

type chatCardPanel struct {
	reviews []api.CardReview
	index   int
	cardSelection
	selections map[int]cardSelection
	confirm    api.CardResponse
	busy       bool
	status     string
	viewport   viewport.Model
}

func (m *chatModel) cardKey(entryID string) string {
	return m.selected + "\x00" + entryID
}

func (m *chatModel) pendingReviews() []api.CardReview {
	var reviews []api.CardReview
	replaced := make(map[string]bool)
	for i := len(m.entries) - 1; i >= 0; i-- {
		entry := &m.entries[i]
		if entry.DraftReplaces != "" {
			replaced[entry.DraftReplaces] = true
		}
		if replaced[entry.ID] || m.cardActions[m.cardKey(entry.ID)] != "" {
			continue
		}
		if review := entry.ReviewCard(); review != nil {
			reviews = append(reviews, *review)
		}
	}
	return reviews
}

func (m *chatModel) openCards() {
	reviews := m.pendingReviews()
	if len(reviews) == 0 {
		return
	}
	m.cardPanel = &chatCardPanel{reviews: reviews, cardSelection: cardSelection{picks: map[int]bool{}}, selections: make(map[int]cardSelection), viewport: viewport.New(1, 1)}
	m.renderCard()
}

func (m *chatModel) cardAction(key string) tea.Cmd {
	key = strings.ToLower(key)
	panel := m.cardPanel
	if panel.busy {
		return nil
	}
	card := panel.reviews[panel.index]
	switch key {
	case "esc":
		if panel.confirm.Action != "" {
			panel.confirm = api.CardResponse{}
		} else {
			m.cardPanel = nil
		}
		return nil
	case "pgup":
		panel.viewport.ViewUp()
		return nil
	case "pgdown":
		panel.viewport.ViewDown()
		return nil
	}

	if panel.confirm.Action != "" {
		if key == "y" {
			return m.submitCard(card, panel.confirm)
		}
		return nil
	}
	switch key {
	case "left", "right":
		offset := 1
		if key == "left" {
			offset = -1
		}
		next := max(0, min(len(panel.reviews)-1, panel.index+offset))
		if next == panel.index {
			return nil
		}
		panel.selections[panel.index] = panel.cardSelection
		panel.index = next
		panel.cardSelection = panel.selections[next]
		if panel.picks == nil {
			panel.picks = make(map[int]bool)
		}
		panel.status = ""
		panel.viewport.GotoTop()
		m.renderCard()
		return nil
	}

	if card.Unavailable != "" || m.cardActions[m.cardKey(card.EntryID)] != "" {
		return nil
	}
	if card.Email != nil {
		switch key {
		case "s":
			panel.confirm.Action = "send"
		case "d":
			panel.confirm.Action = "discard"
		}
		return nil
	}

	question := card.Question
	panel.status = ""
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' && int(key[0]-'1') < len(question.Options) {
		panel.option = int(key[0] - '1')
		if question.MultiSelect {
			key = " "
		}
	}
	switch key {
	case "up":
		panel.option = max(0, panel.option-1)
	case "down":
		panel.option = min(len(question.Options)-1, panel.option+1)
	case " ":
		if question.MultiSelect {
			panel.picks[panel.option] = !panel.picks[panel.option]
		}
	case "d":
		panel.confirm.Action = "dismiss"
	case "enter":
		var choices []string
		for i := range question.Options {
			if panel.chosen(i, question.MultiSelect) {
				choices = append(choices, fmt.Sprint(i+1))
			}
		}
		if len(choices) > 0 {
			panel.confirm = api.CardResponse{Action: "answer", Values: choices}
		} else {
			panel.status = "Select at least one option with Space"
		}
	}
	m.renderCard()
	return nil
}

func (m *chatModel) submitCard(card api.CardReview, response api.CardResponse) tea.Cmd {
	panel := m.cardPanel
	panel.busy, panel.status = true, "Submitting…"
	agentID, key := m.selected, m.cardKey(card.EntryID)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
		defer cancel()
		err := m.client.SubmitReview(ctx, agentID, card, response)
		return chatCardResult{key, err}
	}
}

func (m *chatModel) updateCard(result chatCardResult) tea.Cmd {
	if result.err == nil {
		m.cardActions[result.key] = "Accepted by Grok Bot"
	} else if errors.Is(result.err, api.ErrCardUnconfirmed) {
		m.cardActions[result.key] = "Action unconfirmed"
	}
	if panel := m.cardPanel; panel != nil {
		panel.busy, panel.confirm = false, api.CardResponse{}
		if result.err != nil {
			panel.status = result.err.Error()
		} else {
			panel.status = "Accepted by Grok Bot. The conversation will refresh."
		}
	}
	m.renderHistory()
	return tea.Batch(m.loadHistory(), m.loadRoster())
}

func (m *chatModel) renderCard() {
	panel := m.cardPanel
	if panel == nil || !m.fits() {
		return
	}
	panel.viewport.Width = m.width - 4
	panel.viewport.Height = m.height - 5
	card := panel.reviews[panel.index]
	var content string
	optionLine := -1
	if card.Email != nil {
		email := card.Email
		var lines []string
		for _, field := range []struct{ name, value string }{
			{"From", email.From}, {"To", strings.Join(email.To, ", ")},
			{"Cc", strings.Join(email.CC, ", ")}, {"Bcc", strings.Join(email.BCC, ", ")},
			{"Subject", email.Subject}, {"Replying to", card.ReplyTo},
		} {
			if field.value != "" {
				lines = append(lines, chatTitle.Render(field.name)+"  "+chatText(field.value))
			}
		}
		content = strings.Join(lines, "\n") + "\n\n" + chatText(email.Body)
	} else {
		question := card.Question
		content = chatTitle.Render(chatText(question.Prompt))
		if question.HelpText != "" {
			content += "\n\n" + chatText(question.HelpText)
		}
		content += "\n"
		for i, option := range question.Options {
			content += "\n"
			prefix := "  "
			if i == panel.option {
				optionLine = strings.Count(ansi.Hardwrap(content, panel.viewport.Width, true), "\n")
				prefix = "› "
			}
			if question.MultiSelect {
				if panel.picks[i] {
					prefix += "[✓] "
				} else {
					prefix += "[ ] "
				}
			}
			label := fmt.Sprintf("%d. %s", i+1, chatText(option.Label))
			if i == panel.option {
				label = chatTitle.Render(label)
			}
			content += prefix + label
			if option.Description != "" {
				content += "\n    " + chatDim.Render(chatText(option.Description))
			}
		}
	}
	panel.viewport.SetContent(ansi.Hardwrap(content, panel.viewport.Width, true))
	if optionLine >= 0 {
		if optionLine < panel.viewport.YOffset {
			panel.viewport.SetYOffset(optionLine)
		} else if optionLine >= panel.viewport.YOffset+panel.viewport.Height {
			panel.viewport.SetYOffset(optionLine - panel.viewport.Height + 1)
		}
	}
}

func (m *chatModel) viewCard() string {
	panel := m.cardPanel
	card := panel.reviews[panel.index]
	title, help := "Question", "↑↓ or 1–9 Choose · Enter Review · D Dismiss · ←→ Cards · Esc Back"
	if card.Email != nil {
		title, help = "Email draft", "S Review send · D Discard · ←→ Cards · Esc Back"
	} else if card.Question.MultiSelect {
		help = "Space or 1–9 Toggle · Enter Review · D Dismiss · ←→ Cards · Esc Back"
	}
	status := panel.status
	switch {
	case panel.busy:
		help = "Waiting for Grok Bot…"
	case panel.confirm.Action != "":
		switch panel.confirm.Action {
		case "send":
			email := card.Email
			recipients := append([]string{}, email.To...)
			recipients = append(recipients, email.CC...)
			recipients = append(recipients, email.BCC...)
			status = "Send to " + strings.Join(recipients, ", ") + "?"
		case "discard":
			status = "Discard draft “" + card.Email.Subject + "”?"
		case "dismiss":
			status = "Dismiss this question?"
		case "answer":
			var labels []string
			for i, option := range card.Question.Options {
				if panel.chosen(i, card.Question.MultiSelect) {
					labels = append(labels, option.Label)
				}
			}
			status = "Submit “" + strings.Join(labels, ", ") + "”?"
		}
		help = "Y Confirm · Esc Cancel · PgUp/PgDn Scroll"
	case card.Unavailable != "":
		status = card.Unavailable
		help = "←→ Cards · Esc Back"
	case m.cardActions[m.cardKey(card.EntryID)] != "":
		if status == "" {
			status = m.cardActions[m.cardKey(card.EntryID)]
		}
		help = "←→ Cards · Esc Back"
	}
	header := fmt.Sprintf("%s  %d/%d", title, panel.index+1, len(panel.reviews))
	if i := m.selectedIndex(); i >= 0 {
		header += "  ·  " + m.bots[i].Name
	}
	if panel.viewport.TotalLineCount() > panel.viewport.Height {
		header += fmt.Sprintf("  ·  %.0f%%  ·  PgUp/PgDn", panel.viewport.ScrollPercent()*100)
	}
	return " " + chatTitle.Render(chatLineText(header, m.width-2)) + "\n\n  " + strings.ReplaceAll(panel.viewport.View(), "\n", "\n  ") +
		"\n " + chatAlert.Render(chatLineText(status, m.width-2)) +
		"\n " + chatDim.Render(chatLineText(help, m.width-2))
}
