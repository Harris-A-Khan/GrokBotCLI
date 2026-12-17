package cli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"

	"gb/internal/api"
)

// Nonce is present only when delivery is uncertain. Never retry automatically.
type chatDraft struct {
	Refs  []chatReference `json:"refs,omitempty"`
	Text  string          `json:"text"`
	Nonce string          `json:"nonce,omitempty"`
}

func draftFile(id string) string {
	return fmt.Sprintf("tui-draft-%x.json", sha256.Sum256([]byte(id)))
}

func (m *chatModel) restoreDraft(id string) {
	if _, loaded := m.drafts[id]; loaded || id == "" || m.profile == nil {
		return
	}
	var d chatDraft
	if err := m.profile.ReadJSON(draftFile(id), &d); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.draftErrors[id] = fmt.Errorf("Could not load draft: %w", err)
		return
	}
	m.drafts[id] = d
	if d.Nonce != "" {
		m.attempts[id] = chatAttempt{draft: d.Text, prompt: strings.TrimSpace(d.Text), nonce: d.Nonce}
		m.sendErrors[id] = errors.New("Delivery uncertain · check history before retrying")
	}
}

func (m *chatModel) persistDraft(id string, d chatDraft) {
	m.drafts[id] = d
	if m.profile == nil {
		return
	}
	var err error
	if d.Text == "" {
		err = m.profile.Remove(draftFile(id))
	} else {
		err = m.profile.WriteJSON(draftFile(id), d)
	}
	if err != nil {
		m.draftErrors[id] = fmt.Errorf("Draft not saved: %w", err)
	} else {
		delete(m.draftErrors, id)
	}
}

func (m *chatModel) autosaveDraft() {
	id := m.selected
	if id == "" || m.sending[id] {
		return
	}
	text := m.composer.Value()
	if m.drafts[id].Text == text {
		return
	}
	old := m.drafts[id]
	d := chatDraft{Text: text, Refs: editedReferences(old.Text, text, old.Refs)}
	if a, ok := m.attempts[id]; ok && strings.TrimSpace(text) == a.prompt {
		d.Nonce = a.nonce
	} else {
		delete(m.attempts, id)
		delete(m.sendErrors, id)
	}
	m.persistDraft(id, d)
}

// A send can reach the server just before the terminal closes. Only clear
// recovered text on an exact ID match, never on similar message content.
func (m *chatModel) confirmRecoveredDraft(entries []api.Entry) {
	id := m.selected
	a, ok := m.attempts[id]
	if !ok || m.sending[id] {
		return
	}
	for _, e := range entries {
		if e.Role == "user" && (e.ClientNonce == a.nonce || e.ID == a.nonce) {
			delete(m.attempts, id)
			delete(m.sendErrors, id)
			m.composer.Reset()
			m.persistDraft(id, chatDraft{})
			return
		}
	}
}
