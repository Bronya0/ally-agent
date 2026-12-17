// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Section 11: Tool batch policy (was batch_policy.go); Section 10: Edit batch plan
// (was file_edit_plan.go)
// App-owned tool-batch conflict detection: same-path mutation barriers, the
// ask/suggest exclusive-barrier rule, and
// semantic dedup of equivalent tool calls.
//
// planLocalEditBatch 把一个 edit 调用摊成多少次写入、每个写入
// 落在哪条路径（localMutationTarget）——冲突检测与真正落盘用的是同一份计划。

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	goruntime "runtime"
	"strings"

	toolshared "ally-dev/internal/tools/shared"
	openai "github.com/sashabaranov/go-openai"
)

// isFileMutationTool classifies side effects for conflict detection and plan
// accounting only.
func isFileMutationTool(name string) bool {
	switch normalizeToolName(name) {
	case "edit", "create", "delete", "remote_edit", "remote_create_file", "remote_delete_path", "remote_transfer":
		return true
	}
	return false
}

// planWorkTools are the tools whose successful call means the run did work a
// plan could have moved past. Reads (read, list_files, web_fetch, …) leave
// the plan where it is and must not make the end-of-run plan check fire, and the
// file-mutation tools are read from the mutation classifier above instead of being
// repeated here, so a new mutation tool cannot be forgotten in one of two lists.
var planWorkTools = map[string]bool{
	"command":            true,
	"remote_run_command": true,
}

// toolDidPlanWork reports whether a successful call of this tool is work the plan
// should reflect. It is the single predicate behind the end-of-run plan check.
func toolDidPlanWork(name string) bool {
	normalized := normalizeToolName(name)
	return isFileMutationTool(normalized) || planWorkTools[normalized]
}

func detectWriteBatchConflicts(cfg ConfigState, calls []openai.ToolCall) map[int]error {
	type targetRef struct {
		index   int
		display string
	}
	groups := map[string][]targetRef{}
	for i, call := range calls {
		name := normalizeToolName(call.Function.Name)
		if !isFileMutationTool(name) && name != "fetch" && name != "http_request" {
			continue
		}
		for _, target := range fileMutationTargets(cfg, call.Function.Name, call.Function.Arguments) {
			groups[target.key] = append(groups[target.key], targetRef{index: i, display: target.display})
		}
	}
	conflicts := map[int]error{}
	for _, refs := range groups {
		// Refs are appended in tool-call index order, so refs[0] is the
		// earliest mutation for this path. It executes; later same-path calls
		// are skipped and reported, mirroring E_DUPLICATE_TOOL_CALL: the model
		// sees which call won and re-sends the skipped change in a later
		// response once it knows the path's new state.
		for _, ref := range refs[1:] {
			conflicts[ref.index] = codedToolError("E_WRITE_BATCH_CONFLICT", fmt.Errorf("another file mutation for %s appears earlier in the same response; only the first one executes. This call was skipped — wait for that mutation's result, then re-send this change in a later response using current source text if it is still needed", refs[0].display))
		}
	}
	return conflicts
}

// Batch planning and reporting see the original arguments, not the executor's
// repaired copy. Use execution's exact top-level names even for incomplete
// conflict probes, but on a type mismatch use its repairs and schema gate.
// Start the retry fresh: Unmarshal may have populated part of dst on error.
func decodeBatchArguments[T any](name, arguments string, dst *T) bool {
	raw := []byte(arguments)
	if schema, ok := toolshared.BuiltinSchema(name); ok {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return false
		}
		// Purpose is not used by a typed probe; allow it to pass through
		// unchanged unless another key requires reconstructing the object.
		purpose := object["purpose"]
		delete(object, "purpose")
		if len(filterUndeclaredToolArguments(schema, object)) > 0 {
			var err error
			if purpose != nil {
				object["purpose"] = purpose
			}
			raw, err = appendRawJSONObject(make([]byte, 0, len(raw)), object)
			if err != nil {
				return false
			}
		}
	}
	if json.Unmarshal(raw, dst) == nil {
		return true
	}
	var zero T
	*dst = zero
	err, _ := decodeToolArguments(name, raw, dst)
	return err == nil
}

// planBatchWriteSource reports whether a plan call would change the plan. It
// asks the same classifier the handler runs (a blank finish is not a source), so
// the batch rule cannot drift from the tool vocabulary and a call that only reads
// the plan back never owns the batch.
func planBatchWriteSource(arguments string) bool {
	var req PlanRequest
	if !decodeBatchArguments(planToolName, arguments, &req) {
		return false
	}
	action, _, err := classifyPlanRequest(req)
	return err == nil && action != planActionRead
}

func detectToolBatchConflicts(cfg ConfigState, calls []openai.ToolCall, purposeFields ...map[string]string) map[int]error {
	conflicts := detectWriteBatchConflicts(cfg, calls)
	if len(calls) <= 1 {
		return conflicts
	}
	// ask and suggest own their batch: ask parks the run on a human answer and
	// suggest ends the run outright, so neither may share a response with calls
	// whose results the model has not seen yet. `wait` is an ordinary call and does not own its batch.
	exclusiveBarriers := []struct {
		name string
		code string
	}{
		{name: "ask", code: "E_ASK_BATCH_CONFLICT"},
		{name: "suggest", code: "E_SUGGEST_BATCH_CONFLICT"},
	}
	for _, barrier := range exclusiveBarriers {
		found := false
		for _, call := range calls {
			if normalizeToolName(call.Function.Name) == barrier.name {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		err := codedToolError(barrier.code, fmt.Errorf("%s must be the only tool call in its batch; no tool in this batch was executed", barrier.name))
		for i := range calls {
			conflicts[i] = err
		}
		return conflicts
	}
	// The plan tool takes one writer per response. Two writes in one response —
	// most plausibly a report plus the steps rewrite it provoked — run in the same
	// concurrent pool, so which one lands last is a coin flip: a steps that lands
	// after a finish rewinds the position that report had just moved, the loser's
	// intent silently disappears, and the two tool results contradict each other.
	// Keep the first write and reject the rest by name, the same shape as the
	// same-path write rule above. Read-only plan calls are not writers: several
	// reads are harmless, and identical ones are already collapsed by the dedup
	// below.
	firstPlanWrite := -1
	for i, call := range calls {
		if normalizeToolName(call.Function.Name) != planToolName || !planBatchWriteSource(call.Function.Arguments) {
			continue
		}
		if firstPlanWrite < 0 {
			firstPlanWrite = i
			continue
		}
		conflicts[i] = codedToolError("E_PLAN_BATCH_CONFLICT", fmt.Errorf("one response carries one plan write, and another plan write (toolCallIndex %d) comes earlier in this response; this call was skipped, and that earlier call may itself have been refused — read its result before sending this update in a later response", firstPlanWrite))
	}
	// One microcompact per batch. The run applies a batch's trims through a single
	// receipt written over one call id, so a second call would have its trims
	// dropped silently and keep a "queued; nothing was cleared" result the model
	// cannot tell apart from a real refusal. It rides along with other tools by
	// design; only a second microcompact is rejected.
	firstMicrocompact := -1
	for i, call := range calls {
		if !isMicrocompactTool(call.Function.Name) {
			continue
		}
		if firstMicrocompact < 0 {
			firstMicrocompact = i
			continue
		}
		conflicts[i] = codedToolError("E_MICROCOMPACT_BATCH_CONFLICT", fmt.Errorf("one response carries one microcompact; toolCallIndex %d already clears this batch's spent results. This call was skipped — send every id in that one call instead", firstMicrocompact))
	}
	// Deduplicate calls with semantically identical arguments within the same batch.
	// Models occasionally emit two or more tool calls that mean the same thing but
	// differ in JSON serialization: field order ({"url":"X","method":"GET"} vs
	// {"method":"GET","url":"X"}), whitespace ({"url": "X"} vs {"url":"X"}), or
	// default-value fields ({"url":"X"} vs {"url":"X","method":"GET"} when GET is
	// the default). Running them again wastes resources, races on side effects,
	// and complicates the model's own reasoning. Keep the first occurrence; reject
	// the rest with E_DUPLICATE_TOOL_CALL so the model can see the dedup happened
	// and stop retrying.
	//
	// The dedup key normalizes the arguments by parsing the JSON (when parseable)
	// and reserializing with sorted keys and no extra whitespace. This catches
	// field-order and whitespace differences for free. Default-value normalization
	// is intentionally NOT done here because it would require per-tool knowledge
	// and could mask legitimately different intents; the UI is responsible for
	// making any remaining differences visible.
	seen := map[string]int{}
	for i, call := range calls {
		if _, conflict := conflicts[i]; conflict {
			continue
		}
		args := call.Function.Arguments
		field := ""
		if toolshared.IsBuiltinTool(normalizeToolName(call.Function.Name)) {
			field = "purpose"
		}
		if len(purposeFields) > 0 {
			if injected := purposeFields[0][normalizeToolName(call.Function.Name)]; injected != "" {
				field = injected
			}
		}
		if field != "" {
			var object map[string]json.RawMessage
			if json.Unmarshal([]byte(args), &object) == nil && object != nil {
				delete(object, field)
				encoded, _ := json.Marshal(object)
				args = string(encoded)
			}
		}
		key := normalizeToolName(call.Function.Name) + "\x00" + normalizeToolArgsForDedup(args)
		if normalizeToolName(call.Function.Name) == mcpExecName {
			if targetKey, ok := mcpExecDedupKey(args); ok {
				key = targetKey
			}
		}
		first, ok := seen[key]
		if !ok {
			seen[key] = i
			continue
		}
		conflicts[i] = codedToolError("E_DUPLICATE_TOOL_CALL", fmt.Errorf("this tool call is a semantic duplicate of toolCallIndex %d in the same batch (same function and equivalent arguments after JSON normalization) and was skipped; reuse that result instead of re-running the identical call", first))
	}
	return conflicts
}

// normalizeToolArgsForDedup returns a canonical form of a tool-call arguments
// JSON string used only for deduplication. It parses the JSON and reserializes
// it with sorted keys and no extra whitespace, so that field-order differences
// and whitespace differences are treated as identical. If the input is not
// valid JSON, the raw string is returned unchanged so non-JSON or malformed
// arguments still dedup on exact bytes.
func normalizeToolArgsForDedup(args string) string {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" {
		return ""
	}
	if !json.Valid([]byte(trimmed)) {
		return trimmed
	}
	var parsed any
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&parsed); err != nil {
		return trimmed
	}
	canonical, err := json.Marshal(parsed)
	if err != nil {
		return trimmed
	}
	return string(canonical)
}

type fileMutationTarget struct{ key, display string }

// fileMutationTargets resolves the paths one mutation call would touch. name is
// normalized first for the same reason as isFileMutationTool: every branch
// below compares against the canonical lowercase tool names. The result is a set:
// one path, one target (see dedupeMutationTargets).
func fileMutationTargets(cfg ConfigState, name, arguments string) []fileMutationTarget {
	name = normalizeToolName(name)
	if name == "fetch" || name == "http_request" {
		var args map[string]json.RawMessage
		var saveTo string
		if json.Unmarshal([]byte(arguments), &args) == nil && json.Unmarshal(args["saveTo"], &saveTo) == nil && strings.TrimSpace(saveTo) != "" {
			if target, ok := localMutationTarget(cfg, saveTo); ok {
				return []fileMutationTarget{target}
			}
		}
		return nil
	}
	if name == "edit" {
		// The flat model-facing request carries exactly one file; conflict
		// detection and execution share the same plan boundary.
		var req FileTextEdits
		if !decodeBatchArguments(name, arguments, &req) {
			return nil
		}
		plan, err := planLocalEditBatch(cfg, []FileTextEdits{req}, localEditPlanForConflict)
		if err != nil {
			return nil
		}
		return plan.Targets
	}
	if name == "remote_transfer" {
		var transArgs RemoteTransferRequest
		if !decodeBatchArguments(name, arguments, &transArgs) {
			return nil
		}
		action := strings.ToLower(strings.TrimSpace(transArgs.Action))
		var targets []fileMutationTarget
		for _, file := range transArgs.Files {
			switch action {
			case "upload":
				target := strings.TrimSpace(transArgs.Alias)
				cleanPath := path.Clean(strings.ReplaceAll(strings.TrimSpace(file.RemotePath), "\\", "/"))
				if cleanPath != "" && cleanPath != "." {
					targets = append(targets, fileMutationTarget{key: remoteMutationKey(target, cleanPath), display: target + " · " + cleanPath})
				}
			case "download":
				if target, ok := localMutationTarget(cfg, file.LocalPath); ok {
					targets = append(targets, target)
				}
			}
		}
		return targets
	}
	// delete tools take a `paths` list; single-file tools (create, remote_edit,
	// remote_create_file) carry one `path`. The two shapes are read on separate
	// branches: a gate-rejected `path` on a delete call must never mint a phantom
	// target, while a single-path tool must never read as "touches nothing"
	// (which would silently disable the same-path write guard; a batch delete that
	// lists two overlapping paths is normalised inside the call itself, see
	// planDeleteExecution).
	var args struct {
		Alias string   `json:"alias"`
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
	}
	if !decodeBatchArguments(name, arguments, &args) {
		return nil
	}
	var paths []string
	switch name {
	case "delete", "remote_delete_path":
		paths = mutationArgumentPaths("", args.Paths)
	default:
		paths = mutationArgumentPaths(args.Path, args.Paths)
	}
	if len(paths) == 0 {
		return nil
	}
	targets := make([]fileMutationTarget, 0, len(paths))
	if strings.HasPrefix(name, "remote_") {
		target := strings.TrimSpace(args.Alias)
		for _, p := range paths {
			cleanPath := path.Clean(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
			targets = append(targets, fileMutationTarget{remoteMutationKey(target, cleanPath), target + " · " + cleanPath})
		}
		return dedupeMutationTargets(targets)
	}
	for _, p := range paths {
		target, ok := localMutationTarget(cfg, p)
		if !ok {
			continue
		}
		targets = append(targets, target)
	}
	return dedupeMutationTargets(targets)
}

// dedupeMutationTargets keeps one target per identity key. A call that names the
// same path twice — including two spellings of it — touches that path once, so a
// repeated key must not reach the conflict grouping: it would read as the call
// conflicting with itself, while a duplicated list is that call's own rule's
// business (planDeleteExecution).
func dedupeMutationTargets(targets []fileMutationTarget) []fileMutationTarget {
	seen := make(map[string]bool, len(targets))
	unique := make([]fileMutationTarget, 0, len(targets))
	for _, target := range targets {
		if seen[target.key] {
			continue
		}
		seen[target.key] = true
		unique = append(unique, target)
	}
	return unique
}

// remoteMutationKey 是远端变更目标的唯一键：批次写冲突判定与一次远端删除调用
// 内部的重复/包含归一（planDeleteExecution）共用它，所以两个判据认的是同一个身份。
func remoteMutationKey(target, remotePath string) string {
	server := strings.TrimSpace(target)
	cleanPath, err := validateRemotePath(remotePath, true)
	if err != nil {
		cleanPath = path.Clean(strings.TrimSpace(remotePath))
	}
	if windowsRemotePath(cleanPath) {
		cleanPath = strings.ToLower(cleanPath)
	}
	if rt, err := parseRemoteTarget(server); err == nil {
		server = sshCredentialKey(rt.Host, rt.Port)
	}
	return "remote:" + server + ":" + cleanPath
}

// mutationArgumentPaths 枚举「这次调用会动哪些路径」，供上面的写冲突判定使用：
// 单文件工具走 single，删除类工具走 list。它与 resolveDeletePathList 的契约
// 不同（那个要拒绝畸形请求，这个只做尽力而为的取样）：畸形请求由执行器自己拒，
// 但这里要把能看出来的目标都算进去，否则两个非法别名可以绕开同批写守卫。
func mutationArgumentPaths(single string, list []string) []string {
	paths := make([]string, 0, len(list)+1)
	if strings.TrimSpace(single) != "" {
		paths = append(paths, single)
	}
	for _, candidate := range list {
		if strings.TrimSpace(candidate) != "" {
			paths = append(paths, candidate)
		}
	}
	return paths
}

// Section 10: Edit batch plan (was file_edit_plan.go)
// The single normalization boundary shared by outer tool-batch conflict
// detection and the local edit executor. AGENTS.md locks this as the only
// place that canonicalizes an edit request for both layers.

// localEditPlanMode selects how much validation is required while constructing
// the canonical view of one model-facing edit request. Conflict analysis only
// needs physical targets and must remain conservative even for an invalid
// request; execution additionally enforces the complete edit contract.
type localEditPlanMode uint8

const (
	localEditPlanForConflict localEditPlanMode = iota
	localEditPlanForExecution
)

type localEditFilePlan struct {
	Edit         FileTextEdits
	ResolvedPath string
	Target       fileMutationTarget
}

type localEditBatchPlan struct {
	Files   []localEditFilePlan
	Targets []fileMutationTarget
}

// planLocalEditBatch is the single normalization boundary shared by outer
// tool-batch conflict detection and the local edit executor. Repeated aliases
// of one physical path become one file plan and preserve the first display
// path. All changes remain relative to the same original contents.
func planLocalEditBatch(cfg ConfigState, files []FileTextEdits, mode localEditPlanMode) (localEditBatchPlan, error) {
	if mode == localEditPlanForExecution {
		if len(files) == 0 {
			return localEditBatchPlan{}, validateModelEditToolRequest(files)
		}
		// Independent model calls each form an atomic batch; they do not share a
		// call budget.
		for _, file := range files {
			if err := validateModelEditToolRequest([]FileTextEdits{file}); err != nil {
				return localEditBatchPlan{}, withEditFileError(file.Path, err)
			}
		}
	}

	roots, err := workspaceRoots(cfg)
	if err != nil {
		return localEditBatchPlan{}, err
	}
	plan := localEditBatchPlan{
		Files:   make([]localEditFilePlan, 0, len(files)),
		Targets: make([]fileMutationTarget, 0, len(files)),
	}
	byTarget := make(map[string]int, len(files))
	for i, file := range files {
		// Execution resolves the write path exactly like create/delete do, so a
		// symlinked directory inside the workspace cannot carry the write
		// outside it (SafeWriteFile creates its temp file in filepath.Dir(path),
		// i.e. in the link's target). Conflict analysis stays lexical — it only
		// needs a stable identity, and the path guards belong to the executor.
		var resolved string
		if mode == localEditPlanForExecution {
			writePath, resolveErr := resolveWritableFilePath(roots, file.Path)
			if resolveErr != nil {
				return localEditBatchPlan{}, withEditFileError(file.Path, fmt.Errorf("file %d (%s): %w", i+1, file.Path, resolveErr))
			}
			resolved = writePath
		} else {
			resolved, _ = safeJoin(roots, file.Path)
		}
		target, targetOK := localMutationTargetFromRoots(roots, file.Path)
		if !targetOK {
			// An invalid target has no executable identity. Conflict analysis
			// leaves argument/path validation to executeTool, matching the
			// previous behavior while avoiding a guessed mutation key.
			continue
		}
		if existingIndex, exists := byTarget[target.key]; exists {
			existing := &plan.Files[existingIndex]
			existing.Edit.Changes = append(existing.Edit.Changes, file.Changes...)
			continue
		}
		byTarget[target.key] = len(plan.Files)
		plan.Targets = append(plan.Targets, target)
		plan.Files = append(plan.Files, localEditFilePlan{
			Edit: FileTextEdits{
				Path:    file.Path,
				Changes: append([]TextChange(nil), file.Changes...),
			},
			ResolvedPath: resolved,
			Target:       target,
		})
	}

	if mode == localEditPlanForExecution {
		for _, file := range plan.Files {
			if err := validateModelEditToolRequest([]FileTextEdits{file.Edit}); err != nil {
				return localEditBatchPlan{}, withEditFileError(file.Edit.Path, err)
			}
		}
	}
	return plan, nil
}

func localMutationTarget(cfg ConfigState, filePath string) (fileMutationTarget, bool) {
	roots, err := workspaceRoots(cfg)
	if err != nil {
		return fileMutationTarget{}, false
	}
	return localMutationTargetFromRoots(roots, filePath)
}

// localMutationTargetFromRoots creates a conservative physical identity for
// conflict detection. If safeJoin rejects the path, the executor will still
// reject it later; using the cleaned absolute candidate here prevents two
// invalid aliases from bypassing the same-batch write guard.
func localMutationTargetFromRoots(roots []string, filePath string) (fileMutationTarget, bool) {
	if len(roots) == 0 || strings.TrimSpace(filePath) == "" {
		return fileMutationTarget{}, false
	}
	root := roots[0]
	absPath, err := safeJoin(roots, filePath)
	if err != nil {
		if filepath.IsAbs(filePath) {
			absPath = filepath.Clean(filePath)
		} else {
			absPath = filepath.Join(root, filePath)
		}
	}
	absPath, _ = filepath.Abs(absPath)
	return fileMutationTarget{localMutationKey(absPath), filepath.ToSlash(filePath)}, true
}

// localMutationKey 是本地变更目标的唯一键：批次写冲突判定（detectWriteBatchConflicts）
// 与一次删除调用内部的重复/包含判定共用它，所以「同一批里写两次同一个文件」与
// 「一次删除里列两次同一个路径」认的是同一个身份。
func localMutationKey(absPath string) string {
	absPath, _ = filepath.Abs(absPath)
	keyPath := filepath.ToSlash(filepath.Clean(absPath))
	if goruntime.GOOS == "windows" {
		keyPath = strings.ToLower(keyPath)
	}
	return "local:" + keyPath
}
