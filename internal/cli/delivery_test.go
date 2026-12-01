package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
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
