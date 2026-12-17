package cli

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

type chatFinder struct {
	input textinput.Model
	id    string
}

func (m *chatModel) openFinder() tea.Cmd {
	input := textinput.New()
	input.Prompt = "Find › "
	input.Placeholder = "Bot or group name"
	input.Width = m.width - 10
	m.finder = &chatFinder{input: input, id: m.selected}
	return m.finder.input.Focus()
}

// Keep the highlighted conversation stable when the sidebar refreshes.
func (m *chatModel) matches() ([]int, int) {
	f := m.finder
	query := strings.ToLower(strings.TrimSpace(f.input.Value()))
	var rows []int
	current := 0
	for i, bot := range m.bots {
		if strings.Contains(strings.ToLower(bot.Name), query) {
			if bot.ID == f.id {
				current = len(rows)
			}
			rows = append(rows, i)
		}
	}
	return rows, current
}

func (m *chatModel) findKey(key tea.KeyMsg) tea.Cmd {
	f := m.finder
	rows, pos := m.matches()
	switch key.String() {
	case "esc", "ctrl+f":
		m.finder = nil
		return nil
	case "up":
		pos = max(0, pos-1)
	case "down":
		pos = min(len(rows)-1, pos+1)
	case "enter":
		if len(rows) == 0 {
			return nil
		}
		m.finder = nil
		cmd := m.selectBot(m.bots[rows[pos]].ID)
		m.renderHistory()
		return tea.Batch(cmd, m.focusComposer(true))
	default:
		before := f.input.Value()
		var cmd tea.Cmd
		f.input, cmd = f.input.Update(key)
		if before != f.input.Value() {
			f.id = ""
			if matches, _ := m.matches(); len(matches) > 0 {
				f.id = m.bots[matches[0]].ID
			}
		}
		return cmd
	}
	if len(rows) > 0 {
		f.id = m.bots[rows[pos]].ID
	}
	return nil
}

func (m *chatModel) viewFinder() string {
	rows, pos := m.matches()
	height := m.height - 4
	start := max(0, pos-height+1)
	lines := []string{" " + m.finder.input.View(), fmt.Sprintf(" Results · %d", len(rows)), ""}
	if len(rows) == 0 {
		lines = append(lines, " No matching bots or groups")
	}
	for i, index := range rows[start:min(len(rows), start+height)] {
		bot := m.bots[index]
		label := bot.Name
		if bot.IsGroup {
			label += " · Group"
		}
		if bot.HasUnread || bot.UnreadCount > 0 {
			label += " · Unread"
		}
		label = chatLineText(label, m.width-4)
		if start+i == pos {
			label = chatTitle.Render(" › " + label)
		} else {
			label = "   " + label
		}
		lines = append(lines, label)
	}
	for len(lines) < m.height-1 {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n") + "\n " + chatDim.Render(chatLineText("↑↓ Pick · Enter Open · Esc Back", m.width-2))
}
