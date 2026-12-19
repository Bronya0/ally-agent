// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"net/http"
	"slices"
	"testing"
)

func TestSubagentToolSettingsPersistIndependentlyAndFreeze(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initial := ConfigState{
		DisabledTools:         []string{"DELETE"},
		SubagentDisabledTools: []string{" READ ", "read", "web_fetch", "ask", "subagent", "not-a-tool"},
	}
	if err := a.SaveConfig(initial); err != nil {
		t.Fatal(err)
	}
	saved, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.DisabledTools, []string{"delete"}) || !slices.Equal(saved.SubagentDisabledTools, []string{"read", "fetch", "ask"}) {
		t.Fatalf("unexpected independently saved lists: main=%v child=%v", saved.DisabledTools, saved.SubagentDisabledTools)
	}
	a.contextSettingsForSession("existing", saved, true)
	saved.SubagentDisabledTools[0] = "mutated"

	h := a.apiMux()
	const path = "/api/v1/context/settings"
	for _, body := range []string{`{"subagentDisabledTools":null}`, `{"subagentDisabledTools":["unknown"]}`} {
		rec, _ := apiRequest(t, h, "PUT", path, "", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid child settings accepted: %s (%d)", body, rec.Code)
		}
	}
	rec, data := apiRequest(t, h, "PUT", path, "", `{"subagentDisabledTools":["calculate"]}`)
	settings := apiRequireOK(t, rec, data)
	if got, ok := settings["subagentDisabledTools"].([]any); !ok || len(got) != 1 || got[0] != "calculate" {
		t.Fatalf("child list missing from API output: %+v", settings)
	}

	if err := a.SaveConfig(ConfigState{DisabledTools: []string{"command"}}); err != nil {
		t.Fatal(err)
	}
	latest, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	existing := a.contextSettingsForSession("existing", latest, false)
	if !slices.Equal(existing.DisabledTools, []string{"delete"}) || !slices.Equal(existing.SubagentDisabledTools, []string{"read", "fetch", "ask"}) {
		t.Fatalf("existing session policy changed: main=%v child=%v", existing.DisabledTools, existing.SubagentDisabledTools)
	}
	next := a.contextSettingsForSession("new", latest, false)
	if !slices.Equal(next.DisabledTools, []string{"command"}) || !slices.Equal(next.SubagentDisabledTools, []string{"calculate"}) {
		t.Fatalf("main-only settings save did not preserve child choice: main=%v child=%v", next.DisabledTools, next.SubagentDisabledTools)
	}
	disk, err := readConfigFile(a.configPath)
	if err != nil || !slices.Equal(disk.SubagentDisabledTools, []string{"calculate"}) {
		t.Fatalf("child choice did not survive disk round trip: %v (%v)", disk.SubagentDisabledTools, err)
	}

	rec, data = apiRequest(t, h, "PUT", path, "", `{"subagentDisabledTools":[]}`)
	apiRequireOK(t, rec, data)
	cleared, err := a.GetConfig()
	if err != nil || len(cleared.SubagentDisabledTools) != 0 || !slices.Equal(cleared.DisabledTools, []string{"command"}) {
		t.Fatalf("clearing child tools modified parent choice: main=%v child=%v (%v)", cleared.DisabledTools, cleared.SubagentDisabledTools, err)
	}
}

func TestSubagentToolSettingsOverlayDistinguishesOmissionFromClear(t *testing.T) {
	base := ConfigState{DisabledTools: []string{"edit"}, SubagentDisabledTools: []string{"read"}}
	preserved := mergeConfig(base, ConfigState{DisabledTools: []string{"calculate"}})
	if !slices.Equal(preserved.SubagentDisabledTools, []string{"read"}) || !slices.Equal(preserved.DisabledTools, []string{"calculate"}) {
		t.Fatalf("independent settings were not preserved: %+v", preserved)
	}
	cleared := mergeConfig(base, ConfigState{SubagentDisabledTools: []string{}})
	if len(cleared.SubagentDisabledTools) != 0 || !slices.Equal(cleared.DisabledTools, []string{"edit"}) {
		t.Fatalf("explicitly empty child settings were not applied independently: %+v", cleared)
	}
}
