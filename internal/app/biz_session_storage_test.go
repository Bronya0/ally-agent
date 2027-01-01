// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestSessionSnapshotWriterHonorsReaderLimit(t *testing.T) {
	short := SessionSnapshot{ID: "fixture", Title: "short"}
	encoded, err := json.Marshal(short)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkSessionSnapshotSize(short, len(encoded)); err != nil {
		t.Fatalf("exactly at the limit: %v", err)
	}
	short.Title += "-suffix"
	if err := checkSessionSnapshotSize(short, len(encoded)); err == nil {
		t.Fatal("a bigger title would make the stored session unreadable")
	}
}

func TestSessionMergeKeepsRepeatedTurnAfterCompactedToolRow(t *testing.T) {
	q := map[string]any{"role": "user", "content": "same question"}
	a := map[string]any{"role": "assistant", "content": "same answer"}
	rich := map[string]any{"role": "tool_call", "content": "full saved card"}
	archived := map[string]any{"role": "tool_call", "content": "local compact record"}
	got := mergeSessionHistoryMessages([]map[string]any{q, rich, a}, []map[string]any{q, archived, a, q, a})
	if len(got) != 5 || got[1]["content"] != rich["content"] || got[3]["role"] != "user" || got[4]["content"] != a["content"] {
		t.Fatalf("new repeated turn or richer tool card lost: %v", got)
	}
}

func TestSessionMergeDoesNotDuplicateTrailingCompactedTools(t *testing.T) {
	q := map[string]any{"role": "user", "content": "inspect files"}
	rich := map[string]any{"role": "tool_call", "name": "read", "toolCallId": "a", "body": "full saved card"}
	archived := map[string]any{"role": "tool_call", "name": "read", "toolCallId": "a", "body": "compacted"}
	next := map[string]any{"role": "tool_call", "name": "read", "toolCallId": "b"}
	history := []map[string]any{q, archived, next}
	got := mergeSessionHistoryMessages([]map[string]any{q, rich}, history)
	got = mergeSessionHistoryMessages(got, history)
	if !reflect.DeepEqual(got, []map[string]any{q, rich, next}) {
		t.Fatalf("repeated sync must keep the richer card and append only missing tools: %v", got)
	}
}

func TestSessionStorageProjectsDiskWithoutChangingLiveHistoryOrReplay(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	a.modelHistoryCodec = &modelHistoryCodec{protector: oauthTestProtector{gcm}}
	const sid = "disk-projection"
	history := fastCompactFixture()
	history[1].ToolCalls[0].Function.Arguments = `{"purpose":"inspect","code":"OLD_PRIVATE_ARGUMENT"}`
	history[2].Content = "// read | path=\"old.go\"\n\nOLD_PRIVATE_BODY"
	cfg := ConfigState{Model: "m", APIFormat: apiFormatOpenAIResponses, responsesPromptCacheKey: openAIResponsesPromptCacheKey(sid)}
	key := reasoningReplayKey(cfg, "m")
	for _, index := range []int{1, 21} {
		ordinal := index / 2
		label := "recent"
		if index == 1 {
			label = "OLD_PRIVATE_REPLAY"
		}
		reasoning, _ := json.Marshal(map[string]any{"type": "reasoning", "id": "rs_" + label, "encrypted_content": label, "summary": []any{}})
		call, _ := json.Marshal(map[string]any{"type": "function_call", "id": "fc_" + label, "call_id": history[index].ToolCalls[0].ID, "name": "read", "arguments": history[index].ToolCalls[0].Function.Arguments})
		a.reasoningStash.appendResponses(key, responsesMessageKey(ordinal, history[index]), []json.RawMessage{reasoning, call})
	}
	a.saveHistory(sid, history)
	if !reflect.DeepEqual(a.loadSessionHistoryCopy(sid), history) || len(a.reasoningStash.get(key).responsesNative) != 2 {
		t.Fatal("disk save changed live context/replay")
	}
	raw, err := json.Marshal(a.modelHistoryForStorage(sid, history))
	if err != nil {
		t.Fatal(err)
	}
	var metadata []modelHistoryMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil || len(metadata[0].ProtectedState) == 0 {
		t.Fatal("protected recovery payload missing")
	}
	plain, err := a.modelHistoryCodec.protector.Open(metadata[0].ProtectedState)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"OLD_PRIVATE_ARGUMENT", "OLD_PRIVATE_BODY", "OLD_PRIVATE_REPLAY"} {
		if strings.Contains(string(raw), secret) || strings.Contains(string(plain), secret) {
			t.Fatalf("old private payload survived: %s", secret)
		}
	}
	b := newIsolatedChatTestApp(t)
	b.sessionsDir, b.historiesDir, b.modelHistoryCodec = a.sessionsDir, a.historiesDir, a.modelHistoryCodec
	b.sessionDB, err = openSessionDatabase(filepath.Join(a.AppDataDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.sessionDB.close()
	restored := b.loadSessionHistoryCopy(sid)
	if len(restored) != 5 || !isFastCompactHistory(restored[0]) || restored[2].ToolCalls[0].ID != "call-5" {
		t.Fatal("restart lost current task pairing")
	}
	payload := b.reasoningStash.get(key)
	if payload == nil || len(payload.responsesNative) != 1 || len(payload.nativeResponses(0, restored[2])) != 2 {
		t.Fatal("restart resurrected old replay or lost reindexed current replay")
	}
	// The original native pair has no message item. Replay should still
	// synthesize the visible disk answer at the provider boundary.
	_, input := buildOpenAIResponsesInput(restored, payload)
	wireJSON, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]any
	if err := json.Unmarshal(wireJSON, &wire); err != nil {
		t.Fatal(err)
	}
	for i, item := range wire {
		if item["encrypted_content"] != "recent" {
			continue
		}
		if i == 0 || i+1 == len(wire) || wire[i-1]["content"] != "answer-5" ||
			wire[i+1]["id"] != "fc_recent" || wire[i+1]["call_id"] != "call-5" {
			t.Fatalf("wire replay did not restore visible text and adjacent native pair: %s", wireJSON)
		}
		return
	}
	t.Fatalf("wire request lost the recent encrypted reasoning: %s", wireJSON)
}

func TestSessionSnapshotStorageOnlyTrimsOldToolRows(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	a.modelHistoryCodec = nil
	if err := a.saveHistory("snapshot", fastCompactFixture()); err != nil {
		t.Fatal(err)
	}
	snapshot := SessionSnapshot{ID: "snapshot", Draft: "unsent draft", Messages: []map[string]any{
		{"role": "user", "content": "requirements"},
		{"role": "assistant", "content": "complete answer"},
		{"role": "tool_call", "toolCallId": "call-0", "name": "read", "status": "error", "args": "old args", "result": map[string]any{"ok": false, "exitCode": 1, "output": "old output"}},
		{"role": "tool_call", "toolCallId": "call-5", "name": "read", "status": "success", "args": "recent args", "result": map[string]any{"output": "recent output"}},
	}}
	before, _ := json.Marshal(snapshot)
	record, err := a.readSessionRecord(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored := projectArchivedToolRows(snapshot, sessionHistoryMessages(record.History))
	after, _ := json.Marshal(snapshot)
	if string(before) != string(after) || stored.Draft != snapshot.Draft || !reflect.DeepEqual(stored.Messages[3], snapshot.Messages[3]) {
		t.Fatal("storage projection changed its source, draft or current tool")
	}
	old := stored.Messages[2]
	if old["args"] != nil || old["fastCompacted"] != true || old["status"] != "error" || old["result"].(map[string]any)["output"] != nil || old["result"].(map[string]any)["ok"] != false {
		t.Fatal("old tool body survived or execution outcome changed")
	}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	restored, err := a.LoadSession("snapshot")
	if err != nil {
		t.Fatal(err)
	}
	if restored.Messages[2]["args"] != nil || restored.Messages[3]["args"] != "recent args" || restored.Messages[3]["result"].(map[string]any)["output"] != nil || restored.Draft != snapshot.Draft {
		t.Fatal("snapshot save did not use the shared projection")
	}
}

func TestArchivedToolProjectionDoesNotTrimReusedIDFromNewerSnapshot(t *testing.T) {
	history := []openai.ChatCompletionMessage{encodeFastCompactHistory([]fastCompactEntry{{Role: "tool_call", ToolCallID: "reused", Name: "read", Content: "old"}})}
	latest := map[string]any{"role": "tool_call", "toolCallId": "reused", "name": "read", "args": "new args"}
	snapshot := SessionSnapshot{Messages: []map[string]any{{"role": "tool_call", "toolCallId": "reused", "name": "read", "args": "old args"}, latest}}
	got := projectArchivedToolRows(snapshot, history)
	if !reflect.DeepEqual(got.Messages, snapshot.Messages) || got.Messages[1]["args"] != "new args" {
		t.Fatal("stale checkpoint compacted reused ID")
	}
}
