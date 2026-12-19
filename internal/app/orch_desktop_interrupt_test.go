// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDesktopEscParentThenChildren(t *testing.T) {
	for _, mode := range []string{"second Esc", "finish and replay", "naturally parked", "hard API"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			parked := make(chan bool, 4)
			childResult, parentResult := make(chan string, 4), make(chan string, 4)
			a.events = nativeEventSink{send: func(name string, payload any) {
				p, _ := payload.(map[string]any)
				status, _ := p["status"].(string)
				switch name {
				case "run:waiting_children":
					paused, _ := p["parentInterrupted"].(bool)
					parked <- paused
				case "sub:done", "sub:error":
					childResult <- status
				case "run:done", "run:error":
					parentResult <- status
				}
			}}
			entered, childEntered, mainClosed := make(chan struct{}, 4), make(chan struct{}, 4), make(chan struct{}, 4)
			releaseChild, reportSeen := make(chan struct{}, 1), make(chan bool, 1)
			worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				childEntered <- struct{}{}
				select {
				case <-r.Context().Done():
				case <-releaseChild:
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, subagentTextReply("finding survived parent Esc"))
				}
			}))
			defer worker.Close()
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req subagentReportRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch {
				case requestHasMessage(req, "user", "next"):
					reportSeen <- requestHasMessage(req, "user", "finding survived parent Esc")
					fmt.Fprint(w, subagentTextReply("next reply"))
				case len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Content == "start":
					fmt.Fprint(w, subagentToolCallReply("subagent", `{"task":"report","role":"review","maxSteps":4}`))
				default:
					entered <- struct{}{}
					if mode == "naturally parked" {
						fmt.Fprint(w, subagentTextReply("natural answer"))
						return
					}
					<-r.Context().Done()
					mainClosed <- struct{}{}
				}
			}))
			defer main.Close()
			cfg := subagentReportBaseConfig(main.URL, a.config.Workspace)
			model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: worker.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
			cfg.Models = []ModelConfig{model}
			req := ChatRequest{SessionID: "desktop-esc", Message: "start", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}}
			runID, err := a.StartChat(req)
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(runID)
			awaitChildTest(t, entered)
			awaitChildTest(t, childEntered)
			switch mode {
			case "hard API":
				if err := a.CancelRun(runID); err != nil {
					t.Fatal(err)
				}
			case "naturally parked":
				if awaitChildTest(t, parked) {
					t.Fatal("parent was not naturally parked")
				}
				if err := a.InterruptDesktopRun(runID); err != nil {
					t.Fatal(err)
				}
			default:
				if err := a.InterruptDesktopRun(runID); err != nil {
					t.Fatal(err)
				}
				awaitChildTest(t, mainClosed)
				if !awaitChildTest(t, parked) {
					t.Fatal("parent interrupt marker missing")
				}
				rows := a.GetSubagents()
				if len(rows) != 1 || rows[0].Status != "running" {
					t.Fatalf("first press did not preserve worker: %+v", rows)
				}
				if err := a.InjectRunMessage(runID, "must not be silently queued"); err == nil {
					t.Fatal("accepted input after parent interruption")
				}
				if mode == "second Esc" {
					if err := a.InterruptDesktopRun(runID); err != nil {
						t.Fatal(err)
					}
				} else {
					releaseChild <- struct{}{}
				}
			}
			want := "cancelled"
			if mode == "finish and replay" {
				want = "completed"
			}
			if got := awaitChildTest(t, childResult); got != want {
				t.Fatalf("worker status = %q, want %q", got, want)
			}
			if got := awaitChildTest(t, parentResult); !strings.Contains(got, "cancel") {
				t.Fatalf("main status = %q", got)
			}
			if mode != "finish and replay" {
				return
			}
			req.Message = "next"
			next, err := a.StartChat(req)
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(next)
			if !awaitChildTest(t, reportSeen) {
				t.Fatal("worker result missing on next parent turn")
			}
			awaitChildTest(t, parentResult)
		})
	}
}

// A non-desktop owner (e.g. HTTP) has no parent-only phase. The desktop
// shortcut still stops that run as before.
func TestDesktopEscWithoutPhaseCancelsExistingRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &App{runs: map[string]context.CancelFunc{"api": cancel}}
	if err := a.InterruptDesktopRun("api"); err != nil || ctx.Err() != context.Canceled {
		t.Fatalf("fallback did not cancel the run: %v, %v", err, ctx.Err())
	}
}
