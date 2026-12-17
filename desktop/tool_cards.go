// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolDescriptor defines a stable operation label and the card's disclosure and timing behavior.
type toolDescriptor struct {
	label      string
	expandable bool
	showTiming bool
}

const (
	mcpSearchToolKind = "toolsearch"
	// mcpExecToolKind is the envelope every MCP call now arrives in. Its card
	// shows the remote target instead of the envelope's own name.
	mcpExecToolKind = "toolexec"
)

var toolTable = map[string]toolDescriptor{
	"read":               {"Read", false, false},
	"remote_read":        {"Read", false, false},
	"edit":               {"Edit", false, false},
	"remote_edit":        {"Edit", false, false},
	"create":             {"Create", false, false},
	"remote_create_file": {"Create", false, false},
	"delete":             {"Delete", true, false},
	"remote_delete_path": {"Delete", true, false},
	"command":            {"Command", true, true},
	"remote_run_command": {"Command", true, true},
	"grep":               {"Grep", false, false},
	"list":               {"List", true, false},
	"fetch":              {"Fetch", true, true},
	"http_request":       {"Fetch", true, true},
	"web_fetch":          {"Web Fetch", true, true},
	"calculate":          {"Calculate", false, false},
	"plan":               {"Plan", false, false},
	"skill":              {"Load Skill", false, false},
	mcpSearchToolKind:    {"ToolSearch", false, false},
	mcpExecToolKind:      {"MCP", false, false},
	"ask":                {"Ask", true, false},
	"subagent":           {"Subagent", true, false},
	"ssh_cluster":        {"Cluster List", true, false},
	"service":            {"Service", true, false},
	"scheduled_task":     {"Scheduled Task", true, true},
	"remote_transfer":    {"Transfer", false, true},
	"screenshot":         {"Screenshot", true, false},
	"render_html":        {"Render", true, true},
	"suggest":            {"Suggestions", true, false},
	"wait":               {"Wait", false, true},
	"image_generate":     {"Image Generation", true, true},
	"image_edit":         {"Image Edit", true, true},
	"micro_compact":      {"MicroCompact", false, false},
}

// Keep the server identity consistent across independent SSH cards.
func isSSHTool(name string) bool {
	switch name {
	case "remote_read", "remote_edit", "remote_create_file", "remote_delete_path", "remote_run_command", "remote_transfer", "ssh_cluster":
		return true
	}
	return false
}

func toolSSHAlias(args map[string]any) string {
	if alias := str(args, "alias"); alias != "" {
		return alias
	}
	return str(args, "target") // Historical calls use the old parameter.
}

func toolKind(name string) string {
	// Execution normalizes builtin spellings; display must select the same
	// card even if the provider's original spelling is stored in the event.
	// Unknown names (including the case-sensitive MCP target) stay opaque.
	kind := toolshared.NormalizeName(name)
	switch kind {
	case "list_files":
		return "list"
	case "bash":
		return "command"
	case "replace_exact", "replace_lines":
		return "edit"
	case "start_service", "stop_service", "list_services":
		return "service"
	// The tool shipped as `microcompact` first; sessions saved before the rename
	// still carry that name, and every card rule keys on the current one.
	case "microcompact":
		return "micro_compact"
	case "batch_read", "grep":
		return kind // historical transcript kinds without dedicated cards
	}
	if _, ok := toolTable[kind]; ok {
		return kind
	}
	return name
}

func describeTool(name string) toolDescriptor {
	name = toolKind(name)
	if d, ok := toolTable[name]; ok {
		return d
	}
	if strings.HasPrefix(name, "replace_") {
		return toolTable["edit"]
	}
	if strings.HasPrefix(name, "mcp__") {
		return toolDescriptor{"MCP Tool", true, true}
	}
	return toolDescriptor{name, true, false}
}

// toolExecTarget renders a running ToolExec card's identity: the remote server
// and tool, joined the way MCP cards have always shown them. The envelope's
// arguments stream field by field, so the target is read only from a complete
// snapshot: parseToolArgs fills in recovered string prefixes for a partial one,
// and a target built from half a name would change as the call arrives.
func toolExecTarget(args map[string]any) string {
	if _, partial := args["_raw"]; partial {
		return ""
	}
	server, tool, ok := backend.SplitMcpToolID(str(args, "name"))
	if !ok {
		return ""
	}
	return server + "/" + tool
}

// toolExecArgsSummary is what the remote tool will receive, which is the part
// worth showing beside a card that already names the target.
func toolExecArgsSummary(args map[string]any) string {
	inner, ok := args["arguments"]
	if !ok || inner == nil {
		return ""
	}
	raw, err := json.Marshal(inner)
	if err != nil {
		return ""
	}
	text := string(raw)
	if text == "{}" {
		return ""
	}
	return text
}

// toolActionLabel keeps operation identity visible while reflecting its state.
func toolActionLabel(base, state string) string {
	var running, done string
	switch base {
	case "Edit":
		running, done = "Editing", "Edited"
	case "Create":
		running, done = "Creating", "Created"
	case "Delete":
		running, done = "Deleting", "Deleted"
	case "Start":
		running, done = "Starting", "Started"
	case "Stop":
		running, done = "Stopping", "Stopped"
	case "Restart":
		running, done = "Restarting", "Restarted"
	case "Read":
		running, done = "Reading", "Read"
	case "List":
		running, done = "Listing", "Listed"
	default:
		return base
	}
	switch state {
	case "running":
		return running
	case "success":
		return done
	case "error":
		return base + " failed"
	default:
		return base
	}
}

func toolState(m map[string]any) string {
	result := toolResult(m)
	if userCancelledMessage(m) || userCancelledMessage(result) {
		return "cancelled"
	}
	outcome := str(result, "outcome")
	if outcome == "" {
		outcome = str(m, "outcome")
	}
	switch outcome {
	case "succeeded":
		return "success"
	case "failed", "partial", "unknown":
		return "error"
	case "cancelled", "skipped":
		return "cancelled"
	}
	status := strings.ToLower(str(m, "status"))
	state := str(m, "toolState")
	switch {
	case (status == "error" || status == "failed") || state == "tool:error":
		return "error"
	case (status == "success" || status == "completed" || status == "done") || state == "tool:result":
		if boolOf(result, "cancelled") {
			return "cancelled"
		}
		if ok, exists := result["ok"].(bool); exists && !ok {
			return "error"
		}
		if readGrepGroupName(m) == "remote_read" && !isMCPDisplayTool(m) {
			if len(list(result, "missing")) > 0 {
				return "error"
			}
			for _, raw := range list(result, "files") {
				if file, ok := raw.(map[string]any); ok && str(file, "error") != "" {
					return "error"
				}
			}
		}
		return "success"
	case state == "tool:start" || state == "tool:update" || status == "running":
		return "running"
	}
	return "pending"
}

// isFoldableReadTool reports whether a message joins main's read-grep-list
// folding: consecutive read/grep/list tool calls collapse into one group row.
// The backend sends `list` for directory listing; main also folds
// `batch_read`, which arrives here as plain `read`. A locally trimmed card keeps
// its membership: dropping it out of the run spreads one collapsed row into as
// many rows as the run held, right after every compaction.
// toolMessageName reads the tool name off a message. A streamed update may
// carry only one of the two keys, and every caller needs the same fallback.
func toolMessageName(m map[string]any) string {
	if name := str(m, "name"); name != "" {
		return name
	}
	return str(m, "toolName")
}

// isCommandKind and isReadKind fold the local and SSH variants of one tool.
// toolKind leaves remote_* names alone, so each variant is listed here and no
// branch has to repeat the pair.
func isCommandKind(name string) bool {
	kind := toolKind(name)
	return kind == "command" || kind == "remote_run_command"
}

func isReadKind(name string) bool {
	kind := toolKind(name)
	return kind == "read" || kind == "remote_read" || kind == "batch_read"
}

func isFoldableReadTool(m map[string]any) bool {
	switch toolKind(toolMessageName(m)) {
	case "read", "batch_read", "grep", "list":
		return true
	}
	return false
}

// toolGroupEntry is one tree item in a consecutive read/search/list/command
// run. Each call has one purpose row; batch files and command output are
// disclosed only when the user opens that call.
// The panel is sized by the rows it draws, capped at groupScrollMaxHeight: a
// guessed height left blank bands under short details and clipped long ones.
const groupScrollMaxHeight float32 = 360

type toolGroupEntry struct {
	index   int
	message map[string]any
	name    string
	verb    string
	title   string
	purpose string
	args    map[string]any
	summary string
	detail  string
	state   string
}

func isFoldableToolGroupItem(m map[string]any) bool {
	return isToolRecord(m) && (isFoldableReadTool(m) || isFoldableCommand(m))
}

func readGrepGroupName(m map[string]any) string {
	return toolKind(toolMessageName(m))
}

func toolGroupReadSummary(result map[string]any) string {
	if str(result, "error") != "" {
		return ""
	}
	start, end := int(num(result, "startLine")), int(num(result, "endLine"))
	readLines := -1
	if boolOf(result, "emptyRange") {
		readLines = 0
	} else if start > 0 {
		if end >= start {
			readLines = end - start + 1
		} else if end == 0 {
			readLines = 0
		}
	} else if _, exists := result["totalLines"]; exists {
		readLines = int(num(result, "totalLines"))
	}
	if readLines < 0 {
		return ""
	}
	unit := "lines"
	if readLines == 1 {
		unit = "line"
	}
	return fmt.Sprintf("%d %s", readLines, unit)
}

func toolGroupGrepHits(result map[string]any) int {
	hits := -1
	if _, exists := result["hits"]; exists {
		hits = int(num(result, "hits"))
	} else if _, exists := result["count"]; exists {
		hits = int(num(result, "count"))
	} else if _, exists := result["matches"]; exists {
		hits = 0
		for _, raw := range list(result, "matches") {
			if match, ok := raw.(map[string]any); ok {
				hits += len(list(match, "lines"))
			} else {
				hits++
			}
		}
	}
	return hits
}

func toolGroupGrepSummary(result map[string]any) string {
	if hits := toolGroupGrepHits(result); hits >= 0 {
		return fmt.Sprintf("%d hits", hits)
	}
	return ""
}

func toolGroupListSummary(result map[string]any) string {
	count, exists := result["count"]
	if !exists || count == nil {
		count = len(list(result, "entries"))
		if count == 0 {
			count = len(list(result, "matches"))
		}
	}
	parts := []string{fmt.Sprintf(locales.Text("%v 项"), count)}
	if boolOf(result, "truncated") {
		parts = append(parts, locales.Text("已截断"))
	}
	return strings.Join(parts, "，")
}

func toolGroupResultSummary(name string, result map[string]any) string {
	switch name {
	case "read", "remote_read", "batch_read":
		return toolGroupReadSummary(result)
	case "grep":
		return toolGroupGrepSummary(result)
	case "list":
		return toolGroupListSummary(result)
	}
	return ""
}

// toolActivityGroupCard draws one card for a consecutive run of read, grep,
// list and command calls. The head message decides the wording; entries load
// their output only when opened. a11yLabel prefixes the hidden control label
// so the header stays findable by tests and assistive tooling.
func (a *desktop) toolActivityGroupCard(t *conversation, index int) {
	if index < 0 || index >= len(t.Messages) || !isFoldableToolGroupItem(t.Messages[index]) {
		return
	}
	headIsCommand := isFoldableCommand(t.Messages[index])
	baseLabel := locales.Text("读取分组 ")
	groupType := "readgroup"
	if headIsCommand {
		groupType, baseLabel = "commandgroup", locales.Text("命令分组 ")
	}
	key := fmt.Sprintf("%s-%s-%d", t.ID, groupType, index)
	st := t.uiState()
	open := st.ToolOpen[key]
	extra := func() int { return st.toolExtra[key] }
	if !open {
		st.setToolGroupExtra(key, 0)
		st.releasePanelScroll(key)
	}

	members := t.cachedTranscriptRows().groupMembers(index)
	summary := summarizeToolGroup(t, members)
	rowLabel := baseLabel + key
	if summary.mixed {
		rowLabel = locales.Text("工具分组 ") + key
	}
	// Collapsing the group forgets its children's own disclosure state; both the
	// header toggle and "Show less" drop it for the rows they hide.
	collapseChildren := func(indices []int) {
		for _, i := range indices {
			child := toolCardKey(t, i, t.Messages[i])
			delete(st.ToolOpen, child)
			delete(st.ToolOpen, child+"-purpose")
			delete(st.CommandDetails, child)
		}
	}

	// Only an open group decodes its calls, and only those it shows: a closed
	// header reads the few purposes it previews itself, and a long run is
	// decoded once for both the header and the panel.
	var entries []toolGroupEntry
	shown := len(members)
	if open {
		shown = min(len(members), 100+extra())
		entries = a.toolGroupEntries(t, members[:shown])
	}

	container := ui.Column().Key("tool-"+key).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(2))

	container.Children(func() {
		row := ui.ButtonBase().Key(key+"-header").Label(rowLabel).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(24), style.Justify(style.Start), style.Cursor(style.CursorPointer))
		row.Children(func() {
			a.toolGroupHeaderContent(t, members, summary, entries, open)
		})
		row.OnClick(func() {
			defer t.refreshTranscriptStructure(index)
			st.ToolOpen[key] = !open
			a.holdTranscriptPlace()
			if open {
				st.releasePanelScroll(key)
				collapseChildren(members)
			}
		})

		uikit.RevealStill(open, func() {
			// The panel is sized by the rows it draws, capped: a guessed height
			// left a blank band under short details. Its offset is tracked per group
			// so a rebuild after a tool event keeps the rows being read.
			ui.ScrollView().Key(key+"-entries").TrackScroll(st.panelScroll(key)).Style(style.Width(style.Fill), style.MaxHeight(groupScrollMaxHeight), style.NoShrink(true)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.MinWidth(0)).Children(func() {
					for n, entry := range entries {
						prefix := "├─"
						if n == len(entries)-1 {
							prefix = "└─"
						}
						if entry.name == "command" {
							a.toolGroupCommandEntry(t, entry, prefix)
							continue
						}
						a.toolGroupReadEntry(t, entry, prefix)
					}
				})
			})
			if remaining := len(members) - shown; remaining > 0 {
				transcriptAction(key+"-more", fmt.Sprintf("Show more (%d)", remaining)).OnClick(func() {
					st.setToolGroupExtra(key, extra()+100)
					t.refreshTranscriptStructure(index)
					a.holdTranscriptPlace()
				})
			}
			if extra() > 0 {
				transcriptAction(key+"-less", "Show less").OnClick(func() {
					a.holdTranscriptPlace()
					st.setToolGroupExtra(key, 0)
					defer t.refreshTranscriptStructure(index)
					collapseChildren(members[min(100, len(members)):])
				})
			}
		}).Key(key + "-reveal")
	})
}

// toolGroupEntries decodes the calls listed in members, in order.
func (a *desktop) toolGroupEntries(t *conversation, members []int) []toolGroupEntry {
	if len(members) == 0 {
		return nil
	}
	entries := make([]toolGroupEntry, 0, len(members))
	for _, i := range members {
		m := t.Messages[i]
		name := readGrepGroupName(m)
		state := toolState(m)
		args := parseToolArgs(str(m, "args"))
		title := toolArgSummary(name, args)
		if title == "" {
			// A trimmed card's arguments are gone; its stored title is all that is
			// left to name it.
			title = str(m, "title")
		}
		if name == "command" {
			entries = append(entries, toolGroupEntry{index: i, message: m, name: name, verb: "Command", title: title, purpose: toolPurpose(m, args), args: args, state: state})
			continue
		}
		entry := toolGroupEntry{index: i, message: m, name: name, title: title, purpose: toolPurpose(m, args), args: args, state: state}
		switch name {
		case "grep":
			entry.verb = "Grep"
		case "list":
			entry.verb = "List"
		default:
			entry.verb = "Read"
		}
		result := toolResult(m)
		entry.summary = toolGroupResultSummary(name, result)
		if state == "error" {
			entry.detail = str(result, "error")
			if entry.detail == "" {
				entry.detail = str(m, "error")
			}
		}
		// A batch is one call, even when it read many files. Legacy calls
		// without purpose still get a useful path/count fallback.
		if isReadKind(name) {
			files := list(result, "files")
			if len(list(result, "missing")) > 0 {
				entry.state = "error"
			}
			for _, raw := range files {
				if file, ok := raw.(map[string]any); ok && str(file, "error") != "" {
					entry.state = "error"
				}
			}
			if len(files) == 1 {
				if file, ok := files[0].(map[string]any); ok {
					if entry.title == "" {
						entry.title = str(file, "path")
					}
					entry.summary = toolGroupReadSummary(file)
				}
			} else if len(files) > 1 && entry.title == "" {
				entry.title = fmt.Sprintf("%d files", len(files))
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// toolGroupCompactedChip labels an entry whose arguments and result were
// replaced by a local trim, and keeps the excerpt it was replaced with on hover:
// the group row no longer draws that body anywhere else.
func toolGroupCompactedChip(m map[string]any) {
	chip := neutralChip(locales.Text(fastCompactChip))
	if body := str(m, "body"); body != "" {
		uikit.Tooltip(chip, body)
	}
}

func (a *desktop) toolGroupCommandEntry(t *conversation, entry toolGroupEntry, prefix string) {
	if entry.purpose == "" {
		a.toolGroupCommandDetail(t, entry, prefix)
		return
	}
	key := toolCardKey(t, entry.index, entry.message)
	open := t.uiState().ToolOpen[key+"-purpose"]
	a.toolPurposeDisclosure(key+"-purpose", prefix, entry.name, entry.purpose, entry.state, open).OnClick(func() {
		defer t.refreshTranscriptStructure(entry.index)
		t.uiState().ToolOpen[key+"-purpose"] = !open
		a.holdTranscriptPlace()
		if open {
			delete(t.uiState().ToolOpen, key)
			delete(t.uiState().CommandDetails, key)
		}
	})
	if open {
		a.toolGroupCommandDetail(t, entry, " ")
	}
}

func (a *desktop) toolGroupCommandDetail(t *conversation, entry toolGroupEntry, prefix string) {
	m := entry.message
	key := toolCardKey(t, entry.index, m)
	state := entry.state
	result := toolResult(m)
	open := t.uiState().ToolOpen[key]
	metadataInk := a.secondaryInk()
	if state == "error" || (result["exitCode"] != nil && num(result, "exitCode") != 0) {
		metadataInk = style.Palette.Danger
	}
	command := entry.title
	if command == "" {
		command = locales.Text("命令")
	}
	inset := toolTreeInset
	if prefix == " " {
		inset = 16
	} // Nested command under its purpose.
	button := ui.ButtonBase().Key(key+"-group-row").Style(style.Width(style.Fill), style.MinWidth(0), style.Height(24), style.Padding(1, 8, 1, inset), style.Gap(gapInline), style.Align(style.Center), style.Justify(style.Start), style.Cursor(style.CursorPointer)).Label(locales.Text("命令结果 ") + key + " " + toolStatusLabel(state) + " " + short(command, 120))
	// Same cache as toolCard: an expanded group redraws every frame, so the
	// arguments must not be decoded again on each one.
	args := entry.args
	button.Children(func() {

		ui.Text(prefix).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
		commandRow := ui.Row().Key(key+"-group-command-text").Style(style.Grow(1), style.MinWidth(0), style.Gap(gapInline), style.Align(style.Center))
		commandRow.Children(func() {
			ink := a.secondaryInk()
			disclosureIcon("terminal", ink)

			uikit.Tooltip(ui.Text(short(command, 120)).Style(style.Font(monoFamily), style.FontSize(fsTool), style.TextColor(ink), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)), command)
			if boolOf(m, "fastCompacted") {
				toolGroupCompactedChip(m)
			}
			var resultParts []string
			if code, exists := result["exitCode"]; exists {
				resultParts = append(resultParts, fmt.Sprintf("exit %v", code))
			}
			if boolOf(result, "timedOut") {
				resultParts = append(resultParts, locales.Text("超时"))
			}
			if boolOf(result, "promotedToService") {
				resultParts = append(resultParts, locales.Text("已转后台服务"))
			}
			if ms := toolDuration(m, result); ms > 0 {
				resultParts = append(resultParts, fmtDur(ms))
			}
			if len(resultParts) > 0 {
				suffix := "(" + strings.Join(resultParts, "  ") + ")"

				uikit.Tooltip(ui.Text(short(suffix, 72)).Style(style.FontSize(fsTool), style.TextColor(metadataInk), style.SingleLine(true), style.NoShrink(true)), suffix)
			}
		})
		toolStatusIcon(state)
		caret := "chevron"
		if open {
			caret = "chevrondown"
		}

		iconGlyph(caret, sizeCaretRow).Style(style.NoShrink(true), style.TextColor(a.secondaryInk()))
	})
	button.OnClick(func() {
		defer t.refreshTranscriptStructure(entry.index)
		t.uiState().ToolOpen[key] = !open
		a.holdTranscriptPlace()
		if open {
			delete(t.uiState().CommandDetails, key)
		} else if state != "pending" && state != "running" {
			a.loadCommandDetail(t, entry.index, key)
		}
	})

	if open {
		ui.Row().Key(key+"-group-output-row").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapInline)).Children(func() {

			ui.Text(" ").Style(style.Padding(0, 8, 0, inset), style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
			ui.Column().Key(key+"-group-output").Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(0, 8, 0, 0)).Children(func() {
				a.commandDetailView(t, entry.index, key, args, m)
			})
		})
	}
}

func (a *desktop) toolCard(t *conversation, index int, m map[string]any) {
	c := ui.Current()

	if reason := str(m, "trimmedReason"); reason != "" {
		// A cleared result keeps its row so the transcript still shows where it
		// sat, but it costs one muted line instead of the whole payload.
		row := ui.Row().Key("tool-"+toolCardKey(t, index, m)).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapInline), style.Align(style.Center))
		row.Children(func() {

			ui.Text(locales.Text("已清理")).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.NoShrink(true))

			uikit.Tooltip(ui.Text(short(reason, 120)).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)), reason)
		})
		return
	}
	name := toolMessageName(m)
	if name == "" {
		name = "tool"
	}
	name = toolKind(name)
	state := toolState(m)
	desc := describeTool(name)
	operation := desc.label
	if name == "remote_run_command" {
		operation = "Run"
		if state == "success" {
			operation = "Ran"
		}
	}
	// micro_compact keeps its plain name: the card counts what it cleared, and
	// the status mark already says whether the call is still running.
	if name == "edit" || name == "remote_edit" || name == "create" || name == "remote_create_file" {
		operation = toolActionLabel(operation, state)
	}
	container := ui.Column().Key("tool-"+toolCardKey(t, index, m)).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(2))
	parsed := new(argsMemo)
	args := parsed.get(str(m, "args"), parseToolArgs)
	var summary string
	switch name {
	case mcpSearchToolKind:
		summary = new(memoOf[string, string]).get(str(m, "args"), func(string) string {
			return toolArgSummary(name, args)
		})
	case mcpExecToolKind:
		summary = new(memoOf[string, string]).get(str(m, "args"), func(string) string {
			return toolExecArgsSummary(args)
		})
	case "micro_compact":
		summary = microcompactSummary(m, args)
	default:
		summary = toolArgSummary(name, args)
	}
	if name == "remote_read" && summary == "" && boolOf(m, "fastCompacted") {
		summary = str(m, "title")
	}
	purpose := toolPurpose(m, args)
	action := str(args, "action")
	if name == "service" || name == "scheduled_task" || name == "screenshot" {
		if name == "screenshot" && action == "" {
			action = "capture"
		}
		switch action {
		case "start", "stop", "restart", "read", "list", "create", "delete", "capture":
			label := strings.ToUpper(action[:1]) + action[1:]
			if name != "screenshot" {
				label = toolActionLabel(label, state)
			}
			operation += " " + label
		}
		if name == "service" {
			summary = str(args, "name")
			if summary == "" {
				summary = str(args, "id")
			}
		}
		if name == "screenshot" {
			summary = str(args, "windowTitle")
			if summary == "" && args["windowId"] != nil {
				summary = fmt.Sprint(args["windowId"])
			}
		}
	}
	// The finished call carries the target in its own metadata, but a running one
	// has to read it from the envelope: otherwise the card says ToolExec and only
	// becomes the remote target once the call returns.
	target := strings.Trim(str(m, "mcpServer")+"/"+str(m, "mcpTool"), "/")
	if name == mcpExecToolKind && target == "" {
		target = new(memoOf[string, string]).get(str(m, "args"), func(string) string {
			return toolExecTarget(args)
		})
	}
	isMCP := name != mcpSearchToolKind && (target != "" || isMCPDisplayTool(m))
	isSSH := isSSHTool(name) && !isMCP
	if isMCP {
		operation = target
		if operation == "" {
			operation = "MCP"
		}
		if name != mcpExecToolKind {
			summary = str(m, "args")
		}
	} else {
		switch name {
		case "subagent":
			summary = ""
		case "ssh_cluster":
			summary = ""
		case "remote_transfer":
			switch str(args, "action") {
			case "upload":
				operation = "Upload"
			case "download":
				operation = "Download"
			}
		}
	}
	result := toolResult(m)
	if name == "remote_transfer" && !isMCP {
		if state == "running" && m["transferTotal"] != nil {
			total := int64(num(m, "transferTotal"))
			done := min(int64(num(m, "transferBytes")), total)
			// The last write can still fail during close or atomic replacement.
			percent := min(99, int(100*float64(done)/float64(max(1, total))))
			summary = fmt.Sprintf("%d%% · %s / %s · %s", percent, fmtBytes(done), fmtBytes(total), summary)
		} else if state == "success" && result["totalBytes"] != nil {
			summary += " · 100% · " + fmtBytes(int64(num(result, "totalBytes")))
		}
	}
	if name == "delete" || name == "remote_delete_path" {
		if counted := deleteBatchSummary(result); counted != "" {
			summary = counted
		}
	}
	if name == "ask" && !isMCP {
		questions := list(args, "questions")
		if len(questions) == 0 {
			questions = list(result, "questions")
		}
		if len(questions) == 1 {
			summary = "1 question"
		} else if len(questions) > 1 {
			summary = fmt.Sprintf("%d questions", len(questions))
		}
	}
	filePath := ""
	if (name == "edit" || name == "create") && !isMCP {
		filePath = toolFilePath(args, result)
		if summary == "" {
			summary = filePath
			if files := list(args, "files"); len(files) > 1 {
				summary = fmt.Sprintf("%d files", len(files))
			}
		}
	}
	if name == "scheduled_task" {
		summary = strings.TrimPrefix(a.scheduledTaskSummary(args, result), action+" · ")
		if summary == action {
			summary = ""
		}
	}
	if name == "service" && str(args, "action") == "read" {
		summary = strings.TrimPrefix(a.serviceReadSummary(args, result), "read · ")
		if summary == "read" {
			summary = ""
		}
	}
	expandable := desc.expandable && !isMCP && name != "screenshot" && name != "image_generate" && name != "image_edit"
	if isMCP {
		desc.showTiming = true
	}
	key := str(m, "toolCallId")
	if key == "" {
		key = fmt.Sprintf("%s-%d", t.ID, index)
	}
	open := expandable && t.uiState().ToolOpen[key]
	p := a.currentPalette()
	// Tool rows mirror main's .rich-tool-card: transparent, borderless, with a
	// hanging status icon; the row itself carries the 6px rhythm below.
	container.Children(func() {
		row := ui.ButtonBase().Key(key+"-header").Style(style.Width(style.Fill), style.Height(24), style.Gap(gapTight), style.Align(style.Center), style.Justify(style.Start), style.MinWidth(0)).Label(locales.Text("工具详情 ") + key)
		if expandable || filePath != "" {

			row.Style(style.Cursor(style.CursorPointer))
		}
		if filePath != "" {
			uikit.Tooltip(row, locales.Text("在编辑器打开 ")+filePath)
			row.OnClick(func() { a.openToolFile(t, filePath) })
		}
		row.Hidden(name == "suggest").Children(func() {
			if name != "subagent" {
				toolStatusGutter(state)
			}

			if isSSH {

				ui.Text("SSH").Key(key+"-ssh").Style(style.FontSize(fsTool), style.TextColor(p.accent), style.NoShrink(true), style.LineHeight(1.4), style.NoWrap(true))
			}

			if isMCP {

				ui.Text("MCP").Style(style.FontSize(fsTool), style.TextColor(p.accent), style.NoShrink(true), style.LineHeight(1.4), style.NoWrap(true))

				label := ui.Text(operation).Key(key+"-mcp-tool").Style(style.FontSize(fsTool), style.TextColor(p.accent), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
				uikit.Tooltip(label, operation)
			} else {
				color := p.accent
				if name == "micro_compact" {

					disclosureIcon("purify", color)
				}
				if name == "delete" || name == "remote_delete_path" {
					color = style.Palette.Danger
				}

				ui.Text(operation).Style(style.FontSize(fsTool), style.TextColor(color), style.NoShrink(true), style.LineHeight(1.4), style.NoWrap(true))
			}
			if summary != "" {

				if isCommandKind(name) {
					text := short(summary, 120)
					label := ui.Spans(codeSpansWithBase(text, "command.sh", commandLineInk(ui.Untrack(c.Theme), a.secondaryInk()))).Key(key+"-summary").Style(style.FontSize(fsTool), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
					uikit.Tooltip(label, summary)
				} else if isMCP {
					ui.Row().Key(key+"-mcp-summary").Style(style.MinWidth(0), style.MaxWidth(style.Percent(20)), style.Shrink(1), style.Align(style.Center)).Children(func() {
						color := a.secondaryInk()

						ui.Text("(").Style(style.FontSize(fsTool), style.TextColor(color), style.NoShrink(true))

						label := ui.Text(summary).Key(key+"-summary").Style(style.FontSize(fsTool), style.TextColor(color), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
						uikit.Tooltip(label, summary)

						ui.Text(")").Style(style.FontSize(fsTool), style.TextColor(color), style.NoShrink(true))
					})
				} else {
					text := summary
					if name != "ask" && summaryTakesParens(name) {
						text = "(" + text + ")"
					}
					color := a.secondaryInk()
					if name == "edit" || name == "create" || name == "delete" || name == "remote_edit" || name == "remote_create_file" || name == "remote_delete_path" {
						color = color.Mix(ui.Untrack(c.Theme).Text, 0.4)
					}

					label := ui.Text(text).Key(key+"-summary").Style(style.FontSize(fsTool), style.TextColor(color), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
					uikit.Tooltip(label, toolSummaryTip(name, summary, m))
				}
			}

			if isSSH && name != "ssh_cluster" {
				if alias := toolSSHAlias(args); alias != "" {

					label := ui.Text(alias).Key(key+"-ssh-alias").Style(style.FontSize(fsTool-2), style.TextColor(a.secondaryInk()), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.MaxWidth(style.Percent(24)), style.NoShrink(true))
					uikit.Tooltip(label, alias)
				}
			}

			if name == "screenshot" || name == "image_generate" || name == "image_edit" {
				if w, h := int(num(result, "width")), int(num(result, "height")); w > 0 && h > 0 {

					ui.Textf("%d × %d", w, h).Style(style.FontSize(fsAux), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
				if size := int64(num(result, "bytes")); size > 0 {

					ui.Text(fmtBytes(size)).Style(style.FontSize(fsAux), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
			}

			if isCommandKind(name) {
				// Exit status describes the command, so it sits right
				// after it (and the SSH alias), before the purpose at the far edge.
				if code, exists := result["exitCode"]; exists {

					ui.Textf("exit %v", code).Style(style.FontSize(fsTool-2), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
				if boolOf(result, "timedOut") {
					neutralChip(locales.Text("超时"))
				}
				if boolOf(result, "promotedToService") {
					neutralChip(locales.Text("已转后台服务"))
				}
			}
			// SSH timings follow the server alias; local command timing follows
			// its exit status. Completed calls keep the reported duration.

			if name == "command" || isSSH {
				ms := toolDuration(m, result)
				if started, ok := m["startedAt"].(time.Time); isSSH && state == "running" && ok {
					now := secondClock()
					toolDurationLabel(func() string { return fmtDur(max(1, now().Sub(started).Milliseconds())) }, a.secondaryInk())
				} else if ms > 0 || state == "success" || state == "error" || state == "cancelled" {
					toolDurationLabel(fmtDur(ms), a.secondaryInk())
				}
			}
			if name == "wait" && state == "running" {
				if started, ok := m["startedAt"].(time.Time); ok {
					now := secondClock()
					seconds := int(num(args, "seconds"))
					ui.Text(func() string {
						return fmt.Sprintf(locales.Text("剩余 %ds"), max(0, seconds-int(now().Sub(started).Seconds())))
					}).Style(style.FontSize(fsTool-2), style.TextColor(a.secondaryInk()), style.NoShrink(true))
				}
			}

			if name == "fetch" || name == "http_request" || name == "web_fetch" {
				if status := int(num(result, "status")); status > 0 {

					ui.Textf("%d", status).Style(style.FontSize(fsAux), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
				if size := int64(num(result, "bytesRead")); size > 0 {

					ui.Text(fmtBytes(size)).Style(style.FontSize(fsAux), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
			}
			chips := toolChips(name, state, args, result)
			if isMCP || name == "subagent" {
				chips = nil
			}

			for _, extra := range chips {
				if (name == "edit" || name == "remote_edit") && strings.HasPrefix(extra, "+") {
					parts := strings.Fields(extra)
					if len(parts) > 0 {
						ui.Text(parts[0]).Style(style.FontSize(fsAux), style.TextColor(style.Palette.Success), style.NoWrap(true))
					}
					if len(parts) > 1 {
						ui.Text(parts[1]).Style(style.FontSize(fsAux), style.TextColor(style.Palette.Danger), style.NoWrap(true))
					}
				} else if name == "calculate" {

					ui.Text(extra).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.NoWrap(true))
				} else {
					neutralChip(extra)
				}
			}
			if boolOf(m, "fastCompacted") {
				if name == "remote_read" {
					toolGroupCompactedChip(m)
				} else {
					neutralChip(locales.Text(fastCompactChip))
				}
			}
			// Command and SSH durations are already beside their metadata.

			if desc.showTiming && name != "command" && !isSSH {
				if ms := toolDuration(m, result); ms > 0 || state == "success" || state == "error" || state == "cancelled" {

					ui.Text(fmtDur(ms)).Style(style.FontSize(fsTool-2), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
			}

			if purpose != "" {
				// The facts stay on the left; the reason hangs at the row's right edge,
				// where it can be skipped without breaking the sentence before it.
				ui.Box().Style(style.Grow(1), style.MinWidth(12))
				// The reason reads at the size and ink of a folded group's description:
				// every card shows it the same way, and at that size it has to be able
				// to give way instead of pushing past the row's end.

				label := ui.Text(purpose).Key(key+"-purpose").Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
				if isMCP {

					label.Style(style.MaxWidth(style.Percent(45)))
				}
				uikit.Tooltip(label, purpose)
			}
		})
		if isMCP || name == mcpSearchToolKind {
			return // Result payloads stay in model context.
		}

		if expandable {
			row.OnClick(func() {
				t.uiState().ToolOpen[key] = !open
				a.holdTranscriptPlace()
				if name == "command" {
					if open {
						delete(t.uiState().CommandDetails, key)
					} else if state != "pending" && state != "running" {
						a.loadCommandDetail(t, index, key)
					}
				}
				t.refreshTranscriptStructure(index)
			})
		}
		// Local command output (including failures) is entirely demand-loaded.
		if name == "command" {
			if open {
				a.commandDetailView(t, index, key, args, m)
			}
			return
		}
		body := ui.Column().Key(key+"-body").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapTight))
		inset := float32(0)
		if name == "create" || name == "remote_create_file" {
			inset += 4
		}

		body.Style(style.Padding(0, 0, 0, inset))
		body.Children(func() {

			switch {
			case name == "subagent":
				// The card that says what ran is the sub-agent's own, so it comes
				// first: a cancelled or failed call still draws the runs it
				// spawned, and only a call that never spawned one falls back to
				// the plain notice.
				rows := t.uiState().transcriptRows
				if rows == nil {
					rows = newTranscriptRows(t)
				}
				children := rows.childrenOf(str(m, "toolCallId"))
				task := str(args, "task")
				for _, n := range children {
					a.subagentRow(t, n, t.Messages[n], task)
				}
				if len(children) == 0 {
					a.subagentCardLine("subagent-task", task)
					if summary := str(result, "summary"); open && summary != "" {
						fieldNote(summary, a.secondaryInk())
					}
					switch state {
					case "cancelled":
						cancelledResult(a.secondaryInk())
					case "error":
						toolErrorNotice(m, result)
					}
				}
			case state == "cancelled" && !toolResultBody(result):
				cancelledResult(a.secondaryInk())
			case state == "error" && !toolCardKeepsOwnBody(name, result):
				toolErrorNotice(m, result)
			case (name == "edit" || name == "remote_edit") && len(list(result, "files")) > 0:
				for n, item := range list(result, "files") {
					if file, ok := item.(map[string]any); ok {
						if len(list(result, "files")) > 1 {
							path := str(file, "path")
							if name == "edit" && path != "" {
								transcriptAction(fmt.Sprintf("%s-file-%d-open", key, n), path).OnClick(func() { a.openToolFile(t, path) })
							} else {

								ui.Text(path).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
							}
						}
						a.diffBlock(fmt.Sprintf("%s-file-%d", key, n), str(file, "diff"), true)
					}
				}
			case name == "remote_read":
				toolReadTree(args, result, a.secondaryInk())
				if state == "error" {
					reason := str(result, "error")
					if reason == "" {
						reason = str(m, "error")
					}
					if reason == "" {
						reason = str(m, "body")
					}
					notice("error", reason, a.secondaryInk())
				}
			case name == "delete" || name == "remote_delete_path":
				toolDeleteTree(args, result, state, a.secondaryInk())
				if state == "error" {
					reason := str(m, "error")
					if reason == "" {
						reason = str(result, "error")
					}
					notice("error", reason, a.secondaryInk())
				}
			case (name == "edit" || name == "remote_edit") && str(result, "diff") != "":
				a.diffBlock(key+"-diff", str(result, "diff"), true)
			case name == "create" || name == "remote_create_file":
				content := str(args, "content")
				if content == "" {
					content = str(result, "content")
				}
				preview := new(createPreviewMemo).get(content, func(content string) createPreview {
					return createPreview{
						startLine: max(1, strings.Count(strings.TrimRight(content, "\n"), "\n")+2-createPreviewLines),
						content:   tailLines(content, createPreviewLines),
					}
				})
				if start := int(num(m, "createPreviewStartLine")); boolOf(m, "createPreviewTrimmed") && start > 0 {
					preview.startLine = start
				}
				content = preview.content
				if content != "" {
					// One shape from the first streamed line to the result: a fixed-height
					// box while the file was still arriving left a short card taller than its
					// finished form, and finishing pulled everything below it up.
					toolSourceWindow(key+"-source", content, str(args, "path"), preview.startLine, a.secondaryInk())
				}
			case name == "suggest":
				ui.Row().Style(style.Wrap(true), style.Gap(gapInline)).Children(func() {
					for _, raw := range list(result, "items") {
						text := fmt.Sprint(raw)

						suggestionButton(text, a.secondaryInk()).OnClick(func() {
							t.setDraft(text)
							if a.core != nil {
								a.send(t, text)
							}
						})
					}
				})
			case name == "service" || name == "scheduled_task" || name == "ssh_cluster":
				a.toolResourceCards(key, name, result, open)
			case name == "remote_transfer":
				a.toolTransferBody(result)
			case name == "fetch" || name == "http_request" || name == "web_fetch":
				// Network tool summaries stay on the header line.
			case name == "render_html":
				html := str(args, "html")
				if state == "running" || state == "pending" {
					// 工具还没回，没有结果就没有可载入的页面；把已经到达的 HTML 尾部显示
					// 出来，让人看见页面在长，而不是只看到一个等着点的空按钮。
					if strings.TrimSpace(html) == "" {

						ui.Text(locales.Text("正在生成页面…")).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
					} else {
						toolCodeWindow(key+"-html-stream", tailLines(html, 18), true, "preview.html", a.secondaryInk())
					}
					break
				}
				a.toolHTMLView(t, m, args)
				ui.Row().Style(style.Gap(gapField)).Children(func() {
					flat(locales.Text("导出 HTML")).OnClick(func() { a.exportHTML("preview.html", html) })
					flat(locales.Text("在浏览器打开")).OnClick(func() { a.openHTMLPreview(t.Workspace, html) })
				})
				if open {
					toolCodeWindow(key+"-html-source", html, true, "preview.html", a.secondaryInk())
				}

			case name == "image_generate" || name == "image_edit" || name == "screenshot":
				// Metadata belongs to the title; captured/generated images remain below.
			case name == "ask":
				// The live form belongs to the composer, not a virtual transcript row.
				if state != "running" {
					toolAskSummary(key, args, result)
				}
			case name == "skill":
				if path := str(result, "path"); path != "" {
					fieldNote(path, a.secondaryInk())
				}
			case name == "plan":
				// The shared plan panel below the timeline owns the steps.
			case expandable && !open:
				lines := 4
				if isCommandKind(name) {
					// A command's detail is the tail of its output; one line says what
					// it printed, and expanding the card still shows all of it.
					lines = 1
				}
				if preview := toolPreview(name, args, result, lines); preview != "" {
					toolCodeWindow(key+"-preview", preview, false, "", a.secondaryInk())
				}
			case expandable && open:
				a.toolBody(t, index, name, args, result, m)
			}
		})
		a.messageAttachments(t, m)
		for _, warning := range list(result, "warnings") {
			toolWarning(fmt.Sprint(warning), a.secondaryInk())
		}
		if validation := str(result, "validation"); strings.HasPrefix(validation, "自动校验失败") {
			toolWarning(strings.TrimSpace(strings.TrimPrefix(validation, "自动校验失败（文件已写入）：")), a.secondaryInk())
		}
	})
}

// easeInOut is the cubic ease-in-out main's tool-svg-blink runs under:
// slow at both ends, so the dot dwells at full and dim instead of sweeping
// past them.
func easeInOut(t float32) float32 {
	if t < 0.5 {
		return 4 * t * t * t
	}
	u := 2 - 2*t
	return 1 - u*u*u/2
}

const toolStatusDot = 6

func toolStatusLabel(state string) string {
	switch state {
	case "success":
		return locales.Text("已完成")
	case "error":
		return locales.Text("失败")
	case "running":
		return locales.Text("运行中")
	case "cancelled":
		return locales.Text("已取消")
	}
	return locales.Text("等待中")
}

func toolStatusGutter(state string) {
	ui.Box().Style(style.Position(style.Absolute), style.Left(-16), style.Top(0), style.Width(16), style.Height(style.Percent(100)), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
		toolStatusIcon(state)
	})
}

func toolStatusIcon(state string) {
	label := toolStatusLabel(state)
	mark := ui.Box().Style(style.Width(16), style.Height(16), style.Align(style.Center), style.Justify(style.Center)).Label(label).Children(func() {
		switch state {
		case "running":
			color := style.Palette.Accent
			// Drawn instead of a Loop on a box: Loop asks for a frame that
			// rebuilds the whole view, which a thinking model would do at the
			// display's rate. Reduced motion keeps the dot steady.
			still := uikit.StillMotion()
			ui.Box().Style(style.Width(toolStatusDot), style.Height(toolStatusDot)).Draw(func(p *ui.Painter, r ui.Rect) {
				level := float32(0.75)
				if !still {
					p.AnimationFrameRate(30)
					ms := float64(p.Now().UnixMilli()%1200) / 1200
					tri := ms * 2
					if tri > 1 {
						tri = 2 - tri
					}
					level = 0.3 + 0.7*easeInOut(float32(tri))
				}
				p.Fill(r, color.Alpha(level), toolStatusDot/2)
			})
		default:
			tone := pillNeutral
			switch state {
			case "success":
				tone = pillOK
			case "error":
				tone = pillDanger
			}
			ui.Box().Style(style.Width(toolStatusDot), style.Height(toolStatusDot), style.Radius(toolStatusDot/2), style.Background(pillDotColor(tone)))
		}
	})
	uikit.Tooltip(mark, label)
}

func parseToolArgs(raw string) map[string]any {
	out := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if json.Unmarshal([]byte(raw), &out) != nil {
		// Streaming arguments may end inside a JSON string. Decode complete
		// fields and the available content prefix without inventing a suffix.
		dec := json.NewDecoder(strings.NewReader(raw))
		if _, err := dec.Token(); err == nil {
			for dec.More() {
				token, err := dec.Token()
				if err != nil {
					break
				}
				key, ok := token.(string)
				if !ok {
					break
				}
				var value any
				if err := dec.Decode(&value); err != nil {
					// 流式参数会在某个字符串中间断掉，断在哪个字段都可能：把已经到达的
					// 那一段交出去，而不是整个字段丢掉。以前这里只认 content，于是
					// render_html 的 html 字段永远取不到前缀，卡片只能显示一个空按钮，
					// 直到工具跑完才突然出现成品。
					if err == io.ErrUnexpectedEOF || err == io.EOF {
						rest := strings.TrimSpace(raw[dec.InputOffset():])
						rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
						if strings.HasPrefix(rest, "\"") {
							for cut := len(rest); cut > 1 && cut >= len(rest)-6; cut-- {
								var text string
								if json.Unmarshal([]byte(rest[:cut]+"\""), &text) == nil {
									out[key] = text
									break
								}
							}
						}
					}
					break
				}
				out[key] = value
			}
		}
		out["_raw"] = raw
		return out
	}
	return out
}

// summaryTakesParens keeps one rule for cards whose summary counts things: the
// count stands on its own, the paths and files it covers are listed inside.
func summaryTakesParens(name string) bool {
	switch name {
	case "delete", "remote_delete_path", "remote_transfer", "micro_compact":
		return false
	}
	return true
}

// microcompactReceipt holds the counters a finished call reports.
type microcompactReceipt struct {
	cleared, freed, unknown, skipped int
	hasFreed                         bool
	note                             string
}

func microcompactReceiptText(m map[string]any) string {
	// Ingestion moves plain-text tool results out of body.
	if text := str(toolResult(m), "_text"); text != "" {
		return text
	}
	return str(m, "body")
}

// microcompactSummary describes what a finished call did: how many results it
// cleared and what that freed. A call that cleared nothing says why instead,
// since that is the part the user needs. The receipt is authoritative once the
// call returns, so a running card falls back to the request's own list, and a
// half-streamed one shows nothing rather than a number that is still growing.
func microcompactSummary(m, args map[string]any) string {
	text := microcompactReceiptText(m)
	if text == "" {
		if _, partial := args["_raw"]; partial {
			return ""
		}
		if n := len(list(args, "trims")); n > 0 {
			return fmt.Sprintf("%d items", n)
		}
		return ""
	}
	receipt, ok := parseMicrocompactReceipt(text)
	if !ok {
		return ""
	}
	if receipt.cleared == 0 {
		return short(receipt.note, 120)
	}
	parts := []string{fmt.Sprintf("%d items", receipt.cleared)}
	if receipt.hasFreed {
		parts = append(parts, "freed "+tokenUnits(receipt.freed))
	}
	if receipt.unknown > 0 {
		parts = append(parts, fmt.Sprintf("%d unknown", receipt.unknown))
	}
	if receipt.skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", receipt.skipped))
	}
	return strings.Join(parts, " · ")
}

// toolSummaryTip keeps the raw receipt behind a micro_compact summary, whose
// numbers are abbreviated; every other summary is already its own tip.
func toolSummaryTip(name, summary string, m map[string]any) string {
	if name == "micro_compact" {
		if text := microcompactReceiptText(m); text != "" {
			return text
		}
	}
	return summary
}

// parseMicrocompactReceipt reads the `key=value | key=value` line the tool
// returns. Receipts written before the tool's rename carry its old name, so
// both prefixes are accepted.
func parseMicrocompactReceipt(body string) (microcompactReceipt, bool) {
	var receipt microcompactReceipt
	rest := ""
	for _, prefix := range []string{"// micro_compact | ", "// microcompact | "} {
		if trimmed, ok := strings.CutPrefix(body, prefix); ok {
			rest = trimmed
			break
		}
	}
	if rest == "" {
		return receipt, false
	}
	rest, _, _ = strings.Cut(rest, "\n")
	for _, field := range strings.Split(rest, " | ") {
		key, value, _ := strings.Cut(field, "=")
		switch key {
		case "cleared":
			receipt.cleared = receiptCount(value)
		case "freed":
			if freed, err := strconv.Atoi(value); err == nil && freed >= 0 {
				receipt.freed, receipt.hasFreed = freed, true
			}
		case "unknown":
			receipt.unknown = receiptCount(value)
		case "skipped":
			receipt.skipped = receiptCount(value)
		case "note":
			receipt.note = unquoteReceiptNote(value)
		}
	}
	return receipt, true
}

// receiptCount reads one counter; a malformed field reads as zero so the card
// still shows the rest.
func receiptCount(value string) int {
	n, _ := strconv.Atoi(value)
	return n
}

// unquoteReceiptNote strips the quoting a note carries so it reads as a
// sentence; an unquoted value is kept as-is.
func unquoteReceiptNote(value string) string {
	if note, err := strconv.Unquote(value); err == nil {
		return note
	}
	return value
}

// deleteBatchSummary counts what the batch actually removed. Files and
// directories read differently, so the header says which of each was hit; a
// batch that removed nothing keeps the request's path count instead.
func deleteBatchSummary(result map[string]any) string {
	files, dirs := 0, 0
	for _, item := range list(result, "paths") {
		row, ok := item.(map[string]any)
		if !ok || !boolOf(row, "ok") || boolOf(row, "absent") {
			continue
		}
		// The tool reports "directory" for folders; symlinks and plain files
		// count as files.
		if strings.HasPrefix(strings.ToLower(str(row, "kind")), "dir") {
			dirs++
		} else {
			files++
		}
	}
	var parts []string
	if files > 0 {
		parts = append(parts, countLabel(files, "file"))
	}
	if dirs > 0 {
		parts = append(parts, countLabel(dirs, "dir"))
	}
	return strings.Join(parts, ", ")
}

func countLabel(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

func toolArgSummary(name string, args map[string]any) string {
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := args[k]; ok {
				switch x := v.(type) {
				case string:
					if strings.TrimSpace(x) != "" {
						return x
					}
				case float64:
					return trimZero(x)
				}
			}
		}
		return ""
	}
	switch name {
	case "command", "remote_run_command":
		return pick("command", "cmd")
	case "edit", "create", "read", "remote_read", "remote_edit", "remote_create_file":
		if p := pick("path", "file_path", "file"); p != "" {
			return p
		}
		if name == "remote_read" {
			files := list(args, "files")
			if len(files) == 1 {
				if file, ok := files[0].(map[string]any); ok {
					return str(file, "path")
				}
			} else if len(files) > 1 {
				return fmt.Sprintf("%d files", len(files))
			}
		}
		if paths, ok := args["paths"].([]any); ok && len(paths) > 0 {
			return fmt.Sprintf("%d paths", len(paths))
		}
	case "delete", "remote_delete_path":
		// 外层只说删几个，具体路径在展开后的正文里，和 SSH 传输一个口径。
		count := len(list(args, "paths"))
		if count == 0 && pick("path", "file_path", "file") != "" {
			count = 1
		}
		switch count {
		case 0:
			return ""
		case 1:
			return "1 path"
		default:
			return fmt.Sprintf("%d paths", count)
		}
	case "grep":
		return pick("pattern")
	case "list":
		return pick("path")
	case "fetch", "http_request", "web_fetch":
		method := strings.ToUpper(str(args, "method"))
		if method == "" {
			method = "GET"
		}
		if url := pick("url"); url != "" {
			return method + " " + url
		}
		return method
	case "calculate":
		return pick("expression")
	case "plan":
		for _, step := range list(args, "steps") {
			if title, ok := step.(string); ok && title != "" {
				return title
			}
		}
		return pick("finish")
	case "skill":
		return pick("name", "skill")
	case mcpSearchToolKind:
		// History recorded before the rename still carries "names"; read both so an
		// old ToolSearch card keeps its summary.
		values := list(args, "query")
		if len(values) == 0 {
			values = list(args, "names")
		}
		var ids []string
		for _, value := range values {
			if id, ok := value.(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
		return strings.Join(ids, ", ")
	case "ask":
		return pick("question")
	case "subagent":
		return pick("description", "task", "prompt")
	case "remote_transfer":
		// 外层只说传了几个文件；路径与结果都在展开后的正文里，不重复。
		switch count := len(list(args, "files")); count {
		case 0:
			return ""
		case 1:
			return "1 file"
		default:
			return fmt.Sprintf("%d files", count)
		}
	case "service":
		return pick("action", "name", "id")
	case "scheduled_task":
		return pick("action", "name")
	case "render_html":
		return pick("title")
	case "image_generate", "image_edit":
		return pick("prompt")
	case "wait":
		if v := pick("seconds"); v != "" {
			return v + "s"
		}
	}

	return pick("path", "name", "title", "action")
}

// normalizeToolMessage runs at ingestion, replacing the wire JSON with its
// decoded value. Keep one representation rather than a raw string plus a cache.
func normalizeToolMessage(m map[string]any) {
	raw, ok := m["result"].(string)
	if !ok {
		if result, exists := m["result"].(map[string]any); exists {
			m["result"] = unwrapToolResult(result)
			return
		}
		raw, ok = m["body"].(string)
	}
	if !ok || raw == "" {
		return
	}
	var decoded map[string]any
	if json.Unmarshal([]byte(raw), &decoded) != nil || decoded == nil {
		decoded = map[string]any{"_text": raw}
	}
	m["result"] = unwrapToolResult(decoded)
	// Result events used to retain the same wire string in body as well.
	if body, ok := m["body"].(string); ok && body == raw && str(m, "toolState") != "tool:error" {
		delete(m, "body")
	}
}

// toolResult only reads values normalized at live/history ingestion.
func toolResult(m map[string]any) map[string]any {
	result, _ := m["result"].(map[string]any)
	return result
}

// toolResultBody reports whether a cancelled call brought anything its card can
// still draw. The envelope's verdict (ok/outcome/cancelled/error/errorCode/
// warnings) and a raw text body are not data, and neither is an empty payload:
// without data the card falls back to the plain "用户已取消" notice instead of
// drawing an empty tree.
func toolResultBody(result map[string]any) bool {
	for key, value := range result {
		switch key {
		case "ok", "outcome", "cancelled", "error", "errorCode", "warnings", "_text":
			continue
		}
		if toolResultContent(value) {
			return true
		}
	}
	return false
}

// toolResultContent reports whether a payload value is something a card can
// draw: an empty list, map or string leaves it nothing.
func toolResultContent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

// toolCardKeepsOwnBody reports whether a failed call has a card that still
// draws its own data: a delete or read tree, or the file table of a batch
// transfer, which lists what moved and what did not. Those explain the failure
// better than one line of error text; everything else shows the notice.
func toolCardKeepsOwnBody(name string, result map[string]any) bool {
	switch name {
	case "delete", "remote_delete_path", "remote_read":
		return true
	case "remote_transfer":
		return len(list(result, "files")) > 0
	}
	return false
}

// The runtime wraps every tool payload in {ok, data}; keep the envelope
// out of presentation while retaining errors for failed operations.
func unwrapToolResult(raw map[string]any) map[string]any {
	if data, ok := raw["data"].(map[string]any); ok {
		// These are UI-owned maps. Merge envelope metadata in place instead of
		// allocating and copying the entire payload on every render.
		out := data
		if outcome, ok := raw["outcome"]; ok {
			out["outcome"] = outcome
		}
		for _, k := range []string{"error", "errorCode", "ok", "warnings"} {
			if _, exists := out[k]; !exists && raw[k] != nil {
				if k != "ok" || raw[k] == false {
					out[k] = raw[k]
				}
			}
		}
		return out
	}
	return raw
}

func resultText(result map[string]any) string {
	for _, k := range []string{"output", "stdout", "text", "content", "body", "_text", "summary", "message", "error"} {
		if v, ok := result[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	if raw, err := json.MarshalIndent(result, "", "  "); err == nil && len(result) > 0 {
		return string(raw)
	}
	return ""
}

// commandOutput keeps protocol metadata out of the terminal transcript.
func commandOutput(result map[string]any) string {
	return commandOutputFromKey(commandKey(result))
}

// Walk the original fields from the end, without copying a potentially large
// command transcript just to display its last few nonblank lines.
func commandResultPreview(result map[string]any, lines int) string {
	if lines <= 0 {
		return ""
	}
	key := commandKey(result)
	kept := make([]string, 0, lines)
	for _, part := range [...]string{key.raw, key.text, key.stderr, key.stdout, key.output} {
		for part != "" && len(kept) < lines {
			index := strings.LastIndexByte(part, '\n')
			row := part[index+1:]
			row = strings.Join(strings.FieldsFunc(row, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == '\f' || r == '\v' }), " ")
			if row != "" {
				kept = append(kept, row)
			}
			if index < 0 {
				break
			}
			part = part[:index]
		}
		if len(kept) >= lines {
			break
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return strings.Join(kept, "\n")
}

// stripBlankLines drops empty and whitespace-only lines. Shell output arrives
// padded with blank lines that make the transcript look ragged; main's terminal
// view trims them the same way.
func stripBlankLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func toolChips(name, state string, args, result map[string]any) []string {
	var chips []string
	if name == "read" || name == "batch_read" || name == "grep" || name == "list" {
		return nil
	}
	switch name {
	case "edit", "remote_edit":
		if state == "success" {
			added := int(num(result, "addedLines"))
			removed := int(num(result, "removedLines"))
			if added > 0 || removed > 0 {
				chips = append(chips, fmt.Sprintf("+%d -%d", added, removed))
			}
		}
	case "calculate":
		if v, ok := result["text"]; ok {
			chips = append(chips, "= "+fmt.Sprint(v))
		} else if v, ok := result["value"]; ok {
			chips = append(chips, "= "+fmt.Sprint(v))
		} else if v, ok := result["result"]; ok {
			chips = append(chips, fmt.Sprint(v))
		}
	case "subagent":
		if steps := int(num(result, "steps")); steps > 0 {
			chips = append(chips, fmt.Sprintf(locales.Text("%d 步"), steps))
		}
	}
	if trunc, _ := result["truncated"].(bool); trunc {
		if name == "screenshot" {
			// A window enumeration limit is not a truncated screenshot or text.
			if total := int(num(result, "total")); total > len(list(result, "windows")) {
				chips = append(chips, fmt.Sprintf(locales.Text("%d / %d 个窗口"), len(list(result, "windows")), total))
			}
		} else {
			chips = append(chips, locales.Text("已截断"))
		}
	}
	return chips
}

// toolPreview returns the collapsed preview body for a card.
func toolPreview(name string, args, result map[string]any, lines int) string {
	switch name {
	case "command", "remote_run_command":
		return commandResultPreview(result, lines)
	case "list":
		var entries []string
		for _, item := range list(result, "entries") {
			if m, ok := item.(map[string]any); ok {
				entries = append(entries, str(m, "path"))
			} else {
				entries = append(entries, fmt.Sprint(item))
			}
		}
		if len(entries) == 0 {
			return tailLines(resultText(result), lines)
		}
		return strings.Join(head(entries, 8), "\n")
	case "render_html":
		if html := str(args, "html"); html != "" {
			return tailLines(html, lines)
		}
		return tailLines(str(result, "source"), lines)
	case "delete", "remote_delete_path":
		var paths []string
		for _, item := range list(result, "results") {
			if m, ok := item.(map[string]any); ok {
				paths = append(paths, str(m, "path"))
			}
		}
		if len(paths) == 0 {
			return ""
		}
		return strings.Join(paths, "\n")
	}
	return tailLines(resultText(result), lines)
}

// toolBody renders the expanded detail of a card with a disclosure toggle. Edit
// and create cards never expand; they draw their diff and tail preview inline,
// so they have no branch here.
func (a *desktop) toolBody(t *conversation, index int, name string, args, result map[string]any, m map[string]any) {
	if boolOf(result, "resultOmitted") {
		fieldNote(locales.Text("历史结果正文未保存。"), a.secondaryInk())
		return
	}
	switch name {
	case "command", "remote_run_command":
		// The transcript is the whole log: joining and stripping it again on every
		// frame copied the entire output, the biggest text a card holds.
		holder := ui.Column().Key(t.roundKey("tool-out-holder", index))
		memo := new(memoOf[commandOutputKey, string])
		holder.Children(func() {
			output := memo.get(commandKey(result), func(key commandOutputKey) string { return stripBlankLines(commandOutputFromKey(key)) })
			if output == "" {
				output = locales.Text("(没有输出)")
			}
			toolCodeWindow(t.roundKey("tool-out", index), output, true, "", a.secondaryInk())
		})
	case "list":
		a.toolListBody(index, result)
	case "render_html":
		html := str(args, "html")
		if html == "" {
			html = str(result, "source")
		}
		codeBlock(t.roundKey("tool-html", index), html, 150, a.secondaryInk())
		ui.Row().Style(style.Gap(gapField)).Children(func() {
			flat(locales.Text("导出 HTML")).OnClick(func() {
				a.exportHTML(fmt.Sprintf("render-%d.html", index), html)
			})
			flat(locales.Text("在浏览器打开")).OnClick(func() { a.openHTMLPreview(t.Workspace, html) })
		})
	case "ask":

		if qs := list(result, "questions"); len(qs) > 0 {
			for _, q := range qs {
				if qm, ok := q.(map[string]any); ok {
					ui.Text(str(qm, "question")).Style(style.FontSize(fsSmall))
				}
			}
		}
	default:
		text := resultText(result)
		if text == "" {
			fieldNote(locales.Text("没有可显示的内容。"), a.secondaryInk())
			return
		}
		codeBlock(t.roundKey("tool-body", index), text, 150, a.secondaryInk())
	}
}

func transferFilePaths(file map[string]any, action string) (string, string) {
	local, remote := str(file, "localPath"), str(file, "remotePath")
	if action == "download" {
		return remote, local
	}
	return local, remote
}

// toolTransferBody draws one row per mapping in a single muted ink. The card
// header already names the action, the server and the file count, so repeating
// them as fields only pushed each file's own outcome out of sight.
func (a *desktop) toolTransferBody(result map[string]any) {
	c := ui.Current()
	files := make([]map[string]any, 0, len(list(result, "files")))
	for _, value := range list(result, "files") {
		if file, ok := value.(map[string]any); ok {
			files = append(files, file)
		}
	}
	if len(files) == 0 {
		if message := str(result, "error"); message != "" {
			uikit.ErrorText(message)
			return
		}
		fieldNote(resultText(result), a.secondaryInk())
		return
	}
	ink := a.secondaryInk().Mix(ui.Untrack(c.Theme).Text, 0.3)
	action := str(result, "action")

	for i, file := range files {
		from, to := transferFilePaths(file, action)
		path := from + " → " + to
		prefix := "├─"
		if i == len(files)-1 {
			prefix = "└─"
		}
		ui.Column().Key(fmt.Sprintf("transfer-file-%d", i)).Style(style.Gap(1)).Children(func() {
			ui.Row().Style(style.Padding(0, 0, 0, toolTreeInset), style.Gap(gapTight), style.Align(style.Center)).Children(func() {

				ui.Text(prefix).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(ink), style.NoShrink(true))

				label := ui.Text(path).Style(style.Font(monoFamily), style.FontSize(fsTool), style.LineHeight(1.4), style.TextColor(ink), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
				uikit.Tooltip(label, path)
				if size := int64(num(file, "totalBytes")); size > 0 && boolOf(file, "ok") {

					ui.Text(fmtBytes(size)).Style(style.FontSize(fsTiny), style.TextColor(ink), style.NoShrink(true), style.NoWrap(true))
				}
				status, color := transferFileStatus(file)

				ui.Text("· "+status).Style(style.FontSize(fsTiny), style.TextColor(color), style.NoShrink(true), style.NoWrap(true))
			})
			if message := str(file, "error"); message != "" {
				uikit.ErrorText(message)
			}
		})
	}
}

// transferFileStatus keeps every outcome on the row it belongs to: a mapping
// that ran is "ok", one that never ran says so instead of reading like a
// failure, and only a real failure takes the danger color. The words are the
// result fields the tool itself writes, so a card never disagrees with the
// payload behind it.
func transferFileStatus(file map[string]any) (string, style.Color) {
	switch {
	case boolOf(file, "ok"):
		return "ok", style.Palette.Success
	case boolOf(file, "skipped"):
		return "skipped", style.Palette.TextMuted
	default:
		return "failed", style.Palette.Danger
	}
}

func (a *desktop) toolListBody(index int, result map[string]any) {
	entries := list(result, "entries")
	if len(entries) == 0 {
		fieldNote(resultText(result), a.secondaryInk())
		return
	}
	ui.Column().Key(fmt.Sprintf("tool-list-%d", index)).Style(style.Gap(1)).Children(func() {

		for _, item := range entries {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			path := str(m, "path")
			row := ui.Row().Style(style.Gap(gapField), style.Align(style.Center))
			row.Children(func() {
				glyph := "file"
				if boolOf(m, "dir") {
					glyph = "folder"
				}

				iconGlyph(glyph, 12).Style(style.TextColor(a.secondaryInk()))
				ui.Text(path).Style(style.Font(monoFamily), style.FontSize(fsSmall))
				if size := int64(num(m, "size")); size > 0 && !boolOf(m, "dir") {

					ui.Text(fmtBytes(size)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.NoShrink(true), style.NoWrap(true))
				}
			})
		}
	})
}

// diffBlock scrolls long lines horizontally while keeping the actions below the viewport.
func (a *desktop) diffBlock(key, diff string, compact bool) {
	memo := new(diffMemo)
	lines := memo.display(diff)
	maxNumber := 0
	for _, line := range lines {
		maxNumber = max(maxNumber, line.number)
	}
	numberWidth := ui.ShapeText(strconv.Itoa(maxNumber), style.Of(style.Font(monoFamily), style.FontSize(fsSmall)), 0).Width
	initial := memo.limit(compact)
	limit := ui.NewSignal(initial)
	ui.Column().Key(key).Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true)).Children(func() {
		scroll := ui.ScrollView().Key(key+"-scroll").Label("Edit diff").Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.Overflow(style.ScrollX), style.Padding(0, 0, 6, 0))
		viewport := scroll.Size()
		scroll.Children(func() {
			// Horizontal scrolling leaves width unbounded. Fill the viewport at minimum.
			content := ui.Column().Style(style.MinWidth(func() float32 { return viewport.Get().Width }), style.NoShrink(true))
			content.Children(func() {
				ui.DynamicOn(limit.Get, func(n int) {
					for _, line := range lines[:min(len(lines), n)] {
						if line.metadata {
							ui.Text(line.text).Style(style.NoShrink(true), style.NoWrap(true), style.Padding(3, 8), style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk())).Selectable()
						} else {
							diffLineLayout(line.text, line.changed, line.number, numberWidth, true, a.secondaryInk())
						}
					}
				})
			})
		})
		ui.DynamicOn(limit.Get, func(n int) {
			if remaining := len(lines) - n; remaining > 0 {
				transcriptAction(key+"-more", fmt.Sprintf("Show more %d lines", remaining)).OnClick(func() { a.holdTranscriptPlace(); limit.Set(n + 120) })
			}
			if n > initial {
				transcriptAction(key+"-less", "Show less").OnClick(func() { a.holdTranscriptPlace(); limit.Set(initial) })
			}
		})
	})
}

// diffVisibleLine is one rendered diff row, or a collapsed gap of unchanged
// rows summarized by its count.
type diffVisibleLine struct {
	text     string
	gap      int
	metadata bool
}

// diffVisibleLines mirrors main's DiffView clustering: changed rows show with 3
// context lines around them and the gaps between windows collapse into one row
// that stands for the rows left out. File headers (---/+++) and hunk headers
// (@@) are always kept so the gaps between windows stay separated; the card
// then drops the headers themselves. limit trims a diff that has no changes at
// all; limit <= 0 keeps every row.
func diffVisibleLines(lines []string, limit int, full bool) []diffVisibleLine {
	metadata := make([]bool, len(lines))
	inHunk := false
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk, metadata[i] = false, true
		case isHunkHeader(line):
			inHunk, metadata[i] = true, true
		case line == `\ No newline at end of file`:
			metadata[i] = true
		default:
			// Inside a hunk, leading ---/+++ belongs to the changed text.
			metadata[i] = !inHunk && (strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ "))
		}
	}
	record := func(i int) diffVisibleLine {
		return diffVisibleLine{text: lines[i], gap: foldedDiffLineCount(lines[i]), metadata: metadata[i]}
	}
	if full || (limit > 0 && len(lines) <= limit) {
		out := make([]diffVisibleLine, 0, len(lines))
		for i := range lines {
			out = append(out, record(i))
		}
		return out
	}
	const context = 5
	keep := make([]bool, len(lines))
	changed := 0
	for i, l := range lines {
		if metadata[i] {
			keep[i] = true
			continue
		}
		if strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-") {
			changed++
			for j := i - context; j <= i+context; j++ {
				if j >= 0 && j < len(lines) {
					keep[j] = true
				}
			}
		}
	}
	if changed == 0 {
		n := len(lines)
		if limit > 0 && limit < n {
			n = limit
		}
		out := make([]diffVisibleLine, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, record(i))
		}
		return out
	}
	var out []diffVisibleLine
	gap := 0
	flush := func() {
		if gap > 0 {
			out = append(out, diffVisibleLine{gap: gap})
			gap = 0
		}
	}
	for i, l := range lines {
		if !keep[i] {
			if folded := foldedDiffLineCount(l); folded > 0 {
				gap += folded
			} else {
				gap++
			}
			continue
		}
		flush()
		out = append(out, record(i))
	}
	flush()
	return out
}

func (a *desktop) exportHTML(name, html string) {
	a.job(func() error {
		path, err := a.core.ExportTextFile(name, html, "HTML", "*.html")
		if err == nil && path != "" {
			a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
		}
		return err
	})
}

func (a *desktop) openHTMLPreview(workspace, html string) {
	a.job(func() error { return a.core.OpenHTMLPreview(workspace, html) })
}

// ---- Sub-agent rows ------------------------------------------------------

// toolErrorNotice is the one-line failure a card shows in place of a body: the
// cancelled wording wins over the raw tool error, and a structured reason wins
// over both.
func toolErrorNotice(m, result map[string]any) {
	errText := str(m, "body")
	if errText == "" {
		errText = str(m, "error")
	}
	if boolOf(result, "cancelled") {
		errText = locales.Text("已取消")
	}
	if reason := str(result, "error"); reason != "" {
		errText = reason
	}
	// Keep diagnostics in context; the visible error is one ellipsized line.
	ui.Row().Style(style.Width(style.Fill), style.Padding(4, 9), style.Gap(gapField), style.Radius(6), style.Background(style.RGBA(239, 68, 68, 0.08)), style.BorderWidth(1), style.BorderColor(style.RGBA(239, 68, 68, 0.2))).Children(func() {
		uikit.ErrorText(errText).Style(style.FontSize(fsAux))
	})
}

func (a *desktop) subagentCardLine(key, text string) {
	if text == "" {
		return
	}

	label := ui.Text(text).Key(key).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.Width(style.Fill), style.MinWidth(0))
	uikit.Tooltip(label, text)
}

func (a *desktop) subagentRow(t *conversation, index int, m map[string]any, task string) {
	if task == "" {
		// Older rows can have a description but no original tool arguments.
		task = str(m, "description")
	}
	status := strings.ToLower(str(m, "status"))
	if status == "completed" {
		status = "success"
	}
	if status == "failed" {
		status = "error"
	}
	// A running sub-agent may already carry a tool error; that is its own
	// business and it keeps going, so only a finished run can read as failed.
	if str(m, "error") != "" && status != "running" {
		status = "error"
	} else if status == "success" && str(m, "stopReason") == "step_limit" {
		status = "partial"
	}
	role := str(m, "subagentRole")
	if role == "" {
		role = locales.Text("子代理")
	}
	tone := toneColor(status, a.secondaryInk())
	label := status
	switch status {
	case "running":
		label = locales.Text("运行中")
	case "success":
		label = locales.Text("已完成")
	case "partial":
		label = locales.Text("步数已耗尽")
	case "error":
		label = locales.Text("失败")
	case "pending":
		label = locales.Text("等待中")
	}
	if status == "running" && boolOf(m, "compacting") {
		label = locales.Text("正在压缩对话上下文…")
	}
	subID := str(m, "subId")
	model, independent := str(m, "model"), boolOf(m, "independentModel")
	var modelText string
	if model != "" {
		modelText = chatModelMenuLabel(modelLabel(str(m, "providerName"), model))
	}
	// The card hangs off the tool call that spawned it, so it carries the same
	// "├─"/"└─" junction the grouped tool rows spell out; the card gives up that
	// width instead of running edge to edge like the header above it.
	prefix := "└─"
	parentID := str(m, "parentToolCallId")
	if index+1 < len(t.Messages) {
		next := t.Messages[index+1]
		if str(next, "role") == "subagent" && str(next, "parentToolCallId") == parentID {
			prefix = "├─"
		}
	}
	ui.Row().Key("sub-line-"+subID).Style(style.Width(style.Fill), style.MinWidth(0), style.Padding(0, 0, 0, toolTreeInset), style.Gap(gapTight)).Children(func() {
		// The junction sits on the card's title line, like the one in a tool
		// group sits on its first text line.
		ui.Box().Style(style.NoShrink(true), style.AlignSelf(style.Start), style.Padding(0)).Children(func() {

			ui.Text(prefix).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
		})
		ui.Column().Key("sub-card-"+subID).Style(style.Grow(1), style.MinWidth(0), style.Padding(10, 12), style.Gap(gapInline), style.BorderWidth(1), style.BorderColor(style.Palette.
			Border), style.Background(style.Palette.
			Surface), style.Radius(radiusCard)).Children(func() {
			ui.Row().Style(style.Gap(7), style.Align(style.Center)).Children(func() {
				// Main's SubagentInlineCard status dot: 6px, running blinks
				// 1<->0.3 on a 1.2s ease-in-out loop in the accent tone;
				// finished states are static dots in their own tones.
				dot := status
				if dot != "running" && dot != "success" && dot != "partial" && dot != "error" {
					dot = "pending"
				}

				if dot == "running" {
					color := style.Palette.Accent
					still := uikit.StillMotion()
					ui.Box().Style(style.Width(6), style.Height(6)).Draw(func(p *ui.Painter, r ui.Rect) {
						level := float32(0.75)
						if !still {
							p.AnimationFrameRate(30)
							ms := float64(p.Now().UnixMilli()%1200) / 1200
							tri := ms * 2
							if tri > 1 {
								tri = 2 - tri
							}
							level = 0.3 + 0.7*easeInOut(float32(tri))
						}
						p.Fill(r, color.Alpha(level), 3)
					})
				} else {

					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(pillDotColor(pillToneOf(status))))
				}
				ui.Text(role).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
				ui.Spacer()

				ui.Text(label).Style(style.FontSize(fsTiny), style.TextColor(tone))
				ms := int64(num(m, "durationMs"))
				if started := int64(num(m, "startTime")); status == "running" && started > 0 {
					now := secondClock()
					toolDurationLabel(func() string { return fmtDur(now().UnixMilli() - started) }, a.secondaryInk())
				} else if ms > 0 {

					ui.Text(fmtDur(ms)).Style(style.Font(monoFamily), style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
				}
			})
			if independent && model != "" {
				a.subagentCardLine("subagent-model-"+subID, modelText)
			}
			a.subagentCardLine("subagent-task-"+subID, task)
			a.subagentCardLine("subagent-latest-tool-"+subID, str(m, "latestTool"))
			ui.Row().Style(style.Gap(gapInline), style.Wrap(true), style.Align(style.Center)).Children(func() {
				if steps := int(num(m, "steps")); steps > 0 {
					label := fmt.Sprintf(locales.Text("%d 步"), steps)
					if limit := int(num(m, "maxSteps")); limit > 0 {
						label = fmt.Sprintf(locales.Text("%d/%d 步"), steps, limit)
					}
					neutralChip(label)
				}
				if ctxTokens := int(num(m, "contextTokens")); ctxTokens > 0 {
					neutralChip(locales.Text("上下文 ") + fmtK(ctxTokens))
				}
				hit, miss := int(num(m, "cacheHitTokens")), int(num(m, "cacheMissTokens"))
				if hit+miss > 0 {
					neutralChip(fmt.Sprintf(locales.Text("缓存 %d%%"), hit*100/(hit+miss)))
				}
				in, out := int(num(m, "inputTokens")), int(num(m, "outputTokens"))
				if in+out > 0 {
					neutralChip(fmt.Sprintf("↑%s ↓%s", fmtK(in), fmtK(out)))
				}
				ui.Spacer()
				summary, errText := str(m, "summary"), str(m, "error")
				// The run's model is known from the moment it spawns, so it says
				// nothing about a report; only a finished run has one to show.
				hasReport := (status != "running" && summary != "") || errText != ""
				a.subagentBlackboardButton(t, m)
				open := t.uiState().ToolOpen["sub-"+subID]
				reportButton, _ := buttonParts("sub-report-"+subID, "", btnSecondary, true, "")
				reportButton.Label(locales.Text("子代理报告 ") + subID).Disabled(!hasReport).OnClick(func() {
					toggleSubagentDetail(t, subID, false)
					a.holdTranscriptPlace()
				})
				reportButton.Children(func() {
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						disclosureIcon("file", a.secondaryInk())
						ui.Text(locales.Text("报告")).Style(style.FontSize(uikit.ButtonFontSmall))
						caret := "chevron"
						if open {
							caret = "chevrondown"
						}
						iconGlyph(caret, sizeCaretInline).Style(style.NoShrink(true))
					})
				})
			})
			a.subagentBlackboardDetails(t, m)

			uikit.RevealStill(t.uiState().ToolOpen["sub-"+subID], func() {
				if !t.uiState().ToolOpen["sub-"+subID] {
					return
				}
				if model != "" {
					details := modelText
					if level := str(m, "reasoningEffort"); level != "" {
						details += " · " + locales.Text("思考强度") + " " + level
					}
					a.subagentCardLine("subagent-model-details-"+subID, details)
				}
				if errText := str(m, "error"); errText != "" {
					notice("error", errText, a.secondaryInk())
				}

				if summary := str(m, "summary"); summary != "" {
					ui.ScrollView().Key("sub-report-body-"+subID).Style(style.Width(style.Fill), style.Height(240), style.NoShrink(true)).Children(func() { ui.Text(summary).Style(style.FontSize(fsSmall), style.LineHeight(1.6)).Selectable() })
				}
			}).Key("sub-report-reveal")

		})
	})
}

// ---- Small string helpers used by cards ---------------------------------

func head(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}

// tailLines returns the last n lines by scanning back from the end. A collapsed
// card asks for this on every frame and its output can be a whole build log, so
// splitting the entire string and joining it again was the expensive part.
func tailLines(s string, n int) string {
	if n <= 0 {
		return ""
	}
	end := len(s)
	for end > 0 && s[end-1] == '\n' {
		end--
	}
	if end == 0 {
		return ""
	}
	start := strings.LastIndexByte(s[:end], '\n') + 1
	for kept := 1; kept < n && start > 0; kept++ {
		previous := strings.LastIndexByte(s[:start-1], '\n')
		if previous < 0 {
			return s[:end]
		}
		start = previous + 1
	}
	return s[start:end]
}

func unifiedSnippet(diff string, context int) string {
	var out []string
	// Scanned line by line instead of split into a slice of every line: this runs
	// for a collapsed card on every frame, and only the +/- rows are kept.
	for rest := diff; rest != ""; {
		line := rest
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			rest = ""
		}
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") || strings.HasPrefix(line, "@@") {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return diff
	}
	return strings.Join(out, "\n")
}

func isFoldableCommand(m map[string]any) bool {
	if str(m, "role") != "tool_call" && str(m, "toolCallId") == "" {
		return false
	}
	// Membership depends on tool kind, never execution state: pending and
	// streaming calls enter the same group they keep after completion. Only the
	// local command joins a group; SSH commands keep their own card.
	return toolKind(toolMessageName(m)) == "command"
}

func toolDurationLabel[V ui.StringValue](value V, ink style.Color) {
	ui.Text(value).Style(style.FontSize(fsTool-2), style.TextColor(ink), style.NoShrink(true), style.NoWrap(true))
}
