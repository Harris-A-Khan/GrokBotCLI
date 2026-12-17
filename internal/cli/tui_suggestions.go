package cli

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"

	"gb/internal/api"
)

type chatChoice struct {
	kind, id, label, detail string
}

var chatCommands = []chatChoice{
	{"command", "copy", "copy", "Copy last bot reply as Markdown"},
	{"command", "markdown", "markdown", "Toggle rendered / raw Markdown"},
	{"command", "find", "find", "Find a bot or group"},
	{"command", "refresh", "refresh", "Refresh chats and mentions"},
}

type chatSuggestions struct {
	active, slash, loaded bool
	start, index          int
	query, root           string
	files, apps, rows     []chatChoice
	loading               int
	problem               string
	generation            int
}

type chatChoicesLoaded struct {
	generation int
	apps       bool
	choices    []chatChoice
	problem    string
}

func localChoices(ctx context.Context, root string) []chatChoice {
	const limit = 30000
	var rows []chatChoice
	add := func(path string) {
		if !filepath.IsLocal(path) || strings.HasPrefix(path, ".") || strings.Contains(path, "/.") || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 || strings.TrimSpace(path) != path {
			return
		}
		rows = append(rows, chatChoice{"file", "", path, "Attach"})
	}
	// Git includes untracked files and honors per-directory ignore rules.
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--deduplicate", "--", ".")
	cmd.Dir = root
	if data, err := cmd.Output(); err == nil {
		for _, name := range strings.Split(string(data), "\x00") {
			if len(rows) >= limit {
				break
			}
			add(name)
		}
	} else {
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil || len(rows) >= limit {
				return fs.SkipAll
			}
			if err != nil || path == root {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case "node_modules", "vendor", "target", "dist", "build", "Library":
					return fs.SkipDir
				}
				if strings.HasPrefix(d.Name(), ".") {
					return fs.SkipDir
				}
			} else if d.Type().IsRegular() {
				if name, err := filepath.Rel(root, path); err == nil {
					add(name)
				}
			}
			return nil
		})
	}
	return rows
}

func (m *chatModel) loadChoices() tea.Cmd {
	s := &m.suggestions
	s.loaded = true
	s.loading = 2
	s.generation++
	root, _ := os.Getwd()
	s.root = root
	generation := s.generation
	return tea.Batch(func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		defer cancel()
		result := chatChoicesLoaded{generation: generation}
		if root != "" {
			result.choices = localChoices(ctx, root)
		}
		return result
	}, func() tea.Msg {
		result := chatChoicesLoaded{generation: generation, apps: true}
		var servers []mcpServer
		if x, ok := m.client.(*api.API); ok {
			ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
			defer cancel()
			var err error
			servers, err = displayServers(ctx, x)
			if err != nil {
				result.problem = "Connections unavailable · Ctrl+R retry"
				return result
			}
		} else if m.demo {
			servers = []mcpServer{{ID: "demo", Name: "GitHub", Status: "connected", AccountKey: "demo"}}
		}
		result.choices = connectionChoices(servers)
		return result
	})
}

func connectionChoices(servers []mcpServer) []chatChoice {
	var rows []chatChoice
	for _, a := range servers {
		if a.Status != "connected" || a.ID == "" {
			continue
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = a.ServerIdentifier
		}
		if name == "" {
			name = a.PluginID
		}
		if name == "" {
			continue
		}
		if a.AccountKey != "" && a.AccountKey != "default" {
			name += " (" + a.AccountKey + ")"
		}
		rows = append(rows, chatChoice{"mcp", "mcp:" + a.ID, name, "MCP"})
	}
	return rows
}

func (m *chatModel) filterChoices() {
	s := &m.suggestions
	if !s.active {
		return
	}
	previous := chatChoice{}
	if s.index > 0 && s.index < len(s.rows) {
		previous = s.rows[s.index]
	}
	s.rows = nil
	query := strings.ToLower(s.query)
	var buckets [5][]chatChoice
	add := func(c chatChoice) {
		label := strings.ToLower(c.label)
		score := 0
		switch {
		case query == "", label == query:
		case strings.HasPrefix(label, query):
			score = 1
		case strings.HasPrefix(filepath.Base(label), query):
			score = 2
		case strings.Contains(label, query):
			score = 3
		default:
			rest := label
			for _, r := range query {
				i := strings.IndexRune(rest, r)
				if i < 0 {
					return
				}
				rest = rest[i+utf8.RuneLen(r):]
			}
			score = 4
		}
		if len(buckets[score]) < 100 {
			buckets[score] = append(buckets[score], c)
		}
	}
	if s.slash {
		for _, c := range chatCommands {
			add(c)
		}
	} else {
		var bots []chatChoice
		for _, b := range m.bots {
			if b.ID == m.selected || b.Name == "" {
				continue
			}
			detail := "Bot"
			if b.IsGroup {
				detail = "Group"
			}
			bots = append(bots, chatChoice{"bot", b.ID, b.Name, detail})
		}
		for _, group := range [][]chatChoice{bots, s.apps, s.files} {
			for _, c := range group {
				add(c)
			}
		}
	}
	for _, bucket := range buckets {
		s.rows = append(s.rows, bucket...)
	}
	s.index = max(0, slices.Index(s.rows, previous))
}

func (m *chatModel) updateSuggestions() tea.Cmd {
	s := &m.suggestions
	text := m.composer.Value()
	line := m.composer.Line()
	lines := strings.Split(text, "\n")
	info := m.composer.LineInfo()
	col := info.StartColumn + info.ColumnOffset
	prefix := string([]rune(lines[line])[:col])
	pos := strings.LastIndexFunc(prefix, unicode.IsSpace)
	if pos >= 0 {
		_, size := utf8.DecodeRuneInString(prefix[pos:])
		pos += size
	} else {
		pos = 0
	}
	token := prefix[pos:]
	s.slash = strings.HasPrefix(text, "/") && text == token
	s.active = s.slash || strings.HasPrefix(token, "@")
	if !s.active {
		return nil
	}
	s.start = pos
	for _, l := range lines[:line] {
		s.start += len(l) + 1
	}
	for _, r := range m.drafts[m.selected].Refs {
		if s.start == r.Start && r.valid(text) {
			s.active = false
			return nil
		}
	}
	s.query = token[1:]
	s.rows = nil
	s.index = 0
	m.filterChoices()
	if !s.slash && !s.loaded {
		return m.loadChoices()
	}
	return nil
}

func (m *chatModel) choose() tea.Cmd {
	s := &m.suggestions
	if len(s.rows) == 0 {
		return nil
	}
	c := s.rows[s.index]
	s.active = false
	if s.slash {
		m.composer.Reset()
		m.autosaveDraft()
		switch c.id {
		case "find":
			return m.openFinder()
		case "refresh":
			return m.refreshChat()
		case "markdown":
			m.rawMarkdown = !m.rawMarkdown
			m.messageCache = nil
			m.renderHistory()
			m.notice = "Markdown rendered"
			if m.rawMarkdown {
				m.notice = "Raw Markdown"
			}
		case "copy":
			m.notice = "No bot reply to copy"
			for i := len(m.entries) - 1; i >= 0; i-- {
				e := m.entries[i]
				if !e.FromBot() || !(e.Kind == "message" || e.Kind == "send-message" && e.Message != nil && e.Message.Type == "text") || e.Body() == "" {
					continue
				}
				if err := clipboard.WriteAll(e.Body()); err != nil {
					m.notice = "Clipboard unavailable"
				} else {
					m.notice = "Copied bot reply"
				}
				break
			}
		}
		return nil
	}
	r := chatReference{Start: s.start, Kind: c.kind, ID: c.id, Label: strings.Join(strings.Fields(chatText(c.label)), " ")}
	if c.kind == "file" {
		r.Root = s.root
		r.Label = c.label
	}
	for range "@" + s.query {
		m.composer, _ = m.composer.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	m.composer.InsertString(r.token() + " ")
	m.autosaveDraft()
	d := m.drafts[m.selected]
	if r.valid(d.Text) {
		d.Refs = append(slices.DeleteFunc(d.Refs, func(old chatReference) bool { return old.Start == r.Start }), r)
		slices.SortFunc(d.Refs, func(a, b chatReference) int { return a.Start - b.Start })
		m.persistDraft(m.selected, d)
	}
	return nil
}

func (m *chatModel) refreshChat() tea.Cmd {
	m.suggestions = chatSuggestions{generation: m.suggestions.generation + 1}
	return tea.Batch(m.loadRoster(), m.loadSidebar(), m.loadHistory())
}

func (m *chatModel) suggestionHeight() int {
	if !m.suggestions.active || !m.composing {
		return 0
	}
	return min(6, max(1, len(m.suggestions.rows)), max(1, m.height-7-m.composer.Height()))
}
func (m *chatModel) suggestionView() string {
	h := m.suggestionHeight()
	if h == 0 {
		return ""
	}
	s := &m.suggestions
	width := m.chatWidth() - 4
	if len(s.rows) == 0 {
		msg := "No matches · Esc for literal text"
		if !s.slash && s.loading > 0 {
			msg = "Searching…"
		} else if !s.slash && s.problem != "" {
			msg = s.problem
		}
		return "  " + chatDim.Render(chatLineText(msg, width)) + "\n"
	}
	var out strings.Builder
	start := max(0, s.index-h+1)
	for i, c := range s.rows[start : start+h] {
		marker, style := "  ", chatDim
		if start+i == s.index {
			marker, style = "› ", chatTitle
		}
		line := fmt.Sprintf("%-7s %s", c.detail, c.label)
		if s.slash {
			line = fmt.Sprintf("/%-10s %s", c.label, c.detail)
		}
		out.WriteString("  " + style.Render(marker+chatLineText(line, width-2)) + "\n")
	}
	return out.String()
}
