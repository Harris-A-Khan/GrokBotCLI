package cli

import (
	"context"
	"reflect"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gb/internal/api"
)

func TestChatMarkdownRendersWithinTranscript(t *testing.T) {
	model := newChatModel(context.Background(), newChatDemo())
	model.entries = []api.Entry{{ID: "test", Kind: "message", Role: "assistant",
		Content: "# Release notes\n\n**Ready** and `make test`.\n\n> Check the [build](https://example.com/build).\n\n" +
			"| Platform | Status |\n| --- | --- |\n| macOS | Ready |\n\n- [x] Build\n\n" +
			"```text\n" + strings.Repeat("x", 90) + "\n```",
	}}
	for _, width := range []int{100, 38} {
		model.resize(width, 42)
		model.renderHistory()
		plain := ansi.Strip(model.transcript.View())
		for _, fragment := range []string{"Release notes", "Ready", "make test", "https://example.com/build", "Platform", "macOS", "[✓]"} {
			if !strings.Contains(plain, fragment) {
				t.Errorf("width %d: missing %q in rendered transcript", width, fragment)
			}
		}
		for _, marker := range []string{"# Release", "**Ready**", "| ---", "```"} {
			if strings.Contains(plain, marker) {
				t.Errorf("width %d: found raw Markdown marker %q", width, marker)
			}
		}
		if strings.Count(plain, "x") != 91 { // 90 code characters and one in example.com
			t.Errorf("width %d: long code line was clipped", width)
		}
	}
}

func TestRenderedMarkdownKeepsOnlyDisplaySequences(t *testing.T) {
	input := "a\x1b[31mb\x1b[0m\n\x1b]0;title\x07c\x1b[2Jd"
	if got, want := cleanRenderedMarkdown(input), "a\x1b[31mb\x1b[0m\ncd"; got != want {
		t.Errorf("clean markdown = %q, want %q", got, want)
	}
}

func TestChatSidebarUsesSyncedOrder(t *testing.T) {
	model := newChatModel(context.Background(), newChatDemo())
	model.bots = []api.Agent{
		{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta", IsGroup: true},
		{ID: "h", Name: "Hidden", IsHiddenFromSidebar: true},
		{ID: "p", Name: "Pinned bot"}, {ID: "z", Name: "Zulu"},
	}
	model.selected = "b"
	model.layout = api.Sidebar{
		Pinned: []string{"p"},
		Sections: []api.SidebarSection{
			{Name: "Tether", AgentIDs: []string{"z", "p", "b", "missing"}},
			{Name: "Yoink Labs", AgentIDs: []string{"b", "h"}},
		},
	}
	model.orderRoster()
	var rows []string
	for _, row := range model.sidebarRows {
		if row.heading != "" {
			rows = append(rows, row.heading)
		} else {
			rows = append(rows, model.bots[row.botIndex].ID)
		}
	}
	want := []string{"Pinned", "p", "Tether", "z", "b", "Yoink Labs", "Other bots", "a", "Hidden", "h"}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
	if model.selectedIndex() != 2 {
		t.Errorf("selection changed: %d", model.selectedIndex())
	}
}

func TestChatStartupRetry(t *testing.T) {
	m := newChatModel(context.Background(), newChatDemo())
	m.resize(100, 24)
	m.Init()
	m.renderHistory()
	m.Update(chatTick{})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Loading bots… 3s") || strings.Contains(view, "No messages yet") {
		t.Fatalf("unexpected startup screen: %s", view)
	}
	m.Update(chatRoster{err: context.DeadlineExceeded})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Retrying") || !strings.Contains(view, "Ctrl+R") {
		t.Fatalf("missing retry hint: %s", view)
	}
	m.Update(chatTick{})
	if !m.rosterLoading {
		t.Fatal("did not retry initial connection")
	}
	m.Update(chatRoster{bots: []api.Agent{{ID: "bot", Name: "Bot"}}})
	m.Update(chatTick{})
	if m.rosterLoading || m.selected != "bot" {
		t.Fatal("did not return to normal polling after recovery")
	}
}

func TestChatLongScriptPaste(t *testing.T) {
	m := newChatModel(context.Background(), newChatDemo())
	m.resize(100, 24)
	m.acceptRoster(chatRoster{bots: []api.Agent{{ID: "atlas"}, {ID: "orbit"}}})
	m.focusComposer(true)
	script := strings.Repeat("echo 'hello world'\n", 999) + "echo finished"
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune(script)})
	if m.composer.Value() != script {
		t.Fatalf("paste retained %d of 1000 lines", m.composer.LineCount())
	}
	if !strings.Contains(ansi.Strip(m.View()), "1000 lines") {
		t.Fatal("missing draft line count")
	}
	m.selectBot("orbit")
	m.selectBot("atlas")
	m.send()
	if m.attempts["atlas"].prompt != script {
		t.Fatal("script changed during draft restoration or send preparation")
	}
}

func TestChatFinderPreservesDraft(t *testing.T) {
	for _, simple := range []bool{true, false} {
		m := newChatModel(context.Background(), newChatDemo())
		m.simple = simple
		m.resize(80, 24)
		m.acceptRoster(chatRoster{bots: []api.Agent{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "g", Name: "Beta Group", IsGroup: true}}})
		key := func(k tea.KeyType) { m.Update(tea.KeyMsg{Type: k}) }
		typeText := func(s string) { m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }
		key(tea.KeyCtrlF)
		typeText("missing")
		key(tea.KeyEnter)
		if m.finder == nil || !strings.Contains(m.View(), "No matching") {
			t.Fatal("opened an empty search")
		}
		key(tea.KeyEsc)
		if m.composing {
			t.Fatal("cancel changed focus")
		}
		key(tea.KeyEnter)
		draft := "one\ntwo\nthree\nfour"
		typeText(draft)
		if m.composer.Height() != 4 {
			t.Fatal("composer did not expand")
		}
		key(tea.KeyCtrlF)
		typeText("BeT")
		key(tea.KeyDown)
		key(tea.KeyEnter)
		if m.selected != "g" || !m.composing || m.composer.Value() != "" || !strings.Contains(m.View(), "Beta Group") {
			t.Fatal("failed to switch to group")
		}
		key(tea.KeyCtrlF)
		typeText("alpha")
		key(tea.KeyEnter)
		if m.selected != "a" || m.composer.Value() != draft {
			t.Fatal("lost draft")
		}
	}
}

func TestChatReviewSelections(t *testing.T) {
	demo := newChatDemo()
	m := newChatModel(context.Background(), demo)
	m.resize(80, 24)
	m.selected = "atlas"
	m.entries = demo.threads["atlas"]
	m.entries[4].Message.Widget.MultiSelect = true
	m.openCards()
	m.cardAction("s")
	if !strings.Contains(m.viewCard(), "Send to review@example.com?") {
		t.Fatal("missing recipient")
	}
	m.cardAction("esc")
	m.cardAction("right")
	m.cardAction("2")
	m.cardAction("left")
	m.cardAction("right")
	if cmd := m.cardAction("enter"); cmd != nil || !strings.Contains(m.viewCard(), "Submit “Linux”?") || !reflect.DeepEqual(m.cardPanel.confirm.Values, []string{"2"}) {
		t.Fatal("answer did not survive navigation or skipped review")
	}
	m.cardAction("esc")
	if m.cardPanel.confirm.Action != "" || !m.cardPanel.picks[1] {
		t.Fatal("cancel lost selection")
	}
}
