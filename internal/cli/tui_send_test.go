package cli

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"gb/internal/api"
)

func startChatSend(t *testing.T) (*chatModel, tea.Cmd) {
	t.Helper()
	m := newChatModel(context.Background(), newChatDemo())
	m.resize(100, 24)
	m.acceptRoster(chatRoster{bots: []api.Agent{{ID: "atlas"}, {ID: "orbit"}}})
	m.focusComposer(true)
	m.composer.SetValue("  hello there  ")
	_, send := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if send == nil || m.composer.Value() != "" || !strings.Contains(ansi.Strip(m.transcript.View()), "hello there") {
		t.Fatal("Enter should move the draft into the transcript before the command runs")
	}
	return m, send
}

func TestOptimisticSend(t *testing.T) {
	m, send := startChatSend(t)
	stale := chatHistory{botID: "atlas", generation: m.historyGeneration}
	m.Update(stale)
	m.Update(send())
	m.Update(stale)
	if !strings.Contains(ansi.Strip(m.transcript.View()), "hello there") {
		t.Fatal("stale history erased the accepted message")
	}
	m.Update(m.loadHistory()())
	if len(m.outbox["atlas"]) != 0 || strings.Count(ansi.Strip(m.transcript.View()), "hello there") != 1 {
		t.Fatal("demo history should replace the local message exactly once")
	}
}

func TestOptimisticEarlyEcho(t *testing.T) {
	m, send := startChatSend(t)
	echo := api.Entry{Kind: "message", Role: "user", Content: "hello there", ClientNonce: m.attempts["atlas"].nonce}
	m.Update(chatHistory{botID: "atlas", generation: m.historyGeneration, entries: []api.Entry{echo}})
	m.Update(send())
	if len(m.outbox["atlas"]) != 0 || strings.Count(ansi.Strip(m.transcript.View()), "hello there") != 1 {
		t.Fatal("send response duplicated an early history echo")
	}
}

func TestOptimisticRollback(t *testing.T) {
	for _, away := range []bool{false, true} {
		m, _ := startChatSend(t)
		nonce := m.attempts["atlas"].nonce
		if away {
			m.selectBot("orbit")
			m.composer.SetValue("another draft")
		}
		m.Update(chatSent{botID: "atlas", err: context.DeadlineExceeded})
		if away {
			if m.composer.Value() != "another draft" {
				t.Fatal("failure overwrote another conversation")
			}
			m.selectBot("atlas")
		}
		if strings.Contains(ansi.Strip(m.transcript.View()), "hello there") || m.composer.Value() != "  hello there  " || m.sendErrors["atlas"] == nil {
			t.Fatal("failed send should remove the local message and restore the exact draft with an error")
		}
		m.send()
		if m.attempts["atlas"].nonce != nonce {
			t.Fatal("retry after timeout should reuse nonce")
		}
	}
}
