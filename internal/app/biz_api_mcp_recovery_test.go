// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"net/http"
	"os"
	"testing"
)

func TestApiMcpReconnectInvalidConfigKeepsLiveManager(t *testing.T) {
	handler, app, token := newApiTestHandler(t)
	app.ctx = t.Context()
	const original = `{"mcpServers":{"kept":{"enabled":false}}}`
	if err := app.SaveMcpConfig(original); err != nil {
		t.Fatal(err)
	}
	if err := app.RestartMcpServers(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.activeMcpManager().Shutdown() })
	old := app.activeMcpManager()

	if err := os.WriteFile(app.mcpUserConfigPath(), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	rec, _ := apiRequest(t, handler, "POST", "/api/v1/mcp/reconnect", token, "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("invalid reconnect: %s", rec.Body)
	}
	if current := app.activeMcpManager(); current != old || len(current.GetServerStatuses()) != 1 {
		t.Fatal("failed reconnect discarded the live manager")
	}

	if err := app.SaveMcpConfig(original); err != nil {
		t.Fatal(err)
	}
	rec, payload := apiRequest(t, handler, "POST", "/api/v1/mcp/reconnect", token, "")
	if result := apiRequireOK(t, rec, payload); result["reconnected"] != true || app.activeMcpManager() == old {
		t.Fatalf("valid reconnect did not replace manager: %v", result)
	}
}

func TestApiMcpToolAvailabilityFollowsExecutor(t *testing.T) {
	handler, app, token := newApiTestHandler(t)
	manager := NewMcpManager("", nil)
	t.Cleanup(manager.Shutdown)
	app.mcpManager = manager
	manager.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", ToolDefs: []McpDiscoveredTool{
		{ServerName: "demo", Name: "lookup"},
	}}
	check := func(want bool) {
		t.Helper()
		rec, payload := apiRequest(t, handler, "GET", "/api/v1/tools", token, "")
		result := apiRequireOK(t, rec, payload)
		for _, raw := range result["tools"].([]any) {
			tool := raw.(map[string]any)
			if tool["server"] == "demo" {
				if tool["enabled"] != want || (tool["availabilityReason"] != nil) == want {
					t.Fatalf("unexpected MCP availability: %v", tool)
				}
				if statuses := manager.GetServerStatuses(); statuses[0]["status"] != "connected" {
					t.Fatal("availability reporting changed the server connection")
				}
				return
			}
		}
		t.Fatal("MCP tool missing from inventory")
	}
	check(true)
	app.config.DisabledTools = []string{"ToolExec"}
	check(false)
}

func TestApiMcpLegacyConfigWriteFailureIsServerError(t *testing.T) {
	handler, app, token := newApiTestHandler(t)
	if err := os.MkdirAll(app.mcpUserConfigPath(), 0700); err != nil {
		t.Fatal(err)
	}
	rec, _ := apiRequest(t, handler, "PUT", "/api/v1/mcp/config", token, `{"config":"{\"mcpServers\":{}}"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("valid config could not be written: got %d: %s", rec.Code, rec.Body)
	}
}
