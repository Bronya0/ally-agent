// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"net/http"
	"testing"
)

func TestDraftContextRefreshOnDesktopAndAPISettings(t *testing.T) {
	handler, app, token := newApiTestHandler(t)
	changes := 0
	app.events = apiSSHTestEventSink(func(name string, _ any) {
		if name == ContextChangedEvent {
			changes++
		}
	})
	draft := "draft-footer"
	before, ok := app.DraftContextBreakdown(draft, app.config.Workspace)
	if !ok {
		t.Fatal("new session was not eligible for a fresh preview")
	}
	const started = "already-started"
	app.buildSessionPrefixMessages(started, app.config, nil)
	old := app.GetContextBreakdown(started, "")

	cfg, err := app.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DisabledTools = []string{"command"}
	if err := app.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	desktop, ok := app.DraftContextBreakdown(draft, app.config.Workspace)
	if !ok || changes != 1 || desktop.ToolSchemas >= before.ToolSchemas {
		t.Fatalf("desktop save did not refresh unstarted preview: changed=%d, tools %d→%d", changes, before.ToolSchemas, desktop.ToolSchemas)
	}

	rec, data := apiRequest(t, handler, "PUT", "/api/v1/context/settings", token, `{"disabledTools":["command","fetch"]}`)
	apiRequireOK(t, rec, data)
	after, ok := app.DraftContextBreakdown(draft, app.config.Workspace)
	if !ok || changes != 2 || after.ToolSchemas >= desktop.ToolSchemas {
		t.Fatalf("API save did not refresh unstarted preview: changed=%d, tools %d→%d", changes, desktop.ToolSchemas, after.ToolSchemas)
	}
	rec, _ = apiRequest(t, handler, "PUT", "/api/v1/context/settings", token, `{"disabledTools":["unknown-tool"]}`)
	if rec.Code != http.StatusBadRequest || changes != 2 {
		t.Fatalf("failed save emitted a refresh: code=%d changes=%d", rec.Code, changes)
	}
	if _, eligible := app.DraftContextBreakdown(started, ""); eligible || app.GetContextBreakdown(started, "").ToolSchemas != old.ToolSchemas {
		t.Fatal("settings changed a started session")
	}
}
