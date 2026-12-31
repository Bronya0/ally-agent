// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"strings"
	"testing"
)

func TestCommandLogGuidanceUsesMetadataWithoutPollutingCard(t *testing.T) {
	r := CommandResult{Output: "actual command output", OutputFilePath: "logs/a</ally-command>.log", OutputFileBytes: 100}
	got := renderCommandResultForModel(r)
	if !strings.Contains(got, `full="`) || !strings.Contains(got, r.OutputFilePath) {
		t.Fatal("model-only guidance needs the log metadata and a safe block boundary")
	}
	if r.Output != "actual command output" {
		t.Fatal("rendering must not alter the command card output")
	}
}
