// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

type delegateAskInvocationKey struct{}

type delegateAskInvocation struct {
	run       *SubagentRun
	lastStep  bool
	answerSeq int
}

func delegateAskInvocationFromContext(ctx context.Context) *delegateAskInvocation {
	child, _ := ctx.Value(delegateAskInvocationKey{}).(*delegateAskInvocation)
	return child
}

// One structured question batch per child. Ownership and state are protected
// by subRunsMu, and its answer is consumed by the suspended tool exactly once.
type pendingDelegateAsk struct {
	id      string
	request AskRequest
	ctx     context.Context
	ready   chan struct{}
	answer  AskResult
	seq     int
	done    bool
}

type delegateAskAnswer struct {
	AskID   string               `json:"askId"`
	Answers []AskSubmittedAnswer `json:"answers"`
}

func isDelegateAskAnswer(text string) bool {
	if !strings.HasPrefix(text, "{") {
		return false
	}
	var envelope struct {
		AskID json.RawMessage `json:"askId"`
	}
	return json.Unmarshal([]byte(text), &envelope) == nil && len(envelope.AskID) != 0
}

// Called while subRunsMu is held.
func answerDelegateAsk(r *SubagentRun, text string) (DelegateMessage, error) {
	badAnswer := func(message string) (DelegateMessage, error) {
		return DelegateMessage{}, codedToolError("E_BAD_ASK_ANSWER", errors.New(message))
	}
	ask := r.control.ask
	if ask == nil || ask.done || ask.ctx.Err() != nil {
		return badAnswer("child ask is no longer pending")
	}
	if utf8.RuneCountInString(text) > 4096 {
		return badAnswer("structured child answer exceeds 4096 characters")
	}
	var reply delegateAskAnswer
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&reply) != nil || decoder.Decode(new(any)) != io.EOF {
		return badAnswer("send task must contain one JSON answer with askId and answers")
	}
	if reply.AskID != ask.id {
		return badAnswer("askId does not match this child's pending ask")
	}
	for _, answer := range reply.Answers {
		if len(answer.Images) != 0 || len(answer.ImageNames) != 0 {
			return badAnswer("child answers support option IDs and text, not images")
		}
	}
	answer, err := resolveAskSubmission(ask.id, ask.request, reply.Answers)
	if err != nil {
		return DelegateMessage{}, err
	}
	message := r.addMessage("answer", text)
	ask.answer, ask.seq, ask.done = answer, message.Seq, true
	close(ask.ready)
	return message, nil
}

func delegateAskWaitError(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return codedToolError("E_ASK_TIMEOUT", errors.New("no child ask answer received before the deadline"))
	}
	return codedToolError("E_ASK_CANCELLED", errors.New("child ask was cancelled"))
}

func (a *App) executeDelegateAsk(ctx context.Context, call *delegateAskInvocation, req AskRequest) (AskResult, error) {
	r := call.run
	if r.control == nil {
		return AskResult{}, codedToolError("E_TOOL_DISABLED", errors.New("ask requires a chat parent for this child"))
	}
	if call.lastStep {
		return AskResult{}, codedToolError("E_ASK_STEP_LIMIT", errors.New("no child work step remains to use the answer"))
	}
	req = fillAskIDs(req)
	if err := validateAskRequest(req); err != nil {
		return AskResult{}, err
	}

	waitCtx := ctx
	if timeout, bounded := ctx.Value(askTimeoutKey{}).(time.Duration); bounded {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if waitCtx.Err() != nil {
		return AskResult{}, delegateAskWaitError(waitCtx)
	}
	ask := &pendingDelegateAsk{request: req, ctx: waitCtx, ready: make(chan struct{})}
	c := r.control
	a.subRunsMu.Lock()
	if c.closed || !c.slot || waitCtx.Err() != nil {
		a.subRunsMu.Unlock()
		return AskResult{}, delegateAskWaitError(waitCtx)
	}
	// Each ID incorporates the globally unique child ID plus the same ordered
	// sequence used to address the notice. A later ask cannot consume this reply.
	ask.id = fmt.Sprintf("%s.%d", r.ID, r.exchangeRevision+1)
	c.ask = ask
	r.Status, r.Blocker = "waiting", truncateRunes(req.Questions[0].Question, 512)
	deadline, bounded := waitCtx.Deadline()
	details := struct {
		AskID      string        `json:"askId"`
		Questions  []AskQuestion `json:"questions"`
		DeadlineAt int64         `json:"deadlineAt,omitempty"`
	}{AskID: ask.id, Questions: req.Questions}
	if bounded {
		details.DeadlineAt = deadline.UnixMilli()
	}
	body, _ := json.Marshal(details)
	r.notifyParent("question", string(body))
	event := r.exchangeEvent()
	event["status"], event["blocker"] = r.Status, r.Blocker
	event["askId"], event["questions"] = ask.id, req.Questions
	if details.DeadlineAt != 0 {
		event["deadlineAt"] = details.DeadlineAt
	}
	subagentEventPayload(r, event)
	a.releaseSubagentSlot()
	c.slot = false
	a.subRunsMu.Unlock()
	a.emit("sub:state", event)

	select {
	case <-ask.ready:
	case <-waitCtx.Done():
	}
	a.subRunsMu.Lock()
	// Successful submission wins a simultaneous deadline. Keep the completed
	// ask pointer until the worker resumes so the host sees queued work.
	ask.done = true
	answer, answerSeq := ask.answer, ask.seq
	a.subRunsMu.Unlock()

	if ctx.Err() == nil {
		if err := a.startDelegateSlot(ctx, r); err != nil {
			return AskResult{}, delegateAskWaitError(ctx)
		}
	}
	a.subRunsMu.Lock()
	c.ask = nil
	a.subRunsMu.Unlock()
	if ctx.Err() != nil {
		return AskResult{}, delegateAskWaitError(ctx)
	}
	if answerSeq == 0 {
		return AskResult{}, delegateAskWaitError(waitCtx)
	}
	call.answerSeq = answerSeq
	return answer, nil
}

// The standard ask result summarizes option labels. Retain selected IDs in
// the child's wire result too, including when two labels have the same text.
func delegateAskOptionIDs(result AskResult) string {
	type selection struct {
		QuestionID string   `json:"questionId"`
		OptionIDs  []string `json:"selectedOptionIds"`
	}
	items := make([]selection, 0, len(result.Answers))
	for _, answer := range result.Answers {
		selected := selection{QuestionID: answer.QuestionID, OptionIDs: []string{}}
		for _, option := range answer.Selections {
			if option.OptionID != "" {
				selected.OptionIDs = append(selected.OptionIDs, option.OptionID)
			}
		}
		items = append(items, selected)
	}
	data, _ := json.Marshal(items)
	return "\nselected option IDs: " + string(data)
}
