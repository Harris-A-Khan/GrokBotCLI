package cli

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type chatFrame time.Time

func (m *chatModel) thinking() bool {
	i := m.selectedIndex()
	if i < 0 || m.bots[i].Awaiting() || m.offline() {
		return false
	}
	b := m.bots[i]
	return b.Busy() || b.IsComposingMessage || len(m.entries) > 0 && m.entries[len(m.entries)-1].Pending()
}

func (m *chatModel) activityFrame() tea.Cmd {
	if m.animating || !m.thinking() {
		return nil
	}
	m.animating = true
	return tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return chatFrame(t) })
}

func (m *chatModel) activityLabel() string {
	frames := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")
	return string(frames[m.spin%len(frames)]) + " Thinking"
}
