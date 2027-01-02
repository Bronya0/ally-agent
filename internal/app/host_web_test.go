// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestWebAccessBoundary(t *testing.T) {
	a := newApiTestApp(t)
	model := ModelConfig{ProviderName: "test", Model: "test", BaseURL: "https://example.test/private-gateway", ReasoningEffort: "high"}
	a.config.Models = []ModelConfig{model}
	id := identityOfModel(model)
	a.config.LastUsedModel = &id
	const addr = "192.168.9.2:47821"
	const token = "only-for-web-tests"
	sink, err := newNetworkEventSink(addr, token, 8)
	if err != nil {
		t.Fatal(err)
	}
	h := a.webHandler(addr, netip.MustParsePrefix("192.168.9.2/24"), sink)
	for _, tc := range []struct {
		method, path, auth string
		want               int
	}{
		{"GET", "/", "", 200}, {"GET", "/app.js", "", 200}, {"GET", "/style.css", "", 200},
		{"GET", "/api/v1/sessions", "", 401}, {"GET", "/api/v1/events?token=" + token, "", 401},
		{"GET", "/api/v1/models", token, 200}, {"GET", "/api/v1/models", "wrong", 401}, {"GET", "/api/v1/sessions?indexOnly=true", token, 200},
		{"GET", "/api/v1/settings", token, 404}, {"POST", "/api/v1/models", token, 405},
		{"DELETE", "/api/v1/sessions/x", token, 405}, {"PUT", "/api/v1/mcp/config", token, 404},
		{"GET", "/generated-images/secret", token, 404},
	} {
		r := httptest.NewRequest(tc.method, "https://"+addr+tc.path, nil)
		r.RemoteAddr = "192.168.9.4:3333"
		if tc.auth != "" {
			r.Header.Set("Authorization", "Bearer "+tc.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if tc.path == "/api/v1/models" && tc.want == 200 {
			body := w.Body.String()
			if strings.Contains(body, "private-gateway") || strings.Count(body, `"reasoningEffort":"high"`) != 2 {
				t.Errorf("incorrect LAN model projection: %s", body)
			}
		}
		if w.Code != tc.want || strings.Contains(w.Body.String(), token) || w.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s %s: unexpected web response %d", tc.method, r.URL.Path, w.Code)
		}
	}
	for _, bad := range []string{"cleartext", "host", "origin", "peer"} {
		r := httptest.NewRequest("GET", "https://"+addr+"/api/v1/models", nil)
		r.RemoteAddr = "192.168.9.4:3333"
		r.Header.Set("Authorization", "Bearer "+token)
		switch bad {
		case "cleartext":
			r.TLS = nil
		case "host":
			r.Host = "other.invalid"
		case "origin":
			r.Header.Set("Origin", "https://other.invalid")
		case "peer":
			r.RemoteAddr = "192.168.8.4:3333"
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("%s accepted: %d", bad, w.Code)
		}
	}
}

func TestWebTLSAndAPILifecycle(t *testing.T) {
	a := newApiTestApp(t)
	t.Setenv("ALLY_DATA_DIR", a.AppDataDir())
	probe := httptest.NewUnstartedServer(nil)
	port := probe.Listener.Addr().(*net.TCPAddr).Port
	probe.Close()
	if err := saveApiSettings(apiSettings{Port: port}); err != nil {
		t.Fatal(err)
	}
	if err := a.SetWebServiceEnabled(true, "0.0.0.0"); err == nil {
		t.Fatal("accepted wildcard")
	}
	// Exercise the real TLS listener without opening a port on the LAN.
	network := netip.MustParsePrefix("192.168.9.2/24")
	wantURL := fmt.Sprintf("https://%s:%d/", network.Addr(), port)
	if preview := a.GetWebServiceState().AccessURL(network.Addr().String()); preview != wantURL {
		t.Fatalf("wrong access URL preview %q", preview)
	}
	var endpoint string
	start := func() {
		t.Helper()
		apiSvc.opMu.Lock()
		defer apiSvc.opMu.Unlock()
		if err := a.startWebLocked(network, func(_, _ string) (net.Listener, error) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err == nil {
				endpoint = l.Addr().String()
			}
			return l, err
		}); err != nil {
			t.Fatal(err)
		}
	}
	start()
	if active := a.GetWebServiceState(); active.URL != wantURL || active.AccessURL("192.168.1.3") != wantURL {
		t.Fatalf("wrong active web address: %s", active.URL)
	}
	saved := mustLoadApiSettings(t)
	sink := a.webEvents.Load()
	if saved.Enabled || saved.Token == "" || sink == nil || sink.token != saved.Token || !runningApiServiceState().Enabled {
		t.Fatal("temporary API did not share authentication and preserve preference")
	}
	leaf, err := x509.ParseCertificate(apiSvc.web.server.TLSConfig.Certificates[0].Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	conn, err := tls.Dial("tcp", endpoint, &tls.Config{RootCAs: roots, ServerName: network.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	state := conn.ConnectionState()
	conn.Close()
	if state.Version != tls.VersionTLS13 || fmt.Sprintf("%X", sha256.Sum256(state.PeerCertificates[0].Raw)) != a.GetWebServiceState().Fingerprint {
		t.Fatal("unexpected TLS version or certificate")
	}
	a.emit("service:update", map[string]any{"name": "private"})
	a.emit("run:stream", map[string]any{"sessionId": "s", "content": "hi"})
	events, _ := sink.ring.since(0)
	if len(events) != 1 || events[0].Name != "run:stream" {
		t.Fatalf("unexpected events: %v", events)
	}
	if err := a.SetWebServiceEnabled(false, ""); err != nil {
		t.Fatal(err)
	}
	if runningApiServiceState().Enabled || a.webEvents.Load() != nil {
		t.Fatal("temporary listener survived disable")
	}
	if _, err := a.SetApiServiceEnabled(true); err != nil {
		t.Fatal(err)
	}
	start()
	if err := a.SetWebServiceEnabled(false, ""); err != nil {
		t.Fatal(err)
	}
	if !runningApiServiceState().Enabled {
		t.Fatal("independent API stopped")
	}
	start()
	old := a.webEvents.Load()
	if _, err := a.SaveApiSettings(ApiSettingsRequest{Port: port}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-old.done:
	default:
		t.Fatal("old stream survived token rotation")
	}
	if a.webEvents.Load() != nil || !runningApiServiceState().Enabled {
		t.Fatal("wrong listeners after token rotation")
	}
}

func TestWebOversizedToolKeepsDescriptionAndTiming(t *testing.T) {
	sink, err := newNetworkEventSink("192.168.9.2:47821", "only-for-web-tests", 8)
	if err != nil {
		t.Fatal(err)
	}
	large := strings.Repeat("x", maxNetworkPayloadBytes)
	sink.Emit("tool:update", map[string]any{"name": "edit", "toolCallId": "e", "args": `{"purpose":"fix","content":"` + large + `"}`, "argsStreaming": false})
	sink.Emit("tool:result", map[string]any{"name": "edit", "toolCallId": "e", "result": large, "durationMs": 42})
	events, _ := sink.ring.since(0)
	if len(events) != 2 {
		t.Fatalf("got %d events", len(events))
	}
	for i, event := range events {
		var m map[string]any
		if len(event.Payload) > maxNetworkPayloadBytes || json.Unmarshal(event.Payload, &m) != nil || m["truncated"] != true || m["toolCallId"] != "e" || m["name"] != "edit" ||
			(i == 0 && m["purpose"] != "fix") || (i == 1 && m["durationMs"] != float64(42)) {
			t.Fatalf("missing tool metadata or exceeded bound for %s", event.Name)
		}
	}
}

func TestWebQueuedInputRouting(t *testing.T) {
	h, a, token := newApiTestHandler(t)
	sink, err := newNetworkEventSink("192.168.9.2:47821", "only-for-web-tests", 8)
	if err != nil {
		t.Fatal(err)
	}
	a.webEvents.Store(sink)
	var native []string
	a.events = nativeEventSink{send: func(name string, p any) {
		if name == "run:queued" {
			native = append(native, p.(map[string]any)["input"].(string))
		}
	}}
	a.runSessions["r"] = "s"
	a.runInputs["r"] = make(chan runInput, 2)
	if err := a.InjectRunMessage("r", "desktop"); err != nil {
		t.Fatal(err)
	}
	rec, data := apiRequest(t, h, "POST", "/api/v1/sessions/s/messages?runId=r", token, `{"message":"phone"}`)
	apiRequireOK(t, rec, data)
	if err := a.InjectRunMessage("r", "full"); err == nil {
		t.Fatal("queue limit ignored")
	}
	events, _ := sink.ring.since(0)
	if len(events) != 2 || len(native) != 1 || native[0] != "phone" {
		t.Fatalf("web received %d events, native got %v", len(events), native)
	}
	for i, want := range []string{"desktop", "phone"} {
		var payload map[string]string
		if events[i].Name != "run:queued" || json.Unmarshal(events[i].Payload, &payload) != nil || payload["runId"] != "r" || payload["sessionId"] != "s" || payload["input"] != want {
			t.Fatalf("wrong queued input %s", events[i].Payload)
		}
	}
}

func TestWebHistoryReplayBoundary(t *testing.T) {
	a := newApiTestApp(t)
	initTestSessionDatabase(t, a)
	const id, run = "same-prompt", "active"
	if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: a.config.Workspace}); err != nil {
		t.Fatal(err)
	}
	prior := []openai.ChatCompletionMessage{{Role: "user", Content: "same question"}, {Role: "assistant", Content: "old reply"}}
	if err := a.saveHistory(id, prior); err != nil {
		t.Fatal(err)
	}
	a.runSessions[run] = id
	current := append(prior, openai.ChatCompletionMessage{Role: "user", Content: "same question"})
	a.beginHistoryTask(id, current)
	current = append(current, openai.ChatCompletionMessage{Role: "assistant", Content: "new checkpoint"})
	if err := a.saveHistory(id, current); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	a.registerAPI(mux, true)
	rec, payload := apiRequest(t, mux, "GET", "/api/v1/sessions/"+id+"/messages", "", "")
	data := apiRequireOK(t, rec, payload)
	if data["liveRunId"] != run || data["liveFrom"] != float64(2) || len(data["messages"].([]any)) != 4 {
		t.Fatalf("incorrect checkpoint/replay boundary: %v", data)
	}
	delete(a.runSessions, run)
	a.runSessions["successor"] = id
	rec, payload = apiRequest(t, mux, "GET", "/api/v1/sessions/"+id+"/messages", "", "")
	data = apiRequireOK(t, rec, payload)
	if _, exists := data["liveFrom"]; exists {
		t.Fatal("previous task boundary reused by its successor")
	}
}

func TestWebTemporarySessionTranscript(t *testing.T) {
	redirectTempRoot(t)
	a := newApiTestApp(t)
	initTestSessionDatabase(t, a)
	t.Cleanup(a.cleanupTempWorkspacesOnExit)
	mux := http.NewServeMux()
	a.registerAPI(mux, true)
	const path = "/api/v1/sessions"
	rec, _ := apiRequest(t, mux, "POST", path, "", `{"temporary":true,"workspace":"conflict"}`)
	if rec.Code != 400 {
		t.Fatalf("ambiguous workspace accepted: %d", rec.Code)
	}
	rec, payload := apiRequest(t, mux, "POST", path, "", `{"temporary":true}`)
	data := apiRequireOK(t, rec, payload)
	dir := data["workspace"].(string)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || !isValidTempWorkspacePath(dir) {
		t.Fatalf("temporary directory %q: %v", dir, err)
	}
	id := data["id"].(string)
	rec, payload = apiRequest(t, mux, "GET", path+"?indexOnly=true", "", "")
	list := apiRequireOK(t, rec, payload)["sessions"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["temporary"] != true {
		t.Fatalf("temporary session missing from index: %v", list)
	}
	const prompt = "question\n\nAttached files:\n1. a.jpg (image/jpeg, 10 bytes): sent as image input"
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: prompt}, {Role: "assistant", Content: "answer"},
		completedTurnNotice(time.Now(), 2300, 2, &modelRunUsageTotals{calls: 2, input: 120, output: 45}),
		{Role: "user", Content: "literal\n\nAttached files:\n1. example"},
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	for _, web := range []bool{true, false} {
		h := http.NewServeMux()
		a.registerAPI(h, web)
		rec, payload = apiRequest(t, h, "GET", path+"/"+id+"/messages", "", "")
		rows := apiRequireOK(t, rec, payload)["messages"].([]any)
		first, answer := rows[0].(map[string]any), rows[1].(map[string]any)
		if len(rows) != 3 || rows[2].(map[string]any)["content"] != history[3].Content {
			t.Fatalf("corrupt history: %v", rows)
		}
		if !web {
			if first["content"] != prompt || answer["turn"] != nil {
				t.Fatalf("changed API response: %v", rows)
			}
			continue
		}
		stats, _ := answer["turn"].(map[string]any)
		if first["content"] != "question" || first["hasAttachments"] != true || stats["duration"] != "2s" || stats["steps"] != "2" || stats["input"] != "120" || stats["output"] != "45" {
			t.Fatalf("web projection: %v", rows)
		}
	}
}
