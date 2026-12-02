package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubmitEmailReview(t *testing.T) {
	const draft = `{"id":"draft-id","kind":"send-message","message":{"type":"email-draft","draft":{"from":"original@example.com","to":["to@example.com"],"bcc":["bcc@example.com"],"subject":"Original","body":"Hello"}},"draftRoute":{"platform":"email"},"draftRouteVerified":{"platform":"email","sendingAddress":"verified@example.com"}}`
	for _, tc := range []struct {
		name, action, next, wantError string
	}{
		{name: "send", action: "send", next: draft},
		{name: "discard", action: "discard", next: draft},
		{name: "changed", action: "send", next: strings.Replace(draft, "Original", "Edited", 1), wantError: "card changed"},
		{name: "already sent", action: "send", next: strings.Replace(draft, `"kind":"send-message"`, `"kind":"send-message","draftSendState":"sent"`, 1), wantError: "no longer pending"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GB_HOME", t.TempDir())
			t.Setenv("CURSOR_ACCESS_TOKEN", "test-session")
			t.Setenv("GB_GATEWAY_TOKEN", "test-gateway")
			t.Setenv("GB_ALLOW_LOCAL_GATEWAY", "1")

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/getAgentTranscriptTail":
					fmt.Fprintf(w, `{"entries":[%s]}`, tc.next)
				case "/aiserver.v1.GrokBotService/SendGrokBotDraft":
					if tc.wantError != "" || tc.action != "send" {
						t.Errorf("unexpected send request")
					}
					var req struct {
						AgentID, EntryID string
						Email            EmailDraft
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Errorf("decode send request: %v", err)
					}
					if req.AgentID != "agent-id" || req.EntryID != "draft-id" || req.Email.From != "verified@example.com" ||
						len(req.Email.BCC) != 1 || req.Email.BCC[0] != "bcc@example.com" || req.Email.Subject != "Original" || req.Email.Body != "Hello" {
						t.Errorf("incorrect mock request: %+v", req)
					}
					fmt.Fprint(w, `{"accepted":true}`)
				case "/aiserver.v1.GrokBotService/DiscardGrokBotDraft":
					if tc.action != "discard" {
						t.Errorf("unexpected discard request")
					}
					fmt.Fprint(w, `{"accepted":true}`)
				default:
					t.Errorf("unexpected method %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)
			t.Setenv("GB_GATEWAY_URL", server.URL)
			t.Setenv("GB_BACKEND_URL", server.URL)

			client, err := Open("test")
			if err != nil {
				t.Fatal(err)
			}
			var entry Entry
			if err := json.Unmarshal([]byte(draft), &entry); err != nil {
				t.Fatal(err)
			}
			review := entry.ReviewCard()
			if review == nil {
				t.Fatal("expected a reviewable draft")
			}
			err = client.SubmitReview(context.Background(), "agent-id", *review, CardResponse{Action: tc.action})
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Errorf("SubmitReview error = %v, want %q", err, tc.wantError)
			}
		})
	}
}
