package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"

	"gb/internal/api"
	"gb/internal/auth"
	"gb/internal/config"
)

type chatClient interface {
	Connect(context.Context) error
	Agents(context.Context, bool) ([]api.Agent, error)
	Sidebar(context.Context) (api.Sidebar, error)
	Tail(context.Context, string, int, float64) (*api.Page, error)
	Send(context.Context, *api.Agent, string, api.SendOpts) (*api.SendResult, error)
	SubmitReview(context.Context, string, api.CardReview, api.CardResponse) error
}

func cmdTUI(ctx context.Context, e *env) error {
	if e.json || len(e.a.pos) > 1 {
		return usage("gb tui [bot] [--simple] [--demo] [--account NAME]")
	}
	var profile *config.Profile
	var client chatClient
	if e.a.bool("demo") {
		client = newChatDemo()
	} else {
		x, err := e.API()
		if err != nil {
			return err
		}
		client = x
		profile = x.P
	}
	model := newChatModel(ctx, client)
	model.profile = profile
	model.demo = e.a.bool("demo")
	model.simple = e.a.bool("simple")
	if len(e.a.pos) == 1 {
		model.initial = e.a.pos[0]
	}
	_, err := tea.NewProgram(model, tea.WithContext(ctx), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run()
	if errors.Is(err, tea.ErrProgramKilled) && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

const chatHistoryLimit = 100

type chatTick time.Time

type chatRoster struct {
	bots []api.Agent
	err  error
}

type chatSidebar struct {
	layout api.Sidebar
	err    error
}

type chatHistory struct {
	botID      string
	generation int
	entries    []api.Entry
	err        error
}

type chatSent struct {
	botID    string
	echoID   string
	rejected bool
	err      error
}

type chatAttempt struct {
	draft  string
	prompt string
	nonce  string
}

type chatModel struct {
	ctx     context.Context
	client  chatClient
	demo    bool
	simple  bool
	initial string

	bots              []api.Agent
	layout            api.Sidebar
	sidebarRows       []chatSidebarRow
	sidebarLoading    bool
	sidebarErr        error
	selected          string
	composing         bool
	rosterLoading     bool
	rosterLoaded      bool
	historyLoading    bool
	historyGeneration int
	ticks             int
	rosterErr         error
	historyErr        error
	entries           []api.Entry
	profile           *config.Profile
	draftErrors       map[string]error
	drafts            map[string]chatDraft
	suggestions       chatSuggestions
	rawMarkdown       bool
	notice            string
	spin              int
	animating         bool
	sending           map[string]bool
	outbox            map[string][]api.Entry
	sendErrors        map[string]error
	attempts          map[string]chatAttempt
	cardActions       map[string]string
	cardPanel         *chatCardPanel
	finder            *chatFinder

	width, height int
	composer      textarea.Model
	transcript    viewport.Model
	markdown      *glamour.TermRenderer
	messageCache  map[string]string
}

func newChatModel(ctx context.Context, client chatClient) *chatModel {
	composer := textarea.New()
	composer.SetPromptFunc(2, func(line int) string {
		if line == 0 {
			return "› "
		}
		return "  "
	})
	composer.Placeholder = "Write a message"
	composer.ShowLineNumbers = false
	composer.CharLimit = 0
	composer.MaxHeight = 0 // Disable the 99-line input cap. SetHeight controls visible rows.
	composer.FocusedStyle.CursorLine = composer.FocusedStyle.Base
	return &chatModel{
		ctx: ctx, client: client, composer: composer, transcript: viewport.New(1, 1),
		draftErrors: map[string]error{}, drafts: map[string]chatDraft{}, sending: map[string]bool{}, sendErrors: map[string]error{},
		outbox: map[string][]api.Entry{}, attempts: map[string]chatAttempt{}, cardActions: map[string]string{},
	}
}

func (m *chatModel) Init() tea.Cmd {
	return tea.Batch(m.loadRoster(), m.loadSidebar(), nextChatTick())
}

func nextChatTick() tea.Cmd {
	return tea.Tick(3*time.Second, func(t time.Time) tea.Msg { return chatTick(t) })
}

func (m *chatModel) needsLogin() bool {
	return errors.Is(m.rosterErr, auth.ErrNotLoggedIn) || errors.Is(m.rosterErr, auth.ErrSignedOut)
}

func (m *chatModel) loadRoster() tea.Cmd {
	if m.rosterLoading {
		return nil
	}
	m.rosterLoading = true
	connect := !m.rosterLoaded
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		if connect {
			if err := m.client.Connect(ctx); err != nil {
				return chatRoster{err: err}
			}
		}
		bots, err := m.client.Agents(ctx, true)
		return chatRoster{bots, err}
	}
}

func (m *chatModel) loadSidebar() tea.Cmd {
	if m.sidebarLoading {
		return nil
	}
	m.sidebarLoading = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		sidebar, err := m.client.Sidebar(ctx)
		return chatSidebar{sidebar, err}
	}
}

func (m *chatModel) loadHistory() tea.Cmd {
	if m.selected == "" || m.historyLoading || m.offline() {
		return nil
	}
	m.historyLoading = true
	id, generation := m.selected, m.historyGeneration
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
		defer cancel()
		page, err := m.client.Tail(ctx, id, chatHistoryLimit, 0)
		msg := chatHistory{botID: id, generation: generation, err: err}
		if page != nil {
			msg.entries = page.Entries
		}
		return msg
	}
}

func (m *chatModel) selectBot(id string) tea.Cmd {
	if m.selected == id {
		return nil
	}
	if m.selected != "" {
		m.autosaveDraft()
	}
	m.suggestions.active = false
	m.notice = ""
	m.selected = id
	m.restoreDraft(id)
	if m.sending[id] {
		m.composer.Reset()
	} else {
		m.composer.SetValue(m.drafts[id].Text)
	}
	m.entries, m.historyErr, m.historyLoading = nil, nil, false
	m.historyGeneration++
	m.transcript.SetContent("")
	m.transcript.GotoTop()
	cmd := m.loadHistory()
	m.renderHistory()
	m.transcript.GotoBottom()
	return cmd
}

func (m *chatModel) selectedIndex() int {
	for i := range m.bots {
		if m.bots[i].ID == m.selected {
			return i
		}
	}
	return -1
}

func (m *chatModel) offline() bool {
	return !m.rosterLoaded && len(m.bots) > 0 && m.rosterErr != nil
}

func (m *chatModel) acceptRoster(msg chatRoster) tea.Cmd {
	m.rosterLoading, m.rosterErr = false, msg.err
	if msg.err != nil {
		// A cached roster only enables draft editing. Keep retrying Connect.
		if m.profile == nil || m.needsLogin() || m.rosterLoaded || len(m.bots) > 0 {
			return nil
		}
		var cached struct {
			Agents []api.Agent `json:"agents"`
		}
		if m.profile.ReadJSON(config.AgentsCache, &cached) != nil || len(cached.Agents) == 0 {
			return nil
		}
		msg.bots = cached.Agents
	}
	firstLive := !m.rosterLoaded && msg.err == nil
	m.rosterLoaded = msg.err == nil
	m.bots = append(m.bots[:0], msg.bots...)
	m.orderRoster()
	if m.selectedIndex() >= 0 {
		if firstLive {
			return m.loadHistory()
		}
		return nil
	}
	if len(m.bots) == 0 {
		m.composing = false
		m.composer.Blur()
		return m.selectBot("")
	}
	if m.initial != "" {
		target := m.initial
		m.initial = ""
		var matches []string
		for _, bot := range m.bots {
			if strings.EqualFold(target, bot.ID) {
				return tea.Batch(m.selectBot(bot.ID), m.focusComposer(true))
			}
			if strings.EqualFold(target, bot.Name) {
				matches = append(matches, bot.ID)
			}
		}
		switch len(matches) {
		case 0:
			m.rosterErr = fmt.Errorf("No conversation named %q", target)
		case 1:
			return tea.Batch(m.selectBot(matches[0]), m.focusComposer(true))
		default:
			m.rosterErr = fmt.Errorf("Multiple conversations named %q; open one from the list", target)
		}
	}
	return m.selectBot(m.bots[0].ID)
}

type chatSidebarRow struct {
	heading  string
	botIndex int
}

func (m *chatModel) orderRoster() {
	sorted := append([]api.Agent(nil), m.bots...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return strings.ToLower(sorted[i].Name) < strings.ToLower(sorted[j].Name)
	})
	byID := make(map[string]api.Agent, len(sorted))
	var visible, hidden []string
	for _, bot := range sorted {
		byID[bot.ID] = bot
		if bot.IsHiddenFromSidebar {
			hidden = append(hidden, bot.ID)
		} else {
			visible = append(visible, bot.ID)
		}
	}

	m.bots, m.sidebarRows = m.bots[:0], m.sidebarRows[:0]
	addSection := func(name string, ids []string, showHidden, showEmpty bool) {
		if name != "" {
			m.sidebarRows = append(m.sidebarRows, chatSidebarRow{heading: name})
		}
		start := len(m.bots)
		for _, id := range ids {
			bot, exists := byID[id]
			if !exists || bot.IsHiddenFromSidebar != showHidden {
				continue
			}
			delete(byID, id)
			m.sidebarRows = append(m.sidebarRows, chatSidebarRow{botIndex: len(m.bots)})
			m.bots = append(m.bots, bot)
		}
		if len(m.bots) == start && name != "" && !showEmpty {
			m.sidebarRows = m.sidebarRows[:len(m.sidebarRows)-1]
		}
	}

	addSection("Pinned", m.layout.Pinned, false, false)
	for _, section := range m.layout.Sections {
		addSection(section.Name, section.AgentIDs, false, true)
	}
	name := ""
	if len(m.sidebarRows) > 0 {
		name = "Other bots"
	}
	addSection(name, visible, false, false)
	addSection("Hidden", hidden, true, false)
}

func (m *chatModel) focusComposer(focus bool) tea.Cmd {
	m.composing = focus && m.selected != ""
	if m.composing {
		return m.composer.Focus()
	}
	m.composer.Blur()
	return nil
}

func (m *chatModel) send() tea.Cmd {
	index := m.selectedIndex()
	prompt := strings.TrimSpace(m.composer.Value())
	if m.offline() || index < 0 || prompt == "" || m.sending[m.selected] {
		return nil
	}
	bot := m.bots[index]
	attempt := m.attempts[bot.ID]
	if attempt.prompt != prompt {
		attempt = chatAttempt{prompt: prompt, nonce: auth.UUID()}
	}
	attempt.draft = m.composer.Value()
	m.attempts[bot.ID] = attempt
	m.outbox[bot.ID] = append(m.outbox[bot.ID], api.Entry{
		Kind: "message", Role: "user", Content: prompt, ClientNonce: attempt.nonce,
		TimestampMs: float64(time.Now().UnixMilli()),
	})
	draft := m.drafts[bot.ID]
	draft.Text, draft.Nonce = attempt.draft, attempt.nonce
	m.persistDraft(bot.ID, draft)
	m.composer.Reset()
	m.renderHistory()
	m.transcript.GotoBottom()
	m.sending[bot.ID] = true
	delete(m.sendErrors, bot.ID)
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 2*time.Minute)
		defer cancel()
		opts, err := draft.sendOptions(ctx, m.client, bot.ID, m.demo)
		if err != nil {
			return chatSent{botID: bot.ID, err: err, rejected: true}
		}
		result, err := m.client.Send(ctx, &bot, prompt, opts)
		sent := chatSent{botID: bot.ID, err: checkDelivery(result, err, false)}
		if result != nil {
			sent.rejected = result.Delivery == "rejected"
			sent.echoID = result.EchoEntryID
		}
		return sent
	}
}

// Keep local messages across stale polls until history contains their echoes.
func (m *chatModel) reconcileOutbox() {
	pending := m.outbox[m.selected]
	if len(pending) == 0 {
		return
	}
	for _, entry := range m.entries {
		if entry.Kind != "message" || entry.Role != "user" {
			continue
		}
		for i, local := range pending {
			// Some history providers omit the nonce. Only match fresh user messages.
			if entry.ClientNonce == local.ClientNonce || entry.ID == local.ClientNonce ||
				(local.ID != "" && entry.ID == local.ID) ||
				(entry.ClientNonce == "" && local.ID == "" && entry.TimestampMs >= local.TimestampMs && entry.Content == local.Content) {
				pending = slices.Delete(pending, i, i+1)
				break
			}
		}
	}
	m.outbox[m.selected] = pending
}

func (m *chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.updateChat(msg)
	if frame := m.activityFrame(); frame != nil {
		return model, tea.Batch(cmd, frame)
	}
	return model, cmd
}

func (m *chatModel) updateChat(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer m.fitComposer()
	switch msg := msg.(type) {
	case chatFrame:
		m.animating = false
		m.spin++
		return m, nil
	case chatChoicesLoaded:
		s := &m.suggestions
		if msg.generation == s.generation {
			s.loading--
			if msg.apps {
				s.apps = msg.choices
				s.problem = msg.problem
			} else {
				s.files = msg.choices
			}
			m.filterChoices()
		}
		return m, nil
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		m.renderHistory()
		m.renderCard()
		return m, nil
	case chatTick:
		m.ticks++
		var roster tea.Cmd
		if m.ticks%4 == 0 {
			roster = tea.Batch(m.loadRoster(), m.loadSidebar())
		} else if m.thinking() || !m.rosterLoaded && m.ticks < 4 && !m.needsLogin() {
			roster = m.loadRoster()
		}
		return m, tea.Batch(nextChatTick(), m.loadHistory(), roster)
	case chatRoster:
		cmd := m.acceptRoster(msg)
		m.renderHistory()
		return m, cmd
	case chatSidebar:
		m.sidebarLoading, m.sidebarErr = false, msg.err
		if msg.err == nil {
			m.layout = msg.layout
			m.orderRoster()
		}
		return m, nil
	case chatHistory:
		if msg.botID != m.selected || msg.generation != m.historyGeneration {
			return m, nil
		}
		m.historyLoading, m.historyErr = false, msg.err
		if msg.err == nil {
			m.entries = msg.entries
			m.confirmRecoveredDraft(msg.entries)
			m.reconcileOutbox()
			m.renderHistory()
		}
		return m, nil
	case chatSent:
		delete(m.sending, msg.botID)
		attempt := m.attempts[msg.botID]
		if msg.err == nil || msg.rejected {
			delete(m.attempts, msg.botID)
		}
		pending := m.outbox[msg.botID]
		for i := range pending {
			if pending[i].ClientNonce == attempt.nonce {
				if msg.err != nil {
					m.outbox[msg.botID] = slices.Delete(pending, i, i+1)
				} else {
					pending[i].ID = msg.echoID
				}
				break
			}
		}
		if msg.err != nil {
			m.sendErrors[msg.botID] = msg.err
			if msg.rejected {
				d := m.drafts[msg.botID]
				d.Nonce = ""
				m.persistDraft(msg.botID, d)
			}
			if msg.botID == m.selected {
				m.composer.SetValue(attempt.draft)
			}
		} else {
			m.persistDraft(msg.botID, chatDraft{})
		}
		if msg.botID == m.selected {
			m.reconcileOutbox()
			m.renderHistory()
			return m, tea.Batch(m.loadHistory(), m.loadRoster())
		}
		return m, nil
	case chatCardResult:
		return m, m.updateCard(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	case tea.MouseMsg:
		if m.finder != nil {
			return m, nil
		}
		if m.cardPanel != nil {
			var cmd tea.Cmd
			m.cardPanel.viewport, cmd = m.cardPanel.viewport.Update(msg)
			return m, cmd
		}
		if !m.showSidebar() && !m.composing {
			return m, nil
		}
		if m.showSidebar() && msg.X < m.sidebarWidth() {
			return m, nil
		}
		var cmd tea.Cmd
		m.transcript, cmd = m.transcript.Update(msg)
		return m, cmd
	}

	if m.finder != nil {
		var cmd tea.Cmd
		m.finder.input, cmd = m.finder.input.Update(msg)
		return m, cmd
	}
	if m.composing {
		var cmd tea.Cmd
		m.composer, cmd = m.composer.Update(msg)
		if m.suggestions.active && m.composer.Value() != m.drafts[m.selected].Text {
			m.suggestions.active = false
		}
		m.autosaveDraft()
		return m, cmd
	}
	return m, nil
}

func (m *chatModel) key(key tea.KeyMsg) tea.Cmd {
	if key.String() == "ctrl+c" {
		return tea.Quit
	}
	if !m.fits() {
		return nil
	}
	if m.cardPanel != nil {
		return m.cardAction(key.String())
	}
	if m.finder != nil {
		return m.findKey(key)
	}
	m.notice = ""
	if m.composing && m.suggestions.active {
		s := &m.suggestions
		switch key.String() {
		case "esc":
			s.active = false
			return nil
		case "down", "ctrl+n":
			s.index = min(max(0, len(s.rows)-1), s.index+1)
			return nil
		case "up", "ctrl+p":
			s.index = max(0, s.index-1)
			return nil
		case "enter", "tab":
			return m.choose()
		default:
			s.active = false
		}
	}
	switch key.String() {
	case "ctrl+f":
		m.suggestions.active = false
		return m.openFinder()
	case "ctrl+g":
		m.openCards()
		return nil
	case "tab", "shift+tab":
		return m.focusComposer(!m.composing)
	case "esc":
		return m.focusComposer(false)
	case "ctrl+r":
		return m.refreshChat()
	case "ctrl+s":
		followLatest := m.transcript.AtBottom()
		m.simple = !m.simple
		m.resize(m.width, m.height)
		m.renderHistory()
		if followLatest {
			m.transcript.GotoBottom()
		}
		return nil
	case "pgup":
		m.transcript.ViewUp()
		return nil
	case "pgdown":
		m.transcript.ViewDown()
		return nil
	case "ctrl+end":
		m.transcript.GotoBottom()
		return nil
	}

	if !m.composing {
		index := m.selectedIndex()
		switch key.String() {
		case "up", "k":
			if index > 0 {
				return m.selectBot(m.bots[index-1].ID)
			}
		case "down", "j":
			if index >= 0 && index+1 < len(m.bots) {
				return m.selectBot(m.bots[index+1].ID)
			}
		case "enter", "right":
			return m.focusComposer(true)
		case "q":
			return tea.Quit
		}
		return nil
	}
	if m.sending[m.selected] {
		return nil
	}
	switch key.String() {
	case "enter":
		return m.send()
	case "ctrl+j", "alt+enter":
		m.composer.InsertRune('\n')
		m.autosaveDraft()
		return nil
	}

	var cmd tea.Cmd
	m.composer, cmd = m.composer.Update(key)
	m.autosaveDraft()
	if !key.Paste && (key.Type == tea.KeyRunes || key.Type == tea.KeyBackspace || key.Type == tea.KeyDelete) {
		return tea.Batch(cmd, m.updateSuggestions())
	}
	return cmd
}
