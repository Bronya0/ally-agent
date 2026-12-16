// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
)

// An entry with no level reads as "auto", so an unrelated model edit compares
// equal and never resets a Tab's own pick.
func TestSavedAndPersistedReasoningTreatEmptyAsAuto(t *testing.T) {
	cfg := backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "one"},
		{ProviderName: "beta", Model: "two", ReasoningEffort: "high"},
	}}
	if got := savedReasoning(cfg, modelIdentity(cfg.Models[0])); got != "auto" {
		t.Fatalf("empty entry = %q, want auto", got)
	}
	if got := savedReasoning(cfg, modelIdentity(cfg.Models[1])); got != "high" {
		t.Fatalf("explicit entry = %q, want high", got)
	}
	if got := persistedReasoning(cfg, nil, modelOption(cfg.Models[0])); got != "auto" {
		t.Fatalf("persisted empty = %q, want auto", got)
	}
	if got := persistedReasoning(cfg, nil, "gone / model"); got != "auto" {
		t.Fatalf("missing model = %q, want auto", got)
	}
	// 同名多来源时按身份定位；没有身份的旧标签不猜。
	ref := modelIdentity(cfg.Models[1])
	if got := persistedReasoning(cfg, &ref, modelOption(cfg.Models[1])); got != "high" {
		t.Fatalf("identity entry = %q, want high", got)
	}
	dup := backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "one", ReasoningEffort: "high", BaseURL: "https://a.example/v1"},
		{ProviderName: "alpha", Model: "one", ReasoningEffort: "low", BaseURL: "https://b.example/v1"},
	}}
	if got := savedReasoning(dup, modelIdentity(dup.Models[0])); got != "high" {
		t.Fatalf("duplicate entries = %q, want the first entry high", got)
	}
	if _, ok := modelReasoning(dup, nil, modelOption(dup.Models[0])); ok {
		t.Fatal("ambiguous legacy label must not resolve a source")
	}
}
