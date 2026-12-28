// SPDX-License-Identifier: GPL-3.0-only
package previewdiag

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

type subscription struct {
	callback        func(mygo.ConsoleMessage)
	calls, offCalls int
}

func (s *subscription) subscribe(fn func(mygo.ConsoleMessage)) func() {
	s.calls++
	s.callback = fn
	return func() { s.offCalls++ }
}

func TestConsoleDisabledAndUnknownDocument(t *testing.T) {
	sub := new(subscription)
	emit := func(event) { t.Fatal("disabled or ambiguous document emitted") }
	for _, tc := range []struct {
		enabled bool
		url     string
	}{
		{false, "ally-preview://document/one"},
		{true, ""},
		{true, "about:blank"},
	} {
		if off := watch(tc.enabled, "html", tc.url, false, sub.subscribe, emit); off != nil || sub.calls != 0 {
			t.Fatal("diagnostic subscription opened without a unique owned document and explicit opt-in")
		}
	}
	t.Setenv("ALLY_PREVIEW_CONSOLE", "")
	if off := Watch("html", "ally-preview://document/one", false, sub.subscribe); off != nil || sub.calls != 0 {
		t.Fatal("normal runtime unexpectedly enabled diagnostics")
	}
}

func TestConsoleRedactsBoundsAndRetires(t *testing.T) {
	const document = "ally-preview://document/private-id"
	const secret = "hidden-user-access-token"
	sub := new(subscription)
	var events []event
	off := watch(true, "html", document, false, sub.subscribe, func(e event) { events = append(events, e) })
	if off == nil || sub.calls != 1 {
		t.Fatal("owned document not subscribed")
	}
	send := func(level mygo.ConsoleLevel, source, body string) {
		sub.callback(mygo.ConsoleMessage{Level: level, URL: source, Text: body, Line: 42, Column: 9, Stack: secret})
	}
	for _, foreign := range []string{"", "about:blank", document + "-other", "https://foreign.test/script.js"} {
		send(mygo.ConsoleError, foreign, "TypeError: "+secret)
	}
	send(mygo.ConsoleInfo, document, secret)
	send(mygo.ConsoleError, document, "Uncaught (in promise) TypeError: "+secret)
	send(mygo.ConsoleWarn, document, secret)
	if len(events) != 2 || events[0].class != "TypeError" || events[0].line != 42 || events[0].column != 9 || events[1].class != "warning" {
		t.Fatalf("incorrect sanitized diagnostics: %+v", events)
	}
	for i := 0; i < maxMessages*2; i++ {
		sub.callback(mygo.ConsoleMessage{Level: mygo.ConsoleError, URL: document, Text: secret, Line: -1, Column: 1 << 30})
	}
	if len(events) != maxMessages+1 || events[maxMessages].level != "limit" {
		t.Fatalf("message cap exceeded: %d", len(events))
	}
	for _, e := range events {
		if strings.Contains(e.String(), secret) || strings.Contains(e.String(), document) || (e.class == "error" && (e.line != 0 || e.column != 0)) {
			t.Fatalf("unsafe event: %s", e)
		}
	}
	off()
	off()
	if sub.offCalls != 1 {
		t.Fatalf("listener not detached once: %d", sub.offCalls)
	}
	// A fresh subscription can report, but a stale callback cannot after
	// retirement (not even when it has unused capacity).
	sub2 := new(subscription)
	stop2 := watch(true, "html", document, false, sub2.subscribe, func(e event) { events = append(events, e) })
	stop2()
	sub2.callback(mygo.ConsoleMessage{Level: mygo.ConsoleError, URL: document, Text: "ReferenceError:" + secret})
	if len(events) != maxMessages+1 {
		t.Fatal("retired callback emitted")
	}
}

func TestPluginConsoleMatchesOnlyOwnOrigin(t *testing.T) {
	sub := new(subscription)
	var events []event
	off := watch(true, "plugin", "http://127.0.0.1:12345/", true, sub.subscribe, func(e event) { events = append(events, e) })
	defer off()
	for _, url := range []string{"http://127.0.0.1:12345/entry.js", "http://127.0.0.1:12346/entry.js", "http://127.0.0.1:12345.example.com/entry.js"} {
		sub.callback(mygo.ConsoleMessage{Level: mygo.ConsoleError, URL: url, Text: "ReferenceError: private"})
	}
	if len(events) != 1 || events[0].class != "ReferenceError" {
		t.Fatalf("plugin captured unrelated origin: %+v", events)
	}
}
