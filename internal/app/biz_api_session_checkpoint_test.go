// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestAPISessionHistoryCheckpointPresence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		checkpoint string
		wantCount  int
		wantReply  string
	}{
		{"missing", "", 1, "saved UI reply"},
		{"corrupt", "corrupt", 1, "saved UI reply"},
		{"empty", "empty", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			const sid = "snapshot"
			snapshot := SessionSnapshot{
				ID: sid,
				Messages: []map[string]any{
					{"role": "assistant", "content": "saved UI reply", "done": true},
				},
				ContextTokens: 12,
			}
			if tc.checkpoint == "empty" {
				if err := a.SaveSession(snapshot); err != nil {
					t.Fatal(err)
				}
			} else {
				// A v0 session may have a usable UI snapshot but a missing
				// or unreadable history sidecar. Keep testing this fallback
				// without asking a v1 writer to create a v0 fixture.
				raw, err := json.Marshal(snapshot)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeCompressedJSONAtomic(a.sessionSnapshotPath(sid), raw); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.checkpoint {
			case "corrupt":
				if err := os.WriteFile(a.historyDiskPaths(sid)[0], []byte("broken gzip"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "empty":
				if err := a.writeSessionHistory(sid, []any{}); err != nil {
					t.Fatal(err)
				}
			}
			// SaveSession can warm the history cache before the fixture is written.
			if err := a.ReleaseSession(sid); err != nil {
				t.Fatal(err)
			}
			handler := a.apiMux()
			base := "/api/v1/sessions/" + sid
			rec, body := apiRequest(t, handler, http.MethodGet, base+"/messages", "", "")
			messages := apiRequireOK(t, rec, body)["messages"].([]any)
			if len(messages) != tc.wantCount {
				t.Fatalf("messages: got %v, want %d entries", messages, tc.wantCount)
			}
			rec, body = apiRequest(t, handler, http.MethodGet, base, "", "")
			if count := apiRequireOK(t, rec, body)["messageCount"]; count != float64(tc.wantCount) {
				t.Fatalf("status message count: got %v, want %d", count, tc.wantCount)
			}
			rec, body = apiRequest(t, handler, http.MethodGet, base+"/result", "", "")
			if reply := apiRequireOK(t, rec, body)["result"]; reply != tc.wantReply {
				t.Fatalf("result: got %q, want %q", reply, tc.wantReply)
			}
		})
	}
}

func TestAPICompactReportsShutdownAfterAdmission(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.config.Model, a.config.APIKey = "test", "test-key"
	const sid = "stopping-compact"
	if err := a.SaveSession(SessionSnapshot{ID: sid}); err != nil {
		t.Fatal(err)
	}
	a.stopping = true
	// Enter after the router's runtime check to exercise shutdown between
	// HTTP admission and compaction's own admission check.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/"+sid+"/compact", nil)
	req.SetPathValue("id", sid)
	rec := httptest.NewRecorder()
	a.apiHandleCompactSession(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("compact after shutdown: got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestAPICreateSessionReturnsSavedTitle(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	rec, payload := apiRequest(t, h, http.MethodPost, "/api/v1/sessions", "", `{"title":"  New   session  "}`)
	created := apiRequireOK(t, rec, payload)
	rec, payload = apiRequest(t, h, http.MethodGet, "/api/v1/sessions/"+created["id"].(string), "", "")
	stored := apiRequireOK(t, rec, payload)
	if created["title"] != stored["title"] || stored["title"] != "New session" {
		t.Fatalf("POST title %q differs from saved title %q", created["title"], stored["title"])
	}
}
