package cli

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"gb/internal/api"
)

var (
	chatAccent  = lipgloss.AdaptiveColor{Light: "#075F74", Dark: "#75DDD0"}
	chatMuted   = lipgloss.AdaptiveColor{Light: "#596579", Dark: "#9BAABA"}
	chatLine    = lipgloss.AdaptiveColor{Light: "#AAB4C4", Dark: "#47546A"}
	chatWarning = lipgloss.AdaptiveColor{Light: "#884600", Dark: "#FFC477"}
	chatTitle   = lipgloss.NewStyle().Foreground(chatAccent).Bold(true)
	chatDim     = lipgloss.NewStyle().Foreground(chatMuted)
	chatAlert   = lipgloss.NewStyle().Foreground(chatWarning)
)

func chatText(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, ansi.Strip(s))
}

func chatLineText(s string, width int) string {
	return ansi.Truncate(strings.Join(strings.Fields(chatText(s)), " "), width, "…")
}

func (m *chatModel) fits() bool { return m.width >= 30 && m.height >= 12 }

func (m *chatModel) showSidebar() bool { return !m.simple && m.width >= 76 }
func (m *chatModel) sidebarWidth() int { return min(30, m.width/3) }

func (m *chatModel) chatWidth() int {
	if m.showSidebar() {
		return m.width - m.sidebarWidth()
	}
	return m.width
}

func (m *chatModel) resize(width, height int) {
	m.width, m.height = width, height
	if m.finder != nil {
		m.finder.input.Width = max(1, width-10)
	}
	transcriptWidth := max(1, m.chatWidth()-4)
	if transcriptWidth != m.transcript.Width {
		m.markdown = nil
		m.messageCache = nil
		m.transcript.Width = transcriptWidth
	}
	m.composer.SetWidth(max(3, m.chatWidth()-4))
	m.fitComposer()
}

func (m *chatModel) fitComposer() {
	rows := max(2, min(m.composer.LineCount(), 6, m.height/3))
	if rows != m.composer.Height() {
		m.composer.SetHeight(rows)
	}
	height := max(1, m.height-6-rows-m.suggestionHeight())
	if m.transcript.Height == height {
		return
	}
	follow := m.transcript.AtBottom()
	m.transcript.Height = height
	if follow {
		m.transcript.GotoBottom()
	} else {
		m.transcript.SetYOffset(m.transcript.YOffset)
	}
}

func (m *chatModel) renderHistory() {
	if !m.fits() {
		return
	}
	atBottom := m.transcript.AtBottom()
	oldOffset := m.transcript.YOffset
	entries := m.entries
	if pending := m.outbox[m.selected]; len(pending) > 0 {
		entries = slices.Concat(entries, pending)
	}
	if len(entries) == 0 {
		placeholder := "No messages yet."
		if m.offline() {
			placeholder = "Offline · waiting for conversation history"
		} else if !m.rosterLoaded && m.rosterErr != nil {
			placeholder = "Could not load bots. Ctrl+R to retry."
		} else if m.rosterLoading && !m.rosterLoaded {
			placeholder = "Connecting…"
		} else if m.historyLoading {
			placeholder = "Loading conversation…"
		} else if m.historyErr != nil {
			placeholder = "Conversation unavailable."
		}
		m.transcript.SetContent(chatDim.Render(placeholder))
		return
	}

	botName := "Grok Bot"
	if index := m.selectedIndex(); index >= 0 {
		botName = m.bots[index].Name
	}
	blocks := make([]string, 0, len(entries))
	messageCache := make(map[string]string)
	for _, entry := range entries {
		if entry.Kind == "tool-call" || entry.Kind == "event" {
			continue
		}
		body := chatText(entry.Body())
		if review := entry.ReviewCard(); review != nil {
			status := m.cardActions[m.cardKey(entry.ID)]
			if status == "" {
				status = "Ctrl+G Review"
			}
			if review.Email != nil {
				body = "Email draft · " + chatText(review.Email.Subject)
				if len(review.Email.To) > 0 {
					body += "\nTo  " + chatText(strings.Join(review.Email.To, ", "))
				}
			} else {
				body = "Question · " + chatText(review.Question.Prompt)
				for i, opt := range review.Question.Options {
					body += fmt.Sprintf("\n  %d. %s", i+1, chatText(opt.Label))
				}
			}
			body += "\n" + status
		} else if entry.Message != nil && entry.Message.Type == "email-draft" && entry.DraftSendState != "" {
			body = "Email draft · " + chatText(entry.DraftSendState)
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		speaker := entry.Speaker(botName)
		if speaker == "you" {
			speaker = "You"
		}
		byline := strings.TrimSpace(speaker + "   " + entry.Time())
		if entry.Pending() {
			byline += "  ·  writing"
		}
		style := chatDim
		if entry.FromBot() {
			style = chatTitle
		}
		width := m.transcript.Width
		message := entry.Kind == "message" || (entry.Kind == "send-message" && entry.Message != nil && entry.Message.Type == "text")
		rendered := ""
		if message && !m.rawMarkdown {
			rendered = m.messageCache[body]
			if rendered == "" {
				if m.markdown == nil {
					m.markdown = chatMarkdownRenderer(width)
				}
				if m.markdown != nil {
					output, err := m.markdown.Render(body)
					if err == nil {
						rendered = ansi.Hardwrap(cleanRenderedMarkdown(output), width, true)
					}
				}
			}
		}
		if strings.TrimSpace(ansi.Strip(rendered)) == "" {
			rendered = ansi.Hardwrap(ansi.Wrap(strings.Trim(body, "\n"), width, ""), width, true)
		}
		if message && !m.rawMarkdown {
			messageCache[body] = rendered
		}
		blocks = append(blocks, style.Render(chatLineText(byline, width))+"\n"+rendered)
	}
	if len(blocks) == 0 {
		blocks = append(blocks, chatDim.Render("No messages yet."))
	}
	m.messageCache = messageCache
	m.transcript.SetContent(strings.Join(blocks, "\n\n"))
	if atBottom {
		m.transcript.GotoBottom()
	} else {
		m.transcript.SetYOffset(oldOffset)
	}
}

func agentStatus(bot api.Agent) string {
	switch {
	case bot.Awaiting():
		return "Needs input"
	case bot.Busy() || bot.IsComposingMessage:
		return "Working"
	default:
		return "Ready"
	}
}

func (m *chatModel) sidebar(width int, divider bool) string {
	contentWidth := width
	frame := lipgloss.NewStyle().Height(m.height - 1)
	if divider {
		contentWidth--
		frame = frame.BorderRight(true).BorderStyle(lipgloss.NormalBorder()).BorderForeground(chatLine)
	}
	title := "Grok Bots"
	if m.simple {
		title = "Conversations"
	}
	if m.demo {
		title += "  ·  Demo"
	}
	lines := []string{" " + chatTitle.Render(title), ""}
	maxRows := m.height - 4
	selected := m.selectedIndex()
	selectedRow := 0
	for i, row := range m.sidebarRows {
		if row.heading == "" && row.botIndex == selected {
			selectedRow = i
			break
		}
	}
	start := max(0, selectedRow-maxRows+1)
	for _, row := range m.sidebarRows[start:min(len(m.sidebarRows), start+maxRows)] {
		if row.heading != "" {
			lines = append(lines, " "+chatDim.Bold(true).Render(chatLineText(row.heading, contentWidth-2)))
			continue
		}
		bot := m.bots[row.botIndex]
		cursor, marker := " ", " "
		style := lipgloss.NewStyle()
		if bot.ID == m.selected {
			cursor = "▸"
			style = chatTitle
			if m.composing {
				cursor = "·"
			}
		}
		if bot.HasUnread || bot.UnreadCount > 0 {
			marker = "•"
		}
		label := bot.Name
		if bot.IsGroup {
			label += "  ·  Group chat"
		}
		if state := agentStatus(bot); state != "Ready" {
			label += "  ·  " + state
		}
		lines = append(lines, " "+style.Render(cursor)+chatTitle.Render(marker)+" "+style.Render(chatLineText(label, contentWidth-4)))
	}
	if len(m.bots) == 0 {
		message := "No bots found"
		switch {
		case m.needsLogin():
			message = "Sign in with gb login"
		case m.rosterErr != nil && !m.rosterLoaded:
			message = "Retrying…"
		case m.rosterErr != nil:
			message = "Could not load bots"
		case m.rosterLoading:
			message = "Loading bots…"
			if m.ticks > 0 {
				message = fmt.Sprintf("Loading bots… %ds", m.ticks*3)
			}
		}
		lines = append(lines, " "+chatDim.Render(message))
	}
	return frame.Width(contentWidth).Render(strings.Join(lines, "\n"))
}

func (m *chatModel) status() (string, lipgloss.Style) {
	switch {
	case m.draftErrors[m.selected] != nil:
		return m.draftErrors[m.selected].Error(), chatAlert
	case m.sendErrors[m.selected] != nil:
		return m.sendErrors[m.selected].Error(), chatAlert
	case m.sending[m.selected]:
		return "Sending…", chatDim
	case m.notice != "":
		return m.notice, chatDim
	case m.historyErr != nil:
		return m.historyErr.Error(), chatAlert
	case m.rosterErr != nil:
		return m.rosterErr.Error(), chatAlert
	case m.historyLoading && len(m.entries) == 0:
		return "Loading conversation…", chatDim
	case m.sidebarErr != nil:
		return "Could not refresh sidebar sections · Ctrl+R retry", chatAlert
	default:
		if n := len(m.pendingReviews()); n > 0 {
			return fmt.Sprintf("Ctrl+G Review (%d)", n), chatTitle
		}
		if index := m.selectedIndex(); index >= 0 && m.bots[index].Awaiting() {
			return "Waiting for your input · gb pending", chatAlert
		}
		if !m.transcript.AtBottom() {
			return "Ctrl+End to jump to latest", chatDim
		}
		return "", chatDim
	}
}

func (m *chatModel) conversation() string {
	width := m.chatWidth()
	botTitle := "Conversation"
	if idx := m.selectedIndex(); idx >= 0 {
		bot := m.bots[idx]
		state := " · " + agentStatus(bot)
		if m.thinking() {
			state = " · " + m.activityLabel()
		}
		if bot.IsGroup {
			state = " · Group chat" + state
		}
		botTitle = chatLineText(bot.Name, width-4-ansi.StringWidth(state)) + state
	}

	header := " " + chatTitle.Render(chatLineText(botTitle, width-2))
	border := chatLine
	if m.composing {
		border = chatAccent
	}
	composer := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(border).
		Padding(0, 1).Width(width - 2).Render(m.composer.View())
	status, style := m.status()
	if !m.sending[m.selected] {
		var files []string
		for _, r := range m.drafts[m.selected].Refs {
			if r.Kind == "file" && r.valid(m.composer.Value()) {
				files = append(files, r.Label)
			}
		}
		if len(files) > 0 && m.sendErrors[m.selected] == nil && m.draftErrors[m.selected] == nil {
			status = "Attach on send · " + strings.Join(files, ", ")
			style = chatTitle
		}
	}
	if lines := m.composer.LineCount(); lines > 1 {
		if status != "" {
			status += " · "
		}
		status += fmt.Sprintf("%d lines", lines)
	}
	return lipgloss.NewStyle().Width(width).Render(
		header + "\n\n" + lipgloss.NewStyle().Padding(0, 2).Render(m.transcript.View()) +
			"\n" + m.suggestionView() + composer + "\n " + style.Render(chatLineText(status, width-2)))
}

func (m *chatModel) View() string {
	if m.width == 0 {
		return ""
	}
	if !m.fits() {
		return "Enlarge the terminal to open chat.\nCtrl+C quit"
	}
	if m.cardPanel != nil {
		return m.viewCard()
	}
	if m.finder != nil {
		return m.viewFinder()
	}
	sidebar := m.showSidebar()
	var main string
	switch {
	case sidebar:
		main = lipgloss.JoinHorizontal(lipgloss.Top, m.sidebar(m.sidebarWidth(), true), m.conversation())
	case m.composing:
		main = m.conversation()
	default:
		main = m.sidebar(m.width, false)
	}
	help := "Ctrl+F Find · ↑↓ Browse · Enter Chat · Ctrl+S Layout · Ctrl+C Quit"
	if m.composing {
		help = "@ Mention · / Commands · Enter Send · Ctrl+J New line · Esc Back · Ctrl+F Find"
	}
	if m.suggestions.active && m.composing {
		help = "↑↓ Move · Tab/Enter Select · Esc Dismiss"
	} else if m.offline() {
		help = "Offline · drafts only · Ctrl+R retry · " + m.rosterErr.Error()
	} else if !sidebar && !m.composing && m.rosterErr != nil {
		help = m.rosterErr.Error()
	}
	return main + "\n " + chatDim.Render(chatLineText(help, m.width-2))
}
