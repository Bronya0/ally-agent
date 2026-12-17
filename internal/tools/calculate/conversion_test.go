// SPDX-License-Identifier: GPL-3.0-only
package calculate

import (
	"strings"
	"testing"
)

func TestEvaluateRejectsOutOfRangeIntegerConversions(t *testing.T) {
	for _, expression := range []string{
		"int(1e20)", "int(-1e20)", "int(sqrt(-1))", "int(exp(10000))",
	} {
		result, err := Evaluate(Request{Expression: expression})
		if err == nil || !strings.Contains(err.Error(), "integer conversion out of range") {
			t.Errorf("%s: got %+v, %v; want explicit conversion error", expression, result, err)
		}
	}

	for expression, want := range map[string]string{
		"int(3.8)": "3", "int(-3.8)": "-3", "int(\"12\")": "12",
		"int(5 + 4) + 1": "10", "false ? int(1e20) : 1": "1",
	} {
		result, err := Evaluate(Request{Expression: expression})
		if err != nil || result.Text != want {
			t.Errorf("%s: got %+v, %v; want %q", expression, result, err, want)
		}
	}
}
