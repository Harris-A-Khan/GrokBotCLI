package cli

import (
	"context"
	"strconv"
	"sync"
	"time"

	"gb/internal/api"
)

type chatDemo struct {
	mu      sync.Mutex
	threads map[string][]api.Entry
}

func newChatDemo() *chatDemo {
	now := time.Now().Add(-8 * time.Minute)
	return &chatDemo{threads: map[string][]api.Entry{
		"atlas": {
			{ID: "1", Kind: "message", Role: "user", TimestampMs: float64(now.UnixMilli()), Content: "What should I know before the release review?"},
			{ID: "2", Kind: "message", Role: "assistant", TimestampMs: float64(now.Add(time.Minute).UnixMilli()), Content: "## Release readiness\n\nThe release candidate passed the **build and smoke tests**. Two items are still open.\n\n| Check | Status |\n| --- | --- |\n| macOS ARM64 | Ready |\n| Linux ARM64 | Needs verification |\n\n- [x] Build the release archives\n- [ ] Add the upgrade note\n\nSee the [release checklist](https://example.com/release)."},
			{ID: "3", Kind: "message", Role: "user", TimestampMs: float64(now.Add(2 * time.Minute).UnixMilli()), Content: "Which one should I pick up?"},
			{ID: "4", Kind: "message", Role: "assistant", TimestampMs: float64(now.Add(3 * time.Minute).UnixMilli()), Content: "Take the Linux smoke test. You can use the same release archive that the team will download."},
		},
		"orbit": {
			{ID: "1", Kind: "message", Role: "assistant", TimestampMs: float64(now.UnixMilli()), Content: "I have the notes from the last planning session. Send me a question about the open items."},
		},
		"studio": {
			{ID: "1", Kind: "message", Role: "assistant", TimestampMs: float64(now.UnixMilli()), Content: "### Final review\n\n> Check the release archive before publishing.\n\nRun `shasum` from the download directory.\n\n```sh\nshasum -a 256 -c SHA256SUMS\n```"},
		},
	}}
}

func (d *chatDemo) Agents(context.Context, bool) ([]api.Agent, error) {
	return []api.Agent{
		{ID: "atlas", Name: "Atlas"},
		{ID: "orbit", Name: "Orbit", HasUnread: true},
		{ID: "studio", Name: "Studio", IsGroup: true},
	}, nil
}

func (d *chatDemo) Sidebar(context.Context) (api.Sidebar, error) {
	return api.Sidebar{
		Pinned: []string{"atlas"},
		Sections: []api.SidebarSection{
			{ID: "planning", Name: "Planning", AgentIDs: []string{"orbit"}},
			{ID: "release", Name: "Release", AgentIDs: []string{"studio"}},
		},
	}, nil
}

func (d *chatDemo) Tail(_ context.Context, id string, limit int, _ float64) (*api.Page, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries := d.threads[id]
	return &api.Page{Entries: append([]api.Entry(nil), entries[max(0, len(entries)-limit):]...)}, nil
}

func (d *chatDemo) Send(_ context.Context, bot *api.Agent, prompt string, _ api.SendOpts) (*api.SendResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries := d.threads[bot.ID]
	now := float64(time.Now().UnixMilli())
	id := strconv.Itoa(len(entries) + 1)
	d.threads[bot.ID] = append(entries,
		api.Entry{ID: id, Kind: "message", Role: "user", Content: prompt, TimestampMs: now},
		api.Entry{ID: strconv.Itoa(len(entries) + 2), Kind: "message", Role: "assistant", Content: "Demo reply: your message appeared in this conversation.", TimestampMs: now},
	)
	return &api.SendResult{Target: bot, ClientNonce: id, Delivery: "accepted"}, nil
}
