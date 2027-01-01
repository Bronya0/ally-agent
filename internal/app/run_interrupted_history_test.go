// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestRunKeepsOnlyLastVisiblePartialReplyWithoutExecutingUnfinishedTools(t *testing.T) {
	for _, mode := range []string{"disconnect", "cancel", "retried_disconnect"} {
		t.Run(mode, func(t *testing.T) {
			const last = "visible partial 答复"
			const discarded = "superseded first attempt"
			var attempts atomic.Int32
			c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if n := attempts.Add(1); mode == "retried_disconnect" && n == 1 {
					fmt.Fprint(w, sseChatChunk(discarded))
					return
				}
				fmt.Fprint(w, sseChatChunk(last), sseChatToolCallChunk("call_unfinished", "create", `{"path":"unfinished.txt","content":"must not run"}`))
				if mode == "cancel" {
					w.(http.Flusher).Flush()
					select {
					case <-r.Context().Done():
					case <-time.After(4 * time.Second):
					}
				}
			})
			c.a.config.LLMRetries = 0
			if mode == "retried_disconnect" {
				c.a.config.LLMRetries = 1
			}
			p := c.newSession()
			id := c.send(p, `{"message":"write a response"}`)
			want := "error"
			if mode == "cancel" {
				want = "cancelled"
				deadline := time.Now().Add(3 * time.Second)
				for {
					events, _ := c.sink.ring.since(0)
					visible := false
					for _, event := range events {
						if event.Name == "run:stream" && strings.Contains(string(event.Payload), last) {
							visible = true
							break
						}
					}
					if visible {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("the partial response was never emitted")
					}
					time.Sleep(2 * time.Millisecond)
				}
				c.call("POST", p+"/cancel?runId="+id, "", 200)
			}
			result := c.poll(p, id, want)
			if result["result"] != "" {
				t.Fatalf("incomplete text became a finished answer: %v", result)
			}
			saved := c.call("GET", p+"/messages", "", 200)
			wire, err := json.Marshal(saved)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(string(wire), last) != 1 || strings.Contains(string(wire), discarded) || strings.Contains(string(wire), "call_unfinished") {
				t.Fatalf("partial answer missing, duplicated, or mixed with unexecuted calls: %s", wire)
			}
			if _, err := os.Stat(filepath.Join(saved["workspace"].(string), "unfinished.txt")); !os.IsNotExist(err) {
				t.Fatalf("unfinished call must not touch the workspace: %v", err)
			}
			if mode == "retried_disconnect" && attempts.Load() != 2 {
				t.Fatalf("expected exactly one retry, got %d attempts", attempts.Load())
			}
		})
	}
}

func TestAPIResultSkipsNativeCancellationAfterRestart(t *testing.T) {
	const partial = "Only the beginning of"
	const completed = "An earlier completed reply."
	c := newRunTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseChatChunk(partial))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
		}
	})
	path := c.newSession()
	id := strings.TrimPrefix(path, "sessions/")
	if err := c.a.saveHistory(id, []openai.ChatCompletionMessage{
		{Role: "user", Content: "An earlier question."},
		{Role: "assistant", Content: completed},
	}); err != nil {
		t.Fatal(err)
	}
	// A native run has no HTTP task checkpoint to read on restart.
	run, err := c.a.StartChat(ChatRequest{SessionID: id, Message: "A second question."})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		events, _ := c.sink.ring.since(0)
		visible := false
		for _, event := range events {
			if event.Name == "run:stream" && strings.Contains(string(event.Payload), partial) {
				visible = true
				break
			}
		}
		if visible {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("partial answer was never streamed")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := c.a.CancelRun(run); err != nil {
		t.Fatal(err)
	}
	if got := c.poll(path, run, "cancelled")["result"]; got != "" {
		t.Fatalf("live cancelled result = %q", got)
	}

	fresh := newAppState(c.a.AppDataDir())
	fresh.initialized, fresh.sessionsDir, fresh.historiesDir = true, c.a.sessionsDir, c.a.historiesDir
	history := fresh.loadSessionHistoryCopy(id)
	if end := len(history); end < 2 || history[end-2].Content != partial || !isCancelledTurnMarker(history[end-1]) {
		t.Fatalf("partial response and marker were not persisted: %#v", history)
	}
	check := func(stage string) {
		t.Helper()
		rec, payload := apiRequest(t, fresh.apiMux(), "GET", "/api/v1/"+path+"/result", "", "")
		if got := apiRequireOK(t, rec, payload)["result"]; got != completed {
			t.Fatalf("%s: result = %q, want %q", stage, got, completed)
		}
		rec, payload = apiRequest(t, fresh.apiMux(), "GET", "/api/v1/"+path+"/messages", "", "")
		rows := apiRequireOK(t, rec, payload)["messages"].([]any)
		foundPartial := false
		for _, raw := range rows {
			content := stringValue(raw.(map[string]any)["content"])
			if strings.Contains(content, cancelledTurnMarker().Content) {
				t.Fatal("private control marker appeared in the transcript")
			}
			foundPartial = foundPartial || content == partial
		}
		if !foundPartial {
			t.Fatal("partial answer disappeared from the transcript")
		}
	}
	check("restarted")

	history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "Unanswered follow-up."})
	fresh.beginHistoryTask(id, history)
	candidate, err := fresh.projectFastCompactHistory(t.Context(), id, history)
	if err != nil || !candidate.messageChange {
		t.Fatalf("the cancelled task was not packed: %+v; %v", candidate, err)
	}
	if err := fresh.saveHistory(id, candidate.history); err != nil {
		t.Fatal(err)
	}
	check("compacted after restart")
}

func TestAPIResultSkipsIncompleteNativeReplyAfterFailure(t *testing.T) {
	for _, mode := range []string{"disconnect", "length"} {
		t.Run(mode, func(t *testing.T) {
			const partial = "only a partial answer"
			const completed = "an older completed answer"
			c := newRunTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, sseChatChunk(partial))
				if mode == "length" {
					fmt.Fprint(w, sseChatFinishChunk("length"))
				}
			})
			c.a.config.LLMRetries = 0
			path := c.newSession()
			id := strings.TrimPrefix(path, "sessions/")
			if err := c.a.saveHistory(id, []openai.ChatCompletionMessage{
				{Role: "user", Content: "An earlier question."},
				{Role: "assistant", Content: completed},
			}); err != nil {
				t.Fatal(err)
			}
			run, err := c.a.StartChat(ChatRequest{SessionID: id, Message: "A second question."})
			if err != nil {
				t.Fatal(err)
			}
			if got := c.poll(path, run, "error")["result"]; got != "" {
				t.Fatalf("live error result = %q", got)
			}

			fresh := newAppState(c.a.AppDataDir())
			fresh.initialized, fresh.sessionsDir, fresh.historiesDir = true, c.a.sessionsDir, c.a.historiesDir
			check := func(stage string) {
				t.Helper()
				rec, payload := apiRequest(t, fresh.apiMux(), "GET", "/api/v1/"+path+"/result", "", "")
				if got := apiRequireOK(t, rec, payload)["result"]; got != completed {
					t.Fatalf("%s: result = %q, want %q", stage, got, completed)
				}
				rec, payload = apiRequest(t, fresh.apiMux(), "GET", "/api/v1/"+path+"/messages", "", "")
				rows := apiRequireOK(t, rec, payload)["messages"].([]any)
				foundPartial := false
				for _, raw := range rows {
					content := stringValue(raw.(map[string]any)["content"])
					if strings.Contains(content, incompleteReplyNotice) {
						t.Fatal("private control marker appeared in the transcript")
					}
					foundPartial = foundPartial || content == partial
				}
				if !foundPartial {
					t.Fatal("incomplete text disappeared from transcript")
				}
			}
			check("restarted")
			history := append(fresh.loadSessionHistoryCopy(id), openai.ChatCompletionMessage{Role: "user", Content: "Unanswered follow-up."})
			fresh.beginHistoryTask(id, history)
			candidate, err := fresh.projectFastCompactHistory(t.Context(), id, history)
			if err != nil || !candidate.messageChange {
				t.Fatalf("the incomplete task was not packed: %+v; %v", candidate, err)
			}
			if err := fresh.saveHistory(id, candidate.history); err != nil {
				t.Fatal(err)
			}
			check("compacted after restart")
		})
	}
}

func TestIncompleteReplyControlDoesNotReplaceRealUserInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marker openai.ChatCompletionMessage
	}{
		{"cancelled", cancelledTurnMarker()},
		{"provider error", incompleteReplyMarker()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			question := openai.ChatCompletionMessage{Role: "user", Content: "current question"}
			partial := openai.ChatCompletionMessage{Role: "assistant", Content: "partial answer"}
			backend := []openai.ChatCompletionMessage{
				{Role: "user", Content: "previous question"},
				{Role: "assistant", Content: "completed answer"},
				question, partial, tc.marker,
			}
			t.Run("compaction input and task boundary", func(t *testing.T) {
				if got, ok := latestCompactUserInput(backend); !ok || got.Content != question.Content {
					t.Errorf("latest input = %q, want %q", got.Content, question.Content)
				}
				if got := inferHistoryTaskStart(backend); got != 2 {
					t.Errorf("inferred task started at %d (%q), want the current question at 2", got, backend[got].Content)
				}
				if key := historyTaskKey(tc.marker); key != "" {
					t.Error("a host control marker received a user task key")
				}
			})
			t.Run("frontend overlap", func(t *testing.T) {
				frontend := []ChatMessageInput{
					{Role: question.Role, Content: question.Content},
					{Role: partial.Role, Content: partial.Content},
					{Role: "user", Content: "a new frontend input"},
					{Role: "user", Content: "another new frontend input"},
				}
				got := appendFrontendHistoryDelta(cloneChatMessages(backend), backend, frontend)
				if len(got) != len(backend)+2 || got[len(backend)].Content != frontend[2].Content ||
					got[len(backend)+1].Content != frontend[3].Content {
					t.Fatalf("control message broke overlap and dropped frontend input: %#v", got)
				}
			})
		})
	}
}

func TestInitialImageSourceSaveFailurePreservesAcceptedInput(t *testing.T) {
	const question = "Keep the accepted user question."
	var calls atomic.Int32
	c := newRunTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, subagentTextReply("unexpected provider call"))
	})
	c.a.config.ImageGeneration = &ImageGenerationConfig{Enabled: true}
	// A regular file in place of the image directory deterministically fails saves.
	if err := os.WriteFile(c.a.imagesDir(), []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	path := c.newSession()
	attachments := []AttachmentInput{{
		ID: "paste", Name: "original-attachment.png", Kind: "image", Type: "image/png",
		DataURL: generatedImageDataURL(imageTestPNG(t), "image/png"),
	}}
	body, err := json.Marshal(map[string]any{"message": question, "attachments": attachments})
	if err != nil {
		t.Fatal(err)
	}
	run := c.send(path, string(body))
	if got := c.poll(path, run, "error")["result"]; got != "" || calls.Load() != 0 {
		t.Fatalf("failed image save still started model work: result=%q calls=%d", got, calls.Load())
	}
	fresh := newAppState(c.a.AppDataDir())
	fresh.initialized, fresh.sessionsDir, fresh.historiesDir = true, c.a.sessionsDir, c.a.historiesDir
	rec, payload := apiRequest(t, fresh.apiMux(), "GET", "/api/v1/"+path+"/messages", "", "")
	rows := apiRequireOK(t, rec, payload)["messages"].([]any)
	for _, raw := range rows {
		row := raw.(map[string]any)
		content := stringValue(row["content"])
		if row["role"] == "user" && strings.Contains(content, question) && strings.Contains(content, attachments[0].Name) {
			return
		}
	}
	t.Fatalf("accepted question and attachment description missing after restart: %v", rows)
}

func TestInterruptedResponsesDoesNotRegenerateCompletedImage(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	for _, mode := range []string{"final_image_disconnect", "preview_disconnect", "preview_without_final"} {
		t.Run(mode, func(t *testing.T) {
			partial := mode != "final_image_disconnect"
			var attempts atomic.Int32
			c := newRunTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if attempts.Add(1) != 1 {
					fmt.Fprint(w, sseResponsesEvent(`{"type":"response.output_text.delta","delta":"retried"}`), sseResponsesEvent(`{"type":"response.completed","response":{}}`))
					return
				}
				if partial {
					fmt.Fprint(w, sseResponsesEvent(fmt.Sprintf(`{"type":"response.image_generation_call.partial_image","item_id":"im_test","partial_image_b64":%q}`, encoded)))
				} else {
					fmt.Fprint(w, sseResponsesEvent(fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","id":"im_test","status":"completed","result":%q}}`, encoded)))
				}
				if mode == "preview_without_final" {
					fmt.Fprint(w, sseResponsesEvent(`{"type":"response.completed","response":{}}`))
				}
			})
			c.a.config.Models[0].APIFormat = apiFormatOpenAIResponses
			c.a.config.LLMRetries = 1
			p := c.newSession()
			id := c.send(p, `{"message":"render a small fixture"}`)
			if partial {
				result := c.poll(p, id, "done")
				if attempts.Load() != 2 || result["result"] != "retried" {
					t.Fatalf("preview-only stream lost its normal retry: requests=%d result=%v", attempts.Load(), result)
				}
				return
			}
			c.poll(p, id, "error")
			if attempts.Load() != 1 {
				t.Fatalf("a completed image triggered another model request: %d requests", attempts.Load())
			}
			events, _ := c.sink.ring.since(0)
			for _, event := range events {
				if event.Name == "run:image" && strings.Contains(string(event.Payload), `"imageRef":`) {
					return
				}
			}
			t.Fatal("completed image was not delivered")
		})
	}
}

func TestProvider400RecoveryDiscardsAlreadyPublishedAttempt(t *testing.T) {
	var attempts atomic.Int32
	c := newRunTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if attempts.Add(1) == 1 {
			fmt.Fprint(w, sseChatChunk("obsolete beginning"), sseResponsesEvent(`{"error":{"message":"400 bad request: invalid signature in thinking block","type":"invalid_request_error"}}`))
			return
		}
		fmt.Fprint(w, subagentTextReply("recovered response"))
	})
	c.a.config.LLMRetries = 1
	p := c.newSession()
	id := c.send(p, `{"message":"write a response"}`)
	c.poll(p, id, "done")
	events, _ := c.sink.ring.since(0)
	for _, event := range events {
		if event.Name == "run:retry" && strings.Contains(string(event.Payload), "reasoning signature cleared") {
			if !strings.Contains(string(event.Payload), `"discardCurrentResponse":true`) {
				t.Fatalf("retry did not clear the obsolete published response: %s", event.Payload)
			}
			return
		}
	}
	t.Fatal("no signature-recovery retry was published")
}
