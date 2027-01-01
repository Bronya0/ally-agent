// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const runTestAskArgs = `{"questions":[{"id":"q1","question":"Choose","options":[{"id":"o1","label":"A","description":"Choose A"},{"id":"o2","label":"B","description":"Choose B"}]}]}`

type runTestClient struct {
	t    *testing.T
	a    *App
	h    http.Handler
	sink *networkEventSink
}

func newRunTestClient(t *testing.T, model http.HandlerFunc) runTestClient {
	t.Helper()
	redirectAppStateDir(t)
	a := newApiTestApp(t)
	t.Setenv("ALLY_DATA_DIR", a.AppDataDir())
	if err := a.initializeSessionDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(model)
	t.Cleanup(srv.Close)
	a.config.Models = []ModelConfig{{ProviderName: "test", Model: "audit", APIFormat: "openai_chat", BaseURL: srv.URL + "/v1", APIKey: "test-key", ReasoningEffort: "off"}}
	id := identityOfModel(a.config.Models[0])
	a.config.LastUsedModel = &id
	sink, err := newNetworkEventSink("127.0.0.1:0", "test", 200)
	if err != nil {
		t.Fatal(err)
	}
	a.events = sink
	a.runtime.askTimeout = 5 * time.Minute
	a.ctx, a.runtime.cancel = context.WithCancel(context.Background())
	t.Cleanup(func() {
		if err := a.stopRuntime(4 * time.Second); err != nil {
			t.Error(err)
		}
	})
	return runTestClient{t, a, a.headlessHandler("test", sink), sink}
}

// Reopen the real database rather than falling back to obsolete JSON fixtures.
func reopenRunTestApp(t *testing.T, source *App) *App {
	t.Helper()
	fresh := newAppState(source.AppDataDir())
	fresh.initialized, fresh.sessionsDir, fresh.historiesDir = true, source.sessionsDir, source.historiesDir
	var err error
	fresh.sessionDB, err = openSessionDatabase(filepath.Join(source.AppDataDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fresh.sessionDB.close(); err != nil {
			t.Error(err)
		}
	})
	return fresh
}

func (c runTestClient) call(method, path, body string, code int) map[string]any {
	c.t.Helper()
	rec, v := apiRequest(c.t, c.h, method, "/api/v1/"+path, "test", body)
	if rec.Code != code {
		c.t.Fatalf("%s %s wanted %d got %d %s", method, path, code, rec.Code, rec.Body.String())
	}
	if code == 200 {
		return apiRequireOK(c.t, rec, v)
	}
	return nil
}

func (c runTestClient) newSession() string {
	return "sessions/" + c.call("POST", "sessions", "{}", 200)["id"].(string)
}

func (c runTestClient) send(path, body string) string {
	return c.call("POST", path+"/messages", body, 200)["runId"].(string)
}

func (c runTestClient) poll(p, id, status string) map[string]any {
	c.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		d := c.call("GET", p+"/result?runId="+id, "", 200)
		if d["status"] == status && (status != "running" || d["waitingForAnswer"] == true) {
			return d
		}
		if time.Now().After(deadline) || d["status"] != "running" {
			c.t.Fatalf("expected %s %v", status, d)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestHeadlessAsk(t *testing.T) {
	var calls atomic.Int32
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		last := req.Messages[len(req.Messages)-1]
		if req.Model != "audit" {
			t.Errorf("model changed: %s", req.Model)
		}
		if last.Role == "tool" {
			if !strings.Contains(last.Content, "confirmed-123") {
				t.Errorf("missing answer %s", last.Content)
			}
			fmt.Fprint(w, subagentTextReply("confirmed"))
			return
		}
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	c.a.runtime.maxRuns = 1
	p, q := c.newSession(), c.newSession()
	mid := c.call("GET", "models", "", 200)["active"].(map[string]any)["modelId"].(string)
	id := c.send(p, `{"message":"start","modelId":"`+mid+`"}`)
	c.poll(p, id, "running")
	ready := c.call("GET", p+"/questions", "", 200)["questions"].([]any)[0].(map[string]any)
	if ready["runId"] != id || ready["deadlineAt"] == nil {
		t.Fatal(ready)
	}
	c.call("POST", q+"/messages", `{"message":"extra"}`, 429)
	c.call("POST", p+"/release", "", 409)
	c.call("DELETE", p, "", 409)
	body := fmt.Sprintf(`{"askId":%q,"answers":[{"questionId":"q1","selectedOptionIds":["o1"],"customText":"confirmed-123"}]}`, ready["askId"])
	c.call("POST", q+"/answers", body, 404)
	c.call("POST", p+"/answers", strings.Replace(body, "o1", "bad", 1), 400)
	c.call("POST", "models", `{"modelId":"`+mid+`","model":{"model":"edited"}}`, 200)
	if d := c.call("GET", p, "", 200); d["modelId"] != mid || d["model"] != "audit" {
		t.Fatal(d)
	}
	withSession := func(path string) string {
		return fmt.Sprintf(`{"sessionId":%q,%s`, strings.TrimPrefix(path, "sessions/"), body[1:])
	}
	c.call("POST", p+"%20/answers", withSession(q+" "), 400)
	c.call("POST", p+"%20/answers", withSession(" "), 400)
	c.call("POST", p+"%20/answers", withSession(p+" "), 200)
	if got := c.poll(p, id, "done"); got["result"] != "confirmed" {
		t.Fatal(got)
	}
	c.call("POST", "models", `{"modelId":"`+mid+`","model":{"model":"audit"}}`, 200)
	id2 := c.send(p, `{"message":"again","askTimeoutSeconds":0}`)
	if got := c.poll(p, id2, "error"); !strings.Contains(fmt.Sprint(got["error"]), "E_ASK_TIMEOUT") || got["result"] != "" || calls.Load() != 3 {
		t.Fatal(got, calls.Load())
	}
	if d := c.call("GET", p+"/result", "", 200); d["result"] != "" || d["runId"] != id2 {
		t.Fatal(d)
	}
	id3 := c.send(p, `{"message":"again"}`)
	c.poll(p, id3, "running")
	c.call("POST", p+"/cancel?runId="+id2, "", 409)
	c.call("POST", p+"/cancel?runId="+id3, "", 200)
	c.poll(p, id3, "cancelled")
	c.call("POST", p+"/release", "", 200)
	if d := c.call("GET", p+"/result?runId="+id3, "", 200); d["status"] != "cancelled" || d["result"] != "" {
		t.Fatal(d)
	}
	c.call("DELETE", p, "", 200)
	c.call("POST", p+"/messages", `{"message":"after delete"}`, 404)
}

func TestHeadlessSharedWorkspace(t *testing.T) {
	var calls atomic.Int32
	var previous atomic.Bool
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		var msg struct{ Messages json.RawMessage }
		json.NewDecoder(r.Body).Decode(&msg)
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 2 {
			previous.Store(strings.Contains(string(msg.Messages), "ticket-A-700") || strings.Contains(string(msg.Messages), "answer-A-800"))
		}
		fmt.Fprint(w, subagentTextReply("answer-A-800"))
	})
	p, q := c.newSession(), c.newSession()
	id := c.send(p, `{"message":"ticket-A-700"}`)
	c.poll(p, id, "done")
	id2 := c.send(q, `{"message":"ticket-B-900"}`)
	c.poll(q, id2, "done")
	if previous.Load() {
		t.Fatal("new API session inherited another job")
	}
	again := c.send(q, `{"message":"ticket-B-900"}`)
	c.poll(q, again, "done")
	if again == id2 || calls.Load() != 3 {
		t.Fatal("deliberately repeated unkeyed prompt lost")
	}
	c.call("GET", q+"/result?runId="+id2, "", 409)
	snap, err := c.a.LoadSession(strings.TrimPrefix(q, "sessions/"))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Messages) != 4 {
		t.Fatalf("identical turn dropped: %+v", snap.Messages)
	}
	c.a.pruneIdleSessions(time.Now().Add(time.Hour))
	if state := c.a.apiSessionReadState(strings.TrimPrefix(q, "sessions/")); state.history != nil || state.outcome.RunID != "" {
		t.Fatal("idle session retained")
	}
	if d := c.call("GET", q+"/result?runId="+again, "", 200); d["result"] != "answer-A-800" {
		t.Fatal(d)
	}
}

func TestHeadlessIndex(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	p, q := c.newSession(), c.newSession()
	c.call("GET", "sessions?indexOnly=", "", 400)
	if d := c.call("GET", "sessions?indexOnly=true", "", 200); d["count"] != float64(2) {
		t.Fatal(d)
	}
	id := c.send(p, `{"message":"first run"}`)
	c.poll(p, id, "running")
	entries, _ := c.a.ListSessionIndex()
	ts := time.Now().UnixMilli() + 1
	for i := range 2100 {
		entries = append(entries, SessionIndexEntry{ID: fmt.Sprintf("newer-%d", i), UpdatedAt: ts, CreatedAt: ts, Workspace: c.a.config.Workspace})
	}
	c.a.sessionIndexMu.Lock()
	err := c.a.writeNormalizedSessionIndexLocked(normalizeSessionIndexEntries(entries))
	c.a.sessionIndexMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if d := c.call("GET", q, "", 200); d["workspace"] != c.a.config.Workspace {
		t.Fatal(d)
	}
	if d := c.call("GET", p+"/questions", "", 200); len(d["questions"].([]any)) != 1 {
		t.Fatal(d)
	}
	c.a.pruneIdleSessions(time.Now().Add(time.Hour))
	c.call("POST", p+"/cancel?runId="+id, "", 200)
	c.poll(p, id, "cancelled")
	if d := c.call("GET", p, "", 200); d["workspace"] != c.a.config.Workspace {
		t.Fatal(d)
	}
}

func TestHeadlessConcurrent(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	const total = 8
	const limit = 4
	c.a.runtime.maxRuns = limit
	paths := make([]string, total)
	for i := range total {
		paths[i] = c.newSession()
	}
	type response struct {
		path, id string
		code     int
	}
	out := make(chan response, total)
	start := make(chan struct{})
	for _, path := range paths {
		go func() {
			<-start
			req := httptest.NewRequest("POST", "/api/v1/"+path+"/messages", strings.NewReader(`{"message":"request"}`))
			req.Header.Set("Authorization", "Bearer test")
			rec := httptest.NewRecorder()
			c.h.ServeHTTP(rec, req)
			var result struct{ Data struct{ RunID string } }
			json.Unmarshal(rec.Body.Bytes(), &result)
			out <- response{path, result.Data.RunID, rec.Code}
		}()
	}
	close(start)
	live := map[string]string{}
	for range total {
		r := <-out
		if r.code == 200 && r.id != "" {
			live[r.path] = r.id
		} else if r.code != 429 {
			t.Errorf("unexpected %v", r)
		}
	}
	if len(live) != limit {
		t.Fatalf("live=%d", len(live))
	}
	for path, id := range live {
		c.poll(path, id, "running")
	}
	mid := c.call("GET", "models", "", 200)["active"].(map[string]any)["modelId"].(string)
	c.call("DELETE", "models/"+mid, "", 200)
	if err := c.a.stopRuntime(4 * time.Second); err != nil {
		t.Fatal(err)
	}
	c.a.askMu.Lock()
	pending := len(c.a.pendingAsks)
	c.a.askMu.Unlock()
	c.a.mu.Lock()
	defer c.a.mu.Unlock()
	t.Logf("sent=%d admitted=%d after stop pending asks=%d active=%d retained histories=%d", total, len(live), pending, len(c.a.runs), len(c.a.histories))
	if pending != 0 || len(c.a.runs) != 0 {
		t.Fatal("leak")
	}
	for path, id := range live {
		sid := strings.TrimPrefix(path, "sessions/")
		if o := c.a.sessionRunOutcomes[sid]; o.RunID != id || o.Status != "cancelled" {
			t.Errorf("%s: %v", id, o)
		}
	}
}

func TestHeadlessActivate(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected request") })
	mid := c.call("POST", "models", `{"model":{"model":"audit","providerName":"","apiKey":"dummy"}}`, 200)["modelId"].(string)
	c.call("POST", "models/activate", `{"modelId":"`+mid+`"}`, 200)
	active := c.call("GET", "models", "", 200)["active"].(map[string]any)
	if active["modelId"] != mid || active["providerName"] != "" {
		t.Fatal("wrong provider activated")
	}
}

func TestHeadlessRestart(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	p := c.newSession()
	id := c.send(p, `{"message":"ticket-123"}`)
	c.poll(p, id, "running")
	a := reopenRunTestApp(t, c.a)
	other := runTestClient{t, a, a.headlessHandler("test", c.sink), c.sink}
	d := other.call("GET", p+"/result", "", 200)
	if d["status"] != "interrupted" || d["runId"] != id || d["input"] != "ticket-123" {
		t.Fatal(d)
	}
	if d := other.call("GET", p+"/result?runId="+id, "", 200); d["status"] != "interrupted" {
		t.Fatal(d)
	}
}

func TestHeadlessMisdirectedAppend(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	p := c.newSession()
	first := c.send(p, `{"message":"first"}`)
	c.poll(p, first, "running")
	c.call("POST", p+"/cancel?runId="+first, "", 200)
	c.poll(p, first, "cancelled")
	second := c.send(p, `{"message":"second"}`)
	c.poll(p, second, "running")
	for _, q := range []string{"runID=" + first, "runId=" + second + "&runId=" + first, "runId=%xx"} {
		c.call("POST", p+"/cancel?"+q, "", 400)
		c.call("POST", p+"/messages?"+q, `{"message":"late"}`, 400)
	}
	if d := c.call("GET", p, "", 200); d["runId"] != second || d["queuedMessages"] != float64(0) || d["waitingForAnswer"] != true {
		t.Fatal(d)
	}
	c.call("POST", p+"/messages?runId="+first, `{"message":"late"}`, 409)
	if d := c.call("POST", p+"/messages?runId="+second, `{"message":"followup"}`, 200); d["queued"] != true || d["runId"] != second {
		t.Fatal(d)
	}
	c.call("POST", p+"/cancel?runId="+second, "", 200)
	c.poll(p, second, "cancelled")
}

func TestSessionDatabaseAPIIdempotency(t *testing.T) {
	var calls atomic.Int32
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
	})
	p := c.newSession()
	submit := func(path, message string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/"+path+"/messages", strings.NewReader(fmt.Sprintf(`{"message":%q}`, message)))
		req.Header.Set("Authorization", "Bearer test")
		req.Header.Set("Idempotency-Key", "job-1")
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		return rec
	}
	results := make(chan *httptest.ResponseRecorder, 8)
	for range cap(results) {
		go func() { results <- submit(p, "job") }()
	}
	var id string
	for range cap(results) {
		rec := <-results
		if rec.Code == 409 {
			continue
		}
		var result struct {
			Data struct {
				RunID  string
				Queued bool
			}
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.Data.RunID == "" || result.Data.Queued || id != "" && id != result.Data.RunID {
			t.Fatalf("bad replay: %s", rec.Body.String())
		}
		id = result.Data.RunID
	}
	if id == "" {
		t.Fatal("no job accepted")
	}
	c.poll(p, id, "running")
	if rec := submit(p, "changed"); rec.Code != 409 {
		t.Fatal(rec.Body.String())
	}
	if rec := submit(p, "job"); rec.Code != 200 || !strings.Contains(rec.Body.String(), id) {
		t.Fatal(rec.Body.String())
	}
	if d := c.call("GET", p, "", 200); d["queuedMessages"] != float64(0) {
		t.Fatal(d)
	}
	c.call("POST", p+"/cancel?runId="+id, "", 200)
	c.poll(p, id, "cancelled")
	c.call("POST", p+"/release", "", 200)
	if rec := submit(p, "job"); rec.Code != 200 || !strings.Contains(rec.Body.String(), id) || calls.Load() != 1 {
		t.Fatal(rec.Body.String(), calls.Load())
	}
	c.call("GET", "sessions/%20/result", "", 400)
	// A copied session ID with trailing whitespace still loads the same
	// snapshot. Retrying it must use the same receipt and result, too.
	if rec := submit(p+"%20", "job"); rec.Code != 200 || !strings.Contains(rec.Body.String(), id) {
		t.Fatalf("retry lost the original run: %s", rec.Body.String())
	}
	if d := c.call("GET", p+"%20/result?runId="+id, "", 200); d["status"] != "cancelled" || calls.Load() != 1 {
		t.Fatal(d, calls.Load())
	}
	c.call("DELETE", p, "", 200)
	if rec := submit(p, "job"); rec.Code != 404 {
		t.Fatal(rec.Body.String())
	}
}

func TestSessionDatabaseAPIResultAfterRestart(t *testing.T) {
	var calls atomic.Int32
	const reply = "unified checkpoint reply"
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentTextReply(reply))
	})
	path := c.newSession()
	sid := strings.TrimPrefix(path, "sessions/")
	submit := func(h http.Handler, message string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/"+path+"/messages", strings.NewReader(fmt.Sprintf(`{"message":%q}`, message)))
		req.Header.Set("Authorization", "Bearer test")
		req.Header.Set("Idempotency-Key", "unified-1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return rec, payload
	}
	const input = "unified checkpoint input"
	rec, payload := submit(c.h, input)
	id := apiRequireOK(t, rec, payload)["runId"].(string)
	if got := c.poll(path, id, "done"); got["result"] != reply {
		t.Fatalf("initial result: %v", got)
	}
	c.call(http.MethodPost, path+"/release", "", 200)

	for _, old := range c.a.historyDiskPaths(sid) {
		if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("duplicate model history file %s: %v", old, err)
		}
	}
	if _, err := os.Stat(c.a.sessionSnapshotPath(sid)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected legacy session file: %v", err)
	}
	record, err := c.a.sessionDB.readRecord(sid)
	if err != nil || !strings.Contains(string(record.History), reply) {
		t.Fatal("missing SQLite checkpoint", err)
	}

	a := reopenRunTestApp(t, c.a)
	after := runTestClient{t, a, a.headlessHandler("test", c.sink), c.sink}
	if got := after.call(http.MethodGet, path+"/result?runId="+id, "", 200); got["status"] != "done" || got["result"] != reply {
		t.Fatalf("result after restart: %v", got)
	}
	messages := after.call(http.MethodGet, path+"/messages", "", 200)["messages"].([]any)
	var haveUser, haveReply bool
	for _, row := range messages {
		msg := row.(map[string]any)
		haveUser = haveUser || msg["role"] == "user" && msg["content"] == input
		haveReply = haveReply || msg["role"] == "assistant" && msg["content"] == reply
	}
	if !haveUser || !haveReply {
		t.Fatalf("history after restart: %v", messages)
	}
	rec, payload = submit(after.h, input)
	if replay := apiRequireOK(t, rec, payload); replay["runId"] != id || replay["queued"] != false {
		t.Fatalf("receipt after restart: %v", replay)
	}
	if rec, _ := submit(after.h, "changed"); rec.Code != http.StatusConflict || calls.Load() != 1 {
		t.Fatalf("changed replay: status=%d provider calls=%d", rec.Code, calls.Load())
	}
}

func TestHeadlessRunTimeout(t *testing.T) {
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("expired run called model") })
	c.a.runtime.runTimeout = time.Nanosecond
	p := c.newSession()
	c.call("POST", p+"/messages", `{"message":"test","timeoutSeconds":0}`, 400)
	id := c.send(p, `{"message":"test"}`)
	if d := c.poll(p, id, "error"); !strings.Contains(fmt.Sprint(d["error"]), "E_RUN_TIMEOUT") {
		t.Fatal(d)
	}
}

func TestHeadlessResultAfterDesktopContinuation(t *testing.T) {
	var calls atomic.Int32
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentTextReply(fmt.Sprintf("reply-%d", calls.Add(1))))
	})
	p := c.newSession()
	sid := strings.TrimPrefix(p, "sessions/")
	submit := func() string {
		req := httptest.NewRequest("POST", "/api/v1/"+p+"/messages", strings.NewReader(`{"message":"api turn"}`))
		req.Header.Set("Authorization", "Bearer test")
		req.Header.Set("Idempotency-Key", "first")
		rec := httptest.NewRecorder()
		c.h.ServeHTTP(rec, req)
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return apiRequireOK(t, rec, payload)["runId"].(string)
	}
	first := submit()
	c.poll(p, first, "done")
	second, err := c.a.StartChat(ChatRequest{SessionID: sid, Message: "desktop turn"})
	if err != nil {
		t.Fatal(err)
	}
	c.poll(p, second, "done")
	check := func(run, reply string) {
		t.Helper()
		c.call("POST", p+"/release", "", 200)
		if got := c.call("GET", p+"/result", "", 200); got["runId"] != run || got["result"] != reply {
			t.Fatal(got)
		}
	}
	check(second, "reply-2")
	// Model-side continuation does not append desktop presentation rows. Supply
	// the same complete transcript the desktop saves before selecting a question.
	if err := c.a.SaveSession(SessionSnapshot{ID: sid, Workspace: c.a.config.Workspace, Messages: []map[string]any{
		{"role": "user", "content": "api turn"}, {"role": "assistant", "content": "reply-1"},
		{"role": "user", "content": "desktop turn"}, {"role": "assistant", "content": "reply-2"},
	}}); err != nil {
		t.Fatal(err)
	}
	for i, turn := range []string{"desktop turn", "api turn"} {
		if _, err := c.a.TruncateSessionHistory(TruncateSessionHistoryRequest{SessionID: sid, UserTurnsFromEnd: 1, ExpectedContent: turn}); err != nil {
			t.Fatal(err)
		}
		check("", []string{"reply-1", ""}[i])
		c.call("GET", p+"/result?runId="+second, "", 409)
	}
	if id := submit(); id != first || calls.Load() != 2 {
		t.Fatalf("lost replay receipt: %s", id)
	}
}
