// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"strings"
)

func overlapDelegatePath(a, b string) bool {
	return a == b || strings.HasPrefix(a, strings.TrimRight(b, "/")+"/") || strings.HasPrefix(b, strings.TrimRight(a, "/")+"/")
}

func (a *App) registerDelegate(ctx context.Context, r *SubagentRun) (context.Context, error) {
	g := delegateGroupFrom(ctx)
	a.subRunsMu.Lock()
	defer a.subRunsMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	if g != nil && g.active >= 16 {
		return ctx, errors.New("too many pending child tasks")
	}
	// Claim a peer identity only after admission succeeds. A rejected
	// assignment must leave its batch reservation releasable.
	ctx, name, identityErr := startBlackboardDelegate(ctx)
	if identityErr != nil {
		return ctx, codedToolError("E_BAD_ARGS", identityErr)
	}
	r.Name = name
	if participant, ok := currentBlackboardParticipant(ctx); ok {
		participant.subID = r.ID
		ctx = context.WithValue(ctx, blackboardParticipantContextKey{}, participant)
	}
	if g != nil {
		if g.workerLifetime != nil {
			ctx = delegateWorkerContext{g.workerLifetime, context.WithoutCancel(ctx)}
		}
		child, cancel := context.WithCancel(ctx)
		r.addMessage("assignment", "")
		r.control = &delegateControl{group: g, cancel: cancel, resume: make(chan struct{}, 1)}
		ctx = child
		g.active++
	}
	a.subRuns[r.ID] = r
	return ctx, nil
}

// Guard only the targets a tool is about to mutate, for the duration of the
// call. All callers share this table; normal tool authorization stays in
// effect and read-only operations do not acquire a conflicting write lease.
func (a *App) guardDelegateWrites(ctx context.Context, cfg ConfigState, name string, args []byte) (func(), error) {
	var servers map[string]string
	targets := fileMutationTargetsWithRemoteKey(cfg, name, string(args), func(alias, remotePath string) string {
		server, resolved := servers[alias]
		if !resolved {
			// Resolve once per alias, including for a multi-file transfer.
			if servers == nil {
				servers = make(map[string]string, 1)
			}
			if rt, err := a.resolveAndAuthorizeRemoteTarget(ctx, alias); err == nil {
				// Absolute paths can overlap regardless of SSH user.
				_, host := splitSSHUserHost(rt.Host)
				server = sshCredentialKey(host, rt.Port)
			}
			servers[alias] = server
		}
		if server == "" {
			// Keep malformed or unauthorized request handling in the tool.
			return remoteMutationKey(alias, remotePath)
		}
		return remoteMutationKeyForServer(server, remotePath)
	})
	if len(targets) == 0 {
		return nil, nil
	}
	keys := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		keys[target.key] = struct{}{}
		if raw, ok := strings.CutPrefix(target.key, "local:"); ok {
			if canonical, err := evalExistingPrefix(raw); err == nil {
				keys[localMutationKey(canonical)] = struct{}{}
			}
		}
	}
	a.subRunsMu.Lock()
	defer a.subRunsMu.Unlock()
	for key := range keys {
		for writing := range a.delegateWrites {
			if overlapDelegatePath(writing, key) {
				return nil, codedToolError("E_WRITE_CONFLICT", errors.New("another operation is writing this file"))
			}
		}
	}
	if a.delegateWrites == nil {
		a.delegateWrites = make(map[string]int)
	}
	for key := range keys {
		a.delegateWrites[key]++
	}
	return func() {
		a.subRunsMu.Lock()
		defer a.subRunsMu.Unlock()
		for key := range keys {
			a.delegateWrites[key]--
			if a.delegateWrites[key] == 0 {
				delete(a.delegateWrites, key)
			}
		}
	}, nil
}
