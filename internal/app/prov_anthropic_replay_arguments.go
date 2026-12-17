// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"strings"

	"ally-dev/internal/tools/toolcall"
)

// Preserve exact numeric arguments on the wire instead of converting them to
// float64. Keep the established fallback for missing or non-object arguments.
func anthropicReplayArguments(arguments string) any {
	if raw := strings.TrimSpace(toolcall.CleanArguments(arguments)); len(raw) > 0 && raw[0] == '{' && json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	return toolcall.DecodeArguments(arguments)
}
