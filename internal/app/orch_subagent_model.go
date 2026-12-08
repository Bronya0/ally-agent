// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"ally-dev/locales"
	"context"
	"errors"
)

// SubagentModelSelection refers to a registry entry without duplicating its
// credentials. ReasoningEffort is independent of the entry's main-agent default.
type SubagentModelSelection struct {
	Model           ModelIdentity `json:"model"`
	ReasoningEffort string        `json:"reasoningEffort,omitempty"`
}

type subagentModelForRunKey struct{}

type subagentModelForRun struct {
	model ModelConfig
	err   error
}

func missingSubagentModelError() error {
	return errors.New(locales.Text("子代理模型已不存在，请重新选择或切回跟随主代理"))
}

// Resolve once against this run's model registry. An invalid selection only
// affects delegations; the parent can still converse without a subagent.
func resolveSubagentModelForRun(cfg ConfigState, selection *SubagentModelSelection) *subagentModelForRun {
	if selection == nil {
		return nil
	}
	resolved := &subagentModelForRun{}
	if index := exactModelIndex(cfg.Models, selection.Model); index >= 0 {
		resolved.model = cfg.Models[index]
		if selection.ReasoningEffort != "" {
			resolved.model.ReasoningEffort = selection.ReasoningEffort
		}
	} else {
		resolved.err = missingSubagentModelError()
	}
	return resolved
}

func withSubagentModelForRun(ctx context.Context, resolved *subagentModelForRun) context.Context {
	if resolved == nil {
		return ctx
	}
	return context.WithValue(ctx, subagentModelForRunKey{}, *resolved)
}

// Keep live workspace grants and the parent's runtime settings. Replace only
// the model fields before the agent builds its context and starts making requests.
func subagentRunConfig(ctx context.Context, cfg ConfigState) (ConfigState, bool, error) {
	resolved, independent := ctx.Value(subagentModelForRunKey{}).(subagentModelForRun)
	if !independent {
		return cfg, false, nil
	}
	if resolved.err != nil {
		return cfg, true, codedToolError("E_SUBAGENT_MODEL", resolved.err)
	}
	cfg.ContextWindow = 0 // A zero window on the entry must not carry over the parent's limit.
	applyModelEntry(&cfg, resolved.model)
	normalizeModelAuth(&cfg)
	if cfg.BaseURL == "" {
		cfg.BaseURL = defaultBaseURLForAPIFormat(cfg.APIFormat)
	}
	if !hasModelCredential(cfg) {
		return cfg, true, codedToolError("E_SUBAGENT_MODEL", missingModelCredentialError())
	}
	return cfg, true, nil
}
