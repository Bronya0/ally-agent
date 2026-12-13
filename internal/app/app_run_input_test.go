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
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestInjectRunAttachments(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.runInputs["run"] = make(chan runInput, runInputBufferSize)
	attachments := []AttachmentInput{
		{Name: "note.txt", Kind: "text", Text: "attachment marker"},
		{Name: "image.png", Kind: "image", Type: "image/png", DataURL: "data:image/png;base64,aGVsbG8="},
	}
	if err := app.InjectRunMessage("run", "", attachments...); err != nil {
		t.Fatal(err)
	}
	attachments[0].Text = "mutated"
	out, latest, err := app.appendPendingRunInputs("run", "session", ConfigState{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || len(out) != 1 || len(out[0].MultiContent) != 2 {
		t.Fatalf("expected multimodal user input: %+v", out)
	}
	if !strings.Contains(out[0].MultiContent[0].Text, "attachment marker") || strings.Contains(out[0].MultiContent[0].Text, "mutated") {
		t.Fatal("queued attachment data was lost or shared with caller")
	}
	if out[0].MultiContent[1].ImageURL.URL != attachments[1].DataURL {
		t.Fatal("image data was not delivered")
	}
}

func TestInjectRunMessageRequiresText(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	if err := app.InjectRunMessage("run-1", "   "); err == nil {
		t.Fatal("InjectRunMessage(blank) error = nil, want error")
	}
}

func TestInjectRunMessageUnknownRun(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	if err := app.InjectRunMessage("run-missing", "hello"); err == nil {
		t.Fatal("InjectRunMessage(unknown run) error = nil, want error")
	}
}

func TestInjectRunMessageQueueFull(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	runID := "run-full"
	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	app.mu.Lock()
	app.runs[runID] = cancel
	app.runInputs[runID] = make(chan runInput, 2)
	app.mu.Unlock()

	// Fill the queue directly, then a normal call must fail fast instead of
	// blocking the frontend.
	app.mu.Lock()
	app.runInputs[runID] <- runInput{Text: "a"}
	app.runInputs[runID] <- runInput{Text: "b"}
	app.mu.Unlock()

	if err := app.InjectRunMessage(runID, "c"); err == nil {
		t.Fatal("InjectRunMessage(queue full) error = nil, want error")
	}
}

func TestInjectRunMessageAfterFinishRun(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	runID := "run-finished"
	app.mu.Lock()
	app.runInputs[runID] = make(chan runInput, 2)
	app.mu.Unlock()

	app.releaseRun(runID)
	if err := app.InjectRunMessage(runID, "x"); err == nil {
		t.Fatal("InjectRunMessage(after releaseRun) error = nil, want error")
	}
}

func TestAppendPendingRunInputsEmpty(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	runID := "run-empty"
	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	app.mu.Lock()
	app.runs[runID] = cancel
	app.runInputs[runID] = make(chan runInput, runInputBufferSize)
	app.mu.Unlock()

	messages := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleAssistant, Content: "ok"}}
	out, latest, err := app.appendPendingRunInputs(runID, "session", ConfigState{}, messages)
	if err != nil {
		t.Fatal(err)
	}
	if latest != nil {
		t.Fatalf("appendPendingRunInputs(empty queue) latest = %+v, want nil", latest)
	}
	if len(out) != len(messages) {
		t.Fatalf("appendPendingRunInputs(empty queue) = %d messages, want %d", len(out), len(messages))
	}
}

func TestAppendPendingRunInputsOrder(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	runID := "run-order"
	_, cancel := context.WithCancel(context.Background())
	defer cancel()

	app.mu.Lock()
	app.runs[runID] = cancel
	app.runSessions[runID] = "session-order"
	app.runInputs[runID] = make(chan runInput, runInputBufferSize)
	app.mu.Unlock()

	if err := app.InjectRunMessage(runID, "first"); err != nil {
		t.Fatalf("InjectRunMessage() error = %v", err)
	}
	if err := app.InjectRunMessage(runID, "second"); err != nil {
		t.Fatalf("InjectRunMessage() error = %v", err)
	}

	base := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleAssistant, Content: "prior"}}
	out, latest, err := app.appendPendingRunInputs(runID, "session", ConfigState{}, base)
	if err != nil {
		t.Fatal(err)
	}
	if latest == nil || latest.Text != "second" {
		t.Fatalf("appendPendingRunInputs(queued) latest = %+v, want second input", latest)
	}
	if len(out) != 3 {
		t.Fatalf("appendPendingRunInputs() = %d messages, want 3", len(out))
	}
	for i, want := range []string{"first", "second"} {
		msg := out[len(base)+i]
		if msg.Role != openai.ChatMessageRoleUser || msg.Content != want {
			t.Fatalf("injected message %d = %+v, want user %q", i, msg, want)
		}
	}
	// The queue is drained: a second call injects nothing.
	if _, latest, err := app.appendPendingRunInputs(runID, "session", ConfigState{}, out); latest != nil || err != nil {
		t.Fatalf("appendPendingRunInputs(after drain) = latest %+v, err %v", latest, err)
	}
}

func TestAppendPendingRunInputsAfterFinishRun(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	runID := "run-gone"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app.mu.Lock()
	app.runs[runID] = cancel
	app.runInputs[runID] = make(chan runInput, runInputBufferSize)
	app.mu.Unlock()
	app.releaseRun(runID)
	if ctx.Err() != context.Canceled {
		t.Fatal("finished run still attached to its parent")
	}

	base := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "keep"}}
	out, latest, err := app.appendPendingRunInputs(runID, "session", ConfigState{}, base)
	if err != nil {
		t.Fatal(err)
	}
	if latest != nil || len(out) != 1 || out[0].Content != "keep" {
		t.Fatalf("appendPendingRunInputs(after finish) = latest %+v, %d messages; want nil, 1", latest, len(out))
	}
}
