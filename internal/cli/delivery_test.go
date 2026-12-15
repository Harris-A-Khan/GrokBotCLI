package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gb/internal/api"
	"gb/internal/config"
)

func useTestGateway(t *testing.T, methods map[string]string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/listAgents" {
			fmt.Fprint(w, `[{"id":"testid","name":"TestBot"}]`)
			return
		}
		if body, ok := methods[r.URL.Path]; ok {
			fmt.Fprint(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("GB_HOME", t.TempDir())
	t.Setenv("GB_GATEWAY_URL", server.URL)
	t.Setenv("GB_GATEWAY_TOKEN", "test-token")
	t.Setenv("GB_ALLOW_LOCAL_GATEWAY", "1")
}

func TestSendRequiresConfirmedAcceptance(t *testing.T) {
	for _, tc := range []struct {
		name, reply, acceptance string
		wantCode                int
	}{
		{"accepted", `{"accepted":true}`, "", 0},
		{"rejected", `{"accepted":false}`, "", 1},
		{"not received", "null", `{"outcome":"not-found"}`, 1},
		{"unknown", "null", "null", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTestGateway(t, map[string]string{
				"/api/sendPrompt":             tc.reply,
				"/api/promptAcceptanceStatus": tc.acceptance,
			})
			if code := Run([]string{"send", "TestBot", "Hello"}); code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d", code, tc.wantCode)
			}
		})
	}
}

func TestDownloadReplacesOutputOnlyOnSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, response, wantContent string
		wantCode                    int
	}{
		{"missing", "null", "original", 1},
		{"truncated", `{"totalSize":12,"bytesBase64":""}`, "original", 1},
		{"complete", `{"totalSize":3,"bytesBase64":"bmV3"}`, "new", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useTestGateway(t, map[string]string{"/api/readAttachmentChunk": tc.response})
			dir := t.TempDir()
			dest := filepath.Join(dir, "output.txt")
			if err := os.WriteFile(dest, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			if code := Run([]string{"files", "get", "TestBot", "/file.txt", "-o", dest}); code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d", code, tc.wantCode)
			}
			data, err := os.ReadFile(dest)
			if err != nil || string(data) != tc.wantContent {
				t.Fatalf("output = %q, err = %v, want %q", data, err, tc.wantContent)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("output directory entries = %v, err = %v", entries, err)
			}
		})
	}
}

func TestCloudRouteRefreshAndDelivery(t *testing.T) {
	t.Setenv("GB_HOME", t.TempDir())
	t.Setenv("GB_PROFILE", "test")
	t.Setenv("CURSOR_ACCESS_TOKEN", "synthetic-session")
	t.Setenv("GB_GATEWAY_URL", "")
	t.Setenv("GB_GATEWAY_TOKEN", "")
	t.Setenv("GB_ALLOW_LOCAL_GATEWAY", "1")

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Anyrun-Port-Token") != "synthetic-route-token" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, "The request could not be routed")
			return
		}
		if r.URL.Path != "/api/listAgents" {
			t.Errorf("unexpected gateway request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `[{"id":"bot-id","name":"TestBot"}]`)
	}))
	t.Cleanup(gateway.Close)
	profile, err := config.Open("")
	if err != nil {
		t.Fatal(err)
	}
	if err := profile.SaveBox(&config.BoxConn{GatewayURL: gateway.URL, GatewayToken: "old-token"}); err != nil {
		t.Fatal(err)
	}

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-session" {
			t.Error("backend did not receive the test session")
		}
		switch r.URL.Path {
		case "/aiserver.v1.GrokBotService/EnsureSandBox":
			fmt.Fprintf(w, `{"gatewayUrl":%q,"gatewayToken":"synthetic-gateway-token","gatewayPortToken":"synthetic-route-token"}`, gateway.URL)
		case "/aiserver.v1.GrokBotService/GetGrokBotUserRuntimeSettings":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "{}" {
				t.Errorf("runtime settings expects an empty object, got %q (%v)", body, err)
			}
			fmt.Fprint(w, `{"settings":{"pinnedAgents":{"agentIds":["pin"]},"sidebarSections":{"sections":[{"id":"section","name":"Projects","agentIds":["bot-id"]}]}}}`)
		case "/aiserver.v1.GrokBotService/SendGrokBotUserMessage":
			var request struct {
				AgentID, MessageID, Text, SentAtMs, ReplyToID string
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("invalid send request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if request.AgentID != "bot-id" || request.MessageID != "test-nonce" || request.SentAtMs == "" || request.ReplyToID != "reply-id" {
				t.Errorf("unexpected send request: %+v", request)
			}
			switch request.Text {
			case "accepted":
				fmt.Fprint(w, `{"delivery":"GROK_BOT_USER_MESSAGE_DELIVERY_ACCEPTED_BOX"}`)
			case "duplicate":
				fmt.Fprint(w, `{"delivery":3}`)
			case "refused":
				fmt.Fprint(w, `{"delivery":"GROK_BOT_USER_MESSAGE_DELIVERY_REFUSED","refusal":{"failureCode":"TEST_REFUSAL"}}`)
			default:
				fmt.Fprint(w, `{"dispatched":true}`)
			}
		default:
			t.Errorf("unexpected backend request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(backend.Close)
	t.Setenv("GB_BACKEND_URL", backend.URL)

	client, err := api.Open("")
	if err != nil {
		t.Fatal(err)
	}
	sidebar, err := client.Sidebar(context.Background())
	if err != nil || len(sidebar.Sections) != 1 || sidebar.Sections[0].Name != "Projects" || len(sidebar.Pinned) != 1 || sidebar.Pinned[0] != "pin" {
		t.Fatalf("unexpected sidebar: %+v (%v)", sidebar, err)
	}
	for _, tc := range []struct {
		text string
		want int
	}{{"accepted", 0}, {"duplicate", 0}, {"refused", 1}, {"unknown", 1}} {
		t.Run(tc.text, func(t *testing.T) {
			if code := Run([]string{"send", "TestBot", tc.text, "--nonce", "test-nonce", "--reply-to", "reply-id"}); code != tc.want {
				t.Fatalf("exit code = %d, want %d", code, tc.want)
			}
		})
	}
}

func TestChatStartupSkipsStaleGateway(t *testing.T) {
	t.Setenv("GB_HOME", t.TempDir())
	t.Setenv("GB_PROFILE", "test")
	t.Setenv("CURSOR_ACCESS_TOKEN", "synthetic-session")
	t.Setenv("GB_GATEWAY_URL", "")
	t.Setenv("GB_GATEWAY_TOKEN", "")
	t.Setenv("GB_ALLOW_LOCAL_GATEWAY", "1")
	profile, err := config.Open("")
	if err != nil {
		t.Fatal(err)
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("startup used the stale gateway")
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer old.Close()
	if err := profile.SaveBox(&config.BoxConn{GatewayURL: old.URL, GatewayToken: "stale"}); err != nil {
		t.Fatal(err)
	}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/listAgents" || r.Header.Get("Authorization") != "Bearer fresh" {
			t.Error("unexpected gateway request")
		}
		fmt.Fprint(w, `[{"id":"bot-id","name":"TestBot"}]`)
	}))
	defer gateway.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Wake bool }
		if r.URL.Path != "/aiserver.v1.GrokBotService/EnsureSandBox" || json.NewDecoder(r.Body).Decode(&req) != nil || !req.Wake {
			t.Error("expected a wake request")
		}
		fmt.Fprintf(w, `{"gatewayUrl":%q,"gatewayToken":"fresh"}`, gateway.URL)
	}))
	defer backend.Close()
	t.Setenv("GB_BACKEND_URL", backend.URL)
	client, err := api.Open("")
	if err != nil {
		t.Fatal(err)
	}
	m := newChatModel(context.Background(), client)
	m.Update(m.loadRoster()())
	if m.rosterErr != nil || m.selected != "bot-id" {
		t.Fatalf("selected %q, error %v", m.selected, m.rosterErr)
	}
}
