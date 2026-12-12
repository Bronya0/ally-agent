// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// TestMcpStreamableHTTPTransportRoundTrip drives the streamable-http transport
// against a real protocol server: handshake, tools/list and tools/call. The
// other transports already have end-to-end cases (stdio via a real subprocess,
// SSE via httptest); this one only had the network-fence check, which never
// reaches a tool.
func TestMcpStreamableHTTPTransportRoundTrip(t *testing.T) {
	t.Parallel()
	protocol := server.NewMCPServer("http-test", "1.0", server.WithToolCapabilities(true))
	protocol.AddTool(mcp.NewTool("echo", mcp.WithString("text")), func(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("http:" + request.GetString("text", "")), nil
	})
	endpoint := httptest.NewServer(server.NewStreamableHTTPServer(protocol))
	defer endpoint.Close()

	m := NewMcpManager(t.TempDir(), nil)
	defer m.Shutdown()
	m.SetNetworkConfigProvider(func() ConfigState {
		return ConfigState{AllowPrivateNetwork: boolPtr(true), ProxyMode: "off"}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	established, err := m.initializeMcpClient(ctx, "http-echo", McpServerConfig{URL: endpoint.URL + "/mcp", Transport: "streamable-http", StartupTimeoutSec: 2})
	if err != nil {
		t.Fatalf("initialize: %v", err)
	}
	defer established.client.Close()
	defer established.token.stop()

	names := make(map[string]bool, len(established.tools))
	for _, tool := range established.tools {
		names[tool.Name] = true
	}
	if !names["echo"] {
		t.Fatalf("tools/list missed echo: %+v", established.tools)
	}
	response, err := established.client.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{
		Name:      "echo",
		Arguments: map[string]any{"text": "hi"},
	}})
	if err != nil || response.IsError || mcpToolResultText(response) != "http:hi" {
		t.Fatalf("tools/call over streamable-http: %v / %+v", err, response)
	}
}
