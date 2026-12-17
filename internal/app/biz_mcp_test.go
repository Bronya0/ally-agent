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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	openai "github.com/sashabaranov/go-openai"
)

func TestMcpImportRejectsLossyOrEmptyInput(t *testing.T) {
	for _, raw := range []string{"\ufeff ", "null", `{"mcpServers":{"fixture":null}}`, `{"mcpServers":{"fixture":{"command":"tool","args":[null]}}}`} {
		if err := ValidateMcpImport(raw); err == nil {
			t.Fatalf("invalid import %q would overwrite the current MCP editor", raw)
		}
	}
	for _, raw := range []string{`{"mcpServers":null}`, "\ufeff" + `{"mcpServers":{"fixture":{"command":"tool","extra":"custom"}}}`} {
		if err := ValidateMcpImport(raw); err != nil {
			t.Fatalf("valid MCP import %q rejected: %v", raw, err)
		}
	}
}

func TestMcpStructuredResultPreservesWireInteger(t *testing.T) {
	const payload = `{"id":9007199254740993}`
	var result mcp.CallToolResult
	if err := json.Unmarshal([]byte(`{"structuredContent":`+payload+`}`), &result); err != nil {
		t.Fatal(err)
	}
	if got := mcpToolResultText(&result); got != "structured output: "+payload {
		t.Fatalf("structured result changed the ID: %q", got)
	}
	result.Content = []mcp.Content{mcp.NewTextContent(payload)}
	if got := mcpToolResultText(&result); got != payload {
		t.Fatalf("matching structured and text results were not deduplicated: %q", got)
	}
}

func TestMcpTransportName(t *testing.T) {
	tests := []struct {
		cfg  McpServerConfig
		want string
	}{
		{cfg: McpServerConfig{Command: "npx"}, want: "stdio"},
		{cfg: McpServerConfig{Transport: "sse", URL: "https://example.com/sse"}, want: "sse"},
		{cfg: McpServerConfig{URL: "https://example.com/mcp"}, want: "streamable-http"},
		{cfg: McpServerConfig{Transport: "http", URL: "https://example.com/mcp"}, want: "streamable-http"},
	}
	for _, tt := range tests {
		if got := mcpTransportName(tt.cfg); got != tt.want {
			t.Fatalf("mcpTransportName(%#v) = %q, want %q", tt.cfg, got, tt.want)
		}
	}
}

func TestLoadConfigsKeepsDisabledServersAndWarnsOnBrokenJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, home, ".ally_agent/mcp.json", `{
  "mcpServers": {
    "disabled": { "enabled": false, "url": "https://example.com/disabled" },
    "enabled": { "enabled": true, "url": "https://example.com/enabled" }
  }
}`)

	manager := NewMcpManager(t.TempDir(), nil)
	configs, err := manager.LoadConfigs()
	if err != nil {
		t.Fatal(err)
	}
	// Disabled servers must stay in the load result so the status list can
	// show configured-but-off entries.
	if _, ok := configs["disabled"]; !ok {
		t.Fatal("disabled MCP server must stay visible in LoadConfigs")
	}
	if _, ok := configs["enabled"]; !ok {
		t.Fatal("enabled MCP server should be loaded")
	}

	// A broken mcp.json must surface a warning instead of silently unloading
	// every server.
	writeTestFile(t, home, ".ally_agent/mcp.json", `{ broken json`)
	var warnings []string
	manager.SetWarningHandler(func(message string) { warnings = append(warnings, message) })
	if _, err := manager.LoadConfigs(); err == nil {
		t.Fatal("broken config must fail without replacing the last valid snapshot")
	}
	if len(manager.configSnapshot) != 2 {
		t.Fatal("invalid load replaced valid snapshot")
	}
	if len(warnings) == 0 {
		t.Fatal("broken mcp.json must produce a warning")
	}
}

func TestStartAllRegistersDisabledServersWithoutConnecting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, home, ".ally_agent/mcp.json", `{
  "mcpServers": {
    "off": { "enabled": false, "url": "https://example.com/off" }
  }
}`)

	manager := NewMcpManager(t.TempDir(), nil)
	if err := manager.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	statuses := manager.GetServerStatuses()
	if len(statuses) != 1 {
		t.Fatalf("expected exactly one server status, got %+v", statuses)
	}
	if statuses[0]["status"] != "disabled" {
		t.Fatalf("disabled server must be registered as disabled, got %+v", statuses[0])
	}
}

func TestMcpToolFunctionNameIsSafeForChineseServerNames(t *testing.T) {
	name := mcpToolFunctionName("知乎全网搜索", "search")
	// 中文字符不进函数名：base 清洗后为空，兜底成 "mcp"，可读性由注入描述里的
	// [serverName] 前缀补足；唯一性靠 sha256 后缀保证。
	if !strings.HasPrefix(name, "mcp__mcp_") {
		t.Fatalf("unexpected function name prefix: %s", name)
	}
	if len(name) > 64 {
		t.Fatalf("function name too long: %d %s", len(name), name)
	}
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		t.Fatalf("function name contains invalid rune %q in %s", r, name)
	}
	// 清洗后同形的不同原始值（"知乎搜索" / "知乎全网搜索"）靠哈希后缀区分。
	if mcpToolFunctionName("知乎搜索", "search") == mcpToolFunctionName("知乎全网搜索", "search") {
		t.Fatal("distinct raw names must not collide after sanitization")
	}
}

func TestGetServerStatusesIsSortedByServerName(t *testing.T) {
	manager := NewMcpManager(t.TempDir(), nil)
	manager.clients = map[string]*McpClientHandle{
		"bravo": {ServerName: "bravo", Status: "disabled"},
		"alpha": {ServerName: "alpha", Status: "disabled"},
	}
	statuses := manager.GetServerStatuses()
	if len(statuses) != 2 {
		t.Fatalf("expected 2 statuses, got %d", len(statuses))
	}
	if statuses[0]["name"] != "alpha" || statuses[1]["name"] != "bravo" {
		t.Fatalf("server statuses must be sorted by name, got %v / %v", statuses[0]["name"], statuses[1]["name"])
	}
}

// 状态面板的描述截断按字符数而不是字节数：中文等多字节字符从中间切开会产生
// 非法 UTF-8，序列化后前端看到的是 replacement char 乱码。
func TestGetServerStatusesTruncatesDescriptionByRune(t *testing.T) {
	manager := NewMcpManager(t.TempDir(), nil)
	manager.clients = map[string]*McpClientHandle{
		"a": {
			ServerName: "a",
			Config:     McpServerConfig{Command: "x"},
			Status:     "connected",
			ToolDefs: []McpDiscoveredTool{{
				ServerName:   "a",
				Name:         "t",
				FunctionName: "mcp__a__t",
				Description:  strings.Repeat("汉", mcpStatusToolDescriptionLimit+5),
			}},
		},
	}
	statuses := manager.GetServerStatuses()
	tools := statuses[0]["tools"].([]map[string]any)
	description := tools[0]["description"].(string)
	if !utf8.ValidString(description) {
		t.Fatal("truncated description must stay valid UTF-8")
	}
	if !strings.HasSuffix(description, "…") {
		t.Fatalf("truncated description must end with an ellipsis, got %q", description)
	}
	if got := len([]rune(description)); got != mcpStatusToolDescriptionLimit+1 {
		t.Fatalf("truncated description must keep %d runes plus the ellipsis, got %d", mcpStatusToolDescriptionLimit+1, got)
	}
}

func TestCloneToolsDeepCopiesSchema(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path": map[string]any{"type": "string"},
		},
		"required": []any{"path"},
	}
	tools := []openai.Tool{
		{Type: "function", Function: &openai.FunctionDefinition{Name: "t", Parameters: schema}},
	}
	cloned := cloneTools(tools)
	props := cloned[0].Function.Parameters.(map[string]any)["properties"].(map[string]any)
	props["path"].(map[string]any)["type"] = "number"
	if schema["properties"].(map[string]any)["path"].(map[string]any)["type"] != "string" {
		t.Fatal("cloneTools must deep-copy nested schema nodes")
	}
	required := cloned[0].Function.Parameters.(map[string]any)["required"].([]any)
	required[0] = "mutated"
	if schema["required"].([]any)[0] != "path" {
		t.Fatal("cloneTools must deep-copy nested slices")
	}
}

func TestGetAllToolsReturnsDeterministicOrder(t *testing.T) {
	manager := NewMcpManager(t.TempDir(), nil)
	manager.clients = map[string]*McpClientHandle{
		"z-server": {
			Status: "connected",
			ToolDefs: []McpDiscoveredTool{
				{ServerName: "z-server", Name: "beta", FunctionName: "mcp__z__beta"},
				{ServerName: "z-server", Name: "alpha", FunctionName: "mcp__z__alpha"},
			},
		},
		"a-server": {
			Status:   "connected",
			ToolDefs: []McpDiscoveredTool{{ServerName: "a-server", Name: "search", FunctionName: "mcp__a__search"}},
		},
	}

	tools := manager.GetAllTools()
	got := make([]string, 0, len(tools))
	for _, tool := range tools {
		got = append(got, tool.ServerName+"/"+tool.Name)
	}
	want := []string{"a-server/search", "z-server/alpha", "z-server/beta"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected MCP tool order: got %v want %v", got, want)
	}
}

// connectOne 的拨号锁内核对：已有 connected/connecting 的 handle 时直接放弃，
// 绝不覆盖——并发 ReconcileConfigs 为同一台服务端各排一次拨号时，输的那次若
// 照常覆盖 handle，会把刚建好的连接整个换掉、其 client 永远无人 Close（stdio
// 即孤儿子进程）。
func TestConnectOneDoesNotClobberLiveConnection(t *testing.T) {
	manager := NewMcpManager(t.TempDir(), func() {})
	sentinel := &client.Client{}
	// 早退只在配置相同时成立（配置不同必须走替换路径，见下一个测试），所以
	// 两个场景的 cfg 都与 handle 的配置对齐，确保不会真的拨号。
	original := &McpClientHandle{
		ServerName: "a",
		Config:     McpServerConfig{Command: "x"},
		Status:     "connected",
		Client:     sentinel,
		ToolDefs:   []McpDiscoveredTool{{ServerName: "a", Name: "t", FunctionName: "mcp__a__t"}},
	}
	manager.clients["a"] = original

	manager.connectOne(context.Background(), "a", McpServerConfig{Command: "x"})

	manager.mu.RLock()
	current := manager.clients["a"]
	manager.mu.RUnlock()
	if current != original || current.Status != "connected" || current.Client != sentinel {
		t.Fatalf("a live connection must not be clobbered by a concurrent dial, got %#v", current)
	}

	// 拨号在飞（connecting）同理：不能叠第二次拨号。
	inFlight := &McpClientHandle{ServerName: "a", Config: McpServerConfig{Command: "x"}, Status: "connecting"}
	manager.clients["a"] = inFlight
	manager.connectOne(context.Background(), "a", McpServerConfig{Command: "x"})
	manager.mu.RLock()
	current = manager.clients["a"]
	manager.mu.RUnlock()
	if current != inFlight {
		t.Fatalf("an in-flight dial must not be superseded, got %#v", current)
	}
}

// 竞态回归：failed 重试的旧配置拨号可能在 ReconcileConfigs 删掉记录之后才拿
// 到拨号锁，把旧配置的 handle 写回并提交成功；随后带着新配置的拨号不能因
// status==connected 早退，否则用户刚保存的新配置被静默顶掉，旧配置一直跑到
// 下次保存。配置不同必须走整体换记录路径：旧 client 被 Close、ToolDefs 继承、
// 新配置的连接提交成功。
func TestConnectOneReplacesStaleConfigConnection(t *testing.T) {
	t.Parallel()
	python := mcpTestPython(t)
	script := filepath.Join(t.TempDir(), "server.py")
	if err := os.WriteFile(script, []byte(mcpStdioTestServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(t.TempDir(), func() {})
	defer manager.Shutdown()

	oldCfg := McpServerConfig{Command: python, Args: []string{script}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manager.connectOne(ctx, "echo", oldCfg)
	manager.mu.RLock()
	stale := manager.clients["echo"]
	manager.mu.RUnlock()
	if stale == nil || stale.Status != "connected" {
		t.Fatalf("旧配置应先真实连上，got %#v", stale)
	}

	// 与旧配置只差一个 env 标记：相等性判定必须认出"不同"，服务端本身不受影响。
	newCfg := McpServerConfig{Command: python, Args: []string{script}, Env: map[string]string{"ALLY_MCP_TEST_REPLACED": "1"}}
	manager.connectOne(ctx, "echo", newCfg)

	manager.mu.RLock()
	current := manager.clients["echo"]
	manager.mu.RUnlock()
	if current == stale {
		t.Fatal("配置不同的已连接记录必须被替换，不能因 status==connected 早退")
	}
	if current.Status != "connected" {
		t.Fatalf("替换后应按新配置连上，got status %q error %q", current.Status, current.Error)
	}
	if !mcpServerConfigEqual(current.Config, newCfg) {
		t.Fatalf("提交的必须是新配置，got %#v", current.Config)
	}
	if len(current.ToolDefs) == 0 {
		t.Fatal("替换路径必须保住工具清单（继承或重拉），注入视图不能出现空洞")
	}
}

// 竞态回归：旧配置的拨号拿到锁时，若已有一个更新的 LoadConfigs 快照取代了它
// 携带的配置（用户新保存的拨号已经赢下连接），必须就地放弃——否则它会走"配置
// 不同就整体换记录"的路径，把用户刚保存的新配置整个顶掉，直到下次保存。
func TestConnectOneAbandonsSupersededConfig(t *testing.T) {
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(configFile, []byte(
		`{"mcpServers":{"echo":{"command":"new-server","env":{"MARK":"new"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(t.TempDir(), func() {})
	manager.configPaths = []string{configFile}
	if _, err := manager.LoadConfigs(); err != nil {
		t.Fatal(err)
	}

	// 新配置拨号已赢的形态：connected 记录挂着新配置。
	newCfg := McpServerConfig{Command: "new-server", Env: map[string]string{"MARK": "new"}}
	sentinel := &client.Client{}
	current := &McpClientHandle{
		ServerName: "echo",
		Config:     newCfg,
		Status:     "connected",
		Client:     sentinel,
		ToolDefs:   []McpDiscoveredTool{{ServerName: "echo", Name: "t", FunctionName: "mcp__echo__t"}},
	}
	manager.clients["echo"] = current

	// 迟到的旧配置拨号：配置已被快照取代，必须放弃，不得触碰新配置的连接。
	manager.connectOne(context.Background(), "echo", McpServerConfig{Command: "old-server"})

	manager.mu.RLock()
	after := manager.clients["echo"]
	manager.mu.RUnlock()
	if after != current || after.Status != "connected" || after.Client != sentinel {
		t.Fatalf("superseded dial must abandon without touching the newer connection, got %#v", after)
	}
}

// Shutdown 之后的在飞拨号不得把连接提交进无人引用的旧 manager：stdio 子进程与
// 传输 goroutine 会一直悬到进程退出。
func TestConnectOneAfterShutdownIsIgnored(t *testing.T) {
	python := mcpTestPython(t)
	script := filepath.Join(t.TempDir(), "server.py")
	if err := os.WriteFile(script, []byte(mcpStdioTestServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := McpServerConfig{Command: python, Args: []string{script}}
	raw, err := json.Marshal(McpServersConfig{McpServers: map[string]McpServerConfig{"echo": cfg}})
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(configFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(t.TempDir(), func() {})
	manager.configPaths = []string{configFile}
	if _, err := manager.LoadConfigs(); err != nil {
		t.Fatal(err)
	}
	manager.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manager.connectOne(ctx, "echo", cfg)

	manager.mu.RLock()
	_, live := manager.clients["echo"]
	manager.mu.RUnlock()
	if live {
		t.Fatal("shutdown 之后的拨号不得再登记连接")
	}
}

func TestMcpManagerReconcileKeepsUnchangedServers(t *testing.T) {
	enabled := true
	disabled := false
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(configFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"mcpServers":{
		"a":{"command":"x","enabled":true},
		"b":{"command":"y","enabled":false}
	}}`)
	manager := NewMcpManager(t.TempDir(), func() {})
	manager.configPaths = []string{configFile}
	// Simulated running state: a connected with the same config, b disabled
	// with the same config, and a leftover server "old" whose config entry is
	// gone. Handles carry no real clients so nothing external is touched.
	manager.clients["a"] = &McpClientHandle{ServerName: "a", Config: McpServerConfig{Command: "x", Enabled: &enabled}, Status: "connected"}
	bHandle := &McpClientHandle{ServerName: "b", Config: McpServerConfig{Command: "y", Enabled: &disabled}, Status: "disabled"}
	manager.clients["b"] = bHandle
	manager.clients["old"] = &McpClientHandle{ServerName: "old", Status: "connected"}
	manager.clients["old"].ToolDefs = []McpDiscoveredTool{{ServerName: "old", Name: "tool"}}

	changed, err := manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("only the removed server should change state, got %d", changed)
	}
	if _, exists := manager.clients["old"]; exists {
		t.Fatal("removed server must be disconnected")
	}
	if _, err := manager.registeredToolLocked("old", "tool"); err == nil {
		t.Fatal("removed server's tool lookup must be dropped")
	}
	if manager.clients["b"] != bHandle {
		t.Fatal("unchanged server must keep its handle without teardown")
	}
	if manager.clients["a"] == nil || manager.clients["a"].Status != "connected" {
		t.Fatalf("unchanged server must keep its live handle, got %#v", manager.clients["a"])
	}

	// Change a to disabled and add c (disabled): both register disabled
	// handles without any connection attempt; b stays untouched.
	write(`{"mcpServers":{
		"a":{"command":"x","enabled":false},
		"b":{"command":"y","enabled":false},
		"c":{"command":"z","enabled":false}
	}}`)
	changed, err = manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 2 {
		t.Fatalf("a (changed) and c (added) should change state, got %d", changed)
	}
	if manager.clients["a"] == nil || manager.clients["a"].Status != "disabled" {
		t.Fatalf("changed server should re-register as disabled, got %#v", manager.clients["a"])
	}
	if manager.clients["b"] != bHandle {
		t.Fatal("untouched server must keep its handle across reconciles")
	}
	if manager.clients["c"] == nil || manager.clients["c"].Status != "disabled" {
		t.Fatalf("added disabled server should register a disabled handle, got %#v", manager.clients["c"])
	}
}

func TestMcpServerConfigEqualNormalizesEnabledFlag(t *testing.T) {
	enabled := true
	a := McpServerConfig{Command: "x"}
	b := McpServerConfig{Command: "x", Enabled: &enabled}
	if !mcpServerConfigEqual(a, b) {
		t.Fatal("omitted enabled must equal explicit enabled:true")
	}
	off := false
	if mcpServerConfigEqual(a, McpServerConfig{Command: "x", Enabled: &off}) {
		t.Fatal("omitted enabled must differ from explicit enabled:false")
	}
	if mcpServerConfigEqual(McpServerConfig{Command: "x"}, McpServerConfig{Command: "y"}) {
		t.Fatal("different commands must not be equal")
	}
}

func TestMcpServerConfigEqualEditorRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name       string
		before     McpServerConfig
		after      McpServerConfig
		equivalent bool
	}{
		{"inferred stdio", McpServerConfig{Command: "uvx"}, McpServerConfig{Command: "uvx", Transport: "stdio"}, true},
		{"inferred HTTP", McpServerConfig{URL: "https://example.invalid/mcp", Headers: map[string]string{}}, McpServerConfig{Transport: "http", URL: "https://example.invalid/mcp"}, true},
		{"HTTP alias", McpServerConfig{Transport: "rest", URL: "https://example.invalid/mcp"}, McpServerConfig{Transport: "http", URL: "https://example.invalid/mcp"}, true},
		{"empty args and environment", McpServerConfig{Command: "uvx", Args: []string{}, Env: map[string]string{}}, McpServerConfig{Command: "uvx", DisabledTools: []string{"write_file"}}, true},
		{"actual transport change", McpServerConfig{Transport: "sse", URL: "https://example.invalid/mcp"}, McpServerConfig{Transport: "http", URL: "https://example.invalid/mcp"}, false},
		{"actual argument change", McpServerConfig{Command: "uvx", Args: []string{" a ", ""}}, McpServerConfig{Command: "uvx", Args: []string{"a", ""}}, false},
		{"empty argument is not absent", McpServerConfig{Command: "uvx", Args: []string{""}}, McpServerConfig{Command: "uvx"}, false},
		{"actual environment change", McpServerConfig{Command: "uvx", Env: map[string]string{"MODE": "v1"}}, McpServerConfig{Command: "uvx", Env: map[string]string{"MODE": "v2"}}, false},
		{"actual header change", McpServerConfig{Transport: "http", Headers: map[string]string{"X-Mode": "v1"}}, McpServerConfig{Transport: "http", Headers: map[string]string{"X-Mode": "v2"}}, false},
		{"actual timeout change", McpServerConfig{Command: "uvx", ToolTimeoutSec: 1}, McpServerConfig{Command: "uvx", ToolTimeoutSec: 2}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := mcpServerConfigEqual(test.before, test.after); got != test.equivalent {
				t.Fatalf("mcpServerConfigEqual = %v, want %v", got, test.equivalent)
			}
		})
	}
}

// disabledTools 只影响注入过滤：相等性比较必须忽略它，否则勾选一个工具
// 就会触发 reconcile 断开重连（stdio 场景重启子进程）。
func TestMcpServerConfigEqualIgnoresDisabledTools(t *testing.T) {
	base := McpServerConfig{Command: "x"}
	withList := McpServerConfig{Command: "x", DisabledTools: []string{"write_file"}}
	if !mcpServerConfigEqual(base, withList) {
		t.Fatal("disabledTools change must not count as a connection-relevant config change")
	}
	if !mcpServerConfigEqual(
		McpServerConfig{Command: "x", DisabledTools: []string{"a", "b"}},
		McpServerConfig{Command: "x", DisabledTools: []string{"b"}},
	) {
		t.Fatal("different disabledTools must stay equal for connection semantics")
	}
}

// 目录、状态面板与勾选清单必须对同一条黑名单给出一致的答案：黑名单里的工具不
// 进目录（模型看不到也调不到），断连服务端已发现的工具仍留在目录里（会话冻结
// 后不能凭空消失），清单视图则一律全量可见，好让用户能取消勾选。
func TestMcpRegistryViewsRespectBlacklistAndStatus(t *testing.T) {
	manager := NewMcpManager(t.TempDir(), nil)
	manager.clients = map[string]*McpClientHandle{
		"fs": {
			ServerName: "fs",
			Status:     "connected",
			Config:     McpServerConfig{Command: "x", DisabledTools: []string{" write_file ", "", "write_file"}},
			ToolDefs: []McpDiscoveredTool{
				{ServerName: "fs", Name: "read_file", FunctionName: "mcp__fs__read_file"},
				{ServerName: "fs", Name: "write_file", FunctionName: "mcp__fs__write_file"},
			},
		},
		// 远端断流后的形态：清单保留，状态 failed——工具必须仍在模型视图里，
		// 否则冻结的会话工具集从此缺它，模型再也调不到，只能重启应用。
		"dead": {
			ServerName: "dead",
			Status:     "failed",
			Error:      "MCP connection lost: stream error: stream ID 1; INTERNAL_ERROR; received from peer",
			ToolDefs:   []McpDiscoveredTool{{ServerName: "dead", Name: "search", FunctionName: "mcp__dead__search"}},
		},
	}
	// disabled server: 全部工具都不注入也不出现在任一视图
	manager.clients["off"] = &McpClientHandle{ServerName: "off", Status: "disabled"}

	statuses := manager.GetServerStatuses()
	if len(statuses) != 3 || statuses[0]["toolCount"] != 1 || statuses[0]["enabledToolCount"] != 1 ||
		statuses[1]["toolCount"] != 2 || statuses[1]["enabledToolCount"] != 1 ||
		statuses[2]["enabledToolCount"] != 0 {
		t.Fatalf("server status counts must match the MCP registry: %#v", statuses)
	}
	all := manager.GetAllTools()
	if len(all) != 3 {
		t.Fatalf("inventory view must stay all-visible, got %#v", all)
	}
	if !manager.IsToolDisabled("fs", "write_file") || manager.IsToolDisabled("fs", "read_file") {
		t.Fatal("IsToolDisabled must match the normalized blacklist only")
	}
	if manager.IsToolDisabled("unknown-server", "anything") {
		t.Fatal("unknown server tools default to enabled")
	}
}

// reconcile 兼容语义：勾选变化原地生效（连接保持、handle 指针不变）；
// 新增 disabledTools 条目不影响 changed 计数以外的语义。
func TestReconcileConfigsAppliesDisabledToolsInPlace(t *testing.T) {
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(configFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"mcpServers":{"a":{"command":"x"}}}`)
	manager := NewMcpManager(t.TempDir(), func() {})
	manager.configPaths = []string{configFile}
	handle := &McpClientHandle{ServerName: "a", Config: McpServerConfig{Command: "x"}, Status: "connected"}
	manager.clients["a"] = handle

	write(`{"mcpServers":{"a":{"command":"x","disabledTools":["write_file"]}}}`)
	changed, err := manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("in-place tool toggle should count as touched, got %d", changed)
	}
	if manager.clients["a"] != handle || handle.Status != "connected" {
		t.Fatal("tool-only change must keep the live handle without reconnect")
	}
	if !manager.IsToolDisabled("a", "write_file") {
		t.Fatalf("handle config must carry the new blacklist, got %#v", handle.Config)
	}

	// 未勾选的服务器再次 reconcile：无变化时不 touch。
	changed, err = manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 0 {
		t.Fatalf("reconciling an unchanged config must be a no-op, got %d", changed)
	}
}

// reconcile 对新增/变更服务端的拨号放后台（与 failed 重试同一理由：一次失败
// 拨号最长可到分钟级，不能把面板的"保存"拖住）：调用立即返回，状态随后经
// notifyChange 异步推进到 connected。
func TestReconcileConnectsChangedServersInBackground(t *testing.T) {
	t.Parallel()
	python := mcpTestPython(t)
	script := filepath.Join(t.TempDir(), "server.py")
	if err := os.WriteFile(script, []byte(mcpStdioTestServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	newCfg := McpServerConfig{Command: python, Args: []string{script}}
	raw, err := json.Marshal(McpServersConfig{McpServers: map[string]McpServerConfig{"a": newCfg}})
	if err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(configFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(t.TempDir(), func() {})
	defer manager.Shutdown()
	manager.configPaths = []string{configFile}
	// 运行态里 a 还挂着旧配置的记录（无 client）：保存后的 reconcile 应判定
	// stale、把拨号排到后台并立刻返回。
	manager.clients["a"] = &McpClientHandle{ServerName: "a", Config: McpServerConfig{Command: "old"}, Status: "connected"}

	start := time.Now()
	changed, err := manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("changed server should count as touched, got %d", changed)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("reconcile must return before the dial finishes, took %s", elapsed)
	}
	waitForMcpHandleStatus(t, manager, "a", "connected")
	manager.mu.RLock()
	handle := manager.clients["a"]
	manager.mu.RUnlock()
	if !mcpServerConfigEqual(handle.Config, newCfg) {
		t.Fatalf("后台拨号必须按新配置连接，got %#v", handle.Config)
	}
}

func TestCallToolDoesNotRetryToolLevelError(t *testing.T) {
	// 工具自己回的错误文案里带 "connection refused"（下游连不上，很常见）时
	// 绝不能重连：旧实现会杀掉并重启整个 MCP 服务端、再把工具跑第二遍。
	var calls atomic.Int64
	mcpServer := server.NewMCPServer("test-server", "1.0.0", server.WithToolCapabilities(true))
	mcpServer.AddTool(mcp.NewTool("flaky"), func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		return mcp.NewToolResultError("downstream write failed: connection refused"), nil
	})

	mcpClient, err := client.NewInProcessClient(mcpServer)
	if err != nil {
		t.Fatalf("in-process client: %v", err)
	}
	defer mcpClient.Close()
	if err := mcpClient.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	initRequest := mcp.InitializeRequest{}
	initRequest.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initRequest.Params.ClientInfo = mcp.Implementation{Name: "ally-test", Version: "1.0.0"}
	if _, err := mcpClient.Initialize(context.Background(), initRequest); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	manager := NewMcpManager("", nil)
	handle := &McpClientHandle{ServerName: "srv", Client: mcpClient, Status: "connected", token: &mcpConnToken{}}
	manager.clients["srv"] = handle
	handle.ToolDefs, err = listMcpTools(t.Context(), "srv", mcpClient)
	if err != nil {
		t.Fatal(err)
	}

	_, err = manager.CallTool(context.Background(), "srv", "flaky", map[string]any{})
	if err == nil {
		t.Fatal("the tool's isError result must surface as an error")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("the server's error text must reach the caller, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("the tool must run exactly once, ran %d times", got)
	}
	if handle.Status != "connected" || handle.Client != mcpClient {
		t.Fatalf("handle must stay untouched, got %+v", handle)
	}
}

func TestHandleConnectionLostRequiresCurrentConnection(t *testing.T) {
	manager := NewMcpManager("", nil)
	token := &mcpConnToken{}
	handle := &McpClientHandle{
		ServerName: "srv",
		Status:     "connected",
		token:      token,
		ToolDefs:   []McpDiscoveredTool{{ServerName: "srv", Name: "t"}},
	}
	manager.clients["srv"] = handle

	// 旧连接（token 已被新连接替换）的死亡报告不能打翻当前这条。
	manager.handleConnectionLost("srv", &mcpConnToken{}, "stale process exited")
	if handle.Status != "connected" {
		t.Fatalf("stale token must not flip the live handle, got %q", handle.Status)
	}

	// 重连中（状态已改成 connecting）也是同一种"正常关闭"，不能当成故障。
	handle.Status = "connecting"
	manager.handleConnectionLost("srv", token, "expected close")
	if handle.Status != "connecting" || handle.Error != "" {
		t.Fatalf("a reconnect in flight must not be reported as a failure, got %q/%q", handle.Status, handle.Error)
	}

	// 当前连接的意外退出：翻 failed，工具清单保留——失败服务端的工具照常注入，
	// 但下一次调用要靠它把连接救回来。
	handle.Status = "connected"
	manager.handleConnectionLost("srv", token, "MCP server process exited (exit status 1)")
	if handle.Status != "failed" || !strings.Contains(handle.Error, "exit status 1") {
		t.Fatalf("unexpected loss must be recorded, got %q/%q", handle.Status, handle.Error)
	}
	if len(handle.ToolDefs) != 1 {
		t.Fatal("tool defs must survive so the next call can heal the connection")
	}
}

func TestMcpStdioDir(t *testing.T) {
	root := t.TempDir()
	cases := []struct {
		name    string
		workDir string
		cwd     string
		want    string
	}{
		{"默认用工作区根", root, "", root},
		{"相对 cwd 相对工作区根解析", root, "sub/dir", filepath.Join(root, "sub", "dir")},
		{"相对 cwd 保留绝对工作区根的末尾空格", root + " ", "sub/dir", filepath.Join(root+" ", "sub", "dir")},
		{"绝对 cwd 原样使用", root, "/opt/mcp", "/opt/mcp"},
		{"没有工作区根且没写 cwd 时不设目录", "", "", ""},
		{"没有工作区根时绝对 cwd 仍可用", "", "/opt/mcp", "/opt/mcp"},
	}
	for _, tc := range cases {
		manager := NewMcpManager(tc.workDir, nil)
		if got := manager.mcpStdioDir(McpServerConfig{Cwd: tc.cwd}); got != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestMcpTimeoutResolution(t *testing.T) {
	if got := mcpStartupTimeout(McpServerConfig{}); got != mcpDefaultStartupTimeout {
		t.Fatalf("default startup timeout: got %s", got)
	}
	if got := mcpToolCallTimeout(McpServerConfig{}); got != mcpDefaultToolCallTimeout {
		t.Fatalf("default tool timeout: got %s", got)
	}
	if got := mcpStartupTimeout(McpServerConfig{StartupTimeoutSec: 90}); got != 90*time.Second {
		t.Fatalf("per-server startup timeout: got %s", got)
	}
	if got := mcpToolCallTimeout(McpServerConfig{ToolTimeoutSec: 600}); got != 10*time.Minute {
		t.Fatalf("per-server tool timeout: got %s", got)
	}
	// 非正数回退默认值；天文数字截断到上限，而不是溢出成负数（那等于立即超时）。
	if got := mcpToolCallTimeout(McpServerConfig{ToolTimeoutSec: -5}); got != mcpDefaultToolCallTimeout {
		t.Fatalf("non-positive override must fall back: got %s", got)
	}
	if got := mcpToolCallTimeout(McpServerConfig{ToolTimeoutSec: 1e18}); got != mcpMaxTimeout {
		t.Fatalf("absurd override must clamp to the max: got %s", got)
	}
}

func TestNormalizeMcpConfigJSONPreservesUnknownFields(t *testing.T) {
	raw := `{
  "$schema": "https://example.com/mcp.schema.json",
  "mcpServers": {
    "files": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem"],
      "cwd": "./data",
      "toolTimeoutSec": 600,
      "vendorOnly": {"nested": [1, 2]},
      "env": {"A": "b"}
    }
  }
}`
	data, err := normalizeMcpConfigJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	// 落盘排版要能看：RawMessage 若不重新缩进，整份 server 清单会挤成一长行。
	if !strings.Contains(string(data), "\n    \"files\"") {
		t.Fatalf("落盘后的 server 条目应保持缩进，实际：\n%s", data)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc["$schema"]; !ok {
		t.Fatalf("顶层未知键必须原样保留: %s", data)
	}
	var servers map[string]map[string]json.RawMessage
	if err := json.Unmarshal(doc["mcpServers"], &servers); err != nil {
		t.Fatal(err)
	}
	entry := servers["files"]
	for _, key := range []string{"command", "args", "cwd", "toolTimeoutSec", "vendorOnly", "env"} {
		if _, ok := entry[key]; !ok {
			t.Fatalf("字段 %q 在保存后丢失: %+v", key, entry)
		}
	}
	entryRaw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	var parsed McpServerConfig
	if err := json.Unmarshal(entryRaw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Cwd != "./data" || parsed.ToolTimeoutSec != 600 {
		t.Fatalf("新增字段必须能被解析回来: %+v", parsed)
	}

	// 校验不能放松：结构写错要当场报错（静默写成空配置比报错更糟）。
	for _, bad := range []string{
		`{"mcpServers": []}`,
		`{"mcpServers": {"bad": 3}}`,
		`{"mcpServers": {"bad": null}}`,
		`{"mcpServers": {"bad": {"args": "not-a-list"}}}`,
	} {
		if _, err := normalizeMcpConfigJSON(bad); err == nil {
			t.Fatalf("expected %s to be rejected", bad)
		}
	}

	// 空输入 / mcpServers 为 null：落一份合法的空配置，别让面板打开时一片空白。
	for _, empty := range []string{"   ", `{"mcpServers": null}`, `{}`} {
		data, err := normalizeMcpConfigJSON(empty)
		if err != nil {
			t.Fatalf("empty input %q must not fail: %v", empty, err)
		}
		if !strings.Contains(string(data), `"mcpServers": {}`) {
			t.Fatalf("empty input %q must persist an mcpServers object: %s", empty, data)
		}
	}
}

// mcpStdioTestServerScript 是一个最小可用的 MCP stdio 服务端（python3）：只认
// initialize / tools/list / tools/call，其中 tools/call 回报自己的工作目录与
// pid —— 前者用来钉住"stdio 服务端跑在工作区根"，后者用来模拟子进程暴死。
const mcpStdioTestServerScript = `import json, os, sys

def out(msg):
    sys.stdout.write(json.dumps(msg) + "\n")
    sys.stdout.flush()

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        msg = json.loads(line)
    except Exception:
        continue
    method = msg.get("method")
    rid = msg.get("id")
    if method == "initialize":
        params = msg.get("params") or {}
        out({"jsonrpc": "2.0", "id": rid, "result": {
            "protocolVersion": params.get("protocolVersion", "2025-06-18"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "ally-test", "version": "1.0.0"}}})
    elif method == "tools/list":
        out({"jsonrpc": "2.0", "id": rid, "result": {"tools": [{
            "name": "where",
            "description": "report cwd and pid",
            "inputSchema": {"type": "object", "properties": {}}}]}})
    elif method == "tools/call":
        out({"jsonrpc": "2.0", "id": rid, "result": {"content": [
            {"type": "text", "text": "cwd=%s pid=%d env_secret=%s env_path=%d" % (
                os.getcwd(), os.getpid(),
                os.environ.get("ALLY_MCP_TEST_SECRET", "-"),
                1 if os.environ.get("PATH") else 0)}]}})
    elif rid is not None:
        out({"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "method not found"}})
`

func mcpTestPython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("python3/python is not available")
	return ""
}

func mcpHandleStatus(manager *McpManager, name string) string {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	if handle, ok := manager.clients[name]; ok {
		return handle.Status
	}
	return ""
}

func waitForMcpHandleStatus(t *testing.T, manager *McpManager, name, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if got := mcpHandleStatus(manager, name); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP 状态未在 10s 内变成 %q，当前 %q", want, mcpHandleStatus(manager, name))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMcpStdioServerUsesWorkspaceDirAndReportsCrash(t *testing.T) {
	t.Parallel()
	python := mcpTestPython(t)
	script := filepath.Join(t.TempDir(), "server.py")
	if err := os.WriteFile(script, []byte(mcpStdioTestServerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	// 工作区根 = stdio 服务端的默认工作目录（服务端不该继承 Ally 自己的 cwd）。
	workspace := t.TempDir()
	wantDir, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(workspace, nil)
	defer manager.Shutdown()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manager.connectOne(ctx, "echo", McpServerConfig{Command: python, Args: []string{script}})
	if got := mcpHandleStatus(manager, "echo"); got != "connected" {
		t.Fatalf("真正的 stdio 服务端应连上，got status %q", got)
	}

	out, err := manager.CallTool(ctx, "echo", "where", map[string]any{})
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	if !strings.Contains(out, wantDir) {
		t.Fatalf("stdio 服务端的工作目录应为工作区根：got %q want %q", out, wantDir)
	}

	pid := 0
	for _, field := range strings.Fields(out) {
		if value, ok := strings.CutPrefix(field, "pid="); ok {
			pid, _ = strconv.Atoi(value)
		}
	}
	if pid <= 0 {
		t.Fatalf("测试服务端没报出 pid: %q", out)
	}

	// 子进程暴死：守护必须发现并把状态翻成 failed（旧实现只会静默地一直显示
	// "已连接"，直到用户下一次调用）。
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	waitForMcpHandleStatus(t, manager, "echo", "failed")

	// 调用路径不再自愈：failed 状态下这次调用直接失败，重连交给会话或用户动作
	// 触发的 RetryFailedMcpServers——不在调用预算里拨号，也不重放可能已经产生
	// 副作用的请求。
	if _, err := manager.CallTool(ctx, "echo", "where", map[string]any{}); err == nil {
		t.Fatal("a failed server must not be reconnected from the call path")
	}
}

// mcpTestEnvValue 返回环境变量在 []string 形态里的最后一个取值：os/exec 对同名
// 键保留最后一个，而这正是「显式声明覆盖白名单」依赖的语义。
func mcpTestEnvValue(env []string, key string) (string, bool) {
	value, found := "", false
	for _, item := range env {
		if k, v, ok := strings.Cut(item, "="); ok && k == key {
			value, found = v, true
		}
	}
	return value, found
}

func TestMcpStdioFilterEnvKeepsOnlyBaselineVariables(t *testing.T) {
	// 过滤本身与来源无关，所以直接喂一份候选环境：共享环境是进程内 memoize 的，
	// 测试里 t.Setenv 也改不动它（登录 shell 只探一次）。
	base := []string{
		"PATH=/usr/bin",
		"HOME=/tmp/ally-home",
		"ANTHROPIC_API_KEY=sk-must-not-leak",
		"GITHUB_TOKEN=gh-must-not-leak",
		"MALFORMED",
	}
	env := mcpStdioFilterEnv(base)
	for key, want := range map[string]string{"PATH": "/usr/bin", "HOME": "/tmp/ally-home"} {
		if got, ok := mcpTestEnvValue(env, key); !ok || got != want {
			t.Fatalf("%s 是跑子进程的必要变量，必须保留：got %q ok=%v", key, got, ok)
		}
	}
	// Ally 自己进程里的密钥不该顺手交给第三方服务端（旧实现是全量继承）。
	for _, key := range []string{"ANTHROPIC_API_KEY", "GITHUB_TOKEN"} {
		if _, ok := mcpTestEnvValue(env, key); ok {
			t.Fatalf("%s 不该出现在 stdio 服务端的环境里：%v", key, env)
		}
	}
	if len(env) != 2 {
		t.Fatalf("白名单外的键（含没有等号的畸形项）都不该留下：%v", env)
	}
}

func TestMcpStdioEnvUsesSharedCommandEnvironment(t *testing.T) {
	// stdio 服务端的 PATH 必须与 command / 后台服务子进程同源：登录 shell 的
	// PATH 增强只在 commandBaseEnv 里做过一次（从 Dock 启动时父进程的 PATH
	// 很短，配置里写的 npx / node 会「命令找不到」）。
	cfg := ConfigState{}
	want, ok := mcpTestEnvValue(commandBaseEnv(), "PATH")
	if !ok {
		t.Fatal("共享环境里应当有 PATH")
	}
	got, ok := mcpTestEnvValue(mcpStdioBaseEnv(cfg), "PATH")
	if !ok || got != want {
		t.Fatalf("stdio 的 PATH 必须取自共享环境：got %q want %q", got, want)
	}
	// 增强后的 PATH 与原始进程环境不同时，得真的看到「不同」：两边都取自
	// os.Environ() 的旧实现会让这条失败（登录 shell 这次没贡献新条目时这条就没
	// 牙，所以真正守门的是下面那条端到端）。
	if raw, ok := mcpTestEnvValue(os.Environ(), "PATH"); ok && raw != want && got == raw {
		t.Fatal("stdio 的 PATH 仍取自原始进程环境，没接上登录 shell 增强")
	}
	// 白名单过滤对共享环境同样生效：进程里的密钥一样不给。
	t.Setenv("ALLY_MCP_TEST_SECRET", "must-not-leak")
	if _, leaked := mcpTestEnvValue(mcpStdioBaseEnv(cfg), "ALLY_MCP_TEST_SECRET"); leaked {
		t.Fatal("共享环境里的非白名单变量不该漏给服务端")
	}
}

func TestMcpStdioEnvLetsExplicitEnvOverrideBaseline(t *testing.T) {
	env := mcpStdioEnvFromBase(
		[]string{"PATH=/usr/bin", "GITHUB_TOKEN=inherited-must-lose"},
		McpServerConfig{Env: map[string]string{
			"PATH":         "/opt/bin",
			"GITHUB_TOKEN": "declared-wins",
			"EXTRA":        "1",
		}},
	)
	if got, _ := mcpTestEnvValue(env, "PATH"); got != "/opt/bin" {
		t.Fatalf("显式 PATH 应压过基础环境里的 PATH：got %q", got)
	}
	if got, _ := mcpTestEnvValue(env, "GITHUB_TOKEN"); got != "declared-wins" {
		t.Fatalf("服务端显式声明的变量应被采纳：got %q", got)
	}
	if got, ok := mcpTestEnvValue(env, "EXTRA"); !ok || got != "1" {
		t.Fatalf("白名单外的新键只能靠显式声明带进来：got %q ok=%v", got, ok)
	}
}

func TestMcpStdioStartsUsingEffectivePATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires a symlink to the host Python executable")
	}
	dir := t.TempDir()
	const command = "ally-test-stdio-only-on-mcp-path"
	if err := os.Symlink(mcpTestPython(t), filepath.Join(dir, command)); err != nil {
		t.Fatal(err)
	}
	manager := NewMcpManager(dir, nil)
	t.Cleanup(manager.Shutdown)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	manager.connectOne(ctx, "mock", McpServerConfig{
		Command: command,
		Args:    []string{"-c", mcpStdioTestServerScript},
		Env:     map[string]string{"PATH": dir},
	})
	if status := manager.GetServerStatuses()[0]; status["status"] != "connected" {
		t.Fatalf("mock command only on child PATH did not start: %v", status["error"])
	}
}

func TestMcpStdioCommandPreservesExistingResolution(t *testing.T) {
	ctx := context.Background()
	parent, child, cwd := t.TempDir(), t.TempDir(), t.TempDir()
	t.Chdir(cwd)
	t.Setenv("GODEBUG", "execerrdot=1")
	name := "ally-test-mcp-command"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	create := func(dir string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("# fixture\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	parentCommand, childCommand := create(parent), create(child)
	env := []string{"PATH=" + child}
	t.Setenv("PATH", parent)
	if cmd := mcpStdioCommand(ctx, name, env, nil); cmd.Err != nil || cmd.Path != parentCommand {
		t.Fatalf("existing process PATH resolution changed: %q, %v", cmd.Path, cmd.Err)
	}
	explicit := "." + string(filepath.Separator) + name
	if cmd := mcpStdioCommand(ctx, explicit, env, nil); cmd.Err != nil || cmd.Path != explicit {
		t.Fatalf("explicit relative path changed: %q, %v", cmd.Path, cmd.Err)
	}
	if cmd := mcpStdioCommand(ctx, childCommand, env, nil); cmd.Err != nil || cmd.Path != childCommand {
		t.Fatalf("explicit absolute path changed: %q, %v", cmd.Path, cmd.Err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := os.Mkdir("relative", 0o700); err != nil {
		t.Fatal(err)
	}
	create("relative")
	if cmd := mcpStdioCommand(ctx, name, []string{"PATH=relative"}, nil); !errors.Is(cmd.Err, exec.ErrNotFound) {
		t.Fatalf("relative child PATH entry must not be searched: %q, %v", cmd.Path, cmd.Err)
	}
	env = append([]string{"PATH=" + parent}, env...)
	if cmd := mcpStdioCommand(ctx, name, env, []string{" a "}); cmd.Err != nil || cmd.Path != childCommand || cmd.Args[0] != name || cmd.Args[1] != " a " {
		t.Fatalf("fallback must honor the last PATH without changing argv: %q, %q, %v", cmd.Path, cmd.Args, cmd.Err)
	}
	create(cwd)
	t.Setenv("PATH", ".")
	if cmd := mcpStdioCommand(ctx, name, env, nil); !errors.Is(cmd.Err, exec.ErrDot) {
		t.Fatalf("child PATH must not bypass ErrDot: %q, %v", cmd.Path, cmd.Err)
	}
}

func TestMcpStdioEnvKeepsProxyVariables(t *testing.T) {
	// 代理变量必须在过滤**之后**注入：白名单里没有代理键名，顺序反了就会被整批
	// 滤掉，配了代理的用户会静默变成直连（第三方服务端绕过用户设的路由）。
	cfg := ConfigState{ProxyMode: proxyModeManual, ProxyURL: "http://127.0.0.1:7890"}
	env := mcpStdioBaseEnv(cfg)
	if got, ok := mcpTestEnvValue(env, "HTTPS_PROXY"); !ok || got != "http://127.0.0.1:7890" {
		t.Fatalf("stdio 服务端必须拿到配置里的代理：got %q ok=%v", got, ok)
	}
	if _, ok := mcpTestEnvValue(env, "HTTP_PROXY"); !ok {
		t.Fatal("http_proxy 一族要一起下发，只给一个会让部分运行时不认")
	}
	if _, ok := mcpTestEnvValue(env, "NO_PROXY"); !ok {
		t.Fatal("NO_PROXY 也该跟着下发，否则本地地址会被硬塞进代理")
	}
}

func TestMcpStdioEnvFiltersAtTheCallSite(t *testing.T) {
	// 不依赖 python 的那一半：newMcpClient 交给子进程的就是这个函数的结果，这
	// 里钉住它的形状——进程里的密钥一定不在，服务端显式声明的键一定在，条数也被
	// 白名单 + 显式声明夹住（零值配置没有代理，因而不会多出代理键）。
	t.Setenv("ALLY_MCP_TEST_SECRET", "must-not-leak")
	cfg := ConfigState{}
	srv := McpServerConfig{Env: map[string]string{"EXPLICIT_ONLY": "1"}}
	env := mcpStdioEnv(cfg, srv)

	if _, leaked := mcpTestEnvValue(env, "ALLY_MCP_TEST_SECRET"); leaked {
		t.Fatalf("进程里的密钥不该进入子进程环境：%v", env)
	}
	if got, ok := mcpTestEnvValue(env, "EXPLICIT_ONLY"); !ok || got != "1" {
		t.Fatalf("服务端显式声明的变量必须带上：got %q ok=%v", got, ok)
	}
	if limit := len(mcpStdioEnvAllowlist) + len(srv.Env); len(env) > limit {
		t.Fatalf("环境条数应被白名单 + 显式声明夹住：got %d > %d", len(env), limit)
	}
}

func TestMcpSSETransportHonorsAllowPrivateNetworkSwitch(t *testing.T) {
	// sse 与 streamable-http 是同一次改动的两处，必须一起跟随开关。
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
	}))
	defer server.Close()

	manager := NewMcpManager("", nil)
	defer manager.Shutdown()
	manager.SetNetworkConfigProvider(func() ConfigState {
		return ConfigState{AllowPrivateNetwork: boolPtr(false)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg := McpServerConfig{URL: server.URL, Transport: "sse", StartupTimeoutSec: 2}
	if _, err := manager.initializeMcpClient(ctx, "sse", cfg); err == nil {
		t.Fatal("allowPrivateNetwork=false 时本地 sse 服务端必须连不上")
	} else if !strings.Contains(err.Error(), "private or local network") {
		t.Fatalf("这次失败应来自私网围栏，got %v", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("被围栏拦下的连接不该发出请求，got %d 次", got)
	}
}

func TestMcpStdioServerDoesNotInheritAllyEnvironment(t *testing.T) {
	python := mcpTestPython(t)
	script := filepath.Join(t.TempDir(), "server.py")
	if err := os.WriteFile(script, []byte(mcpStdioTestServerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	// 端到端钉住调用点：真起一个 stdio 服务端，问它自己看见了什么。
	t.Setenv("ALLY_MCP_TEST_SECRET", "leaked-secret-value")

	manager := NewMcpManager(t.TempDir(), nil)
	defer manager.Shutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	manager.connectOne(ctx, "env", McpServerConfig{Command: python, Args: []string{script}})

	out, err := manager.CallTool(ctx, "env", "where", map[string]any{})
	if err != nil {
		t.Fatalf("tools/call: %v", err)
	}
	if strings.Contains(out, "leaked-secret-value") {
		t.Fatalf("stdio 服务端不该继承 Ally 的进程私密变量：%q", out)
	}
	if !strings.Contains(out, "env_path=1") {
		t.Fatalf("PATH 这类进程级变量必须保留，否则 npx/node 起不来：%q", out)
	}
}

func TestMcpServerHonorsAllowPrivateNetworkSwitch(t *testing.T) {
	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"ally-test","version":"1.0.0"}}}`))
	}))
	defer server.Close()

	manager := NewMcpManager("", nil)
	defer manager.Shutdown()
	cfg := McpServerConfig{URL: server.URL, Transport: "streamable-http", StartupTimeoutSec: 2}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 与 http_request 同一个开关：关掉后本地/内网服务端必须连不上，而且一个请求
	// 都不该真的发出去（有请求到达就说明围栏没生效）。
	manager.SetNetworkConfigProvider(func() ConfigState {
		return ConfigState{AllowPrivateNetwork: boolPtr(false)}
	})
	if _, err := manager.initializeMcpClient(ctx, "net", cfg); err == nil {
		t.Fatal("allowPrivateNetwork=false 时本地 MCP 服务端必须连不上")
	} else if !strings.Contains(err.Error(), "private or local network") {
		t.Fatalf("这次失败应来自私网围栏，got %v", err)
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("被围栏拦下的连接不该发出请求，got %d 次", got)
	}

	// 打开开关后同一个地址必须能连出去（握手是否成功取决于假服务端，这里只钉
	// "请求确实到达"，证明开关是判据）。
	manager.SetNetworkConfigProvider(func() ConfigState {
		return ConfigState{AllowPrivateNetwork: boolPtr(true)}
	})
	if established, err := manager.initializeMcpClient(ctx, "net", cfg); err == nil {
		_ = established.client.Close()
	}
	if hits.Load() == 0 {
		t.Fatal("allowPrivateNetwork=true 时 MCP 请求应到达服务端")
	}
}

func TestCommitConnectionRecordsLossDuringHandshake(t *testing.T) {
	// 握手刚成功、进程就被杀的窗口：登记时必须如实落 failed，而不是把一条
	// 已经没了的连接写成 connected（那正是"面板永远显示已连接"的者毛病）。
	manager := NewMcpManager("", nil)
	deadToken := &mcpConnToken{}
	deadToken.markLost("MCP server process exited (exit status 1)")
	deadHandle := &McpClientHandle{ServerName: "dead", Status: "connecting"}
	manager.mu.Lock()
	manager.commitConnectionLocked(deadHandle, mcpEstablished{token: deadToken})
	manager.mu.Unlock()
	if deadHandle.Status != "failed" || !strings.Contains(deadHandle.Error, "exit status 1") {
		t.Fatalf("已死的连接不能被登记成 %q/%q", deadHandle.Status, deadHandle.Error)
	}

	// 活着的照常登记，工具映射跟着一起写入。
	liveToken := &mcpConnToken{}
	liveHandle := &McpClientHandle{ServerName: "live", Status: "connecting"}
	manager.mu.Lock()
	manager.commitConnectionLocked(liveHandle, mcpEstablished{
		tools: []McpDiscoveredTool{{ServerName: "live", Name: "t", FunctionName: "mcp__live__t"}},
		token: liveToken,
	})
	manager.mu.Unlock()
	if liveHandle.Status != "connected" || liveHandle.Error != "" || liveHandle.token != liveToken {
		t.Fatalf("正常连接应登记为 connected，got %q/%q", liveHandle.Status, liveHandle.Error)
	}
	if len(liveHandle.ToolDefs) != 1 || liveHandle.ToolDefs[0].Name != "t" {
		t.Fatal("工具映射必须跟着登记一起写入")
	}
}

// 保存/勾选不再"顺手补试"连失败的服务端：配置没变就一律不动连接（连接是无状态
// 的，下一次调用自己会连上），只有勾选变化要原地生效。
func TestReconcileLeavesFailedServerAlone(t *testing.T) {
	t.Parallel()
	const missingBinary = "ally-mcp-test-definitely-missing-binary"
	configFile := filepath.Join(t.TempDir(), "mcp.json")
	write := func(body string) {
		if err := os.WriteFile(configFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"mcpServers":{"a":{"command":"` + missingBinary + `"}}}`)

	manager := NewMcpManager(t.TempDir(), func() {})
	manager.configPaths = []string{configFile}
	manager.clients["a"] = &McpClientHandle{
		ServerName: "a",
		Config:     McpServerConfig{Command: missingBinary},
		Status:     "failed",
		Error:      "boom",
	}
	handleState := func() (string, string, []string) {
		manager.mu.RLock()
		defer manager.mu.RUnlock()
		handle := manager.clients["a"]
		if handle == nil {
			return "", "", nil
		}
		return handle.Status, handle.Error, handle.Config.DisabledTools
	}

	changed, err := manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 0 {
		t.Fatalf("配置没变的 failed 服务端不该算 touched（那意味着又去拨号了），got %d", changed)
	}
	// 等一拍：旧实现会在这里起一次后台拨号，把状态改成 connecting。
	time.Sleep(150 * time.Millisecond)
	if status, errText, _ := handleState(); status != "failed" || errText != "boom" {
		t.Fatalf("配置没变时不得动连接，got status %q error %q", status, errText)
	}

	// 勾选变化照旧原地生效：不动连接，只换注入黑名单。
	write(`{"mcpServers":{"a":{"command":"` + missingBinary + `","disabledTools":["t"]}}}`)
	changed, err = manager.ReconcileConfigs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("勾选变化要算一次 touched，got %d", changed)
	}
	status, errText, disabled := handleState()
	if status != "failed" || errText != "boom" {
		t.Fatalf("勾选变化不该触发拨号，got status %q error %q", status, errText)
	}
	if !disabledToolsEqual(disabled, []string{"t"}) {
		t.Fatalf("勾选变化仍要原地生效，got %#v", disabled)
	}
}

func TestToolRefreshCoalescesBurstAndKeepsPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := NewMcpManager("", nil)
		var calls atomic.Int64
		refreshing := make(chan struct{}, 4)
		release := make(chan struct{}, 4)
		manager.toolRefresher = func(string, *mcpConnToken) {
			calls.Add(1)
			refreshing <- struct{}{}
			<-release
		}

		// 一次突发里的三条通知合成一轮。
		for i := 0; i < 3; i++ {
			manager.markToolsListDirty("srv", &mcpConnToken{})
		}
		<-refreshing
		// 刷新进行中又来的通知不能丢：跑完必须再补一轮。
		manager.markToolsListDirty("srv", &mcpConnToken{})
		release <- struct{}{}
		<-refreshing
		if got := calls.Load(); got != 2 {
			t.Fatalf("突发三条 + 期间一条应合成两轮，got %d", got)
		}
		release <- struct{}{}

		// 收尾：没有新通知时 running 必须回落，否则这个槽永久卡住（后续通知再也
		// 不会触发刷新）。
		deadline := time.Now().Add(3 * time.Second)
		for {
			manager.refreshMu.Lock()
			running := manager.refreshSlots["srv"].running
			manager.refreshMu.Unlock()
			if !running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("刷新循环未收尾：running 一直是 true")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("收尾后不该再触发刷新，got %d", got)
		}
	})
}

func TestMcpToolResultTextRendersAllSupportedContentTypes(t *testing.T) {
	result := &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.TextContent{Annotated: mcp.Annotated{}, Type: "text", Text: "hello"},
			mcp.ImageContent{Annotated: mcp.Annotated{}, Type: "image", Data: "AAAA", MIMEType: "image/png"},
			mcp.AudioContent{Annotated: mcp.Annotated{}, Type: "audio", Data: "BBBB", MIMEType: "audio/wav"},
			mcp.ResourceLink{Annotated: mcp.Annotated{}, Type: "resource_link", URI: "file:///tmp/a.csv", Name: "a.csv"},
			mcp.EmbeddedResource{
				Annotated: mcp.Annotated{},
				Type:      "embedded resource",
				Resource:  mcp.TextResourceContents{URI: "file:///tmp/b.txt", MIMEType: "text/plain", Text: "resource body"},
			},
			mcp.EmbeddedResource{
				Annotated: mcp.Annotated{},
				Type:      "embedded resource",
				Resource:  mcp.BlobResourceContents{URI: "file:///tmp/c.bin", MIMEType: "application/octet-stream", Blob: "CCCC"},
			},
		},
		StructuredContent: map[string]any{"rows": 1},
	}

	got := mcpToolResultText(result)
	for _, want := range []string{
		"hello",
		"[image content: image/png, 4 bytes base64 data omitted]",
		"[audio content: audio/wav, 4 bytes base64 data omitted]",
		"[resource link: a.csv (file:///tmp/a.csv)]",
		"resource body",
		"[embedded resource file:///tmp/c.bin: application/octet-stream, 4 bytes base64 data omitted]",
		`structured output: {"rows":1}`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "AAAA") || strings.Contains(got, "BBBB") || strings.Contains(got, "CCCC") {
		t.Fatalf("base64 payloads must not leak into model output:\n%s", got)
	}
}

func TestMcpToolResultTextStructuredOnlyServerIsNotEmpty(t *testing.T) {
	result := &mcp.CallToolResult{
		Content:           nil,
		StructuredContent: map[string]any{"status": "ok"},
	}
	got := mcpToolResultText(result)
	if got != `structured output: {"status":"ok"}` {
		t.Fatalf("structured-only result = %q", got)
	}
}
