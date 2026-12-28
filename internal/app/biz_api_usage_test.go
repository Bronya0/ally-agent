// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"net/http"
	"testing"
)

func TestAPISessionUsageByRunAndPersistence(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: "s1", Workspace: a.config.Workspace}); err != nil {
		t.Fatal(err)
	}
	usage := &modelUsage{PromptTokens: 100, CompletionTokens: 20, CacheHitTokens: 70, CacheMissTokens: 30, CacheWriteTokens: 10}
	a.recordLLMUsageContext(withUsageIdentity(context.Background(), "s1", "r1"), "m", a.config.Workspace, usage, 0)
	a.recordSubagentUsage(withUsageIdentity(context.Background(), "s1", "r1"), &SubagentRun{SessionID: "s1"}, "m", a.config.Workspace, &modelStreamResult{Usage: usage})
	a.recordLLMUsageContext(withUsageIdentity(context.Background(), "s1", "r2"), "m", a.config.Workspace, usage, 0)
	a.recordLLMUsageContext(withUsageIdentity(context.Background(), "s2", "r1"), "m", a.config.Workspace, usage, 0)
	a.recordLLMUsageContext(withUsageIdentity(context.Background(), "s1", ""), "m", a.config.Workspace, usage, 0)
	a.recordLLMUsageContext(context.Background(), "m", a.config.Workspace, usage, 0) // legacy/unattributed
	h := a.apiMux()
	check := func() {
		t.Helper()
		rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/s1/usage?runId=r1", "", "")
		data := apiRequireOK(t, rec, payload)
		session := data["sessionUsage"].(map[string]any)
		run := data["runUsage"].(map[string]any)
		if session["inputTokens"] != float64(400) || session["outputTokens"] != float64(80) || session["requests"] != float64(4) || run["inputTokens"] != float64(200) || run["outputTokens"] != float64(40) || run["cacheHitTokens"] != float64(140) || run["cacheMissTokens"] != float64(60) || run["cacheWriteTokens"] != float64(20) || data["context"] == nil {
			t.Fatalf("unexpected usage: %v", data)
		}
	}
	check()
	a.stats.flush()
	loaded := newStatsRecorder(a.stats.storageDir)
	loaded.load()
	a.stats = loaded
	check()
	rec, _ := apiRequest(t, h, "GET", "/api/v1/sessions/s1/usage?runId=", "", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty run: %d", rec.Code)
	}
	rec, _ = apiRequest(t, h, "GET", "/api/v1/sessions/missing/usage", "", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing session: %d", rec.Code)
	}
}
