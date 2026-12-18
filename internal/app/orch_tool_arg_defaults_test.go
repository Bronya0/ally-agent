// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General Public
// License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	toolshared "ally-dev/internal/tools/shared"
)

func TestCreateWithoutOverwriteCreatesNewFile(t *testing.T) {
	root := t.TempDir()
	app := newIsolatedTestApp(t)
	result := app.executeTool(context.Background(), ConfigState{Workspace: root}, "", "create", []byte(`{"path":"new.txt","content":"hello"}`))
	if !result.OK {
		t.Fatalf("create without overwrite should create a new file: %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello" {
		t.Fatalf("written content = %q, want %q", data, "hello")
	}
}

func TestLocalCommandRejectsRemoteAlias(t *testing.T) {
	for _, tc := range []struct {
		name string
		args string
	}{
		{"string", `{"command":"printf ran > marker.txt","alias":"10.19.50.68"}`},
		{"number", `{"command":"printf ran > marker.txt","alias":123}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			app := newIsolatedTestApp(t)
			result := app.executeTool(context.Background(), ConfigState{Workspace: root}, "", "command", []byte(tc.args))
			if result.OK || result.ErrorCode != "E_BAD_ARGS" {
				t.Fatalf("local command with alias should be refused: %+v", result)
			}
			if !strings.Contains(result.Error, "remote_run_command") {
				t.Fatalf("refusal should name the remote tool, got %q", result.Error)
			}
			if _, err := os.Stat(filepath.Join(root, "marker.txt")); !os.IsNotExist(err) {
				t.Fatalf("refused command still ran locally: %v", err)
			}
		})
	}
}

func TestMicrocompactBatchHonorsSchemaLimit(t *testing.T) {
	trims := make([]map[string]string, toolshared.MicrocompactMaxTrims+1)
	for i := range trims {
		trims[i] = map[string]string{"id": "r" + strconv.Itoa(i), "reason": "conclusion"}
	}
	app := newIsolatedTestApp(t)
	call := func() toolResult {
		args, err := json.Marshal(map[string]any{"trims": trims})
		if err != nil {
			t.Fatal(err)
		}
		return app.executeTool(context.Background(), ConfigState{}, "", "micro_compact", args)
	}
	if result := call(); result.ErrorCode != "E_BAD_ARGS" {
		t.Fatalf("a batch above the schema limit should fail validation, got %+v", result)
	}
	trims = trims[:len(trims)-1]
	trims[len(trims)-1] = trims[0]
	if result := call(); !result.OK {
		t.Fatalf("a duplicate within the limit should be skipped, got %+v", result)
	}
}
