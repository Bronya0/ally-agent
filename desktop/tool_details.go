// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The result names the file actually written. Arguments also support opening a
// target while create/edit is running or failed, including legacy calls.
func toolFilePath(args, result map[string]any) string {
	for _, source := range []map[string]any{result, args} {
		for _, key := range []string{"path", "file_path", "file"} {
			if path := str(source, key); strings.TrimSpace(path) != "" {
				return path
			}
		}
		for _, raw := range list(source, "files") {
			if file, ok := raw.(map[string]any); ok {
				if path := str(file, "path"); strings.TrimSpace(path) != "" {
					return path
				}
			}
		}
	}
	return ""
}

func (a *desktop) openToolFile(t *conversation, path string) {
	// A queued click belongs to the conversation that drew it, just like the
	// explorer's file operations. Never resolve its path in a different workspace.
	if t == nil || a.current() != t || a.closing || strings.TrimSpace(path) == "" {
		return
	}
	a.setExplorerOpen(true)
	a.openFile(path, workspaceFileLoadOptions{})
}

// attachToolImage runs on event/session ingestion, never during rendering.
func (a *desktop) attachToolImage(t *conversation, m map[string]any) {
	name := toolKind(str(m, "name"))
	if name != "image_generate" && name != "image_edit" && name != "screenshot" {
		return
	}
	data := toolResult(m)
	ref, url := str(data, "imageRef"), str(data, "dataUrl")
	if ref == "" && url == "" {
		return
	}
	id := str(m, "toolCallId") + "-image"
	if len(messageAttachmentList(m)) == 0 {
		m["attachments"] = []any{map[string]any{"id": id, "name": map[bool]string{true: locales.Text("截图"), false: locales.Text("生成的图片")}[name == "screenshot"], "kind": "image", "generated": name != "screenshot", "toolImage": true, "imageRef": ref, "dataUrl": url, "type": str(data, "mime")}}
		// A row that only carried a tool call now draws an image: it may open a
		// history block where it did not before.
		t.markHistory()
	}
	if existing := messageAttachmentList(m); len(existing) > 0 {
		id = str(existing[0], "id")
	}
	if a.core != nil && a.win != nil {
		a.loadAttachmentImage(t, id, ref, url)
	}
}

func toolDeleteTree(args, result map[string]any, state string, ink ...s.Color) {
	rows := list(result, "paths")
	if len(rows) == 0 {
		rows = list(result, "results")
	}
	reported := len(rows) > 0
	if len(rows) == 0 {
		rows = list(args, "paths")
	}
	if len(rows) == 0 {
		path := str(result, "deleted")
		reported = path != ""
		if path == "" {
			path = str(result, "path")
			reported = path != "" && state == "success"
		}
		if path == "" {
			path = str(args, "path")
		}
		if path != "" {
			rows = []any{path}
		}
	}
	var failures []string
	for n, raw := range rows {
		path := ""
		suffix := ""
		if reported {
			suffix = " · ok"
		}
		color := uikit.SecondaryInk(ink)
		// The common row is an object: read its path before anything formats
		// the value, since printing a map sorts its keys on every frame.
		switch row := raw.(type) {
		case map[string]any:
			path = str(row, "path")
			if path == "" {
				path = str(row, "deleted")
			}
			if reported && boolOf(row, "absent") {
				suffix = " · absent"
			}
			if reported && row["ok"] == false {
				suffix = " · failed"
				// The row stays short; what went wrong is worth its own line.
				if message := str(row, "error"); message != "" {
					failures = append(failures, path+" · "+message)
				}
			}
		case string:
			path = row
		default:
			// Not what the tool writes: format it rather than hide it.
			path = fmt.Sprint(raw)
		}
		toolPathTreeRow(n, len(rows), path+suffix, color)
	}
	for _, message := range failures {
		uikit.ErrorText(message, uikit.SecondaryInk(ink))
	}
}

func toolPathTreeRow(index, count int, text string, color s.Color) {
	c := ui.Current()
	branch := "├─"
	if index == count-1 {
		branch = "└─"
	}
	ink := color.Mix(ui.Untrack(c.Theme).Text, 0.3)
	uikit.PathDetailRow(branch, text, monoFamily, toolTreeInset, ink)
}

func toolReadTree(args, result map[string]any, ink s.Color) {
	files, missing := list(result, "files"), list(result, "missing")
	if len(files)+len(missing) == 0 {
		files = list(args, "files")
	}
	count := len(files) + len(missing)
	if count == 0 {
		// Older calls and summaries may describe a single file directly.
		path := toolFilePath(args, result)
		if path != "" {
			text := path
			if summary := toolGroupReadSummary(result); summary != "" {
				text += " · " + summary
			}
			toolPathTreeRow(0, 1, text, ink)
		}
		return
	}
	for n := 0; n < count; n++ {
		var raw any
		if n < len(files) {
			raw = files[n]
		} else {
			raw = missing[n-len(files)]
		}
		file, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		text := str(file, "path")
		if reason := str(file, "error"); reason != "" {
			text += " · " + reason
		} else if n >= len(files) {
			text += " · " + str(file, "errorCode")
		} else if summary := toolGroupReadSummary(file); summary != "" {
			text += " · " + summary
		}
		toolPathTreeRow(n, count, text, ink)
	}
}

// toolAskSummary draws the answered card. The resolved answers carry their own
// question text and labels, so they are the source: pairing them with the
// model's arguments needed ids the arguments usually omit (Ally assigns q1/q2
// only at execution), which left the card with a bare question and no answer.
func toolAskSummary(key string, args, result map[string]any) {

	if answers := list(result, "answers"); len(answers) > 0 {
		for n, raw := range answers {
			answer, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			ui.Column().Key(fmt.Sprintf("%s-answer-%d", key, n)).Style(s.Padding(padCard), s.Gap(5), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(radiusCard)).Children(func() {
				ui.Text(str(answer, "question")).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold))
				for _, raw := range list(answer, "selections") {
					selection, ok := raw.(map[string]any)
					if !ok {
						continue
					}
					if boolOf(selection, "custom") {
						// Typed text is not an offered choice, so it takes no ✓.
						ui.Text(str(selection, "label")).Style(s.FontSize(fsSmall), s.TextColor(s.Palette.Success)).Selectable()
						continue
					}
					ui.Row().Style(s.Gap(gapInline)).Children(func() {
						ui.Text("✓ "+str(selection, "label")).Style(s.FontSize(fsSmall), s.TextColor(s.Palette.Success))
						if boolOf(selection, "recommended") {
							accentChip(locales.Text("推荐"))
						}
					})
				}
				if count := int(num(answer, "imageCount")); count > 0 {
					ui.Textf(locales.Text("%d 张图片"), count).Style(s.FontSize(fsSmall))
				}
			})
		}
		return
	}
	// No answers yet (a card still running, or an older transcript): show what
	// was asked without inventing a choice.

	for n, raw := range list(args, "questions") {
		question, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		ui.Column().Key(fmt.Sprintf("%s-question-%d", key, n)).Style(s.Padding(padCard), s.Gap(5), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(radiusCard)).Children(func() {
			ui.Text(str(question, "question")).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold))
		})
	}
}

func toolDuration(m, result map[string]any) int64 {
	ms := int64(num(m, "durationMs"))
	if ms == 0 {
		ms = int64(num(result, "durationMs"))
		if ms == 0 {
			ms = int64(num(result, "elapsedMs"))
		}
	}
	return ms
}

// Long-running tools that expose sub-second receipts also show live elapsed
// time. Wait already has a remaining-time countdown; MCP targets are opaque.
func toolShowsLiveElapsed(name string, mcp bool) bool {
	return mcp || toolKind(name) != "wait" && describeTool(name).showFastTiming
}

// toolElapsedText is the single policy for visible tool timings. Calls that
// cross an execution/network boundary retain even fast measured durations;
// routine local work only calls attention to delays of at least one second.
// Ask can include human waiting rather than tool execution.
func toolElapsedText(name string, mcp bool, ms int64) string {
	if ms <= 0 || (!mcp && toolKind(name) == "ask") {
		return ""
	}
	if mcp || describeTool(name).showFastTiming || ms >= 1000 {
		return fmtDur(ms)
	}
	return ""
}

// 资源卡右上角的状态阀：表里没有的值原样显示，所以新增状态不会变成空白，
// 但也别让已授权这种常见值落成英文。
var resourceStatusText = map[string]string{
	"running": "运行中", "starting": "启动中", "stopped": "已停止",
	"success": "已完成", "error": "失败", "idle": "空闲",
	"approved": "已授权", "pending_approval": "等待授权",
}

func resourceStatus(status string) string {
	if text, ok := resourceStatusText[strings.ToLower(strings.TrimSpace(status))]; ok {
		return locales.Text(text)
	}
	return status
}

// suggestionLabelMix lifts the suggestion label from muted ink toward body text.
// Pure muted measured 4.4:1 on the light surface — below AA, so 12px labels went
// blurry — while body ink would shout next to an answer.
const suggestionLabelMix float32 = 0.35

// suggestionButton is a bare suggestion under an answer: no edge, no fill, only
// the label, which takes the accent while the pointer or the focus is on it. A
// chip outline competed with the tool card edges around it and read as a control
// rather than a shortcut. It stays built from ButtonBase rather than flat():
// flat() paints its own edge and a full-strength label, so restyling it from the
// outside lost both.
func suggestionButton(text string, ink ...s.Color) ui.Element {
	c := ui.Current()
	button := ui.ButtonBase().Style(s.Height(26), s.Padding(3, 8), s.Radius(radiusSmall), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).Label(text)
	show := hoverOrFocus(button)

	button.Style(s.Background(s.Transparent)).Style(s.BorderWidth(0), s.BorderColor(s.Transparent))
	button.Children(func() {

		ui.Text(text).Style(s.FontSize(fsTiny), s.TextColor(func() s.Color {
			if show() {
				return s.Palette.Accent
			}
			t := c.Theme()
			return uikit.SecondaryInkOf(t, ink...).Mix(t.Text, suggestionLabelMix)
		}), s.SingleLine(true))
	})
	return button
}

func (a *desktop) scheduledTaskSummary(args, result map[string]any) string {
	action := str(args, "action")
	name := str(args, "name")
	if name == "" {
		name = str(obj(result, "task"), "name")
	}
	if name == "" {
		name = str(result, "deletedName")
	}
	id := str(args, "id")
	if id == "" {
		id = str(result, "deleted")
	}
	if name == "" {
		for _, task := range a.tasksF.data.peek().tasks {
			if task.ID == id {
				name = task.Name
				break
			}
		}
	}
	if name == "" {
		name = id
	}
	if name == "" {
		return action
	}
	return action + " · " + name
}

func (a *desktop) serviceReadSummary(args, result map[string]any) string {
	id := str(args, "id")
	name := str(result, "name")
	if name == "" {
		for _, service := range a.tasksF.data.peek().services {
			if service.ID == id {
				name = service.Name
				break
			}
		}
	}
	if name == "" {
		name = id
	}
	if name == "" {
		return "read"
	}
	return "read · " + name
}
