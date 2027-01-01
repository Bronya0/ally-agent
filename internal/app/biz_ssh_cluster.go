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
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"ally-dev/internal/tools/pathutil"
	"ally-dev/internal/tools/sshclient"
	"github.com/google/uuid"
)

// SSHServerNode represents a persisted SSH server node in the cluster inventory.
type SSHServerNode struct {
	ID          string `json:"id"`                  // Stable local identity, independent of alias and endpoint
	Alias       string `json:"alias"`               // Editable, case-insensitively unique nickname
	Group       string `json:"group"`               // 分组（纯归类，仅供 UI 折叠/筛选）；空值归入 SSHUngroupedGroup
	Host        string `json:"host"`                // IP or domain, e.g. "192.168.1.101"
	Port        int    `json:"port"`                // Port, default 22
	Username    string `json:"username"`            // User, e.g. "root"
	AuthType    string `json:"authType"`            // "key", "password", "agent"
	KeyPath     string `json:"keyPath,omitempty"`   // Path to private key file
	Password    string `json:"password,omitempty"`  // Stored password (local only)
	Description string `json:"description"`         // Required purpose/role description for model and user context
	RiskLevel   string `json:"riskLevel,omitempty"` // "low", "high"
	Status      string `json:"status"`              // "approved", "pending_approval"
	CreatedBy   string `json:"createdBy"`           // "user", "agent"
	CreatedAtMS int64  `json:"createdAtMs"`
	UpdatedAtMS int64  `json:"updatedAtMs"`
}

const (
	sshAuthTypeAgent    = "agent"
	sshAuthTypeKey      = "key"
	sshAuthTypePassword = "password"
)

// SSHUngroupedGroup 是未指定分组的节点（含改版前的历史节点）所归入的组。宿主的
// 界面直接引这个常量，不再各自拄一份字面量：两边各写一次“未分组”曾让未分组被当成
// 两个不同的组列出两遍。前端 utils/sshClusterGroups.mjs 用同一字面量作默认值（有测试钉住）。
const SSHUngroupedGroup = "未分组"

// normalizeSSHGroup 去掉首尾空白；空值一律落到未分组，历史节点加载时同样补齐。
func normalizeSSHGroup(group string) string {
	group = strings.TrimSpace(group)
	if group == "" {
		return SSHUngroupedGroup
	}
	return group
}

// normalizeSSHAuthType keeps the credential interpretation tied to the node's
// declared mode. Legacy inference is confined to configuration loading.
func normalizeSSHAuthType(node SSHServerNode) string {
	switch strings.ToLower(strings.TrimSpace(node.AuthType)) {
	case sshAuthTypeAgent:
		return sshAuthTypeAgent
	case sshAuthTypeKey:
		return sshAuthTypeKey
	case sshAuthTypePassword:
		return sshAuthTypePassword
	default:
		return sshAuthTypeAgent
	}
}

// NormalizeSSHImportNode migrates credential mode at the import/load boundary.
func NormalizeSSHImportNode(node SSHServerNode) SSHServerNode {
	if strings.TrimSpace(node.AuthType) == "" {
		node.AuthType = sshAuthTypeAgent
		if node.KeyPath != "" {
			node.AuthType = sshAuthTypeKey
		} else if node.Password != "" {
			node.AuthType = sshAuthTypePassword
		}
	}
	return normalizeSSHServerNode(node)
}

// normalizeSSHServerNode makes stored secrets match the declared auth mode.
// In particular, agent nodes must not retain credentials hidden from the UI.
func normalizeSSHServerNode(node SSHServerNode) SSHServerNode {
	node.Group = normalizeSSHGroup(node.Group)
	node.AuthType = normalizeSSHAuthType(node)
	switch node.AuthType {
	case sshAuthTypeAgent:
		node.Password = ""
		node.KeyPath = ""
	case sshAuthTypePassword:
		node.KeyPath = ""
	}
	return node
}

// SSHServerSummary is the model-facing DTO: sensitive fields (password, keyPath)
// are intentionally omitted to prevent secret exposure to LLM contexts.
type SSHServerSummary struct {
	Alias       string `json:"alias"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	Description string `json:"description"`
	RiskLevel   string `json:"riskLevel,omitempty"`
	Status      string `json:"status"`
}

type sshClusterStore struct {
	Version          int                 `json:"version"` // v2: workspaceAllowed contains IDs, v1/absent: aliases
	Servers          []SSHServerNode     `json:"servers"`
	WorkspaceAllowed map[string][]string `json:"workspaceAllowed,omitempty"`
}

func normalizeWorkspaceKey(ws string) string {
	ws = pathutil.NormalizeWorkspacePath(ws)
	if ws == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(ws))
}

// nodeSSHHost 是节点在 ssh 命令行里的目的地，也是凭据槽位的主机部分：
// 节点没写 user@ 时由 Username 补上。别名解析与凭据失效共用这一处，
// 两边各写一遍就会把凭据存进一个谁也找不到的槽位。
func nodeSSHHost(node SSHServerNode) string {
	host := strings.TrimSpace(node.Host)
	if node.Username != "" && !strings.Contains(host, "@") {
		return node.Username + "@" + host
	}
	return host
}

// splitSSHUserHost 保留用户名大小写，仅归一化主机名。
func splitSSHUserHost(value string) (string, string) {
	value = strings.TrimSpace(value)
	if at := strings.LastIndex(value, "@"); at >= 0 {
		return value[:at], strings.ToLower(value[at+1:])
	}
	return "", strings.ToLower(value)
}

// findSSHServerByEndpoint 用真实端点（user@host[:port]）反查已登记节点：
// 别名只是模型的写法之一，用户给模型的多半是真地址，只认别名会让已授权、
// 已存密码的节点在换一种写法后被当成陌生主机（再要一次审批、且拿不到凭据）。
// 主机、端口（缺省均为 22）必须完全一致；查询里写了用户名时还要用户名一致。
// 命中多个节点时视为歧义，返回未命中，让调用方回到原始目标路径而不是猜一个。
func (a *App) findSSHServerByEndpoint(host, port string) (SSHServerNode, bool) {
	queryUser, queryHost := splitSSHUserHost(host)
	if queryHost == "" {
		return SSHServerNode{}, false
	}
	queryPort := strings.TrimSpace(port)
	if queryPort == "" {
		queryPort = "22"
	}

	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()
	var match SSHServerNode
	found := false
	for _, node := range a.sshClusters {
		_, nodeHost := splitSSHUserHost(node.Host)
		if nodeHost != queryHost {
			continue
		}
		nodePort := "22"
		if node.Port > 0 {
			nodePort = strconv.Itoa(node.Port)
		}
		if nodePort != queryPort {
			continue
		}
		if queryUser != "" && queryUser != strings.TrimSpace(node.Username) {
			continue
		}
		if found && match.ID != node.ID {
			return SSHServerNode{}, false
		}
		match = node
		found = true
	}
	return match, found
}

func (a *App) sshClustersFilePath() string {
	if strings.TrimSpace(a.configPath) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(a.configPath), "ssh_clusters.json")
}

// loadSSHClusters loads the cluster configuration from disk into memory.
func (a *App) loadSSHClusters() (err error) {
	a.sshClustersMu.Lock()
	defer func() {
		a.sshClustersLoadErr = err
		a.sshClustersMu.Unlock()
	}()
	path := a.sshClustersFilePath()
	if path == "" {
		return nil
	}
	data, err := ReadGlobalDocument(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if globalDocumentMigrated(path) {
				return nil
			}
			// A dangling link is an existing configuration, not a first run.
			if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
		}
		return fmt.Errorf("read ssh clusters: %w", err)
	}
	var store sshClusterStore
	if err := json.Unmarshal(bytesTrimUTF8BOM(data), &store); err != nil {
		return fmt.Errorf("unmarshal ssh clusters: %w", err)
	}

	servers := make(map[string]SSHServerNode, len(store.Servers))
	aliases := make(map[string]string, len(store.Servers))
	idCounts := make(map[string]int, len(store.Servers))
	for _, s := range store.Servers {
		idCounts[strings.TrimSpace(s.ID)]++
	}
	migrated := store.Version < 2
	for _, s := range store.Servers {
		original := s
		s = NormalizeSSHImportNode(s)
		if original.AuthType != s.AuthType || original.Password != s.Password || original.KeyPath != s.KeyPath {
			migrated = true
		}
		alias := strings.ToLower(strings.TrimSpace(s.Alias))
		if alias == "" {
			continue
		}
		s.ID = strings.TrimSpace(s.ID)
		if s.ID == "" || idCounts[s.ID] > 1 {
			// Repair ambiguous IDs rather than letting one node overwrite another.
			// v2 grants to duplicate IDs are discarded below; legacy alias grants
			// can still be migrated unambiguously.
			for {
				s.ID = "ssh_" + uuid.NewString()
				if _, exists := servers[s.ID]; idCounts[s.ID] == 0 && !exists {
					break
				}
			}
			migrated = true
		}
		if previousID := aliases[alias]; previousID != "" {
			delete(servers, previousID)
		}
		servers[s.ID] = s
		aliases[alias] = s.ID
	}

	a.sshWorkspaceAllowedMu.Lock()
	allowed := make(map[string]map[string]bool, len(store.WorkspaceAllowed))
	for ws, refs := range store.WorkspaceAllowed {
		cleanWS := normalizeWorkspaceKey(ws)
		if cleanWS == "" {
			continue
		}
		if allowed[cleanWS] == nil {
			allowed[cleanWS] = make(map[string]bool, len(refs))
		}
		for _, ref := range refs {
			id := strings.TrimSpace(ref)
			if store.Version < 2 {
				id = aliases[strings.ToLower(id)]
			}
			if _, exists := servers[id]; exists {
				allowed[cleanWS][id] = true
			}
		}
	}
	previousServers, previousAllowed := a.sshClusters, a.sshWorkspaceAllowed
	a.sshClusters, a.sshWorkspaceAllowed = servers, allowed
	a.sshWorkspaceAllowedMu.Unlock()

	// Persist generated IDs before exposing them, so restarting cannot change
	// identity or lose a migrated selection even when no user edit follows.
	if migrated {
		a.sshClustersLoadErr = nil // this reload supplied a complete inventory
		if err := a.saveSSHClustersLocked(); err != nil {
			a.sshWorkspaceAllowedMu.Lock()
			a.sshClusters, a.sshWorkspaceAllowed = previousServers, previousAllowed
			a.sshWorkspaceAllowedMu.Unlock()
			return fmt.Errorf("migrate ssh clusters: %w", err)
		}
	}
	return nil
}

// saveSSHClustersLocked writes the in-memory cluster map to disk atomically.
// Must be called with a.sshClustersMu held.
func (a *App) saveSSHClustersLocked() error {
	if err := a.sshClustersLoadErr; err != nil {
		return fmt.Errorf("SSH configuration was not loaded; restore it and restart Ally before saving: %w", err)
	}
	path := a.sshClustersFilePath()
	if path == "" {
		return nil
	}
	servers := a.sortedSSHServersLocked()

	a.sshWorkspaceAllowedMu.RLock()
	wsAllowed := make(map[string][]string, len(a.sshWorkspaceAllowed))
	for ws, m := range a.sshWorkspaceAllowed {
		cleanWS := normalizeWorkspaceKey(ws)
		if cleanWS == "" {
			continue
		}
		var list []string
		for id, allowed := range m {
			if _, exists := a.sshClusters[id]; allowed && exists {
				list = append(list, id)
			}
		}
		if len(list) > 0 {
			sort.Strings(list)
			wsAllowed[cleanWS] = list
		}
	}
	a.sshWorkspaceAllowedMu.RUnlock()

	store := sshClusterStore{
		Version:          2,
		Servers:          servers,
		WorkspaceAllowed: wsAllowed,
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return WriteGlobalDocument(path, data)
}

// sortedSSHServersLocked snapshots nodes in case-insensitive alias order, shared
// by persistence and UI lists. Caller holds sshClustersMu for reading or writing.
func (a *App) sortedSSHServersLocked() []SSHServerNode {
	servers := make([]SSHServerNode, 0, len(a.sshClusters))
	for _, s := range a.sshClusters {
		servers = append(servers, s)
	}
	sort.Slice(servers, func(i, j int) bool {
		return strings.ToLower(servers[i].Alias) < strings.ToLower(servers[j].Alias)
	})
	return servers
}

// ListAllSSHServers returns all configured servers in alias order (for UI settings).
func (a *App) ListAllSSHServers() []SSHServerNode {
	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()
	return a.sortedSSHServersLocked()
}

// ListAuthorizedSSHServers returns clean summaries of servers authorized for
// the given workspace. Sensitive secrets are scrubbed.
func (a *App) ListAuthorizedSSHServers(workspace string) []SSHServerSummary {
	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()

	normWS := normalizeWorkspaceKey(workspace)
	a.sshWorkspaceAllowedMu.RLock()
	defer a.sshWorkspaceAllowedMu.RUnlock()
	allowedMap := a.sshWorkspaceAllowed[normWS]

	res := make([]SSHServerSummary, 0, len(a.sshClusters))
	for id, s := range a.sshClusters {
		if allowedMap != nil && !allowedMap[id] {
			continue
		}
		// If no explicit whitelist is configured yet, or server is whitelisted:
		if allowedMap == nil && len(a.sshClusters) > 0 {
			// When no whitelist is configured for this workspace, default to denying
			// unless explicitly whitelisted or authorized.
			continue
		}
		res = append(res, SSHServerSummary{
			Alias:       s.Alias,
			Host:        s.Host,
			Port:        s.Port,
			Username:    s.Username,
			Description: s.Description,
			RiskLevel:   s.RiskLevel,
			Status:      s.Status,
		})
	}
	sort.Slice(res, func(i, j int) bool {
		return strings.ToLower(res[i].Alias) < strings.ToLower(res[j].Alias)
	})
	return res
}

// GetSSHServer looks up a server node by alias (case-insensitive).
func (a *App) GetSSHServer(alias string) (SSHServerNode, bool) {
	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()
	return a.sshServerByAliasLocked(alias)
}

// Model-facing aliases stay case-insensitive; persisted identity is always ID.
// Caller holds sshClustersMu.
func (a *App) sshServerByAliasLocked(alias string) (SSHServerNode, bool) {
	alias = strings.TrimSpace(alias)
	for _, node := range a.sshClusters {
		if strings.EqualFold(strings.TrimSpace(node.Alias), alias) {
			return node, true
		}
	}
	return SSHServerNode{}, false
}

// SaveSSHServer creates or updates a server node in the cluster.
func (a *App) SaveSSHServer(node SSHServerNode) error {
	return a.saveSSHServer(node, "")
}

// SaveSSHServerSnapshot exposes the committed stable ID to the native editor,
// which can keep editing while a create is being saved.
func (a *App) SaveSSHServerSnapshot(node SSHServerNode) (SSHServerNode, error) {
	return a.saveSSHServerSnapshot(node, "")
}

// SaveSSHServerForWorkspace atomically creates a new server node and grants it
// to one workspace. The registration flow must not publish an authorized node
// if only one of the two changes reached disk.
func (a *App) SaveSSHServerForWorkspace(node SSHServerNode, workspace string) error {
	normWS := normalizeWorkspaceKey(workspace)
	if normWS == "" {
		return errors.New("workspace is required to authorize the server")
	}
	if strings.TrimSpace(node.ID) != "" {
		return errors.New("workspace registration must create a new server")
	}
	return a.saveSSHServer(node, normWS)
}

var errSSHServerChanged = errors.New("SSH server changed; reload the server list and retry")

// An explicit nil snapshot
// expects a create; a nonnil snapshot expects exactly that stored node.
func (a *App) saveSSHServer(node SSHServerNode, authorizeWorkspace string, expected ...*SSHServerNode) error {
	_, err := a.saveSSHServerSnapshot(node, authorizeWorkspace, expected...)
	return err
}

// saveSSHServerSnapshot returns the committed value captured by storage, even
// if another caller changes or deletes the node before this function returns.
func (a *App) saveSSHServerSnapshot(node SSHServerNode, authorizeWorkspace string, expected ...*SSHServerNode) (SSHServerNode, error) {
	alias := strings.ToLower(strings.TrimSpace(node.Alias))
	if alias == "" {
		return SSHServerNode{}, errors.New("server alias is required")
	}
	if strings.TrimSpace(node.Host) == "" {
		return SSHServerNode{}, errors.New("server host is required")
	}
	if strings.TrimSpace(node.Username) == "" {
		return SSHServerNode{}, errors.New("server username is required")
	}
	if strings.TrimSpace(node.Description) == "" {
		return SSHServerNode{}, errors.New("server description is required")
	}
	node.Description = strings.TrimSpace(node.Description)
	node.Alias = strings.TrimSpace(node.Alias)
	mode := strings.ToLower(strings.TrimSpace(node.AuthType))
	switch mode {
	case sshAuthTypeAgent, sshAuthTypeKey, sshAuthTypePassword:
	case "":
		if node.Password != "" || node.KeyPath != "" {
			return SSHServerNode{}, errors.New("authType is required when credentials are supplied")
		}
	default:
		return SSHServerNode{}, errors.New("authType must be agent, key, or password")
	}
	node = normalizeSSHServerNode(node)
	if node.Port <= 0 {
		node.Port = 22
	}
	saved, err := a.storeSSHServerSnapshotLocked(alias, node, authorizeWorkspace, expected...)
	if err != nil {
		return SSHServerNode{}, err
	}
	a.emitSSHClustersChanged()
	return saved, nil
}

func (a *App) storeSSHServerSnapshotLocked(alias string, node SSHServerNode, authorizeWorkspace string, expected ...*SSHServerNode) (SSHServerNode, error) {
	a.sshClustersMu.Lock()
	defer a.sshClustersMu.Unlock()
	if a.sshClusters == nil {
		a.sshClusters = make(map[string]SSHServerNode)
	}
	node.ID = strings.TrimSpace(node.ID)
	previous, updating := a.sshClusters[node.ID]
	if node.ID != "" && !updating {
		if len(expected) > 0 {
			return SSHServerNode{}, errSSHServerChanged
		}
		return SSHServerNode{}, errors.New("server no longer exists; reload the server list")
	}
	if sameAlias, exists := a.sshServerByAliasLocked(alias); exists {
		if authorizeWorkspace != "" {
			return SSHServerNode{}, fmt.Errorf("server alias %q is already in use; reload the server list", node.Alias)
		}
		if node.ID != "" && node.ID != sameAlias.ID {
			return SSHServerNode{}, fmt.Errorf("server alias %q is already in use", node.Alias)
		}
		if node.ID == "" {
			if len(expected) > 0 {
				return SSHServerNode{}, errSSHServerChanged
			}
			return SSHServerNode{}, fmt.Errorf("server alias %q is already in use; update by ID", node.Alias)
		}

	}
	if len(expected) > 0 {
		snapshot := expected[0]
		if (snapshot == nil && updating) ||
			(snapshot != nil && (!updating || !reflect.DeepEqual(previous, *snapshot))) {
			return SSHServerNode{}, errSSHServerChanged
		}
	}
	if node.ID == "" {
		for {
			node.ID = "ssh_" + uuid.NewString()
			if _, exists := a.sshClusters[node.ID]; !exists {
				break
			}
		}
	}
	if updating {
		node.CreatedAtMS = previous.CreatedAtMS
		node.CreatedBy = previous.CreatedBy
	}
	now := time.Now().UnixMilli()
	if node.CreatedAtMS == 0 {
		node.CreatedAtMS = now
	}
	node.UpdatedAtMS = now
	a.sshClusters[node.ID] = node
	var (
		previousWorkspaceMap map[string]bool
		workspaceExisted     bool
		previousGrant        bool
		grantExisted         bool
		allowedMapWasNil     bool
	)
	if authorizeWorkspace != "" {
		a.sshWorkspaceAllowedMu.Lock()
		allowedMapWasNil = a.sshWorkspaceAllowed == nil
		previousWorkspaceMap, workspaceExisted = a.sshWorkspaceAllowed[authorizeWorkspace]
		previousGrant, grantExisted = previousWorkspaceMap[node.ID]
		if a.sshWorkspaceAllowed == nil {
			a.sshWorkspaceAllowed = make(map[string]map[string]bool)
		}
		if previousWorkspaceMap == nil {
			previousWorkspaceMap = make(map[string]bool)
		}
		previousWorkspaceMap[node.ID] = true
		a.sshWorkspaceAllowed[authorizeWorkspace] = previousWorkspaceMap
		a.sshWorkspaceAllowedMu.Unlock()
	}
	if err := a.saveSSHClustersLocked(); err != nil {
		if updating {
			a.sshClusters[node.ID] = previous
		} else {
			delete(a.sshClusters, node.ID)
		}
		if authorizeWorkspace != "" {
			a.sshWorkspaceAllowedMu.Lock()
			if workspaceExisted {
				if grantExisted {
					previousWorkspaceMap[node.ID] = previousGrant
				} else {
					delete(previousWorkspaceMap, node.ID)
				}
				a.sshWorkspaceAllowed[authorizeWorkspace] = previousWorkspaceMap
			} else {
				delete(a.sshWorkspaceAllowed, authorizeWorkspace)
			}
			if allowedMapWasNil && len(a.sshWorkspaceAllowed) == 0 {
				a.sshWorkspaceAllowed = nil
			}
			a.sshWorkspaceAllowedMu.Unlock()
		}
		return SSHServerNode{}, err
	}
	// A successful edit invalidates old authenticated transports.
	if updating {
		a.sshPool.Invalidate("node:" + previous.ID)
	}
	// Invalidate both endpoints, including when the nickname was changed.
	if updating {
		a.sshCredentials.purgeHost(nodeSSHHost(previous))
	}
	a.sshCredentials.purgeHost(nodeSSHHost(node))
	return node, nil
}

// emitSSHClustersChanged 通知 UI 集群清单/工作区授权变了（模型也能改这份清单），
// 让输入框上方的授权浮层不必等到切 Tab 才刷新。刻意在锁外发：emit 会回到 WebView，
// 持锁发事件就把前端回调锁在门外了。
func (a *App) emitSSHClustersChanged() {
	a.emit("ssh:clusters-changed", map[string]any{})
}

// DeleteSSHServer removes a server node by stable ID.
func (a *App) DeleteSSHServer(ref string) error {
	if err := a.deleteSSHServerLocked(ref); err != nil {
		return err
	}
	a.emitSSHClustersChanged()
	return nil
}

// deleteSSHServerLocked 删节点并失效它的凭据槽位。调用方不得持有锁。
func (a *App) deleteSSHServerLocked(ref string) error {
	a.sshClustersMu.Lock()
	defer a.sshClustersMu.Unlock()
	previous, ok := a.sshClusters[strings.TrimSpace(ref)]
	if !ok {
		return nil
	}
	delete(a.sshClusters, previous.ID)
	// 删除节点必须同时撤销所有工作区的授权，避免计数残留以及同名节点继承旧授权。
	removedGrants := make(map[string]bool)
	allowedMapWasNil := a.sshWorkspaceAllowed == nil
	a.sshWorkspaceAllowedMu.Lock()
	for ws, allowed := range a.sshWorkspaceAllowed {
		grant, exists := allowed[previous.ID]
		if !exists {
			continue
		}
		removedGrants[ws] = grant
		delete(allowed, previous.ID)
		if len(allowed) == 0 {
			delete(a.sshWorkspaceAllowed, ws)
		}
	}
	a.sshWorkspaceAllowedMu.Unlock()
	if err := a.saveSSHClustersLocked(); err != nil {
		a.sshClusters[previous.ID] = previous
		a.sshWorkspaceAllowedMu.Lock()
		if a.sshWorkspaceAllowed == nil {
			a.sshWorkspaceAllowed = make(map[string]map[string]bool)
		}
		for ws, grant := range removedGrants {
			if a.sshWorkspaceAllowed[ws] == nil {
				a.sshWorkspaceAllowed[ws] = make(map[string]bool)
			}
			a.sshWorkspaceAllowed[ws][previous.ID] = grant
		}
		if allowedMapWasNil && len(a.sshWorkspaceAllowed) == 0 {
			a.sshWorkspaceAllowed = nil
		}
		a.sshWorkspaceAllowedMu.Unlock()
		return err
	}
	a.sshCredentials.purgeHost(nodeSSHHost(previous))
	a.sshPool.Invalidate("node:" + previous.ID)
	return nil
}

// AuthorizeServerForWorkspace grants access by stable ID.
func (a *App) AuthorizeServerForWorkspace(workspace, alias string) error {
	normWS := normalizeWorkspaceKey(workspace)
	alias = strings.TrimSpace(alias)
	if normWS == "" {
		return errors.New("workspace is required")
	}
	if alias == "" {
		return errors.New("server reference is required")
	}
	if err := a.authorizeServerForWorkspaceLocked(normWS, alias); err != nil {
		return err
	}
	a.emitSSHClustersChanged()
	return nil
}

// authorizeServerForWorkspaceLocked 落盘工作区白名单的增量授权。调用方不得持有锁。
func (a *App) authorizeServerForWorkspaceLocked(normWS, alias string) error {
	a.sshClustersMu.Lock()
	defer a.sshClustersMu.Unlock()
	node, exists := a.sshClusters[strings.TrimSpace(alias)]
	if !exists {
		return errors.New("server no longer exists; reload the server list")
	}

	a.sshWorkspaceAllowedMu.Lock()
	allowedMapWasNil := a.sshWorkspaceAllowed == nil
	if a.sshWorkspaceAllowed == nil {
		a.sshWorkspaceAllowed = make(map[string]map[string]bool)
	}
	previousWorkspaceMap, workspaceExisted := a.sshWorkspaceAllowed[normWS]
	previousGrant, grantExisted := previousWorkspaceMap[node.ID]
	if grantExisted && previousGrant {
		a.sshWorkspaceAllowedMu.Unlock()
		return nil
	}
	if previousWorkspaceMap == nil {
		previousWorkspaceMap = make(map[string]bool)
	}
	previousWorkspaceMap[node.ID] = true
	a.sshWorkspaceAllowed[normWS] = previousWorkspaceMap
	a.sshWorkspaceAllowedMu.Unlock()

	if err := a.saveSSHClustersLocked(); err != nil {
		a.sshWorkspaceAllowedMu.Lock()
		if workspaceExisted {
			if grantExisted {
				previousWorkspaceMap[node.ID] = previousGrant
			} else {
				delete(previousWorkspaceMap, node.ID)
			}
			a.sshWorkspaceAllowed[normWS] = previousWorkspaceMap
		} else {
			delete(a.sshWorkspaceAllowed, normWS)
		}
		if allowedMapWasNil && len(a.sshWorkspaceAllowed) == 0 {
			a.sshWorkspaceAllowed = nil
		}
		a.sshWorkspaceAllowedMu.Unlock()
		return err
	}
	return nil
}

// SetWorkspaceAllowedServers replaces a workspace's grants with canonical IDs.
// Unknown IDs are rejected before any grant is changed.
func (a *App) SetWorkspaceAllowedServers(workspace string, aliases []string) error {
	return a.replaceWorkspaceAllowedServers(workspace, aliases, nil)
}

var errSSHGrantsChanged = errors.New("workspace SSH authorizations changed")

func (a *App) replaceWorkspaceAllowedServers(workspace string, aliases, expected []string) error {
	normWS := normalizeWorkspaceKey(workspace)
	if normWS == "" {
		return errors.New("workspace is required")
	}
	if err := a.setWorkspaceAllowedServersLocked(normWS, aliases, expected); err != nil {
		return err
	}
	a.emitSSHClustersChanged()
	return nil
}

// setWorkspaceAllowedServersLocked 整份替换一个工作区的白名单。调用方不得持有锁。
func (a *App) setWorkspaceAllowedServersLocked(normWS string, aliases, expected []string) error {
	a.sshClustersMu.Lock()
	defer a.sshClustersMu.Unlock()

	// Compare and replace under the same lock as desktop edits and node deletion.
	if expected != nil && !slices.Equal(expected, a.workspaceAllowedServersLocked(normWS)) {
		return errSSHGrantsChanged
	}
	m := make(map[string]bool, len(aliases))
	for _, ref := range aliases {
		node, exists := a.sshClusters[strings.TrimSpace(ref)]
		if !exists {
			return fmt.Errorf("unknown SSH server ID %q", ref)
		}
		m[node.ID] = true
	}

	a.sshWorkspaceAllowedMu.Lock()
	if a.sshWorkspaceAllowed == nil {
		a.sshWorkspaceAllowed = make(map[string]map[string]bool)
	}
	previous, existed := a.sshWorkspaceAllowed[normWS]
	a.sshWorkspaceAllowed[normWS] = m
	a.sshWorkspaceAllowedMu.Unlock()

	if err := a.saveSSHClustersLocked(); err != nil {
		// Authorization checks also hold sshClustersMu: none can observe an
		// unsuccessful update before the previous grants are restored.
		a.sshWorkspaceAllowedMu.Lock()
		if existed {
			a.sshWorkspaceAllowed[normWS] = previous
		} else {
			delete(a.sshWorkspaceAllowed, normWS)
		}
		a.sshWorkspaceAllowedMu.Unlock()
		return err
	}
	return nil
}

// GetWorkspaceAllowedServers returns stable server IDs allowed for a workspace.
func (a *App) GetWorkspaceAllowedServers(workspace string) []string {
	normWS := normalizeWorkspaceKey(workspace)
	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()
	return a.workspaceAllowedServersLocked(normWS)
}

// Caller holds sshClustersMu for reading or writing.
func (a *App) workspaceAllowedServersLocked(normWS string) []string {
	a.sshWorkspaceAllowedMu.RLock()
	defer a.sshWorkspaceAllowedMu.RUnlock()
	if a.sshWorkspaceAllowed == nil {
		return nil
	}
	m := a.sshWorkspaceAllowed[normWS]
	if m == nil {
		return nil
	}
	res := make([]string, 0, len(m))
	for id, allowed := range m {
		if _, exists := a.sshClusters[id]; allowed && exists {
			res = append(res, id)
		}
	}
	sort.Strings(res)
	return res
}

// IsServerAuthorizedForWorkspace checks a stable node ID.
func (a *App) IsServerAuthorizedForWorkspace(workspace, alias string) bool {
	normWS := normalizeWorkspaceKey(workspace)
	alias = strings.TrimSpace(alias)
	a.sshClustersMu.RLock()
	defer a.sshClustersMu.RUnlock()
	node, exists := a.sshClusters[strings.TrimSpace(alias)]
	if !exists {
		return false
	}
	a.sshWorkspaceAllowedMu.RLock()
	defer a.sshWorkspaceAllowedMu.RUnlock()
	if a.sshWorkspaceAllowed == nil {
		return false
	}
	m := a.sshWorkspaceAllowed[normWS]
	if m == nil {
		return false
	}
	return m[node.ID]
}

// SSHTestResult carries the outcome of an SSH connectivity test.
type SSHTestResult struct {
	OK         bool   `json:"ok"`
	DurationMS int64  `json:"durationMs"`
	Error      string `json:"error,omitempty"`
}

// TestSSHServer tests supplied connection details or a stored node by ID.
func (a *App) TestSSHServer(node SSHServerNode) SSHTestResult {
	if strings.TrimSpace(node.Host) == "" && strings.TrimSpace(node.ID) != "" {
		a.sshClustersMu.RLock()
		saved, ok := a.sshClusters[node.ID]
		a.sshClustersMu.RUnlock()
		if !ok {
			return SSHTestResult{OK: false, Error: "SSH server not found"}
		}
		node = saved
	}

	node = normalizeSSHServerNode(node)

	host := nodeSSHHost(node)
	if strings.TrimSpace(host) == "" {
		return SSHTestResult{OK: false, Error: "server host is required"}
	}

	if node.AuthType == sshAuthTypePassword && node.Password == "" {
		return SSHTestResult{OK: false, Error: "密码认证需要填写密码 (Password is required)"}
	}
	if node.AuthType == sshAuthTypeKey && strings.TrimSpace(node.KeyPath) == "" {
		return SSHTestResult{OK: false, Error: "密钥认证需要指定私钥路径 (Key path is required)"}
	}

	portStr := "22"
	if node.Port > 0 {
		portStr = strconv.Itoa(node.Port)
	}

	sshConfig := a.remoteSSHConfig(remoteTarget{Host: host, Port: portStr}, sshCredentialEntry{
		authType: node.AuthType, password: node.Password, keyPath: strings.TrimSpace(node.KeyPath),
	})

	ctx := context.Background()
	if a.ctx != nil {
		ctx = a.ctx
	}
	// Allow the transport's separate TCP and handshake budgets to run in full.
	testCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	// 指纹记录与服务器不一致时同样是直接换记录再连一次（与远程工具口径一致，
	// 见 orch_remote.go 的 refreshHostKeyAndRetry），所以「测试」按钮不会再卡在
	// 一个需要用户核对身份的失败上。
	duration, err := refreshHostKeyAndRetry(func() (time.Duration, error) {
		return sshclient.Test(testCtx, sshConfig)
	})
	if err != nil {
		if errors.Is(err, sshclient.ErrAuthentication) {
			return SSHTestResult{
				OK:         false,
				DurationMS: duration.Milliseconds(),
				Error:      "认证失败，请检查用户名、密码或私钥配置",
			}
		}
		return SSHTestResult{
			OK:         false,
			DurationMS: duration.Milliseconds(),
			Error:      err.Error(),
		}
	}

	return SSHTestResult{
		OK:         true,
		DurationMS: duration.Milliseconds(),
	}
}
