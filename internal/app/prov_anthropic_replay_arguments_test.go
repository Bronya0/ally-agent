// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"strings"
	"testing"

	anthropic "github.com/anthropics/anthropic-sdk-go"
)

func TestAnthropicReplayArgumentsPreservesWhitespacePaddedNumbers(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{" \r\n{\"id\":9007199254740993} ", `{"id":9007199254740993}`},
		{"\ufeff \t{\"id\":9007199254740993}", `{"id":9007199254740993}`},
		{" null ", `{}`},
		{" [true] ", `{"_raw":[true]}`},
		{" {} {} ", `{"_raw":"{} {}"}`},
	} {
		block := anthropic.NewToolUseBlock("call_one", anthropicReplayArguments(tc.args), "read")
		data, err := json.Marshal(block)
		if err != nil || !strings.Contains(string(data), `"input":`+tc.want) {
			t.Errorf("input for %q: got %s (%v), want %s", tc.args, data, err, tc.want)
		}
	}
}
