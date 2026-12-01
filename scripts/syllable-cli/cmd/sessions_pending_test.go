package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestSessionsGetPresentsPendingWithoutDecodingAnEmptySession(t *testing.T) {
	for _, format := range []string{"json", "table"} {
		t.Run(format, func(t *testing.T) {
			calls := 0
			server := setupTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"code":"SESSION_NOT_YET_AVAILABLE","session_id":"101","retry_after_seconds":2}`))
			})
			defer server.Close()
			viper.Set("output", format)
			defer viper.Set("output", "json")
			command := sessionsGetCmd()
			var err error
			out := captureStdout(func() { err = command.RunE(command, []string{"101"}) })
			if err != nil || calls != 1 {
				t.Fatalf("err=%v calls=%d", err, calls)
			}
			if format == "json" {
				var body map[string]any
				if json.Unmarshal([]byte(out), &body) != nil || body["code"] != "SESSION_NOT_YET_AVAILABLE" || body["retry_after_seconds"] != float64(2) {
					t.Fatalf("lost pending contract: %s", out)
				}
			} else if !strings.Contains(out, "still processing") || strings.Contains(out, "Agent:") {
				t.Fatalf("expected a processing message, got %q", out)
			}
		})
	}
}
