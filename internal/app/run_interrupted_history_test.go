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

func TestInterruptedResponsesDoesNotRegenerateCompletedImage(t *testing.T) {
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(pngBytes.Bytes())
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("preview_only_%v", partial), func(t *testing.T) {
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
				// Connection closes before the overall response was completed.
			})
			c.a.config.Models[0].APIFormat = apiFormatOpenAIResponses
			c.a.config.LLMRetries = 1
			p := c.newSession()
			id := c.send(p, `{"message":"render a small fixture"}`)
			if partial {
				c.poll(p, id, "done")
				if attempts.Load() != 2 {
					t.Fatalf("preview-only stream lost its normal retry: %d requests", attempts.Load())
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
