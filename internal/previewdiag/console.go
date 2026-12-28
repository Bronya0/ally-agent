// SPDX-License-Identifier: GPL-3.0-only

// Package previewdiag reports opt-in, sanitized WebView console diagnostics.
package previewdiag

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
)

const maxMessages = 16

func Enabled() bool { return os.Getenv("ALLY_PREVIEW_CONSOLE") == "1" }

// Each event is fixed vocabulary and bounded numeric metadata. Never enqueue
// the console's text, URL or stack: they may contain credentials or documents.
type event struct {
	kind, level, class string
	id                 uint64
	line, column       int
}

func (e event) String() string {
	return fmt.Sprintf("preview console [%s #%d] %s %s line=%d column=%d", e.kind, e.id, e.level, e.class, e.line, e.column)
}

var sequence atomic.Uint64

// Do not write from MyGo's main-thread console listener, and do not use Go's
// global logger (Ally redirects that to the persistent app error log).
var output = sync.OnceValue(func() chan event {
	q := make(chan event, 64)
	go func() {
		for e := range q {
			fmt.Fprintln(os.Stderr, e)
		}
	}()
	return q
})

func enqueue(e event) {
	select {
	case output() <- e:
	default:
		// An unread stderr pipe must not stall the UI or grow a backlog.
	}
}

// Watch listens only while explicitly enabled. document identifies the current
// owned page, or a plugin's own HTTP origin with its trailing slash. Unknown
// sources and stale URLs are deliberately ignored. Each embedded WebView has
// its own MyGo Page/Window; callers must subscribe to that Page, not the host.
func Watch(kind, document string, scripts bool, subscribe func(func(mygo.ConsoleMessage)) func()) func() {
	return watch(Enabled(), kind, document, scripts, subscribe, enqueue)
}

func watch(enabled bool, kind, document string, scripts bool, subscribe func(func(mygo.ConsoleMessage)) func(), emit func(event)) func() {
	if !enabled || document == "" || document == "about:blank" {
		return nil
	}
	switch kind {
	case "html", "mermaid", "office", "file", "plugin":
	default:
		return nil
	}
	id := sequence.Add(1)
	active, count := true, 0
	off := subscribe(func(m mygo.ConsoleMessage) {
		if !active || count > maxMessages || m.URL == "" || (m.URL != document && (!scripts || !strings.HasPrefix(m.URL, document))) {
			return
		}
		if m.Level != mygo.ConsoleWarn && m.Level != mygo.ConsoleError {
			return
		}
		count++
		if count > maxMessages {
			emit(event{kind: kind, id: id, level: "limit", class: "remaining messages omitted"})
			return
		}
		emit(event{
			kind: kind, id: id, level: string(m.Level), class: errorClass(m),
			line: boundedLocation(m.Line), column: boundedLocation(m.Column),
		})
	})
	return func() {
		if active {
			active = false
			off()
		}
	}
}

func boundedLocation(n int) int {
	if n < 0 || n > 10_000_000 {
		return 0
	}
	return n
}

// Keep only known error categories. Even an apparently innocent free-form
// error message can contain a URL, token, filename or user content.
func errorClass(m mygo.ConsoleMessage) string {
	if m.Level == mygo.ConsoleWarn {
		return "warning"
	}
	text, fallback := m.Text, "error"
	if strings.HasPrefix(text, "Uncaught (in promise) ") {
		text, fallback = strings.TrimPrefix(text, "Uncaught (in promise) "), "unhandled rejection"
	} else if strings.HasPrefix(text, "Uncaught ") {
		text, fallback = strings.TrimPrefix(text, "Uncaught "), "uncaught exception"
	}
	for _, name := range [...]string{"TypeError", "SyntaxError", "ReferenceError", "RangeError", "URIError", "EvalError", "AggregateError", "SecurityError", "AbortError", "NotSupportedError", "Error"} {
		if text == name || strings.HasPrefix(text, name+":") {
			return name
		}
	}
	if text == "Script error." {
		return "Script error"
	}
	if strings.HasPrefix(text, "Assertion failed:") {
		return "assertion failed"
	}
	return fallback
}
