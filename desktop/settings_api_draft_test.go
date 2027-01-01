// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestAPIStateRefreshPreservesDraft(t *testing.T) {
	a := &desktop{}
	initial := backend.ApiServiceState{Port: 8080, Token: "saved"}
	a.applyAPIState(initial, "", 0, "")
	if a.settings.api.token.Peek() != "saved" || a.settings.api.port.Peek() != 8080 {
		t.Fatal("initial service state was not loaded")
	}

	// A status refresh or a service toggle must keep earlier unsaved changes.
	a.settings.api.token.Set("")
	a.settings.api.port.Set(9090)
	updated := backend.ApiServiceState{Port: 8080, Token: "saved", Enabled: true}
	a.applyAPIState(updated, "", 9090, "")
	if !a.settings.api.view.peek().enabled || a.settings.api.token.Peek() != "" || a.settings.api.port.Peek() != 9090 {
		t.Fatal("service status update discarded the draft")
	}

	// Edits made after a request starts must survive its response, too.
	a.settings.api.token.Set("typed while loading")
	a.settings.api.port.Set(9191)
	a.applyAPIState(updated, "", 9090, "")
	if a.settings.api.token.Peek() != "typed while loading" || a.settings.api.port.Peek() != 9191 {
		t.Fatal("late response discarded newer input")
	}

	// Returning fields to their saved values lets later refreshes update them.
	a.settings.api.token.Set("saved")
	a.settings.api.port.Set(8080)
	updated.Token, updated.Port = "changed elsewhere", 8181
	a.applyAPIState(updated, "saved", 8080, "")
	if a.settings.api.token.Peek() != updated.Token || a.settings.api.port.Peek() != float64(updated.Port) {
		t.Fatal("clean fields did not follow the service state")
	}

	// A live stop can succeed while saving the setting fails.
	a.settings.api.token.Set("unsaved")
	a.settings.api.view.change(func(v *apiView) { v.busy = true })
	updated.Enabled = false
	const note = "could not save the disabled setting"
	a.applyAPIState(updated, "unsaved", 8181, note)
	if view := a.settings.api.view.peek(); view.enabled || view.busy || view.note != note || a.settings.api.token.Peek() != "unsaved" {
		t.Fatal("a stop with a save error lost the actual state, notice, or draft")
	}
}

func TestAPIRefreshUpdatesMountedStatusWithoutReplacingDraftInput(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.applyAPIState(backend.ApiServiceState{Port: 8080, Token: "saved"}, "", 0, "")
	tt := ui.NewTester(func() { ui.Column().Children(a.settingsAPI) }, 1000, 700)
	t.Cleanup(tt.Close)
	if err := tt.Click("API Token"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("unsaved")
	a.applyAPIState(backend.ApiServiceState{Port: 9090, Token: "from service", BaseURL: "http://127.0.0.1:9090"}, "unsaved", 8080, "")
	tt.Frame()
	if !tt.HasText("http://127.0.0.1:9090") || !tt.Focused("API Token") || a.settings.api.token.Peek() != "unsaved" {
		t.Fatalf("refresh dropped the draft, focus or new address: %v", tt.Texts())
	}
}

func TestAPIRunInputsPreserveLocalDraftAndOtherTab(t *testing.T) {
	first, second := &conversation{ID: "a"}, &conversation{ID: "b"}
	a := &desktop{tabs: []*conversation{first, second}}
	first.setDraft("local draft")
	a.applyEvent("run:start", map[string]any{"sessionId": "a", "runId": "one", "api": true, "input": "from phone"})
	a.applyEvent("run:queued", map[string]any{"sessionId": "a", "runId": "old", "input": "stale"})
	a.applyEvent("run:queued", map[string]any{"sessionId": "a", "runId": "one", "input": "follow-up"})
	if !first.Busy || first.draftValue().Peek() != "local draft" || len(first.Messages) != 2 || first.Messages[0]["content"] != "from phone" || first.Messages[1]["content"] != "follow-up" {
		t.Fatalf("incorrect draft or remote input routing: %+v", first.Messages)
	}
	if second.Busy || len(second.Messages) != 0 {
		t.Fatal("remote input changed the other tab")
	}
	second.setDraft("cached draft")
	a.tabs = a.tabs[:1]
	a.rememberSession(second)
	a.applyEvent("run:start", map[string]any{"sessionId": "b", "runId": "two", "api": true, "input": "cached input"})
	a.applyEvent("run:stream", map[string]any{"sessionId": "b", "runId": "two", "content": "reply"})
	if !second.Busy || second.draftValue().Peek() != "cached draft" || len(second.Messages) != 2 || second.Messages[1]["content"] != "reply" {
		t.Fatalf("cached tab lost draft or remote conversation: %+v", second.Messages)
	}
}

func TestWebAddressFollowsInterfaceAndCopiesListenerURL(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	api := &a.settings.api
	state := backend.WebServiceState{Port: 8123, Addresses: []string{"10.0.0.3", "192.168.1.20"}}
	api.webIP.Set(state.Addresses[0])
	api.web.set(webViewState{WebServiceState: state})
	tt := ui.NewTester(func() { ui.Column().Children(a.settingsWeb) }, 900, 720)
	t.Cleanup(tt.Close)
	tt.Frame()
	check := func(want string) {
		t.Helper()
		if err := tt.Click("复制地址"); err != nil {
			t.Fatal(err)
		}
		if !tt.HasText(want) || tt.Clipboard() != want {
			t.Fatalf("address or copy differs from %s: %q", want, tt.Clipboard())
		}
	}
	check("https://10.0.0.3:8123/")
	api.webIP.Set(state.Addresses[1])
	tt.Frame()
	check("https://192.168.1.20:8123/")
	state.URL = "https://192.168.1.20:9123/"
	state.Fingerprint = "0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF"
	api.web.set(webViewState{WebServiceState: state})
	tt.Frame()
	check(state.URL)
}
