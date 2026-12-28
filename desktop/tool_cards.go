// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/locales"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/tidwall/gjson"
)

// toolDescriptor defines a stable operation label and the card's disclosure and timing behavior.
type toolDescriptor struct {
	label          string
	expandable     bool
	showFastTiming bool
	icon           string
}

const (
	mcpSearchToolKind = "toolsearch"
	// mcpExecToolKind is the envelope every MCP call now arrives in. Its card
	// shows the remote target instead of the envelope's own name.
	mcpExecToolKind = "toolexec"
)

var toolTable = map[string]toolDescriptor{
	"run_code":           {"PTC", true, true, "code"},
	"read":               {"Read", false, false, "book"},
	"remote_read":        {"Read", false, true, "book"},
	"edit":               {"Edit", false, false, "edit"},
	"remote_edit":        {"Edit", false, true, "edit"},
	"create":             {"Create", false, false, "fileplus"},
	"remote_create_file": {"Create", false, true, "fileplus"},
	"delete":             {"Delete", true, false, "trash"},
	"remote_delete_path": {"Delete", true, true, "trash"},
	"command":            {"Command", true, true, "terminal"},
	"remote_run_command": {"Command", true, true, "terminal"},
	"grep":               {"Grep", false, false, "search"},
	"list":               {"List", true, false, "list"},
	"fetch":              {"Fetch", false, true, "globe"},
	"http_request":       {"Fetch", false, true, "globe"},
	"web_fetch":          {"Web Fetch", false, true, "globe"},
	"calculate":          {"Calculate", false, false, "calculator"},
	"plan":               {"Plan", false, false, "tasks"},
	"skill":              {"Load Skill", false, false, "skills"},
	mcpSearchToolKind:    {"ToolSearch", false, false, "search"},
	mcpExecToolKind:      {"MCP", false, true, "plugins"},
	"ask":                {"Ask", false, false, "chat-bubble"},
	"subagent":           {"Subagent", false, false, "robot"},
	"ssh_cluster":        {"Cluster List", true, false, "server"},
	"service":            {"Service", true, false, "server"},
	"scheduled_task":     {"Scheduled Task", true, false, "clock"},
	"remote_transfer":    {"Transfer", false, true, "transfer"},
	"screenshot":         {"Screenshot", true, false, "camera"},
	"render_html":        {"Render", true, false, "browser"},
	"suggest":            {"Suggestions", false, false, "spark"},
	"wait":               {"Wait", false, true, "hourglass"},
	"image_generate":     {"Image Generation", true, true, "image"},
	"image_edit":         {"Image Edit", true, true, "image"},
	"micro_compact":      {"MicroCompact", true, false, "purify"},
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
		return toolDescriptor{"MCP Tool", true, true, "plugins"}
	}
	return toolDescriptor{name, true, false, "toolbox"}
}

// toolIconName shares the operation's glyph across all transcript paths.
func toolIconName(name string) string {
	if toolKind(name) == "batch_read" {
		return toolTable["read"].icon
	}
	return describeTool(name).icon
}

// Nested tools share the row text color. Reserve the accent for the parent.
func branchIconInk(ink style.Color, failed bool) style.Color {
	if failed {
		return style.Palette.Danger
	}
	return ink
}

func toolIcon(name string, ink style.Color) {
	disclosureIcon(toolIconName(name), ink)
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
	case "Run":
		running, done = "Running", "Ran"
	case "Upload":
		running, done = "Uploading", "Uploaded"
	case "Download":
		running, done = "Downloading", "Downloaded"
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
	case "pending", "running":
		return running
	case "success":
		return done
	case "error":
		return base + " failed"
	default:
		return base
	}
}

func (st *chatUI) toolShine(index int, state string) uikit.ActivityShine {
	shine := st.toolShines[index]
	if shine.Until.IsZero() && state != "pending" && state != "running" {
		return uikit.ActivityShine{}
	}
	return shine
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
	case status == "pending":
		return "pending"
	case state == "tool:start" || state == "tool:update" || state == "tool:execute" || status == "running":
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

// toolGroupEntry is one tree item in a consecutive read/search/list/command/PTC
// run. Each call has one purpose row; batch files and command output are
// disclosed only when the user opens that call.
// The panel is sized by the rows it draws, capped at groupScrollMaxHeight: a
// guessed height left blank bands under short details and clipped long ones.
const groupScrollMaxHeight float32 = 360

type toolGroupEntry struct {
	index   int
	number  int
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

func isFoldablePTC(m map[string]any) bool {
	return readGrepGroupName(m) == "run_code" && !isMCPDisplayTool(m)
}

func isFoldableToolGroupItem(m map[string]any) bool {
	return isToolRecord(m) && (isFoldableReadTool(m) || isFoldableCommand(m) || isFoldablePTC(m))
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
// list, command and PTC calls. The head message decides the wording; entries load
// their output only when opened. a11yLabel prefixes the hidden control label
// so the header stays findable by tests and assistive tooling.
func (a *desktop) toolActivityGroupCard(t *conversation, index int) {
	if index < 0 || index >= len(t.Messages) || !isFoldableToolGroupItem(t.Messages[index]) {
		return
	}
	members := t.cachedTranscriptRows().groupMembers(index)
	if len(members) == 1 {
		entry := a.toolGroupEntries(t, members)[0]
		if !toolGroupPreviewReady(entry.message, entry.state) {
			entry.purpose, entry.title, entry.summary = "", "", ""
		}
		if entry.name == "command" {
			a.toolGroupCommandDetail(t, entry, "")
		} else {
			a.toolGroupReadEntry(t, entry, "")
		}
		return
	}
	headIsCommand := isFoldableCommand(t.Messages[index])
	baseLabel := locales.Text("读取分组 ")
	groupType := "readgroup"
	if headIsCommand {
		groupType, baseLabel = "commandgroup", locales.Text("命令分组 ")
	} else if isFoldablePTC(t.Messages[index]) {
		groupType, baseLabel = "ptcgroup", locales.Text("工具分组 ")
	}
	key := fmt.Sprintf("%s-%s-%d", t.ID, groupType, index)
	st := t.uiState()
	open, remembered := st.ToolOpen[key]
	if !remembered {
		// When the second call joins, keep a detail the user already opened.
		open = st.ToolOpen[toolCardKey(t, index, t.Messages[index])]
	}
	extra := func() int { return st.toolExtra[key] }
	if !open {
		st.setToolGroupExtra(key, 0)
		st.releasePanelScroll(key)
	}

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
		row := ui.ButtonBase().Group().Key(key+"-header").Label(rowLabel).Description(toolStatusLabel(summary.status)).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(24), style.Justify(style.Start), style.Cursor(style.CursorPointer))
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
			if len(members) > shown {
				transcriptAction(key+"-more", "Show more").OnClick(func() {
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
	for pos, i := range members {
		m := t.Messages[i]
		name := readGrepGroupName(m)
		state := toolState(m)
		key := toolCardKey(t, i, m)
		if name == "command" && state == "success" {
			result := toolResult(m)
			if num(result, "exitCode") != 0 || boolOf(result, "timedOut") {
				state = "error"
			}
		}
		if name == "command" && !t.uiState().ToolOpen[key+"-purpose"] && !t.uiState().ToolOpen[key] {
			// The purpose row can be opened separately from its command text.
			if purpose := toolPurpose(m, nil); purpose != "" {
				entries = append(entries, toolGroupEntry{index: i, number: pos + 1, message: m, name: name, verb: "Command", purpose: purpose, state: state})
				continue
			}
		}
		args := toolCardArgs(name, m, t.uiState().ToolOpen[key])
		title := toolArgSummary(name, args)
		if name == "read" && title == "" && !t.uiState().ToolOpen[key] {
			if n := gjson.Get(str(m, "args"), "paths.#").Int(); n > 0 {
				title = fmt.Sprintf("%d paths", n)
			}
		}
		if title == "" {
			// A trimmed card's arguments are gone; its stored title is all that is
			// left to name it.
			title = str(m, "title")
		}
		if name == "command" {
			entries = append(entries, toolGroupEntry{index: i, number: pos + 1, message: m, name: name, verb: "Command", title: title, purpose: toolPurpose(m, args), args: args, state: state})
			continue
		}
		entry := toolGroupEntry{index: i, number: pos + 1, message: m, name: name, title: title, purpose: toolPurpose(m, args), args: args, state: state}
		switch name {
		case "run_code":
			entry.verb = "PTC"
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
	chip := neutralChip(fastCompactChip)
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
	open := t.uiState().ToolOpen[key+"-purpose"] || t.uiState().ToolOpen[key]
	a.toolPurposeDisclosure(key+"-purpose", prefix, entry.name, entry.purpose, entry.state, t.uiState().toolShine(entry.index, entry.state), func() {
		if !open {
			renderToolElapsed(entry.name, entry.message, toolResult(entry.message), entry.state, false, a.secondaryInk())
		}
	}, entry.number, open).OnClick(func() {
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
	ink := a.secondaryInk()
	iconInk := branchIconInk(ink, state == "error")
	command := entry.title
	if command == "" {
		command = locales.Text("命令")
	}
	inset := toolTreeInset
	switch prefix {
	case "":
		inset = 0
	case " ":
		inset = 16 // Nested command under its purpose.
	}
	label := locales.Text("命令结果 ") + key
	if prefix != "" {
		label += " " + toolStatusLabel(state) + " " + short(command, 120)
	}
	button := uikit.ActivityBranchHeader(key+"-group-row", label, inset, 8, gapInline)
	button.Children(func() {

		if prefix != "" {
			ui.Text(prefix).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
		}
		commandRow := ui.Row().Key(key+"-group-command-text").Style(style.Grow(1), style.MinWidth(0), style.Gap(gapInline), style.Align(style.Center))
		commandRow.Children(func() {
			if prefix == "" {
				toolIcon(entry.name, a.toolCallIconInk(entry.name, state))
				uikit.ActivityTitle("Command", a.toolTitleInk())
			} else {
				toolIcon(entry.name, iconInk)
				if prefix != " " {
					ui.Text(fmt.Sprintf("%d.", entry.number)).Style(style.FontSize(fsTool), style.TextColor(ink), style.NoShrink(true))
				}
			}

			display := command
			attrs := style.Of(style.Font(monoFamily), style.FontSize(fsTool))
			if prefix == "" {
				if entry.purpose != "" {
					display = entry.purpose
					attrs = style.FontSize(fsTool)
				} else if entry.title == "" {
					display = ""
				}
			}
			text := short(display, 120)
			var shine uikit.ActivityShine
			if prefix != " " {
				shine = t.uiState().toolShine(entry.index, state)
			}
			label := uikit.ActivityLiveText(text, ink, shine, style.Of(attrs, style.SingleLine(true), style.MinWidth(0), style.Grow(1), style.Shrink(1)))
			uikit.OverflowTooltip(label, text, display)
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
			if len(resultParts) > 0 {
				suffix := "(" + strings.Join(resultParts, "  ") + ")"

				text := short(suffix, 72)
				label := ui.Text(text).Style(style.FontSize(fsTool), style.TextColor(ink), style.SingleLine(true), style.NoShrink(true))
				uikit.OverflowTooltip(label, text, suffix)
			}
			renderToolElapsed(entry.name, m, result, state, false, ink)
		})
		a.toolStatusIndicator(state)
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
				if prefix == "" && entry.purpose != "" && entry.title != "" {
					toolCodeWindowHeight(key+"-source", entry.title, true, "command.sh", 100, true, ink)
				}
				a.commandDetailView(t, entry.index, key, entry.args, m)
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
			name := toolMessageName(m)
			if isMCPDisplayTool(m) {
				name = mcpExecToolKind
			}
			toolIcon(name, a.secondaryInk())
			ui.Text(locales.Text("已清理")).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.NoShrink(true))

			text := short(reason, 120)
			uikit.OverflowTooltip(ui.Text(text).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)), text, reason)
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
		operation = toolActionLabel("Run", state)
	}
	// micro_compact keeps its plain name: the card counts what it cleared, and
	// the status mark already says whether the call is still running.
	if name == "edit" || name == "remote_edit" || name == "create" || name == "remote_create_file" || name == "delete" || name == "remote_delete_path" {
		operation = toolActionLabel(operation, state)
	}
	container := ui.Column().Key("tool-"+toolCardKey(t, index, m)).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(2))
	key := str(m, "toolCallId")
	if key == "" {
		key = fmt.Sprintf("%s-%d", t.ID, index)
	}
	expandable := desc.expandable && !isMCPDisplayTool(m) && name != "screenshot" && name != "image_generate" && name != "image_edit"
	if name == "micro_compact" && strings.TrimSpace(str(m, "args")) == "" {
		expandable = false
	}
	open := expandable && t.uiState().ToolOpen[key]
	args := toolCardArgs(name, m, open)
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
			result := toolResult(m)
			if action == "" {
				action = str(result, "action")
			}
			operation, summary = subagentToolReceipt(t, args, result, action)
		case "ssh_cluster":
			summary = ""
		case "remote_transfer":
			switch str(args, "action") {
			case "upload":
				operation = toolActionLabel("Upload", state)
			case "download":
				operation = toolActionLabel("Download", state)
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
		} else if !open {
			if n := gjson.Get(str(m, "args"), "paths.#").Int(); n > 0 {
				summary = countLabel(int(n), "path")
			}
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
	reason := ""
	if state == "error" || state == "cancelled" {
		reason = toolDiagnostic(m, result)
	}
	// Activity rows share the transcript's left edge. Success is implicit;
	// failures tint only the existing tool glyph, not the surrounding text.
	container.Children(func() {
		row := uikit.ActivityHeader(key+"-header", locales.Text("工具详情 ")+key, expandable || filePath != "").Description(toolStatusLabel(state))
		tip := ""
		if filePath != "" {
			tip = locales.Text("在编辑器打开 ") + filePath
			row.OnClick(func() { a.openToolFile(t, filePath) })
		}
		if state == "error" && reason != "" {
			if tip != "" {
				tip += "\n"
			}
			tip += reason
		}
		if tip != "" {
			uikit.Tooltip(row, tip)
		}
		row.Hidden(name == "suggest").Children(func() {
			ink := a.secondaryInk()
			iconName := name
			if isMCP {
				iconName = mcpExecToolKind
			}
			titleInk := a.toolNameInk(iconName)
			toolIcon(iconName, a.toolCallIconInk(iconName, state))
			if isSSH {

				uikit.ActivityTitle("SSH", a.toolTitleInk()).Key(key + "-ssh")
			}

			if isMCP && operation != "MCP" {
				uikit.ActivityTitle("MCP", titleInk)
				uikit.ActivityLiveSummary(operation, operation, titleInk, t.uiState().toolShine(index, state)).Key(key + "-mcp-tool")
			} else {
				uikit.ActivityLiveTitle(operation, titleInk, t.uiState().toolShine(index, state))
			}
			if summary != "" {

				if isCommandKind(name) && state != "error" {
					text := short(summary, 120)
					label := ui.Spans(codeSpansWithBase(text, "command.sh", commandLineInk(ui.Untrack(c.Theme), ink))).Key(key+"-summary").Style(style.FontSize(fsTool), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
					uikit.OverflowTooltip(label, text, summary)
				} else if isMCP {
					ui.Row().Key(key+"-mcp-summary").Style(style.MinWidth(0), style.MaxWidth(style.Percent(20)), style.Shrink(1), style.Align(style.Center)).Children(func() {
						color := ink

						ui.Text("(").Style(style.FontSize(fsTool), style.TextColor(color), style.NoShrink(true))

						uikit.ActivitySummary(summary, summary, color).Key(key + "-summary")

						ui.Text(")").Style(style.FontSize(fsTool), style.TextColor(color), style.NoShrink(true))
					})
				} else {
					text := summary
					if name != "ask" && summaryTakesParens(name) {
						text = "(" + text + ")"
					}
					uikit.ActivitySummary(text, toolSummaryTip(name, summary, m), ink).Key(key + "-summary")
				}
			}

			if isSSH && name != "ssh_cluster" {
				if alias := toolSSHAlias(args); alias != "" {

					label := ui.Text(alias).Key(key+"-ssh-alias").Style(style.FontSize(fsTool-2), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.MaxWidth(style.Percent(24)), style.NoShrink(true))
					label.TooltipTruncated()
				}
			}

			if name == "screenshot" || name == "image_generate" || name == "image_edit" {
				if w, h := int(num(result, "width")), int(num(result, "height")); w > 0 && h > 0 {

					ui.Textf("%d × %d", w, h).Style(style.FontSize(fsAux), style.TextColor(ink), style.NoShrink(true), style.NoWrap(true))
				}
				if size := int64(num(result, "bytes")); size > 0 {

					uikit.ActivityMetadata(fmtBytes(size), fsAux, ink)
				}
			}

			if isCommandKind(name) {
				// Exit status describes the command, so it sits right
				// after it (and the SSH alias), before the purpose at the far edge.
				if code, exists := result["exitCode"]; exists {

					ui.Textf("exit %v", code).Style(style.FontSize(fsTool-2), style.TextColor(ink), style.NoShrink(true), style.NoWrap(true))
				}
				if boolOf(result, "timedOut") {
					neutralChip(locales.Text("超时"))
				}
				if boolOf(result, "promotedToService") {
					neutralChip(locales.Text("已转后台服务"))
				}
			}
			if name == "wait" && state == "running" {
				if started, ok := m["startedAt"].(time.Time); ok {
					now := secondClock()
					seconds := int(num(args, "seconds"))
					ui.Text(func() string {
						return fmt.Sprintf(locales.Text("剩余 %ds"), max(0, seconds-int(now().Sub(started).Seconds())))
					}).Style(style.FontSize(fsTool-2), style.TextColor(ink), style.NoShrink(true))
				}
			}

			if name == "fetch" || name == "http_request" || name == "web_fetch" {
				if status := int(num(result, "status")); status > 0 {

					ui.Textf("%d", status).Style(style.FontSize(fsAux), style.TextColor(ink), style.NoShrink(true), style.NoWrap(true))
				}
				if size := int64(num(result, "bytesRead")); size > 0 {

					uikit.ActivityMetadata(fmtBytes(size), fsAux, ink)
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

					ui.Text(extra).Style(style.FontSize(fsTool), style.TextColor(ink), style.NoWrap(true))
				} else {
					neutralChip(extra)
				}
			}
			if boolOf(m, "fastCompacted") {
				if name == "remote_read" {
					toolGroupCompactedChip(m)
				} else {
					neutralChip(fastCompactChip)
				}
			}
			// Long-running operations share one timing policy; the collapsed
			// group summary never owns an elapsed timer.
			renderToolElapsed(name, m, result, state, isMCP, ink)

			a.toolStatusIndicator(state, reason)
			if purpose != "" {
				// The facts stay on the left; the reason hangs at the row's right edge,
				// where it can be skipped without breaking the sentence before it.
				ui.Box().Style(style.Grow(1), style.MinWidth(12))
				// Reserve the explanation up to its cap; long paths consume only
				// the remaining width instead of shrinking both texts together.
				uikit.ActivitySummary(purpose, purpose, ink).Key(key+"-purpose").
					Style(style.FontSize(fsSmall), style.MaxWidth(style.Percent(45)), style.NoShrink(true))
			}
		})
		if isMCP || name == mcpSearchToolKind || name == "subagent" {
			return // Only the operation line belongs in chat.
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
		// A closed disclosure owns only its header and lightweight diagnostics.
		// In particular, do not construct previews, lists or WebViews here.
		if !open && (expandable || name == "micro_compact") {
			if state == "error" && reason != "" {
				a.toolErrorNotice(m, result)
			}
			if state == "cancelled" {
				cancelledResult(a.secondaryInk())
			}
			a.toolFootnotes(t, m, result)
			return
		}
		body := ui.Column().Key(key+"-body").Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapTight))
		inset := float32(0)
		if name == "create" || name == "remote_create_file" {
			inset += 4
		}

		body.Style(style.Padding(0, 0, 0, inset))
		body.Children(func() {
			// Keep the receipt in the header. Show the original request even
			// when it failed or some of its IDs were skipped.
			if name == "micro_compact" {
				raw := str(m, "args")
				var formatted bytes.Buffer
				if json.Indent(&formatted, []byte(raw), "", "  ") == nil {
					raw = formatted.String()
				}
				toolCodeWindowHeight(key+"-args", raw, true, "args.json", 300, true, a.secondaryInk())
			}

			switch {
			case state == "cancelled" && !toolResultBody(result):
				cancelledResult(a.secondaryInk())
			case state == "error" && !toolCardKeepsOwnBody(name, result):
				a.toolErrorNotice(m, result)
			case (name == "edit" || name == "remote_edit") && len(list(result, "files")) > 0:
				for n, item := range list(result, "files") {
					if file, ok := item.(map[string]any); ok {
						path := str(file, "path")
						if len(list(result, "files")) > 1 {
							if name == "edit" && path != "" {
								transcriptAction(fmt.Sprintf("%s-file-%d-open", key, n), path).OnClick(func() { a.openToolFile(t, path) })
							} else {

								ui.Text(path).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
							}
						}
						a.diffBlock(fmt.Sprintf("%s-file-%d", key, n), path, str(file, "diff"))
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
					uikit.ErrorText(reason, a.secondaryInk())
				}
			case name == "delete" || name == "remote_delete_path":
				toolDeleteTree(args, result, state, a.secondaryInk())
				if state == "error" {
					reason := str(m, "error")
					if reason == "" {
						reason = str(result, "error")
					}
					uikit.ErrorText(reason, a.secondaryInk())
				}
			case (name == "edit" || name == "remote_edit") && str(result, "diff") != "":
				a.diffBlock(key+"-diff", toolFilePath(args, result), str(result, "diff"))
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
				a.toolResourceCards(key, name, result)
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
				toolCodeWindow(key+"-html-source", html, true, "preview.html", a.secondaryInk())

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
			case name == "micro_compact":
				// The header already summarizes the receipt.
			case open:
				a.toolBody(t, index, name, args, result, m)
			}
		})
		a.toolFootnotes(t, m, result)
	})
}

func (a *desktop) toolFootnotes(t *conversation, m, result map[string]any) {
	a.messageAttachments(t, m)
	for _, warning := range list(result, "warnings") {
		toolWarning(fmt.Sprint(warning), a.secondaryInk())
	}
	if validation := str(result, "validation"); strings.HasPrefix(validation, "自动校验失败") {
		toolWarning(strings.TrimSpace(strings.TrimPrefix(validation, "自动校验失败（文件已写入）：")), a.secondaryInk())
	}
}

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

// Deletion is destructive regardless of its outcome. Other operations follow
// the theme accent, while failure changes only their existing tool glyph.
func (a *desktop) toolNameInk(name string) style.Color {
	switch toolKind(name) {
	case "delete", "remote_delete_path":
		return style.Palette.Danger
	default:
		return a.toolTitleInk()
	}
}

func (a *desktop) toolCallIconInk(name, state string) style.Color {
	if state == "error" {
		return style.Palette.Danger
	}
	return a.toolNameInk(name)
}

// Only cancellation needs a visible status label. Queued and running calls
// keep their accessible state; long-running rows show elapsed time once started.
func (a *desktop) toolStatusIndicator(state string, reasons ...string) ui.Element {
	if state != "cancelled" {
		return ui.Element{}
	}
	label := toolStatusLabel(state)
	ink := a.secondaryInk()
	text := ui.Text(label).Style(style.FontSize(fsAux), style.TextColor(ink), style.NoShrink(true), style.SingleLine(true))
	if len(reasons) > 0 && reasons[0] != "" {
		uikit.Tooltip(text, reasons[0])
	}
	return text
}

// A group that finishes normally after an earlier error still needs to call
// attention to that failure. Live work takes priority while it is in flight.
func aggregateToolState(current, next string) string {
	rank := func(state string) int {
		switch state {
		case "running":
			return 4
		case "pending":
			return 3
		case "error":
			return 2
		case "cancelled":
			return 1
		default:
			return 0
		}
	}
	if rank(next) > rank(current) {
		return next
	}
	return current
}

// Read only the scalar fields the header actually shows. Large arrays, scripts,
// HTML and request bodies stay in the original event string until expanded.
func toolCardArgs(name string, m map[string]any, open bool) map[string]any {
	raw := str(m, "args")
	if name == "micro_compact" {
		return nil // The expanded detail formats the original JSON directly.
	}
	if open {
		switch name {
		case "render_html", "run_code", "read", "batch_read", "delete", "remote_delete_path":
			return parseToolArgs(raw)
		}
	}
	var fields []string
	switch name {
	case "render_html":
		fields = []string{"title"}
	case "service", "scheduled_task":
		fields = []string{"action", "name", "id"}
	case "ssh_cluster":
		return nil
	case "delete", "remote_delete_path":
		fields = []string{"alias", "target", "path", "file_path", "file"}
	case "command", "remote_run_command":
		fields = []string{"command", "cmd", "alias", "target"}
	case "read", "batch_read", "grep":
		fields = []string{"path", "file_path", "file", "pattern"}
	case "run_code":
		fields = []string{"description"}
	case "fetch", "http_request", "web_fetch":
		fields = []string{"method", "url"}
	case "list":
		fields = []string{"path"}
	default:
		return parseToolArgs(raw)
	}
	args := make(map[string]any, len(fields)+1)
	for _, key := range fields {
		if v := gjson.Get(raw, key); v.Type == gjson.String {
			args[key] = v.Str
		}
	}
	if field := str(m, "purposeField"); field != "" {
		args[field] = toolPurpose(m, nil)
	} else if name != "run_code" {
		args["purpose"] = toolPurpose(m, nil)
	}
	return args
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
		n := len(list(args, "trims"))
		if raw := str(m, "args"); args == nil && !boolOf(m, "argsStreaming") && gjson.Valid(raw) {
			gjson.Get(raw, "trims").ForEach(func(_, group gjson.Result) bool {
				if ids := group.Get("ids"); ids.IsArray() {
					n += int(ids.Get("#").Int())
				} else {
					n++
				}
				return true
			})
		}
		if n > 0 {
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
	case "run_code":
		return pick("description")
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
	if toolKind(toolMessageName(m)) == "subagent" && !isMCPDisplayTool(m) {
		// A retired wait receipt remains in stored history, but does not
		// belong in the visible transcript. Derive once at ingestion.
		raw := str(m, "args")
		if strings.Contains(raw, "wait") && str(parseToolArgs(raw), "action") == "wait" {
			m["legacySubagentWait"] = true
		} else if raw != "" {
			delete(m, "legacySubagentWait")
		}
	}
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

// toolBody renders the expanded detail of a card with a disclosure toggle. Edit
// and create cards never expand; they draw their diff and tail preview inline,
// so they have no branch here.
func (a *desktop) toolBody(t *conversation, index int, name string, args, result map[string]any, m map[string]any) {
	if boolOf(result, "resultOmitted") {
		fieldNote(locales.Text("历史结果正文未保存。"), a.secondaryInk())
		return
	}
	switch name {
	case "run_code":
		if source := str(args, "code"); source != "" {
			toolCodeWindow(t.roundKey("ptc-source", index), source, true, "", a.secondaryInk())
		}
		if output := str(result, "output"); output != "" {
			toolCodeWindow(t.roundKey("ptc-output", index), output, true, "", a.secondaryInk())
		}
		if interpreter := str(result, "interpreter"); interpreter != "" && (interpreter != "succeeded" || str(result, "outcome") != "succeeded") {
			fieldNote("Python · "+interpreter, a.secondaryInk())
		}
		if failure := str(result, "error"); failure != "" {
			fieldNote(failure, a.secondaryInk())
		}
		for _, v := range list(result, "calls") {
			if row, ok := v.(map[string]any); ok {
				text := str(row, "outcome") + fmt.Sprintf(" · %d ms", int(num(row, "durationMs")))
				if failure := str(row, "error"); failure != "" {
					text += ": " + failure
				}
				ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapTight), style.Align(style.Start)).Children(func() {
					state := toolState(row)
					toolIcon(str(row, "name"), branchIconInk(a.secondaryInk(), state == "error" || state == "pending" && str(row, "error") != ""))
					ui.RichText(func() {
						ui.Text(str(row, "name")).Style(style.TextColor(a.secondaryInk()))
						ui.Text(" · " + text).Style(style.TextColor(a.secondaryInk()))
					}).Style(style.FontSize(fsSmall), style.LineHeight(1.45), style.Grow(1), style.MinWidth(0))
				})
				if observed := str(row, "args"); observed != "" && observed != "{}" {
					// Actual resolved arguments are redacted/bounded by the backend;
					// show them only inside the existing expanded PTC card.
					fieldNote(observed, a.secondaryInk())
				}
			}
		}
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
			uikit.ErrorText(message, a.secondaryInk())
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

				label := ui.Text(path).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.LineHeight(1.3), style.TextColor(ink), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
				label.TooltipTruncated()
				if size := int64(num(file, "totalBytes")); size > 0 && boolOf(file, "ok") {

					uikit.ActivityMetadata(fmtBytes(size), fsTiny, ink)
				}
				status, color := transferFileStatus(file, a.secondaryInk())
				uikit.ActivityMetadata("· "+status, fsTiny, color)
			})
			if message := str(file, "error"); message != "" {
				uikit.ErrorText(message, a.secondaryInk())
			}
		})
	}
}

// Only a failed mapping needs color. Skipped files did not run.
func transferFileStatus(file map[string]any, ink style.Color) (string, style.Color) {
	switch {
	case boolOf(file, "ok"):
		return "ok", ink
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

					uikit.ActivityMetadata(fmtBytes(size), fsTiny, a.secondaryInk())
				}
			})
		}
	})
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

// toolDiagnostic is shared by the header tooltip, cancellation indicator and
// the one-line body diagnostic. Structured errors take priority.
func toolDiagnostic(m, result map[string]any) string {
	for _, reason := range []string{str(result, "error"), str(m, "error"), str(m, "body")} {
		if reason != "" {
			return reason
		}
	}
	return ""
}

func (a *desktop) toolErrorNotice(m, result map[string]any) {
	uikit.ErrorText(toolDiagnostic(m, result), a.secondaryInk()).Style(style.FontSize(fsSmall))
}

// A subagent call uses the normal tool header for its receipt. Runtime
// progress, detailed reports and instructions belong to the composer panel.
func subagentToolReceipt(t *conversation, args, result map[string]any, action string) (operation, summary string) {
	operation = "Subagent"
	if action == "" || action == "spawn" {
		summary = str(args, "role")
		if summary == "" {
			summary = str(result, "role")
		}
		if summary == "" {
			summary = short(str(args, "task"), 72)
		}
		return operation + " · Spawn", summary
	}
	switch action {
	case "send":
		operation += " · Send"
	case "status":
		operation += " · Status"
	case "result":
		operation += " · Result"
	case "cancel":
		operation += " · Cancel"
	}
	id := str(args, "id")
	if id == "" {
		id = str(result, "agentId")
	}
	if item := t.uiState().agents.item(id); item != nil {
		return operation, agentRole(item.data.peek())
	}
	return operation, str(result, "role")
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
	uikit.ActivityMetadata(value, fsTool-2, ink)
}

// Only a mounted individual row owns a one-second clock. Completed calls use
// their measured receipt; collapsing or completing the row releases the clock.
func renderToolElapsed(name string, m, result map[string]any, state string, mcp bool, ink style.Color) {
	if state == "running" || state == "pending" {
		if started, ok := m["startedAt"].(time.Time); state == "running" && toolShowsLiveElapsed(name, mcp) && ok && !started.IsZero() {
			now := secondClock()
			toolDurationLabel(func() string { return fmtDur(max(1, now().Sub(started).Milliseconds())) }, ink)
		}
		return
	}
	if elapsed := toolElapsedText(name, mcp, toolDuration(m, result)); elapsed != "" {
		toolDurationLabel(elapsed, ink)
	}
}
