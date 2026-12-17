package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gb/internal/api"
	"gb/internal/config"
)

func pickerChat(p *config.Profile) *chatModel {
	m := draftChat(p)
	for i := range m.bots {
		m.bots[i].Name = m.bots[i].ID
	}
	m.suggestions.loaded = true
	m.suggestions.apps = connectionChoices([]mcpServer{{ID: "12", Name: "Google Drive", AccountKey: "work", Status: "connected"}, {ID: "13", Name: "Ignored", Status: "disconnected"}})
	m.suggestions.files = []chatChoice{{"file", "", "notes here.md", "Attach"}}
	return m
}

func typeChat(m *chatModel, s string) {
	for _, r := range s {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestMentionDraft(t *testing.T) {
	p := &config.Profile{Dir: t.TempDir()}
	m := pickerChat(p)
	typeChat(m, "hi@example.com")
	if m.suggestions.active {
		t.Fatal("email triggered picker")
	}
	pasteDraft(m, " 🌙\n")
	typeChat(m, "@obt")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	typeChat(m, "@gdrive")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	want := "hi@example.com 🌙\n@orbit @Google Drive (work) "
	if m.composer.Value() != want || m.sending[m.selected] {
		t.Fatal(m.composer.Value())
	}
	m = pickerChat(p)
	d := m.drafts["atlas"]
	rich := d.richText()
	if d.Text != want || !json.Valid([]byte(rich)) || !strings.Contains(rich, `"type":"mention"`) || !strings.Contains(rich, `"id":"orbit"`) || !strings.Contains(rich, `"type":"workflowReference"`) || !strings.Contains(rich, `"id":"mcp:12"`) {
		t.Fatalf("%+v %s", d, rich)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if len(m.drafts["atlas"].Refs) != 1 {
		t.Fatal("editing a reference retained its ID")
	}
}

func TestPickerCancelPasteAndSize(t *testing.T) {
	m := pickerChat(nil)
	pasteDraft(m, "@notes here.md ")
	if m.suggestions.active || len(m.drafts["atlas"].Refs) != 0 {
		t.Fatal("paste should be literal")
	}
	typeChat(m, "@")
	for _, width := range []int{30, 80, 125} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		if lines := strings.Split(ansi.Strip(m.View()), "\n"); len(lines) != 12 {
			t.Fatalf("%d: %d lines\n%s", width, len(lines), m.View())
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.suggestions.active || !m.composing || !strings.HasSuffix(m.composer.Value(), "@") {
		t.Fatal("escape lost draft or focus")
	}
}

type fakeChatUpload struct {
	*chatDemo
	count int
	data  string
}

func (f *fakeChatUpload) UploadStream(_ context.Context, bot, name string, r io.Reader, size int64) (string, error) {
	f.count++
	data, err := io.ReadAll(r)
	f.data = string(data)
	return bot + "/" + name, err
}

func TestFileSelection(t *testing.T) {
	m := pickerChat(nil)
	root, _ := os.Getwd()
	m.suggestions.root = root
	m.suggestions.files[0].label = "tui_suggestions_test.go"
	typeChat(m, "@tsugtest")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.View(), "Attach on send") {
		t.Fatal(m.View())
	}
	f := &fakeChatUpload{chatDemo: newChatDemo()}
	d := m.drafts["atlas"]
	d.Refs = append(d.Refs, d.Refs...)
	opts, err := d.sendOptions(context.Background(), f, "atlas", false)
	if err != nil || f.count != 1 || !strings.HasPrefix(f.data, "package cli") || len(opts.AttachmentPaths) != 1 || opts.AttachmentPaths[0] != "atlas/tui_suggestions_test.go" {
		t.Fatal(opts, err)
	}
	d.Refs[0].Root = t.TempDir()
	if _, err := d.sendOptions(context.Background(), f, "atlas", false); err == nil {
		t.Fatal("cross-directory attachment")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	typeChat(m, "x")
	if len(m.drafts["atlas"].Refs) != 0 {
		t.Fatal("changed file still attached")
	}
}

func TestMarkdownCommandAndThinking(t *testing.T) {
	m := pickerChat(nil)
	m.entries = []api.Entry{{Kind: "message", Role: "assistant", Content: "**test**"}}
	typeChat(m, "/md")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.rawMarkdown || !strings.Contains(m.View(), "**test**") || m.sending["atlas"] {
		t.Fatal(m.View())
	}
	m.bots[m.selectedIndex()].IsRunning = true
	m.Update(chatFrame{})
	before := m.View()
	m.Update(chatFrame{})
	if !strings.Contains(before, "Thinking") || before == m.View() {
		t.Fatal("animation did not advance")
	}
	m.bots[m.selectedIndex()].IsRunning = false
	m.Update(chatFrame{})
	if m.animating || strings.Contains(m.View(), "Thinking") {
		t.Fatal("animation didn't stop")
	}
}

func TestDashboardConnections(t *testing.T) {
	var server dashboardMCP
	if err := json.Unmarshal([]byte(`{"id":42,"name":"Mail","enabled":true,"accounts":[{"accountKey":"work","userHasAccessToken":true},{"accountKey":"old"}]}`), &server); err != nil {
		t.Fatal(err)
	}
	c := connectionChoices(server.displayRows())
	if len(c) != 1 || c[0].id != "mcp:42" || c[0].label != "Mail (work)" {
		t.Fatal(c)
	}
	server.DisabledByTeamAdminPolicy = true
	if len(server.displayRows()) != 0 {
		t.Fatal("included disabled connection")
	}
}

func TestMentionBackendDelivery(t *testing.T) {
	t.Setenv("GB_HOME", t.TempDir())
	t.Setenv("GB_GATEWAY_URL", "")
	t.Setenv("CURSOR_ACCESS_TOKEN", "test-session")
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/aiserver.v1.GrokBotService/UploadGrokBotAgentAttachmentChunk":
			var part struct {
				AgentID, UploadID, FileName, Offset, TotalSize string
				Data                                           []byte
			}
			if err := json.NewDecoder(r.Body).Decode(&part); err != nil || part.AgentID != "atlas" || part.FileName != "notes.md" || part.Offset != "0" || part.TotalSize != "4" || part.UploadID == "" || string(part.Data) != "test" {
				t.Errorf("invalid upload %+v %v", part, err)
			}
			io.WriteString(w, `{"path":"/uploads/notes.md"}`)
		case "/aiserver.v1.GrokBotService/SendGrokBotUserMessage":
			var req struct {
				Text, RichText                   string
				AttachmentPaths, AttachmentNames []string
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Text != "@orbit @notes.md" || !strings.Contains(req.RichText, `"id":"bot-2"`) || len(req.AttachmentPaths) != 1 || req.AttachmentPaths[0] != "/uploads/notes.md" || len(req.AttachmentNames) != 1 || req.AttachmentNames[0] != "notes.md" {
				t.Errorf("invalid message %+v %v", req, err)
			}
			io.WriteString(w, `{"delivery":1}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer backend.Close()
	t.Setenv("GB_BACKEND_URL", backend.URL)
	x, err := api.Open("")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	path, err := x.UploadStream(ctx, "atlas", "notes.md", strings.NewReader("test"), 4)
	if err != nil {
		t.Fatal(err)
	}
	d := chatDraft{Text: "@orbit @notes.md", Refs: []chatReference{{Kind: "bot", Label: "orbit", ID: "bot-2"}}}
	res, err := x.Send(ctx, &api.Agent{ID: "atlas"}, d.Text, api.SendOpts{RichText: d.richText(), AttachmentPaths: []string{path}, AttachmentNames: []string{"notes.md"}})
	if err != nil || res.Delivery != "accepted" {
		t.Fatal(err, res)
	}
}
