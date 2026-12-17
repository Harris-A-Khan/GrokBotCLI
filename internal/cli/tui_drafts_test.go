package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"gb/internal/api"
	"gb/internal/config"
)

func draftChat(p *config.Profile) *chatModel {
	m := newChatModel(context.Background(), newChatDemo())
	m.profile = p
	m.resize(100, 24)
	m.Update(chatRoster{bots: []api.Agent{{ID: "atlas"}, {ID: "orbit"}}})
	m.focusComposer(true)
	return m
}

func pasteDraft(m *chatModel, text string) {
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
}

func TestDraftRestart(t *testing.T) {
	p := &config.Profile{Dir: t.TempDir()}
	m := draftChat(p)
	pasteDraft(m, "  hello\nworld 🌎  ")
	m.selectBot("orbit")
	pasteDraft(m, "x")
	info, err := os.Stat(filepath.Join(p.Dir, draftFile("atlas")))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("missing private draft", err)
	}
	if draftChat(&config.Profile{Dir: t.TempDir()}).composer.Value() != "" {
		t.Fatal("crossed profiles")
	}
	m = draftChat(p)
	if m.composer.Value() != "  hello\nworld 🌎  " {
		t.Fatal("lost formatting")
	}
	m.selectBot("orbit")
	if m.composer.Value() != "x" {
		t.Fatal("lost second draft")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	m = draftChat(p)
	m.selectBot("orbit")
	if m.composer.Value() != "" {
		t.Fatal("deleted draft came back")
	}
}

func TestInterruptedDraft(t *testing.T) {
	p := &config.Profile{Dir: t.TempDir()}
	m := draftChat(p)
	pasteDraft(m, "hello")
	m.send()
	nonce := m.attempts["atlas"].nonce
	m = draftChat(p)
	if m.composer.Value() != "hello" || m.sending["atlas"] || m.sendErrors["atlas"] == nil {
		t.Fatal("interrupted draft not recovered safely")
	}
	retry := m.send()
	if m.attempts["atlas"].nonce != nonce {
		t.Fatal("lost retry nonce")
	}
	m.Update(retry())
	if draftChat(p).composer.Value() != "" {
		t.Fatal("sent draft came back")
	}
}

func TestDraftDeliveryRecovery(t *testing.T) {
	p := &config.Profile{Dir: t.TempDir()}
	m := draftChat(p)
	pasteDraft(m, "hello")
	m.send()
	nonce := m.attempts["atlas"].nonce
	m.Update(chatSent{botID: "atlas", err: context.DeadlineExceeded})
	m = draftChat(p)
	if m.composer.Value() != "hello" {
		t.Fatal("timeout lost draft")
	}
	m.Update(chatHistory{botID: "atlas", generation: m.historyGeneration, entries: []api.Entry{{Role: "user", ClientNonce: nonce}}})
	if m.composer.Value() != "" || draftChat(p).composer.Value() != "" {
		t.Fatal("confirmed message remained a draft")
	}
}

func TestOfflineDraft(t *testing.T) {
	p := &config.Profile{Dir: t.TempDir()}
	if err := p.WriteJSON(config.AgentsCache, map[string]any{"agents": []api.Agent{{ID: "atlas"}}}); err != nil {
		t.Fatal(err)
	}
	m := newChatModel(context.Background(), newChatDemo())
	m.profile = p
	m.resize(100, 24)
	m.Update(chatRoster{err: context.DeadlineExceeded})
	m.focusComposer(true)
	pasteDraft(m, "offline")
	if !m.offline() || m.send() != nil || draftChat(p).composer.Value() != "offline" {
		t.Fatal("offline draft failed")
	}
	m.Update(chatRoster{bots: []api.Agent{{ID: "atlas"}}})
	if m.offline() || !m.historyLoading || m.composer.Value() != "offline" || m.sending["atlas"] {
		t.Fatal("reconnect failed")
	}
}
